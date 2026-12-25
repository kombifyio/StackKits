package commands

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/installer"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// choiceFailure tells a person which application or profile is missing or
// unknown, in their language, and names the command that continues from there.
type choiceFailure struct {
	cause         error
	message, next string
}

// Error stays the stable cause, for logs and for callers that read --json.
func (e *choiceFailure) Error() string            { return e.cause.Error() }
func (e *choiceFailure) Unwrap() error            { return e.cause }
func (e *choiceFailure) ActionableStatus() string { return "failed" }
func (e *choiceFailure) ActionableError() actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", string(architecturev2.ErrInvalidStackSpec), e.message, []string{e.next}, false)
}

// explainChoice turns a rejected selection into a choiceFailure. Any other
// error is returned unchanged, so the caller keeps its own context for it.
func explainChoice(cmd *cobra.Command, args []string, err error) (error, bool) {
	var choice *architecturev2.ChoiceError
	if !errors.As(err, &choice) {
		return err, false
	}
	lang := installer.ResolveLanguage("")
	subject, options := strings.Join(choice.Subjects, ", "), strings.Join(choice.Options, ", ")
	list := "stackkit use-cases list"
	if choice.Kit != "" {
		list += " --kit " + shellWord(choice.Kit)
	}
	authoring := cmd.Name() == "init"
	// What init needs besides the one corrected choice: the catalog defaults
	// for everything not named, and use cases picked at the prompt.
	var rest []string
	if authoring {
		if !initCatalogDefaults {
			rest = append(rest, "--catalog-defaults")
		}
		if !commandFlagChanged(cmd, "use-case") && len(initUseCases) != 0 {
			rest = append(rest, "--use-case", strings.Join(initUseCases, ","))
		}
	}
	failure := &choiceFailure{cause: err, next: list}
	switch choice.Problem {
	case architecturev2.ChoiceMissing:
		words, apps := chooseApps(choice.NoDefault, authoring)
		failure.message = installer.Msg(lang, "choice_missing", subject)
		if !authoring || initCatalogDefaults {
			failure.message = installer.Msg(lang, "choice_missing_app", subject, apps)
		}
		if len(words)+len(rest) != 0 {
			failure.next = repeatCommand(cmd, args, nil, append(words, rest...)...)
		}
	case architecturev2.ChoiceUnknownUseCase:
		failure.message = installer.Msg(lang, "choice_unknown_use_case", choice.Value, choice.Kit)
	case architecturev2.ChoiceUnknownApplication:
		failure.message = installer.Msg(lang, "choice_unknown_application", choice.Value, subject, options)
	case architecturev2.ChoiceNotSelected:
		failure.message = installer.Msg(lang, "choice_not_selected", subject)
		if authoring {
			failure.next = repeatCommand(cmd, args, nil, append([]string{"--use-case", subject}, rest...)...)
			break
		}
		failure.next = addCommand(cmd, subject, choice.NoDefault[subject])
	case architecturev2.ChoiceProfileMissing:
		failure.message = installer.Msg(lang, "choice_profile_missing", subject, options)
		if option := usualProfile(choice.Options); option != "" {
			flag := profileFlag(choice.Field, authoring)
			if authoring {
				option = subject + "=" + option
			}
			failure.next = repeatCommand(cmd, args, nil, append([]string{"--" + flag, option}, rest...)...)
		}
	case architecturev2.ChoiceUnknownProfile:
		accepted := usualProfile(choice.Options)
		if accepted == "" {
			failure.message = installer.Msg(lang, "choice_no_profiles", subject, choice.Value)
		} else {
			failure.message = installer.Msg(lang, "choice_unknown_profile", choice.Value, subject, options)
		}
		failure.next = repeatCommand(cmd, args, replaceProfile(profileFlag(choice.Field, authoring), subject, accepted, authoring), rest...)
	default:
		return err, false
	}
	// On a terminal the reason line below the error already says all of it.
	// Machine output has no such line and keeps the plain error.
	cmd.SilenceErrors = !commandRequestsMachineOutput(cmd)
	return failure, true
}

