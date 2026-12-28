package localowner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/foundation"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	domainMigrationStatePath = ".stackkit/custody/identity-domain-migration.json"
	domainMigrationStateV1   = "stackkit.identity-domain-migration/v1"
	domainMigrationStateV2   = "stackkit.identity-domain-migration/v2"
)

type domainEnrollment struct {
	LegacyCredentials []string `json:"legacyCredentials"`
	Started           bool     `json:"started"`
}

type domainMigrationState struct {
	Version  string `json:"version"`
	SpecPath string `json:"specPath"`
	// From and To are the identity domains of the move. A state written before
	// the public-origin move carries neither: it is home to lab.home.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// MovedAt is when the local half of the move completed: what the Owner
	// registered or wrote before it (a recovery set, a device) belongs to the
	// old origin.
	MovedAt    time.Time `json:"movedAt,omitzero"`
	BeforeSpec []byte    `json:"beforeSpec,omitempty"`
	AfterSpec  []byte    `json:"afterSpec,omitempty"`
	Prepared   bool      `json:"prepared"`
	// Finished is set once a home that keeps its sign-in address runs at the
	// new domain. From then on the change is no longer one to give up.
	Finished bool `json:"finished,omitempty"`
	// ReachMode is how the home was reached from outside when the change closed
	// that (remotereach.State.Mode, or ReachModeUnknown); empty when it was not
	// or the change closed nothing. It never holds a token.
	ReachMode   string                                  `json:"reachMode,omitempty"`
	Enrollments map[string]domainEnrollment             `json:"enrollments"`
	Runtime     *domainRuntimeHandoff                   `json:"runtimeHandoff,omitempty"`
	Signature   localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// DomainMigration reports local preparation, never runtime deployment or login.
type DomainMigration struct {
	From   string   `json:"from"`
	To     string   `json:"to"`
	Status string   `json:"status"`
	Next   []string `json:"next"`
	// SignInHost is the sign-in address a home keeps whatever its domain is
	// (the key-bound site): its passkeys, devices and recovery set stay valid.
	// It is empty for a home that signs in at id.<domain>.
	SignInHost string `json:"signInHost,omitempty"`
	// SpecPath is the StackSpec the change is about.
	SpecPath string `json:"-"`
	// ReachMode is, for a change that was given up, how the home was reached
	// from outside before the change closed that; empty when nothing was closed.
	ReachMode string `json:"-"`
}

const (
	// DomainUnchanged is the status of a change to the domain a home has already.
	DomainUnchanged = "unchanged"
	// ReachModeUnknown says that a change may have closed the way in and nothing
	// tells any more how it was open.
	ReachModeUnknown = "unknown"
)

// MigrateBasementDomain requires the caller's explicit owner approval and idle
// lifecycle mutation lock. All local writes are authenticated and replayable.
// The existing user subjects, client secrets, CA and signing keys stay intact.
type DomainMigrationIntent interface {
	Candidate(raw []byte, from, to string) ([]byte, error)
	// Leave runs once the change is recorded and before anything names the new
	// domain. It can run again when the change was cut off.
	Leave(ctx context.Context, from, to string) error
	Persist(workspace, specPath, from, to string, before, after []byte) error
}

// MigrateBasementDomain moves the home to another sign-in domain. Repeating the
// call finishes a change that was cut off. What runs now and what
// the StackSpec says now replace what was recorded at the start when it no
// longer matches, so a rollout in between cannot lock the change. A failure
// that leaves the change open names the way to give it up.
func (s *Service) MigrateBasementDomain(ctx context.Context, specPath, to string, intent DomainMigrationIntent, quiesceRuntime bool) (DomainMigration, error) {
	result, err := s.migrateBasementDomain(ctx, specPath, to, intent, quiesceRuntime)
	if err == nil {
		if result.SignInHost = s.keptSignInHost(); result.SignInHost != "" {
			result.Next = nil // Nobody registers anew; the command finishes the change.
		}
	}
	if err != nil && RequireNoOpenDomainChange(s.workspaceRoot) != nil {
		err = fmt.Errorf("%w; the change stays open: repeat this command to finish it, or give it up with: %s", err, abortDomainChangeCommand)
	}
	return result, err
}

func (s *Service) migrateBasementDomain(ctx context.Context, specPath, to string, intent DomainMigrationIntent, quiesceRuntime bool) (DomainMigration, error) {
	if to == "" {
		to = localevidence.MigratedBasementDomain
	}
	result := DomainMigration{From: localevidence.LegacyBasementDomain, To: to, Status: "runtime-quiesced", Next: []string{
		"The authenticated prior-release Core containers were gracefully stopped and removed without deleting volumes, networks or images.",
		"Use the preserved prior-release CLI and its packaged tools for generate, apply, then verify; do not use this target CLI for that rollout.",
		"After the prior release verifies on lab.home, use the target CLI: stackkit upgrade --to <exact-target-release> --owner-approve.",
		"The release-upgrade checkpoint covers the migrated prior release on lab.home, not the original home installation. The v0.47.4 bridge is awaiting real-host qualification; see basement-kit/README.md.",
		"Enroll client DNS for lab.home using the existing Owner CA.",
		"Run stackkit user owner activate --owner-approve; household members use stackkit user activate <username> --owner-approve.",
	}}
	if to != localevidence.MigratedBasementDomain {
		result.Next = publicDomainNext(to)
	}
	specPath = filepath.ToSlash(filepath.Clean(specPath))
	if !quiesceRuntime {
		return result, errors.New("localowner: domain migration requires explicit source runtime quiescence")
	}
	if intent == nil {
		return result, errors.New("localowner: domain migration requires the StackSpec persistence boundary")
	}
	state, err := s.loadDomainMigration()
	if err == nil && s.domainMigrationSuperseded(state, to) {
		state, err = domainMigrationState{}, os.ErrNotExist
	}
	if (errors.Is(err, os.ErrNotExist) || err == nil && state.Finished) && s.keepsDomain(specPath, to) {
		// Nothing has to change. What follows a change can still be missing, and
		// the command does that again.
		result.From, result.Status = to, DomainUnchanged
		return result, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		_ = s.settlePendingCallback(ctx) // what it leaves is refused right below
		if _, err := s.verifyOwnerRuntime(ctx, false); err != nil {
			return result, err
		}
		raw, err := s.readWorkspaceFile(specPath, 4<<20)
		if err != nil {
			return result, err
		}
		custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
		if err != nil {
			return result, err
		}
		from := custody.Domain
		if from == to {
			return result, errors.New("localowner: this homelab already names " + to)
		}
		if err := s.validateDomainMove(from, to); err != nil {
			return result, err
		}
		result.From = from
		candidate, err := intent.Candidate(raw, from, to)
		if err != nil {
			return result, err
		}
		_, client, err := s.ready(ctx)
		if err != nil {
			return result, err
		}
		if s.domainRuntime == nil {
			return result, errors.New("localowner: domain runtime handoff is unavailable")
		}
		runtimeHandoff, err := s.domainRuntime.Capture(ctx, s.workspaceRoot, from)
		if err != nil {
			return result, err
		}
		// Without a new sign-in address no passkey belongs to an old one.
		enrollments := map[string]domainEnrollment{}
		if s.keptSignInHost() == "" {
			if enrollments, err = legacyEnrollments(ctx, client); err != nil {
				return result, err
			}
		}
		state = domainMigrationState{Version: domainMigrationStateV2, SpecPath: specPath, From: from, To: to, BeforeSpec: raw, AfterSpec: candidate, Enrollments: enrollments, Runtime: &runtimeHandoff}
		if err := s.saveDomainMigration(state); err != nil {
			return result, err
		}
	} else if err != nil {
		keptAs := ""
		if state, keptAs, err = s.rebuildDomainMigration(ctx, specPath, to, err); err != nil {
			return result, err
		}
		result.Next = append(result.Next, "The record of the change could not be read. It was kept as "+keptAs+" and made again.")
		if state.Prepared {
			return result, nil
		}
	}
	if state.SpecPath != specPath {
		return result, errors.New("localowner: resume domain migration with the original StackSpec path " + state.SpecPath)
	}
	from, target := state.moveDomains()
	if target != to {
		return result, errors.New("localowner: resume domain migration with the original target domain " + target)
	}
	result.From = from
	if state.Prepared && state.Runtime == nil {
		return result, errors.New("localowner: existing domain migration has no authenticated source runtime capture and cannot be quiesced retroactively")
	}
	if state.Prepared {
		custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
		if err != nil {
			return result, err
		}
		if custody.Domain != target {
			return result, errors.New("localowner: prepared domain migration no longer matches runtime custody")
		}
		if state.Runtime.Phase != "quiesced" {
			return result, errors.New("localowner: prepared domain migration has no completed runtime handoff")
		}
		return result, nil
	}
	if s.domainRuntime == nil {
		return result, errors.New("localowner: domain runtime handoff is unavailable")
	}
	if state.Runtime != nil && state.Runtime.Phase == "quiescing" {
		custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
		if err != nil {
			return result, err
		}
		if custody.Domain != target {
			return result, errors.New("localowner: runtime quiescence requires migrated runtime custody")
		}
		return result, s.quiesceDomainRuntime(ctx, state)
	}
	if state.Runtime != nil && state.Runtime.Phase != "captured" {
		return result, errors.New("localowner: domain migration runtime handoff phase is invalid")
	}
	if state.Runtime == nil || s.domainRuntime.VerifySource(ctx, s.workspaceRoot, *state.Runtime) != nil {
		fresh, err := s.domainRuntime.Recapture(ctx, s.workspaceRoot, from)
		if err != nil {
			return result, err
		}
		if len(fresh.Containers) == 0 {
			return result, errors.New("localowner: Pocket ID does not run, and the change needs it to move the sign-in address")
		}
		state.Version, state.Runtime = domainMigrationStateV2, &fresh
		if err := s.saveDomainMigration(state); err != nil {
			return result, err
		}
	}
	// Read while it still runs. Leave can have closed it in an earlier run, and
	// then the first answer stays.
	if reach, reachErr := (remotereach.Host{Workspace: s.workspaceRoot}).Load(); !errors.Is(reachErr, os.ErrNotExist) {
		if state.ReachMode = reach.Mode; reachErr != nil {
			state.ReachMode = ReachModeUnknown
		}
		if err := s.saveDomainMigration(state); err != nil {
			return result, err
		}
	}
	if err := intent.Leave(ctx, from, target); err != nil {
		return result, err
	}
	if err := localevidence.MigrateBasementRuntimeDomain(s.workspaceRoot, target); err != nil {
		return result, err
	}
	if err := s.persistMigratedSpec(&state, intent); err != nil {
		return result, err
	}
	if err := s.convergeMigratedTinyAuth(ctx, from); err != nil {
		return result, err
	}
	state.Runtime.Phase = "quiescing"
	if err := s.saveDomainMigration(state); err != nil {
		return result, err
	}
	return result, s.quiesceDomainRuntime(ctx, state)
}

// FinishDomainChange records that this home runs at the domain it changed to.
func (s *Service) FinishDomainChange() error {
	state, err := s.loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !state.Prepared || state.Finished || s.keptSignInHost() == "" {
		return err
	}
	state.Finished = true
	state.BeforeSpec, state.AfterSpec = nil, nil
	return s.saveDomainMigration(state)
}

// NoteDomainChangeServed follows the setup of a change that is not finished when
// generate itself opens its applications away from home. That is no edit by
// somebody, so giving the change up still restores the exact setup from before.
func NoteDomainChangeServed(workspaceRoot string, before, after []byte) error {
	s := &Service{workspaceRoot: workspaceRoot}
	state, err := s.loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !state.Prepared || len(state.AfterSpec) == 0 || !bytes.Equal(state.AfterSpec, before) {
		return err
	}
	state.AfterSpec = after
	return s.saveDomainMigration(state)
}

// quiesceDomainRuntime stops the source Core and completes the local half of
// the change. The caller has durably signed the quiescing phase. When the
// recorded containers are no longer the running ones, it records those of this
// home that run now and stops them instead.
func (s *Service) quiesceDomainRuntime(ctx context.Context, state domainMigrationState) error {
	if quiesceErr := s.domainRuntime.Quiesce(ctx, s.workspaceRoot, *state.Runtime); quiesceErr != nil {
		from, _ := state.moveDomains()
		fresh, err := s.domainRuntime.Recapture(ctx, s.workspaceRoot, from)
		if err != nil {
			return errors.Join(quiesceErr, err)
		}
		if len(fresh.Containers) != 0 {
			fresh.Phase = "quiescing"
			state.Runtime = &fresh
			if err := s.saveDomainMigration(state); err != nil {
				return err
			}
			if err := s.domainRuntime.Quiesce(ctx, s.workspaceRoot, fresh); err != nil {
				return err
			}
		}
	}
	state.Runtime.Phase = "quiesced"
	state.Prepared = true
	state.MovedAt = s.now().UTC()
	// Retire exact-byte constraints only after the captured Core identities have
	// been removed. A signed quiescing retry still needs the original evidence.
	// A home that keeps its sign-in address can still take the change back, and
	// keeps the setup from before until it is finished.
	if s.keptSignInHost() == "" {
		state.BeforeSpec, state.AfterSpec = nil, nil
	}
	return s.saveDomainMigration(state)
}

// persistMigratedSpec moves the StackSpec to the target domain. A StackSpec
// that was edited since the change started is moved as it is now, and one that
// already names the target only has to be valid.
func (s *Service) persistMigratedSpec(state *domainMigrationState, intent DomainMigrationIntent) error {
	from, to := state.moveDomains()
	current, err := s.readWorkspaceFile(state.SpecPath, 4<<20)
	if err != nil {
		return err
	}
	if bytes.Equal(current, state.AfterSpec) {
		return nil
	}
	if specDomain(current) == to {
		_, err := intent.Candidate(current, to, to)
		return err
	}
	candidate, err := intent.Candidate(current, from, to)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, state.BeforeSpec) || !bytes.Equal(candidate, state.AfterSpec) {
		state.BeforeSpec, state.AfterSpec = current, candidate
		if err := s.saveDomainMigration(*state); err != nil {
			return err
		}
	}
	return intent.Persist(s.workspaceRoot, state.SpecPath, from, to, state.BeforeSpec, state.AfterSpec)
}

