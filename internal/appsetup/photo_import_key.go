package appsetup

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// PhotoImportKeyName begins the name of a photo import's key in Immich, where
// the owner sees it. The mark of its making follows. The name alone never
// decides which key is removed.
const PhotoImportKeyName = "stackkits-kombify-photo-import-"

const (
	photoImportKeyRef = "secret://workloads/photos-kombify-connect/immich-import-key"
	// maxOpenPhotoImportKeys bounds the makings Immich never answered.
	maxOpenPhotoImportKeys = 20
	// photoImportKeyPatience is how long the home alone looks for a key that has
	// to go. After that the owner may say that it is gone.
	photoImportKeyPatience = 24 * time.Hour
)

// photoImportKeyEarliest is before any home made such a key. An earlier time
// comes from a clock that was not set.
var photoImportKeyEarliest = time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)

var (
	// ErrImmichOwnerNotSignedIn reports an Immich owner that no Homelab account has
	// signed in as yet, or another one than the linked owner.
	ErrImmichOwnerNotSignedIn = errors.New("the Photos owner is not the linked owner's Homelab account")
	// ErrPhotoImportKeyChanged reports a key with other rights than the import
	// needs. It has to go and is not replaced.
	ErrPhotoImportKeyChanged = errors.New("the photo import's key has other rights than the import needs")
	// ErrPhotoImportKeyUnconfirmed reports a key that may still be in Immich.
	ErrPhotoImportKeyUnconfirmed = errors.New("Immich has not confirmed that the photo import's key is gone")
	// ErrPhotoImportKeysOpen reports that Immich left too many makings unanswered.
	ErrPhotoImportKeysOpen = errors.New("too many photo import keys may still appear in Immich")
)

// PhotoImportKey says which key in Immich belongs to an import. It is noted from
// before the key is asked for until it is gone, and holds no secret.
type PhotoImportKey struct {
	// Installation is the applied Photos and Account the Immich account the key
	// is made in.
	Installation string `json:"installation"`
	Account      string `json:"account"`
	// Mark is random, unique to one making and part of the key's name. Empty
	// means that no key was asked for.
	Mark string `json:"mark,omitempty"`
	// ID is Immich's number of the key, once it is known.
	ID string `json:"id,omitempty"`
	// Since is when the key had to go. Lost says that Photos runs with another
	// database than the one the key was made in, so nothing here can find it.
	Since time.Time `json:"since,omitzero"`
	Lost  bool      `json:"lost,omitempty"`
}

// Stuck reports whether only the owner can still say that this key is gone.
// Without a believable time it is not overdue: Date sets one first.
func (k PhotoImportKey) Stuck(now time.Time) bool {
	return k.Lost || k.dated(now) && now.Sub(k.Since) > photoImportKeyPatience
}

// dated reports whether Since can be true: set, and not further ahead than a
// clock set back a little explains.
func (k PhotoImportKey) dated(now time.Time) bool {
	return !k.Since.Before(photoImportKeyEarliest) && k.Since.Sub(now) <= photoImportKeyPatience
}

// PhotoImportKeys are the key an import may use and those that have to go.
type PhotoImportKeys struct {
	Current PhotoImportKey `json:"current"`
	// Open are the keys Immich has not confirmed as gone. One without a number is
	// a making Immich never answered. It may still finish at any time, so no list
	// without it settles it: it stays until it was found and deleted, or Photos
	// went with its data.
	Open []PhotoImportKey `json:"open,omitempty"`
}

// Date lets the patience with an open key without a believable time begin now,
// when it was first seen so. It reports whether anything changed.
func (k *PhotoImportKeys) Date(now time.Time) bool {
	if now.Before(photoImportKeyEarliest) || !slices.ContainsFunc(k.Open, func(key PhotoImportKey) bool { return !key.dated(now) }) {
		return false
	}
	k.Open = slices.Clone(k.Open)
	for i, key := range k.Open {
		if !key.dated(now) {
			k.Open[i].Since = now.UTC().Truncate(time.Second)
		}
	}
	return true
}

