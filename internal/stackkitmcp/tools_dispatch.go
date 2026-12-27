package stackkitmcp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/mcpagents"
	"github.com/kombifyio/stackkits/internal/standaloneoperations"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (a *App) runApprovedStackkitTool(
	ctx context.Context,
	id standaloneoperations.ID,
	confirmation string,
	ownerApproved bool,
	in stackkitCommandInput,
	args []string,
	env map[string]string,
) (*mcp.CallToolResult, any, error) {
	operation, ok := standaloneoperations.Lookup(id)
	if !ok {
		out := errorOutput(string(id), fmt.Errorf("registered standalone operation is unavailable"))
		return errorJSONResult(out), out, nil
	}
	if len(args) == 0 {
		args = operation.Command
	}
	approved, denial := a.admitMutation(ctx, operation.ToolName, string(operation.ID), confirmation, ownerApproved,
		strings.Join(args, " "), in.BaseDir, in.SpecPath, strings.Join(args, "\x00"))
	if denial != nil {
		denial["operation"] = operation.ID
		return errorJSONResult(denial), denial, nil
	}
	if err := standaloneoperations.ConfirmMutation(id, confirmation, approved); err != nil {
		out := errorOutput(operation.ToolName, err)
		out["operation"] = operation.ID
		out["approval_required"] = true
		return errorJSONResult(out), out, nil
	}
	return a.runStackkitBoundTool(ctx, operation.ToolName, in, args, env, true)
}

func (a *App) runRegisteredReadOnlyTool(
	ctx context.Context,
	id standaloneoperations.ID,
	in stackkitCommandInput,
	args []string,
	env map[string]string,
) (*mcp.CallToolResult, any, error) {
	operation, ok := standaloneoperations.Lookup(id)
	if !ok {
		out := errorOutput(string(id), fmt.Errorf("registered standalone operation is unavailable"))
		return errorJSONResult(out), out, nil
	}
	if denial := envelopeOperationDenial(ctx, operation.ToolName, string(operation.ID), false); denial != nil {
		return errorJSONResult(denial), denial, nil
	}
	if operation.Mutation {
		out := errorOutput(operation.ToolName, fmt.Errorf("registered operation is not read-only"))
		return errorJSONResult(out), out, nil
	}
	if len(args) == 0 {
		args = operation.Command
	}
	return a.runStackkitReadOnlyTool(ctx, operation.ToolName, in, args, env)
}

func (a *App) runStackkitReadOnlyTool(ctx context.Context, tool string, in stackkitCommandInput, args []string, env map[string]string) (*mcp.CallToolResult, any, error) {
	return a.runStackkitBoundTool(ctx, tool, in, args, env, false)
}

func (a *App) runStackkitBoundTool(ctx context.Context, tool string, in stackkitCommandInput, args []string, env map[string]string, createWorkspace bool) (*mcp.CallToolResult, any, error) {
	runCtx, cancel := context.WithTimeout(ctx, commandTimeout(in))
	defer cancel()
	out := a.runStackkitCommand(runCtx, tool, in, args, env, createWorkspace)
	result := JSONResult(out)
	if success, _ := out["success"].(bool); !success {
		result.IsError = true
	}
	return result, out, nil
}

