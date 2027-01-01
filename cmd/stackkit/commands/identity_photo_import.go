package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

const (
	photoImportAnswerSchema = "kombify.photo-import-key.v1"
	photoImportLock         = ".stackkit/custody/home-verifier/photo-import"

	photoImportNotAllowed     appAccessRefusal = "import_not_allowed"
	photoImportEnded          appAccessRefusal = "import_ended"
	photoImportPaused         appAccessRefusal = "import_paused"
	photoImportOwnerSignedOut appAccessRefusal = "owner_not_signed_in"
	photoImportKeyChanged     appAccessRefusal = "key_rights_changed"
	photoImportKeyLeft        appAccessRefusal = "key_not_removed"
	photoImportReplaced       appAccessRefusal = "import_replaced"
	photoImportKeysOpen       appAccessRefusal = "too_many_open_keys"
	// photoImportStuckChanged: the owner confirmed other keys than those stuck now.
	photoImportStuckChanged appAccessRefusal = "open_keys_changed"

	// photoImportKeyUnanswered is a making Immich never answered. Its key is
	// looked for until it was found or Photos went with its data.
	photoImportKeyUnanswered = "key_making_unanswered"

	// photoImportAllowed is the outcome of a start or resume that took effect.
	photoImportAllowed = "allowed"
	// photoImportCleared is the outcome of a confirmation that took effect.
	photoImportCleared = "cleared"
)

type photoImportAnswer struct {
	SchemaVersion string     `json:"schemaVersion"`
	Action        string     `json:"action"`
	RequestID     string     `json:"requestId,omitempty"`
	AllowedUntil  *time.Time `json:"allowedUntil,omitempty"`
	Origin        string     `json:"origin,omitempty"`
	Credential    string     `json:"credential,omitempty"`
	// OpenKeys counts the makings Immich never answered.
	OpenKeys int `json:"openKeys,omitempty"`
	// Stuck is what only the owner can still settle, with action clear.
	Stuck   *identity.PhotoImportStuck `json:"stuck,omitempty"`
	Refusal appAccessRefusal           `json:"refusal,omitempty"`
}

