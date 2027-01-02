package identity

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
)

// RedeemRecoveryCodeAtConsole is the local console path: a valid, unconsumed
// code yields the Owner's passkey registration link at once. Any pending
// device recovery ends. The code is consumed only after the link exists.
func RedeemRecoveryCodeAtConsole(ctx context.Context, root, code string, issue RecoveryPasskeyIssuer, now time.Time) (RecoveryPasskeyLink, error) {
	now = now.UTC()
	subject, err := recoveryOwnerSubject(root)
	if err != nil {
		return RecoveryPasskeyLink{}, err
	}
	var link RecoveryPasskeyLink
	err = updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		if !state.codeMatches(code) {
			return ErrRecoveryDenied
		}
		issued, err := issue(ctx, subject)
		if err != nil {
			return err
		}
		link = issued
		consumed := now
		state.Code.ConsumedAt = &consumed
		ended := state.Pending
		state.Pending = nil
		addRecoveryNotice(root, state, RecoveryNoticeRedeemed, "console", ended, now)
		return nil
	})
	return link, err
}

// RequestDeviceRecovery starts the delayed path from an enrolled Owner device:
// the proof's key must be an active registry entry of the Owner's account and
// the code must be valid. The recovery becomes eligible after 24 hours; every
// Owner device receives a notice and the console or any Owner device can
// cancel it meanwhile.
func RequestDeviceRecovery(root string, request RecoveryDeviceRequest, now time.Time) (RecoveryRequest, error) {
	now = now.UTC()
	device, subject, err := verifyRecoveryDeviceProof(root, request, http.MethodPost, RecoveryRequestPath, now)
	if err != nil {
		return RecoveryRequest{}, err
	}
	var pending RecoveryRequest
	err = updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		state.endInactivePending(root, now)
		// The code is checked first, so a device without it learns nothing
		// about a pending recovery.
		if !state.deviceCodeMatches(root, request.Code, "device:"+device.ID, now, state.codeMatches) {
			return ErrRecoveryDenied
		}
		if state.Pending != nil {
			if state.Pending.Device != device.ID {
				return ErrRecoveryPending
			}
			pending = *state.Pending
			return nil
		}
		id, err := randomRecoveryID()
		if err != nil {
			return err
		}
		pending = RecoveryRequest{
			ID: id, Device: device.ID, Account: subject, RequestedAt: now,
			EligibleAt: now.Add(RecoveryDeviceDelay), ExpiresAt: now.Add(RecoveryDeviceDelay + RecoveryRequestWindow),
		}
		state.Pending = &pending
		addRecoveryNotice(root, state, RecoveryNoticeRequested, "device:"+device.ID, &pending, now)
		return nil
	})
	return pending, err
}

// CompleteDeviceRecovery finishes a pending device recovery: the same device
// key, the same valid code, no earlier than 24 hours after the request and
// before it expired. The link leaves only sealed to the key the proof names.
// The code is consumed only after the sealed link exists. An answer can still be
// lost on the way, so the same device gets another link with the same code while
// the first one would live, at most recoveryCompleteLimit in all.
func CompleteDeviceRecovery(ctx context.Context, root string, request RecoveryDeviceRequest, issue RecoveryPasskeyIssuer, now time.Time) (RecoveryEnvelope, error) {
	now = now.UTC()
	device, subject, err := verifyRecoveryDeviceProof(root, request, http.MethodPost, RecoveryCompletePath, now)
	if err != nil {
		return RecoveryEnvelope{}, err
	}
	key, err := ParseRecoveryEnvelopeKey(request.LinkKey)
	if err != nil {
		return RecoveryEnvelope{}, ErrRecoveryDenied
	}
	var link RecoveryEnvelope
	err = updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		// Re-read the registry under the state lock: a revocation that raced
		// the proof check ends the request here.
		state.endInactivePending(root, now)
		pending, matches := state.Pending, state.codeMatches
		if completed := state.repeatable(device.ID, now); completed != nil {
			if _, pinned := ownerDevicePinFor(root, device.ID, subject, now); !pinned || !recoveryDeviceActive(root, completed, now) {
				return ErrRecoveryDenied
			}
			pending, matches = completed, state.codeIs
		}
		if pending == nil || pending.Device != device.ID || pending.Account != subject {
			return ErrRecoveryDenied
		}
		if now.Before(pending.EligibleAt) {
			return ErrRecoveryNotYet
		}
		if !state.deviceCodeMatches(root, request.Code, "device:"+device.ID, now, matches) {
			return ErrRecoveryDenied
		}
		issued, err := issue(ctx, subject)
		if err != nil {
			return err
		}
		if link, err = sealRecoveryLink(key, issued); err != nil {
			return err
		}
		if state.Code.ConsumedAt == nil {
			consumed := now
			state.Code.ConsumedAt = &consumed
		}
		state.Pending = nil
		addRecoveryNotice(root, state, RecoveryNoticeCompleted, "device:"+device.ID, pending, now)
		return nil
	})
	return link, err
}

