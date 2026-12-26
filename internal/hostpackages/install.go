// Package hostpackages installs distribution packages on this server for a
// StackKits command that needs them.
package hostpackages

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// aptGet and Environment ask nobody, restart no service and leave configuration
// files as they are.
const aptGet = "apt-get -q -y --no-install-recommends -o DPkg::Lock::Timeout=420" +
	" -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold "

// Environment is what an installation needs to ask nobody.
var Environment = []string{"DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1", "LC_ALL=C"}

// proxies are the settings of a server that reaches the internet through one.
var proxies = []string{"http_proxy", "https_proxy", "no_proxy", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"}

// Script is the shell command that installs packages. It also reads the package
// lists, which can be outdated or empty on a new server. It removes no package
// but one named with a trailing "-", which a wanted one takes the place of.
func Script(packages ...string) string {
	install := aptGet + "--no-remove install " + strings.Join(packages, " ")
	for _, name := range packages {
		if replaced, ok := strings.CutSuffix(name, "-"); ok {
			install = aptGet + "install " + strings.Join(packages, " ")
			install = install + " -s | awk '$1 == \"Remv\" && $2 != \"" + replaced + "\" { print \"E: \" $2 \" would be removed\"; f = 1 } END { exit f }' && " + install
			break
		}
	}
	return "{ " + install + "; } || { " + aptGet + "update && " + install + "; }"
}

// ErrBusy is a new server that still installs its first updates, or an
// installation of an earlier call that goes on.
var ErrBusy = errors.New("this server is installing other packages right now; repeat in a few minutes")

// Runner runs a program and returns what it printed; a nonzero exit is an error.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// Install runs apt-get in the unit stackkit-<unit>, never as a child of this
// process. The Homelab's executor does not see the kernel modules (systemd's
// ProtectKernelModules), and a package that rebuilds the start image there
// builds one without drivers: the server does not start again. A unit of its own
// also outlives this command, and a restart of the server waits for it.
func Install(ctx context.Context, run Runner, unit string, packages ...string) error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		_, err := run(ctx, "env", append(slices.Clone(Environment), "/bin/sh", "-c", Script(packages...))...)
		return err
	}
	output := "/run/stackkit/" + unit + ".log"
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil { // #nosec G301 -- holds only what apt-get printed.
		return err
	}
	call := []string{"--quiet", "--collect", "--wait", "--unit=stackkit-" + unit, "--property=After=network.target",
		"--property=KillSignal=SIGCONT", "--property=TimeoutStopSec=30min",
		"--property=StandardOutput=truncate:" + output, "--property=StandardError=inherit"}
	for _, variable := range Environment {
		call = append(call, "--setenv="+variable)
	}
	for _, name := range proxies {
		if value := os.Getenv(name); value != "" {
			call = append(call, "--setenv="+name+"="+value)
		}
	}
	reply, err := run(ctx, "systemd-run", append(call, "/bin/sh", "-c", Script(packages...))...)
	if err == nil {
		return nil
	}
	if ctx.Err() != nil || strings.Contains(reply, "already loaded") || strings.Contains(reply, "already exists") {
		return ErrBusy
	}
	printed, _ := os.ReadFile(output) // #nosec G304 -- a fixed folder and a unit name of ours.
	if packagesLocked.Match(printed) {
		return ErrBusy
	}
	var problems []string
	for line := range strings.Lines(string(printed)) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "E: ") {
			problems = append(problems, strings.TrimPrefix(line, "E: "))
		}
	}
	return fmt.Errorf("apt-get: %s: %w", strings.Join(problems, "; "), err)
}

var packagesLocked = regexp.MustCompile(`(?mi)^E: .*(could not get lock|unable to lock|unable to acquire the dpkg frontend lock)`)
