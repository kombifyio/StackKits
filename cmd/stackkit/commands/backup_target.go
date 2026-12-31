package commands

import (
	"context"
	"errors"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/spf13/cobra"
)

func init() { backupCmd.AddCommand(newBackupTargetCommand()) }

func newBackupTargetCommand() *cobra.Command {
	target := &cobra.Command{Use: "target", Short: "Bind an owner-supplied S3 target to the generated backup policy", Args: cobra.NoArgs}
	importCommand := &cobra.Command{Use: "import", Short: "Import encrypted S3 custody from JSON on stdin", Long: "Import JSON fields endpoint, bucket, prefix, region, accessKeyId, secretAccessKey and passphrase from stdin. The passphrase is a string for an existing Kopia repository. Only opaque target references are printed. A store the owner names needs a prefix and is tried first: one small object is written, read back and deleted below the prefix, and a store that fails is not imported. This does not create a bucket. A sealed delivery was tried by whoever sealed it.\n\nWith the field copyPolicy ({\"retention\":{\"keepDaily\":7,\"keepWeekly\":4,\"keepMonthly\":0,\"keepYearly\":0},\"photos\":false}) the store is attached to the running server without a StackSpec capability: every backup run then copies there and keeps that many copies. An empty passphrase uses the server's own key; from then on the server refuses a passphrase of a provider. A joined server, including the Cloud server of a Modern Homelab, seals that key to Home's recovery key from the Owner-signed statement. A later import replaces the store or its policy.", Args: cobra.NoArgs, Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Example: `  # Import the S3 target from a private JSON file with the fields listed above
  stackkit backup target import --owner-approve < s3-target.json`}
	approved := false
	importCommand.Flags().BoolVar(&approved, "owner-approve", false, "Authorize this exact local backup target")
	var rebind bool
	var candidateDigest string
	importCommand.Flags().BoolVar(&rebind, "rebind", false, "Renew Plan/source authority while preserving the existing target and credentials")
	importCommand.Flags().StringVar(&candidateDigest, "candidate-digest", "", "Exact sha256 digest of the installed StackKits release candidate")
	var sealed bool
	var tenantRef string
	importCommand.Flags().BoolVar(&sealed, "sealed", false, "Read a sealed host delivery envelope on stdin instead of plain JSON")
	importCommand.Flags().StringVar(&tenantRef, "tenant-ref", "", "Tenant the sealed delivery must be addressed to (required with --sealed)")
	importCommand.RunE = func(cmd *cobra.Command, _ []string) error {
		return runBackupTargetImport(cmd, approved, rebind, candidateDigest, sealedImport{enabled: sealed, tenantRef: tenantRef})
	}
	var challenge string
	recipient := &cobra.Command{Use: "recipient", Short: "Prove this node's sealed-delivery recipient key", Long: "Creates this node's separate encryption recipient key once and prints a statement, signed by the local Owner key, that binds the public key to this Site and node and answers the caller's challenge. The private key never leaves local custody. A delivering authority seals backup target material to this key; import it with `backup target import --sealed`.", Args: cobra.NoArgs, Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Example: `  stackkit backup target recipient --challenge "$CHALLENGE" --owner-approve`}
	recipientApproved := false
	recipientSourceGeneration := false
	recipient.Flags().StringVar(&challenge, "challenge", "", "Fresh value from the delivering authority that the statement must echo")
	recipient.Flags().BoolVar(&recipientApproved, "owner-approve", false, "Authorize this node's recipient key")
	recipient.Flags().BoolVar(&recipientSourceGeneration, "source-generation", false, "Verify the retained generation with its installed attested source before same-custody renewal")
	recipient.RunE = func(cmd *cobra.Command, _ []string) error {
		if !recipientApproved {
			return errors.New("backup target recipient requires --owner-approve")
		}
		if cloudMemberSigner(getWorkDir()) {
			// The Cloud member of a Modern Homelab: its statement is signed
			// by its member key and countersigned by Home. A missing, expired
			// or foreign certificate is refused before any statement is made.
			if err := requireCurrentMemberCertificate(getWorkDir()); err != nil {
				return err
			}
			return withLifecycleMutation(getWorkDir(), "backup target recipient", func() error {
				statement, err := nodeRecipientStatement(getWorkDir(), challenge, time.Now().UTC())
				if err != nil {
					return err
				}
				return writeCommandResult(cmd, cmd.CommandPath(), statement)
			})
		}
		if recipientSourceGeneration {
			return withLifecycleMutation(getWorkDir(), "backup target recipient", func() error {
				_, historical, err := inspectSourceGeneration(cmd.Context(), getWorkDir(), specFile)
				if err != nil {
					return err
				}
				if !historical {
					if _, err := inspectNativeV2GeneratedAuthority(cmd.Context(), getWorkDir(), specFile); err != nil {
						return err
					}
				}
				statement, err := backupcustody.RecipientStatement(getWorkDir(), challenge, time.Now().UTC())
				if err != nil {
					return err
				}
				return writeCommandResult(cmd, cmd.CommandPath(), statement)
			})
		}
		generated, err := inspectNativeV2GeneratedAuthority(admitModernHomeBackup(cmd.Context()), getWorkDir(), specFile)
		if err != nil {
			return err
		}
		return withLifecycleMutation(generated.WorkspaceRoot, "backup target recipient", func() error {
			statement, err := backupcustody.RecipientStatement(generated.WorkspaceRoot, challenge, time.Now().UTC())
			if err != nil {
				return err
			}
			return writeCommandResult(cmd, cmd.CommandPath(), statement)
		})
	}
	status := &cobra.Command{Use: "status", Short: "Verify local target custody without contacting S3", Args: cobra.NoArgs, Annotations: map[string]string{noDeployObservabilityAnnotation: "true"}, Example: `  # Confirm the imported target custody is intact
  stackkit backup target status`, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := requireCurrentMemberCertificate(getWorkDir()); err != nil {
			return err
		}
		authority, root, _, err := inspectBackupTargetAuthority(admitModernHomeBackup(cmd.Context()))
		if err != nil {
			attached, attachedErr := backupcustody.LoadAttachedS3Target(getWorkDir())
			backupcustody.Clear(attached.Material.Passphrase)
			if errors.Is(attachedErr, backupcustody.ErrMissing) {
				return err
			}
			if attachedErr != nil {
				return attachedErr
			}
			return writeAttachedTargetSummary(cmd, attached)
		}
		material, err := backupcustody.LoadS3Target(root, authority)
		backupcustody.Clear(material.Passphrase)
		if err != nil {
			return err
		}
		return writeBackupTargetSummary(cmd, authority)
	}}
	target.AddCommand(importCommand, recipient, status, newBackupTargetCopyCommand(), newBackupTargetRestoreCommand(), newBackupTargetOpenKeyCommand())
	cleanUpOnInterrupt(target)
	return target
}

