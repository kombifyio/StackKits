package hostsecurity

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	sshdConfig          = "/etc/ssh/sshd_config"
	maxSSHDIncludeDepth = 16
)

// unpinnedSSHD are the settings of a Match block that would change an agent
// login although its own block comes first: sshd adds them up, or the block does
// not set them. sshd -T answers only for the address and port it is asked about,
// so such a block is refused instead of probed.
var unpinnedSSHD = []string{
	"acceptenv", "allowgroups", "allowusers", "chrootdirectory", "denygroups", "denyusers", "pamservicename", "rdomain", "setenv",
}

// plainSSHDWord and plainMatchValue are the characters a line may use to be read
// here: no quote, escape, bracket or equals sign, which sshd reads by rules of
// its own.
var (
	plainSSHDWord   = regexp.MustCompile(`^[A-Za-z0-9]+$`)
	plainMatchValue = regexp.MustCompile(`^[A-Za-z0-9._*?!,:/-]+$`)
	plainInclude    = regexp.MustCompile(`^[A-Za-z0-9._*?/-]+$`)
)

// matchCriteria are the criteria of a Match line that take one value. Exec and
// whatever a later sshd adds are not read.
var matchCriteria = []string{"user", "group", "host", "address", "localaddress", "localport", "rdomain"}

// laterMatch refuses a Match block outside the managed ones that can apply to an
// agent login and holds a setting the login's own block does not pin. It does
// not repeat sshd's grammar: a line that is not in the small plain form withholds
// the login, and so does an included file that ends inside a Match block, although
// current sshd versions end the block there. The reason names the line and what to
// write instead.
func (e Engine) laterMatch(l agentLogin, file string, matched bool, depth int) error {
	if depth > maxSSHDIncludeDepth {
		return errors.New("the sshd configuration includes itself too deeply")
	}
	data, err := e.Host.ReadFile(file)
	if err != nil {
		return err
	}
	open := false
	for number, line := range strings.Split(string(data), "\n") {
		// sshd takes these four as white space; anything else is part of a word.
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
			return fmt.Errorf("%s cannot be read: write the setting name without quotes or other signs", at)
		}
		switch keyword = strings.ToLower(keyword); {
		case keyword == "match":
			reaches, all, ok := plainMatch(sshdWords(rest), l.user)
			if !ok {
				return fmt.Errorf("%s: this Match cannot be checked: write it as pairs like Match User name or Match Address 192.0.2.0/24, without quotes, brackets, = or Exec", at)
			}
			matched, open = reaches, !all
		case keyword == "include":
			patterns := sshdWords(rest)
			if len(patterns) == 0 || slices.ContainsFunc(patterns, func(p string) bool { return !plainInclude.MatchString(p) }) {
				return fmt.Errorf("%s: this Include cannot be checked: write plain paths without quotes or brackets", at)
			}
			for _, pattern := range patterns {
				if err := e.laterMatchInclude(l, pattern, matched, depth); err != nil {
					return err
				}
			}
		case matched && slices.Contains(unpinnedSSHD, keyword):
			return fmt.Errorf("%s: a Match block can change %s for the %s login", at, keyword, l.name)
		}
	}
	if open && depth > 0 {
		return fmt.Errorf("%s ends inside a Match block: end it with the line Match all", file)
	}
	return nil
}

func (e Engine) laterMatchInclude(l agentLogin, pattern string, matched bool, depth int) error {
	if !filepath.IsAbs(pattern) {
		pattern = "/etc/ssh/" + pattern
	}
	directory, name := path.Split(pattern)
	if strings.ContainsAny(directory, "*?") {
		return fmt.Errorf("the sshd Include %s cannot be followed: use a pattern only in the file name", pattern)
	}
	names, err := e.Host.ReadDirNames(path.Clean(directory))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range names {
		if ok, err := path.Match(name, entry); err != nil {
			return err
		} else if !ok || (strings.HasPrefix(entry, ".") && !strings.HasPrefix(name, ".")) {
			continue
		}
		file := directory + entry
		if file == observeDropIn || file == operateDropIn {
			continue
		}
		if err := e.laterMatch(l, file, matched, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// sshdWords are the words after a keyword, up to a comment.
func sshdWords(rest string) []string {
	words := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '\t' })
	if comment := slices.IndexFunc(words, func(word string) bool { return word[0] == '#' }); comment >= 0 {
		words = words[:comment]
	}
	return words
}

// plainMatch reads "all" or criterion and value pairs and reports whether they
// can select the login. Only a User or Group list rules it out, and it is
// compared as written, like sshd does; each account's group carries its own name.
func plainMatch(words []string, login string) (reaches, all, ok bool) {
	if len(words) == 1 && strings.EqualFold(words[0], "all") {
		return true, true, true
	}
	if len(words) == 0 || len(words)%2 != 0 {
		return false, false, false
	}
	reaches = true
	for index := 0; index < len(words); index += 2 {
		criterion, value := strings.ToLower(words[index]), words[index+1]
		if !slices.Contains(matchCriteria, criterion) || !plainMatchValue.MatchString(value) {
			return false, false, false
		}
		if (criterion == "user" || criterion == "group") && !sshdPatternList(value, login) {
			reaches = false
		}
	}
	return reaches, false, true
}

// sshdPatternList is OpenSSH's pattern-list: a negated match refuses the list.
func sshdPatternList(list, login string) bool {
	matched := false
	for _, pattern := range strings.Split(list, ",") {
		plain, negated := strings.CutPrefix(pattern, "!")
		if ok, _ := path.Match(plain, login); ok {
			if negated {
				return false
			}
			matched = true
		}
	}
	return matched
}
