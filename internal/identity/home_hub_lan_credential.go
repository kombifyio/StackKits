package identity

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

// The Hub listener sits on the core network, where the router is not its only
// peer: a host process, a host-network container or another container on that
// network reaches it directly and can set Stackkit-Access-Listener itself. A
// LAN listener claim therefore counts only together with the per-install Hub
// LAN credential, which the core router adds on its LAN-gated Hub router alone
// (the stackkit-hub-lan-listener@file middleware, behind the LAN Access Gate)
// and which no peer holds: it lives in the stackkit-server custody and in the
// router's private policy directory (StackKits platform-c0udeo).
const (
	// HomeHubLANCredentialHeader carries the credential from the router to
	// the Hub. The router sets it (replacing any client copy) only after the
	// LAN Access Gate admitted the request.
	HomeHubLANCredentialHeader = "Stackkit-Hub-Lan-Credential"
	// homeHubLANCredentialMinBytes is the shortest credential the Hub
	// accepts; Apply mints 32 random bytes, base64url without padding.
	homeHubLANCredentialMinBytes = 43
	homeHubLANCredentialMaxBytes = 256
)

// LoadHomeHubLANCredential reads the credential file Apply minted. It never
// includes the value in an error.
func LoadHomeHubLANCredential(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("identity: the Hub listener needs its LAN credential file; run stackkit apply")
	}
	raw, err := os.ReadFile(path) // #nosec G304 G703 -- operator-configured credential file of the server process; no request input reaches it
	if err != nil {
		return nil, fmt.Errorf("identity: read the Hub LAN credential: %w", err)
	}
	credential := []byte(strings.TrimSpace(string(raw)))
	if err := validHomeHubLANCredential(credential); err != nil {
		return nil, err
	}
	return credential, nil
}

func validHomeHubLANCredential(credential []byte) error {
	if len(credential) < homeHubLANCredentialMinBytes || len(credential) > homeHubLANCredentialMaxBytes {
		return errors.New("identity: the Hub LAN credential is missing or malformed; run stackkit apply")
	}
	for _, b := range credential {
		if b <= ' ' || b > '~' {
			return errors.New("identity: the Hub LAN credential is missing or malformed; run stackkit apply")
		}
	}
	return nil
}

// HomeRouterLANGated reports a request a LAN-gated router of the core sent to
// another listener of stackkit-server. credentialFile is read at each use, so
// a credential Apply minted later counts without a restart; without one (a
// Cloud core) no request is.
func HomeRouterLANGated(r *http.Request, credentialFile string) bool {
	credential, err := LoadHomeHubLANCredential(credentialFile)
	return err == nil && homeHubLANGated(r, credential)
}

// homeHubLANGated is true only for a request the router forwarded from its
// LAN-gated Hub router: exactly one LAN listener claim and exactly one
// credential equal to the install's. The comparison runs over digests, so
// neither the value nor its length leaks through timing.
func homeHubLANGated(r *http.Request, credential []byte) bool {
	if validHomeHubLANCredential(credential) != nil {
		return false
	}
	listener := r.Header.Values(homeAccessListenerHeader)
	presented := r.Header.Values(HomeHubLANCredentialHeader)
	if len(listener) != 1 || listener[0] != accessgatetable.ListenerLAN || len(presented) != 1 {
		return false
	}
	want := sha256.Sum256(credential)
	got := sha256.Sum256([]byte(presented[0]))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}
