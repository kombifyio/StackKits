package commands

import (
	"context"
	"fmt"
	"io"

	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownernotify"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	"github.com/kombifyio/stackkits/internal/stackblueprint"
)

type architectureV2VerifyReport struct {
	BlueprintConfiguration *stackblueprint.Configuration       `json:"blueprintConfiguration,omitempty"`
	SchemaVersion          string                              `json:"schemaVersion"`
	Offline                bool                                `json:"offline"`
	PlanHash               string                              `json:"planHash"`
	Apply                  architecturev2.ApplyResultSummary   `json:"apply"`
	Owner                  architectureV2OwnerVerifySummary    `json:"owner"`
	Runtime                *architectureV2RuntimeVerifySummary `json:"runtime,omitempty"`
	OpenTofuState          []opentofu.StateInspection          `json:"openTofuState,omitempty"`
	Observations           []runtimeobservation.Observation    `json:"observations"`
	Releases               []releaseindex.Receipt              `json:"releases"`
	// OwnerNotifications is set only by `verify --notify`: the delivery check
	// of every declared owner channel, or "not-configured".
	OwnerNotifications *architectureV2OwnerNotificationCheck `json:"ownerNotifications,omitempty"`
	// PhotoImport is set only while a key of an ended photo import may still be
	// in Photos, or may still appear there.
	PhotoImport string `json:"photoImport,omitempty"`
}

type architectureV2OwnerNotificationCheck struct {
	Status   string                `json:"status"`
	Receipts []ownernotify.Receipt `json:"receipts,omitempty"`
}

type architectureV2OwnerVerifySummary struct {
	OwnerRef           string `json:"ownerRef"`
	KeyID              string `json:"keyId"`
	PocketIDSubject    string `json:"pocketIdSubject"`
	OwnerBindingDigest string `json:"ownerBindingDigest"`
	// Member is set on a Fleet member host: the Apply result was signed by
	// its Home-certified member evidence key for this exact tuple.
	Member *architectureV2MemberVerifySummary `json:"member,omitempty"`
}

type architectureV2MemberVerifySummary struct {
	Binding               localevidence.LocalBinding `json:"localBinding"`
	EvidenceKeyID         string                     `json:"evidenceKeyId"`
	CertificateValidUntil string                     `json:"certificateValidUntil"`
	// Identity is set on the Cloud member of a Modern Homelab.
	Identity *architectureV2MemberIdentitySummary `json:"identity,omitempty"`
}

// architectureV2RuntimeVerifySummary counts the core project and every
// applied standalone Compose workload of the local host together; ProjectRef
// names the core project and Workloads carry the add-on projects.
type architectureV2RuntimeVerifySummary struct {
	ExecutionMode string                                `json:"executionMode"`
	Live          bool                                  `json:"live"`
	ProjectRef    string                                `json:"projectRef,omitempty"`
	Status        string                                `json:"status"`
	ServiceCount  int                                   `json:"serviceCount"`
	ProbeCount    int                                   `json:"probeCount"`
	Workloads     []architectureV2WorkloadVerifySummary `json:"workloads,omitempty"`
	// FederationLink is set by the live Verify of a Modern Homelab node.
	FederationLink *nativehost.FederationLinkVerification `json:"federationLink,omitempty"`
	// FederationContracts lists the federation policy, cross-site backup and
	// bridge observability owners of every node: this node's as checked, the
	// other server's as its responsibility.
	FederationContracts []nativehost.FederationContractObservation `json:"federationContracts,omitempty"`
	// ModernOwners lists the control agent, private remote access and
	// publication of a Modern Homelab per node.
	ModernOwners []architectureV2ModernOwnerSummary `json:"modernOwners,omitempty"`
	cloud        *nativehost.CloudCoreVerifyObservation
}

// architectureV2WorkloadVerifySummary is one applied add-on workload running
// as its own Compose project beside the core. Its one probe is the entry
// component's route health check.
type architectureV2WorkloadVerifySummary struct {
	WorkloadRef  string                                        `json:"workloadRef"`
	ProjectRef   string                                        `json:"projectRef"`
	Status       string                                        `json:"status"`
	ServiceCount int                                           `json:"serviceCount"`
	ProbeCount   int                                           `json:"probeCount"`
	Components   []nativehost.SelectedPaaSComponentObservation `json:"components"`
}

