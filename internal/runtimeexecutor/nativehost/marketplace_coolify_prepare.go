package nativehost

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/extensions/coolify"
	"gopkg.in/yaml.v3"
)

func (o *osMarketplaceOperations) loadMarketplaceCustody(ctx context.Context, view confinedfs.View, owner string, d architecturev2renderer.MarketplaceCoolifyDocument) (marketplaceCustody, error) {
	var state marketplaceCustody
	file, err := view.Open("custody.json")
	if err == nil {
		defer file.Close()
		info, err := file.Stat()
		if err != nil || info.Mode().Perm()&0077 != 0 {
			return state, errors.New("Marketplace custody must remain private")
		}
		raw, err := io.ReadAll(io.LimitReader(file, 65537))
		defer clear(raw)
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &state) != nil || state.Version != "stackkit.marketplace-custody/v1" || state.OwnerRef != owner || state.SiteRef != d.SiteRef || state.NodeRef != d.NodeRef || state.Domain != d.DomainBase {
			return state, errors.New("Marketplace private custody differs from the selected node")
		}
		for _, value := range []string{state.AppID, state.AppKey, state.AdminPassword, state.DatabasePassword, state.RedisPassword, state.PusherKey, state.PusherSecret} {
			if value == "" || strings.ContainsAny(value, "\r\n\x00") {
				return state, errors.New("Marketplace private bootstrap material is incomplete; preserve custody and repair it before applying")
			}
		}
		if (state.APIToken == "") != (state.ServerID == "") || (state.PendingAPIToken != "" && state.APIToken == "") || (state.PendingAgentAPIToken != "" && state.AgentAPIToken == "") || ((state.AgentAPIToken != "") != (state.AgentProjectUUID != "")) {
			return state, errors.New("Marketplace API token and server custody are inconsistent")
		}
		composeFile, err := view.Open("compose.yaml")
		// New custody is saved before its first recipe. An Apply interrupted
		// between the two started nothing from it and holds no API token, so
		// the same custody resumes and Apply writes its recipe. Containers
		// prove a recipe existed; then its loss needs repair, not a rewrite.
		if errors.Is(err, os.ErrNotExist) && state.APIToken == "" {
			raw, psErr := o.run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + marketplaceProject, "--quiet"}, nil, o.workspace)
			if psErr != nil {
				return state, psErr
			}
			if strings.TrimSpace(string(raw)) != "" {
				return state, errors.New("Marketplace custody has no installation recipe but has containers; repair it before applying")
			}
			return state, nil
		}
		if err != nil {
			return state, errors.New("Marketplace custody has no existing installation recipe")
		}
		defer composeFile.Close()
		var recipe struct {
			Services map[string]struct {
				Image string `yaml:"image"`
			} `yaml:"services"`
		}
		rawRecipe, err := io.ReadAll(io.LimitReader(composeFile, 131073))
		if err != nil || len(rawRecipe) > 131072 || yaml.Unmarshal(rawRecipe, &recipe) != nil {
			return state, errors.New("Marketplace installation recipe is invalid")
		}
		for _, c := range d.Components {
			if recipe.Services[c.ID].Image != c.ImageRef+"@"+c.ImageDigest {
				// A scoped Coolify release change (use-cases upgrade
				// marketplace) is admitted by its owner-signed checkpoint.
				if admitted, err := admitMarketplaceReleaseImage(o.workspace, d); admitted || err != nil {
					if err != nil {
						return state, fmt.Errorf("Marketplace release change: %w", err)
					}
					// The release record admits only the Coolify image; its
					// database and cache stay on the installed recipe.
					for _, other := range d.Components {
						if other.ID != "coolify" && recipe.Services[other.ID].Image != other.ImageRef+"@"+other.ImageDigest {
							return state, fmt.Errorf("Marketplace release change admits only the Coolify image; %s differs from the installed recipe", other.ID)
						}
					}
					break
				}
				if o.upgrade == nil {
					return state, errors.New("Marketplace image changes require its explicit checkpointed upgrade")
				}
				if err := o.upgrade(ctx, d); err != nil {
					return state, fmt.Errorf("Marketplace checkpointed upgrade: %w", err)
				}
				break
			}
		}
		return state, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return state, err
	}
	raw, err := o.run(ctx, []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + marketplaceProject, "--quiet"}, nil, o.workspace)
	if err != nil {
		return state, err
	}
	if strings.TrimSpace(string(raw)) != "" {
		return state, errors.New("Marketplace refuses to adopt an installation without its node custody")
	}
	state = marketplaceCustody{Version: "stackkit.marketplace-custody/v1", OwnerRef: owner, SiteRef: d.SiteRef, NodeRef: d.NodeRef, Domain: d.DomainBase}
	for _, p := range []*string{&state.AppID, &state.AdminPassword, &state.DatabasePassword, &state.RedisPassword, &state.PusherKey, &state.PusherSecret} {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return state, err
		}
		*p = hex.EncodeToString(b)
	}
	state.AdminPassword += "!aA7"
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return state, err
	}
	state.AppKey = "base64:" + base64.StdEncoding.EncodeToString(b)
	return state, saveMarketplaceCustody(view, state)
}

func saveMarketplaceCustody(view confinedfs.View, state marketplaceCustody) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	defer clear(raw)
	_, err = view.WriteAtomic0600("custody.json", raw)
	return err
}

