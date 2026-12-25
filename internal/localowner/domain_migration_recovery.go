package localowner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/remotereach"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"gopkg.in/yaml.v3"
)

const (
	abortDomainChangeCommand = "stackkit user owner migrate-domain --abort --owner-approve"
	// pendingCallbackPath remembers a domain whose sign-in address Pocket ID
	// may still hold for TinyAuth although the custody has left it.
	pendingCallbackPath = ".stackkit/custody/identity-domain-callback.json"
)

type pendingCallback struct {
	LeftDomain string                                  `json:"leftDomain"`
	Signature  localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// RestoreDomainMigrationSpec returns the StackSpec to the source domain and
// names the file in which it kept one that was edited since.
type RestoreDomainMigrationSpec func(workspace, specPath, from, to string, before, after []byte) (keptAs string, err error)

// AbortBasementDomainMigration gives up an open change of the identity domain:
// runtime inputs, sign-in record and StackSpec name the source domain again, as
// signed before. In a home that keeps its sign-in address it also takes back a
// change that is made but does not run yet: nothing there belongs to the new
// domain only. The setup from before comes back, or, when somebody edited it
// since, the edited one with the address from before. It needs no container. Pocket ID gets its sign-in address back
// now when it answers, else with the next rollout. The state is removed last,
// so a call that was cut off is repeated, and until then the change stays open.
// The caller holds the lifecycle mutation lock and the Owner's approval.
func (s *Service) AbortBasementDomainMigration(ctx context.Context, specPath string, restoreSpec RestoreDomainMigrationSpec) (DomainMigration, error) {
	state, err := s.loadDomainMigration()
	if errors.Is(err, os.ErrNotExist) {
		if custody, custodyErr := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot); custodyErr == nil && s.keptSignInHost() != "" {
			return DomainMigration{}, fmt.Errorf("localowner: no change of the address is open; this homelab names %s. If it does not run there, start it with: stackkit user owner migrate-domain --to %s --spec %s --owner-approve --quiesce-runtime", custody.Domain, custody.Domain, specPath)
		}
		return DomainMigration{}, errors.New("localowner: no change of the sign-in domain is open")
	}
	unreadable := err
	if unreadable != nil {
		if state, err = s.inferDomainMigration(specPath, unreadable); err != nil {
			return DomainMigration{}, err
		}
	}
	from, to := state.moveDomains()
	if from == to {
		// The state is lost and everything on disk names one domain. A public
		// one is never the source of a change.
		if _, source := resolvedplan.IdentityOriginOf(from); from != localevidence.LegacyBasementDomain && source != "local-only" {
			return DomainMigration{}, fmt.Errorf("localowner: this homelab already names %s everywhere, so the change cannot be given up; finish it with: stackkit user owner migrate-domain --to %s --spec %s --owner-approve --quiesce-runtime", to, to, state.SpecPath)
		}
	}
	result := DomainMigration{From: from, To: to, Status: "given-up", SignInHost: s.keptSignInHost(), SpecPath: state.SpecPath, ReachMode: state.ReachMode}
	if state.Finished {
		return result, fmt.Errorf("localowner: the change from %s to %s is finished; to change the address back run: stackkit user owner migrate-domain --to %s --spec %s --owner-approve --quiesce-runtime", from, to, from, state.SpecPath)
	}
	if state.Prepared && result.SignInHost != "" {
		custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
		if err != nil {
			return result, err
		}
		if custody.Domain != to {
			return result, fmt.Errorf("localowner: this homelab names %s, not %s, so there is no change to take back", custody.Domain, to)
		}
		// Open again until everything names the source: a rollout in between is
		// refused, and repeating this call goes on.
		current, err := s.readWorkspaceFile(state.SpecPath, 4<<20)
		if err != nil {
			return result, err
		}
		if !bytes.Equal(current, state.AfterSpec) {
			state.BeforeSpec, state.AfterSpec = nil, current // edited since
		}
		state.Prepared, state.MovedAt = false, time.Time{}
		if state.Runtime != nil {
			state.Runtime.Phase = "captured"
		}
		if err := s.saveDomainMigration(state); err != nil {
			return result, err
		}
	}
	if state.Prepared {
		return result, fmt.Errorf("localowner: the change of the sign-in domain from %s to %s is already made and cannot be given up; go on with it: stackkit generate, then stackkit apply", from, to)
	}
	if unreadable == nil && state.Runtime != nil && state.Runtime.Phase == "quiescing" {
		// A change that is finished after all starts again from what runs then.
		state.Runtime.Phase = "captured"
		if err := s.saveDomainMigration(state); err != nil {
			return result, err
		}
	}
	if from != to {
		if err := s.savePendingCallback(to); err != nil {
			return result, err
		}
	}
	if err := localevidence.RevertBasementRuntimeDomain(s.workspaceRoot, from); err != nil {
		return result, err
	}
	keptSpec, err := restoreSpec(s.workspaceRoot, state.SpecPath, from, to, state.BeforeSpec, state.AfterSpec)
	if err != nil {
		return result, err
	}
	if keptSpec != "" {
		result.Next = append(result.Next, "The setup file was edited since the change started. That version was kept as "+keptSpec+".")
	}
	reachable, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.settlePendingCallback(reachable); err != nil {
		slog.Warn("Pocket ID did not take the sign-in address back yet; the next stackkit apply does it", "reason", err)
	}
	if unreadable != nil {
		keptAs, err := s.keepDomainMigrationState()
		if err != nil {
			return result, err
		}
		result.Next = append(result.Next, "The record of the change could not be read. It was kept as "+keptAs+".")
	}
	if err := s.removeWorkspaceFile(domainMigrationStatePath); err != nil {
		return result, err
	}
	if result.SignInHost != "" {
		return result, nil // The command rolls the domain from before out.
	}
	next := "Start the homelab on " + from + " again: stackkit generate, then stackkit apply."
	if from == localevidence.LegacyBasementDomain {
		next = "Start the homelab on " + from + " again with the prior-release CLI: generate, then apply."
	}
	result.Next = append(result.Next, next)
	return result, nil
}

