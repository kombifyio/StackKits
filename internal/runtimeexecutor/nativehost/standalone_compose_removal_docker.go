package nativehost

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

func (r standaloneComposeRemover) inspectVolume(ctx context.Context, name string) (dockerVolumeInspect, error) {
	raw, err := r.dockerCLI().Run(ctx, []string{"volume", "inspect", name})
	if err != nil {
		return dockerVolumeInspect{}, err
	}
	var values []dockerVolumeInspect
	if err := json.Unmarshal(raw, &values); err != nil || len(values) != 1 {
		return dockerVolumeInspect{}, errors.New("standalone Compose volume inspection is invalid")
	}
	if values[0].Name != name {
		return dockerVolumeInspect{}, errors.New("standalone Compose volume identity changed during inspection")
	}
	if values[0].Labels == nil {
		values[0].Labels = map[string]string{}
	}
	if values[0].Options == nil {
		values[0].Options = map[string]string{}
	}
	return values[0], nil
}

func (r standaloneComposeRemover) volumeNamePresent(ctx context.Context, name string) (bool, error) {
	filter, err := exactVolumeNameFilter(name)
	if err != nil {
		return false, err
	}
	raw, err := r.dockerCLI().Run(ctx, []string{"volume", "ls", "--filter", filter, "--format", "{{.Name}}"})
	if err != nil {
		return false, err
	}
	found := false
	for _, actual := range strings.Fields(string(raw)) {
		if !validStandaloneComposeVolumeName(actual) {
			return false, errors.New("volume listing returned an invalid name")
		}
		if actual == name {
			found = true
			continue
		}
		return false, errors.New("volume listing escaped the exact name filter")
	}
	return found, nil
}

func exactVolumeNameFilter(name string) (string, error) {
	if !validStandaloneComposeVolumeName(name) {
		return "", errors.New("standalone Compose volume name is outside the closed contract")
	}
	return "name=^" + regexp.QuoteMeta(name) + "$", nil
}

type osStandaloneComposeDockerCLI struct{}

func (osStandaloneComposeDockerCLI) Run(ctx context.Context, args []string) ([]byte, error) {
	if err := validateStandaloneComposeDockerArgs(args); err != nil {
		return nil, err
	}
	return runClosedDockerCLI(ctx, args)
}

// runClosedDockerCLI executes one already-validated fixed Docker argument
// vector. Each caller owns its closed-contract validator.
func runClosedDockerCLI(ctx context.Context, args []string) ([]byte, error) {
	executable, err := exec.LookPath("docker")
	if err != nil {
		return nil, &standaloneComposeProcessError{output: "docker-not-found", cause: err}
	}
	command := exec.CommandContext(ctx, executable, args...)
	command.Env = []string{"LANG=C", "LC_ALL=C"}
	if runtime.GOOS == "windows" {
		if directory := os.Getenv("ProgramFiles"); directory != "" {
			command.Env = append(command.Env, "ProgramFiles="+directory)
		}
	}
	output := &standaloneComposeBoundedBuffer{remaining: standaloneComposeOutputMax}
	command.Stdout, command.Stderr = output, output
	if err := command.Run(); err != nil {
		return nil, &standaloneComposeProcessError{
			output: boundedBasementCoreProcessDiagnostic(output.Bytes()), cause: err,
		}
	}
	if output.exceeded {
		return nil, &standaloneComposeProcessError{
			output: "output-exceeded", cause: errors.New("bounded process output exceeded"),
		}
	}
	return append([]byte(nil), output.Bytes()...), nil
}

func validateStandaloneComposeDockerArgs(args []string) error {
	if len(args) == 0 {
		return errors.New("standalone Compose docker contract is empty")
	}
	switch args[0] {
	case "inspect", "start", "restart", "stop", "rm":
		if len(args) != 2 || !validStandaloneComposeContainerID(args[1]) {
			return errors.New("standalone Compose container identity is outside the closed contract")
		}
		return nil
	case "ps":
		if len(args) == 3 && args[1] == "-aq" && args[2] == "--no-trunc" {
			return nil
		}
		if len(args) == 5 && args[1] == "-aq" && args[2] == "--no-trunc" && args[3] == "--filter" && strings.HasPrefix(args[4], "label=com.docker.compose.project=") && validStandaloneComposeVolumeName(strings.TrimPrefix(args[4], "label=com.docker.compose.project=")) {
			return nil
		}
		if len(args) != 5 || args[1] != "-aq" || args[2] != "--no-trunc" || args[3] != "--filter" ||
			!strings.HasPrefix(args[4], "id=") || !validStandaloneComposeContainerID(strings.TrimPrefix(args[4], "id=")) {
			return errors.New("standalone Compose container listing is outside the closed contract")
		}
		return nil
	case "image":
		if len(args) == 3 && args[1] == "inspect" && strings.HasPrefix(args[2], "sha256:") && validStandaloneComposeContainerID(strings.TrimPrefix(args[2], "sha256:")) {
			return nil
		}
	case "exec":
		if len(args) == 7 && validStandaloneComposeContainerID(args[1]) && (args[2] == "/usr/local/bin/python3" || args[2] == "/usr/bin/python3") && args[3] == "-I" && args[4] == "-S" && args[5] == "-c" && args[6] == adoptionConfigProbe {
			return nil
		}
		// The two file-based adoption profiles use fixed read-only probes.
		if len(args) == 5 && validStandaloneComposeContainerID(args[1]) && args[2] == "/bin/sh" && args[3] == "-c" &&
			(args[4] == cloudreveDataProbe || args[4] == vaultwardenDataProbe) {
			return nil
		}
	case "volume":
		if len(args) >= 2 && args[1] == "ls" {
			if len(args) != 6 || args[2] != "--filter" || args[4] != "--format" || args[5] != "{{.Name}}" {
				return errors.New("standalone Compose volume listing is outside the closed contract")
			}
			if live, retained := strings.CutPrefix(args[3], retainedCopyFilter); retained && validStandaloneComposeVolumeName(live) {
				return nil
			}
			if _, err := parseExactVolumeNameFilter(args[3]); err != nil {
				return err
			}
			return nil
		}
		if len(args) != 3 || (args[1] != "inspect" && args[1] != "rm") || !validStandaloneComposeVolumeName(args[2]) {
			return errors.New("standalone Compose volume identity is outside the closed contract")
		}
		return nil
	}
	return errors.New("standalone Compose docker contract rejected the requested operation")
}

func validStandaloneComposeContainerID(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validStandaloneComposeVolumeName(value string) bool {
	if value == "" || value != strings.TrimSpace(value) || strings.ContainsAny(value, " \t\n\r/") {
		return false
	}
	if value[0] == '-' || strings.HasPrefix(value, "--") {
		return false
	}
	if !isDockerNameAlphanumeric(value[0]) {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if isDockerNameAlphanumeric(c) || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isDockerNameAlphanumeric(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func parseExactVolumeNameFilter(filter string) (string, error) {
	if !strings.HasPrefix(filter, "name=^") || !strings.HasSuffix(filter, "$") {
		return "", errors.New("standalone Compose volume filter is outside the closed contract")
	}
	quoted := strings.TrimSuffix(strings.TrimPrefix(filter, "name=^"), "$")
	name := strings.ReplaceAll(quoted, `\.`, ".")
	if regexp.QuoteMeta(name) != quoted || !validStandaloneComposeVolumeName(name) {
		return "", errors.New("standalone Compose volume filter is outside the closed contract")
	}
	return name, nil
}
