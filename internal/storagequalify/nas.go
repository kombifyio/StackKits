package storagequalify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// NASAuth is how this server proves to the NAS who it is.
type NASAuth string

const (
	// NASAuthCredentials is an SMB user with a password kept in a credentials
	// file that only root reads.
	NASAuthCredentials NASAuth = "credentials"
	// NASAuthKerberos is a Kerberos ticket, for SMB or NFS.
	NASAuthKerberos NASAuth = "kerberos"
	// NASAuthHostAllowlist is an NFS export that the NAS gives to the address
	// of this server and to no other.
	NASAuthHostAllowlist NASAuth = "host-allowlist"
	// NASAuthAnonymous is a guest share or an export open to every address.
	NASAuthAnonymous NASAuth = "anonymous"
)

// NASMount describes one SMB or NFS mount as it would be written down.
type NASMount struct {
	// Protocol is TargetSMB or TargetNFS.
	Protocol TargetType
	// Host is the name or address of the NAS.
	Host string
	// Addresses are what Host resolves to on this server. They are needed when
	// Host is a name, because only an address tells whether the NAS is at home.
	Addresses []netip.Addr
	// Export is the share name or the exported path.
	Export string
	// MountPoint is where the server mounts it.
	MountPoint string
	// Options are the mount options, one per entry, as in fstab.
	Options []string
	// Auth is how the server is known to the NAS.
	Auth NASAuth
}

// NASPolicy is what the owner of the home allows beyond the defaults. The zero
// value allows nothing extra.
type NASPolicy struct {
	// PermittedEndpoints names hosts or addresses that may be used although
	// they are not in the home network, or cannot be shown to be.
	PermittedEndpoints []string
	// MaxLatency bounds the slowest measured operation. Zero means
	// DefaultNASMaxLatency.
	MaxLatency time.Duration
	// MaxOutageDetection bounds how long a NAS that stopped answering may go
	// unnoticed. Zero means DefaultNASMaxOutageDetection.
	MaxOutageDetection time.Duration
	// MaxMountTimeout bounds how long one mount attempt may take. Zero means
	// DefaultNASMaxMountTimeout.
	MaxMountTimeout time.Duration
}

// Bounds that hold when the policy names none.
const (
	DefaultNASMaxLatency = 250 * time.Millisecond
	// An NFSv4 client first waits for its lease to run out, 90 seconds on most
	// servers; measured from the power loss it reported the outage after two
	// minutes. Every later request failed within 30 seconds.
	DefaultNASMaxOutageDetection = 3 * time.Minute
	DefaultNASMaxMountTimeout    = 30 * time.Second
	// MinNASLatencySamples is how many operations a latency figure has to
	// rest on.
	MinNASLatencySamples = 3
)

func bound(set, fallback time.Duration) time.Duration {
	if set <= 0 {
		return fallback
	}
	return set
}

// Mount options every NAS mount has to carry, so that a NAS that is switched
// off never stops the server from starting.
const (
	// OptionNoFail lets the boot go on without the mount.
	OptionNoFail = "nofail"
	// OptionMountTimeout bounds one mount attempt.
	OptionMountTimeout = "x-systemd.mount-timeout"
)

// NASAccessResult is what the mounted share let the server do.
type NASAccessResult struct {
	Readable bool
	Writable bool
}

// NASRemountResult is what happened when the share was unmounted and mounted
// again the way a boot does it.
type NASRemountResult struct {
	// Remounted is that the share came back and was readable again.
	Remounted bool
	// BootContinuesWithoutNAS is that no part of the boot needs the mount or
	// waits for it, and that mounting it without the NAS fails in time.
	BootContinuesWithoutNAS bool
}

// NASOutageResult is what happened when the NAS stopped answering.
type NASOutageResult struct {
	// Detected is that the server reported the share as gone instead of
	// hanging on it.
	Detected bool
	// Within is how long that took.
	Within time.Duration
}

// NASLatencyResult is a measurement of small reads, and writes where the
// mount allows them.
type NASLatencyResult struct {
	Samples int
	Worst   time.Duration
}

// NASProbe measures one mount. Every method returns what it observed; an
// error, and a result left at its zero value, both count as a failed check.
type NASProbe interface {
	Access(ctx context.Context, mount NASMount) (NASAccessResult, error)
	Latency(ctx context.Context, mount NASMount) (NASLatencyResult, error)
	Remount(ctx context.Context, mount NASMount) (NASRemountResult, error)
	Outage(ctx context.Context, mount NASMount) (NASOutageResult, error)
}

