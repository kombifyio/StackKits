package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/extensions/coolify"
	"github.com/kombifyio/stackkits/internal/extensions/deploy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

func newCoolifyCommand() *cobra.Command {
	root := &cobra.Command{Use: "coolify", Short: "Inspect and operate the governed Coolify Layer-3 integration"}
	facade := &cobra.Command{Use: "facade", Short: "Inspect policy or execute governed kombify-agent-apps operations"}
	root.AddCommand(facade)
	scopes := []string{coolify.ScopeRead, coolify.ScopeWrite, coolify.ScopeDeploy}

	describe := &cobra.Command{
		Use:   "describe",
		Short: "Describe available Layer-3 deploy tools, token scopes and node custody readiness",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeCommandResult(cmd, "coolify facade describe", nativehost.DescribeCoolifyFacade(getWorkDir()))
		},
	}

	var (
		tool          string
		project       string
		resourceUUID  string
		resourceKind  string
		publicationID string
		customDomain  string
		exposure      string
		upstreamPort  int
		acmeResolver  string
		sourceKind    string
		originKind    string
		appName       string
		gitRepo       string
		gitBranch     string
		buildPack     string
		composeFile   string
		executeLive   bool
		ownerApprove  bool
	)

	call := &cobra.Command{
		Use:   "call",
		Short: "Evaluate policy (default) or execute an authorized kombify-agent-apps operation (--execute)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !executeLive {
				return runCoolifyFacadePolicyEval(cmd, scopes, tool, project, resourceUUID, publicationID, customDomain, exposure, upstreamPort, acmeResolver, ownerApprove)
			}
			return runCoolifyFacadeLive(cmd, coolifyFacadeLiveOptions{
				tool:          tool,
				project:       project,
				resourceUUID:  resourceUUID,
				resourceKind:  resourceKind,
				publicationID: publicationID,
				customDomain:  customDomain,
				exposure:      exposure,
				upstreamPort:  upstreamPort,
				acmeResolver:  acmeResolver,
				sourceKind:    sourceKind,
				originKind:    originKind,
				appName:       appName,
				gitRepo:       gitRepo,
				gitBranch:     gitBranch,
				buildPack:     buildPack,
				composeFile:   composeFile,
				ownerApprove:  ownerApprove,
			})
		},
	}

	call.Flags().StringVar(&tool, "tool", "", "Requested tool ("+strings.Join(nativehost.CoolifyFacadeOperations(), ", ")+")")
	call.Flags().StringVar(&project, "project", "", "Requested project name or UUID (must resolve to kombify-agent-apps)")
	call.Flags().StringVar(&resourceUUID, "resource", "", "Target resource UUID inside kombify-agent-apps")
	call.Flags().StringVar(&resourceKind, "resource-kind", "", "Resource kind (application or service)")
	call.Flags().StringVar(&publicationID, "publication-id", "", "Admitted publication ID for reversible domain-bind")
	call.Flags().StringVar(&customDomain, "domain", "", "Owner custom domain or *.kombify.me hostname (Option-A Kit-Traefik route)")
	call.Flags().StringVar(&exposure, "exposure", string(deploy.ExposureLocal), "Exposure zone: local, remote-private, or public")
	call.Flags().IntVar(&upstreamPort, "upstream-port", 8080, "Internal HTTP port served by the application inside Coolify")
	call.Flags().StringVar(&acmeResolver, "acme-resolver", "", "Kit-Traefik ACME certResolver name for public exposure (default letsencrypt)")
	call.Flags().StringVar(&sourceKind, "source-kind", "", "New app source kind for deploy: git or compose")
	call.Flags().StringVar(&originKind, "origin", string(deploy.OriginKindCustom), "Workflow origin: custom, dev-git, or sites-factory")
	call.Flags().StringVar(&appName, "name", "", "Application or site name when deploying a new resource")
	call.Flags().StringVar(&gitRepo, "git-repo", "", "Git repository URL (Dev use-case Gitea/Forgejo or explicit HTTPS/SSH repo)")
	call.Flags().StringVar(&gitBranch, "git-branch", "main", "Git branch for git-source deploys")
	call.Flags().StringVar(&buildPack, "build-pack", "nixpacks", "Coolify build pack for git-source deploys")
	call.Flags().StringVar(&composeFile, "compose-file", "", "Path to Docker Compose YAML file (Sites Factory or custom compose deploy)")
	call.Flags().BoolVar(&executeLive, "execute", false, "Execute the authorized operation against the node's loopback Coolify API")
	call.Flags().BoolVar(&ownerApprove, "owner-approve", false, "Explicit interactive owner approval for D-2026-11-20-06 gated operations (new public exposure)")
	_ = call.MarkFlagRequired("tool")
	_ = call.MarkFlagRequired("project")

	facade.PersistentFlags().Bool("json", false, "Emit machine-readable policy or execution result")
	facade.AddCommand(describe, call)
	return root
}

