package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// appModuleSettingPlaceholder stands for the setting's value in the arguments
// and environment values of a variant.
const appModuleSettingPlaceholder = "{value}"

// Setting returns the declared setting with the ID.
func (m AppModuleV3) Setting(id string) (AppModuleV3Setting, bool) {
	index := slices.IndexFunc(m.Settings, func(setting AppModuleV3Setting) bool { return setting.ID == id })
	if index < 0 {
		return AppModuleV3Setting{}, false
	}
	return m.Settings[index], true
}

// OwnSettingVariants are the component's variants of the settings the module
// realizes itself; the plan materializes the others.
func (m AppModuleV3) OwnSettingVariants(component AppModuleV3Component) []AppModuleV3SettingVariant {
	var own []AppModuleV3SettingVariant
	for _, variant := range component.SettingVariants {
		if setting, declared := m.Setting(variant.SettingRef); declared && !setting.PlanInput {
			own = append(own, variant)
		}
	}
	return own
}

// AppModuleSettingText is the text a variant matches and an app reads: "true"
// and "false", a whole number in decimal, or the text itself.
func AppModuleSettingText(value any) (string, error) {
	switch typed := value.(type) {
	case bool:
		return strconv.FormatBool(typed), nil
	case string:
		return typed, nil
	case json.Number:
		number, err := strconv.ParseInt(typed.String(), 10, 64)
		return strconv.FormatInt(number, 10), err
	case float64:
		if typed != float64(int64(typed)) {
			return "", fmt.Errorf("%v is no whole number", typed)
		}
		return strconv.FormatInt(int64(typed), 10), nil
	}
	return "", fmt.Errorf("%T is no setting value", value)
}

// ModuleSettingValue checks that the module itself realizes the setting and
// admits the text, so a bundle cannot smuggle in another value.
func (m AppModuleV3) ModuleSettingValue(id, text string) error {
	setting, declared := m.Setting(id)
	if !declared || setting.PlanInput {
		return fmt.Errorf("module %s realizes no setting %q", m.ModuleRef, id)
	}
	switch setting.Type {
	case "boolean":
		if text != "true" && text != "false" {
			return fmt.Errorf("setting %q takes true or false", id)
		}
	case "integer":
		number, err := strconv.ParseInt(text, 10, 64)
		if err != nil || setting.Min != nil && number < *setting.Min || setting.Max != nil && number > *setting.Max {
			return fmt.Errorf("setting %q takes a whole number inside its declared range", id)
		}
	case "enum":
		if !slices.Contains(setting.EnumValues, text) {
			return fmt.Errorf("setting %q takes one of %s", id, strings.Join(setting.EnumValues, ", "))
		}
	case AppModuleSettingTypeIdentity:
		if _, err := resolvedplan.DecodeBrandProjection(text); err != nil {
			return fmt.Errorf("setting %q holds no Stack Identity", id)
		}
	default:
		if strings.ContainsFunc(text, unicode.IsControl) {
			return fmt.Errorf("setting %q takes a single line", id)
		}
	}
	return nil
}

// variantText converts the setting's value into what the app reads.
func (v AppModuleV3SettingVariant) variantText(value string) (string, error) {
	if v.Factor <= 1 {
		return value, nil
	}
	number, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return "", fmt.Errorf("setting %q takes a whole number", v.SettingRef)
	}
	return strconv.FormatInt(number*v.Factor, 10), nil
}

// environmentNames are the variables the variant writes.
func (v AppModuleV3SettingVariant) environmentNames() []string {
	names := slices.Collect(maps.Keys(v.Environment))
	if v.ValueEnvironment != "" {
		names = append(names, v.ValueEnvironment)
	}
	if v.JSONEnvironment != nil {
		names = append(names, v.JSONEnvironment.Name)
	}
	return names
}

