package identity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// The local removal chain (homelab identity target §6.2, §10). Every person
// revokes their own devices and the Owner all of them; removing a member
// revokes every device of the account and the account itself. Revocation
// ends what the device holds. The report names each artifact of
// revocation-registry.v1.json the chain covers and its outcome, including
// the ones no code issues yet.

// Revocation registry artifact IDs (workspace revocation-registry.v1.json).
const (
	HomeArtifactAccount       = "homelab.account"
	HomeArtifactDevice        = "homelab.device"
	HomeArtifactSession       = "homelab.session"
	HomeArtifactAppCredential = "homelab.app_credential"
	HomeArtifactVPNPeer       = "homelab.vpn_peer"
	HomeArtifactSatellite     = "homelab.satellite"
)

// Revocation reasons recorded on a registry entry.
const (
	HomeRevokedByPerson  = "person"
	HomeRevokedByOwner   = "owner"
	HomeRevokedByUndo    = "undo"
	HomeRevokedByRemoval = "account-removed"
	HomeRevokedByRestore = "restore"
	// HomeRevokedUnconfirmed is another device's removal without the person's
	// passkey. It ends the access at once, but a pinned Owner device may still
	// start and finish a recovery with the offline code for
	// homeUnconfirmedRecoveryRetention: a stolen device could otherwise remove
	// or undo the Owner's other devices before a recovery starts.
	HomeRevokedUnconfirmed = "other-device"
)

// homeUnconfirmedRecoveryRetention outlasts a week to notice the removal and
// one cancelled recovery, a day each, by every other device that can be pinned
// (ownerDevicePinLimit). Then the removal is final.
const homeUnconfirmedRecoveryRetention = 30 * 24 * time.Hour

// mayStillRecover: removed by another device without the passkey, not long ago.
func (d HomeDevice) mayStillRecover(now time.Time) bool {
	return d.Revoked && d.RevokedBy == HomeRevokedUnconfirmed && d.RevokedAt != nil &&
		now.Before(d.RevokedAt.Add(homeUnconfirmedRecoveryRetention))
}

// HomeRevocation is the outcome of one revocation: the revoked entries and
// one line per revocation-registry artifact.
type HomeRevocation struct {
	Devices   []HomeDevice          `json:"devices"`
	Artifacts []HomeRevokedArtifact `json:"artifacts"`
}

// HomeRevokedArtifact is what the chain did for one artifact. Status is
// "revoked", "removed", "none-issued" (no code issues this artifact yet) or
// "not-current" (the step could not run and the detail says what remains).
type HomeRevokedArtifact struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// RevokeHomeDevice permanently revokes one device key for actor: a person
// revokes only their own account's devices, the Owner any device. A device of
// another account is reported as not found. Revocation only removes access,
// so it needs no fresh step-up, except where it would end a recovery
// (requireHomeRevocationStepUp); the key can never enroll again.
func RevokeHomeDevice(root, deviceID string, actor HomeActor, now time.Time) (HomeRevocation, error) {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return HomeRevocation{}, err
	}
	device, ok := findHomeDevice(registry.Devices, deviceID)
	if !ok || (!actor.Owner && (actor.Account == "" || device.AccountSubject != actor.Account)) {
		return HomeRevocation{}, ErrHomeDeviceNotFound
	}
	if deviceID != actor.Device && homeActorInUndoWindow(registry.Devices, actor, now) {
		return HomeRevocation{}, ErrHomeActorInUndoWindow
	}
	if err := requireHomeRevocationStepUp(root, deviceID, actor, now); err != nil {
		return HomeRevocation{}, err
	}
	// Removed already: what is left to end is its recovery.
	if device.mayStillRecover(now) && unconfirmedBy(actor, deviceID) {
		return HomeRevocation{}, ErrHomeStepUpDenied
	}
	reason := HomeRevokedByPerson
	if actor.Owner {
		reason = HomeRevokedByOwner
	}
	return revokeHomeDevices(root, func(entry HomeDevice) bool { return entry.ID == deviceID }, reason, actor, now)
}