// chooseApps names an application for every use case the catalog recommends
// none for: as flags for the next command, and as the offer for the message.
func chooseApps(noDefault map[string][]string, authoring bool) (words []string, offer string) {
	var offers []string
	for _, id := range slices.Sorted(maps.Keys(noDefault)) {
		names := noDefault[id]
		if len(names) == 0 {
			continue
		}
		if authoring {
			words = append(words, "--use-case-alternative", id+"="+names[0])
		} else {
			words = append(words, "--alternative", names[0])
		}
		text := strings.Join(names, ", ")
		if len(noDefault) > 1 {
			text = id + ": " + text
		}
		offers = append(offers, text)
	}
	return words, strings.Join(offers, "; ")
}

// addCommand selects a use case in the same workspace and spec file.
func addCommand(cmd *cobra.Command, slug string, noDefaultApps []string) string {
	words := []string{"stackkit use-cases add", shellWord(slug)}
	if len(noDefaultApps) != 0 {
		words = append(words, "--alternative", shellWord(noDefaultApps[0]))
	}
	for _, name := range []string{"chdir", "spec", "output"} {
		if commandFlagChanged(cmd, name) {
			words = append(words, "--"+name, shellWord(cmd.Flags().Lookup(name).Value.String()))
		}
	}
	return strings.Join(words, " ")
}

// replaceProfile changes only the flag that named the unknown profile of this
// module, or leaves it out when the module has no profiles.
func replaceProfile(wrongFlag, module, accepted string, authoring bool) func(flag, value string) (string, bool) {
	return func(flag, value string) (string, bool) {
		if flag != wrongFlag {
			return value, true
		}
		if !authoring {
			return accepted, accepted != ""
		}
		if id, _, _ := strings.Cut(value, "="); strings.TrimSpace(id) != module {
			return value, true
		}
		return module + "=" + accepted, accepted != ""
	}
}

// profileFlag names the flag that sets one profile field of a module.
func profileFlag(field string, authoring bool) string {
	flag := strings.TrimSuffix(field, "Profiles") + "-profile"
	if authoring {
		return "module-" + flag
	}
	return flag
}

// usualProfile picks the option a printed command can name.
func usualProfile(options []string) string {
	if len(options) == 0 {
		return ""
	}
	if slices.Contains(options, "standard") {
		return "standard"
	}
	return options[0]
}

// personalFlags hold what a person typed about themselves or their home. A
// repeated command ends up in terminals and logs, so it names a placeholder.
var personalFlags = map[string]string{
	"owner-email": "<address>", "owner-username": "<username>", "owner-display-name": "<name>",
	"domain": "<domain>", "sign-in-origin": "<host>",
	"notify-ntfy-topic": "<topic>", "notify-ntfy-server": "<url>",
	"setting": "<value>", "secret-ref": "<reference>",
}

var plainShellWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellWord writes a value so that a shell reads it back as that one word.
func shellWord(value string) string {
	if plainShellWord.MatchString(value) {
		return value
	}
	return shellArgument(value)
}

// repeatCommand writes down the command the person ran, with extra words
// added. edit may change the value of a flag or leave the flag out.
func repeatCommand(cmd *cobra.Command, args []string, edit func(flag, value string) (string, bool), extra ...string) string {
	words := strings.Fields(cmd.CommandPath())
	for _, arg := range args {
		words = append(words, shellWord(arg))
	}
	add := func(flag, value string) {
		if placeholder, personal := personalFlags[flag]; personal {
			// key=value flags keep the key, which says what to fill in.
			if key, _, pair := strings.Cut(value, "="); pair && (flag == "setting" || flag == "secret-ref") {
				placeholder = shellWord(key) + "=" + placeholder
			}
			words = append(words, "--"+flag, placeholder)
			return
		}
		if edit != nil {
			edited, keep := edit(flag, value)
			if !keep {
				return
			}
			value = edited
		}
		words = append(words, "--"+flag, shellWord(value))
	}
	cmd.Flags().Visit(func(flag *pflag.Flag) {
		values, repeated := flag.Value.(pflag.SliceValue)
		switch {
		case flag.Hidden:
		case flag.Value.Type() == "bool":
			word := "--" + flag.Name
			if on, _ := strconv.ParseBool(flag.Value.String()); !on {
				word += "=false"
			}
			words = append(words, word)
		case repeated && flag.Value.Type() == "stringSlice":
			add(flag.Name, strings.Join(values.GetSlice(), ","))
		case repeated:
			for _, value := range values.GetSlice() {
				add(flag.Name, value)
			}
		default:
			add(flag.Name, flag.Value.String())
		}
	})
	for _, word := range extra {
		words = append(words, shellWord(word))
	}
	return strings.Join(words, " ")
}
