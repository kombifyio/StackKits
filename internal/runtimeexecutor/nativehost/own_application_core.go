package nativehost

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

// ownApplicationCore is the installed core an own application runs beside.
type ownApplicationCore struct {
	project string
	// runtime is the directory of its Compose definition below
	// .stackkit/runtime.
	runtime string
	// routers are its Compose services that reach an application. Each joins the
	// private network of the application.
	routers []string
}

var (
	ownApplicationHomeCore  = ownApplicationCore{project: "stackkit-basement-core", runtime: "basement-core", routers: []string{"router", "router-remote"}}
	ownApplicationCloudCore = ownApplicationCore{project: "stackkit-" + cloudStandaloneCoreRuntimeName, runtime: cloudStandaloneCoreRuntimeName, routers: []string{"router"}}
	ownApplicationCores     = []ownApplicationCore{ownApplicationHomeCore, ownApplicationCloudCore}
)

// installedOwnApplicationCore is the core whose definition this workspace
// holds. A workspace never holds two (refuseOtherCoreCustody); one without a
// Cloud Kit core is a home.
func installedOwnApplicationCore(workspaceRoot string) (ownApplicationCore, error) {
	_, err := os.Lstat(filepath.Join(workspaceRoot, ".stackkit", "runtime", ownApplicationCloudCore.runtime, "compose.yaml"))
	if err == nil {
		return ownApplicationCloudCore, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return ownApplicationCore{}, errors.New("the installed core is unavailable")
	}
	return ownApplicationHomeCore, nil
}

// routerQuery lists the container of one router of the core.
func (c ownApplicationCore) routerQuery(service string) []string {
	return []string{"ps", "--all", "--filter", "label=com.docker.compose.project=" + c.project, "--filter", "label=com.docker.compose.service=" + service, "--format", "{{.ID}}", "--no-trunc"}
}

// RequirePrivateCloudRouterAPI refuses a Cloud Kit core of an earlier release,
// whose router serves its API to every container on one of its networks. An own
// application shares one with the router.
func RequirePrivateCloudRouterAPI(workspaceRoot string) error {
	definition, err := os.ReadFile(filepath.Join(workspaceRoot, ".stackkit", "runtime", ownApplicationCloudCore.runtime, "compose.yaml"))
	if err != nil {
		return errors.New("the installed Cloud Kit core is unavailable")
	}
	if !bytes.Contains(definition, []byte("- --entrypoints.traefik.address=127.0.0.1:8080\n")) {
		return errors.New("this Cloud Kit server still runs the core of an earlier release; run stackkit apply once, then create the application")
	}
	return nil
}
