package usecasecatalog

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // The accepted time zones must not depend on the host.
	"unicode/utf8"
)

// CheckValue returns why the setting refuses the value, or nil. The reason
// names the rule, so a person and an agent can correct the value before any
// change is planned.
func (setting ConfigurationSetting) CheckValue(value any) error {
	switch setting.Type {
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("must be true or false")
		}
	case "number":
		number, ok := configurationNumber(value)
		if !ok {
			return fmt.Errorf("must be a number")
		}
		if err := setting.checkNumber(number); err != nil {
			return err
		}
	case "string":
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("must be a text")
		}
		if err := setting.checkText(text); err != nil {
			return err
		}
	default:
		return fmt.Errorf("has the unsupported type %q", setting.Type)
	}
	if len(setting.Options) == 0 {
		return nil
	}
	names := make([]string, len(setting.Options))
	for index, option := range setting.Options {
		if configurationValuesEqual(option, value) {
			return nil
		}
		names[index] = fmt.Sprint(option)
	}
	return fmt.Errorf("must be one of %s", strings.Join(names, ", "))
}

func (setting ConfigurationSetting) checkNumber(number *big.Rat) error {
	if setting.Step != nil && *setting.Step == 1 && !number.IsInt() {
		return fmt.Errorf("must be a whole number")
	}
	unit := ""
	if setting.Unit != "" {
		unit = " " + setting.Unit
	}
	if setting.Min != nil && number.Cmp(new(big.Rat).SetFloat64(*setting.Min)) < 0 {
		return fmt.Errorf("must be at least %v%s", *setting.Min, unit)
	}
	if setting.Max != nil && number.Cmp(new(big.Rat).SetFloat64(*setting.Max)) > 0 {
		return fmt.Errorf("must be at most %v%s", *setting.Max, unit)
	}
	if setting.Step != nil {
		base := new(big.Rat)
		if setting.Min != nil {
			base.SetFloat64(*setting.Min)
		}
		steps := new(big.Rat).Sub(number, base)
		if !steps.Quo(steps, new(big.Rat).SetFloat64(*setting.Step)).IsInt() {
			return fmt.Errorf("must go up in steps of %v%s from %s", *setting.Step, unit, base.RatString())
		}
	}
	return nil
}

func (setting ConfigurationSetting) checkText(text string) error {
	if strings.ContainsAny(text, "\x00\r\n") {
		return fmt.Errorf("must be a single line")
	}
	if setting.MaxLength > 0 && utf8.RuneCountInString(text) > setting.MaxLength {
		return fmt.Errorf("must have at most %d characters", setting.MaxLength)
	}
	if text == "" {
		return nil
	}
	if setting.Format == "time-zone" {
		if _, err := time.LoadLocation(text); err != nil || text == "Local" {
			return fmt.Errorf("must be a time zone name such as Europe/Berlin")
		}
	}
	if setting.Pattern == "" {
		return nil
	}
	matched, err := regexp.MatchString("^(?:"+setting.Pattern+")$", text)
	if err != nil {
		return fmt.Errorf("has an invalid pattern in the catalog: %w", err)
	}
	if !matched {
		return fmt.Errorf("does not have the expected form %s", setting.Pattern)
	}
	return nil
}

// configurationNumber reads a JSON number in any Go form: evaluated CUE uses
// json.Number, a CLI value float64.
func configurationNumber(value any) (*big.Rat, bool) {
	switch value.(type) {
	case json.Number, float64, float32, int, int64:
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, false
		}
		return new(big.Rat).SetString(string(raw))
	}
	return nil, false
}

func configurationValuesEqual(left, right any) bool {
	if left == right {
		return true
	}
	leftNumber, leftOK := configurationNumber(left)
	rightNumber, rightOK := configurationNumber(right)
	return leftOK && rightOK && leftNumber.Cmp(rightNumber) == 0
}

// CheckConfigurationSettings checks every value the alternative's catalog
// contract describes. A setting without a descriptor keeps its own validation.
func CheckConfigurationSettings(alternative map[string]any, settings map[string]any) (string, error) {
	if len(settings) == 0 {
		return "", nil
	}
	inputs := configurationInputsFromAlternative(alternative)
	if inputs == nil {
		return "", nil
	}
	for _, setting := range inputs.Settings {
		value, selected := settings[setting.Key]
		if !selected {
			continue
		}
		if err := setting.CheckValue(value); err != nil {
			return setting.Key, err
		}
	}
	return "", nil
}
