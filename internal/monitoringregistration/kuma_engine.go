package monitoringregistration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Engine is the node's container engine as far as finding Kuma needs it.
type Engine interface {
	// RunningContainerIDs lists the IDs of the running containers.
	RunningContainerIDs(context.Context) ([]string, error)
	// Inspect returns the engine's inspect document of one container.
	Inspect(context.Context, string) ([]byte, error)
}

// DockerEngine runs the docker CLI with fixed arguments.
type DockerEngine struct{}

const engineOutputLimit = 4 << 20

func (DockerEngine) RunningContainerIDs(ctx context.Context) ([]string, error) {
	out, err := runDocker(ctx, "ps", "--no-trunc", "--quiet")
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (DockerEngine) Inspect(ctx context.Context, id string) ([]byte, error) {
	return runDocker(ctx, "inspect", "--type", "container", "--", id)
}

func runDocker(ctx context.Context, args ...string) ([]byte, error) {
	path, err := exec.LookPath("docker")
	if err != nil {
		return nil, errors.New("docker is not available on this node")
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, path, args...) // #nosec G204 -- fixed executable and arguments; ids come from the engine itself.
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() > engineOutputLimit {
		return nil, fmt.Errorf("docker %s answered more than %d bytes", args[0], engineOutputLimit)
	}
	return stdout.Bytes(), nil
}

type kumaInspect struct {
	ID     string `json:"Id"`
	Config struct {
		Image string   `json:"Image"`
		Env   []string `json:"Env"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode string `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Ports    map[string][]struct{ HostIP, HostPort string } `json:"Ports"`
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
	State struct {
		Running bool `json:"Running"`
	} `json:"State"`
}

// isKumaImage matches the upstream Uptime Kuma image from any registry, at any
// tag or digest.
func isKumaImage(ref string) bool {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if at := strings.IndexByte(ref, '@'); at >= 0 {
		ref = ref[:at]
	}
	if slash := strings.LastIndexByte(ref, '/'); slash >= 0 {
		if colon := strings.LastIndexByte(ref, ':'); colon > slash {
			ref = ref[:colon]
		}
	}
	return ref == "louislam/uptime-kuma" || strings.HasSuffix(ref, "/louislam/uptime-kuma")
}

// findKuma returns the address of every running Uptime Kuma: a published
// loopback or wildcard port first, the host network next, else the container's
// own address on its first network.
func findKuma(ctx context.Context, engine Engine) ([]string, error) {
	ids, err := engine.RunningContainerIDs(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		raw, err := engine.Inspect(ctx, id)
		if err != nil {
			continue
		}
		var docs []kumaInspect
		if json.Unmarshal(raw, &docs) != nil || len(docs) != 1 || !docs[0].State.Running || !isKumaImage(docs[0].Config.Image) {
			continue
		}
		if address := kumaAddress(docs[0]); address != "" {
			out = append(out, address)
		}
	}
	sort.Strings(out)
	return out, nil
}

func kumaAddress(doc kumaInspect) string {
	port := "3001"
	for _, env := range doc.Config.Env {
		if value, ok := strings.CutPrefix(env, "UPTIME_KUMA_PORT="); ok {
			if n, err := strconv.Atoi(value); err == nil && n > 0 && n < 65536 {
				port = value
			}
		}
	}
	for _, binding := range doc.NetworkSettings.Ports[port+"/tcp"] {
		host := binding.HostIP
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() && binding.HostPort != "" {
			return net.JoinHostPort(host, binding.HostPort)
		}
	}
	if doc.HostConfig.NetworkMode == "host" {
		return net.JoinHostPort("127.0.0.1", port)
	}
	names := make([]string, 0, len(doc.NetworkSettings.Networks))
	for name := range doc.NetworkSettings.Networks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if ip := net.ParseIP(doc.NetworkSettings.Networks[name].IPAddress); ip != nil {
			return net.JoinHostPort(ip.String(), port)
		}
	}
	return ""
}
