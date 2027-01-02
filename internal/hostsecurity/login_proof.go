package hostsecurity

import (
	"context"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// loginProofWindow bounds how old the proving login may be. It must also
	// belong to the running boot, so a clock change or a restored disk image
	// cannot carry an earlier login over.
	loginProofWindow = 2 * time.Hour

	// The account and the key comment of kombify's own channel. Signing in with
	// them says nothing about the owner's way in.
	kombifyChannelUser       = "kombify"
	kombifyChannelKeyComment = "stackkits-cloud-execution-channel"
)

// acceptedKeyLogin is sshd's own line for a completed public-key login. The
// anchored end excludes certificate logins, which name their CA after the key.
var acceptedKeyLogin = regexp.MustCompile(`^Accepted publickey for (\S+) from (\S+) port \d+ ssh2: \S+ (SHA256:[A-Za-z0-9+/]{43})$`)

type keyLogin struct {
	address, fingerprint string
	at                   time.Time
}

// ownLogin is a proven login of the account in use. It is never printed: a
// refusal names neither the account nor its address or key.
type ownLogin struct{ user, address string }

// provenLogin finds the owner's own way in that does not need a password: a
// recent key login of the account this run was started from, on this server,
// that sshd would still accept. An empty problem means it was found.
//
// An installed key alone proves nothing. It may be damaged, belong to someone
// else or have no private half left.
func (o *observation) provenLogin(ctx context.Context) (login ownLogin, problem string) {
	user := o.sessionUser(o.inSSHSession())
	switch user {
	case "":
		return ownLogin{}, "this run was not started from a login of yours, so it cannot tell which login has to keep working"
	case kombifyChannelUser:
		return ownLogin{}, "this run was started from kombify's own channel, which is not an independent way in"
	}
	const unproven = "this server has no recent sign-in of the account in use with its own SSH key that is still valid"
	logins := o.recentKeyLogins(ctx, user)
	// Newest first: it is the one most likely to match the current setup.
	for _, candidate := range slices.Backward(logins) {
		if o.stillValid(ctx, user, candidate) {
			return ownLogin{user: user, address: candidate.address}, ""
		}
	}
	return ownLogin{}, unproven
}

// loginRefusal is the finding and refusal text for a login that is not proven.
func loginRefusal(problem string) string {
	return ReasonNoAuthorizedKey + ": " + problem + "; " + loginGuidance
}

const loginGuidance = "keep this session open, sign in to this server over ssh a second time with your own key (an entry without options in ~/.ssh/authorized_keys), then run `sudo stackkit host security repair --apply` in that new session"

// recentKeyLogins reads the user's key logins, oldest first, from the journal
// of the running boot. The journal itself sets _UID, so an unprivileged
// process cannot write such a line.
func (o *observation) recentKeyLogins(ctx context.Context, user string) []keyLogin {
	return o.keyLogins(ctx, user, loginProofWindow)
}