// runIdentityPhotoImport serves the paired host around one photo import.
//
// allow spends the owner's signed start and notes the import with its end, or
// lets the noted import go on after a resume; it makes no key. key hands out the
// import's own key, just before the photos go into Immich and again after a
// restart. pause deletes the key and waits for the owner's resume. remove ends
// the import and deletes the key. Both need neither a receipt nor the link, and
// name what only the owner can still settle. One that names an import which is
// not noted changes nothing and asks Immich nothing: the page looks that way.
// settle is the regular look for what is left. clear takes the owner's signed
// word that exactly those keys are gone from Immich.
//
// Everything travels on private pipes: nothing is an argument or a file.
func runIdentityPhotoImport(cmd *cobra.Command, _ []string) error {
	if !answersOnPrivatePipe(cmd) {
		return errors.New("a photo import is answered on a private pipe only")
	}
	// The answer is one JSON document on that pipe: no line for people before it.
	previous := machineOutputCommandActive
	machineOutputCommandActive = true
	defer func() { machineOutputCommandActive = previous }()
	var request struct {
		Action    string                       `json:"action"`
		ServerID  string                       `json:"serverId,omitempty"`
		RequestID string                       `json:"requestId,omitempty"`
		Start     *identity.PhotoImportRequest `json:"start,omitempty"`
	}
	answer := photoImportAnswer{SchemaVersion: photoImportAnswerSchema}
	reply := func(err error) error {
		if err == nil {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(answer)
		}
		reason := photoImportRefusal(err)
		_ = json.NewEncoder(cmd.OutOrStdout()).Encode(photoImportAnswer{SchemaVersion: photoImportAnswerSchema, Action: request.Action, RequestID: answer.RequestID, Stuck: answer.Stuck, Refusal: reason})
		return reason
	}
	decoder := json.NewDecoder(io.LimitReader(cmd.InOrStdin(), 64<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		return reply(appAccessRequestInvalid)
	}
	answer.Action = request.Action
	// This command never uses the certificate authority's key.
	localevidence.TrustSignedStepCAKeyFit()
	root := getWorkDir()
	ctx, cancel := context.WithTimeout(cmd.Context(), 40*time.Second)
	defer cancel()
	switch {
	case request.Action == "allow" && request.Start != nil && request.RequestID == "" && request.ServerID == "":
		note, err := allowPhotoImport(ctx, root, *request.Start)
		if err != nil {
			return reply(err)
		}
		answer.RequestID, answer.AllowedUntil = note.RequestID, &note.AllowedUntil
	case request.Action == "key" && request.Start == nil && request.RequestID != "" && request.ServerID != "":
		answer.RequestID = request.RequestID
		var err error
		if answer.Origin, answer.Credential, err = photoImportKey(ctx, root, request.ServerID, request.RequestID); err != nil {
			return reply(err)
		}
	case (request.Action == "remove" || request.Action == "pause" && request.RequestID != "") && request.Start == nil && request.ServerID == "":
		answer.RequestID = request.RequestID
		ended := endPhotoImport(ctx, root, request.RequestID, photoImportEnding(request.Action), reachAppliedPhotos(root))
		answer.leftOpen(root)
		if ended != nil {
			return reply(ended)
		}
	case request.Action == string(photoImportSettle) && request.Start == nil && request.RequestID == "" && request.ServerID == "":
		// Only the paired host's timer asks this, also where the home's own one is off.
		look, stop := context.WithTimeout(ctx, 8*time.Second)
		settlePhotoImportRegularly(look, root, time.Now())
		stop()
		answer.leftOpen(root)
		if note, noted, err := identity.LoadPhotoImport(root); err != nil || noted && note.Damaged {
			return reply(photoImportKeyLeft)
		}
	case request.Action == "clear" && request.Start != nil && request.RequestID == "" && request.ServerID == "":
		answer.RequestID = request.Start.RequestID
		err := clearStuckPhotoImport(ctx, root, *request.Start)
		// Only read: younger keys in Immich stay with the regular look.
		answer.leftOpen(root)
		if err != nil {
			return reply(err)
		}
	default:
		return reply(appAccessRequestInvalid)
	}
	return reply(nil)
}

// leftOpen says from the note alone how many keys still have to go, and which of
// them only the owner can settle.
func (a *photoImportAnswer) leftOpen(root string) {
	if note, noted, err := identity.LoadPhotoImport(root); err == nil && noted {
		a.OpenKeys = len(note.Keys.Open)
		if stuck, is := note.Stuck(time.Now()); is {
			a.Stuck = &stuck
		}
	}
}

func photoImportRefusal(err error) appAccessRefusal {
	var reason appAccessRefusal
	switch {
	case errors.As(err, &reason):
		return reason
	case errors.Is(err, appsetup.ErrImmichOwnerNotSignedIn):
		return photoImportOwnerSignedOut
	case errors.Is(err, appsetup.ErrPhotoImportKeyChanged):
		return photoImportKeyChanged
	case errors.Is(err, appsetup.ErrPhotoImportKeyUnconfirmed):
		return photoImportKeyLeft
	case errors.Is(err, appsetup.ErrPhotoImportKeysOpen):
		return photoImportKeysOpen
	case errors.Is(err, appsetup.ErrNodeAppNotReady):
		return appAccessNotReady
	}
	return appAccessNotChecked
}

// reachPhotos runs use against this home's running Photos.
type reachPhotos func(ctx context.Context, use func(appliedApp) error) error

func reachAppliedPhotos(root string) reachPhotos {
	return func(ctx context.Context, use func(appliedApp) error) error {
		return withAppliedApp(ctx, root, func(appliedHome) bool { return true }, "photos", "immich", use)
	}
}

// lockPhotoImport waits no longer than ctx: the wait and the work that follows
// share one limit.
func lockPhotoImport(ctx context.Context, root string) (func(), error) {
	for {
		release, err := localevidence.AcquireCustodyLock(root, photoImportLock, 1)
		var busy *confinedfs.OutputLockBusyError
		if !errors.As(err, &busy) {
			return release, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// allowPhotoImport notes the import the owner has just started, or lets the
// noted one go on. A start ends an earlier import and removes its key, but only
// once this request was found new, right for the applied Photos and spent: an
// older request that arrives again ends nothing and gets its old answer. A
// resume changes neither the import nor its end.
func allowPhotoImport(ctx context.Context, root string, request identity.PhotoImportRequest) (identity.PhotoImport, error) {
	none := identity.PhotoImport{}
	ask, err := identity.VerifyPhotoImportRequest(root, request)
	if err != nil || ask.Clears != "" {
		return none, photoImportNotAllowed
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	release, err := lockPhotoImport(ctx, root)
	if err != nil {
		return none, appAccessNotChecked
	}
	defer release()
	earlier, noted, err := identity.TakePhotoImport(root)
	if err != nil {
		return none, appAccessNotChecked
	}
	if noted && !earlier.Damaged && earlier.Receipt == ask.RequestID {
		// The answer to this very request got lost.
		return earlier, photoImportState(root, earlier)
	}
	if outcome, spent, err := ask.Outcome(root); err != nil || spent {
		return repeatedPhotoImport(root, ask, outcome, err, earlier, noted)
	}
	if !ask.Current(root, time.Now()) {
		return none, photoImportNotAllowed
	}
	note := ask.Start(time.Now())
	switch {
	case ask.Resumes == "" && noted && earlier.Damaged:
		return none, photoImportKeyLeft
	case ask.Resumes != "" && (!noted || earlier.RequestID != ask.Resumes):
		return none, photoImportNotAllowed
	case ask.Resumes != "" && !earlier.Current(root, time.Now()):
		return none, photoImportEnded
	case ask.Resumes != "":
		note = earlier
		note.Receipt, note.Paused = ask.RequestID, false
	}
	err = withAppliedApp(ctx, root, func(current appliedHome) bool {
		return current.retained.apply.ResultHash == ask.ApplyResultHash && current.account() == ask.Account
	}, "photos", "immich", func(app appliedApp) error {
		access, err := app.photoImportAccess(ask.Account)
		if err != nil {
			return err
		}
		account, err := appsetup.PhotoImportAccount(ctx, access)
		switch {
		case err != nil:
			return photoImportRefusal(err)
		case ask.Resumes == "":
			note.Keys.Current = appsetup.PhotoImportKey{Installation: app.deployment.InstanceRef, Account: account}
		case account != note.Keys.Current.Account || app.deployment.InstanceRef != note.Keys.Current.Installation:
			// The import began in another Photos.
			return photoImportEnded
		}
		// No Apply and no removal of Photos runs beside the change.
		return app.whileUnchanged(func() error {
			// Spent before anything changes: a break costs a new start, never a
			// second effect.
			if !ask.Spend(root, time.Now()) {
				return photoImportNotAllowed
			}
			err := notePhotoImport(ctx, root, &note, earlier, noted && ask.Resumes == "", app)
			outcome := photoImportAllowed
			if err != nil {
				outcome = string(photoImportRefusal(err))
			}
			_ = ask.Settle(root, outcome)
			return err
		})
	})
	if err != nil {
		return none, photoImportRefusal(err)
	}
	return note, nil
}

// clearStuckPhotoImport takes the owner's word that the stuck keys they were
// shown are gone from Immich, and strikes exactly those off the note. Only the
// owner's own signed request does that, once. It asks Immich nothing, deletes
// nothing there and leaves an import that goes on alone.
func clearStuckPhotoImport(ctx context.Context, root string, request identity.PhotoImportRequest) error {
	ask, err := identity.VerifyPhotoImportRequest(root, request)
	if err != nil || ask.Clears == "" {
		return photoImportNotAllowed
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	release, err := lockPhotoImport(ctx, root)
	if err != nil {
		return appAccessNotChecked
	}
	defer release()
	switch outcome, spent, err := ask.Outcome(root); {
	case err != nil:
		return appAccessNotChecked
	case outcome == photoImportCleared:
		return nil // The answer to this very request got lost.
	case spent:
		return photoImportNotAllowed
	}
	now := time.Now()
	home, err := inspectAppliedHome(ctx, root)
	switch {
	case !ask.Current(root, now):
		return photoImportNotAllowed
	case err != nil:
		return photoImportRefusal(err)
	case home.retained.apply.ResultHash != ask.ApplyResultHash || home.account() != ask.Account:
		return photoImportNotAllowed
	}
	note, noted, err := identity.TakePhotoImport(root)
	if err != nil {
		return appAccessNotChecked
	}
	stuck, is := note.Stuck(now)
	if !noted || !is || stuck.Ref != ask.Clears {
		return photoImportStuckChanged
	}
	if !ask.Spend(root, now) {
		return photoImportNotAllowed
	}
	if note.Damaged && appsetup.DropPhotoImportKey(root) != nil || note.Confirm(root, stuck, ask.RequestID, now) != nil {
		return appAccessNotChecked
	}
	_ = ask.Settle(root, photoImportCleared)
	return nil
}

// notePhotoImport notes the import that begins or goes on, after ending the one
// it takes the place of. Keys that may still appear move along.
func notePhotoImport(ctx context.Context, root string, note *identity.PhotoImport, earlier identity.PhotoImport, replaces bool, app appliedApp) error {
	if replaces {
		if err := finishPhotoImport(ctx, root, &earlier, func(_ context.Context, use func(appliedApp) error) error { return use(app) }); err != nil {
			return err
		}
		note.Keys.Open = earlier.Keys.Open
	}
	if err := note.Keys.Room(); err != nil {
		return photoImportRefusal(err)
	}
	if identity.SavePhotoImport(root, *note) != nil {
		return appAccessNotChecked
	}
	return nil
}

// repeatedPhotoImport answers a request that was already spent as it was
// answered then. It changes nothing.
func repeatedPhotoImport(root string, ask identity.PhotoImportAsk, outcome string, err error, current identity.PhotoImport, noted bool) (identity.PhotoImport, error) {
	none, asked := identity.PhotoImport{}, ask.Resumes
	if asked == "" {
		asked = ask.RequestID
	}
	switch {
	case err != nil:
		return none, appAccessNotChecked
	case outcome == "":
		return none, photoImportNotAllowed
	case outcome != photoImportAllowed:
		return none, appAccessRefusal(outcome)
	case noted && !current.Damaged && current.RequestID == asked:
		return current, photoImportState(root, current)
	case noted && !current.Damaged:
		return none, photoImportReplaced
	}
	return none, photoImportEnded
}

// photoImportState is why the noted import may have no key now, or nil.
func photoImportState(root string, note identity.PhotoImport) error {
	switch {
	case !note.Current(root, time.Now()):
		return photoImportEnded
	case note.Paused:
		return photoImportPaused
	}
	return nil
}

func photoImportKey(ctx context.Context, root, serverID, requestID string) (origin, credential string, err error) {
	release, err := lockPhotoImport(ctx, root)
	if err != nil {
		return "", "", appAccessNotChecked
	}
	defer release()
	note, noted, err := identity.TakePhotoImport(root)
	switch {
	case err != nil:
		return "", "", appAccessNotChecked
	case !noted || note.RequestID != requestID || note.ServerID != serverID:
		return "", "", photoImportNotAllowed
	}
	if err := photoImportState(root, note); err != nil {
		return "", "", err
	}
	err = withAppliedApp(ctx, root, func(current appliedHome) bool {
		return current.account() == note.Account
	}, "photos", "immich", func(app appliedApp) error {
		request, err := app.photoImportAccess(note.Account)
		if err != nil {
			return err
		}
		if app.deployment.InstanceRef != note.Keys.Current.Installation {
			return photoImportEnded
		}
		origin = app.Origin
		credential, err = appsetup.EnsurePhotoImportKey(ctx, request, note.Keys, keepPhotoImportKeys(root, &note))
		if err != nil {
			return photoImportRefusal(err)
		}
		return nil
	})
	// A key somebody changed is not replaced, and one the link's removal
	// overtook is not handed out. Both end the import here.
	if err == nil && !note.Allowed(root, time.Now()) {
		err = photoImportEnded
	}
	if errors.Is(err, photoImportKeyChanged) || errors.Is(err, photoImportEnded) {
		_ = finishPhotoImport(ctx, root, &note, reachAppliedPhotos(root))
	}
	if err != nil {
		return "", "", err
	}
	return origin, credential, nil
}

// keepPhotoImportKeys notes the import's keys before the next step relies on
// them. The caller holds the import's lock.
func keepPhotoImportKeys(root string, note *identity.PhotoImport) func(appsetup.PhotoImportKeys) error {
	return func(keys appsetup.PhotoImportKeys) error {
		note.Keys = keys
		return identity.SavePhotoImport(root, *note)
	}
}

func (a appliedApp) photoImportAccess(subject string) (appsetup.NodeAppAccessRequest, error) {
	owner, err := a.owner()
	return appsetup.NodeAppAccessRequest{
		Workspace: a.workspace, Client: a.Client, Origin: a.Origin, Owner: owner,
		OwnerSubject: subject, WhileUnchanged: a.whileUnchanged,
	}, err
}

type photoImportEnding string

const (
	// photoImportRemove ends the import.
	photoImportRemove photoImportEnding = "remove"
	// photoImportPause deletes the key and keeps the import and its end.
	photoImportPause photoImportEnding = "pause"
	// photoImportSettle only finishes what an end or a pause left open.
	photoImportSettle photoImportEnding = "settle"
)

// endPhotoImport ends or pauses the noted import and deletes its key in Immich.
// Without a note there is nothing of ours to delete. A request number that is
// not the noted one belongs to an import that is over. The note is read under
// the lock: another import may have begun while this call waited.
func endPhotoImport(ctx context.Context, root, requestID string, ending photoImportEnding, reach reachPhotos) error {
	release, err := lockPhotoImport(ctx, root)
	if err != nil {
		return photoImportKeyLeft
	}
	defer release()
	note, noted, err := identity.TakePhotoImport(root)
	switch {
	case err != nil:
		return photoImportKeyLeft
	case !noted || requestID != "" && !note.Damaged && note.RequestID != requestID:
		return nil
	case ending == photoImportRemove || !note.Current(root, time.Now()):
		return finishPhotoImport(ctx, root, &note, reach)
	case ending == photoImportSettle && !note.Paused:
		// The import goes on with its key. A making nobody answered gave it none
		// and is looked for like the earlier ones.
		if note.Keys.Unanswered() {
			note.Keys.Retire()
			if identity.SavePhotoImport(root, note) != nil {
				return photoImportKeyLeft
			}
		}
		return removeOpenPhotoImportKeys(ctx, root, &note, reach)
	}
	note.Paused = true
	return clearPhotoImportKey(ctx, root, &note, reach)
}

// finishPhotoImport ends the import for good. The note goes when Immich confirmed
// that every key is gone; until then every later call, Apply and Verify finds it.
// A making Immich never answered keeps the note but fails nothing. The caller
// holds the import's lock.
func finishPhotoImport(ctx context.Context, root string, note *identity.PhotoImport, reach reachPhotos) error {
	note.Ended = true
	if err := clearPhotoImportKey(ctx, root, note, reach); err != nil {
		return err
	}
	if len(note.Keys.Open) == 0 && identity.DropPhotoImport(root) != nil {
		return photoImportKeyLeft
	}
	return nil
}

// clearPhotoImportKey notes that no key may be handed out from here on and that
// the present one has to go, and drops the secret, which also works while Photos
// does not answer. Then it deletes the key in Immich.
func clearPhotoImportKey(ctx context.Context, root string, note *identity.PhotoImport, reach reachPhotos) error {
	if note.Damaged {
		_ = appsetup.DropPhotoImportKey(root)
		return photoImportKeyLeft
	}
	note.Keys.Retire()
	if identity.SavePhotoImport(root, *note) != nil || appsetup.DropPhotoImportKey(root) != nil {
		return photoImportKeyLeft
	}
	return removeOpenPhotoImportKeys(ctx, root, note, reach)
}

// removeOpenPhotoImportKeys looks in Photos for every key that has to go. It
// succeeds once Photos was asked and lists none that is known to have been made.
func removeOpenPhotoImportKeys(ctx context.Context, root string, note *identity.PhotoImport, reach reachPhotos) error {
	if len(note.Keys.Open) == 0 {
		return nil
	}
	// What Immich confirmed counts, also when the installation changes right
	// after it.
	gone := false
	_ = reach(ctx, func(app appliedApp) error {
		request, err := app.photoImportAccess("")
		if err == nil {
			err = appsetup.RemovePhotoImportKeys(ctx, request, app.deployment.InstanceRef, note.Keys, keepPhotoImportKeys(root, note))
		}
		gone = err == nil
		return err
	})
	if !gone {
		return photoImportKeyLeft
	}
	return nil
}

// settlePhotoImport removes the key an ended or paused import left behind: after
// an Apply, also one that installs Photos again over kept data, on the home's
// regular look, when the link is removed and, with force, before Photos itself goes. It never
// fails its caller and never takes much longer than limit: what it cannot
// finish stays noted.
func settlePhotoImport(ctx context.Context, root string, force bool, limit time.Duration) {
	settlePhotoImportWith(ctx, root, force, limit, reachAppliedPhotos(root))
}

func settlePhotoImportWith(ctx context.Context, root string, force bool, limit time.Duration, reach reachPhotos) {
	if _, noted, err := identity.LoadPhotoImport(root); err == nil && !noted || !force && !photoImportDue(root, time.Now()) {
		return
	}
	ending := photoImportSettle
	if force {
		ending = photoImportRemove
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if endPhotoImport(ctx, root, "", ending, reach) != nil {
		printWarning("The key of an ended photo import could not be removed from Photos yet. It is tried again.")
	}
}

const (
	photoImportLookedFile = "photo-import-looked"
	photoImportLookAgain  = 10 * time.Minute
)

// settlePhotoImportRegularly is the home's own regular look, from the timer that
// also watches the network: it needs neither the paired host nor a pairing. A key
// Immich lists only later, or could not delete while it was off, is found here.
// It does nothing while no clean-up is due, and otherwise asks Photos every ten
// minutes, because each look signs the owner in once.
func settlePhotoImportRegularly(ctx context.Context, root string, now time.Time) {
	settlePhotoImportRegularlyWith(ctx, root, now, reachAppliedPhotos(root))
}

func settlePhotoImportRegularlyWith(ctx context.Context, root string, now time.Time, reach reachPhotos) {
	if !photoImportDue(root, now) {
		return
	}
	looked := filepath.Join(root, ".stackkit", photoImportLookedFile)
	if info, err := os.Stat(looked); err == nil {
		// A time in the future comes from a wrong clock and holds nothing up.
		if since := now.Sub(info.ModTime()); since >= 0 && since < photoImportLookAgain {
			return
		}
	}
	if os.WriteFile(looked, nil, 0o600) != nil || os.Chtimes(looked, now, now) != nil {
		return
	}
	settlePhotoImportWith(ctx, root, false, 20*time.Second, reach)
}

// photoImportDue reports whether an ended, paused or running import has a key or
// a making left to clean up. A note that cannot be read counts as due.
func photoImportDue(root string, now time.Time) bool {
	note, noted, err := identity.LoadPhotoImport(root)
	switch {
	case err != nil:
		return true
	case !noted:
		return false
	}
	return !note.Current(root, now) || len(note.Keys.Open) != 0 || note.Keys.Unanswered() || note.Paused && note.Keys.Current.Mark != ""
}

// endPhotoImportsBeforeRemoval notes, before Photos stops, that the import is
// over. It needs no lock, so the note is right even when the clean-up is not.
// When it cannot be written, or nobody can tell whether it has to be, Photos keeps running unless its data goes as well.
func endPhotoImportsBeforeRemoval(root string, deletesData bool) error {
	if err := identity.EndPhotoImports(root); err != nil && !deletesData {
		return fmt.Errorf("Photos was not stopped: the end of its photo import could not be written to this workspace, and its key would have stayed: %w", err)
	}
	return nil
}

// endRemovedPhotoImport ends the import on the Photos an admitted removal is
// about to stop. The removal holds the lifecycle, so the application is taken
// from it instead of being looked up again.
func endRemovedPhotoImport(root string, plan generationartifact.VerifiedPlan, deletesData bool) func(context.Context, nativehost.SelectedPaaSWorkloadDeployment) error {
	return func(ctx context.Context, deployment nativehost.SelectedPaaSWorkloadDeployment) error {
		if err := endPhotoImportsBeforeRemoval(root, deletesData); err != nil {
			return err
		}
		for _, target := range plan.ApplyRequirements().RuntimeInstances {
			if target.InstanceRef == deployment.InstanceRef && target.WorkloadRef == deployment.WorkloadRef && target.RuntimeAdapter != nil {
				deployment.RuntimeAdapterCapabilities = slices.Clone(target.RuntimeAdapter.Capabilities)
			}
		}
		settlePhotoImportWith(ctx, root, true, 20*time.Second, func(ctx context.Context, use func(appliedApp) error) error {
			return nativehost.WithStandaloneComposeReadOnlyHTTP(ctx, root, deployment, func(client *http.Client, origin string) error {
				app := appliedApp{workspace: root, moduleRef: deployment.ModuleRef, deployment: deployment}
				app.Client, app.Origin = client, origin
				return use(app)
			})
		})
		return nil
	}
}

// forgetPhotoImport drops the note after Photos was removed with its data: every
// key went with them. While another call holds the lock, the mark says so.
func forgetPhotoImport(ctx context.Context, root string) {
	_, noted, err := identity.LoadPhotoImport(root)
	if err == nil && !noted {
		return
	}
	marked := identity.ForgetPhotoImports(root)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	release, err := lockPhotoImport(ctx, root)
	if err == nil {
		defer release()
		_ = appsetup.DropPhotoImportKey(root)
		err = identity.ClearPhotoImport(root)
	}
	if err != nil && marked != nil {
		printWarning("The note of the removed photo import could not be dropped. No new import starts until the photo data is removed again.")
	}
}

// photoImportLeftover names what an ended import may have left in Photos: a key
// Immich has not confirmed as gone, or a making it never answered. Without
// Photos on this server a key opens nothing.
func photoImportLeftover(ctx context.Context, root string) string {
	note, noted, err := identity.LoadPhotoImport(root)
	left := string(photoImportKeyLeft)
	switch {
	case err != nil || note.Damaged:
	case !noted:
		return ""
	case note.Keys.Known() || note.Keys.Current.ID != "" && !note.Allowed(root, time.Now()):
	case len(note.Keys.Open) != 0 || note.Keys.Unanswered():
		left = photoImportKeyUnanswered
	default:
		return ""
	}
	if home, homeErr := inspectAppliedHome(ctx, root); homeErr == nil {
		if plan, planErr := retainedResolvedPlanBytes(home.retained.apply); planErr == nil {
			workload, _, appErr := appliedAppWorkload(plan, "photos", "immich")
			if errors.Is(appErr, appAccessNotInstalled) || appErr == nil && errors.Is(home.requireInUse(workload), appAccessNotInstalled) {
				return ""
			}
		}
	}
	return left
}