// requireHomeRevocationStepUp refuses one device's revocation of another one
// whose recovery is pending, until the person approved it with their passkey:
// revoking that device ends the recovery, so a stolen device could otherwise
// keep the Owner out. The device itself and the console always revoke.
func requireHomeRevocationStepUp(root, deviceID string, actor HomeActor, now time.Time) error {
	if actor.SteppedUp || actor.Device == "" || actor.Device == deviceID {
		return nil
	}
	pending, err := deviceRecoveryPending(root, deviceID, now)
	if err == nil && pending {
		return ErrHomeStepUpDenied
	}
	return err
}

// unconfirmedBy: another device acts and no passkey approved it.
func unconfirmedBy(actor HomeActor, deviceID string) bool {
	return actor.Device != "" && actor.Device != deviceID && !actor.SteppedUp
}

// homeRevocationStepUp is the action that step-up approves.
func homeRevocationStepUp(deviceID string) (HomeStepUpAction, error) {
	return NewHomeStepUpAction(HomeStepUpCustodyChange, struct {
		Action string `json:"action"`
		Device string `json:"device"`
	}{"device-revoke", deviceID})
}

// RevokeHomeAccount is the local part of removing a member: every device of
// the account (active, pending or lapsed) is revoked with all it holds, and
// the account joins the revoked accounts of the Owner-signed Home trust, so
// no passkey assertion of it is accepted again. The Owner's account is
// refused. Deleting the Pocket ID user is the caller's next step.
func RevokeHomeAccount(root, account string, now time.Time) (HomeRevocation, error) {
	now = now.UTC()
	if account == "" {
		return HomeRevocation{}, ErrHomeDeviceNotFound
	}
	state, stateErr := loadHomeVerifierState(root)
	if stateErr == nil && state.Trust.PocketID.Subject == account {
		return HomeRevocation{}, errors.New("identity: the Owner's account cannot be removed")
	}
	// The removed account is recorded first, so a failure of any later step
	// still keeps it from enrolling and every trust refresh revokes it.
	if err := updateHomeDeviceRegistry(root, func(registry *homeDeviceRegistry) error {
		if !slices.Contains(registry.RemovedAccounts, account) {
			registry.RemovedAccounts = append(registry.RemovedAccounts, account)
		}
		return nil
	}); err != nil {
		return HomeRevocation{}, err
	}
	report, err := revokeHomeDevices(root, func(entry HomeDevice) bool { return entry.AccountSubject == account }, HomeRevokedByRemoval, HomeActor{Owner: true}, now)
	if err != nil {
		return report, err
	}
	// An address on a joined server can outlast its device's lapsed entry.
	if _, addressErr := endHomeJoinedAppAddresses(root, now, func(record homeJoinedAppAddress) bool { return record.Account == account }); addressErr != nil {
		slog.Warn("the personal addresses of a removed account on joined servers were not marked as ended; none of them is in any state", "error", addressErr)
	}
	accountArtifact := HomeRevokedArtifact{ID: HomeArtifactAccount, Status: "revoked", Detail: "the account is a revoked account of the Owner-signed Home trust and can never enroll again; its passkey sign-ins are refused"}
	switch err := revokeHomeTrustSubject(root, account, now); {
	case errors.Is(err, fs.ErrNotExist):
		accountArtifact = HomeRevokedArtifact{ID: HomeArtifactAccount, Status: "revoked", Detail: "no Home trust is bound on this server yet; the account is recorded as removed and the first trust binding revokes it"}
	case err != nil:
		accountArtifact = HomeRevokedArtifact{ID: HomeArtifactAccount, Status: "not-current", Detail: "the Home trust could not be re-signed (" + err.Error() + "); the account is recorded as removed and the next trust refresh revokes it"}
	}
	report.Artifacts = append([]HomeRevokedArtifact{accountArtifact}, report.Artifacts...)
	return report, nil
}

