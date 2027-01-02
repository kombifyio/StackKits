package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/agentsurface"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

// The agent link of this node (homelab identity target §7, §10): Homelab
// hands the Gateway's agent envelope verification key, the server and tenant
// it was issued for, the owner's kombify subject and the D10 references to the
// node; the Guard dispatches these commands with fixed argv (StackKit
// operations AGENT_LINK_INSTALL and AGENT_LINK_REMOVE, capability
// stackkit.agent-link.v1). Only the Authority's host, which holds the Owner
// custody, pins a key.
func init() {
	group := &cobra.Command{
		Use:   "agent-link",
		Short: "Pin, show or remove the Gateway key that kombify agent envelopes are verified against",
		Long: "A kombify agent reaches this node's /mcp with a Gateway-signed envelope that the Access Gate verifies against " +
			"the key pinned here at linking and maps through the D10 reference to a Homelab account. Homelab delivers the " +
			"link over the Guard when the server is registered as a Connect node and whenever the key or the linked members " +
			"change. install pins the key document for this node's own Guard enrollment and maps the owner's kombify subject " +
			"to the Owner of this node's custody and each linked member to their account. Pinning a key, re-keying and changing " +
			"the owner need the Owner's passkey step-up in the Hub, which also covers what the assistant may do in the apps; a change of " +
			"the linked members under the pinned key does not. The identity signer waits for the approval, for 15 minutes, and pins " +
			"the link at once. A request with an attempt number asks once: the same number reads its state again, a higher one or a " +
			"removal ends it together with its answer. " +
			"A higher binding generation or a new Gateway key id replaces the pin; an unchanged request changes nothing. " +
			"remove deletes the pin when the node is unlinked, status shows what is pinned.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	install := &cobra.Command{
		Use:   "install",
		Short: "Pin the Gateway agent envelope key and the D10 references of this node",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return machineAwareCommandError(cmd, runIdentityAgentLinkInstall(cmd, args))
		},
	}
	install.Flags().String("file", "", "Workspace-relative stackkit.home-agent-link-request/v1 JSON (no secret: the public key, the owner's kombify subject and the linked members' kombify subjects and Pocket ID usernames)")
	install.Flags().String("expect-sha256", "", "Required: the sha256:<hex> digest of the file's exact bytes (the request Homelab dispatched)")
	install.Flags().Int64("attempt", 0, "The attempt number the request carries; a request with another number is refused")
	install.Flags().Duration("wait", 5*time.Minute, "How long to look for the Owner's passkey step-up when one is needed; the identity signer waits for it either way, 0s answers at once")
	install.Flags().Bool("owner-approve", false, "Approve pinning this key for agent access to this node (a new key or owner also needs the Owner's passkey step-up)")
	install.Flags().Bool("json", false, "Emit the pinned link as a command result")
	remove := &cobra.Command{
		Use:   "remove",
		Short: "Delete the pinned Gateway key; every agent envelope is refused afterwards",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return machineAwareCommandError(cmd, runIdentityAgentLinkRemove(cmd, args))
		},
	}
	remove.Flags().Int64("attempt", 0, "The number of this removal; an older request that arrives later is refused")
	remove.Flags().Bool("owner-approve", false, "Approve removing agent access to this node")
	remove.Flags().Bool("json", false, "Emit the result as a command result")
	status := &cobra.Command{
		Use:   "status",
		Short: "Show the pinned node, server, key thumbprint, generation and mapped accounts",
		Args:  cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			link, err := identity.LoadHomeAgentLink(getWorkDir())
			if errors.Is(err, identity.ErrHomeAgentLinkAbsent) {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"linked": false})
			}
			if err != nil {
				return err
			}
			return writeCommandResult(cmd, cmd.CommandPath(), agentLinkResult(link))
		},
	}
	albums := &cobra.Command{
		Use:   "photo-albums",
		Short: "Read one signed request for the linked owner's Photos albums from the paired host",
		Args:  cobra.NoArgs, Hidden: true, SilenceUsage: true, SilenceErrors: true,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE:        runIdentityPhotoAlbums,
	}
	facts := &cobra.Command{
		Use:   "photo-facts",
		Short: "Give the paired host the address of this server's Photos and a key for household counts",
		Args:  cobra.NoArgs, Hidden: true, SilenceUsage: true, SilenceErrors: true,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE:        runIdentityPhotoFacts,
	}
	access := &cobra.Command{
		Use:   "app-access",
		Short: "Give the paired host the address of one installed application and its own limited credential",
		Args:  cobra.NoArgs, Hidden: true, SilenceUsage: true, SilenceErrors: true,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE:        runIdentityAppAccess,
	}
	photoImport := &cobra.Command{
		Use:   "photo-import",
		Short: "Give the paired host a key for the one photo import the owner started, and remove it again",
		Args:  cobra.NoArgs, Hidden: true, SilenceUsage: true, SilenceErrors: true,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE:        runIdentityPhotoImport,
	}
	ask := &cobra.Command{
		Use:   "ask",
		Short: "Open the question of the agent link again for the paired host, whose owner wants to use an application",
		Args:  cobra.NoArgs, Hidden: true, SilenceUsage: true, SilenceErrors: true,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE:        runIdentityAgentLinkAsk,
	}
	group.AddCommand(install, remove, status, albums, facts, access, photoImport, ask)
	identityCmd.AddCommand(group)
}

