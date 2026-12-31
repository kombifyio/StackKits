package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/guardenrollment"
	"github.com/kombifyio/stackkits/internal/hostconnector"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// stackkit connector is the owner's console of the optional kombify connector
// of this server (addons/host-connector). Nothing switches it on but a pairing
// that a person pastes here.
func newConnectorCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "connector",
		Short: "The optional kombify connector of this server: pair it, switch it on or off, see its state, remove it",
		Long: "The connector keeps one outbound connection from this server to the kombify account it is paired with, so " +
			"your agents reach what you allow on this server. It is off until you pair the server. StackKits runs it as " +
			"the service stackkit-host-connector and keeps it current with the homelab. The program comes with the " +
			"Homelab Guard of a server that kombify Homelab manages; a homelab without one needs no connector and has none.",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	command.AddCommand(
		newConnectorChangeCommand("pair", "Pair this server with your kombify account and switch the connector on (requires root)",
			"Asks for the pairing command that kombify shows for this server, at a hidden prompt. The one-time token in it "+
				"goes to the connector and is stored nowhere: not in the shell history, a log or a file. Run it in the "+
				"homelab's folder.", runConnectorPair),
		newConnectorChangeCommand("enable", "Switch the connector of a paired server on again (requires root)",
			"Starts the connector's service now and after every start of this server.",
			func(ctx context.Context, _ *cobra.Command, host hostconnector.Host) error {
				if err := host.Enable(ctx); err != nil {
					return err
				}
				printSuccess("The connector is on")
				return nil
			}),
		newConnectorChangeCommand("disable", "Switch the connector off and keep its pairing (requires root)",
			"Stops the connector's service. Your agents no longer reach this server through it until you switch it on again.",
			func(ctx context.Context, _ *cobra.Command, host hostconnector.Host) error {
				if err := host.Disable(ctx); err != nil {
					return err
				}
				printSuccess("The connector is off; its pairing is kept")
				return nil
			}),
		newConnectorChangeCommand("remove", "Remove the connector's service and its pairing from this server (requires root)",
			"Stops the connector, deletes its service and its credential, and also deletes a service that an earlier "+
				"pairing command installed. The connection stays listed in kombify until you delete it there.", runConnectorRemove),
		newConnectorStatusCommand(),
		newConnectorRequestCommand(),
	)
	return command
}

func newConnectorHost() hostconnector.Host {
	return hostconnector.Host{Run: homeOverlayRun, PairWindow: 90 * time.Second, Settle: 5 * time.Second}
}

func newConnectorChangeCommand(use, short, long string, run func(context.Context, *cobra.Command, hostconnector.Host) error) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Long: long,
		Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if runtime.GOOS != "linux" {
				return fmt.Errorf("connector: the connector runs on a Linux server (this is %s)", runtime.GOOS)
			}
			if os.Geteuid() != 0 {
				return errors.New("connector: the connector is a system service; rerun with sudo")
			}
			if _, err := homeOverlayLookPath("systemctl"); err != nil {
				return errors.New("connector: systemd is required and was not found")
			}
			ctx, stop := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := run(ctx, cmd, newConnectorHost()); err != nil {
				return fmt.Errorf("connector: %w", err)
			}
			return nil
		},
	}
}

func runConnectorPair(ctx context.Context, cmd *cobra.Command, host hostconnector.Host) error {
	kit, err := loadWorkspaceKit(getWorkDir())
	if err != nil {
		return fmt.Errorf("run this in the homelab's folder or name it with --chdir: %w", err)
	}
	if offered, err := hostconnector.SupportsKit(kit); err != nil {
		return err
	} else if !offered {
		return fmt.Errorf("the connector is not offered on %s", kit)
	}
	if err := host.ReadyToPair(); err != nil {
		return err
	}
	pasted, err := promptConnectorPairing(ctx, cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	if err := host.Pair(ctx, pasted); err != nil {
		return err
	}
	printSuccess("This server is paired and the connector is on")
	return nil
}

func promptConnectorPairing(ctx context.Context, errOut io.Writer) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("a person pastes the pairing at a terminal; it is not read from a pipe, a file or an argument")
	}
	return promptHidden(ctx, errOut, fd, "Pairing command from kombify (hidden): ")
}

func runConnectorRemove(ctx context.Context, _ *cobra.Command, host hostconnector.Host) error {
	left, err := host.Remove(ctx)
	if err != nil {
		return err
	}
	for _, directory := range left {
		printWarning("an earlier pairing keeps its credential in %s; delete that directory if nothing else uses it", directory)
	}
	printSuccess("The connector is removed; delete its connection in kombify as well")
	return nil
}

// newConnectorRequestCommand is run by the Homelab Guard of a server that was
// never paired, again and again until the owner approved it at kombify.
func newConnectorRequestCommand() *cobra.Command {
	proof, record := "", ""
	command := newConnectorChangeCommand("request", "Ask kombify whether the owner approved this server (requires root)",
		"The Homelab Guard runs this. It answers as JSON: key, waiting, text_required, paired or failed.",
		func(ctx context.Context, cmd *cobra.Command, host hostconnector.Host) error {
			// Root's own copy of the enrollment names the server, never the caller.
			// The Guard's root half runs this and cannot see the daemon's own file.
			enrolled, err := guardenrollment.ReadConnectorRecord(record)
			if err != nil {
				return fmt.Errorf("read which server this is: %w", err)
			}
			answer, err := host.RequestPairing(ctx, enrolled.ServerID, proof)
			if err != nil {
				return err
			}
			return writeCommandResult(cmd, cmd.CommandPath(), answer)
		})
	command.Hidden = true
	command.Flags().StringVar(&proof, "guard-proof", "", "the Guard's statement about the connector's key")
	command.Flags().StringVar(&record, "guard-record", "", "the digest of the record the Guard verified")
	return command
}

func newConnectorStatusCommand() *cobra.Command {
	asJSON := false
	command := &cobra.Command{
		Use:   "status",
		Short: "Show whether the connector is there, its version and whether it runs",
		Long: "Reports presence, version, whether the server is paired and health only, never an account, a connection or a credential. Health is unavailable, " +
			"off, running, stopped, unpaired (kombify ended the pairing) or self-installed (a service from an earlier " +
			"pairing command that StackKits does not manage). Running means the service runs, not that kombify answers it.",
		Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			status, err := newConnectorHost().Status(commandContext(cmd))
			if err != nil {
				return fmt.Errorf("connector: %w", err)
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), status)
			}
			version := status.Version
			switch {
			case !status.Present:
				version = "not installed"
			case !status.Verified:
				version += " (not verified)"
			}
			paired := "no"
			if status.Paired {
				paired = "yes"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Connector: %s\nPaired: %s\nHealth: %s\n", version, paired, status.Health)
			return err
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "print the state as JSON")
	return command
}

// convergeConnector keeps an installed connector service on this release's
// contract after a converged Apply. It never installs or switches one on.
func convergeConnector(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	if err := newConnectorHost().Converge(ctx); err != nil {
		printWarning("the kombify connector was not updated: %v; run `sudo stackkit connector enable`", err)
		return err
	}
	return nil
}
