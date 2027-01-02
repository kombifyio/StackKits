package hostsecurity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// OwnAccessPath records the login the owner of this server proved for one
// approval, before the first home setup of a server that already runs their own
// applications. While it exists, StackKits installs its first firewall only if
// that login keeps working. It stays on the host: evidence names no account,
// address or key.
const OwnAccessPath = StateDir + "/own-access.json"

const ownAccessSchema = "stackkit.own-access/v1"

// ReasonOwnAccessNotKept marks firewall.default_inbound drift that is not
// repaired: the firewall would be the first one here, and the login the owner
// proved for this setup is no longer valid or would not get through.
const ReasonOwnAccessNotKept = "own_access_not_kept"

var approvalDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

type ownAccessRecord struct {
	SchemaVersion string    `json:"schema_version"`
	Approval      string    `json:"approval"`
	User          string    `json:"user"`
	Address       string    `json:"address"`
	ConfirmedAt   time.Time `json:"confirmed_at"`
}

// IndependentAccess says whether the owner's confirmed login for one approval
// would still work now.
type IndependentAccess struct {
	Approval   string `json:"approval"`
	Proven     bool   `json:"proven"`
	ReasonCode string `json:"reason_code,omitempty"`
	// CloudReady: the login also passes the fixed access rules StackKits sets
	// up on a Cloud server.
	CloudReady  bool      `json:"cloud_ready,omitempty"`
	ConfirmedAt time.Time `json:"confirmed_at"`
}

// ConfirmOwnAccess proves the login this run was started from and records it
// for one approval. It changes no account, key, sshd setting or firewall.
func (e Engine) ConfirmOwnAccess(ctx context.Context, approval string) error {
	if !approvalDigest.MatchString(approval) {
		return errors.New("the approval must be the sha256 digest kombify shows for this setup")
	}
	if !e.isRoot() {
		return errors.New("run this with sudo from your own ssh session")
	}
	o := &observation{engine: e}
	login, problem := o.provenLogin(ctx)
	if problem != "" {
		return errors.New(problem + "; keep this session open, sign in to this server over ssh a second time with your own key (an entry without options in ~/.ssh/authorized_keys) and run the command in that new session")
	}
	raw, err := json.MarshalIndent(ownAccessRecord{
		SchemaVersion: ownAccessSchema, Approval: approval, User: login.user, Address: login.address, ConfirmedAt: o.now(),
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := e.Host.WriteFile(OwnAccessPath, append(raw, '\n'), 0o600); err != nil {
		return fmt.Errorf("record the confirmed login: %w", err)
	}
	return nil
}

// ownAccess reads the record. An unreadable one still counts as present, so it
// never opens the way for a firewall that ignores it.
func (o *observation) ownAccess() (record ownAccessRecord, present bool) {
	raw, err := o.engine.Host.ReadFile(OwnAccessPath)
	if errors.Is(err, fs.ErrNotExist) {
		return ownAccessRecord{}, false
	}
	if err != nil || json.Unmarshal(raw, &record) != nil || record.SchemaVersion != ownAccessSchema || !approvalDigest.MatchString(record.Approval) {
		return ownAccessRecord{}, true
	}
	return record, true
}

// ownAccessWorks reports whether the recorded login would succeed again: the
// same account signed in from the same address with its own key within the
// proof window, and nothing that admits it changed since.
func (o *observation) ownAccessWorks(ctx context.Context, record ownAccessRecord) bool {
	if record.User == "" || record.User == kombifyChannelUser {
		return false
	}
	return slices.ContainsFunc(o.recentKeyLogins(ctx, record.User), func(login keyLogin) bool {
		return login.address == record.Address && o.stillValid(ctx, record.User, login)
	})
}

// independentAccess is the evidence for a recorded confirmation, nil without
// one.
func (o *observation) independentAccess(ctx context.Context) *IndependentAccess {
	record, present := o.ownAccess()
	if !present || record.Approval == "" {
		return nil
	}
	access := &IndependentAccess{Approval: record.Approval, ConfirmedAt: record.ConfirmedAt}
	if o.engine.isRoot() && o.ownAccessWorks(ctx, record) {
		access.Proven, access.CloudReady = true, o.passesCloudRules(ctx, record)
	} else {
		access.ReasonCode = ReasonNoAuthorizedKey
	}
	return access
}

// passesCloudRules: a Cloud server admits SSH on the ports sshd really uses,
// over IPv4 and, where sshd listens, over IPv6. Which of several listeners the
// login used is not known, so each of them must be admitted, and none may move
// when the setup reloads sshd. An IPv6 login survives only when a rule in front
// of the IPv6 drop admits that family.
func (o *observation) passesCloudRules(ctx context.Context, record ownAccessRecord) bool {
	source, err := netip.ParseAddr(record.Address)
	if err != nil {
		return false
	}
	rules, every, settled, err := o.cloudSSHRules(ctx)
	if err != nil || !every || !settled {
		return false
	}
	if source.Unmap().Is4() {
		return true
	}
	return slices.ContainsFunc(rules, func(rule string) bool {
		return strings.HasPrefix(rule, "ip6 ") || strings.HasPrefix(rule, "meta nfproto ipv6 ")
	})
}

// Advanced repairs of the first firewall need independent access while SSH
// is present, even when no individual controls were named. Only the local
// installer's baseline apply can identify itself as the initial setup.
func (r *repairer) firstFirewallProblem(ctx context.Context, policy FirewallPolicy) string {
	if r.obs.recordedFirewall() != nil {
		return ""
	}
	record, present := r.obs.ownAccess()
	if !present {
		if r.options.Mode == ModeAdvanced && !r.options.BaselineApply {
			if absent, _ := r.obs.sshAbsent(); !absent {
				return "no login of your own was confirmed for installing the first firewall; sign in over ssh with your own key and confirm it first"
			}
		}
		return ""
	}
	if !r.obs.ownAccessWorks(ctx, record) {
		return "the login of your own that was confirmed for this setup is no longer proven; confirm it again from kombify"
	}
	source, err := netip.ParseAddr(record.Address)
	if err != nil {
		return "the origin of your own login could not be read; confirm it again from kombify"
	}
	for _, port := range policy.SSHPorts {
		if !policy.Admits(Packet{Source: source.Unmap(), Interface: "eth0", Protocol: "tcp", Port: port, SourcePort: 50000}) {
			return "the firewall would cut your own login; sign in from the home network and confirm it again, or name your network with --management-source"
		}
	}
	return ""
}

// holdFirstFirewall gives a missing firewall the reason why a repair would not
// install it.
func (o *observation) holdFirstFirewall(ctx context.Context, c Control) Control {
	if c.State != StateDrifted || o.options.SiteKind != SiteHome || o.recordedFirewall() != nil {
		return c
	}
	_, present := o.ownAccess()
	if !present && o.options.Mode != ModeAdvanced {
		return c
	}
	settings, _ := o.sshdEffective(ctx)
	r := &repairer{engine: o.engine, obs: o, options: RepairOptions{Options: o.options}, path: o.detectManagementPath(ctx, settings)}
	if problem := r.firstFirewallProblem(ctx, r.firewallPolicyFor(ctx)); problem != "" {
		c.ReasonCode, c.Reason = ReasonOwnAccessNotKept, ReasonOwnAccessNotKept+": "+problem
	}
	return c
}
