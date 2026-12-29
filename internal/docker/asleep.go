package docker

import (
	"errors"
	"fmt"
	"strings"
)

// ErrEngineStopped says that Docker is stopped while its socket still waits:
// any question to it would start it, so none was asked.
var ErrEngineStopped = errors.New("Docker is stopped and was not asked, because a question would start it")

// ErrEngineUnclear says that systemd did not name a settled state of Docker: it
// starts, stops or could not be described. It may run containers, and a
// question may start it, so none was asked.
var ErrEngineUnclear = errors.New("Docker is neither clearly running nor clearly stopped and was not asked")

// EngineMayBeAsked returns nil while a question starts nothing, ErrEngineStopped
// only for an engine that surely is stopped, and else ErrEngineUnclear. show returns what `systemctl show --property=ActiveState <unit>`
// printed. It is for a host that runs systemd; nothing else wakes an engine.
func EngineMayBeAsked(show func(unit string) (string, error)) error {
	state := func(unit string) (string, error) {
		output, err := show(unit)
		if err != nil {
			return "", err
		}
		value, found := strings.CutPrefix(strings.TrimSpace(output), "ActiveState=")
		if !found || value == "" {
			return "", fmt.Errorf("systemd did not describe %s", unit)
		}
		return value, nil
	}
	socket, err := state("docker.socket")
	if err != nil {
		return errors.Join(ErrEngineUnclear, err)
	}
	if socket == "inactive" || socket == "failed" {
		return nil // Nothing waits for a question.
	}
	service, err := state("docker.service")
	if err != nil {
		return errors.Join(ErrEngineUnclear, err)
	}
	switch service {
	case "active", "reloading":
		return nil
	case "inactive", "failed":
		return ErrEngineStopped
	}
	return fmt.Errorf("%w: docker.service is %s", ErrEngineUnclear, service)
}