func runCoolifyFacadePolicyEval(cmd *cobra.Command, scopes []string, tool, project, resourceUUID, publicationID, customDomain, exposure string, upstreamPort int, acmeResolver string, ownerApprove bool) error {
	owned := map[string]string{}
	if strings.TrimSpace(resourceUUID) != "" {
		owned[strings.TrimSpace(resourceUUID)] = coolify.AgentProjectName
	}
	var verifier coolify.ApprovalVerifier
	approvalToken := ""
	if ownerApprove {
		approvalToken = "cli-owner-approved"
		verifier = coolify.ApprovalVerifierFunc(func(_ context.Context, req coolify.ApprovalVerificationRequest) error {
			if req.Token != approvalToken {
				return errors.New("owner approval token mismatch")
			}
			return nil
		})
	}
	policy, err := coolify.NewAgentFacade(coolify.AgentFacadeConfig{
		ProjectName:      coolify.AgentProjectName,
		ProjectUUID:      coolify.AgentProjectName,
		TokenScopes:      scopes,
		OwnedResources:   owned,
		ApprovalVerifier: verifier,
	})
	if err != nil {
		return err
	}
	newPublic := strings.EqualFold(strings.TrimSpace(exposure), string(deploy.ExposurePublic)) && strings.TrimSpace(publicationID) == ""
	decision, err := policy.AuthorizeContext(cmd.Context(), coolify.ToolCallRequest{
		Tool:               tool,
		ProjectUUID:        project,
		ResourceUUID:       strings.TrimSpace(resourceUUID),
		PublicationID:      strings.TrimSpace(publicationID),
		NewPublicExposure:  newPublic,
		HumanApprovalToken: approvalToken,
	})
	result := "denied"
	if err == nil && decision.Allowed {
		result = "allowed"
	}
	payload := map[string]any{
		"decision":      result,
		"approvalClass": decision.ApprovalClass,
		"governanceRef": decision.GovernanceRef,
		"reason":        decision.Reason,
	}
	if decision.RedirectHint != "" {
		payload["redirectHint"] = decision.RedirectHint
	}
	if strings.TrimSpace(customDomain) != "" {
		plan, routeErr := coolify.RenderCustomDomainRoute(deploy.DomainBinding{
			Hostname:          customDomain,
			Exposure:          deploy.ExposureZone(strings.TrimSpace(exposure)),
			PublicationID:     strings.TrimSpace(publicationID),
			UpstreamPort:      upstreamPort,
			ACMEResolver:      strings.TrimSpace(acmeResolver),
			RequireAccessGate: !strings.EqualFold(strings.TrimSpace(exposure), string(deploy.ExposurePublic)),
		}, "")
		if routeErr != nil {
			return routeErr
		}
		payload["routePreview"] = plan
	}
	return writeCommandResult(cmd, "coolify facade call", payload)
}

type coolifyFacadeLiveOptions struct {
	tool          string
	project       string
	resourceUUID  string
	resourceKind  string
	publicationID string
	customDomain  string
	exposure      string
	upstreamPort  int
	acmeResolver  string
	sourceKind    string
	originKind    string
	appName       string
	gitRepo       string
	gitBranch     string
	buildPack     string
	composeFile   string
	ownerApprove  bool
}

