package commands

import (
	"context"
	"errors"

	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/ownapplication"
)

func inspectLegacyPrivilegedRouteBackupStatus(ctx context.Context, workspace, spec string) (nativeV2BackupAuthority, error) {
	bridge, historical, err := inspectSourceGeneration(ctx, workspace, spec)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if !historical {
		return nativeV2BackupAuthority{}, errors.New("the retained generation has no independently attested source compiler")
	}
	state, err := readPublishedV08CheckpointState(workspace, bridge)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	authority := state.authority
	policy, err := ownapplication.ExtendBackupPolicy(workspace, authority.Policy)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	artifact, err := localbackuppolicy.ArtifactBytes(policy)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	digest, err := localbackuppolicy.Digest(artifact)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	authority.Policy, authority.PolicyArtifact, authority.PolicyDigest = policy, artifact, digest
	return authority, nil
}
