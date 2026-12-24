package nativehost

import (
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// openCodePasswordEnvironment is the password OpenCode's server accepts. Unset,
// OpenCode makes a new one at every start and prints it in its log.
const openCodePasswordEnvironment = "OPENCODE_PASSWORD"

// resolveApplicationPassword returns the password the Access Gate presents to
// this application. It is no secret slot of the StackSpec: nobody enters or
// reads it, and a new required slot would stop generate on every home that has
// the application already. Apply mints it once; an inspection only reads it, so
// a home that has not applied this release yet renders what it runs.
func resolveApplicationPassword(workspace string, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor, ensure bool) (string, error) {
	name := accessgatetable.ApplicationToolSignIn(bundle.ModuleRef)
	if name == "" {
		return "", nil
	}
	if ensure {
		return localevidence.EnsureApplicationSignIn(workspace, name)
	}
	return localevidence.LoadApplicationSignIn(workspace, name)
}

// applyApplicationPassword hands the password to the application through the
// project's private .env, like every other workload secret.
func applyApplicationPassword(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	password string,
	service *standaloneComposeService,
	secretValues map[string]string,
) {
	if password == "" || component.ID != bundle.EntryComponent {
		return
	}
	variable := standaloneComposeSecretVariable(component.ID, openCodePasswordEnvironment)
	secretValues[variable] = password
	service.Environment[openCodePasswordEnvironment] = "${" + variable + ":?required}"
}
