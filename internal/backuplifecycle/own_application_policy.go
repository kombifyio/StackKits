package backuplifecycle

import (
	"bytes"
	"path/filepath"
	"slices"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// OwnApplicationPolicyExtension names the backup policy in force when it is
// exactly the rendered one plus the owner's own applications: its artifact
// digest and the data volumes of those applications. Snapshots and restores of
// such a home carry that digest, while Plan and manifest know only the
// rendered policy. Every other state returns no extension, so a comparison
// against the rendered digest keeps refusing it.
func OwnApplicationPolicyExtension(workspaceRoot string, rendered []byte) (string, []string) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return "", nil
	}
	configuration, err := (&Service{workspaceRoot: absolute}).loadConfiguration()
	if err != nil {
		return "", nil
	}
	artifact, err := localbackuppolicy.ArtifactBytes(configuration.Policy)
	if err != nil || digestBytes(artifact) != configuration.PolicyArtifactDigest {
		return "", nil
	}
	configured, volumes, err := configuration.Policy.WithoutOwnApplications()
	if err != nil || len(volumes) == 0 {
		return "", nil
	}
	policy, err := localbackuppolicy.Decode(rendered)
	if err != nil {
		return "", nil
	}
	// Both sides pass through the same projection, so only a real difference
	// between the rendered and the configured policy remains.
	policy, renderedOwn, err := policy.WithoutOwnApplications()
	if err != nil || len(renderedOwn) != 0 {
		return "", nil
	}
	want, wantErr := localbackuppolicy.ArtifactBytes(policy)
	got, gotErr := localbackuppolicy.ArtifactBytes(configured)
	if wantErr != nil || gotErr != nil || !bytes.Equal(want, got) {
		return "", nil
	}
	slices.Sort(volumes)
	return configuration.PolicyArtifactDigest, volumes
}