// IdentityOriginMovedAt reports when the identity origin last moved. Setup
// steps recorded before that belong to the old origin and are pending again.
// A new workspace has no migration record. Never count an unreadable or
// incomplete migration as proof that an old device is still current.
func (s *Service) IdentityOriginMovedAt() (time.Time, error) {
	state, err := s.loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		return time.Time{}, nil
	}
	if s.keptSignInHost() != "" {
		return time.Time{}, nil // The domain moved, the sign-in address did not.
	}
	if err != nil || !state.Prepared || state.MovedAt.IsZero() {
		return time.Time{}, errors.New("localowner: identity migration is incomplete or could not be verified")
	}
	return state.MovedAt, nil
}

// LastAddressChange reports the last change of the homelab's address, whether
// or not its sign-in host moved along. The time is zero for a homelab without a
// change on record, also after one was given up.
func LastAddressChange(workspaceRoot string) (from, to string, movedAt time.Time, err error) {
	state, err := (&Service{workspaceRoot: workspaceRoot}).loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) || err == nil && !state.Prepared {
		return "", "", time.Time{}, nil
	}
	if err != nil {
		return "", "", time.Time{}, err
	}
	from, to = state.moveDomains()
	return from, to, state.MovedAt, nil
}

// RequireNoOpenDomainChange refuses a rollout while an identity domain change
// is not finished. Between its steps the custody names two domains, so a rollout
// would take the sign-in record for damaged. The refusal names both ways out:
// finishing the change and giving it up.
func RequireNoOpenDomainChange(workspaceRoot string) error {
	state, err := (&Service{workspaceRoot: workspaceRoot}).loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("localowner: nothing was changed, because the record of a change of the sign-in domain cannot be read (%w); finish the change with: stackkit user owner migrate-domain --to <new domain> --owner-approve --quiesce-runtime, or give it up with: %s; either way the unreadable record is kept under another name", err, abortDomainChangeCommand)
	}
	if state.Prepared {
		return nil
	}
	from, to := state.moveDomains()
	return fmt.Errorf("localowner: the change of the sign-in domain from %s to %s is not finished, so nothing was changed; finish it with: stackkit user owner migrate-domain --to %s --spec %s --owner-approve --quiesce-runtime, or give it up with: %s",
		from, to, to, state.SpecPath, abortDomainChangeCommand)
}