// inferDomainMigration finds the two domains of a change whose state cannot be
// read. The change moves the runtime inputs before the StackSpec, so while it
// is open the StackSpec, or the pending rewrite of the inputs, still names the
// source. Giving a change up works the other way round, and its first step
// records the domain it leaves. Both domains are the same when everything names
// one.
func (s *Service) inferDomainMigration(specPath string, unreadable error) (domainMigrationState, error) {
	state := domainMigrationState{SpecPath: filepath.ToSlash(filepath.Clean(specPath))}
	if err := s.requireOwnerEvidence(unreadable); err != nil {
		return state, err
	}
	if _, err := (remotereach.Host{Workspace: s.workspaceRoot}).Load(); err != nil {
		state.ReachMode = ReachModeUnknown // The change can have closed it.
	}
	givenUp, _ := s.loadPendingCallback() // unreadable, it tells nothing
	from, to, err := localevidence.PendingBasementDomainMove(s.workspaceRoot)
	if err == nil {
		if from == givenUp.LeftDomain {
			from, to = to, from
		}
		state.From, state.To = from, to
		return state, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return state, err
	}
	custody, err := localevidence.LoadBasementRuntimeCustody(s.workspaceRoot)
	if err != nil {
		return state, err
	}
	state.From, state.To = custody.Domain, custody.Domain
	raw, err := s.readWorkspaceFile(state.SpecPath, 4<<20)
	if err != nil {
		return state, err
	}
	if named := specDomain(raw); named != givenUp.LeftDomain && s.validateDomainMove(named, custody.Domain) == nil {
		state.From = named
	} else if s.validateDomainMove(custody.Domain, named) == nil {
		state.To = named // a change that was being given up, or an edited StackSpec
	}
	return state, nil
}