// EndHomeAccountDevices revokes every device of one member who lost one
// (platform-5zt06v.2). Unlike RevokeHomeAccount the account stays, so the
// member can sign in and add a device again. The Owner's account is refused.
func EndHomeAccountDevices(root, account string, now time.Time) (HomeRevocation, error) {
	now = now.UTC()
	if account == "" {
		return HomeRevocation{}, ErrHomeDeviceNotFound
	}
	state, stateErr := loadHomeVerifierState(root)
	if stateErr == nil && state.Trust.PocketID.Subject == account {
		return HomeRevocation{}, errors.New("identity: the Owner's devices are not ended for a passkey reset")
	}
	report, err := revokeHomeDevices(root, func(entry HomeDevice) bool { return entry.AccountSubject == account }, HomeRevokedByOwner, HomeActor{Owner: true}, now)
	if err != nil {
		return report, err
	}
	// An address on a joined server can outlast its device's lapsed entry.
	if _, addressErr := endHomeJoinedAppAddresses(root, now, func(record homeJoinedAppAddress) bool { return record.Account == account }); addressErr != nil {
		slog.Warn("the personal addresses of a member on joined servers were not marked as ended", "error", addressErr)
	}
	return report, nil
}

// revokeHomeDevices revokes every matching entry in one registry write,
// resolves their notices, removes their VPN add-on peers and reports the
// artifacts.
func revokeHomeDevices(root string, match func(HomeDevice) bool, reason string, actor HomeActor, now time.Time) (HomeRevocation, error) {
	now = now.UTC()
	by := actor.Device
	if by == "" && actor.Owner {
		by = HomeRevokedByOwner
	}
	if by == "" {
		by = actor.Account
	}
	noticeState := HomeNoticeClosed
	if reason == HomeRevokedByUndo {
		noticeState = HomeNoticeUndone
	}
	// Only the Owner's devices recover. An unknown Owner counts as every account.
	owner, _ := recoveryOwnerSubject(root)
	startHomeEndedSignIns(context.Background(), root)
	var revoked []HomeDevice
	err := updateHomeDeviceRegistry(root, func(registry *homeDeviceRegistry) error {
		for index := range registry.Devices {
			device := &registry.Devices[index]
			if !match(*device) {
				continue
			}
			final := !unconfirmedBy(actor, device.ID) || owner != "" && device.AccountSubject != owner
			if !device.Revoked || device.RevokedBy == HomeRevokedUnconfirmed && final {
				device.Revoked, device.RevokedAt, device.RevokedBy = true, &now, reason
				if !final {
					device.RevokedBy = HomeRevokedUnconfirmed
				}
			}
			revoked = append(revoked, *device)
			resolveHomeNotices(registry, device.ID, noticeState, by, now)
		}
		return nil
	})
	if err != nil {
		return HomeRevocation{}, err
	}
	invalidateHomeVerifier(root)
	ids := make([]string, 0, len(revoked))
	for _, device := range revoked {
		ids = append(ids, device.ID)
	}
	report := HomeRevocation{Devices: revoked}
	report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{
		ID: HomeArtifactDevice, Status: "revoked",
		Detail: fmt.Sprintf("%d registry entries revoked; their renewals stop at once and every verifier refuses their credentials within %s", len(revoked), homeRevocationRefresh),
	})
	removed, peerErr := removeHomeOverlayPeers(root, ids)
	switch {
	case errors.Is(peerErr, ErrHomeOverlayCustodyAbsent):
		report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{ID: HomeArtifactVPNPeer, Status: "not-current",
			Detail: "this process holds no VPN add-on custody; the host's resync, which the registry change triggers, renders only active devices and drops the revoked devices' peer records"})
	case peerErr != nil:
		report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{ID: HomeArtifactVPNPeer, Status: "not-current",
			Detail: "the VPN add-on peer registry could not be updated (" + peerErr.Error() + "); its rendered configuration still omits revoked devices"})
	default:
		report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{ID: HomeArtifactVPNPeer, Status: "removed",
			Detail: fmt.Sprintf("%d VPN add-on peers removed from the peer registry and the rendered interface; a running interface drops them at its next resync", removed)})
	}
	// A coordinated VPN tool's peers are the host reconciler's: it deletes
	// them on this registry change and in its periodic pass.
	if announcement := homeVPNAnnouncement(root); announcement != nil && announcement.Tool != HomeVPNToolWireGuard {
		detail := fmt.Sprintf("the %s add-on's host reconciler (stackkit-vpn.service) deletes these devices' nodes and join keys on this registry change, with a full pass every 30 seconds", announcement.Tool)
		if homeVPNCoordinatedCustodyHeld(root) {
			pending := 0
			if peers, ledgerErr := ListHomeVPNPeers(root); ledgerErr == nil {
				for _, peer := range peers {
					if peer.Tool == announcement.Tool && slices.Contains(ids, peer.DeviceID) {
						pending++
					}
				}
			}
			detail += fmt.Sprintf(" (%d in its ledger)", pending)
		}
		for index := range report.Artifacts {
			if report.Artifacts[index].ID == HomeArtifactVPNPeer {
				report.Artifacts[index] = HomeRevokedArtifact{ID: HomeArtifactVPNPeer, Status: "not-current", Detail: detail}
			}
		}
	}
	report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{ID: HomeArtifactSession, Status: "revoked",
		Detail: fmt.Sprintf("Access Gate browser sessions of these devices end: every session check needs an active device (within %s)", homeRevocationRefresh)})
	passes, passErr := revokeHomeAppPassesOfDevices(root, ids, now)
	oidcSessions, oidcErr := revokeHomeAppOIDCSessionsOfDevices(root, ids, now)
	appHosts, hostErr := revokeHomeAppHostsOfDevices(root, ids, now)
	switch {
	case passErr != nil || oidcErr != nil || hostErr != nil:
		var errs []string
		if passErr != nil {
			errs = append(errs, "app passes: "+passErr.Error())
		}
		if oidcErr != nil {
			errs = append(errs, "app OIDC sessions: "+oidcErr.Error())
		}
		if hostErr != nil {
			errs = append(errs, "personal app hosts: "+hostErr.Error())
		}
		report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{ID: HomeArtifactAppCredential, Status: "revoked",
			Detail: "app credential records could not be fully updated (" + strings.Join(errs, "; ") + "); every app pass, app OIDC session and personal app host check needs an active device, so all are refused"})
	default:
		report.Artifacts = append(report.Artifacts, HomeRevokedArtifact{ID: HomeArtifactAppCredential, Status: "revoked",
			Detail: fmt.Sprintf("%d app passes and %d device-bound app OIDC sessions revoked, %d personal app hosts taken back; every check needs an active device (within %s)", passes, oidcSessions, appHosts, homeRevocationRefresh)})
	}
	report.Artifacts = append(report.Artifacts, homeSatelliteRevocation())
	return report, nil
}