// withSignInField sets one text in the file the pocketIDClient trait writes.
// The declaration stays untouched.
func (traits AppModuleV3Traits) withSignInField(path []string, text string) (AppModuleV3Traits, error) {
	if traits.PocketIDClient == nil || traits.PocketIDClient.Configuration == nil {
		return traits, errors.New("the component writes no sign-in file")
	}
	client := *traits.PocketIDClient
	configuration := *client.Configuration
	body, err := AppModuleV3JSONEnvironment{Name: configuration.Target, Path: path, Value: text}.apply(configuration.Body, text)
	if err != nil {
		return traits, err
	}
	configuration.Body, client.Configuration, traits.PocketIDClient = body, &configuration, &client
	return traits, nil
}

// apply sets the field in the variable's JSON object. Without a declared value
// "true", "false" and a whole number keep their JSON type.
func (field AppModuleV3JSONEnvironment) apply(current, text string) (string, error) {
	document := map[string]any{}
	if current != "" {
		decoder := json.NewDecoder(strings.NewReader(current))
		decoder.UseNumber()
		if err := decoder.Decode(&document); err != nil {
			return "", fmt.Errorf("%s holds no JSON object: %w", field.Name, err)
		}
	}
	value := field.Value
	if value == nil {
		value = text
		if number, err := strconv.ParseInt(text, 10, 64); err == nil {
			value = number
		} else if text == "true" || text == "false" {
			value = text == "true"
		}
	}
	parent := document
	for _, key := range field.Path[:len(field.Path)-1] {
		child, exists := parent[key]
		if !exists {
			child = map[string]any{}
			parent[key] = child
		}
		object, ok := child.(map[string]any)
		if !ok {
			return "", fmt.Errorf("%s holds no object at %s", field.Name, key)
		}
		parent = object
	}
	parent[field.Path[len(field.Path)-1]] = value
	encoded, err := json.Marshal(document)
	return string(encoded), err
}

// AppModuleWithSettings applies the variant each of the owner's settings
// selects. A value no variant answers is refused. The declaration stays
// untouched.
func AppModuleWithSettings(component AppModuleV3Component, settings map[string]string) (AppModuleV3Component, error) {
	if len(component.SettingVariants) == 0 {
		return component, nil
	}
	environment, secrets := maps.Clone(component.Environment), maps.Clone(component.SecretEnvironment)
	command, answered := slices.Clone(component.Command), map[string]bool{}
	for _, variant := range component.SettingVariants {
		value := settings[variant.SettingRef]
		if value != "" {
			matches := variant.Value == "" || variant.Value == value
			answered[variant.SettingRef] = answered[variant.SettingRef] || matches
			if !matches {
				continue
			}
		} else if !variant.Default {
			continue
		}
		text, err := variant.variantText(value)
		if err != nil {
			return component, err
		}
		if variant.Template != nil {
			brand, err := resolvedplan.DecodeBrandProjection(value)
			if err == nil {
				text, err = brand.FillTemplate(variant.Template.Format, variant.Template.Parts)
			}
			if err != nil {
				return component, fmt.Errorf("setting %q: %w", variant.SettingRef, err)
			}
			if text == "" {
				continue
			}
		}
		if variant.File != "" {
			files := maps.Clone(component.SettingFiles)
			if files == nil {
				files = map[string]string{}
			}
			files[variant.File] = text
			component.SettingFiles = files
		}
		if field := variant.SignInConfiguration; field != nil {
			if component.Traits, err = component.Traits.withSignInField(field.Path, text); err != nil {
				return component, fmt.Errorf("setting %q: %w", variant.SettingRef, err)
			}
		}
		for _, argument := range variant.Arguments {
			command = append(command, strings.ReplaceAll(argument, appModuleSettingPlaceholder, text))
		}
		if environment == nil && len(variant.environmentNames()) != 0 {
			environment = map[string]string{}
		}
		for name, template := range variant.Environment {
			environment[name] = strings.ReplaceAll(template, appModuleSettingPlaceholder, text)
		}
		if variant.ValueEnvironment != "" {
			environment[variant.ValueEnvironment] = text
		}
		if field := variant.JSONEnvironment; field != nil {
			if environment[field.Name], err = field.apply(environment[field.Name], text); err != nil {
				return component, fmt.Errorf("setting %q: %w", variant.SettingRef, err)
			}
		}
		maps.Copy(secrets, variant.SecretEnvironment)
		component.Egress = component.Egress || variant.Egress
	}
	for setting, matched := range answered {
		if !matched {
			return component, fmt.Errorf("setting %q has no declared variant for the owner's value", setting)
		}
	}
	component.Command, component.Environment, component.SecretEnvironment = command, environment, secrets
	return component, nil
}