// rebuildDomainMigration makes the state of a change again when the stored one
// cannot be read, from the custody, the StackSpec, Pocket ID and the containers
// as they are now. Every passkey that exists now counts as one of the old
// origin: the lost state could tell which are newer, nothing else can.
func (s *Service) rebuildDomainMigration(ctx context.Context, specPath, to string, unreadable error) (domainMigrationState, string, error) {
	state, err := s.inferDomainMigration(specPath, unreadable)
	if err != nil {
		return state, "", err
	}
	if s.domainRuntime == nil {
		return state, "", errors.New("localowner: domain runtime handoff is unavailable")
	}
	moved := state.From == to && state.To == to
	switch {
	case moved:
		state.From = s.leftDomain(ctx, to)
	case state.From == state.To:
		state.To = to
	case state.To != to:
		return state, "", errors.New("localowner: resume domain migration with the original target domain " + state.To)
	}
	if err := s.validateDomainMove(state.From, state.To); err != nil {
		return state, "", err
	}
	runtimeHandoff, err := s.domainRuntime.Recapture(ctx, s.workspaceRoot, state.From)
	if err != nil {
		return state, "", err
	}
	_, client, err := s.ready(ctx)
	if err != nil {
		return state, "", err
	}
	state.Version, state.Runtime = domainMigrationStateV2, &runtimeHandoff
	state.Enrollments, err = legacyEnrollments(ctx, client)
	if err != nil {
		if !moved {
			return state, "", fmt.Errorf("localowner: Pocket ID does not answer, and the change needs it to move the sign-in address: %w", err)
		}
		// Only Pocket ID is left to follow, and it does so with the next
		// rollout. A passkey without a record counts as one of the old origin.
		state.Enrollments = map[string]domainEnrollment{}
		if err := s.savePendingCallback(state.From); err != nil {
			return state, "", err
		}
		if len(runtimeHandoff.Containers) == 0 {
			// Nothing is left to stop. Only a V1 state carries no containers.
			state.Version, state.Runtime = domainMigrationStateV1, nil
			state.Prepared, state.MovedAt = true, s.now().UTC()
		} else {
			state.Runtime.Phase = "quiescing"
		}
	} else if len(runtimeHandoff.Containers) == 0 {
		return state, "", errors.New("localowner: Pocket ID answers, but no container of the Core of this home runs")
	}
	keptAs, err := s.keepDomainMigrationState()
	if err != nil {
		return state, "", err
	}
	return state, keptAs, s.saveDomainMigration(state)
}

// leftDomain is the source of a change that everything on disk has completed.
// Pocket ID may still hold its sign-in address; otherwise it is the domain such
// a change usually comes from, which is then only told.
func (s *Service) leftDomain(ctx context.Context, to string) string {
	if _, client, err := s.ready(ctx); err == nil {
		current, err := client.GetOIDCClient(ctx, localevidence.TinyAuthPocketIDClientID)
		if err == nil && current != nil && len(current.CallbackURLs) == 1 {
			if callback, err := url.Parse(current.CallbackURLs[0]); err == nil {
				if domain, found := strings.CutPrefix(callback.Hostname(), "auth."); found && s.validateDomainMove(domain, to) == nil {
					return domain
				}
			}
		}
	}
	if to == localevidence.MigratedBasementDomain {
		return localevidence.LegacyBasementDomain
	}
	return localevidence.MigratedBasementDomain
}

// requireOwnerEvidence tells an unreadable state from a home whose Owner
// evidence is gone, which neither finishing nor giving up may touch.
func (s *Service) requireOwnerEvidence(unreadable error) error {
	if _, err := localevidence.LoadOwnerCustody(s.workspaceRoot); err != nil {
		return errors.Join(unreadable, err)
	}
	if _, err := localevidence.LoadOwnerKey(s.workspaceRoot); err != nil {
		return errors.Join(unreadable, err)
	}
	return nil
}

