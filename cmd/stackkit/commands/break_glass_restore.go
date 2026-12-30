package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketidruntime"
	"github.com/spf13/cobra"
)

func newBreakGlassRestoreCommand() *cobra.Command {
	var approved, asJSON, nothingRemoved bool
	var from, keyFile string
	command := &cobra.Command{
		Use:   "restore",
		Short: "Restore a recovery set onto a replacement Authority",
		Long: `Restore a recovery set onto a replacement Authority. Run it in the
workspace directory of the new host before generate and apply: it verifies
the whole set with the recovery key, fills fresh Docker volumes for the
Pocket ID and step-ca databases, and installs the identity custody. The
identity origin stays the same (the Pocket ID host is the passkey relying
party), so the Owner's passkey keeps working. The set cannot know a device
or a person removed after it was written. Every device therefore enrolls again
at home with its owner's passkey, and every other person stays suspended until
the Owner re-admits them (stackkit user activate <username> --owner-approve).
--nothing-removed-since keeps devices and people as they were in the set. The
key is read from --key-file or standard input, never from an argument.`,
		Example: `  # Restore, then roll the Authority out again from the same StackSpec
  stackkit break-glass restore --from break-glass-main.age --owner-approve
  stackkit secrets materialize && stackkit generate && stackkit apply`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved {
				return errors.New("break-glass restore requires --owner-approve")
			}
			if from == "" {
				return errors.New("break-glass restore requires --from <recovery set>")
			}
			key, err := readRecoverySecret(cmd, keyFile, "Recovery key: ")
			if err != nil {
				return err
			}
			root := getWorkDir()
			var manifest identity.RecoverySetManifest
			err = withLifecycleMutation(root, "break-glass restore", func() error {
				file, err := os.Open(from) // #nosec G304 -- The operator explicitly selects the local recovery set or private credential file.
				if err != nil {
					return err
				}
				defer func() { _ = file.Close() }()
				restore, err := identity.OpenRecoverySet(root, file, key)
				if err != nil {
					return err
				}
				defer func() { _ = restore.Close() }()
				// Every volume must be placeable before custody changes; custody
				// install is repeatable for the same Owner, and a failed volume
				// placement leaves no volume behind.
				if _, err := recoveryDocker(cmd.Context(), "volume", "ls", "-q"); err != nil {
					return fmt.Errorf("the restore needs a running Docker on this server; install Docker and run it again: %w", err)
				}
				for _, volume := range restore.Manifest.Volumes {
					if err := requireFreshRecoveryVolume(cmd.Context(), volume); err != nil {
						return err
					}
				}
				if err := restore.InstallCustody(); err != nil {
					return err
				}
				if !nothingRemoved {
					if err := restore.EndDevices(time.Now()); err != nil {
						return fmt.Errorf("end the restored devices: %w", err)
					}
				}
				var filled []string
				for _, volume := range restore.Manifest.Volumes {
					mountpoint, err := freshRecoveryVolume(cmd.Context(), volume)
					if err == nil {
						err = restore.PlaceVolume(volume.Name, mountpoint)
					}
					if err == nil && volume.Name == identity.RecoveryVolumePocketID && !nothingRemoved {
						err = suspendRestoredAccounts(cmd.Context(), root, mountpoint)
					}
					if mountpoint != "" {
						filled = append(filled, volume.DockerVolume)
					}
					if err != nil {
						// A half-restored database must never start, and the
						// next attempt needs every volume fresh.
						err = fmt.Errorf("restore volume %s: %w", volume.DockerVolume, err)
						for _, name := range filled {
							if _, removeErr := recoveryDocker(context.WithoutCancel(cmd.Context()), "volume", "rm", name); removeErr != nil {
								err = fmt.Errorf("%w; remove the volume %s before the next attempt", err, name)
							}
						}
						return err
					}
				}
				manifest = restore.Manifest
				return nil
			})
			if err != nil {
				return err
			}
			nextSteps := []string{"stackkit secrets materialize", "stackkit generate", "stackkit apply"}
			if !nothingRemoved {
				nextSteps = append(nextSteps, "enroll an Owner device at home, which approves the next steps",
					"stackkit user activate <username> --owner-approve for each person who still belongs to the household (add --approve-expired-reissue if their prior activation link expired after 24h); their devices enroll again at home")
			}
			nextSteps = append(nextSteps, "stackkit break-glass code --owner-approve", "stackkit break-glass write")
			result := map[string]any{"ownerRef": manifest.OwnerRef, "identityOrigin": manifest.IdentityOrigin, "site": manifest.SiteRef, "node": manifest.NodeRef, "createdAt": manifest.CreatedAt,
				"nextSteps": nextSteps}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}
			cmd.Printf("Restored the identity custody of %s from the set of %s.\n", manifest.IdentityOrigin, manifest.CreatedAt.Format(time.RFC3339))
			cmd.Println("Next: stackkit secrets materialize && stackkit generate && stackkit apply (with the same StackSpec and domain).")
			if !nothingRemoved {
				cmd.Println("Then enroll an Owner device at home; it approves the next steps. Re-admit each person who still belongs to")
				cmd.Println("the household (stackkit user activate <username> --owner-approve; add --approve-expired-reissue if their prior")
				cmd.Println("activation link expired after 24h); their devices enroll again at home.")
			}
			cmd.Println("Last, issue a new recovery code (stackkit break-glass code --owner-approve; the restored one counts as used)")
			cmd.Println("and write a new set (stackkit break-glass write).")
			return nil
		},
	}
	command.Flags().BoolVar(&approved, "owner-approve", false, "Authorize installing the restored identity custody")
	command.Flags().StringVar(&from, "from", "", "Path of the recovery set (break-glass-<node>.age)")
	command.Flags().BoolVar(&nothingRemoved, "nothing-removed-since", false, "Confirm that no device and no person was removed after the set was written, and keep all of them")
	command.Flags().StringVar(&keyFile, "key-file", "", "Read the recovery key from this file instead of standard input")
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}

