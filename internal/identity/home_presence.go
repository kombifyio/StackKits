package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The at-home way for a browser (homelab identity target §6.2). A home with a
// public name serves its Hub through the reach edge, at home too, and a
// browser can open the TLS enrollment listener only under a name with a
// publicly trusted certificate that the home's router agrees to resolve. Few
// homes have both, so a browser proves home with a step that needs neither: it
// submits its enrollment as from outside, opens the listener's plain address
// (http://<site address>:9443/home/<device ID>), and the listener, for a direct
// peer of the site network only, sends it back to the Hub with a short-lived
// proof of presence in the URL fragment. The device then completes its own
// waiting enrollment with that proof and a DPoP proof of its key.
//
// What crosses the home network in clear text names a waiting device and
// admits only the holder of that device's key. The step changes nothing by
// itself, so a link another device sent somebody at home connects nothing.
const (
	homePresencePrefix        = "/home/"
	homePresenceLifetime      = 2 * time.Minute
	homePresenceFragment      = "home"
	homeEnrollmentAtHomeRoute = "/at-home"
	// homePresenceConnections bounds the connections whose first byte is
	// still awaited, homePresencePeerConnections those of one address, so one
	// device cannot keep the others out.
	homePresenceConnections     = 512
	homePresencePeerConnections = 16
	homePresenceFirstByte       = 10 * time.Second
	tlsHandshakeRecord          = 0x16
)

// ErrHomePresenceExpired means the proof of presence is not one this process
// gave this device within the last minutes.
var ErrHomePresenceExpired = errors.New("identity: the proof of presence is missing or expired")

// homePresenceKey lives with the process that runs both the LAN listener and
// the Hub, so a proof never outlives a restart.
var homePresenceKey = sync.OnceValues(func() ([]byte, error) {
	key := make([]byte, 32)
	_, err := rand.Read(key)
	return key, err
})

func homePresenceMAC(root, device, expires string) ([]byte, error) {
	key, err := homePresenceKey()
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("stackkit-home-presence/v1\x00" + root + "\x00" + device + "\x00" + expires))
	return mac.Sum(nil), nil
}

func newHomePresence(root, device string, now time.Time) (string, error) {
	expires := strconv.FormatInt(now.Add(homePresenceLifetime).Unix(), 10)
	mac, err := homePresenceMAC(root, device, expires)
	if err != nil {
		return "", err
	}
	return expires + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func validHomePresence(root, device, presence string, now time.Time) bool {
	expires, encoded, ok := strings.Cut(presence, ".")
	if !ok || len(presence) > 128 {
		return false
	}
	until, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || now.Unix() >= until || until > now.Add(homePresenceLifetime).Unix() {
		return false
	}
	given, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return false
	}
	expected, err := homePresenceMAC(root, device, expires)
	return err == nil && hmac.Equal(given, expected)
}

// homePresenceURL is the listener's plain address a browser opens at home, or
// "" without a LAN address or on a home that has no LAN.
func homePresenceURL(root string) string {
	bootstrap, err := LoadHomeEnrollmentBootstrap(root)
	if err != nil {
		return ""
	}
	if policy, policyErr := LoadHomeEnrollmentPolicy(root); policyErr != nil || policy.FirstDevice {
		return ""
	}
	address, err := url.Parse(bootstrap.EnrollmentURL)
	if err != nil {
		return ""
	}
	return "http://" + address.Host + homePresencePrefix
}

// homePresenceHandler answers the plain step on the LAN enrollment listener.
// It serves the site address itself only, so a name an attacker points at that
// address never reads the answer, and it always leads to this home's Hub.
func homePresenceHandler(root string, site func() (homeSiteNetwork, []string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		own, err := url.Parse(homePresenceURL(root))
		hub, ok := homeHubOrigin(root)
		device := r.PathValue("device")
		if err != nil || !ok || own.Host == "" || r.Host != own.Host || !validHomePresenceDevice(device) {
			http.NotFound(w, r)
			return
		}
		// Without the proof the Hub says that this was not the home network.
		target := hub + HomeHubPathPrefix + "#" + homePresenceFragment + "="
		if peer, onListener := r.Context().Value(homeEnrollmentPeerKey{}).(string); onListener && ObservedLANAddress(peer) {
			if network, _, siteErr := site(); siteErr == nil && network.admits(peer) {
				if presence, presenceErr := newHomePresence(root, device, time.Now()); presenceErr == nil {
					target += presence
				}
			}
		}
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusSeeOther)
	}
}

// validHomePresenceDevice admits a device ID: the thumbprint of a device key.
func validHomePresenceDevice(device string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(device)
	return err == nil && len(raw) == sha256.Size
}