// moveDomains are the source and target domain of a stored migration.
func (state domainMigrationState) moveDomains() (string, string) {
	from, to := state.From, state.To
	if from == "" {
		from = localevidence.LegacyBasementDomain
	}
	if to == "" {
		to = localevidence.MigratedBasementDomain
	}
	return from, to
}

// keptSignInHost is the sign-in address of a home whose Pocket ID serves a host
// of its own (the key-bound site) instead of id.<domain>. Passkeys are bound to
// that host, so a change of the domain leaves them, the devices they approved
// and the recovery set valid. It comes from the signed custody; "" also when
// that cannot be read, so such a home counts as one that has to register anew.
func (s *Service) keptSignInHost() string {
	site, err := localevidence.KeptSignInSite(s.workspaceRoot)
	if err != nil {
		return ""
	}
	return site
}

// keepsDomain reports whether a home with a sign-in address of its own names
// domain in its custody and its StackSpec already.
func (s *Service) keepsDomain(specPath, domain string) bool {
	if s.keptSignInHost() == "" {
		return false
	}
	custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
	if err != nil || custody.Domain != domain {
		return false
	}
	raw, err := s.readWorkspaceFile(specPath, 4<<20)
	return err == nil && specDomain(raw) == domain
}

// DomainChangeAhead reports the domain this home names now and whether a change
// to another one would start. A change that is open, or made and not rolled out
// yet, does not start again. One this home cannot make is refused.
func DomainChangeAhead(workspaceRoot, to string) (from string, ahead bool, err error) {
	s := &Service{workspaceRoot: workspaceRoot}
	if state, err := s.loadDomainMigration(); err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && !state.Prepared {
		return "", false, nil
	}
	custody, err := localevidence.LoadBasementRuntimeCustody(workspaceRoot)
	if err != nil {
		return "", false, err
	}
	if custody.Domain == to {
		return to, false, nil
	}
	return custody.Domain, true, s.validateDomainMove(custody.Domain, to)
}