// Retire moves the current key to those that have to go.
func (k *PhotoImportKeys) Retire() {
	if k.Current.Mark != "" {
		k.Current.Since = time.Now().UTC().Truncate(time.Second)
		k.Open = append(slices.Clone(k.Open), k.Current)
		k.Current.Since = time.Time{}
		k.Current.Mark, k.Current.ID = "", ""
	}
}

// Unanswered reports whether Immich never answered the making of the current key.
// Only the holder of the import's lock can tell it from one still going on.
func (k PhotoImportKeys) Unanswered() bool { return k.Current.Mark != "" && k.Current.ID == "" }

// Known reports whether a key that has to go is known to have been made.
func (k PhotoImportKeys) Known() bool {
	return slices.ContainsFunc(k.Open, func(key PhotoImportKey) bool { return key.ID != "" })
}

// Room refuses another making while too many may still appear.
func (k PhotoImportKeys) Room() error {
	if len(k.Open) >= maxOpenPhotoImportKeys {
		return ErrPhotoImportKeysOpen
	}
	return nil
}

// photoImportPermissions is what immich-go needs to import a Google Takeout, and
// nothing else. It cannot delete: a smaller copy that is already there stays
// beside the imported one.
func photoImportPermissions() []string {
	return []string{
		"album.create", "album.read", "albumAsset.create",
		"asset.copy", "asset.read", "asset.statistics", "asset.update", "asset.upload",
		"server.about", "tag.asset", "tag.create", "user.read",
	}
}

type photoImportCredential struct {
	Mark   string `json:"mark"`
	Secret string `json:"secret"`
}

// immichOwnerSession is one signed-in call of the Immich owner. It never leaves
// this process and is signed out before anything it did counts.
type immichOwnerSession struct {
	client                 *http.Client
	origin, token, account string
}

func withImmichOwner(ctx context.Context, client *http.Client, origin string, owner NodeAppOwner, subject string, use func(immichOwnerSession) error) (err error) {
	bounded := *client
	bounded.Jar = nil
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var login struct {
		AccessToken string `json:"accessToken"`
		UserID      string `json:"userId"`
	}
	if requestErr := ImmichRequest(ctx, &bounded, origin, http.MethodPost, "/api/auth/login",
		map[string]string{"email": owner.Email, "password": owner.Password}, "", &login); requestErr != nil || strings.TrimSpace(login.AccessToken) == "" {
		return immichFailure("sign in as the owner", requestErr)
	}
	defer func() {
		if LogoutImmichSession(context.WithoutCancel(ctx), &bounded, origin, login.AccessToken) != nil && err == nil {
			err = errors.New("Immich did not end the owner's session")
		}
	}()
	session := immichOwnerSession{client: &bounded, origin: origin, token: login.AccessToken, account: login.UserID}
	if subject != "" {
		var user struct {
			ID      string `json:"id"`
			OAuthID string `json:"oauthId"`
		}
		if requestErr := session.call(ctx, http.MethodGet, "/api/users/me", nil, &user); requestErr != nil {
			return immichFailure("read the owner", requestErr)
		}
		if user.ID == "" || user.ID != login.UserID || user.OAuthID != subject {
			return ErrImmichOwnerNotSignedIn
		}
	}
	return use(session)
}

func (s immichOwnerSession) call(ctx context.Context, method, path string, payload, out any) error {
	return ImmichRequest(ctx, s.client, s.origin, method, path, payload, s.token, out)
}