// Satellite credentials are not yet issued by this authority. Do not claim
// they were revoked until issuance and open-stream enforcement are wired.
func homeSatelliteRevocation() HomeRevokedArtifact {
	return HomeRevokedArtifact{ID: HomeArtifactSatellite, Status: "none-issued", Detail: "satellite credentials are not yet issued by this authority"}
}

// revokeHomeTrustSubject re-signs the bound Home trust with the account
// added to its revoked accounts. It needs no Pocket ID: the pin is
// unchanged and only the revocation list grows.
func revokeHomeTrustSubject(root, account string, now time.Time) error {
	state, err := loadHomeVerifierState(root)
	if err != nil {
		return err
	}
	if slices.Contains(state.Trust.RevokedSubjects, account) {
		return nil
	}
	next := state.Trust
	next.RevokedSubjects = append(append([]string{}, state.Trust.RevokedSubjects...), account)
	next.IssuedAt = now.Truncate(time.Second)
	if !next.IssuedAt.After(state.Trust.IssuedAt) {
		next.IssuedAt = state.Trust.IssuedAt.Add(time.Second)
	}
	if !next.ExpiresAt.After(next.IssuedAt) || !next.ExpiresAt.After(now) {
		return errors.New("the bound Home trust has expired; every passkey verification already fails closed")
	}
	return BindHomePublicTrust(root, next)
}