// runIdentityAgentLinkAsk answers the paired host after an application was
// refused with access_not_linked. It approves nothing: the question is the one of
// the newest request in this home's custody, and the Owner's passkey answers it.
func runIdentityAgentLinkAsk(cmd *cobra.Command, _ []string) error {
	root := getWorkDir()
	var paired struct {
		ServerID string `json:"serverId"`
	}
	decoder := json.NewDecoder(io.LimitReader(cmd.InOrStdin(), 1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&paired); err != nil {
		return errors.New("agent-link ask reads the paired server from its input")
	}
	asked, err := askAgentLinkAgain(cmd.Context(), root, paired.ServerID)
	if err != nil {
		return err
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"asked": asked})
}

// askAgentLinkAgain opens the question of the newest request again, for the
// paired host and for the identity signer once the Owner connected a device.
func askAgentLinkAgain(ctx context.Context, root, serverID string) (bool, error) {
	accounts, err := identity.AuthorityHomeAgentAccounts(ctx, root)
	if err != nil {
		return false, actionableerror.WithDiagnostic("agent_link_authority_unavailable", err)
	}
	rights, allows, err := declaredAgentRights()
	if err != nil {
		return false, err
	}
	asked, err := identity.AskHomeAgentLinkAgain(root, serverID, accounts, rights, func(request identity.HomeAgentLinkRequest) string {
		return agentLinkSummary(request, allows)
	}, time.Now())
	if err != nil {
		return false, agentLinkRefusal(err)
	}
	return asked, nil
}

func runIdentityAgentLinkInstall(cmd *cobra.Command, _ []string) error {
	root := getWorkDir()
	approved, _ := cmd.Flags().GetBool("owner-approve")
	file, _ := cmd.Flags().GetString("file")
	if !approved || file == "" {
		return errors.New("agent-link install requires --file and --owner-approve")
	}
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return actionableerror.WithDiagnostic("agent_link_authority_unavailable", errors.New("agent-link install runs on the host that holds this node's Owner custody"))
	}
	if !filepath.IsLocal(file) {
		return errors.New("--file must be workspace-relative")
	}
	raw, err := os.ReadFile(filepath.Join(root, file)) // #nosec G304 -- The workspace-relative identity file path is checked for traversal immediately above.
	if err != nil {
		return err
	}
	digest := identity.HomeAgentLinkRequestDigest(raw)
	if expected, _ := cmd.Flags().GetString("expect-sha256"); expected != digest {
		return actionableerror.WithDiagnostic("agent_link_request_refused", errors.New("the agent link request is not the one dispatched (--expect-sha256 is missing or differs)"))
	}
	request, err := identity.DecodeHomeAgentLinkRequest(raw)
	if err != nil {
		return agentLinkRefusal(err)
	}
	if attempt, _ := cmd.Flags().GetInt64("attempt"); attempt != request.Attempt {
		return actionableerror.WithDiagnostic("agent_link_request_refused", errors.New("the agent link request carries another attempt than --attempt"))
	}
	accounts, err := identity.AuthorityHomeAgentAccounts(cmd.Context(), root)
	if err != nil {
		return actionableerror.WithDiagnostic("agent_link_authority_unavailable", err)
	}
	rights, allows, err := declaredAgentRights()
	if err != nil {
		return err
	}
	// Pinning a key, re-keying and changing the owner decide which agents act for
	// the Owner on this node, and the rights what they may do in the apps: an
	// Owner act on homelab identity, approved with a passkey step-up at the
	// Authority (homelab identity target §10), never by Homelab's assertion alone.
	summary := agentLinkSummary(request, allows)
	answer, err := identity.DeliverHomeAgentLink(root, request, accounts, rights, summary, time.Now())
	if err != nil {
		return agentLinkRefusal(err)
	}
	if answer.New {
		hub := "the Hub"
		if address, addressErr := localevidence.LocalIdentityRuntimeAddress(root); addressErr == nil {
			hub = "https://" + address.ServiceHost("base") + identity.HomeHubPathPrefix
		}
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s\nApprove this with your passkey on an enrolled Owner device: open %s and choose Approve (request %s, valid for %d minutes).\n", summary, hub, answer.StepUpID, int(identity.HomeAgentLinkQuestionTTL.Minutes()))
	}
	// The identity signer waits for the Owner and pins the link. This command only
	// looks at its result for as long as the caller wants to wait.
	wait, _ := cmd.Flags().GetDuration("wait")
	for until := time.Now().Add(wait); answer.Asked && time.Now().Before(until); {
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(time.Second):
		}
		read, err := identity.ReadHomeAgentLink(root, request, rights)
		// Without a number the question that lapsed is unanswered, not refused.
		if request.Attempt == 0 && errors.Is(err, identity.ErrHomeAgentLinkExpired) {
			break
		}
		if err != nil {
			return agentLinkRefusal(err)
		}
		answer = read
		answer.Changed = !read.Asked
	}
	if answer.Asked {
		result := map[string]any{"linked": false, "pending": "owner_step_up", "stepUpRequest": answer.StepUpID,
			"stepUpExpiresAt": answer.ExpiresAt, "requestSHA256": digest, "unchanged": false}
		if current, loadErr := identity.LoadHomeAgentLink(root); loadErr == nil {
			result["linked"], result["nodeId"], result["keyThumbprint"] = true, current.Key.Aud, current.Key.JKT
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}
	result := agentLinkResult(answer.Link)
	result["unchanged"], result["requestSHA256"], result["moreRights"] = !answer.Changed, digest, answer.MoreRights
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}