// CheckAppModuleV3Settings checks every setting a module declaration realizes
// itself: some component answers each value, and the declared default is what
// the app already runs with. The generator calls it before it embeds a
// declaration; a decoded declaration passed it.
func CheckAppModuleV3Settings(module AppModuleV3) error {
	path := "modules." + module.ModuleRef
	for index, setting := range module.Settings {
		if setting.PlanInput {
			continue
		}
		field := fmt.Sprintf("%s.settings[%d]", path, index)
		values, err := appModuleSettingSamples(setting)
		if err != nil {
			return fail(ErrInvalidModule, field, "%v", err)
		}
		if setting.Default == nil && setting.Type != AppModuleSettingTypeIdentity {
			return fail(ErrInvalidModule, field+".default", "setting %q must state the value the app runs with while it is unset", setting.ID)
		}
		realized := false
		for _, component := range module.Components {
			if !slices.ContainsFunc(component.SettingVariants, func(variant AppModuleV3SettingVariant) bool { return variant.SettingRef == setting.ID }) {
				continue
			}
			realized = true
			if err := appModuleSettingBindingsFree(setting, component); err != nil {
				return fail(ErrInvalidModule, field, "%s: %v", component.ID, err)
			}
			unset, err := AppModuleWithSettings(component, nil)
			if err != nil {
				return fail(ErrInvalidModule, field, "%v", err)
			}
			changes := false
			for _, value := range values {
				selected, err := AppModuleWithSettings(component, map[string]string{setting.ID: value})
				if err != nil {
					return fail(ErrInvalidModule, field, "%s: %v", component.ID, err)
				}
				changes = changes || !reflect.DeepEqual(selected.Environment, unset.Environment) || !slices.Equal(selected.Command, unset.Command) ||
					!reflect.DeepEqual(selected.Traits, unset.Traits) || len(selected.SettingFiles) != 0
			}
			if !changes {
				return fail(ErrInvalidModule, field, "setting %q changes nothing in %s", setting.ID, component.ID)
			}
			if err := appModuleSettingDefaultHolds(setting, component, unset); err != nil {
				return fail(ErrInvalidModule, field+".default", "%s: %v", component.ID, err)
			}
		}
		if !realized {
			return fail(ErrInvalidModule, field, "setting %q has no effect: no component declares a settingVariant for it", setting.ID)
		}
	}
	return nil
}