func (o *osMarketplaceOperations) prepareMarketplace(view confinedfs.View, s marketplaceCustody, email, issuer string, d architecturev2renderer.MarketplaceCoolifyDocument, posture coolify.TrustPosture, scrubberBinary string) error {
	var coreNetwork string
	if !posture.HostIsolated {
		var err error
		_, coreNetwork, err = marketplaceCoreRuntime(d)
		if err != nil {
			return err
		}
	}
	extraHosts, err := marketplaceIssuerHosts(d, issuer)
	if err != nil {
		return err
	}
	env := map[string]string{"APP_ID": s.AppID, "APP_NAME": "Marketplace", "APP_ENV": "production", "APP_KEY": s.AppKey, "APP_URL": "https://" + d.Host(), "DB_HOST": "postgres", "DB_PORT": "5432", "DB_DATABASE": "coolify", "DB_USERNAME": "coolify", "DB_PASSWORD": s.DatabasePassword, "REDIS_HOST": "redis", "REDIS_PASSWORD": s.RedisPassword, "PUSHER_APP_ID": s.AppID, "PUSHER_APP_KEY": s.PusherKey, "PUSHER_APP_SECRET": s.PusherSecret, "ROOT_USERNAME": "StackKits Owner", "ROOT_USER_EMAIL": email, "ROOT_USER_PASSWORD": s.AdminPassword, "AUTOUPDATE": "false", "SSL_CERT_FILE": "/etc/ssl/certs/stackkit-ca-bundle.crt", "CURL_CA_BUNDLE": "/etc/ssl/certs/stackkit-ca-bundle.crt"}
	var lines strings.Builder
	for k, v := range env {
		if strings.ContainsAny(v, "\r\n\x00' ") {
			v = "'" + strings.ReplaceAll(v, "'", "'\\''") + "'"
		}
		fmt.Fprintf(&lines, "%s=%s\n", k, v)
	}
	if _, err := view.WriteAtomic0600("coolify.env", []byte(lines.String())); err != nil {
		return err
	}
	caBundle, err := homeIdentityCABundle(o.workspace)
	if err != nil {
		return err
	}
	if _, err := view.WriteAtomic0600("ca-bundle.crt", caBundle); err != nil {
		return err
	}
	// PHP's cURL extension uses curl.cainfo rather than the curl CLI's
	// CURL_CA_BUNDLE environment variable. Both PHP transports consume the
	// same custody-authenticated bundle without relaxing peer verification.
	if _, err := view.WriteAtomic0600("php-trust.ini", []byte("curl.cainfo = \"/etc/ssl/certs/stackkit-ca-bundle.crt\"\nopenssl.cafile = \"/etc/ssl/certs/stackkit-ca-bundle.crt\"\n")); err != nil {
		return err
	}
	// Upstream PHP runs as 9999. Its read-only private mounts must be readable
	// by that principal without making credentials readable by other users.
	for _, name := range []string{"coolify.env", "ca-bundle.crt", "php-trust.ini"} {
		file, err := view.Open(name)
		if err != nil {
			return err
		}
		err = file.Chown(9999, 9999)
		file.Close()
		if err != nil {
			return err
		}
	}
	raw, err := BuildMarketplaceComposeDocument(MarketplaceComposeRenderInput{
		OwnerRef:         s.OwnerRef,
		NodeRef:          s.NodeRef,
		DatabasePassword: s.DatabasePassword,
		RedisPassword:    s.RedisPassword,
		CoreNetwork:      coreNetwork,
		ExtraHosts:       extraHosts,
		ScrubberBinary:   scrubberBinary,
		Document:         d,
		Posture:          posture,
	})
	if err != nil {
		return err
	}
	defer clear(raw)
	_, err = view.WriteAtomic0600("compose.yaml", raw)
	return err
}

func marketplaceCookieScrubberBinary() (string, error) {
	binary, err := releaseStackKitServerBinary()
	if err != nil {
		return "", err
	}
	abs, err := filepath.Abs(binary)
	if err != nil {
		return "", err
	}
	// Ensure the read-only binary mount never sits inside a .stackkit custody path.
	if strings.Contains(filepath.ToSlash(abs), "/.stackkit/") {
		stageDir := "/run/stackkit-cookie-scrubber"
		if mkErr := os.MkdirAll(stageDir, 0o755); mkErr != nil {
			return "", mkErr
		}
		target := filepath.Join(stageDir, "stackkit-server")
		if _, _, stageErr := stageStackKitServerBinary(abs, target); stageErr != nil {
			return "", stageErr
		}
		return target, nil
	}
	return abs, nil
}

// marketplaceIssuerHosts keeps the canonical Pocket ID issuer reachable from
// Coolify for its OIDC discovery. Basement publishes its router on the node,
// so the issuer host resolves to the host gateway exactly as for the other
// home applications. Cloud resolves the issuer through the router alias on
// its core network, which a host-gateway entry would shadow.
func marketplaceIssuerHosts(d architecturev2renderer.MarketplaceCoolifyDocument, issuer string) ([]string, error) {
	hosts := []string{"host.docker.internal:host-gateway"}
	if d.KitRef != "basement-kit" || d.IsIsolatedExtensionVM() {
		return hosts, nil
	}
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.Port() != "" || net.ParseIP(parsed.Hostname()) != nil {
		return nil, errors.New("Marketplace requires the canonical HTTPS Pocket ID issuer host")
	}
	return append(hosts, parsed.Hostname()+":host-gateway"), nil
}