// domainMigrationSuperseded reports whether the recorded change is over and
// another one may start: it is complete, this home names its target and keeps
// its sign-in address. In any other home the record still tells which passkeys
// belong to the old address.
func (s *Service) domainMigrationSuperseded(state domainMigrationState, to string) bool {
	_, target := state.moveDomains()
	if !state.Prepared || target == to || s.keptSignInHost() == "" {
		return false
	}
	custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
	return err == nil && custody.Domain == target
}

// validateDomainMove admits the retired home to lab.home move and a move from
// a local-only zone to a public name (under kombify.me or an own domain). The
// way back to lab.home is open to a home that keeps its sign-in address. In
// one that signs in at id.<domain> the passkeys are bound to that host: none of
// them works under the new origin, and the status stays inactive until a new
// one is registered there; nothing is deleted.
func (s *Service) validateDomainMove(from, to string) error {
	if resolvedplan.IsLocalOnlyChildZone(from) || resolvedplan.IsLocalOnlyChildZone(to) {
		return errors.New("localowner: local-only child zones below lab.home belong to a joined server and do not migrate independently")
	}
	if !localevidence.ValidBasementDomainMove(from, to) {
		return errors.New("localowner: unsupported identity domain move " + from + " to " + to)
	}
	if from == localevidence.LegacyBasementDomain {
		return nil
	}
	_, fromSource := resolvedplan.IdentityOriginOf(from)
	_, toSource := resolvedplan.IdentityOriginOf(to)
	if to == localevidence.MigratedBasementDomain && (fromSource == "kombify-me" || fromSource == "own-domain") {
		if foundation.IsKeyBoundSignInSite(s.keptSignInHost()) {
			return nil
		}
		return errors.New("localowner: this homelab signs in at id." + from + ", so its passkeys would not work at lab.home; only a homelab with its own sign-in address can go back to home-only")
	}
	if base, managed := strings.CutSuffix(to, "."+foundation.ManagedAddressParentDomain); foundation.IsManagedSignInName(to) ||
		foundation.IsManagedAddressName(to) && (!managed || strings.Contains(base, ".")) {
		return errors.New("localowner: " + to + " is not an address of a homelab; kombify Me gives a homelab one name directly under " + foundation.ManagedAddressParentDomain)
	}
	if fromSource != "local-only" || (toSource != "kombify-me" && toSource != "own-domain") {
		return errors.New("localowner: domain migration moves a local-only identity origin to a public one (a kombify.me name or an own domain), or a homelab with its own sign-in address back to lab.home")
	}
	return nil
}