// admitMutation decides whether one mutating call may run. A request that
// authenticated with a per-agent credential never approves itself: the
// server runs the call only after the owner approved that exact call out of
// band (stackkit agent approval approve <id>), once. Every other caller keeps
// the write switch plus the caller-supplied owner approval. It returns the
// effective owner approval, or a denial output.
func (a *App) admitMutation(ctx context.Context, tool, operation, confirmation string, ownerApproved bool, summary string, digestParts ...string) (bool, map[string]any) {
	// A kombify agent's lease is its ceiling (agent_ceiling.go): its
	// capability names the operations it reaches, never identity, secrets,
	// vault or recovery; within it every call still needs the owner's
	// approval of that exact call below (the passkey step-up page).
	if denial := envelopeOperationDenial(ctx, tool, operation, true); denial != nil {
		return false, denial
	}
	if _, ok := EnvelopeAgentFromContext(ctx); ok && a.opts.Agents == nil {
		return false, errorOutput(tool, errors.New("no approval store is available for agent calls"))
	}
	agent, isAgent := AgentFromContext(ctx)
	if !isAgent && a.opts.AgentToken != "" {
		// A directly attached agent never falls back to the write switch: an
		// unknown, rotated-out or revoked credential denies the call.
		if a.opts.Agents == nil {
			return false, errorOutput(tool, errors.New("an agent credential is configured but no credential store is available"))
		}
		if agent, isAgent = a.opts.Agents.Authenticate(a.opts.AgentToken); !isAgent {
			out := errorOutput(tool, errors.New("the attached agent credential is unknown, rotated or revoked; ask the owner to mint a new one (stackkit agent credential mint)"))
			out["credential_denied"] = true
			return false, out
		}
	}
	if !isAgent || a.opts.Agents == nil {
		if !a.opts.AllowWrite {
			return false, writeDisabledOutput(tool)
		}
		if strings.TrimSpace(confirmation) != operation {
			out := errorOutput(tool, fmt.Errorf("operation confirmation must exactly equal %q", operation))
			out["approval_required"] = true
			return false, out
		}
		if !ownerApproved {
			out := errorOutput(tool, fmt.Errorf("local Owner approval is required for %q", operation))
			out["approval_required"] = true
			return false, out
		}
		return true, nil
	}
	if strings.TrimSpace(confirmation) != operation {
		out := errorOutput(tool, fmt.Errorf("operation confirmation must exactly equal %q", operation))
		out["approval_required"] = true
		return false, out
	}
	digest := mcpagents.CallDigest(operation, digestParts...)
	granted, err := a.opts.Agents.Consume(agent.ID, operation, digest)
	if err != nil {
		return false, errorOutput(tool, err)
	}
	if granted {
		return true, nil
	}
	request, err := a.opts.Agents.Request(agent.ID, operation, digest, tool+": "+summary)
	if err != nil {
		return false, errorOutput(tool, err)
	}
	out := errorOutput(tool, fmt.Errorf("the owner has not approved this call yet; ask the owner to run: stackkit agent approval approve %s", request.ID))
	out["approval_required"] = true
	out["approval_request_id"] = request.ID
	if a.opts.OwnerStepUpOrigin != "" {
		// The Owner answers on the server's step-up page with a passkey; the
		// link carries only the request id, never a capability.
		out["approval_url"] = a.opts.OwnerStepUpOrigin + "/api/v1/identity/step-up/agent-approval?id=" + url.QueryEscape(request.ID)
	}
	out["approval_expires_at"] = request.ExpiresAt
	out["approval_retry"] = "repeat the identical call after the owner approves; an approval covers one exact call once"
	return false, out
}

func writeDisabledOutput(tool string) map[string]any {
	out := map[string]any{
		"tool":     tool,
		"success":  false,
		"enabled":  false,
		"executes": false,
		"error":    "write tools are disabled; set STACKKIT_MCP_ALLOW_WRITE=true or the equivalent server flag",
	}
	out["error_details"] = actionableErrorMap(actionableerror.New(
		"stackkit_mcp_write_disabled", "write_mode_disabled", fmt.Sprint(out["error"]),
		[]string{"Enable the explicit MCP write gate, then repeat the exact operation confirmation and local Owner approval."}, false,
	))
	return out
}

func errorOutput(tool string, err error) map[string]any {
	msg := ""
	if err != nil {
		msg = logging.RedactText(err.Error())
	}
	out := map[string]any{
		"tool":    tool,
		"success": false,
		"error":   msg,
	}
	out["error_details"] = actionableErrorMap(actionableerror.New(
		"stackkit_mcp_request_failed", "request_rejected", msg,
		[]string{"Correct the reported input or workspace condition, then retry the same bounded operation."}, false,
	))
	return out
}

func actionableErrorMap(value actionableerror.Contract) map[string]any {
	result := map[string]any{
		"schemaVersion": value.SchemaVersion,
		"code":          value.Code,
		"reasonCode":    value.ReasonCode,
		"message":       value.Message,
		"userGuidance":  append([]string(nil), value.UserGuidance...),
		"retryable":     value.Retryable,
	}
	if value.RetryAfter != "" {
		result["retryAfter"] = value.RetryAfter
	}
	return result
}

func errorJSONResult(out map[string]any) *mcp.CallToolResult {
	result := JSONResult(out)
	result.IsError = true
	return result
}