func legacyEnrollments(ctx context.Context, client pocketIDOwnerClient) (map[string]domainEnrollment, error) {
	users, err := client.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	enrollments := make(map[string]domainEnrollment, len(users))
	for _, user := range users {
		credentials, err := client.ListUserWebAuthnCredentials(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		enrollments[user.ID] = domainEnrollment{LegacyCredentials: credentialIDs(credentials)}
	}
	return enrollments, nil
}

// settlePendingCallback gives the TinyAuth client in Pocket ID the callback of
// this home's signed sign-in record when it still has the one of the domain
// the custody left. Any other callback is refused as before.
func (s *Service) settlePendingCallback(ctx context.Context) error {
	record, err := s.loadPendingCallback()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.convergeMigratedTinyAuth(ctx, record.LeftDomain); err != nil {
		return err
	}
	return s.removeWorkspaceFile(pendingCallbackPath)
}

func (s *Service) loadPendingCallback() (pendingCallback, error) {
	raw, err := s.readWorkspaceFile(pendingCallbackPath, 1<<20)
	if err != nil {
		return pendingCallback{}, err
	}
	var record pendingCallback
	if err := json.Unmarshal(raw, &record); err != nil {
		return pendingCallback{}, err
	}
	payload, err := json.Marshal(pendingCallback{LeftDomain: record.LeftDomain})
	if err != nil {
		return pendingCallback{}, err
	}
	if err := localevidence.VerifyOwnerPolicyState(s.workspaceRoot, payload, record.Signature); err != nil {
		return pendingCallback{}, err
	}
	return record, nil
}

func (s *Service) savePendingCallback(leftDomain string) error {
	record := pendingCallback{LeftDomain: leftDomain}
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if record.Signature, err = localevidence.SignOwnerPolicyState(s.workspaceRoot, payload); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return s.withWorkspaceFiles(func(_ *confinedfs.Transaction, view confinedfs.View) error {
		_, err := view.WriteAtomic0600(pendingCallbackPath, raw)
		return err
	})
}

// keepDomainMigrationState keeps an unreadable state under another name. The
// state itself stays until the caller replaces or removes it, so the change is
// never open without a record. Only one that cannot even be copied is moved.
func (s *Service) keepDomainMigrationState() (string, error) {
	keptAs := domainMigrationStatePath + ".unreadable-" + s.now().UTC().Format("20060102T150405Z")
	return keptAs, s.withWorkspaceFiles(func(tx *confinedfs.Transaction, view confinedfs.View) error {
		raw, _, err := tx.ReadStableBounded(domainMigrationStatePath, 64<<20)
		if err != nil {
			// A link or a file that no read reaches moves as it is.
			plain, rootErr := os.OpenRoot(s.workspaceRoot)
			if rootErr != nil {
				return errors.Join(err, rootErr)
			}
			defer func() { _ = plain.Close() }()
			return plain.Rename(domainMigrationStatePath, keptAs)
		}
		_, err = view.WriteAtomic0600NoReplace(keptAs, raw)
		return err
	})
}

func (s *Service) readWorkspaceFile(relative string, limit int64) (raw []byte, err error) {
	err = s.withWorkspaceFiles(func(tx *confinedfs.Transaction, _ confinedfs.View) error {
		raw, _, err = tx.ReadStableBounded(relative, limit)
		return err
	})
	return raw, err
}

// removeWorkspaceFile removes a file; one that is gone already is no error.
func (s *Service) removeWorkspaceFile(relative string) error {
	return s.withWorkspaceFiles(func(tx *confinedfs.Transaction, _ confinedfs.View) error {
		info, err := tx.Lstat(relative)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.RemoveRegularFile(relative, info); err != nil {
			return err
		}
		_, err = tx.SyncDirectory(filepath.ToSlash(filepath.Dir(relative)))
		return err
	})
}

func (s *Service) withWorkspaceFiles(use func(*confinedfs.Transaction, confinedfs.View) error) error {
	root, err := confinedfs.Open(s.workspaceRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Close() }()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	return use(tx, view)
}

func specDomain(raw []byte) string {
	var spec struct {
		Network struct {
			Domain struct {
				Base string `yaml:"base"`
			} `yaml:"domain"`
		} `yaml:"network"`
	}
	_ = yaml.Unmarshal(raw, &spec)
	return spec.Network.Domain.Base
}