// NASQualification is the result of QualifyNAS. Only QualifyNAS can produce
// one that passed: the zero value, a value built by hand and a value read back
// from JSON all report Qualified() == false.
type NASQualification struct {
	Protocol   TargetType `json:"protocol"`
	Host       string     `json:"host"`
	Export     string     `json:"export"`
	MountPoint string     `json:"mountPoint,omitempty"`
	Reason     ReasonCode `json:"reason"`
	Detail     string     `json:"detail,omitempty"`
	// Access is what the probe verified, set only on a pass.
	Access Access  `json:"access,omitempty"`
	Checks []Check `json:"checks,omitempty"`

	passed bool
}

// Qualified reports whether the mount passed the trust review and every probe.
func (q NASQualification) Qualified() bool {
	return q.passed && q.Reason == ReasonQualified
}

// MarshalJSON adds the verdict to the report.
func (q NASQualification) MarshalJSON() ([]byte, error) {
	type report NASQualification
	return json.Marshal(struct {
		Qualified bool `json:"qualified"`
		report
	}{q.Qualified(), report(q)})
}

func (q *NASQualification) refuse(check string, reason ReasonCode, format string, args ...any) NASQualification {
	detail := fmt.Sprintf(format, args...)
	q.Checks = append(q.Checks, Check{Name: check, Reason: reason, Detail: detail})
	q.Reason, q.Detail, q.Access, q.passed = reason, detail, "", false
	return *q
}

func (q *NASQualification) pass(check string) {
	q.Checks = append(q.Checks, Check{Name: check, Passed: true})
}

// Names of the checks of a NAS qualification.
const (
	CheckNASTrust   = "trust-boundary"
	CheckNASOptions = "mount-options"
	CheckNASAccess  = "access"
	CheckNASLatency = "latency"
	CheckNASRemount = "remount"
	CheckNASOutage  = "outage"
)

