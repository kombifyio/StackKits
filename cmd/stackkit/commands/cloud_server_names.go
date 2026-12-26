package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/mereach"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// The applications on the Cloud server of a Modern Homelab answer there, while
// the homelab's domain leads to the home: in the LAN resolver of the home and,
// under a kombify.me address, with the wildcard that ends in the home's tunnel.
// Home therefore gives each of those names the Cloud server's public address,
// in both places, before the Cloud server's own Apply orders their
// certificates. Under an own domain the Owner's DNS names that server.

// cloudServerNames are the hosts the plan serves from a Cloud site.
func cloudServerNames(canonicalPlan []byte) ([]string, error) {
	var plan struct {
		Sites []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"sites"`
		Network struct {
			Configuration struct {
				Domain struct {
					Base string `json:"base"`
				} `json:"domain"`
			} `json:"configuration"`
			Routes []struct {
				Host           string   `json:"host"`
				OriginSiteRefs []string `json:"originSiteRefs"`
			} `json:"routes"`
		} `json:"network"`
	}
	if err := json.Unmarshal(canonicalPlan, &plan); err != nil {
		return nil, fmt.Errorf("read the names of the Cloud server from the plan: %w", err)
	}
	cloud, home := map[string]bool{}, false
	for _, site := range plan.Sites {
		cloud[site.ID] = site.Kind == "cloud"
		home = home || site.Kind == "home"
	}
	var names []string
	for _, route := range plan.Network.Routes {
		host := strings.ToLower(route.Host)
		if home && len(route.OriginSiteRefs) != 0 && strings.HasSuffix(host, "."+strings.ToLower(plan.Network.Configuration.Domain.Base)) &&
			!slices.ContainsFunc(route.OriginSiteRefs, func(site string) bool { return !cloud[site] }) {
			names = append(names, host)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// publishCloudServerNames leads the names of the applied plan's Cloud
// applications to the Cloud server. A set that is served already stays when
// kombify Me does not answer; a new one that is not published fails, because
// the Cloud server cannot get certificates for names that lead elsewhere.
func publishCloudServerNames(ctx context.Context, root string, canonicalPlan []byte) error {
	names, err := cloudServerNames(canonicalPlan)
	if err != nil {
		return err
	}
	held, err := localevidence.BasementLANDNSCloudNames(root)
	if errors.Is(err, localevidence.ErrBasementRuntimeCustodyMissing) {
		return nil // no Home core
	}
	if err != nil {
		return fmt.Errorf("read the names this home leads to its Cloud server: %w", err)
	}
	if len(names) == 0 && len(held) == 0 {
		return nil
	}
	var records []localevidence.LANDNSZoneRecord
	if len(names) != 0 {
		address, linked, err := nativehost.HomeCloudServerAddress(root)
		if err != nil {
			return fmt.Errorf("read the address of the Cloud server: %w", err)
		}
		if !linked {
			printInfo("The applications of the Cloud server get their addresses with the next Apply after that server is linked")
			return nil
		}
		for _, name := range names {
			records = append(records, localevidence.LANDNSZoneRecord{Name: name, Address: address})
		}
	}
	if me, ok := homeMeClient(root); ok {
		if err := setCloudServerNames(ctx, me, records); err != nil {
			if !slices.Equal(held, records) {
				return fmt.Errorf("the applications at home run, but the names of the Cloud server's applications do not lead there yet: %w", err)
			}
			printWarning("kombify Me did not confirm the names of the Cloud server's applications; they stay as they are: %v", err)
		}
	}
	changed, err := localevidence.InstallBasementLANDNSCloudNames(root, records)
	if err != nil {
		return fmt.Errorf("lead the names of the Cloud server's applications there in the home network: %w", err)
	}
	if changed {
		if err := localevidence.HandCoreCustodyToWorkspaceOwner(root, ".stackkit/custody"); err != nil {
			return fmt.Errorf("give the core custody to the workspace owner: %w", err)
		}
		if !restartBasementLANDNS(ctx, root) {
			printWarning("The home's name server did not restart; it leads to the Cloud server's applications after its next start")
		}
	}
	return nil
}

// homeMeClient is kombify Me's client of a home at its own kombify.me address.
func homeMeClient(root string) (mereach.Client, bool) {
	domain, _, err := localevidence.BasementLANDNSSite(root)
	if err != nil || !homeAtRegisteredAddress(root, domain) {
		return mereach.Client{}, false
	}
	registration, err := mereach.LoadRegistration(root)
	return mereach.Client{Registration: registration}, err == nil
}

func setCloudServerNames(ctx context.Context, me mereach.Client, records []localevidence.LANDNSZoneRecord) error {
	addresses := make(map[string]netip.Addr, len(records))
	for _, record := range records {
		addresses[record.Name] = record.Address
	}
	return me.SetServerAddresses(ctx, addresses)
}

// republishCloudServerNames publishes the names again after a tunnel change:
// Me removes them with every tunnel teardown, and they do not need the tunnel.
func republishCloudServerNames(ctx context.Context, cmd *cobra.Command, root string, me mereach.Client) {
	records, err := localevidence.BasementLANDNSCloudNames(root)
	if err == nil && len(records) != 0 {
		err = setCloudServerNames(ctx, me, records)
	}
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "The names of the Cloud server's applications were not published again; the next Apply does it: %v\n", err)
	}
}