// publicDomainNext is what remains after the local half of a move to a public
// identity origin.
func publicDomainNext(to string) []string {
	return []string{
		"The Pocket ID, TinyAuth, LAN DNS and step-ca inputs, the StackSpec domain and the identity origin record now name " + to + "; the source Core containers were stopped without deleting volumes.",
		"Publish DNS for id." + to + " and the service hosts (a wildcard record under the name covers them), obtain the public certificate (sudo stackkit reach public-certificate issue: kombify Me answers DNS-01 for a kombify.me name, an own domain needs --dns-token-file or --dns-wallet-item with a Cloudflare DNS token), then run stackkit generate and stackkit apply: the Core restarts on the new origin and the router serves id." + to + " and the other hosts with the publicly trusted certificate; without it the local step-ca issues certificates only an Owner root trusts.",
		"Passkeys are bound to the old Pocket ID host and do not work at https://id." + to + ". They are kept, not deleted, and count as inactive until a new passkey is registered there.",
		"Owner: run stackkit user owner activate --owner-approve for a new one-time link; if that cannot be used, redeem the recovery code at the console (stackkit break-glass redeem). Members: stackkit user activate <username> --owner-approve.",
		"Replace the recovery set under the new origin (stackkit break-glass write): the old one binds the old origin. Check progress with stackkit user owner setup.",
	}
}