// removeImportKeys looks for every open key of this installation and account,
// deletes what it finds by its number, and strikes it off once Immich no longer
// lists it. The mark finds the number when the answer to the making was lost. No
// other key is ever touched. It succeeds when no key known to Immich is left.
func (s immichOwnerSession) removeImportKeys(ctx context.Context, installation string, keys *PhotoImportKeys, keep func(PhotoImportKeys) error) error {
	ours := func(key PhotoImportKey) bool {
		return s.account != "" && key.Account == s.account && key.Installation == installation
	}
	marked := false
	open := slices.Clone(keys.Open)
	for i, key := range open {
		if s.account != "" {
			open[i].Lost = !ours(key)
		}
		marked = marked || open[i].Lost != key.Lost
	}
	if marked {
		keys.Open = open
		if err := keep(*keys); err != nil {
			return err
		}
	}
	for attempt := 0; attempt < 4 && slices.ContainsFunc(keys.Open, ours); attempt++ {
		var listed []immichNamedKey
		if err := s.call(ctx, http.MethodGet, "/api/api-keys", nil, &listed); err != nil {
			return immichFailure("list the keys", err)
		}
		if listed == nil {
			return ErrPhotoImportKeyUnconfirmed
		}
		var open []PhotoImportKey
		var remove []string
		changed := false
		for _, key := range keys.Open {
			switch {
			case !ours(key):
			case key.ID == "":
				if key.ID = markedKeyID(listed, key.Mark); key.ID != "" {
					remove, changed = append(remove, key.ID), true
				}
			case slices.ContainsFunc(listed, func(candidate immichNamedKey) bool { return candidate.ID == key.ID }):
				remove = append(remove, key.ID)
			default:
				changed = true
				continue
			}
			open = append(open, key)
		}
		if changed {
			keys.Open = open
			if err := keep(*keys); err != nil {
				return err
			}
		}
		if len(remove) == 0 {
			break
		}
		for _, id := range remove {
			// The next list decides, also when this answer is lost.
			_ = s.call(ctx, http.MethodDelete, "/api/api-keys/"+id, nil, nil)
		}
	}
	if keys.Known() {
		return ErrPhotoImportKeyUnconfirmed
	}
	return nil
}

// markedKeyID is the number of the one key with this mark. Two of that name are
// not told apart, so neither is touched.
func markedKeyID(listed []immichNamedKey, mark string) (id string) {
	for _, candidate := range listed {
		if candidate.Name != PhotoImportKeyName+mark {
			continue
		}
		if id != "" || !immichKeyResourceID.MatchString(candidate.ID) {
			return ""
		}
		id = candidate.ID
	}
	return id
}

// PhotoImportAccount returns the Immich account an import's key will be made in,
// after checking that it is the linked owner's Homelab account.
func PhotoImportAccount(ctx context.Context, request NodeAppAccessRequest) (account string, err error) {
	err = withImmichOwner(ctx, request.Client, request.Origin, request.Owner, request.OwnerSubject, func(session immichOwnerSession) error {
		account = session.account
		return nil
	})
	if err != nil {
		return "", err
	}
	return account, nil
}

// RemovePhotoImportKeys looks for every open key of the installation and deletes
// what it finds. It succeeds when Immich answered and lists none it is known to
// have made. Without an open key there is nothing to ask. keep notes every step.
func RemovePhotoImportKeys(ctx context.Context, request NodeAppAccessRequest, installation string, keys PhotoImportKeys, keep func(PhotoImportKeys) error) error {
	if len(keys.Open) == 0 {
		return nil
	}
	return withImmichOwner(ctx, request.Client, request.Origin, request.Owner, "", func(session immichOwnerSession) error {
		return session.removeImportKeys(ctx, installation, &keys, keep)
	})
}

// DropPhotoImportKey removes the secret from this node's custody. What Immich may
// still list then has no holder.
func DropPhotoImportKey(workspace string) error {
	if err := localevidence.RemoveLocalIssuedSecret(workspace, photoImportKeyRef); err != nil {
		return fmt.Errorf("remove the photo import's key: %w", err)
	}
	return nil
}