func suspendRestoredAccounts(ctx context.Context, root, pocketIDData string) error {
	binding, err := localevidence.LoadOwnerRuntimeBinding(root)
	if err != nil {
		return fmt.Errorf("read the restored Owner account: %w", err)
	}
	_, err = pocketidruntime.SuspendRestoredAccounts(ctx, pocketIDData, binding.PocketIDSubject)
	return err
}

// requireFreshRecoveryVolume refuses a restore onto a volume that already
// holds data or that a container mounts; an absent volume is fine.
func requireFreshRecoveryVolume(ctx context.Context, volume identity.RecoverySetVolume) error {
	info, exists, err := recoveryVolume(ctx, volume.DockerVolume)
	if err != nil || !exists {
		return err
	}
	if err := requireUnusedRecoveryVolume(ctx, info, volume.DockerVolume); err != nil {
		return err
	}
	entries, err := os.ReadDir(info.Mountpoint)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("the volume %s already holds data; remove it (docker volume rm %s) and retry", volume.DockerVolume, volume.DockerVolume)
	}
	return nil
}

// recoveryVolume reads a volume and says whether it exists. A failed inspection
// alone does not mean that it is absent: Docker may be busy, and creating a volume
// that exists answers with the one a running home may use.
func recoveryVolume(ctx context.Context, name string) (docker.VolumeInfo, bool, error) {
	info, inspectErr := docker.NewLocalClient().InspectVolume(ctx, name)
	if inspectErr == nil {
		return info, true, nil
	}
	names, err := recoveryDocker(ctx, "volume", "ls", "-q")
	if err == nil && slices.Contains(strings.Fields(string(names)), name) {
		err = inspectErr
	}
	if err != nil {
		return docker.VolumeInfo{}, false, fmt.Errorf("docker does not say what the volume %s holds; run the command again: %w", name, err)
	}
	return docker.VolumeInfo{}, false, nil
}

// requireUnusedRecoveryVolume accepts a local volume that no container mounts.
func requireUnusedRecoveryVolume(ctx context.Context, info docker.VolumeInfo, name string) error {
	if info.Driver != "local" || info.Mountpoint == "" {
		return fmt.Errorf("the volume %s is not a local Docker volume", name)
	}
	users, err := recoveryDocker(ctx, "ps", "-a", "--format", "{{.Names}}", "--filter", "volume="+name)
	if err != nil {
		return err
	}
	if names := strings.Fields(string(users)); len(names) != 0 {
		return fmt.Errorf("the volume %s is mounted by the container %s; restore onto a server without a home, or remove that container", name, strings.Join(names, ", "))
	}
	return nil
}

// freshRecoveryVolume returns the mountpoint of an empty Docker volume for a
// restored set volume, creating it with the compose labels the kit's project
// adopts.
func freshRecoveryVolume(ctx context.Context, volume identity.RecoverySetVolume) (string, error) {
	if err := requireFreshRecoveryVolume(ctx, volume); err != nil {
		return "", err
	}
	project := strings.TrimSuffix(volume.DockerVolume, "_"+volume.Name)
	client := docker.NewLocalClient()
	info, err := client.InspectVolume(ctx, volume.DockerVolume)
	if err != nil {
		if _, createErr := recoveryDocker(ctx, "volume", "create",
			"--label", "com.docker.compose.project="+project, "--label", "com.docker.compose.volume="+volume.Name, volume.DockerVolume); createErr != nil {
			return "", createErr
		}
		if info, err = client.InspectVolume(ctx, volume.DockerVolume); err != nil {
			return "", err
		}
	}
	return info.Mountpoint, nil
}
