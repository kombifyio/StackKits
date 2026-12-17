package commands

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/pkg/hostdelivery"
	"github.com/spf13/cobra"
)

func init() {
	link := &cobra.Command{Use: "link", Short: "Bind and stop the local portion of an external Federation fabric"}
	var file, fabric string
	bind := &cobra.Command{Use: "bind", Short: "Adopt external WireGuard handles into local Owner custody", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		input, err := os.Open(file) // #nosec G304 -- The operator explicitly selects the local WireGuard binding file.
		if err != nil {
			return err
		}
		defer input.Close()
		decoder := json.NewDecoder(io.LimitReader(input, 64<<10))
		decoder.DisallowUnknownFields()
		var custody nativehost.WireGuardFabricCustody
		if err := decoder.Decode(&custody); err != nil {
			return err
		}
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			return errors.New("one external fabric custody document required")
		}
		if err := withLifecycleMutation(getWorkDir(), "federation link bind", func() error { return nativehost.BindWireGuardFabric(getWorkDir(), custody) }); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"fabricRef": custody.FabricRef, "interface": nativehost.WireGuardFabricInterface(custody.FabricRef), "bound": true})
	}}
	bind.Flags().StringVar(&file, "file", "", "External fabric custody JSON; contains no private keys")
	stop := &cobra.Command{Use: "stop", Short: "Stop the adopted interface without deleting the external fabric", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := withLifecycleMutation(getWorkDir(), "federation link stop", func() error {
			return nativehost.NewOSFederationLinkOperations(getWorkDir()).StopInterSiteLink(cmd.Context(), fabric)
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"fabricRef": fabric, "active": false})
	}}
	stop.Flags().StringVar(&fabric, "fabric-ref", "", "Exact adopted opaque fabric reference")
	var importFile, tenantRef string
	var approved bool
	importDelivery := &cobra.Command{Use: "import", Short: "Open a sealed fabric delivery into local link custody", Long: `Open one sealed federation-fabric-import host delivery and install this
node's half of the inter-site WireGuard link: its private key into a 0600
file in Owner custody and the Owner-signed link record. The delivery must be
sealed to this node's recipient key, signed by the pinned delivering
authority, addressed to the tenant, newer than the custody in force, and its
private key must derive the public key it names. Nothing is written when any
check fails. The link interface itself is created or reconciled by the next
apply.`, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if !approved || tenantRef == "" || importFile == "" {
			return errors.New("federation link import requires --tenant-ref, --file and --owner-approve")
		}
		raw, err := readFederationFabricEnvelope(importFile)
		if err != nil {
			return err
		}
		var result map[string]any
		if err := withLifecycleMutation(getWorkDir(), "federation link import", func() error {
			result, err = importFederationFabricDelivery(getWorkDir(), raw, tenantRef, time.Now().UTC())
			return err
		}); err != nil {
			return err
		}
		return writeCommandResult(cmd, cmd.CommandPath(), result)
	}}
	importDelivery.Flags().StringVar(&importFile, "file", "", "Sealed fabric delivery envelope (ciphertext only)")
	importDelivery.Flags().StringVar(&tenantRef, "tenant-ref", "", "Tenant the sealed delivery must be addressed to")
	importDelivery.Flags().BoolVar(&approved, "owner-approve", false, "Authorize changing this server's inter-site link custody")
	link.AddCommand(bind, stop, importDelivery)
	federationCmd.AddCommand(link)
}

func readFederationFabricEnvelope(path string) ([]byte, error) {
	input, err := os.Open(path) // #nosec G304 -- the caller names the sealed envelope file; it holds ciphertext only.
	if err != nil {
		return nil, err
	}
	defer func() { _ = input.Close() }()
	raw, err := io.ReadAll(io.LimitReader(input, hostdelivery.MaxEnvelopeBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > hostdelivery.MaxEnvelopeBytes {
		return nil, errors.New("the file must carry one sealed host delivery envelope within its size bound")
	}
	return raw, nil
}

// importFederationFabricDelivery opens one federation-fabric-import delivery
// and installs it. The delivery reference must name the fabric's stack; the
// plaintext is decoded strictly and cleared, the private key included.
func importFederationFabricDelivery(workspace string, raw []byte, tenantRef string, now time.Time) (map[string]any, error) {
	store := backupcustody.HostStore(workspace)
	delivery, err := hostcustody.OpenDelivery(store, raw, hostcustody.Expectation{TenantRef: tenantRef, Operations: []string{hostdelivery.OperationFederationFabricImport}}, now)
	if err != nil {
		return nil, err
	}
	defer backupcustody.Clear(delivery.Plaintext)
	var payload hostdelivery.FederationFabricCustody
	err = decodeDeliveryPayload(delivery.Plaintext, &payload)
	defer clear(payload.LocalPrivateKey)
	if err != nil {
		return nil, err
	}
	if payload.Schema != hostdelivery.FederationFabricCustodySchema || payload.StackID == "" ||
		delivery.Context.DeliveryRef != "federation-fabric/"+payload.StackID {
		return nil, errors.New("the fabric delivery does not name its stack and schema")
	}
	custody := nativehost.WireGuardFabricCustody{
		StackID: payload.StackID, BindingHash: payload.BindingHash, FabricRef: payload.FabricRef,
		CustodyAttestationRef: payload.CustodyAttestationRef, SiteKind: payload.SiteKind,
		PeerPublicKey: payload.PeerPublicKey, PeerAddress: payload.PeerAddress,
		LocalAddress: payload.LocalAddress, LocalPublicKey: payload.LocalPublicKey, ListenPort: payload.ListenPort,
		PeerEndpoint: payload.PeerEndpoint, OriginServerName: payload.OriginServerName, OriginSocket: payload.OriginSocket,
		PeerRef: payload.PeerRef, ServicePort: payload.ServicePort,
	}
	if err := nativehost.ImportWireGuardFabricCustody(workspace, custody, payload.LocalPrivateKey, delivery.Context.ItemVersion); err != nil {
		return nil, err
	}
	return map[string]any{
		"fabricRef": custody.FabricRef, "interface": nativehost.WireGuardFabricInterface(custody.FabricRef),
		"siteKind": custody.SiteKind, "localPublicKey": custody.LocalPublicKey, "keyVersion": delivery.Context.ItemVersion, "imported": true,
	}, nil
}
