package nativehost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// verifyMarketplaceImagePin reads one component's running container back and
// compares its image with the selected pin. It only reads, so the post-start
// readiness retry may repeat it while a recreated container settles.
func (o *osMarketplaceOperations) verifyMarketplaceImagePin(ctx context.Context, directory string, image architecturev2renderer.MarketplaceComponentImage) error {
	raw, err := o.compose(ctx, directory, nil, "ps", "--quiet", image.ID)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(raw))
	if len(id) != 64 {
		return errors.New("Marketplace component has no single running identity")
	}
	actual, err := o.run(ctx, []string{"inspect", "--format", "{{.Config.Image}}", id}, nil, directory)
	if err != nil || strings.TrimSpace(string(actual)) != image.ImageRef+"@"+image.ImageDigest {
		return errors.New("Marketplace running image differs from its selected pin")
	}
	return nil
}

func (o *osMarketplaceOperations) run(ctx context.Context, args []string, input []byte, directory string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"--host", "unix:///var/run/docker.sock"}, args...)...)
	cmd.Dir = directory
	cmd.Stdin = bytes.NewReader(input)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "DOCKER_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := ""
		if start := strings.Index(stderr.String(), "Marketplace bootstrap postcondition failed:"); start >= 0 {
			detail = "; " + strings.Split(strings.TrimSpace(stderr.String()[start:]), "\n")[0]
		}
		return nil, fmt.Errorf("Marketplace Docker operation failed (%s)%s: %w", args[0], detail, err)
	}
	if stdout.Len() > 2<<20 {
		return nil, errors.New("Marketplace Docker output exceeds its bound")
	}
	return stdout.Bytes(), nil
}
func (o *osMarketplaceOperations) compose(ctx context.Context, directory string, input []byte, args ...string) ([]byte, error) {
	return o.run(ctx, append([]string{"compose", "--project-name", marketplaceProject, "--file", filepath.Join(directory, "compose.yaml")}, args...), input, directory)
}
func (o *osMarketplaceOperations) endpoint(ctx context.Context, directory string) (string, error) {
	raw, err := o.compose(ctx, directory, nil, "port", "coolify", "8080")
	if err != nil {
		return "", err
	}
	address := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(address, "127.0.0.1:") {
		return "", errors.New("Marketplace API must remain loopback-only")
	}
	return "http://" + address, nil
}

// marketplaceStepFailed names the Marketplace step behind a failure.
func marketplaceStepFailed(step string, err error) error {
	return fmt.Errorf("Marketplace step %s failed: %w", step, err)
}

// retryMarketplaceStep repeats one read-only readiness check until it passes
// or its bound expires. The interval keeps a failing API token below Coolify's
// 30 failed requests per minute.
func retryMarketplaceStep(ctx context.Context, step string, bound, interval time.Duration, check func(context.Context) error) error {
	deadline := time.NewTimer(bound)
	defer deadline.Stop()
	for {
		err := check(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return marketplaceStepFailed(step, errors.Join(err, ctx.Err()))
		case <-deadline.C:
			return marketplaceStepFailed(step, err)
		case <-time.After(interval):
		}
	}
}

func waitMarketplaceHTTP(ctx context.Context, endpoint string) error {
	return waitPlatformHTTP(ctx, endpoint, "/api/health", "Marketplace")
}

// waitPlatformHTTP waits until a Layer-2 platform's private loopback API
// answers its health path.
func waitPlatformHTTP(ctx context.Context, endpoint, path, label string) error {
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+path, nil)
		if err != nil {
			return err
		}
		reply, err := client.Do(req)
		if err == nil {
			reply.Body.Close()
			if reply.StatusCode == 200 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New(label + " private API did not become healthy")
		case <-time.After(time.Second):
		}
	}
}
func verifyMarketplaceAPI(ctx context.Context, endpoint, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/api/v1/projects", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	reply, err := client.Do(req)
	if err != nil {
		return errors.New("Marketplace authenticated API readback failed")
	}
	defer reply.Body.Close()
	if reply.StatusCode != 200 {
		return errors.New("Marketplace API token did not authorize project readback")
	}
	return nil
}

func (o *osMarketplaceOperations) verifyPrivateUI(ctx context.Context, d architecturev2renderer.MarketplaceCoolifyDocument) error {
	coreProject, coreNetwork, err := marketplaceCoreRuntime(d)
	if err != nil {
		return err
	}
	return verifyKitRouterDeniesAnonymous(ctx, o.workspace, "Marketplace", coreProject, coreNetwork, d.Route.Host, func(ctx context.Context, args []string) ([]byte, error) {
		return o.run(ctx, args, nil, o.workspace)
	})
}
