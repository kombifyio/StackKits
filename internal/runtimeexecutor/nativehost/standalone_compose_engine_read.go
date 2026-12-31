package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	dockerEngineReadTimeout = 10 * time.Second
	dockerEngineReadMax     = 4 << 20
)

// standaloneComposeEngineReader answers the two readbacks of an application
// call, the containers and the entry port, from the local Docker daemon itself. The
// Compose program asks the same daemon over the same socket for the same
// containers, but starting it for every look costs more than everything else
// an application call does. Every call reads anew and nothing is kept. Any
// other command goes to the Compose program.
type standaloneComposeEngineReader struct {
	client *http.Client
	other  standaloneComposeProcessRunner
}

func newStandaloneComposeEngineReader(other standaloneComposeProcessRunner) standaloneComposeProcessRunner {
	socket, local := strings.CutPrefix(ownLocalDockerEndpoint(), "unix://")
	if !local {
		return other
	}
	return standaloneComposeEngineReader{other: other, client: &http.Client{
		Timeout: dockerEngineReadTimeout,
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}},
	}}
}

func (r standaloneComposeEngineReader) Run(ctx context.Context, args []string, directory string) ([]byte, error) {
	if len(args) > 7 && args[0] == "compose" && args[1] == "--project-name" && args[7] == "ps" {
		return r.status(ctx, args[2])
	}
	return r.other.Run(ctx, args, directory)
}

// dockerEngineContainer is one entry of the daemon's container list.
type dockerEngineContainer struct {
	ID              string            `json:"Id"`
	Names           []string          `json:"Names"`
	Image           string            `json:"Image"`
	State           string            `json:"State"`
	Labels          map[string]string `json:"Labels"`
	NetworkSettings struct {
		Networks map[string]json.RawMessage `json:"Networks"`
	} `json:"NetworkSettings"`
}

// containers lists what Compose counts as the project: every container it
// created for a service, also a stopped one, and no one-off run.
func (r standaloneComposeEngineReader) containers(ctx context.Context, project string) ([]dockerEngineContainer, error) {
	if project == "" {
		return nil, errors.New("the Docker daemon is asked for one exact Compose project only")
	}
	filters, err := json.Marshal(map[string][]string{"label": {
		"com.docker.compose.project=" + project, "com.docker.compose.oneoff=False", "com.docker.compose.config-hash",
	}})
	if err != nil {
		return nil, err
	}
	var found []dockerEngineContainer
	return found, r.read(ctx, "/containers/json?all=1&filters="+url.QueryEscape(string(filters)), &found)
}

func (r standaloneComposeEngineReader) status(ctx context.Context, project string) ([]byte, error) {
	found, err := r.containers(ctx, project)
	if err != nil {
		return nil, err
	}
	statuses := make([]standaloneComposePS, len(found))
	failures := make(chan error, len(found))
	for index, container := range found {
		go func() {
			// The list carries neither the exit code nor the health.
			var state struct {
				ID    string `json:"Id"`
				State struct {
					Status   string `json:"Status"`
					ExitCode int    `json:"ExitCode"`
					Health   *struct {
						Status string `json:"Status"`
					} `json:"Health"`
				} `json:"State"`
			}
			err := r.read(ctx, "/containers/"+url.PathEscape(container.ID)+"/json", &state)
			if err == nil && (state.ID == "" || state.ID != container.ID) {
				err = errors.New("the Docker daemon answered for another container")
			}
			if err != nil {
				failures <- err
				return
			}
			labels := make([]string, 0, len(container.Labels))
			for _, key := range slices.Sorted(maps.Keys(container.Labels)) {
				labels = append(labels, key+"="+container.Labels[key])
			}
			status := standaloneComposePS{
				ID: container.ID, Name: strings.TrimPrefix(strings.Join(container.Names[:min(1, len(container.Names))], ""), "/"),
				Service: container.Labels["com.docker.compose.service"], Image: container.Image,
				State: state.State.Status, ExitCode: state.State.ExitCode, Labels: strings.Join(labels, ","),
				Networks: strings.Join(slices.Sorted(maps.Keys(container.NetworkSettings.Networks)), ","),
			}
			if state.State.Health != nil && state.State.Health.Status != "none" {
				status.Health = state.State.Health.Status
			}
			statuses[index] = status
			failures <- nil
		}()
	}
	for range found {
		err = errors.Join(err, <-failures)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(statuses)
}

// port names the one published address of a port of exactly the container that
// was admitted. Another container or two addresses are no exact answer.
func (r standaloneComposeEngineReader) port(ctx context.Context, containerID, private string) ([]byte, error) {
	if containerID == "" {
		return nil, errors.New("the Docker daemon is asked for the port of one exact container only")
	}
	var container struct {
		ID              string `json:"Id"`
		NetworkSettings struct {
			Ports map[string][]struct {
				HostIP   string `json:"HostIp"`
				HostPort string `json:"HostPort"`
			} `json:"Ports"`
		} `json:"NetworkSettings"`
	}
	if err := r.read(ctx, "/containers/"+url.PathEscape(containerID)+"/json", &container); err != nil {
		return nil, err
	}
	if container.ID != containerID {
		return nil, errors.New("the Docker daemon answered for another container")
	}
	published := container.NetworkSettings.Ports[private+"/tcp"]
	if len(published) != 1 {
		return nil, fmt.Errorf("the container publishes its port at %d addresses, want one", len(published))
	}
	return []byte(net.JoinHostPort(published[0].HostIP, published[0].HostPort)), nil
}

func (r standaloneComposeEngineReader) read(ctx context.Context, path string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	if err != nil {
		return errors.New("cannot prepare the question to the Docker daemon")
	}
	response, err := r.client.Do(request)
	if err != nil {
		return fmt.Errorf("the Docker daemon did not answer: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the Docker daemon refused the question (HTTP %d)", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, dockerEngineReadMax+1))
	if err != nil || len(raw) > dockerEngineReadMax || json.Unmarshal(raw, out) != nil {
		return errors.New("the Docker daemon gave no readable answer")
	}
	return nil
}
