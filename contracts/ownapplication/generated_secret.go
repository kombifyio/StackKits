package ownapplication

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// GeneratedSecret is one random value the node makes when it creates a v5
// application, so nobody has to invent, enter or transport it. The document
// names it and never holds it: secretValues of the services say which secret
// variables take it, and the value itself exists only in the node's encrypted
// custody. It is made once; a later update keeps it, because a database keeps
// the password it was created with.
type GeneratedSecret struct {
	Name string `json:"name"`
	// Format is alphanumeric, hex, base64 or uuid.
	Format string `json:"format"`
	// Length counts characters, for base64 the random bytes that are encoded.
	// A uuid has none.
	Length int `json:"length,omitempty"`
	// SignIn marks a value a person types into the application itself, such as
	// the password of its first administrator.
	SignIn bool `json:"signIn,omitempty"`
}

// Formats of a generated secret.
const (
	SecretFormatAlphanumeric = "alphanumeric"
	SecretFormatHex          = "hex"
	SecretFormatBase64       = "base64"
	SecretFormatUUID         = "uuid"
)

// MaxGeneratedSecrets bounds the random values of one application.
const MaxGeneratedSecrets = 32

var generatedSecret = regexp.MustCompile(`\{\{generated:([a-z][a-z0-9-]{0,39})\}\}`)

// GeneratedSecretRef is the custody reference of a generated value itself. No
// service name starts with an underscore, so it never meets a variable's.
func (a Application) GeneratedSecretRef(name string) string {
	return "secret://" + a.WorkloadRef() + "/_generated/" + name
}

// GeneratedSlots maps every secret slot the node fills itself to the text it
// takes, with {{generated:<name>}} where a generated value belongs.
func (a Application) GeneratedSlots() map[string]string {
	slots := map[string]string{}
	for _, s := range a.Services {
		for key, text := range s.SecretValues {
			slots[SecretSlotKey(s.Name, key)] = text
		}
	}
	return slots
}

// RenderGenerated inserts generated values into the text of one slot.
func RenderGenerated(text string, value func(name string) (string, error)) (string, error) {
	var failed error
	rendered := generatedSecret.ReplaceAllStringFunc(text, func(reference string) string {
		resolved, err := value(generatedSecret.FindStringSubmatch(reference)[1])
		if err != nil && failed == nil {
			failed = err
		}
		return resolved
	})
	if failed != nil {
		return "", failed
	}
	return rendered, nil
}

func (g GeneratedSecret) validate() error {
	if !ValidServiceName(g.Name) {
		return errors.New("a generated secret name must be 1..40 lowercase DNS characters")
	}
	minimum, maximum := 16, 128
	switch g.Format {
	case SecretFormatAlphanumeric:
	case SecretFormatHex:
		if maximum = 256; g.Length%2 != 0 {
			return fmt.Errorf("generated secret %s: a hex value has an even length", g.Name)
		}
	case SecretFormatBase64:
		maximum = 96
	case SecretFormatUUID:
		if g.Length != 0 {
			return fmt.Errorf("generated secret %s: a uuid has no length", g.Name)
		}
		return nil
	default:
		return fmt.Errorf("generated secret %s: format must be alphanumeric, hex, base64 or uuid", g.Name)
	}
	if g.Length < minimum || g.Length > maximum {
		return fmt.Errorf("generated secret %s: length must be %d..%d", g.Name, minimum, maximum)
	}
	return nil
}

// validateGeneratedSecrets admits the random values and the variables that
// take them. Every value is used and every reference is declared, so a review
// shows exactly what the node will make.
func (a Application) validateGeneratedSecrets() error {
	if a.GeneratedSecrets != nil && len(a.GeneratedSecrets) == 0 || len(a.GeneratedSecrets) > MaxGeneratedSecrets {
		return fmt.Errorf("generatedSecrets lists 1..%d values when present", MaxGeneratedSecrets)
	}
	unused := map[string]bool{}
	for _, g := range a.GeneratedSecrets {
		if err := g.validate(); err != nil {
			return err
		}
		if unused[g.Name] {
			return fmt.Errorf("generated secret %s is declared twice", g.Name)
		}
		unused[g.Name] = true
	}
	declared := maps.Clone(unused)
	for _, s := range a.Services {
		if s.SecretValues != nil && len(s.SecretValues) == 0 {
			return fmt.Errorf("service %s: secretValues names at least one variable when present", s.Name)
		}
		for _, key := range slices.Sorted(maps.Keys(s.SecretValues)) {
			text := s.SecretValues[key]
			if _, ok := s.SecretRefs[key]; !ok {
				return fmt.Errorf("service %s: secretValues names %s, which secretRefs does not declare", s.Name, key)
			}
			if len(text) > 4096 || !plainText(text) || strings.ContainsAny(text, "\r\n") {
				return fmt.Errorf("service %s: the secret value of %s must be bounded single-line text", s.Name, key)
			}
			references := generatedSecret.FindAllStringSubmatch(text, -1)
			if len(references) == 0 || strings.Contains(generatedSecret.ReplaceAllString(text, ""), "{{") {
				return fmt.Errorf("service %s: the secret value of %s must take a generated secret as {{generated:<name>}} and nothing else in double braces", s.Name, key)
			}
			for _, reference := range references {
				if !declared[reference[1]] {
					return fmt.Errorf("service %s: %s takes the generated secret %s, which generatedSecrets does not declare", s.Name, key, reference[1])
				}
				delete(unused, reference[1])
			}
		}
	}
	if len(unused) != 0 {
		return fmt.Errorf("no variable takes the generated secret %s", slices.Sorted(maps.Keys(unused))[0])
	}
	return nil
}