// EnsurePhotoImportKey returns the secret of the allowed import's key. It is made
// on first use and again when Immich no longer knows it; one whose rights were
// changed is refused. keep notes every step before the next one, so whatever a
// break leaves behind can be found.
func EnsurePhotoImportKey(ctx context.Context, request NodeAppAccessRequest, keys PhotoImportKeys, keep func(PhotoImportKeys) error) (string, error) {
	key := keys.Current
	// The key itself is sent to this application only.
	onlyHere := *request.Client
	onlyHere.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request.Client = &onlyHere
	if key.ID != "" {
		var stored photoImportCredential
		if raw, err := localevidence.ResolveEncryptedLocalIssuedSecret(request.Workspace, photoImportKeyRef); err == nil {
			if json.Unmarshal(raw, &stored) != nil {
				stored = photoImportCredential{}
			}
			clear(raw)
		}
		if stored.Secret != "" && stored.Mark == key.Mark {
			known, err := request.checkImportKey(ctx, key.ID, stored.Secret)
			if err != nil {
				return "", err
			}
			if known {
				return stored.Secret, nil
			}
		}
	}
	var secret string
	err := request.whileUnchanged(func() error {
		if err := DropPhotoImportKey(request.Workspace); err != nil {
			return err
		}
		made := photoImportCredential{Mark: rand.Text()}
		err := withImmichOwner(ctx, request.Client, request.Origin, request.Owner, request.OwnerSubject, func(session immichOwnerSession) error {
			if session.account != key.Account {
				return ErrImmichOwnerNotSignedIn
			}
			if keys.Retire(); len(keys.Open) != 0 {
				// Never a second key while Immich is known to have the first.
				if err := keep(keys); err != nil {
					return err
				}
				if err := session.removeImportKeys(ctx, key.Installation, &keys, keep); err != nil {
					return err
				}
			}
			if err := keys.Room(); err != nil {
				return err
			}
			var err error
			made.Secret, err = session.makeImportKey(ctx, request, made.Mark, keys, keep)
			return err
		})
		if err != nil {
			return err
		}
		raw, err := json.Marshal(made)
		if err != nil {
			return errors.New("cannot encode the photo import's key")
		}
		defer clear(raw)
		if err := localevidence.StoreEncryptedLocalIssuedSecret(request.Workspace, photoImportKeyRef, raw); err != nil {
			return fmt.Errorf("custody the photo import's key: %w", err)
		}
		secret = made.Secret
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

func (s immichOwnerSession) makeImportKey(ctx context.Context, request NodeAppAccessRequest, mark string, keys PhotoImportKeys, keep func(PhotoImportKeys) error) (string, error) {
	keys.Current.Mark = mark
	if err := keep(keys); err != nil {
		return "", err
	}
	var created struct {
		Secret string `json:"secret"`
		APIKey struct {
			ID string `json:"id"`
		} `json:"apiKey"`
	}
	if err := s.call(ctx, http.MethodPost, "/api/api-keys",
		map[string]any{"name": PhotoImportKeyName + mark, "permissions": photoImportPermissions()}, &created); err != nil {
		var refused *ImmichHTTPError
		if errors.As(err, &refused) && refused.refusedBefore() {
			keys.Current.Mark = ""
			if err := keep(keys); err != nil {
				return "", err
			}
		}
		return "", immichFailure("make the key", err)
	}
	if created.Secret == "" || !immichKeyResourceID.MatchString(created.APIKey.ID) {
		return "", errors.New("Immich did not name the key it made")
	}
	keys.Current.ID = created.APIKey.ID
	if err := keep(keys); err != nil {
		return "", err
	}
	known, err := request.checkImportKey(ctx, keys.Current.ID, created.Secret)
	if err == nil && !known {
		err = errors.New("Immich refused the key it has just made")
	}
	if err != nil {
		return "", err
	}
	return created.Secret, nil
}

// checkImportKey asks Immich with the key itself which key it is and what it may
// do. False means that Immich no longer knows it; no answer says nothing.
func (r NodeAppAccessRequest) checkImportKey(ctx context.Context, id, secret string) (bool, error) {
	var stated immichNamedKey
	known, err := r.probe(ctx, "/api/api-keys/me", &stated, nodeAppHeader("x-api-key", secret))
	if err != nil || !known {
		return false, err
	}
	slices.Sort(stated.Permissions)
	if stated.ID != id || !slices.Equal(stated.Permissions, photoImportPermissions()) {
		return false, ErrPhotoImportKeyChanged
	}
	return true, nil
}

// immichFailure names a failed step without the address or an answer's body.
func immichFailure(step string, err error) error {
	var refused *ImmichHTTPError
	switch {
	case err == nil && step == "sign in as the owner":
		return errors.New("Immich returned no session for the owner")
	case err == nil:
		return nil
	case errors.As(err, &refused) && refused.Status < http.StatusInternalServerError:
		return fmt.Errorf("Immich refused to %s (HTTP %d)", step, refused.Status)
	}
	return ErrNodeAppNotReady
}