func runCoolifyFacadeLive(cmd *cobra.Command, opts coolifyFacadeLiveOptions) error {
	custody, err := nativehost.LoadCoolifyAgentCustody(cmd.Context(), getWorkDir())
	if err != nil {
		return err
	}
	var verifier coolify.ApprovalVerifier
	approvalToken := ""
	if opts.ownerApprove {
		approvalToken = "cli-owner-approved"
		verifier = coolify.ApprovalVerifierFunc(func(_ context.Context, req coolify.ApprovalVerificationRequest) error {
			if req.Token != approvalToken {
				return errors.New("owner approval token mismatch")
			}
			return nil
		})
	}
	exec, err := coolify.NewExecutor(coolify.ExecutorConfig{
		Endpoint:         custody.Endpoint,
		ServerUUID:       custody.ServerUUID,
		ProjectUUID:      custody.ProjectUUID,
		EnvironmentName:  custody.EnvironmentName,
		AgentToken:       custody.Token,
		TokenScopes:      custody.TokenScopes,
		ApprovalVerifier: verifier,
	})
	if err != nil {
		return err
	}
	normalizedTool := strings.ToLower(strings.TrimSpace(opts.tool))
	switch normalizedTool {
	case "status":
		res, err := exec.Status(cmd.Context(), deploy.StatusRequest{
			ProjectID:  opts.project,
			ResourceID: opts.resourceUUID,
		})
		if err != nil {
			return err
		}
		return writeCommandResult(cmd, "coolify facade call", res)

	case "restart":
		res, err := exec.Restart(cmd.Context(), deploy.RestartRequest{
			ProjectID:    opts.project,
			ResourceID:   opts.resourceUUID,
			ResourceKind: opts.resourceKind,
		})
		if err != nil {
			return err
		}
		return writeCommandResult(cmd, "coolify facade call", res)

	case "domain-bind":
		res, err := exec.BindDomain(cmd.Context(), deploy.DomainBindRequest{
			ProjectID:    opts.project,
			ResourceID:   opts.resourceUUID,
			ResourceKind: opts.resourceKind,
			Binding: deploy.DomainBinding{
				Hostname:          opts.customDomain,
				Exposure:          deploy.ExposureZone(strings.TrimSpace(opts.exposure)),
				PublicationID:     strings.TrimSpace(opts.publicationID),
				UpstreamPort:      opts.upstreamPort,
				ACMEResolver:      strings.TrimSpace(opts.acmeResolver),
				RequireAccessGate: !strings.EqualFold(strings.TrimSpace(opts.exposure), string(deploy.ExposurePublic)),
			},
			HumanApprovalToken: approvalToken,
		})
		if err != nil {
			return err
		}
		return writeCommandResult(cmd, "coolify facade call", res)

	case "deploy":
		req, err := buildLiveDeployRequest(opts, approvalToken)
		if err != nil {
			return err
		}
		res, err := exec.Deploy(cmd.Context(), req)
		if err != nil {
			return err
		}
		return writeCommandResult(cmd, "coolify facade call", res)

	default:
		// Route forbidden or unknown tools through AuthorizeRaw so the exact
		// fail-closed ADR-0054 denial / redirect hint is surfaced cleanly.
		dec, authErr := exec.AuthorizeRaw(cmd.Context(), coolify.ToolCallRequest{
			Tool:         opts.tool,
			ProjectUUID:  opts.project,
			ResourceUUID: opts.resourceUUID,
		}, nil)
		if authErr != nil {
			return fmt.Errorf("%s (%s)", dec.Reason, authErr)
		}
		return fmt.Errorf("coolify facade execute: unsupported tool %q", opts.tool)
	}
}

