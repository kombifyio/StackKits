package commands

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/identity"
)

// ---- Pangolin ---------------------------------------------------------------

type pangolinVPNDriver struct {
	h      vpnHost
	client *http.Client
	once   sync.Once
}

func (d *pangolinVPNDriver) up(ctx context.Context) error {
	image, err := vpnToolImage(identity.HomeVPNToolPangolin, "newt")
	if err != nil {
		return err
	}
	secret, err := identity.ReadHomeVPNSecret(d.h.root, "pangolin-newt-secret")
	if err != nil {
		return errors.New("VPN add-on: Pangolin needs the Newt secret of this Authority's site (--newt-secret-file)")
	}
	values := map[string]string{"NEWT_ID": d.h.selection.Pangolin.NewtID, "NEWT_SECRET": strings.TrimSpace(string(secret)), "PANGOLIN_ENDPOINT": d.h.selection.Pangolin.Endpoint}
	volumes := ""
	if ca, caErr := identity.ReadHomeVPNSecret(d.h.root, "pangolin-ca.pem"); caErr == nil {
		if err := writeVPNPrivateFile(d.h.dir("pangolin-ca.pem"), ca); err != nil {
			return err
		}
		values["SSL_CERT_FILE"] = "/etc/stackkit-vpn/pangolin-ca.pem"
		volumes = "    volumes:\n      - " + d.h.dir("pangolin-ca.pem") + ":/etc/stackkit-vpn/pangolin-ca.pem:ro\n"
	}
	env, err := envFile(values)
	if err != nil {
		return err
	}
	if err := writeVPNPrivateFile(d.h.dir("newt.env"), env); err != nil {
		return err
	}
	// Newt runs on its own bridge, confined by the guard to the site
	// address, its Pangolin server and the internet. A static host entry the
	// Authority has for the server travels with it.
	extraHosts := ""
	for _, entry := range vpnHostsFileEntries(d.endpointHost()) {
		extraHosts += "      - \"" + entry + "\"\n"
	}
	if extraHosts != "" {
		extraHosts = "    extra_hosts:\n" + extraHosts
	}
	compose := "name: " + vpnComposeProject + "\nservices:\n  newt:\n    image: " + image + "\n    container_name: " + vpnNewtContainer +
		"\n    restart: unless-stopped\n    env_file: [" + d.h.dir("newt.env") + "]\n    networks: [newt]\n" + extraHosts + volumes +
		"networks:\n  newt:\n    name: " + vpnComposeProject + "-newt\n    driver: bridge\n    driver_opts:\n      com.docker.network.bridge.name: " + vpnNewtBridge + "\n"
	if err := writeVPNPrivateFile(d.h.composeFile(), []byte(compose)); err != nil {
		return err
	}
	if err := d.guard(ctx); err != nil {
		return err
	}
	if err := vpnCompose(ctx, d.h, "up", "-d", "--remove-orphans"); err != nil {
		return fmt.Errorf("VPN add-on: start Newt: %w", err)
	}
	if id := d.h.selection.Pangolin.ResourceID; id != 0 {
		// The resource follows the site address (also after a LAN re-bind).
		_, err := d.call(ctx, http.MethodPost, "/site-resource/"+strconv.Itoa(id), map[string]any{"destination": d.h.site.String()}, nil)
		return err
	}
	var created struct {
		SiteResourceID int `json:"siteResourceId"`
	}
	body := map[string]any{
		"name": "stackkit-authority", "mode": "host", "siteId": d.h.selection.Pangolin.SiteID, "destination": d.h.site.String(),
		"userIds": []string{}, "roleIds": []int{}, "clientIds": []int{}, "tcpPortRangeString": "*", "udpPortRangeString": "*",
	}
	if _, err := d.call(ctx, http.MethodPut, "/org/"+d.org()+"/site-resource", body, &created); err != nil {
		return err
	}
	if created.SiteResourceID <= 0 {
		return errors.New("VPN add-on: Pangolin returned no site resource for the site address")
	}
	selection := d.h.selection
	pangolin := *selection.Pangolin
	pangolin.ResourceID = created.SiteResourceID
	selection.Pangolin = &pangolin
	if err := identity.SaveHomeVPNSelection(d.h.root, selection); err != nil {
		return err
	}
	d.h.selection = selection
	return nil
}

// down stops Newt first, whatever the Pangolin server answers, so no device
// reaches the site address without the opt-in; then it deletes the clients
// and the site resource. Entries the server keeps (it refused the API key)
// reach nothing without Newt: they are reported for the Owner to delete.
func (d *pangolinVPNDriver) down(ctx context.Context) error {
	if errs := vpnStopRuntime(ctx, d.h); len(errs) > 0 {
		return errors.Join(errs...)
	}
	var remote []error
	if live, err := d.live(ctx); err != nil {
		remote = append(remote, err)
	} else if err := d.remove(ctx, identity.HomeVPNRemovals{Nodes: live}); err != nil {
		remote = append(remote, err)
	}
	if id := d.h.selection.Pangolin.ResourceID; id > 0 {
		if status, err := d.call(ctx, http.MethodDelete, "/site-resource/"+strconv.Itoa(id), nil, nil); err != nil && status != http.StatusNotFound {
			remote = append(remote, err)
		}
	}
	if len(remote) > 0 {
		return errors.Join(vpnLeftoversError{errors.Join(remote...)}, os.RemoveAll(d.h.dir()))
	}
	return os.RemoveAll(d.h.dir())
}

func (d *pangolinVPNDriver) control() http.Handler { return nil }

// guard confines Newt's bridge; the Pangolin server's current addresses
// are its one private egress (a self-hosted server on the LAN or a lab).
func (d *pangolinVPNDriver) guard(ctx context.Context) error {
	var egress []string
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if addresses, err := net.DefaultResolver.LookupHost(lookup, d.endpointHost()); err == nil {
		for _, raw := range addresses {
			if address, parseErr := netip.ParseAddr(raw); parseErr == nil && address.Is4() && !slices.Contains(egress, address.String()) {
				egress = append(egress, address.String())
			}
		}
	}
	slices.Sort(egress)
	return applyVPNGuard(ctx, d.h.root, vpnGuardSpec{iface: vpnNewtBridge, bridge: true, egress: egress})
}

// probeFrom admits a probe that Newt forwarded: it comes from Newt's own
// address on its bridge.
func (d *pangolinVPNDriver) probeFrom(ctx context.Context, source netip.Addr) bool {
	out, err := homeOverlayRun(ctx, "docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", vpnNewtContainer)
	if err != nil {
		return false
	}
	for _, field := range strings.Fields(string(out)) {
		if address, parseErr := netip.ParseAddr(field); parseErr == nil && address == source {
			return true
		}
	}
	return false
}

// vpnHostsFileEntries are the static /etc/hosts entries of one name, as
// "name:address" for a container's extra_hosts.
func vpnHostsFileEntries(name string) []string {
	if name == "" {
		return nil
	}
	raw, err := os.ReadFile("/etc/hosts")
	if err != nil {
		return nil
	}
	var entries []string
	for _, line := range strings.Split(string(raw), "\n") {
		if index := strings.IndexByte(line, '#'); index >= 0 {
			line = line[:index]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		address, err := netip.ParseAddr(fields[0])
		if err != nil || !address.Is4() || address.IsLoopback() {
			continue
		}
		if slices.Contains(fields[1:], name) && !slices.Contains(entries, name+":"+address.String()) {
			entries = append(entries, name+":"+address.String())
		}
	}
	return entries
}
