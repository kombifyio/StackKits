package stackkitmcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/extensions/coolify"
	"github.com/kombifyio/stackkits/internal/extensions/deploy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// addCoolify registers the governed Coolify Layer-3 deploy facade tools on
// StackKits MCP when Marketplace/Coolify custody is present on this node.
// All write/deploy actions stay strictly inside kombify-agent-apps with the
// least-privilege {read, write, deploy} token and fail closed on forbidden
// tools (get_logs, get_env_values, delete) or unapproved public exposure.
func (a *App) addCoolify(server *mcp.Server) {
	summary := nativehost.InspectCoolifyAgentCustody(a.opts.BaseDir)
	if !summary.Installed {
		return
	}
	server.AddTool(&mcp.Tool{
		Name:        "stackkit_coolify_describe",
		Description: "Inspect the installed optional Layer-3 Coolify kombify-agent-apps deploy contract, allowed tools, token scopes and custody readiness. Read-only and secret-free.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false)},
	}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return JSONResult(nativehost.DescribeCoolifyFacade(a.opts.BaseDir)), nil
	})

	if !a.opts.writeEnabled() || !summary.Ready {
		return
	}
	operations := nativehost.CoolifyFacadeOperations()
	enum, _ := json.Marshal(operations)
	server.AddTool(&mcp.Tool{
		Name:        "stackkit_coolify_deploy",
		Description: "Run a governed Layer-3 Coolify operation (" + strings.Join(operations, ", ") + ") strictly inside kombify-agent-apps using the node-custodied {read,write,deploy} token. Forbidden tools and unapproved new public exposure fail closed.",
		InputSchema: json.RawMessage(`{"type":"object","required":["tool"],"properties":{"tool":{"type":"string","enum":` + string(enum) + `},"resourceId":{"type":"string","maxLength":128},"resourceKind":{"type":"string","enum":["application","service"]},"origin":{"type":"string","enum":["custom","dev-git","sites-factory"]},"sourceKind":{"type":"string","enum":["git","compose"]},"name":{"type":"string","maxLength":63},"gitRepository":{"type":"string","maxLength":512},"gitBranch":{"type":"string","maxLength":128},"buildPack":{"type":"string","maxLength":64},"composeYaml":{"type":"string","maxLength":65536},"hostname":{"type":"string","maxLength":253},"exposure":{"type":"string","enum":["local","remote-private","public"]},"publicationId":{"type":"string","maxLength":128},"upstreamPort":{"type":"integer","minimum":1,"maximum":65535}},"additionalProperties":false}`),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, IdempotentHint: false, DestructiveHint: boolPtr(false), OpenWorldHint: boolPtr(false)},
	}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		var in struct {
			Tool          string `json:"tool"`
			ResourceID    string `json:"resourceId"`
			ResourceKind  string `json:"resourceKind"`
			Origin        string `json:"origin"`
			SourceKind    string `json:"sourceKind"`
			Name          string `json:"name"`
			GitRepository string `json:"gitRepository"`
			GitBranch     string `json:"gitBranch"`
			BuildPack     string `json:"buildPack"`
			ComposeYAML   string `json:"composeYaml"`
			Hostname      string `json:"hostname"`
			Exposure      string `json:"exposure"`
			PublicationID string `json:"publicationId"`
			UpstreamPort  int    `json:"upstreamPort"`
		}
		if err := json.Unmarshal(request.Params.Arguments, &in); err != nil {
			return errorToolResult(err), nil
		}
		custody, err := nativehost.LoadCoolifyAgentCustody(ctx, a.opts.BaseDir)
		if err != nil {
			return errorToolResult(err), nil
		}
		// ApprovalVerifier is intentionally nil on the MCP path so any
		// D-2026-11-20-06 human-approval-gated action (such as new public
		// exposure or unadmitted domain-bind) fails closed until an explicit
		// owner-approved flow verifies the approval token.
		exec, err := coolify.NewExecutor(coolify.ExecutorConfig{
			Endpoint:        custody.Endpoint,
			ServerUUID:      custody.ServerUUID,
			ProjectUUID:     custody.ProjectUUID,
			EnvironmentName: custody.EnvironmentName,
			AgentToken:      custody.Token,
			TokenScopes:     custody.TokenScopes,
		})
		if err != nil {
			return errorToolResult(err), nil
		}
		switch strings.ToLower(strings.TrimSpace(in.Tool)) {
		case "status":
			res, err := exec.Status(ctx, deploy.StatusRequest{ProjectID: custody.ProjectUUID, ResourceID: in.ResourceID})
			if err != nil {
				return errorToolResult(err), nil
			}
			return JSONResult(res), nil
		case "restart":
			res, err := exec.Restart(ctx, deploy.RestartRequest{ProjectID: custody.ProjectUUID, ResourceID: in.ResourceID, ResourceKind: in.ResourceKind})
			if err != nil {
				return errorToolResult(err), nil
			}
			return JSONResult(res), nil
		case "domain-bind":
			port := in.UpstreamPort
			if port == 0 {
				port = 8080
			}
			exp := deploy.ExposureZone(strings.TrimSpace(in.Exposure))
			if exp == "" {
				exp = deploy.ExposureLocal
			}
			res, err := exec.BindDomain(ctx, deploy.DomainBindRequest{
				ProjectID:    custody.ProjectUUID,
				ResourceID:   in.ResourceID,
				ResourceKind: in.ResourceKind,
				Binding: deploy.DomainBinding{
					Hostname:          in.Hostname,
					Exposure:          exp,
					PublicationID:     in.PublicationID,
					UpstreamPort:      port,
					RequireAccessGate: exp != deploy.ExposurePublic,
				},
			})
			if err != nil {
				return errorToolResult(err), nil
			}
			return JSONResult(res), nil
		case "deploy":
			var req deploy.DeployRequest
			if strings.TrimSpace(in.ResourceID) != "" && strings.TrimSpace(in.SourceKind) == "" {
				req = deploy.DeployRequest{ProjectID: custody.ProjectUUID, ResourceID: in.ResourceID}
				if strings.TrimSpace(in.Hostname) != "" {
					port := in.UpstreamPort
					if port == 0 {
						port = 8080
					}
					exp := deploy.ExposureZone(in.Exposure)
					if exp == "" {
						exp = deploy.ExposureLocal
					}
					req.Domain = &deploy.DomainBinding{
						Hostname:          in.Hostname,
						Exposure:          exp,
						PublicationID:     in.PublicationID,
						UpstreamPort:      port,
						RequireAccessGate: exp != deploy.ExposurePublic,
					}
				}
			} else if deploy.OriginKind(in.Origin) == deploy.OriginKindDevGit {
				var buildErr error
				req, _, buildErr = coolify.BuildDevGitDeployRequest(coolify.DevGitBootstrapInput{
					ProjectID:     custody.ProjectUUID,
					AppName:       in.Name,
					GitRepository: in.GitRepository,
					GitBranch:     in.GitBranch,
					BuildPack:     in.BuildPack,
					CustomDomain:  in.Hostname,
					Exposure:      deploy.ExposureZone(in.Exposure),
					PublicationID: in.PublicationID,
					UpstreamPort:  in.UpstreamPort,
				})
				if buildErr != nil {
					return errorToolResult(buildErr), nil
				}
			} else if deploy.OriginKind(in.Origin) == deploy.OriginKindSitesFactory {
				var buildErr error
				req, _, buildErr = coolify.BuildSitesFactoryDeployRequest(coolify.SitesFactoryBootstrapInput{
					ProjectID:     custody.ProjectUUID,
					SiteName:      in.Name,
					ComposeYAML:   in.ComposeYAML,
					CustomDomain:  in.Hostname,
					Exposure:      deploy.ExposureZone(in.Exposure),
					PublicationID: in.PublicationID,
					UpstreamPort:  in.UpstreamPort,
				})
				if buildErr != nil {
					return errorToolResult(buildErr), nil
				}
			} else {
				req = deploy.DeployRequest{
					ProjectID: custody.ProjectUUID,
					Source: &deploy.AppSource{
						Kind:          deploy.SourceKind(in.SourceKind),
						Origin:        deploy.OriginKindCustom,
						Name:          in.Name,
						GitRepository: in.GitRepository,
						GitBranch:     in.GitBranch,
						BuildPack:     in.BuildPack,
						ComposeYAML:   in.ComposeYAML,
					},
				}
				if strings.TrimSpace(in.Hostname) != "" {
					port := in.UpstreamPort
					if port == 0 {
						port = 8080
					}
					exp := deploy.ExposureZone(in.Exposure)
					if exp == "" {
						exp = deploy.ExposureLocal
					}
					req.Domain = &deploy.DomainBinding{
						Hostname:          in.Hostname,
						Exposure:          exp,
						PublicationID:     in.PublicationID,
						UpstreamPort:      port,
						RequireAccessGate: exp != deploy.ExposurePublic,
					}
				}
			}
			res, err := exec.Deploy(ctx, req)
			if err != nil {
				return errorToolResult(err), nil
			}
			return JSONResult(res), nil
		default:
			return errorToolResult(errors.New("unsupported coolify deploy tool")), nil
		}
	})
}

func errorToolResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}