// declaredAgentRights returns what this release lets the assistant do in every
// application it knows, installed or not, and the names of those abilities.
func declaredAgentRights() (identity.HomeAgentRights, []string, error) {
	rights, allows := identity.HomeAgentRights{}, []string{}
	err := agentsurface.EveryNodeAccess(func(useCase, alternative string, access agentsurface.NodeAccess) {
		rights[useCase+"/"+alternative] = identity.HomeAgentAppRight{Credential: access.Credential, Permissions: access.Permissions}
		for _, grant := range access.Grants {
			allows = append(allows, grant.Allows)
		}
	})
	slices.Sort(allows)
	return rights, slices.Compact(allows), err
}

// agentLinkSummary is the question. The Hub says it in the person's language
// (approvalForms in internal/identity/hub/app.js).
func agentLinkSummary(request identity.HomeAgentLinkRequest, allows []string) string {
	jkt := request.AgentEnvelope.JKT
	if len(jkt) > 12 {
		jkt = jkt[:12]
	}
	return fmt.Sprintf("Let your assistant act for you on this server and use its apps as you, now and later: %s. Also %d linked people through their own accounts (key %s, version %d)",
		strings.Join(allows, ", "), len(request.Members), jkt, request.AgentEnvelope.BindingGeneration)
}

// agentLinkRefusal names the check a request failed, so whoever dispatched it
// can say what is wrong without reading this node's output.
func agentLinkRefusal(err error) error {
	switch {
	case errors.Is(err, identity.ErrHomeAgentLinkServer):
		return actionableerror.WithDiagnostic("agent_link_server_mismatch", err)
	case errors.Is(err, identity.ErrHomeAgentLinkAccount):
		return actionableerror.WithDiagnostic("agent_link_account_unavailable", err)
	case errors.Is(err, identity.ErrHomeAgentLinkRefused):
		return actionableerror.WithDiagnostic("agent_link_request_refused", err)
	case errors.Is(err, identity.ErrHomeAgentLinkSuperseded):
		return actionableerror.WithDiagnostic("agent_link_attempt_superseded", err)
	case errors.Is(err, identity.ErrHomeEnrollmentRateLimited):
		return actionableerror.WithDiagnostic("agent_link_confirmation_limit", err)
	case errors.Is(err, identity.ErrHomeAgentLinkNobodyWaits):
		return actionableerror.WithDiagnostic("agent_link_confirmation_unavailable", err)
	case errors.Is(err, identity.ErrHomeAgentLinkAskedTooOften):
		return actionableerror.WithDiagnostic("agent_link_asked_too_often", err)
	case errors.Is(err, identity.ErrHomeAgentLinkExpired):
		return actionableerror.WithDiagnostic("agent_link_confirmation_expired", err)
	case errors.Is(err, identity.ErrHomeStepUpDenied):
		return actionableerror.WithDiagnostic("agent_link_confirmation_rejected", err)
	}
	return err
}

func runIdentityAgentLinkRemove(cmd *cobra.Command, _ []string) error {
	root := getWorkDir()
	if approved, _ := cmd.Flags().GetBool("owner-approve"); !approved {
		return errors.New("agent-link remove requires --owner-approve")
	}
	if _, err := localevidence.LoadOwnerCustody(root); err != nil {
		return errors.New("agent-link remove runs on the host that holds this node's Owner custody")
	}
	attempt, _ := cmd.Flags().GetInt64("attempt")
	removed, err := identity.RemoveHomeAgentLink(root, attempt)
	if err != nil {
		return agentLinkRefusal(err)
	}
	// The import the owner started belongs to this link.
	settlePhotoImport(cmd.Context(), root, false, 8*time.Second)
	return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"removed": removed, "linked": false})
}

func agentLinkResult(link identity.HomeAgentLink) map[string]any {
	accounts := make([]string, 0, len(link.Subjects))
	for _, subject := range link.Subjects {
		accounts = append(accounts, subject.Account)
	}
	return map[string]any{
		"linked": true, "nodeId": link.Key.Aud, "serverId": link.ServerID, "tenantId": link.TenantID,
		"keyThumbprint": link.Key.JKT, "bindingGeneration": link.Key.BindingGeneration, "accounts": accounts, "installedAt": link.InstalledAt,
	}
}
