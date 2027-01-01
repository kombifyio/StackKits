package identity

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

// Frame sessions: a kombify page shows an application in a frame, where the
// browser sends none of the Gate's Lax session cookies and no sign-in page
// renders. A person with a browser session on the application's host grants the
// frame a session of its own there. It is recorded against the same device, so
// revoking the device ends it, and it is signed in its own domain, so it can
// never be presented as the session it came from, nor the other way round.
const (
	homeFrameSessionDomain = "stackkit.home-frame-session/v1\x00"
)

// IssueHomeFrameSession mints the session of a framed page for the account and
// device of a verified browser session on host. It lasts as long as that kind
// of session does: HomeBrowserSessionHome at home, HomeBrowserSessionAway from
// away.
func IssueHomeFrameSession(root, account, device, host string, home bool, now time.Time) (string, time.Duration, error) {
	if account == "" || device == "" || host == "" {
		return "", 0, ErrHomeAccessDenied
	}
	lifetime := HomeBrowserSessionAway
	if home {
		lifetime = HomeBrowserSessionHome
	}
	id, err := homeRandomID()
	if err != nil {
		return "", 0, err
	}
	now = now.UTC().Truncate(time.Second)
	key, err := homeBrowserSessionKey(root, true)
	if err != nil {
		return "", 0, err
	}
	payload, err := json.Marshal(homeBrowserSessionClaims{Version: 1, ID: id, Host: host, Account: account, Device: device, Home: home,
		IssuedAt: now.Unix(), Expires: now.Add(lifetime).Unix()})
	if err != nil {
		return "", 0, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(homeFrameSessionMAC(key, encoded)), lifetime, nil
}

// VerifyHomeFrameSession admits a frame session only for the host it was issued
// for, before its end, and while its device is an active registry entry of its
// account.
func (v *HomeVerifier) VerifyHomeFrameSession(value, host string, remote bool) (HomeBrowserSession, error) {
	deny := func() (HomeBrowserSession, error) { return HomeBrowserSession{}, ErrHomeAccessDenied }
	encoded, mac, ok := strings.Cut(value, ".")
	if !ok || len(value) > homeBrowserSessionMaxBytes || encoded == "" {
		return deny()
	}
	key, err := homeBrowserSessionKey(v.root, false)
	if err != nil {
		return deny()
	}
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil || !hmac.Equal(got, homeFrameSessionMAC(key, encoded)) {
		return deny()
	}
	var claims homeBrowserSessionClaims
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.Version != 1 || claims.Host != host || claims.Account == "" || claims.Device == "" || claims.ID == "" {
		return deny()
	}
	now := v.now().UTC()
	issued, expires := time.Unix(claims.IssuedAt, 0).UTC(), time.Unix(claims.Expires, 0).UTC()
	if remote && claims.Home && expires.After(issued.Add(HomeBrowserSessionAway)) {
		expires = issued.Add(HomeBrowserSessionAway)
	}
	if !now.Before(expires) || expires.After(issued.Add(HomeBrowserSessionHome)) || issued.After(now.Add(HomeClockLeeway)) {
		return deny()
	}
	if !v.activeDevice(claims.Device, claims.Account, now) {
		return deny()
	}
	return HomeBrowserSession{ID: claims.ID, Account: claims.Account, Device: claims.Device, Host: claims.Host, IssuedAt: issued, ExpiresAt: expires}, nil
}

func homeFrameSessionMAC(key []byte, encoded string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(homeFrameSessionDomain + encoded))
	return mac.Sum(nil)
}