func (s *Service) convergeMigratedTinyAuth(ctx context.Context, from string) error {
	owner, client, err := s.ready(ctx)
	if err != nil {
		return err
	}
	binding, err := localevidence.LoadBasementTinyAuthPocketIDBinding(s.workspaceRoot)
	if err != nil {
		return err
	}
	groups, err := exactRequiredGroupIDs(ctx, client)
	if err != nil {
		return err
	}
	current, err := client.GetOIDCClient(ctx, binding.ClientID)
	if err != nil {
		return err
	}
	if current == nil || current.ID != binding.ClientID || current.Name != tinyAuthClientName || current.IsPublic || !current.IsGroupRestricted || !samePocketIDGroupIDs(current.AllowedUserGroups, groups) {
		return errors.New("localowner: migration refuses a changed TinyAuth client identity or policy")
	}
	if slices.Equal(current.CallbackURLs, []string{"https://auth." + from + "/api/oauth/callback/pocketid"}) ||
		(slices.Equal(current.CallbackURLs, []string{binding.CallbackURL}) && !current.PkceEnabled) {
		updater, ok := client.(oidcClientUpdater)
		if !ok {
			return errors.New("localowner: PocketID client cannot migrate its callback")
		}
		if _, err := updater.UpdateOIDCClient(ctx, binding.ClientID, pocketid.RegisterClientRequest{
			ID: current.ID, Name: current.Name, CallbackURLs: []string{binding.CallbackURL},
			IsPublic: false, IsGroupRestricted: true, PkceEnabled: true, SkipConsent: true,
			RequiresReauthentication: current.RequiresReauthentication,
		}); err != nil {
			return err
		}
	}
	if err := s.moveDeviceSignInClient(ctx, client, from, groups); err != nil {
		return err
	}
	// Secret creation/rotation is deliberately absent: the signed local binding
	// still holds the original confidential-client secret.
	return s.verifyTinyAuthPocketIDBinding(ctx, client, owner, groups)
}