// CancelRecoveryAtConsole ends a pending device recovery from the console.
func CancelRecoveryAtConsole(root string, now time.Time) (bool, error) {
	return cancelRecovery(root, "console", now.UTC())
}

// CancelDeviceRecovery ends a pending device recovery from any enrolled Owner
// device; no code is needed to stop a recovery. A device stops the recovery of
// another one once per recovery code, so a stolen device cannot keep the Owner
// out. An Owner who did not start the recovery removes that device or replaces
// the code, which ends it for good; the console always cancels.
func CancelDeviceRecovery(root string, request RecoveryDeviceRequest, now time.Time) (bool, error) {
	now = now.UTC()
	device, _, err := verifyRecoveryDeviceProof(root, request, http.MethodPost, RecoveryCancelPath, now)
	if err != nil {
		return false, err
	}
	return cancelRecovery(root, "device:"+device.ID, now)
}

// DeviceRecoveryNotices returns, newest first, the notices addressed to the
// enrolled Owner device whose key signed the proof (GET with DPoP), so an
// Owner device learns of a recovery started elsewhere within its 24 hours.
func DeviceRecoveryNotices(root string, request RecoveryDeviceRequest, now time.Time) ([]RecoveryNotice, error) {
	device, _, err := verifyRecoveryDeviceProof(root, request, http.MethodGet, RecoveryDeviceNoticesPath, now.UTC())
	if err != nil {
		return nil, err
	}
	notices, err := ListRecoveryNotices(root)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(notices, func(notice RecoveryNotice) bool { return !slices.Contains(notice.Devices, device.ID) }), nil
}

// ResetRecoveryAfterRestore runs when a set's custody was installed on a
// replacement Authority. The set may predate a cancellation, a new code or a
// device revocation, so it must not revive a pending device recovery, the
// failure count, or a code the Owner may since have replaced: the pending
// recovery ends and the restored code counts as used until the Owner issues a
// new one (stackkit break-glass code). ownerKey says that the Owner's recovery
// key opened the set, which proves its offline custody.
func ResetRecoveryAfterRestore(root string, ownerKey bool, now time.Time) error {
	now = now.UTC()
	return updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		ended := state.Pending
		state.Pending, state.DeviceFailures = nil, nil
		if state.Code.ConsumedAt == nil {
			consumed := now
			state.Code.ConsumedAt = &consumed
		}
		if state.AcknowledgedAt == nil && ownerKey {
			acknowledged := now
			state.AcknowledgedAt = &acknowledged
		}
		addRecoveryNotice(root, state, RecoveryNoticeRestored, "console", ended, now)
		return nil
	})
}

func cancelRecovery(root, origin string, now time.Time) (bool, error) {
	cancelled := false
	err := updateRecoveryState(root, false, func(state *recoveryState, _ bool) error {
		state.endInactivePending(root, now)
		if state.Pending == nil {
			return nil
		}
		if device, ok := strings.CutPrefix(origin, "device:"); ok && device != state.Pending.Device {
			// A removed device recovers, but stops nobody.
			registry, err := loadHomeDeviceRegistry(root)
			if err != nil {
				return err
			}
			if entry, known := findHomeDevice(registry.Devices, device); !known || !entry.Active(now) {
				return ErrRecoveryDenied
			}
			if slices.Contains(state.Code.CancelledBy, device) {
				return ErrRecoveryCancelUsed
			}
			state.Code.CancelledBy = append(state.Code.CancelledBy, device)
		}
		ended := state.Pending
		state.Pending, cancelled = nil, true
		addRecoveryNotice(root, state, RecoveryNoticeCancelled, origin, ended, now)
		return nil
	})
	return cancelled, err
}

// repeatable returns the recovery that used up the current code, while deviceID
// finished it and may ask for the link again. The notices tell: any later event
// but one that is not about the recovery or a wrong code (a restore, for example) ends it, and a new code does too.
func (s *recoveryState) repeatable(deviceID string, now time.Time) *RecoveryRequest {
	if s.Pending != nil || s.Code.ConsumedAt == nil || !now.Before(s.Code.ConsumedAt.Add(RecoveryPasskeyLinkLifetime)) {
		return nil
	}
	links := 0
	var completed RecoveryNotice
	for _, notice := range slices.Backward(s.Notices) {
		if notice.Kind == RecoveryNoticeCodeRejected || notice.Kind == RecoveryNoticePublicCertificateRenewalFailing ||
			notice.Kind == RecoveryNoticeAppLoginShown || notice.Kind == RecoveryNoticeFirstAccountLink || notice.Kind == recoveryNoticeVaultAdminLoginShown {
			continue
		}
		if notice.CreatedAt.Before(*s.Code.ConsumedAt) {
			break
		}
		if notice.Kind != RecoveryNoticeCompleted || notice.Origin != "device:"+deviceID || notice.EligibleAt == nil {
			return nil
		}
		links, completed = links+1, notice
	}
	if links == 0 || links >= recoveryCompleteLimit {
		return nil
	}
	request := &RecoveryRequest{ID: completed.RequestID, Device: deviceID, Account: completed.Account, EligibleAt: *completed.EligibleAt}
	if completed.ExpiresAt != nil {
		request.ExpiresAt = *completed.ExpiresAt
	}
	return request
}

