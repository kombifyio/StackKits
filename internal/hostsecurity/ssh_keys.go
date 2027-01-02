package hostsecurity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// nonKeySSHSettings are the sshd settings that admit a sign-in other than a
// public key. A home firewall opens SSH from everywhere only when every one of
// them is off in the effective configuration and in every file sshd reads.
var nonKeySSHSettings = []string{
	"passwordauthentication",
	"kbdinteractiveauthentication",
	"challengeresponseauthentication",
	"permitemptypasswords",
	"hostbasedauthentication",
	"gssapiauthentication",
	"kerberosauthentication",
}

// sshAcceptsOnlyKeys reports whether this server admits nothing but a public
// key, including a Match block and an included file. A configuration that
// cannot be read is not treated as key-only.
func (o *observation) sshAcceptsOnlyKeys(ctx context.Context) (bool, string) {
	settings, failure := o.sshdEffective(ctx)
	if settings == nil {
		return false, failure
	}
	if !settings.keysOnlyDefault() {
		return false, "sshd still accepts a sign-in that is not a public key"
	}
	if err := o.engine.sshConfigKeysOnly(sshdConfig, 0); err != nil {
		return false, err.Error()
	}
	return true, ""
}

func (s sshdObservation) keysOnlyDefault() bool {
	if s.first("pubkeyauthentication") == "no" || s.first("passwordauthentication") != "no" {
		return false
	}
	for _, key := range nonKeySSHSettings {
		if value := s.first(key); value != "" && value != "no" {
			return false
		}
	}
	methods := s.first("authenticationmethods")
	return methods == "" || methods == "any" || onlyPublicKeyMethods(methods)
}

func onlyPublicKeyMethods(list string) bool {
	if strings.TrimSpace(list) == "" {
		return false
	}
	for _, alternative := range strings.Split(list, ",") {
		methods := strings.Fields(alternative)
		if len(methods) == 0 {
			return false
		}
		for _, method := range methods {
			if method != "publickey" {
				return false
			}
		}
	}
	return true
}

// sshConfigKeysOnly walks one sshd configuration file. An unreadable line can
// hide a password login, so it withholds the wider firewall.
func (e Engine) sshConfigKeysOnly(file string, depth int) error {
	if depth > maxSSHDIncludeDepth {
		return errors.New("the sshd configuration includes itself too deeply")
	}
	data, err := e.Host.ReadFile(file)
	if err != nil {
		return fmt.Errorf("the sshd configuration %s could not be read: %w", file, err)
	}
	for number, line := range strings.Split(string(data), "\n") {
		line = strings.Trim(line, " \t\r\f")
		if line == "" || line[0] == '#' {
			continue
		}
		at := fmt.Sprintf("%s line %d", file, number+1)
		keyword, rest := line, ""
		if end := strings.IndexAny(line, " \t="); end >= 0 {
			keyword, rest = line[:end], line[end:]
		}
		if !plainSSHDWord.MatchString(keyword) {
			return fmt.Errorf("%s cannot be read, so SSH is not opened to the internet", at)
		}
		keyword = strings.ToLower(keyword)
		if keyword == "include" {
			patterns := sshdWords(rest)
			if len(patterns) == 0 {
				return fmt.Errorf("%s: this Include cannot be checked, so SSH is not opened to the internet", at)
			}
			for _, pattern := range patterns {
				if !plainInclude.MatchString(pattern) {
					return fmt.Errorf("%s: this Include cannot be checked, so SSH is not opened to the internet", at)
				}
				if err := e.sshConfigKeysOnlyInclude(pattern, depth); err != nil {
					return err
				}
			}
			continue
		}
		if !sshSettingKeepsKeysOnly(keyword, rest) {
			return fmt.Errorf("%s still allows a sign-in that is not a public key", at)
		}
	}
	return nil
}

func (e Engine) sshConfigKeysOnlyInclude(pattern string, depth int) error {
	if !path.IsAbs(pattern) {
		pattern = "/etc/ssh/" + pattern
	}
	directory, name := path.Split(pattern)
	if strings.ContainsAny(directory, "*?") {
		return fmt.Errorf("the sshd Include %s cannot be followed, so SSH is not opened to the internet", pattern)
	}
	names, err := e.Host.ReadDirNames(path.Clean(directory))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the sshd Include %s could not be read, so SSH is not opened to the internet: %w", pattern, err)
	}
	for _, entry := range names {
		ok, err := path.Match(name, entry)
		if err != nil {
			return err
		}
		if !ok || (strings.HasPrefix(entry, ".") && !strings.HasPrefix(name, ".")) {
			continue
		}
		if err := e.sshConfigKeysOnly(directory+entry, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// sshSettingKeepsKeysOnly accepts a line that does not turn a non-key sign-in
// on. Keywords this check does not own are left to sshd.
func sshSettingKeepsKeysOnly(keyword, rest string) bool {
	value := strings.TrimSpace(rest)
	if cut := strings.IndexByte(value, '#'); cut >= 0 {
		value = strings.TrimSpace(value[:cut])
	}
	value = strings.TrimLeft(value, "= \t")
	switch keyword {
	case "pubkeyauthentication":
		word, _, _ := strings.Cut(value, " ")
		return strings.EqualFold(word, "yes")
	case "authenticationmethods":
		return onlyPublicKeyMethods(strings.ToLower(value))
	default:
		for _, owned := range nonKeySSHSettings {
			if keyword != owned {
				continue
			}
			word, _, _ := strings.Cut(value, " ")
			return strings.EqualFold(word, "no")
		}
		return true
	}
}
