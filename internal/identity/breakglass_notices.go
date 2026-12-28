package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// ListRecoveryNotices returns the recovery notices, newest first. This is the
// record igti.6 delivers to every listed Owner device.
//
// The recovery state stays in the host's custody; its notices, which hold no
// secret, are projected into the verification custody
// (recoveryNoticesProjectionPath) after every write, so the core's Hub delivers
// them by Web Push and lists them to Owner devices without reading the state.
func ListRecoveryNotices(root string) ([]RecoveryNotice, error) {
	raw, err := readHomePrivate(root, recoveryNoticesProjectionPath, recoveryStateMaxBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return []RecoveryNotice{}, nil
	}
	if err != nil {
		return nil, err
	}
	var projection recoveryNoticeProjection
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&projection) != nil || decoder.Decode(new(any)) != io.EOF || projection.Schema != recoveryNoticesProjectionSchema {
		return nil, errors.New("identity: unreadable recovery notices")
	}
	notices := slices.Clone(projection.Notices)
	slices.Reverse(notices)
	return notices, nil
}

// deviceRecoveryPending reports whether deviceID started a recovery that no
// later notice ended. The Hub's process reads only the published notices.
func deviceRecoveryPending(root, deviceID string, now time.Time) (bool, error) {
	notices, err := ListRecoveryNotices(root)
	if err != nil {
		return false, err
	}
	ended := map[string]bool{}
	for _, notice := range notices { // newest first
		switch {
		case notice.Kind == RecoveryNoticeCodeRejected || notice.RequestID == "":
		case notice.Kind != RecoveryNoticeRequested:
			ended[notice.RequestID] = true
		case notice.Origin == "device:"+deviceID && !ended[notice.RequestID] && notice.ExpiresAt != nil && now.Before(*notice.ExpiresAt):
			return true, nil
		}
	}
	return false, nil
}

// SyncRecoveryNoticeProjection publishes the notices of the recovery state when
// the projection does not hold exactly them, and the public recovery key for
// joined servers (host only); without a state there is nothing to project.
func SyncRecoveryNoticeProjection(root string) error {
	if _, err := loadRecoveryState(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	release, err := localevidence.AcquireCustodyLock(root, recoveryStatePath, 201)
	if err != nil {
		return err
	}
	defer release()
	state, err := loadRecoveryState(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !recoveryNoticesPublished(root, state.Notices) {
		err = writeRecoveryNoticeProjection(root, state.Notices)
	}
	return errors.Join(err, publishRecoveryRecipient(root, state))
}

// recoveryNoticesPublished reports whether the projection holds exactly notices.
func recoveryNoticesPublished(root string, notices []RecoveryNotice) bool {
	want, err := encodeRecoveryNoticeProjection(notices)
	if err != nil {
		return false
	}
	published, err := readHomePrivate(root, recoveryNoticesProjectionPath, recoveryStateMaxBytes)
	return err == nil && bytes.Equal(published, want)
}

// keepRecoveryNoticesPublished repairs a projection that a committed recovery
// change could not write. The signer runs it beside its other duties.
func keepRecoveryNoticesPublished(ctx context.Context, root string) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for failing := false; ; {
		err := SyncRecoveryNoticeProjection(root)
		if err != nil && !failing {
			slog.Warn("recovery notices are not published to the Owner devices yet; retried every minute", "error", err)
		} else if err == nil && failing {
			slog.Info("recovery notices are published again")
		}
		failing = err != nil
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type recoveryNoticeProjection struct {
	Schema  string           `json:"schema"`
	Notices []RecoveryNotice `json:"notices"`
}

func encodeRecoveryNoticeProjection(notices []RecoveryNotice) ([]byte, error) {
	if notices == nil {
		notices = []RecoveryNotice{}
	}
	return json.Marshal(recoveryNoticeProjection{Schema: recoveryNoticesProjectionSchema, Notices: notices})
}

func writeRecoveryNoticeProjection(root string, notices []RecoveryNotice) error {
	raw, err := encodeRecoveryNoticeProjection(notices)
	if err != nil {
		return err
	}
	return writeHomePrivate(root, recoveryNoticesProjectionPath, raw, false)
}

// addRecoveryNotice records one event for every Owner device enrolled now.
func addRecoveryNotice(root string, state *recoveryState, kind, origin string, request *RecoveryRequest, now time.Time) {
	notice := RecoveryNotice{Kind: kind, Origin: origin, CreatedAt: now, Devices: []string{}}
	notice.ID, _ = randomRecoveryID()
	if subject, err := recoveryOwnerSubject(root); err == nil {
		notice.Account = subject
		notice.Devices = ownerDevicePinIDs(root, subject, now)
	}
	if request != nil {
		eligible, expiry := request.EligibleAt, request.ExpiresAt
		notice.RequestID = request.ID
		if !eligible.IsZero() {
			notice.EligibleAt = &eligible
		}
		if !expiry.IsZero() {
			notice.ExpiresAt = &expiry
		}
	}
	state.Notices = append(state.Notices, notice)
	// The notice of the pending recovery stays, however many wrong codes follow.
	for len(state.Notices) > recoveryNoticeLimit {
		oldest := slices.IndexFunc(state.Notices, func(notice RecoveryNotice) bool {
			return state.Pending == nil || notice.Kind != RecoveryNoticeRequested || notice.RequestID != state.Pending.ID
		})
		state.Notices = slices.Delete(state.Notices, oldest, oldest+1)
	}
}