// moveDeviceSignInClient gives the client through which devices sign their
// person in the Hub address of the current domain, when it has exactly the
// policy and the address this home gave it before. Anything else stays as it
// is, and PrepareHomeDeviceTrust refuses it. A home that has none yet gets one
// on first use.
func (s *Service) moveDeviceSignInClient(ctx context.Context, client pocketIDOwnerClient, from string, groups []string) error {
	registered, err := client.GetOIDCClient(ctx, HomeDeviceClientID)
	if errors.Is(err, pocketid.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	address, err := localevidence.LocalIdentityRuntimeAddress(s.workspaceRoot)
	if err != nil {
		return err
	}
	left := "https://" + localevidence.IdentityRuntimeAddress{Domain: from}.ServiceHost("base") + HomeDeviceCallbackPath
	if registered == nil || registered.ID != HomeDeviceClientID || !registered.IsPublic || len(registered.Credentials.FederatedIdentities) != 0 ||
		!registered.PkceEnabled || !registered.RequiresReauthentication || !registered.IsGroupRestricted ||
		!samePocketIDGroupIDs(registered.AllowedUserGroups, groups) ||
		(!slices.Equal(registered.CallbackURLs, []string{left}) && !slices.Equal(registered.CallbackURLs, []string{left, HomeDeviceKombifyCallback})) {
		return nil
	}
	updater, ok := client.(oidcClientUpdater)
	if !ok {
		return errors.New("localowner: PocketID client cannot move the device sign-in address")
	}
	settings := registered.Settings()
	settings.CallbackURLs = []string{"https://" + address.ServiceHost("base") + HomeDeviceCallbackPath, HomeDeviceKombifyCallback}
	settings.IsPublic, settings.PkceEnabled, settings.RequiresReauthentication, settings.IsGroupRestricted, settings.SkipConsent = true, true, true, true, true
	oldLaunch := "https://" + localevidence.IdentityRuntimeAddress{Domain: from}.ServiceHost("base") + "/"
	newLaunch := "https://" + address.ServiceHost("base") + "/"
	if settings.LaunchURL == nil || *settings.LaunchURL == "" || *settings.LaunchURL == oldLaunch {
		settings.LaunchURL = &newLaunch
	}
	_, err = updater.UpdateOIDCClient(ctx, HomeDeviceClientID, settings)
	return err
}

func (s *Service) loadDomainMigration() (domainMigrationState, error) {
	var state domainMigrationState
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return state, err
	}
	defer root.Close()
	tx, err := root.BeginTransaction()
	if err != nil {
		return state, err
	}
	defer tx.Close()
	raw, _, err := tx.ReadStableBounded(domainMigrationStatePath, 8<<20)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, err
	}
	signature := state.Signature
	state.Signature = localevidence.OwnerPolicyStateSignature{}
	payload, err := json.Marshal(state)
	state.Signature = signature
	if err != nil {
		return state, err
	}
	if err := localevidence.VerifyOwnerPolicyState(s.workspaceRoot, payload, signature); err != nil {
		return state, err
	}
	if (state.Version != domainMigrationStateV1 && state.Version != domainMigrationStateV2) || state.SpecPath == "" || state.Enrollments == nil {
		return state, errors.New("localowner: unrecognized domain migration state")
	}
	if state.Version == domainMigrationStateV2 {
		if state.Runtime == nil || validateDomainRuntimeHandoff(*state.Runtime) != nil ||
			(state.Prepared && state.Runtime.Phase != "quiesced") || (!state.Prepared && state.Runtime.Phase == "quiesced") {
			return state, errors.New("localowner: invalid domain migration runtime handoff")
		}
	}
	return state, nil
}

