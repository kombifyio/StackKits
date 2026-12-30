package ownapplication

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

// storedVolumes maps every Docker volume of an application, by its identity
// inside the Compose project, to the path it is mounted at. The one container
// of v1, v2 and v4 is the service app with the volume data.
func storedVolumes(a contract.Application) map[string]string {
	stored := map[string]string{}
	if a.Volume != nil {
		stored["app-data"] = a.Volume.MountPath
	}
	for _, s := range a.Services {
		for _, volume := range s.VolumeList() {
			stored[s.Name+"-"+volume.Name] = volume.MountPath
		}
	}
	return stored
}

// admitRetainedData keeps data a removal left behind where it was. As soon as
// one side is v5 every kept volume has to return under its name and path, and
// the new document may add others; among v1 to v4 the volumes stay identical.
func admitRetainedData(prior, next contract.Application) error {
	if prior.APIVersion == contract.APIVersionV5 || next.APIVersion == contract.APIVersionV5 {
		declared := storedVolumes(next)
		for identity, mountPath := range storedVolumes(prior) {
			if declared[identity] != mountPath {
				return fmt.Errorf("retained data must keep its original mount path: the document has to declare the kept volume %s at %s", identity, mountPath)
			}
		}
		return nil
	}
	if prior.Volume != nil && !reflect.DeepEqual(prior.Volume, next.Volume) || prior.IsProject() && ownApplicationVolumesDiffer(prior, next) {
		return errors.New("retained data must keep its original mount path")
	}
	return nil
}

// routerNames are the names an application takes in the home's router, for
// each of its addresses.
func routerNames(a contract.Application) []string {
	names := []string{}
	for _, route := range a.RouteList() {
		for _, suffix := range []string{"", "-gate", "-remote", "-gate-remote", "-kombify-session"} {
			names = append(names, route.Label()+suffix)
		}
	}
	return names
}

// admitAddresses refuses an address another application of this home already
// has: own-<name>-<suffix> may be the hostname of an application called
// <name>-<suffix>, and a removed one with kept data may return to its own.
func admitAddresses(s State, next contract.Application) error {
	names := routerNames(next)
	for name, record := range s.Applications {
		other := record.Bundle.Application
		if record.State == "removed" && !other.HasVolume() {
			continue
		}
		if name == next.Name || next.APIVersion != contract.APIVersionV5 && other.APIVersion != contract.APIVersionV5 {
			continue
		}
		if slices.ContainsFunc(routerNames(other), func(taken string) bool { return slices.Contains(names, taken) }) {
			return fmt.Errorf("a web address of this application collides with the own application %s; choose another name or suffix", name)
		}
	}
	return nil
}

// minSecretLiteral is the shortest secret looked for in reviewed text; a
// shorter one would match ordinary words.
const minSecretLiteral = 8

// refuseSecretText refuses a start command, configuration file or plain
// environment value that spells out a secret handed in beside the document. The
// document is stored, printed and digested, so a secret belongs into it only as
// a reference.
func refuseSecretText(a contract.Application, material map[string]string) error {
	spelled := func(text string) bool {
		for _, value := range material {
			if len(value) >= minSecretLiteral && strings.Contains(text, value) {
				return true
			}
		}
		return false
	}
	environment := func(owner string, variables map[string]string) error {
		for _, key := range slices.Sorted(maps.Keys(variables)) {
			if spelled(variables[key]) {
				return fmt.Errorf("the plain environment variable %s of %s contains the value of a secret; declare the variable in secretRefs, or choose another value for the secret", key, owner)
			}
		}
		return nil
	}
	if err := environment("the application", a.Environment); err != nil {
		return err
	}
	for _, s := range a.Services {
		if err := environment("service "+s.Name, s.Environment); err != nil {
			return err
		}
		texts := append(slices.Clone(s.Command), s.Entrypoint...)
		for _, file := range s.ConfigFiles {
			texts = append(texts, file.Content)
		}
		if slices.ContainsFunc(texts, spelled) {
			return fmt.Errorf("a start command or configuration file of service %s contains a secret; refer to it as {{secret:<VARIABLE>}} in a file, or read its variable", s.Name)
		}
	}
	return nil
}

// reviewRoutes lists every address of a v5 application in the result, and says
// in its notice which of them, or which paths, open without the Homelab
// sign-in.
func (x *execution) reviewRoutes() {
	routes := architecturev2renderer.OwnApplicationAccessRoutes(x.bundle)
	x.out.Route = &routes[0]
	if x.bundle.Application.APIVersion != contract.APIVersionV5 {
		if !x.bundle.Application.Protected() {
			x.out.NetworkNotice += "; without a sign-in it answers on the home network only, also when the homelab opens away from home"
		}
		return
	}
	x.out.Routes = routes
	for _, route := range x.bundle.Application.RouteList() {
		if !route.Protected() {
			x.out.NetworkNotice += "; " + route.Hostname + " has no sign-in and answers on the home network only, also when the homelab opens away from home"
		}
		if len(route.SignInExceptions) != 0 {
			x.out.NetworkNotice += "; on the home network " + route.Hostname + " opens " + strings.Join(route.SignInExceptions, ", ") + " and everything below without the homelab sign-in, because the application signs in there itself; away from home the sign-in stays"
		}
	}
}