// CompleteEnrollmentAtHome turns the caller's own waiting enrollment into one
// made at home, and so does it with a device that was let in from outside, whose
// apps to activate at home open from then on (HomeAppsToActivate). The person signed in with their passkey when they submitted
// it; the proof of presence says that this device reached the LAN enrollment
// listener directly, and the DPoP proof that the caller holds its key.
// Everything else is as for a submission on that listener: active at once,
// with a notice and a 24 hour undo.
func (v *HomeVerifier) CompleteEnrollmentAtHome(deviceID, presence, rawProof string) (HomeEnrollmentOutcome, error) {
	deny := func() (HomeEnrollmentOutcome, error) { return HomeEnrollmentOutcome{}, ErrHomeAccessDenied }
	now := v.now().UTC()
	proof, err := parseHomeDeviceProof(rawProof, now)
	if err != nil || proof.Method != http.MethodPost || !v.afterStart(proof.IssuedAt) || proof.Thumbprint != deviceID ||
		!homeIdentityOriginAdmitted(v.root, proof.Target, homeEnrollmentsPrefix+deviceID+homeEnrollmentAtHomeRoute) {
		return deny()
	}
	if !validHomePresence(v.root, deviceID, presence, now) {
		return HomeEnrollmentOutcome{}, ErrHomePresenceExpired
	}
	policy, err := LoadHomeEnrollmentPolicy(v.root)
	if err != nil || policy.FirstDevice {
		return HomeEnrollmentOutcome{}, ErrHomeEnrollmentUnavailable
	}
	v.mu.Lock()
	fresh := v.rememberLocked(proof.Thumbprint, proof.ID, now.Add(homeRenewalReplayRetention), now)
	v.mu.Unlock()
	if !fresh {
		return deny()
	}
	issuer, err := ensureHomeDeviceIssuer(v.root, now)
	if err != nil {
		return deny()
	}
	noticeID, err := homeRandomID()
	if err != nil {
		return deny()
	}
	outcome := HomeEnrollmentOutcome{Status: "enrolled"}
	err = updateHomeDeviceRegistry(v.root, func(registry *homeDeviceRegistry) error {
		waiting, _ := findHomeDevice(registry.Devices, deviceID)
		if !waiting.Pending(now) && (!waiting.Active(now) || waiting.Approval.Mode == HomeApprovalHome) || slices.Contains(registry.RevokedKeys, deviceID) || slices.Contains(registry.RemovedAccounts, waiting.AccountSubject) {
			return ErrHomeNoticeNotFound
		}
		if waiting.Active(now) {
			// It was let in already, and everybody was told then.
			for index := range registry.Devices {
				if entry := &registry.Devices[index]; entry.ID == deviceID {
					entry.Approval, entry.LastUsedAt = HomeDeviceApproval{Mode: HomeApprovalHome, At: &now}, now
					outcome.Device = *entry
				}
			}
			return nil
		}
		pruneHomeRegistry(registry, now, policy.RateLimitWindow, waiting.AccountSubject)
		notice := HomeEnrollmentNotice{
			ID: noticeID, Kind: HomeNoticeEnrolledAtHome, AccountSubject: waiting.AccountSubject, DeviceID: deviceID,
			DeviceName: waiting.Name, Custody: waiting.Custody, CreatedAt: now, ActionUntil: now.Add(HomeEnrollmentUndoWindow),
			NotifyOwner: true, State: HomeNoticeOpen,
		}
		var entry *HomeDevice
		for index := range registry.Devices {
			existing := &registry.Devices[index]
			if existing.ID == deviceID {
				entry = existing
			} else if existing.AccountSubject == waiting.AccountSubject && existing.Active(now) {
				notice.NotifyDevices = append(notice.NotifyDevices, existing.ID)
			}
		}
		if entry == nil {
			return ErrHomeNoticeNotFound
		}
		if len(notice.NotifyDevices) >= policy.MaxDevicesPerAccount {
			return ErrHomeDeviceCapReached
		}
		// The undo window counts from here, not from the submission.
		entry.Approval = HomeDeviceApproval{Mode: HomeApprovalHome, At: &now}
		entry.EnrolledAt, entry.LastUsedAt = now, now
		resolveHomeNotices(registry, deviceID, HomeNoticeConfirmed, deviceID, now)
		registry.Notices = append(registry.Notices, notice)
		if homeRegistrySize(*registry) > homeDeviceRegistryGrowthBytes {
			return ErrHomeRegistryFull
		}
		outcome.Device, outcome.Notice = *entry, notice
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrHomeNoticeNotFound) || errors.Is(err, ErrHomeDeviceCapReached) || errors.Is(err, ErrHomeRegistryFull) {
			return HomeEnrollmentOutcome{}, err
		}
		return deny()
	}
	invalidateHomeVerifier(v.root)
	credential, err := issuer.mint(outcome.Device, now)
	if err != nil {
		return deny()
	}
	outcome.Credential, outcome.VPN = &credential, homeVPNAnnouncement(v.root)
	return outcome, nil
}

