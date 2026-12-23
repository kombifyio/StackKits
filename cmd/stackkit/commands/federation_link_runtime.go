package commands

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

// federationLinkDocumentMax bounds a peer statement or lease read from the
// workspace.
const federationLinkDocumentMax = 64 << 10

func init() {
	link := &cobra.Command{Use: "link", Short: "Key, bind, lease and remove this node's half of the inter-site link"}

	var keyOut, homeAddress, cloudAddress string
	key := &cobra.Command{Use: "key", Short: "Make this node's link key and write its signed statement", Long: `Create this node's WireGuard link key when it has none and write its signed
link key statement for the peer node. The private key stays in a 0600 file in
link custody; the statement carries only the public key. Home signs with the
Owner key and names both tunnel addresses (the two host addresses of one /30
inside 198.18.0.0/15); the Cloud signs with its member key and takes no
addresses. Running it again keeps the key and issues a fresh statement.`, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		workspace, err := federationWorkspace(getWorkDir())
		if err != nil {
			return err
		}
		output, err := federationWorkspacePath(workspace, keyOut, "link statement output")
		if err != nil {
			return err
		}
		var addresses *nativehost.LinkAddresses
		if cmd.Flags().Changed("home-address") || cmd.Flags().Changed("cloud-address") {
			addresses = &nativehost.LinkAddresses{Home: homeAddress, Cloud: cloudAddress}
		}
		var result nativehost.LinkKeyResult
		if err := withLifecycleMutation(workspace, "federation link key", func() error {
			binding, err := federationLinkBinding(workspace)
			if err != nil {
				return err
			}
			result, err = nativehost.NewOSFederationLinkOperations(workspace).LinkKey(cmd.Context(), binding, addresses, time.Now().UTC())
			if err != nil {
				return err
			}
			return writeFederationPrivateAtomic(workspace, output, append(append([]byte(nil), result.Statement...), '\n'))
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}}
	key.Flags().StringVar(&keyOut, "out", "", "Workspace-confined file for the signed link key statement")
	key.Flags().StringVar(&homeAddress, "home-address", "", "Home's tunnel address (Home only)")
	key.Flags().StringVar(&cloudAddress, "cloud-address", "", "The Cloud's tunnel address (Home only)")

	var peerStatement, peerEndpoint string
	bind := &cobra.Command{Use: "bind", Short: "Verify the peer's link key statement and bind the link", Long: `Verify the peer node's signed link key statement against the binding in this
node's Inventory and write the link custody. Home verifies the Cloud's
statement against the member key it pinned for that node and needs the
Cloud's endpoint (--peer-endpoint IPv4:51820); the Cloud verifies Home's
statement against the Owner key it pinned at join and takes no endpoint. A
different peer key than the one bound is refused unless Home revoked the bound
member key. The link comes up on the next apply once a lease from Home is
installed.`, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		workspace, err := federationWorkspace(getWorkDir())
		if err != nil {
			return err
		}
		input, err := federationWorkspacePath(workspace, peerStatement, "peer link statement")
		if err != nil {
			return err
		}
		raw, err := readFederationLinkDocument(workspace, input, nativehost.ErrLinkStatementInvalid)
		if err != nil {
			return err
		}
		var result nativehost.LinkBindResult
		if err := withLifecycleMutation(workspace, "federation link bind", func() error {
			binding, err := federationLinkBinding(workspace)
			if err != nil {
				return err
			}
			result, err = nativehost.NewOSFederationLinkOperations(workspace).BindLink(cmd.Context(), binding, raw, peerEndpoint, time.Now().UTC())
			return err
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}}
	bind.Flags().StringVar(&peerStatement, "peer-statement", "", "Workspace-confined file holding the peer's signed link key statement")
	bind.Flags().StringVar(&peerEndpoint, "peer-endpoint", "", "The Cloud's IPv4:51820 endpoint (Home only)")

	var fabricRef string
	remove := &cobra.Command{Use: "remove", Short: "Delete this node's half of the inter-site link", Long: `Delete the link interface, its nft table, the link custody, the statement
and every link key of the fabric, then read back that none is left. Removing a
link that is already gone succeeds and reports alreadyAbsent.`, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		workspace, err := federationWorkspace(getWorkDir())
		if err != nil {
			return err
		}
		var result nativehost.LinkRemoveResult
		if err := withLifecycleMutation(workspace, "federation link remove", func() error {
			result, err = nativehost.NewOSFederationLinkOperations(workspace).RemoveLink(cmd.Context(), fabricRef)
			return err
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}}
	remove.Flags().StringVar(&fabricRef, "fabric-ref", "", "The link's fabric reference")

	link.AddCommand(key, bind, remove, newFederationLinkLeaseCommand())
	federationCmd.AddCommand(link)
}

func newFederationLinkLeaseCommand() *cobra.Command {
	lease := &cobra.Command{Use: "lease", Short: "Sign and install the lease that keeps the inter-site link open"}

	var signOut string
	var validFor time.Duration
	sign := &cobra.Command{Use: "sign", Short: "Sign a link lease on Home", Long: `Sign a lease for the bound inter-site link with the Home Owner key. The lease
keeps the Cloud admitted in both kernels until it ends, at most 24 hours.
Home signs only while the member key it pinned for the Cloud node is not
revoked and is still the key the link was bound with. Install the lease on
both nodes with 'stackkit federation link lease install'.`, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		workspace, err := federationWorkspace(getWorkDir())
		if err != nil {
			return err
		}
		output, err := federationWorkspacePath(workspace, signOut, "link lease output")
		if err != nil {
			return err
		}
		var result nativehost.LinkLeaseSignResult
		if err := withLifecycleMutation(workspace, "federation link lease sign", func() error {
			binding, err := federationLinkBinding(workspace)
			if err != nil {
				return err
			}
			result, err = nativehost.NewOSFederationLinkOperations(workspace).SignLease(binding, validFor, time.Now().UTC())
			if err != nil {
				return err
			}
			return writeFederationPrivateAtomic(workspace, output, append(append([]byte(nil), result.Lease...), '\n'))
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}}
	sign.Flags().StringVar(&signOut, "out", "", "Workspace-confined file for the signed link lease")
	sign.Flags().DurationVar(&validFor, "valid-for", nativehost.FederationLinkLeaseMax, "Lease duration, from 2m to 24h")

	var leaseFile string
	install := &cobra.Command{Use: "install", Short: "Install Home's link lease on this node", Long: `Verify Home's signed link lease against the link custody and install it: the
lease must be signed by the pinned Home key, name this node's binding, be
newer than the installed lease and have at least 60 seconds left. On Home the
member key of the Cloud must still be pinned. When the link's firewall table
exists, the peer is admitted again with the lease's timeout and read back;
before the first apply the lease waits in custody for it. A link that did not
come back after a restart of this node, because its lease had ended or the
clock is not known to be synchronized, comes back with the new lease. The
result is "installed" when the link is up with the lease and "pending-apply"
when it needs 'stackkit apply'. A refused lease changes nothing; ask Home for
a new one.`, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		workspace, err := federationWorkspace(getWorkDir())
		if err != nil {
			return err
		}
		input, err := federationWorkspacePath(workspace, leaseFile, "link lease")
		if err != nil {
			return err
		}
		raw, err := readFederationLinkDocument(workspace, input, nativehost.ErrLinkLeaseInvalid)
		if err != nil {
			return err
		}
		var result nativehost.LinkLeaseInstallResult
		if err := withLifecycleMutation(workspace, "federation link lease install", func() error {
			binding, err := federationLinkBinding(workspace)
			if err != nil {
				return err
			}
			result, err = nativehost.NewOSFederationLinkOperations(workspace).InstallLease(cmd.Context(), binding, raw, time.Now().UTC())
			return err
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}}
	install.Flags().StringVar(&leaseFile, "lease", "", "Workspace-confined file holding Home's signed link lease")

	lease.AddCommand(sign, install)
	return lease
}

// readFederationLinkDocument reads a statement or lease, a workspace-confined
// file, refusing one larger than 64 KiB with invalid before reading its
// content.
func readFederationLinkDocument(workspace, relative string, invalid error) ([]byte, error) {
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = transaction.Close() }()
	raw, _, err := transaction.ReadStableBounded(relative, federationLinkDocumentMax)
	var confined *confinedfs.Error
	if errors.As(err, &confined) && confined.Code == confinedfs.ErrUnsafeEntry {
		return nil, errors.Join(invalid, err)
	}
	return raw, err
}

// federationLinkBinding reads the inter-site link binding from this node's
// Inventory. A missing Inventory or binding gives nil, which link key and
// bind refuse with link_binding_missing.
func federationLinkBinding(workspace string) (*nativehost.LinkBinding, error) {
	inventoryPath, err := federationInventoryPath(workspace, "")
	if err != nil {
		return nil, err
	}
	inventory, err := readFederationInventory(workspace, inventoryPath)
	if err != nil {
		return nil, err
	}
	projection, err := federationBindingFromInventory(inventory)
	if err != nil {
		return nil, nil //nolint:nilerr // no binding is refused as link_binding_missing by nativehost.
	}
	raw, err := json.Marshal(projection)
	if err != nil {
		return nil, err
	}
	var binding nativehost.LinkBinding
	if err := json.Unmarshal(raw, &binding); err != nil {
		return nil, errors.Join(nativehost.ErrLinkBindingMissing, err)
	}
	if binding.LinkContractHash, err = resolvedplan.ComputeFederationLinkContractHash(projection); err != nil {
		return nil, errors.Join(nativehost.ErrLinkBindingMissing, err)
	}
	return &binding, nil
}