func buildLiveDeployRequest(opts coolifyFacadeLiveOptions, approvalToken string) (deploy.DeployRequest, error) {
	if strings.TrimSpace(opts.resourceUUID) != "" && strings.TrimSpace(opts.sourceKind) == "" {
		var dom *deploy.DomainBinding
		if strings.TrimSpace(opts.customDomain) != "" {
			dom = &deploy.DomainBinding{
				Hostname:          opts.customDomain,
				Exposure:          deploy.ExposureZone(strings.TrimSpace(opts.exposure)),
				PublicationID:     opts.publicationID,
				UpstreamPort:      opts.upstreamPort,
				ACMEResolver:      opts.acmeResolver,
				RequireAccessGate: !strings.EqualFold(strings.TrimSpace(opts.exposure), string(deploy.ExposurePublic)),
			}
		}
		return deploy.DeployRequest{
			ProjectID:          opts.project,
			ResourceID:         opts.resourceUUID,
			Domain:             dom,
			HumanApprovalToken: approvalToken,
		}, nil
	}
	switch deploy.OriginKind(strings.TrimSpace(opts.originKind)) {
	case deploy.OriginKindDevGit:
		req, _, err := coolify.BuildDevGitDeployRequest(coolify.DevGitBootstrapInput{
			ProjectID:          opts.project,
			AppName:            opts.appName,
			GitRepository:      opts.gitRepo,
			GitBranch:          opts.gitBranch,
			BuildPack:          opts.buildPack,
			CustomDomain:       opts.customDomain,
			Exposure:           deploy.ExposureZone(strings.TrimSpace(opts.exposure)),
			PublicationID:      opts.publicationID,
			UpstreamPort:       opts.upstreamPort,
			ACMEResolver:       opts.acmeResolver,
			HumanApprovalToken: approvalToken,
		})
		return req, err

	case deploy.OriginKindSitesFactory:
		raw, err := os.ReadFile(opts.composeFile)
		if err != nil {
			return deploy.DeployRequest{}, fmt.Errorf("sites factory deploy: read compose file: %w", err)
		}
		req, _, err := coolify.BuildSitesFactoryDeployRequest(coolify.SitesFactoryBootstrapInput{
			ProjectID:          opts.project,
			SiteName:           opts.appName,
			ComposeYAML:        string(raw),
			CustomDomain:       opts.customDomain,
			Exposure:           deploy.ExposureZone(strings.TrimSpace(opts.exposure)),
			PublicationID:      opts.publicationID,
			UpstreamPort:       opts.upstreamPort,
			ACMEResolver:       opts.acmeResolver,
			HumanApprovalToken: approvalToken,
		})
		return req, err
	}

	var src *deploy.AppSource
	switch deploy.SourceKind(strings.TrimSpace(opts.sourceKind)) {
	case deploy.SourceKindGit:
		src = &deploy.AppSource{
			Kind:          deploy.SourceKindGit,
			Origin:        deploy.OriginKindCustom,
			Name:          opts.appName,
			GitRepository: opts.gitRepo,
			GitBranch:     opts.gitBranch,
			BuildPack:     opts.buildPack,
		}
	case deploy.SourceKindCompose:
		raw, err := os.ReadFile(opts.composeFile)
		if err != nil {
			return deploy.DeployRequest{}, fmt.Errorf("coolify deploy: read compose file: %w", err)
		}
		src = &deploy.AppSource{
			Kind:        deploy.SourceKindCompose,
			Origin:      deploy.OriginKindCustom,
			Name:        opts.appName,
			ComposeYAML: string(raw),
		}
	default:
		return deploy.DeployRequest{}, errors.New("coolify facade deploy requires --resource <uuid> or --source-kind git|compose")
	}
	var dom *deploy.DomainBinding
	if strings.TrimSpace(opts.customDomain) != "" {
		dom = &deploy.DomainBinding{
			Hostname:          opts.customDomain,
			Exposure:          deploy.ExposureZone(strings.TrimSpace(opts.exposure)),
			PublicationID:     opts.publicationID,
			UpstreamPort:      opts.upstreamPort,
			ACMEResolver:      opts.acmeResolver,
			RequireAccessGate: !strings.EqualFold(strings.TrimSpace(opts.exposure), string(deploy.ExposurePublic)),
		}
	}
	return deploy.DeployRequest{
		ProjectID:          opts.project,
		Source:             src,
		Domain:             dom,
		HumanApprovalToken: approvalToken,
	}, nil
}