// appModuleSettingBindingsFree refuses a variant that writes a variable another
// binding of the component owns, or appends arguments where the plan's command
// options come last.
func appModuleSettingBindingsFree(setting AppModuleV3Setting, component AppModuleV3Component) error {
	owned := map[string]bool{}
	for _, names := range []map[string]string{component.SecretEnvironment, component.EnvironmentFromRoute, component.OwnerEnvironment} {
		for name := range names {
			owned[name] = true
		}
	}
	for _, name := range slices.Concat(component.SettingEnvironment, component.RestoreActivationEnvironment) {
		owned[name] = true
	}
	for _, file := range component.SecretFiles {
		owned[file.PathEnvironment] = true
	}
	for _, companion := range component.Companions {
		for _, names := range []map[string]string{companion.Environment, companion.SecretEnvironment} {
			for name := range names {
				owned[name] = true
			}
		}
	}
	if client := component.Traits.PocketIDClient; client != nil {
		for name := range client.Environment {
			owned[name] = true
		}
	}
	if access := component.Traits.HomeIdentityAccess; access != nil {
		for _, name := range access.CABundleEnvironment {
			owned[name] = true
		}
	}
	// Several settings may fill one JSON object; any other variable has one.
	shared := map[string]bool{}
	for _, variant := range component.SettingVariants {
		if variant.SettingRef == setting.ID && variant.JSONEnvironment != nil {
			shared[variant.JSONEnvironment.Name] = true
		}
	}
	for _, variant := range component.SettingVariants {
		if variant.SettingRef == setting.ID {
			continue
		}
		for _, name := range variant.environmentNames() {
			owned[name] = owned[name] || !shared[name]
		}
	}
	for _, variant := range component.SettingVariants {
		if variant.SettingRef != setting.ID {
			continue
		}
		if (variant.Template != nil) != (setting.Type == AppModuleSettingTypeIdentity) {
			return fmt.Errorf("setting %q: the identity and a template belong together", setting.ID)
		}
		if variant.Template != nil {
			if err := resolvedplan.CheckBrandTemplate(variant.Template.Format, variant.Template.Parts); err != nil {
				return fmt.Errorf("setting %q: %w", setting.ID, err)
			}
		}
		for _, name := range variant.environmentNames() {
			if owned[name] {
				return fmt.Errorf("setting %q writes %s, which another binding owns", setting.ID, name)
			}
		}
		if variant.JSONEnvironment != nil && variant.JSONEnvironment.Value == nil && setting.Type == "string" {
			return fmt.Errorf("setting %q puts a free text into JSON; that needs a declared value", setting.ID)
		}
		if len(variant.Arguments) != 0 && (len(component.CommandOptions) != 0 || len(component.Command) == 0) {
			return fmt.Errorf("setting %q appends arguments to a command the module does not fully declare", setting.ID)
		}
		if len(variant.SecretEnvironment) != 0 || variant.Egress || variant.Default {
			return fmt.Errorf("setting %q changes a secret, the network or the default run; that needs the compiler (planInput)", setting.ID)
		}
	}
	return nil
}

// appModuleSettingSamples are the values whose effect the validator proves:
// every value of a closed type, the bounds of a number, any text.
func appModuleSettingSamples(setting AppModuleV3Setting) ([]string, error) {
	switch setting.Type {
	case "boolean":
		return []string{"true", "false"}, nil
	case "enum":
		return setting.EnumValues, nil
	case "integer":
		if setting.Min == nil || setting.Max == nil || *setting.Min >= *setting.Max {
			return nil, fmt.Errorf("whole number setting %q declares min below max", setting.ID)
		}
		return []string{strconv.FormatInt(*setting.Min, 10), strconv.FormatInt(*setting.Max, 10)}, nil
	case "string", "ipv4", "url":
		return []string{"value"}, nil
	case "time-zone":
		return []string{"Europe/Berlin"}, nil
	case AppModuleSettingTypeIdentity:
		// One with a logo, so that every placeholder has something to show.
		return []string{`{"accentHex":"#00a7c4","color":"teal","displayName":"Home","mark":{"form":"squircle","harmony":"tonal","kind":"symbol","material":"matte","symbol":"home"},"source":"stack_identity.v2"}`}, nil
	}
	return nil, fmt.Errorf("setting %q of type %s needs the compiler (planInput)", setting.ID, setting.Type)
}

// appModuleSettingDefaultHolds refuses a default that differs from a variable
// the component declares. A variable the component leaves to the image is the
// author's statement about the pinned release.
func appModuleSettingDefaultHolds(setting AppModuleV3Setting, component, unset AppModuleV3Component) error {
	if setting.Type == AppModuleSettingTypeIdentity {
		return nil // It has no default: without an identity the app keeps its own look.
	}
	text, err := AppModuleSettingText(setting.Default)
	if err != nil {
		return err
	}
	if text == "" {
		return nil
	}
	selected, err := AppModuleWithSettings(component, map[string]string{setting.ID: text})
	if err != nil {
		return err
	}
	for name, value := range selected.Environment {
		if declared, exists := unset.Environment[name]; exists && declared != value {
			return fmt.Errorf("the default of %q sets %s=%s, but the app runs with %s", setting.ID, name, value, declared)
		}
	}
	return nil
}