// endInactivePending ends a pending device recovery that expired or whose
// requesting device is no longer an active Owner registry entry (revoked or
// lapsed), so a revocation stops the recovery and frees the slot for the
// Owner's other devices. An unreadable registry ends it too.
func (s *recoveryState) endInactivePending(root string, now time.Time) {
	pending := s.Pending
	if pending == nil {
		return
	}
	if !now.Before(pending.ExpiresAt) {
		s.Pending = nil
		return
	}
	if recoveryDeviceActive(root, pending, now) {
		return
	}
	s.Pending = nil
	addRecoveryNotice(root, s, RecoveryNoticeCancelled, "revocation", pending, now)
}

// recoveryDeviceActive: the requesting device is an active registry entry of the
// account it recovers, or was removed without the person's passkey. An unreadable registry says no.
func recoveryDeviceActive(root string, request *RecoveryRequest, now time.Time) bool {
	registry, err := loadHomeDeviceRegistry(root)
	return err == nil && slices.ContainsFunc(registry.Devices, func(device HomeDevice) bool {
		return device.ID == request.Device && device.AccountSubject == request.Account && (device.Active(now) || device.mayStillRecover(now))
	})
}

// deviceCodeMatches is codeMatches for the device path: at most five wrong
// codes per hour and device reach the verifier, so a lost device never keeps
// the Owner's other one out, and every wrong code notifies the Owner devices.
// That notice is the count.
func (s *recoveryState) deviceCodeMatches(root, code, origin string, now time.Time, matches func(string) bool) bool {
	failures := 0
	for _, notice := range s.Notices {
		if notice.Kind == RecoveryNoticeCodeRejected && notice.Origin == origin &&
			!notice.CreatedAt.Before(s.Code.IssuedAt) && now.Sub(notice.CreatedAt) < recoveryDeviceFailureWindow {
			failures++
		}
	}
	if failures >= recoveryDeviceFailureLimit {
		return false
	}
	if matches(code) {
		return true
	}
	addRecoveryNotice(root, s, RecoveryNoticeCodeRejected, origin, s.Pending, now)
	return false
}

// verifyRecoveryDeviceProof admits a fresh, unused DPoP proof for exactly
// this route, signed by the key of an active registry entry of the Owner's
// account. Keys that are not such entries are refused before replay state.
func verifyRecoveryDeviceProof(root string, request RecoveryDeviceRequest, method, path string, now time.Time) (HomeDevice, string, error) {
	deny := func() (HomeDevice, string, error) { return HomeDevice{}, "", ErrRecoveryDenied }
	proof, err := parseHomeDeviceProof(request.Proof, now)
	if err != nil || request.Method != method || proof.Method != method || !homeIdentityOriginAdmitted(root, proof.Target, path) {
		return deny()
	}
	if path == RecoveryCompletePath && proof.ID != RecoveryLinkProofID(request.LinkKey) {
		return deny()
	}
	verifier, err := HomeVerifierFor(root)
	if err != nil || !verifier.afterStart(proof.IssuedAt) {
		return deny()
	}
	subject, err := recoveryOwnerSubject(root)
	if err != nil {
		return deny()
	}
	// The Owner-device pin is the signer's own (home_owner_device_pin.go); the
	// core-writable registry can only take a pinned device away.
	pin, pinned := ownerDevicePinFor(root, proof.Thumbprint, subject, now)
	if !pinned {
		return deny()
	}
	verifier.mu.Lock()
	fresh := verifier.rememberLocked(proof.Thumbprint, proof.ID, proof.IssuedAt.Add(homeProofReplayRetention), now)
	verifier.mu.Unlock()
	if !fresh {
		return deny()
	}
	return HomeDevice{ID: pin.ID, AccountSubject: pin.Account, PublicKey: pin.PublicKey}, subject, nil
}

// recoveryOwnerSubject is the Pocket ID subject bound to the local Owner: the
// signed owner runtime binding where it exists, the Owner custody projection
// before the first Apply bound it (the Authority's public record carries it).
func recoveryOwnerSubject(root string) (string, error) {
	authority, err := homeAuthority(root)
	if err != nil {
		return "", err
	}
	if authority.OwnerPocketIDSubject == "" {
		return "", ErrRecoveryDenied
	}
	return authority.OwnerPocketIDSubject, nil
}
