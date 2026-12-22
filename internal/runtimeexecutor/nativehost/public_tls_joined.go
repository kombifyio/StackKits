package nativehost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// joinedCoreRouters reads the declared TLS routers of a Modern Homelab Cloud
// node. The joined core serves no Traefik router API, so the declaration comes
// from the labels of the running containers on its routing network, the only
// source its router has. That the router serves them is proven by the HTTPS
// request which follows, not by the labels.
func joinedCoreRouters(ctx context.Context) ([]traefikHTTPRouter, error) {
	ids, err := joinedCoreDocker(ctx, "ps", "--quiet", "--no-trunc",
		"--filter", "network="+joinedCoreNetwork, "--filter", "label=traefik.enable=true", "--filter", "status=running")
	if err != nil {
		return nil, fmt.Errorf("list the routed containers of the joined Cloud core: %w", err)
	}
	containers := strings.Fields(string(ids))
	if len(containers) == 0 {
		return nil, nil
	}
	raw, err := joinedCoreDocker(ctx, append([]string{"inspect", "--format", "{{json .Config.Labels}}"}, containers...)...)
	if err != nil {
		return nil, fmt.Errorf("read the routers of the joined Cloud core: %w", err)
	}
	return parseJoinedCoreRouters(raw)
}

// parseJoinedCoreRouters reads one JSON label map per line.
func parseJoinedCoreRouters(raw []byte) ([]traefikHTTPRouter, error) {
	const prefix, suffix = "traefik.http.routers.", ".rule"
	var routers []traefikHTTPRouter
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64<<10), publicTLSMaxStateBytes)
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) == 0 {
			continue
		}
		var labels map[string]string
		if err := json.Unmarshal(scanner.Bytes(), &labels); err != nil {
			return nil, fmt.Errorf("decode the routers of the joined Cloud core: %w", err)
		}
		for key, rule := range labels {
			if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
				continue
			}
			router := traefikHTTPRouter{Status: "enabled", Rule: rule}
			name := strings.TrimSuffix(key, suffix)
			if labels[name+".tls"] == "true" {
				router.TLS = &struct {
					CertResolver string `json:"certResolver"`
				}{CertResolver: labels[name+".tls.certresolver"]}
			}
			routers = append(routers, router)
		}
	}
	return routers, scanner.Err()
}

func joinedCoreDocker(ctx context.Context, arguments ...string) ([]byte, error) {
	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	command := exec.CommandContext(readCtx, "docker", arguments...) //nolint:gosec // fixed executable; the arguments are constants and container IDs Docker returned
	command.Env = []string{"LANG=C", "LC_ALL=C"}
	return command.Output()
}
