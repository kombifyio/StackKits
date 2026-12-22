package commands

import (
	"context"
	"fmt"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/spf13/cobra"
)

func newIdentityJoinAppCommand() *cobra.Command {
	app := &cobra.Command{
		Use:   "app",
		Short: "Register the applications of a joined server that sign people in themselves at the Authority",
		Long: "A joined server runs no Pocket ID, so the Authority registers the sign-in of its applications. The joined server " +
			"writes one signed request for all of them, the Owner approves it with a passkey step-up at the Authority, and the " +
			"joined server binds the answer. Both documents may be carried by anyone: each secret is sealed to a key that never " +
			"leaves the joined server. Repeat the three steps when an application or its address is added or removed: the " +
			"request lists every application, and one that is no longer listed loses its sign-in.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	app.AddCommand(newIdentityJoinAppRequestCommand(), newIdentityJoinAppRegisterCommand(), newIdentityJoinAppBindCommand())
	return app
}

func newIdentityJoinAppRequestCommand() *cobra.Command {
	var out string
	var rotate bool
	command := &cobra.Command{
		Use:   "request",
		Short: "On a joined server: write the sign-in request for the applications of the generated plan",
		Long: "Reads the current generated plan, so run stackkit generate first. An application keeps the secret it has; " +
			"--rotate asks for new ones, and the earlier secrets end when the Authority registers the request. The request is " +
			"valid for one hour and replaces an open one.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			return withLifecycleMutation(root, "identity join app request", func() error {
				current, err := inspectNativeV2GeneratedAuthority(cmd.Context(), root, specFile)
				if err != nil {
					return err
				}
				bundles, err := restoreactivation.NodeApplicationBundles(current.WorkspaceRoot, current.Owner.Binding.SiteRef, current.Owner.Binding.NodeRef, current.Plan, current.Manifest)
				if err != nil {
					return err
				}
				request, applications, code, err := identity.RequestHomeJoinedApps(current.WorkspaceRoot, bundles, rotate, time.Now())
				if err != nil {
					return err
				}
				if err := writeIdentityJoinDocument(cmd, out, request); err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.ErrOrStderr(), "Sign-in request %s for %d application(s). Approve it at the Authority only when the Hub shows this same code.\n", code, len(applications))
				if err != nil || out == "" {
					return err
				}
				return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{"requested": applications, "code": code, "out": out})
			})
		},
	}
	command.Flags().BoolVar(&rotate, "rotate", false, "Ask for a new secret for every application")
	command.Flags().StringVar(&out, "out", "", "Write the request to this file instead of standard output")
	return command
}

func newIdentityJoinAppRegisterCommand() *cobra.Command {
	var requestFile, out string
	command := &cobra.Command{
		Use:   "register",
		Short: "At the Authority: register a joined server's applications with the Owner's passkey; secrets leave sealed only",
		Long: "Admits only a request signed by a current joined server, with addresses inside the names the Owner approved for " +
			"it. After the Owner approved exactly this request in the Hub, the Authority's Pocket ID registers each application " +
			"under the same groups as on this server and deletes the clients of applications the request no longer lists.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(requestFile)
			if err != nil {
				return err
			}
			root := getWorkDir()
			answer, result, err := identity.RegisterHomeJoinedApps(commandContext(cmd), root, raw, func(ctx context.Context, action identity.HomeStepUpAction, summary string) error {
				return awaitIdentityOwnerStepUp(ctx, cmd, root, action, summary)
			}, time.Now)
			if err != nil {
				return err
			}
			if err := writeIdentityJoinDocument(cmd, out, answer); err != nil || out == "" {
				return err
			}
			return writeDeviceJSON(cmd.OutOrStdout(), result)
		},
	}
	command.Flags().StringVar(&requestFile, "request", "", "The request ("+identity.HomeJoinAppsRequestSchema+") the joined server wrote")
	command.Flags().StringVar(&out, "out", "", "Write the sealed clients to this file instead of standard output")
	_ = command.MarkFlagRequired("request")
	return command
}

func newIdentityJoinAppBindCommand() *cobra.Command {
	var clientsFile string
	command := &cobra.Command{
		Use:   "bind",
		Short: "On a joined server: take the registered sign-in of its applications into custody",
		Long: "Admits only the Authority's answer to this server's open request, once. Run stackkit apply afterwards: it " +
			"configures the applications with their sign-in.",
		SilenceUsage: true, SilenceErrors: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := readIdentityJoinFile(clientsFile)
			if err != nil {
				return err
			}
			root := getWorkDir()
			return withLifecycleMutation(root, "identity join app bind", func() error {
				bound, err := identity.BindHomeJoinedApps(root, raw, time.Now())
				if err != nil {
					return err
				}
				return writeDeviceJSON(cmd.OutOrStdout(), map[string]any{
					"bound": true, "issuer": bound.Issuer, "applications": bound.Applications, "boundAt": bound.BoundAt,
				})
			})
		},
	}
	command.Flags().StringVar(&clientsFile, "clients", "", "The answer ("+identity.HomeJoinAppsSchema+") the Authority wrote")
	_ = command.MarkFlagRequired("clients")
	return command
}