func (s *Service) saveDomainMigration(state domainMigrationState) error {
	state.Signature = localevidence.OwnerPolicyStateSignature{}
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	state.Signature, err = localevidence.SignOwnerPolicyState(s.workspaceRoot, payload)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(domainMigrationStatePath, raw)
	return err
}

func credentialIDs(credentials []pocketid.WebAuthnCredential) []string {
	ids := make([]string, 0, len(credentials))
	for _, credential := range credentials {
		if credential.ID != "" {
			ids = append(ids, credential.ID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (s *Service) passkeyActive(subject string, credentials []pocketid.WebAuthnCredential) (bool, bool, error) {
	state, err := s.loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		return len(credentials) > 0, false, nil
	}
	if s.keptSignInHost() != "" {
		return len(credentials) > 0, false, nil
	}
	if err != nil {
		return false, false, err
	}
	enrollment := state.Enrollments[subject]
	// Unknown subjects fail closed too: the server's initial user page can be
	// bounded, and a subject may have been created during an interrupted rollout.
	if !state.Prepared || !enrollment.Started {
		return false, true, nil
	}
	for _, credential := range credentials {
		if credential.ID != "" && !slices.Contains(enrollment.LegacyCredentials, credential.ID) {
			return true, true, nil
		}
	}
	return false, true, nil
}

type oidcIssuerReader interface {
	OIDCIssuer(context.Context) (string, error)
}

// Start reenrollment only after the running PocketID advertises the new issuer.
// Snapshot again at this point so credentials enrolled during rollout at home
// can never make the migrated owner/household status active.
func (s *Service) beginDomainReenrollment(ctx context.Context, client pocketIDOwnerClient, subject string) error {
	state, err := s.loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !state.Prepared {
		return errors.New("localowner: finish domain migration before passkey reenrollment")
	}
	if s.keptSignInHost() != "" {
		return nil
	}
	reader, ok := client.(oidcIssuerReader)
	if !ok {
		return errors.New("localowner: cannot verify the running PocketID issuer")
	}
	_, target := state.moveDomains()
	issuer, err := reader.OIDCIssuer(ctx)
	if err != nil || strings.TrimSuffix(issuer, "/") != "https://id."+target {
		return errors.New("localowner: apply the migrated runtime before enrolling a " + target + " passkey")
	}
	enrollment := state.Enrollments[subject]
	if enrollment.Started {
		return nil
	}
	credentials, err := client.ListUserWebAuthnCredentials(ctx, subject)
	if err != nil {
		return err
	}
	enrollment.LegacyCredentials, enrollment.Started = credentialIDs(credentials), true
	state.Enrollments[subject] = enrollment
	return s.saveDomainMigration(state)
}
