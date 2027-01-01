package commands

import (
	"fmt"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/spf13/cobra"
)

// This declaration is part of the released executable. Consumers inspect the
// exact authenticated binary, rather than trusting a mutable sidecar.
const binaryCapabilityManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.verify.expected-plan-hash.v1"]}:end-stackkit.binary-capabilities`

// Service control checks the signed desired state under the mutation lock.
// The restart primitive hash alone does not distinguish older executables.
const serviceOwnerStopManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.service.restart-respects-stop.v1"]}:end-stackkit.binary-capabilities`

// rilPrimitiveCapabilityManifest declares that every executor-bound command
// (verify, service start/stop/restart, application control, upgrade, backup
// status and run) refuses a different
// --expected-ril-primitive-hash for its own primitive. The per-primitive
// markers carry the hashes.
const rilPrimitiveCapabilityManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.ril-primitive-hash.v2"]}:end-stackkit.binary-capabilities`

// Service restart can resolve to an adopted application. Its lifecycle
// checks the signed stop receipt and the container's actual power state.
const adoptedOwnerStopManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.adoption.restart-respects-stop.v1"]}:end-stackkit.binary-capabilities`

// Candidate validation reports the same typed issues and hashes as Apply's resolver.
const candidateValidationManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.resolve.candidate-result.v2"]}:end-stackkit.binary-capabilities`

// The owner can prove a login of their own with `host security confirm-access`,
// and the host evidence answers for the approval it names.
const confirmAccessManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.host.confirm-access.v1"]}:end-stackkit.binary-capabilities`

// The household user commands take APP.at-home: an app that opens on a device
// once it was connected in the home network.
const householdAtHomeManifest = `stackkit.binary-capabilities/v1:{"capabilities":["stackkit.household.at-home.v1"]}:end-stackkit.binary-capabilities`

func init() {
	rootCmd.AddCommand(&cobra.Command{Use: "binary-capabilities", Short: "Print capabilities implemented by this executable", Args: cobra.NoArgs, Run: func(cmd *cobra.Command, _ []string) {
		fmt.Fprintln(cmd.OutOrStdout(), binaryCapabilityManifest)
		fmt.Fprintln(cmd.OutOrStdout(), serviceOwnerStopManifest)
		fmt.Fprintln(cmd.OutOrStdout(), rilPrimitiveCapabilityManifest)
		for _, marker := range architecturev2.ProductRILPrimitiveMarkersV2 {
			fmt.Fprintln(cmd.OutOrStdout(), marker)
		}
		fmt.Fprintln(cmd.OutOrStdout(), adoptedOwnerStopManifest)
		fmt.Fprintln(cmd.OutOrStdout(), candidateValidationManifest)
		fmt.Fprintln(cmd.OutOrStdout(), confirmAccessManifest)
		fmt.Fprintln(cmd.OutOrStdout(), householdAtHomeManifest)
	}})
}