func writeBackupTargetSummary(cmd *cobra.Command, authority backupcustody.S3TargetAuthority) error {
	return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"state": "custodied", "backupTargetRef": authority.Binding.BackupTargetRef, "custodyAttestationRef": authority.Binding.CustodyAttestationRef})
}

func inspectBackupTargetAuthority(ctx context.Context) (backupcustody.S3TargetAuthority, string, string, error) {
	generated, digest, err := inspectBackupTargetSource(ctx)
	if err != nil {
		return backupcustody.S3TargetAuthority{}, "", "", err
	}
	var result backupcustody.S3TargetAuthority
	for _, binding := range generated.Plan.ApplyRequirements().BackupTargetBindings {
		if binding.SiteRef == generated.Owner.Binding.SiteRef && len(binding.TargetNodeRefs) == 1 && binding.TargetNodeRefs[0] == generated.Owner.Binding.NodeRef {
			if result.SourceDigest != "" {
				return backupcustody.S3TargetAuthority{}, "", "", errors.New("backup target authority is ambiguous")
			}
			result = backupcustody.S3TargetAuthority{Binding: binding, SourceDigest: digest}
		}
	}
	if result.SourceDigest == "" {
		return backupcustody.S3TargetAuthority{}, "", "", errors.New("backup target requires an exact external backup target binding in the generated Plan")
	}
	return result, generated.WorkspaceRoot, generated.OutputRoot, nil
}

func inspectBackupTargetSource(ctx context.Context) (nativeV2AppliedAuthority, string, error) {
	generated, err := inspectNativeV2GeneratedAuthority(ctx, getWorkDir(), specFile)
	if err != nil {
		return nativeV2AppliedAuthority{}, "", err
	}
	_, artifact, err := nativeV2BackupPolicyRequirement(generated.Plan, generated.Owner.Binding.SiteRef, generated.Owner.Binding.NodeRef)
	if err != nil {
		return nativeV2AppliedAuthority{}, "", err
	}
	root, err := confinedfs.Open(generated.WorkspaceRoot)
	if err != nil {
		return nativeV2AppliedAuthority{}, "", err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return nativeV2AppliedAuthority{}, "", err
	}
	defer tx.Close()
	_, _, policy, err := readNativeV2BackupPolicyForArtifact(tx, generated.Manifest, artifact.ID)
	if err != nil {
		return nativeV2AppliedAuthority{}, "", err
	}
	if policy.Source.CoreModuleRef != "stackkits-cloud-core-standalone-runtime" {
		return nativeV2AppliedAuthority{}, "", errors.New("backup target requires the Cloud standalone source policy")
	}
	digest, err := localbackuppolicy.SourceDigest(policy.SourceProjection())
	if err != nil {
		return nativeV2AppliedAuthority{}, "", err
	}
	return generated, digest, nil
}