// verifyArchitectureV2AppliedWorkloads observes every standalone Compose
// workload the applied request placed on this host and folds it into the
// runtime summary. A workload whose container is missing, stopped or unhealthy
// fails the verification naming the workload, project and component.
func verifyArchitectureV2AppliedWorkloads(
	ctx context.Context,
	workspaceRoot string,
	appliedRequest runtimeexecutor.ExecutionRequest,
	localBinding localevidence.LocalBinding,
	runtime *architectureV2RuntimeVerifySummary,
) error {
	if len(appliedRequest.RuntimeTargets) == 0 {
		return nil
	}
	binding := nativehost.LocalTargetBinding{
		SiteRef: localBinding.SiteRef, NodeRef: localBinding.NodeRef, ExecutionChannelRef: localBinding.ChannelRef,
	}
	// The same standalone Compose owner Apply used observes the projects.
	operations, err := nativehost.NewOSStandaloneComposeWorkloadOperations(workspaceRoot)
	if err != nil {
		return err
	}
	observations, err := nativehost.VerifyAppliedStandaloneComposeWorkloads(ctx, appliedRequest, binding, operations)
	if err != nil {
		return err
	}
	// Coolify API workloads have no OpenTofu root; the Coolify owner observes
	// their containers, images and route the same way.
	coolifyOperations, err := nativehost.NewOSCoolifyWorkloadOperations(workspaceRoot)
	if err != nil {
		return err
	}
	coolifyObservations, err := nativehost.VerifyAppliedCoolifyWorkloads(ctx, appliedRequest, binding, coolifyOperations)
	if err != nil {
		return err
	}
	observations = append(observations, coolifyObservations...)
	for _, observation := range observations {
		runtime.Workloads = append(runtime.Workloads, architectureV2WorkloadVerifySummary{
			WorkloadRef: observation.WorkloadRef, ProjectRef: observation.ProjectRef, Status: observation.Status,
			ServiceCount: len(observation.Components), ProbeCount: 1,
			Components: append([]nativehost.SelectedPaaSComponentObservation(nil), observation.Components...),
		})
		runtime.ServiceCount += len(observation.Components)
		runtime.ProbeCount++
	}
	return nil
}

func printArchitectureV2VerifyReport(w io.Writer, report architectureV2VerifyReport) error {
	status := "success"
	if architectureV2HTTPProbeFailed(report.Observations) || architectureV2ModernVerifyFailure(report) != nil {
		status = "failed"
	}
	if _, err := fmt.Fprintf(w, "Architecture v2 verify: %s\nPlan: %s\nApply result: %s\nApply evidence: %s\nOwner: %s (%s)\n",
		status,
		report.PlanHash, report.Apply.ResultHash, report.Apply.EvidenceBundleHash,
		report.Owner.OwnerRef, report.Owner.PocketIDSubject); err != nil {
		return err
	}
	for _, receipt := range report.Releases {
		if _, err := fmt.Fprintf(w, "Release: %s %s (%s, %s/%s)\n",
			receipt.Kit, receipt.Version, receipt.Channel, receipt.Platform.OS, receipt.Platform.Arch); err != nil {
			return err
		}
	}
	if check := report.OwnerNotifications; check != nil {
		if _, err := fmt.Fprintf(w, "Owner notifications: %s\n", check.Status); err != nil {
			return err
		}
		for _, receipt := range check.Receipts {
			if _, err := fmt.Fprintf(w, "  %s (%s): %s\n", receipt.Channel, receipt.Type, receipt.Result); err != nil {
				return err
			}
		}
	}
	if report.PhotoImport != "" {
		line := "Photo import: the key of an ended import may still be in Photos. The next Apply removes it."
		if report.PhotoImport == photoImportKeyUnanswered {
			line = "Photo import: Photos never answered the making of a key. Every Apply and Verify looks for it and removes it."
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	if member := report.Owner.Member; member != nil && member.Identity != nil {
		if _, err := fmt.Fprintf(w, "Sign-in from Home: %s\n", member.Identity.describe()); err != nil {
			return err
		}
	}
	if report.Offline {
		_, err := fmt.Fprintln(w, "Runtime probes: skipped (offline)")
		return err
	}
	if report.Runtime == nil {
		return nil
	}
	if _, err := fmt.Fprintf(w, "Runtime: %s (%d services, %d probes)\n",
		report.Runtime.Status, report.Runtime.ServiceCount, report.Runtime.ProbeCount); err != nil {
		return err
	}
	for _, workload := range report.Runtime.Workloads {
		if _, err := fmt.Fprintf(w, "Workload %s: %s (%s, %d services, %d probes)\n",
			workload.WorkloadRef, workload.Status, workload.ProjectRef, workload.ServiceCount, workload.ProbeCount); err != nil {
			return err
		}
		for _, component := range workload.Components {
			if component.Reason == "" {
				continue
			}
			if _, err := fmt.Fprintf(w, "  %s: %s (%s)\n", component.ID, component.Status, component.Reason); err != nil {
				return err
			}
		}
	}
	if link := report.Runtime.FederationLink; link != nil {
		if _, err := fmt.Fprintf(w, "Inter-site link: %s (configuration %s, handshake %s, relay %s)\n",
			link.Status, link.Configuration, link.Handshake, link.Relay); err != nil {
			return err
		}
		if link.Message != "" {
			if _, err := fmt.Fprintf(w, "  %s\n", link.Message); err != nil {
				return err
			}
		}
	}
	for _, contract := range report.Runtime.FederationContracts {
		if _, err := fmt.Fprintf(w, "Federation %s on %s/%s: %s (%s)\n",
			contract.Owner, contract.SiteRef, contract.NodeRef, contract.Status, contract.Message); err != nil {
			return err
		}
	}
	for _, owner := range report.Runtime.ModernOwners {
		if _, err := fmt.Fprintf(w, "Modern %s on %s/%s: %s (%s)\n",
			owner.Owner, owner.SiteRef, owner.NodeRef, owner.Status, owner.Message); err != nil {
			return err
		}
	}
	return nil
}