// QualifyNAS decides whether an SMB or NFS mount may be used for data that
// needs the given access. The trust boundary and the mount options are
// reviewed first, and a mount that fails that review is never probed. Then
// access, latency, remount and outage are measured; the first check that
// fails, errors or returns nothing ends the qualification as a refusal.
//
// An anonymous mount is admitted only read-only, mounted with ro, and only
// when the probe finds it cannot be written: what it then protects against is
// this server changing the share, not other machines of the home doing so.
func QualifyNAS(ctx context.Context, mount NASMount, need Access, policy NASPolicy, probe NASProbe) NASQualification {
	q := NASQualification{
		Protocol:   mount.Protocol,
		Host:       strings.TrimSpace(mount.Host),
		Export:     strings.TrimSpace(mount.Export),
		MountPoint: strings.TrimSpace(mount.MountPoint),
	}
	if need != AccessReadOnly && need != AccessReadWrite {
		return q.refuse(CheckNASTrust, ReasonNASAccessNeed, "the access the data needs was not given")
	}
	if mount.Protocol != TargetSMB && mount.Protocol != TargetNFS {
		return q.refuse(CheckNASTrust, ReasonNASProtocol, "%q is neither smb nor nfs", mount.Protocol)
	}
	if q.Host == "" || q.Export == "" || q.MountPoint == "" || strings.ContainsAny(q.Host, "/\\ \t") {
		return q.refuse(CheckNASTrust, ReasonNASIncomplete, "host, export and mount point are all needed")
	}
	if reason, detail := reviewEndpoint(q.Host, mount.Addresses, policy); reason != "" {
		return q.refuse(CheckNASTrust, reason, "%s", detail)
	}
	options := parseOptions(mount.Options)
	if reason, detail := reviewAuth(mount.Protocol, mount.Auth, options); reason != "" {
		return q.refuse(CheckNASTrust, reason, "%s", detail)
	}
	if mount.Auth == NASAuthAnonymous && (need == AccessReadWrite || !options.readOnly) {
		return q.refuse(CheckNASTrust, ReasonNASAnonymousWrite, "a share that anyone can reach is used read-only and mounted with ro, or not at all")
	}
	q.pass(CheckNASTrust)

	if need == AccessReadWrite && options.readOnly {
		return q.refuse(CheckNASOptions, ReasonNASAccessMismatch, "the data needs to be written and the mount is read-only")
	}
	if reason, detail := reviewBootSafety(options, bound(policy.MaxMountTimeout, DefaultNASMaxMountTimeout)); reason != "" {
		return q.refuse(CheckNASOptions, reason, "%s", detail)
	}
	q.pass(CheckNASOptions)

	if probe == nil {
		return q.refuse(CheckNASAccess, ReasonProbeMissing, "the mount was not measured")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	access, err := probe.Access(ctx, mount)
	switch {
	case err != nil:
		return q.refuse(CheckNASAccess, ReasonNASAccessProbe, "access could not be checked: %v", err)
	case !access.Readable:
		return q.refuse(CheckNASAccess, ReasonNASAccessMismatch, "the share cannot be read")
	case need == AccessReadWrite && !access.Writable:
		return q.refuse(CheckNASAccess, ReasonNASAccessMismatch, "the data needs to be written and the share does not take a write")
	case options.readOnly && access.Writable:
		return q.refuse(CheckNASAccess, ReasonNASAccessMismatch, "the mount is read-only and still took a write")
	case mount.Auth == NASAuthAnonymous && access.Writable:
		return q.refuse(CheckNASAccess, ReasonNASAnonymousWrite, "the share takes a write without a login")
	}
	q.pass(CheckNASAccess)

	maxLatency := bound(policy.MaxLatency, DefaultNASMaxLatency)
	latency, err := probe.Latency(ctx, mount)
	switch {
	case err != nil:
		return q.refuse(CheckNASLatency, ReasonNASLatency, "latency could not be measured: %v", err)
	case latency.Samples < MinNASLatencySamples || latency.Worst <= 0:
		return q.refuse(CheckNASLatency, ReasonNASLatency, "latency rests on %d measurements, %d are needed", latency.Samples, MinNASLatencySamples)
	case latency.Worst > maxLatency:
		return q.refuse(CheckNASLatency, ReasonNASLatency, "the slowest operation took %s, the bound is %s", latency.Worst, maxLatency)
	}
	q.pass(CheckNASLatency)

	remount, err := probe.Remount(ctx, mount)
	switch {
	case err != nil:
		return q.refuse(CheckNASRemount, ReasonNASRemount, "remounting could not be checked: %v", err)
	case !remount.Remounted:
		return q.refuse(CheckNASRemount, ReasonNASRemount, "the share did not come back after a remount")
	case !remount.BootContinuesWithoutNAS:
		return q.refuse(CheckNASRemount, ReasonNASBootBlocked, "the server was not shown to start without the NAS")
	}
	q.pass(CheckNASRemount)

	maxOutage := bound(policy.MaxOutageDetection, DefaultNASMaxOutageDetection)
	outage, err := probe.Outage(ctx, mount)
	switch {
	case err != nil:
		return q.refuse(CheckNASOutage, ReasonNASOutage, "the outage check could not run: %v", err)
	case !outage.Detected || outage.Within <= 0:
		return q.refuse(CheckNASOutage, ReasonNASOutage, "a NAS that stops answering was not noticed")
	case outage.Within > maxOutage:
		return q.refuse(CheckNASOutage, ReasonNASOutage, "a NAS that stops answering was noticed after %s, the bound is %s", outage.Within, maxOutage)
	}
	q.pass(CheckNASOutage)

	q.Reason, q.Detail, q.passed = ReasonQualified, "", true
	q.Access = AccessReadOnly
	if access.Writable {
		q.Access = AccessReadWrite
	}
	return q
}

// reviewEndpoint admits a NAS inside the home network, and any other only when
// the policy names it. A name without addresses cannot be placed, so it counts
// as outside.
func reviewEndpoint(host string, resolved []netip.Addr, policy NASPolicy) (ReasonCode, string) {
	for _, permitted := range policy.PermittedEndpoints {
		if permitted = strings.TrimSpace(permitted); permitted != "" && strings.EqualFold(permitted, host) {
			return "", ""
		}
	}
	addresses := resolved
	if literal, err := netip.ParseAddr(host); err == nil {
		// An address needs no lookup, and nothing else may speak for it.
		addresses = []netip.Addr{literal}
	}
	if len(addresses) == 0 {
		return ReasonNASEndpointUnknown, fmt.Sprintf("it is not known which address %s has, so it cannot be placed inside the home network", host)
	}
	for _, address := range addresses {
		if !homeAddress(address) {
			return ReasonNASEndpointNotLAN, fmt.Sprintf("%s is reached at %s, which is outside the home network", host, address)
		}
	}
	return "", ""
}

// homeAddress reports whether an address can only be reached from the home
// network: private, unique local, link local or this server itself.
func homeAddress(address netip.Addr) bool {
	if !address.IsValid() {
		return false
	}
	address = address.Unmap()
	return address.IsPrivate() || address.IsLinkLocalUnicast() || address.IsLoopback()
}

type mountOptions struct {
	set map[string]string
	// readOnly is that ro was given and no later rw took it back.
	readOnly bool
}

func (o mountOptions) has(name string) bool {
	_, ok := o.set[name]
	return ok
}

func parseOptions(raw []string) mountOptions {
	options := mountOptions{set: map[string]string{}}
	for _, entry := range raw {
		// One entry may still be a comma list copied from fstab.
		for _, option := range strings.Split(entry, ",") {
			option = strings.TrimSpace(option)
			if option == "" {
				continue
			}
			name, value, _ := strings.Cut(option, "=")
			name = strings.ToLower(strings.TrimSpace(name))
			options.set[name] = strings.TrimSpace(value)
			switch name {
			case "ro":
				options.readOnly = true
			case "rw":
				options.readOnly = false
			}
		}
	}
	return options
}

// reviewAuth checks that the stated login is one the protocol has, that the
// mount options agree with it and that no secret is written into them.
func reviewAuth(protocol TargetType, auth NASAuth, options mountOptions) (ReasonCode, string) {
	for _, secret := range []string{"password", "pass", "passwd", "password2"} {
		if options.has(secret) {
			return ReasonNASInlineSecret, "a password in the mount options is readable by everyone on the server; use a credentials file"
		}
	}
	security := strings.ToLower(options.set["sec"])
	kerberos := strings.HasPrefix(security, "krb5")
	openOptions := options.has("guest") || security == "none"

	switch protocol {
	case TargetSMB:
		if version := options.set["vers"]; version == "1" || version == "1.0" {
			return ReasonNASInsecureProtocol, "SMB 1 neither signs nor encrypts and is refused"
		}
		switch auth {
		case NASAuthCredentials:
			if openOptions || options.set["credentials"] == "" {
				return ReasonNASAuthContradiction, "a login was stated and the mount options carry no credentials file, or ask for a guest session"
			}
		case NASAuthKerberos:
			if !kerberos {
				return ReasonNASAuthContradiction, "Kerberos was stated and the mount options do not ask for it"
			}
		case NASAuthAnonymous:
		default:
			return ReasonNASAuthUnknown, fmt.Sprintf("%q is not a way an SMB share is logged in to", auth)
		}
	case TargetNFS:
		switch auth {
		case NASAuthKerberos:
			if !kerberos {
				return ReasonNASAuthContradiction, "Kerberos was stated and the mount options do not ask for it"
			}
		case NASAuthHostAllowlist:
			if openOptions || (security != "" && security != "sys") {
				return ReasonNASAuthContradiction, "an export for this server alone was stated and the mount options ask for another kind of security"
			}
		case NASAuthAnonymous:
		default:
			return ReasonNASAuthUnknown, fmt.Sprintf("%q is not a way an NFS export is restricted", auth)
		}
	}
	return "", ""
}

// reviewBootSafety requires nofail and a bounded mount attempt, so that the
// server starts whether or not the NAS answers.
func reviewBootSafety(options mountOptions, longest time.Duration) (ReasonCode, string) {
	if !options.has(OptionNoFail) {
		return ReasonNASNotBootSafe, "the mount lacks nofail, so a NAS that is off would stop the server from starting"
	}
	raw, ok := options.set[OptionMountTimeout]
	if !ok {
		return ReasonNASNotBootSafe, "the mount lacks " + OptionMountTimeout + ", so one attempt may wait without end"
	}
	timeout, ok := parseTimeSpan(raw)
	if !ok || timeout <= 0 {
		return ReasonNASNotBootSafe, fmt.Sprintf("%s=%s sets no limit", OptionMountTimeout, raw)
	}
	if timeout > longest {
		return ReasonNASNotBootSafe, fmt.Sprintf("one mount attempt may take %s, the bound is %s", timeout, longest)
	}
	return "", ""
}

// parseTimeSpan reads the time spans systemd takes in a mount option: a bare
// number of seconds, or a number with ms, s, sec, m, min or h.
func parseTimeSpan(raw string) (time.Duration, bool) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" || raw == "infinity" {
		return 0, false
	}
	if seconds, err := strconv.ParseFloat(raw, 64); err == nil {
		return time.Duration(seconds * float64(time.Second)), seconds > 0
	}
	units := []struct {
		suffix string
		unit   time.Duration
	}{{"msec", time.Millisecond}, {"ms", time.Millisecond}, {"min", time.Minute}, {"sec", time.Second}, {"s", time.Second}, {"m", time.Minute}, {"h", time.Hour}}
	for _, u := range units {
		number, found := strings.CutSuffix(raw, u.suffix)
		if !found {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
		if err != nil || value <= 0 {
			return 0, false
		}
		return time.Duration(value * float64(u.unit)), true
	}
	return 0, false
}

// RequiredNASMountOptions names the options every NAS mount has to carry.
func RequiredNASMountOptions() []string {
	return []string{OptionNoFail, OptionMountTimeout}
}
