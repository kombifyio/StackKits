package agentsurface

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/pkg/models"
)

const AgentDirRelPath = ".stackkit/agent"

// Keep enough provenance to update an untouched intent when the domain
// changes. Never infer a product endpoint for an externally managed hub.
func writeProductMCPClients(tx *confinedfs.Transaction, view confinedfs.View, domain string, doc Document) error {
	if err := tx.MkdirAll(AgentDirRelPath, 0o700); err != nil {
		return err
	}
	const marker = AgentDirRelPath + "/.generated-domain"
	previous := domain
	exists, info, err := tx.Exists(marker)
	if err != nil {
		return err
	}
	if exists {
		raw, _, err := tx.ReadStableBounded(marker, 256)
		if err != nil {
			return err
		}
		previous = strings.TrimSpace(string(raw))
	}

	// A user may have personalized just the URL. Only the exact bytes
	// generated for the recorded domain can be replaced or retired.
	ensure := func(name string, selected bool, render func(string) ([]byte, error)) error {
		file := AgentDirRelPath + "/" + name
		exists, info, err := tx.Exists(file)
		if err != nil {
			return err
		}
		if exists {
			before, err := render(previous)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() || info.Size() != int64(len(before)) {
				return nil
			}
			existing, observed, err := tx.ReadStableBounded(file, int64(len(before)))
			if err != nil {
				return err
			}
			if !bytes.Equal(existing, before) {
				return nil
			}
			if !selected {
				return tx.RemoveRegularFile(file, observed)
			}
			if previous == domain {
				return nil
			}
		} else if !selected {
			return nil
		}
		data, err := render(domain)
		if err != nil {
			return err
		}
		if exists {
			_, err = view.WriteAtomic0600(file, data)
		} else {
			_, err = view.WriteAtomic0600NoReplace(file, data)
		}
		return err
	}
	active := map[string]bool{}
	for _, surface := range doc.UseCases {
		for _, mcp := range surface.ProductMCPs {
			if mcp.GenerateClientConfig {
				active[mcp.ID] = true
			}
		}
	}
	catalog, err := loadEmbeddedCatalogReadOnly()
	if err != nil {
		return err
	}
	for _, surface := range catalog {
		for _, mcp := range surface.ProductMCPs {
			if !mcp.GenerateClientConfig {
				continue
			}
			if err := ensure(mcp.ID+".mcp.json", active[mcp.ID], func(base string) ([]byte, error) {
				return productClientBytes(base, mcp)
			}); err != nil {
				return err
			}
		}
	}
	if err := ensure("home-assistant-owner.json", active["home-assistant"], homeAssistantOwnerBytes); err != nil {
		return err
	}
	if len(active) > 0 {
		_, err = view.WriteAtomic0600(marker, []byte(domain+"\n"))
	} else if exists {
		err = tx.RemoveRegularFile(marker, info)
	}
	return err
}

func productClientBytes(domain string, mcp ProductMCP) ([]byte, error) {
	url := productMCPURL(mcp.ID, mcp.Endpoint, domain)
	body := map[string]any{
		"name":      mcp.ID,
		"url":       url,
		"transport": mcp.Transport,
		"auth":      "oauth",
		"oauth": map[string]any{
			"clientIdNote": "Home Assistant IndieAuth uses the MCP client base URL as client_id. StackKits never writes an access token here.",
		},
	}
	return clientJSON(body)
}

func homeAssistantOwnerBytes(domain string) ([]byte, error) {
	setup, supported := appsetup.NativeActionMetadata("home-assistant-owner-bootstrap")
	if !supported {
		return nil, fmt.Errorf("Home Assistant owner setup metadata is unavailable")
	}
	owner := map[string]any{
		"role":             "owner",
		"credentialSource": "owner-supplied",
		"url":              productUIURL("home-assistant", domain),
		"nativeSetup": map[string]any{
			"action":                  "home-assistant-owner-bootstrap",
			"adapter":                 "standalone-compose",
			"requiresAppliedWorkload": true,
			"credentialsFile":         setup.CredentialsFile,
			"credentialFields":        setup.CredentialFields,
			"guideURL":                setup.GuideURL,
		},
	}
	return clientJSON(owner)
}

func clientJSON(value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func specDomainBase(spec map[string]any) string {
	network, _ := spec["network"].(map[string]any)
	domain, _ := network["domain"].(map[string]any)
	base, _ := domain["base"].(string)
	return strings.TrimSpace(base)
}

func productMCPURL(id, endpoint, domain string) string {
	path := strings.TrimSpace(endpoint)
	if path == "" {
		path = "/api/mcp"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return productUIURL(id, domain) + path
}

func productUIURL(id, domain string) string {
	if domain == "" {
		domain = models.DomainHomeLab
	}
	host := id
	if id == "home-assistant" {
		host = "smart-home"
	}
	return "https://" + host + "." + domain
}