// homeEnrollmentAtHomeHandler completes the caller's own waiting enrollment.
// The device has no credential yet: the key's DPoP proof authenticates it.
func homeEnrollmentAtHomeHandler(root string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Presence string `json:"presence"`
		}
		proofs := r.Header.Values("DPoP")
		if len(proofs) != 1 || !decodeHomeJSON(r.Body, homeIdentityMaxBodyBytes, &body, false) {
			denyHomeIdentity(w, http.StatusBadRequest, "invalid_request", false)
			return
		}
		verifier, err := HomeVerifierFor(root)
		if err != nil {
			denyHomeIdentity(w, http.StatusServiceUnavailable, "workspace_unavailable", false)
			return
		}
		outcome, err := verifier.CompleteEnrollmentAtHome(r.PathValue("id"), body.Presence, proofs[0])
		switch {
		case errors.Is(err, ErrHomePresenceExpired):
			denyHomeIdentity(w, http.StatusForbidden, "home_presence_expired", true)
		case errors.Is(err, ErrHomeEnrollmentUnavailable):
			denyHomeIdentity(w, http.StatusServiceUnavailable, "enrollment_unavailable", false)
		case errors.Is(err, ErrHomeNoticeNotFound):
			denyHomeIdentity(w, http.StatusNotFound, "not_found", false)
		case errors.Is(err, ErrHomeDeviceCapReached):
			denyHomeIdentity(w, http.StatusConflict, "device_cap_reached", false)
		case errors.Is(err, ErrHomeRegistryFull):
			denyHomeIdentity(w, http.StatusInsufficientStorage, "registry_full", false)
		case err != nil:
			denyHomeIdentity(w, http.StatusUnauthorized, "current_device_proof_unavailable", false)
		default:
			writeHomeIdentityJSON(w, http.StatusCreated, outcome)
		}
	}
}

// ListenHomeEnrollment opens the enrollment listener of server. A TLS client
// speaks to it as before; any other connection is plain HTTP, which only the
// presence step answers.
func ListenHomeEnrollment(server *http.Server) (net.Listener, error) {
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return nil, err
	}
	return newHomeEnrollmentListener(listener, server.TLSConfig), nil
}

type homeEnrollmentListener struct {
	net.Listener
	ready chan net.Conn
	done  chan struct{}
	once  sync.Once
	err   error
}

func newHomeEnrollmentListener(inner net.Listener, config *tls.Config) *homeEnrollmentListener {
	listener := &homeEnrollmentListener{Listener: inner, ready: make(chan net.Conn), done: make(chan struct{})}
	config = config.Clone()
	config.NextProtos = []string{"http/1.1"}
	go listener.accept(config)
	return listener
}

func (l *homeEnrollmentListener) accept(config *tls.Config) {
	var mu sync.Mutex
	total, peers := 0, map[string]int{}
	take := func(peer string) bool {
		mu.Lock()
		defer mu.Unlock()
		if total >= homePresenceConnections || peers[peer] >= homePresencePeerConnections {
			return false
		}
		total++
		peers[peer]++
		return true
	}
	release := func(peer string) {
		mu.Lock()
		defer mu.Unlock()
		total--
		if peers[peer]--; peers[peer] == 0 {
			delete(peers, peer)
		}
	}
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				l.stop(err)
				return
			}
			// Out of file descriptors, for example: the listener stays.
			time.Sleep(100 * time.Millisecond)
			continue
		}
		peer, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
		if !take(peer) {
			_ = conn.Close()
			continue
		}
		go func() {
			defer release(peer)
			first := make([]byte, 1)
			_ = conn.SetReadDeadline(time.Now().Add(homePresenceFirstByte))
			if _, err := conn.Read(first); err != nil {
				_ = conn.Close()
				return
			}
			_ = conn.SetReadDeadline(time.Time{})
			var ready net.Conn = &firstByteConn{Conn: conn, first: first}
			if first[0] == tlsHandshakeRecord {
				ready = tls.Server(ready, config)
			}
			select {
			case l.ready <- ready:
			case <-l.done:
				_ = conn.Close()
			}
		}()
	}
}

func (l *homeEnrollmentListener) stop(err error) {
	l.once.Do(func() {
		l.err = err
		close(l.done)
	})
}

func (l *homeEnrollmentListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.ready:
		return conn, nil
	case <-l.done:
		return nil, l.err
	}
}

func (l *homeEnrollmentListener) Close() error {
	l.stop(net.ErrClosed)
	return l.Listener.Close()
}

// firstByteConn gives back the byte that told TLS from plain HTTP.
type firstByteConn struct {
	net.Conn
	first []byte
}

func (c *firstByteConn) Read(p []byte) (int, error) {
	if len(c.first) == 0 || len(p) == 0 {
		return c.Conn.Read(p)
	}
	n := copy(p, c.first)
	c.first = c.first[n:]
	return n, nil
}