func (o *observation) keyLogins(ctx context.Context, user string, window time.Duration) []keyLogin {
	now := o.now()
	output, err := o.engine.run(ctx, "journalctl", "--boot", "--quiet", "--no-pager", "--output=json", "--output-fields=MESSAGE",
		"--since=@"+strconv.FormatInt(now.Add(-window).Unix(), 10), "--grep=^Accepted publickey for ",
		"_UID=0", "SYSLOG_IDENTIFIER=sshd", "SYSLOG_IDENTIFIER=sshd-session")
	if err != nil || output.ExitCode != 0 {
		return nil
	}
	var logins []keyLogin
	for _, line := range strings.Split(output.Stdout, "\n") {
		var entry struct {
			Message string `json:"MESSAGE"`
			Micros  string `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		match := acceptedKeyLogin.FindStringSubmatch(entry.Message)
		micros, err := strconv.ParseInt(entry.Micros, 10, 64)
		if match == nil || err != nil || match[1] != user {
			continue
		}
		at := time.UnixMicro(micros)
		if at.After(now) || now.Sub(at) > window {
			continue
		}
		logins = append(logins, keyLogin{address: match[2], fingerprint: match[3], at: at})
	}
	return logins
}

// stillValid reports whether the same login would succeed again: sshd admits
// the account by key alone, the key is still listed without restrictions, and
// neither the key file nor sshd's configuration changed since the login.
func (o *observation) stillValid(ctx context.Context, user string, login keyLogin) bool {
	key, files := o.listedKeyFiles(ctx, ownLogin{user: user, address: login.address}, login.fingerprint)
	return key != nil && o.unchangedSince(ctx, login.at, files...)
}

// listedKey is the key of this login, if sshd admits the account by key alone
// and the key is still listed for it without restrictions.
func (o *observation) listedKey(ctx context.Context, login ownLogin, fingerprint string) (ssh.PublicKey, bool) {
	key, _ := o.listedKeyFiles(ctx, login, fingerprint)
	return key, key != nil
}

// listedKeyFiles also names the files that decide about the key.
func (o *observation) listedKeyFiles(ctx context.Context, login ownLogin, fingerprint string) (ssh.PublicKey, []string) {
	user := login.user
	settings, ok := o.engine.keyLoginSettings(ctx, login)
	if !ok {
		return nil, nil
	}
	home, found := o.accountHomes()[user]
	if !found || o.accountExpired(user) {
		return nil, nil
	}
	patterns := strings.Fields(strings.Join(settings.values["authorizedkeysfile"], " "))
	for _, pattern := range patterns {
		if strings.EqualFold(pattern, "none") {
			continue
		}
		file := strings.NewReplacer("%h", home, "%u", user, "%%", "%").Replace(pattern)
		if !path.IsAbs(file) {
			file = path.Join(home, file)
		}
		raw, err := o.engine.Host.ReadFile(file)
		if err != nil {
			continue
		}
		key, usable := ownKeyListed(raw, fingerprint)
		if key != nil {
			if !usable {
				return nil, nil
			}
			files := []string{file}
			if revoked := settings.values["revokedkeys"]; len(revoked) > 0 && !strings.EqualFold(revoked[0], "none") {
				files = append(files, revoked[0])
			}
			return key, files
		}
	}
	return nil, nil
}

// keyLoginSettings asks sshd what applies to this login and reports whether a
// key alone is enough.
func (e Engine) keyLoginSettings(ctx context.Context, login ownLogin) (sshdObservation, bool) {
	output, err := e.run(ctx, sshdBinary, "-T", "-C", "user="+login.user+",host="+login.address+",addr="+login.address)
	if err != nil || output.ExitCode != 0 {
		return sshdObservation{}, false
	}
	settings, err := parseSSHD(output.Stdout)
	if err != nil || settings.first("pubkeyauthentication") != "yes" {
		return sshdObservation{}, false
	}
	methods := strings.Fields(strings.ToLower(strings.Join(settings.values["authenticationmethods"], " ")))
	if len(methods) > 0 && !slices.Contains(methods, "any") && !slices.Contains(methods, "publickey") {
		return sshdObservation{}, false
	}
	if root := settings.first("permitrootlogin"); login.user == "root" && root != "yes" && root != "prohibit-password" && root != "without-password" {
		return sshdObservation{}, false
	}
	return settings, true
}

// ownKeyListed finds the key in an authorized_keys file. sshd uses the first
// entry of a key, so a restricted one (a forced command, an address or an end
// date) is not passed over for a later one.
func ownKeyListed(raw []byte, fingerprint string) (listed ssh.PublicKey, usable bool) {
	for _, line := range strings.Split(string(raw), "\n") {
		key, comment, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil || ssh.FingerprintSHA256(key) != fingerprint {
			continue
		}
		return key, len(options) == 0 && !strings.Contains(comment, kombifyChannelKeyComment)
	}
	return nil, false
}

// accountExpired reads the account's end date (days since 1970) from
// /etc/shadow. An unreadable entry counts as expired.
func (o *observation) accountExpired(user string) bool {
	raw, err := o.engine.Host.ReadFile("/etc/shadow")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(line, ":")
		if fields[0] != user || len(fields) < 8 {
			continue
		}
		if fields[7] == "" {
			return false
		}
		days, err := strconv.ParseInt(fields[7], 10, 64)
		return err != nil || o.now().Unix()/86400 >= days
	}
	return true
}

// unchangedSince compares inode change times, which a copy that keeps the
// modification time, a new owner and new permissions all move.
func (o *observation) unchangedSince(ctx context.Context, at time.Time, files ...string) bool {
	files = append(files, "/etc/ssh/sshd_config")
	if names, err := o.engine.Host.ReadDirNames("/etc/ssh/sshd_config.d"); err == nil {
		for _, name := range names {
			files = append(files, "/etc/ssh/sshd_config.d/"+name)
		}
	}
	output, err := o.engine.run(ctx, "stat", append([]string{"-L", "-c", "%Z", "--"}, files...)...)
	if err != nil || output.ExitCode != 0 {
		return false
	}
	changes := strings.Fields(output.Stdout)
	for _, change := range changes {
		seconds, err := strconv.ParseInt(change, 10, 64)
		if err != nil || seconds >= at.Unix() {
			return false
		}
	}
	return len(changes) == len(files)
}
