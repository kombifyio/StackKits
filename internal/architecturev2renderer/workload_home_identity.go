package architecturev2renderer

import (
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/engine"
)

// governedHomeIdentityComponents lists specialized components that
// may reach the home identity provider server-side and hold a Pocket ID
// client. Both rights exist for native OIDC sign-in; they are never generic.
var governedHomeIdentityComponents = map[string]string{
	homeAssistantWorkloadModuleID: "home-assistant",
}

var pocketIDTemplatePlaceholder = regexp.MustCompile(`\{\{[^}]*\}\}`)

// PocketIDTemplatePlaceholders are the only substitutions a Pocket ID client
// environment template may use.
var PocketIDTemplatePlaceholders = []string{"{{issuer}}", "{{clientId}}", "{{clientSecret}}", "{{origin}}"}

// validateHomeIdentityRights admits server-side identity reach and a Pocket
// ID client only for governed components, and a client only together with
// that reach (the application talks to Pocket ID itself).
func validateHomeIdentityRights(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if err := validateJellyfinSSOPlugin(moduleRef, component, path); err != nil {
		return err
	}
	if err := validateHomeAssistantOIDC(moduleRef, component, path); err != nil {
		return err
	}
	access, client := component.HomeIdentityAccess, component.PocketIDClient
	if access == nil && client == nil {
		return nil
	}
	if declared, standard := standardAppModuleComponent(moduleRef, component.ID); standard {
		wantAccess, wantClient := appModuleIdentityTraits(declared.Traits)
		if !reflect.DeepEqual(access, wantAccess) || !reflect.DeepEqual(client, wantClient) {
			return fail(ErrInvalidPlan, path, "home identity rights differ from the module declaration")
		}
	} else if governedHomeIdentityComponents[moduleRef] != component.ID {
		return fail(ErrInvalidPlan, path, "home identity access is admitted only for governed native OIDC applications")
	}
	if access == nil || !strings.HasPrefix(access.CABundleTarget, "/") || len(access.CABundleEnvironment) == 0 {
		return fail(ErrInvalidPlan, path+".homeIdentityAccess", "requires a CA bundle target and its trust variables")
	}
	for _, name := range access.CABundleEnvironment {
		if _, clash := component.Environment[name]; clash {
			return fail(ErrInvalidPlan, path+".homeIdentityAccess", "trust variable %q is also a declared variable", name)
		}
	}
	if client == nil {
		return nil
	}
	if (client.CallbackPath == "") == (len(client.CallbackURLs) == 0) || (len(client.Environment) == 0 && client.Configuration == nil) != client.BesideOwnLogin {
		return fail(ErrInvalidPlan, path+".pocketIDClient", "requires exactly one callback representation and its sign-in settings")
	}
	if client.WithoutPKCE && client.Public {
		return fail(ErrInvalidPlan, path+".pocketIDClient.withoutPKCE", "a public client has only PKCE to guard its code")
	}
	if client.CallbackPath != "" && !strings.HasPrefix(client.CallbackPath, "/") {
		return fail(ErrInvalidPlan, path+".pocketIDClient.callbackPath", "must be an absolute same-origin path")
	}
	for index, callback := range client.CallbackURLs {
		if strings.TrimSpace(callback) == "" {
			return fail(ErrInvalidPlan, path+".pocketIDClient.callbackURLs", "callback %d is empty", index)
		}
		for _, placeholder := range pocketIDTemplatePlaceholder.FindAllString(callback, -1) {
			if !slices.Contains(PocketIDTemplatePlaceholders, placeholder) {
				return fail(ErrInvalidPlan, path+".pocketIDClient.callbackURLs", "callback %d uses an unknown placeholder", index)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(client.Environment)) {
		_, public := component.Environment[name]
		_, secret := component.SecretEnvironment[name]
		if public || secret || slices.Contains(access.CABundleEnvironment, name) {
			return fail(ErrInvalidPlan, path+".pocketIDClient", "sign-in variable %q is also declared elsewhere", name)
		}
		for _, placeholder := range pocketIDTemplatePlaceholder.FindAllString(client.Environment[name], -1) {
			if !slices.Contains(PocketIDTemplatePlaceholders, placeholder) {
				return fail(ErrInvalidPlan, path+".pocketIDClient", "sign-in variable %q uses an unknown placeholder", name)
			}
		}
	}
	if client.Configuration != nil {
		if !strings.HasPrefix(client.Configuration.Target, "/") || strings.TrimSpace(client.Configuration.Body) == "" ||
			(!client.Public && !strings.Contains(client.Configuration.Body, "{{clientSecret}}")) {
			return fail(ErrInvalidPlan, path+".pocketIDClient.configuration", "requires an absolute target and a client-secret template")
		}
		for _, placeholder := range pocketIDTemplatePlaceholder.FindAllString(client.Configuration.Body, -1) {
			if !slices.Contains(PocketIDTemplatePlaceholders, placeholder) {
				return fail(ErrInvalidPlan, path+".pocketIDClient.configuration", "uses an unknown placeholder")
			}
		}
	}
	return nil
}

// ApplicationDeliveryHomeIdentityAccess is the governed server-side identity
// reach of one component.
type ApplicationDeliveryHomeIdentityAccess struct {
	CABundleTarget      string
	CABundleEnvironment []string
}

// ApplicationDeliveryPocketIDClient is the governed Pocket ID client of one
// component; Environment values are unsubstituted templates.
type ApplicationDeliveryPocketIDClient struct {
	Public      bool
	WithoutPKCE bool
	// BesideOwnLogin names an application that also has a password of its own: it
	// starts without this sign-in, which its setup adds to the running one.
	BesideOwnLogin bool
	CallbackURLs   []string
	Environment    map[string]string
	Configuration  *ApplicationDeliveryPocketIDClientConfiguration
}

// ApplicationDeliveryPocketIDClientConfiguration is an owner-only runtime
// file template. It remains secret-free in the immutable workload artifact.
type ApplicationDeliveryPocketIDClientConfiguration struct {
	Target string
	Body   string
}

func appModuleIdentityTraits(traits engine.AppModuleV3Traits) (*selectedPaaSHomeIdentityAccess, *selectedPaaSPocketIDClient) {
	var accessBinding *selectedPaaSHomeIdentityAccess
	var clientBinding *selectedPaaSPocketIDClient
	if access := traits.HomeIdentityAccess; access != nil {
		accessBinding = &selectedPaaSHomeIdentityAccess{
			CABundleTarget:      access.CABundleTarget,
			CABundleEnvironment: slices.Clone(access.CABundleEnvironment),
		}
	}
	if client := traits.PocketIDClient; client != nil {
		pc := &selectedPaaSPocketIDClient{
			Public:         client.PublicClient,
			WithoutPKCE:    client.WithoutPKCE,
			BesideOwnLogin: client.BesideOwnLogin,
			CallbackPath:   client.CallbackPath,
			CallbackURLs:   slices.Clone(client.CallbackURLs),
			Environment:    maps.Clone(client.Environment),
		}
		if client.Configuration != nil {
			pc.Configuration = &selectedPaaSPocketIDClientConfiguration{
				Target: client.Configuration.Target,
				Body:   client.Configuration.Body,
			}
		}
		clientBinding = pc
	}
	return accessBinding, clientBinding
}

func homeIdentityDescriptors(component selectedPaaSRuntimeComponent) (*ApplicationDeliveryHomeIdentityAccess, *ApplicationDeliveryPocketIDClient) {
	var access *ApplicationDeliveryHomeIdentityAccess
	if component.HomeIdentityAccess != nil {
		access = &ApplicationDeliveryHomeIdentityAccess{
			CABundleTarget:      component.HomeIdentityAccess.CABundleTarget,
			CABundleEnvironment: append([]string(nil), component.HomeIdentityAccess.CABundleEnvironment...),
		}
	}
	var client *ApplicationDeliveryPocketIDClient
	if component.PocketIDClient != nil {
		callbackURLs := append([]string(nil), component.PocketIDClient.CallbackURLs...)
		if component.PocketIDClient.CallbackPath != "" {
			callbackURLs = []string{"{{origin}}" + component.PocketIDClient.CallbackPath}
		}
		client = &ApplicationDeliveryPocketIDClient{
			CallbackURLs:   callbackURLs,
			Public:         component.PocketIDClient.Public,
			WithoutPKCE:    component.PocketIDClient.WithoutPKCE,
			BesideOwnLogin: component.PocketIDClient.BesideOwnLogin,
			Environment:    maps.Clone(component.PocketIDClient.Environment),
		}
		if configuration := component.PocketIDClient.Configuration; configuration != nil {
			client.Configuration = &ApplicationDeliveryPocketIDClientConfiguration{Target: configuration.Target, Body: configuration.Body}
		}
	}
	return access, client
}
