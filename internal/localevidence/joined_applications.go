package localevidence

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// An application with its own sign-in on a joined server is a client of the
// Authority's Pocket ID (homelab identity target §4): this server runs none.
// The Owner-signed record names the clients the Authority issued and what they
// were issued for; the secrets are issued secrets in this server's custody and
// never part of it.
const (
	JoinedApplicationClientsAPIVersion = "stackkit.joined-application-clients/v1"
	joinedApplicationClientsRelPath    = ".stackkit/custody/joined-application-clients.json"
)

var (
	// ErrJoinedApplicationClientMissing reports an application the Authority has
	// issued no client for, or one that was issued for something else.
	ErrJoinedApplicationClientMissing = errors.New("localevidence: the Authority has issued no sign-in client for this application")
	joinedApplicationRef              = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
	joinedApplicationClientID         = regexp.MustCompile(`^stackkit-joined-[0-9a-f]{16}-[a-z][a-z0-9-]{0,40}$`)
	joinedApplicationDeclaration      = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// JoinedApplicationClient is the Authority's client of one application here.
type JoinedApplicationClient struct {
	WorkloadRef string `json:"workloadRef"`
	ClientID    string `json:"clientId"`
	Public      bool   `json:"public,omitempty"`
	// Declaration is the digest of the addresses and admission the client was
	// issued for. An application whose plan declares anything else has no client.
	Declaration string `json:"declaration"`
}

// JoinedApplicationClients is every application client of this joined server.
type JoinedApplicationClients struct {
	APIVersion       string                    `json:"apiVersion"`
	OwnerRef         string                    `json:"ownerRef"`
	AuthoritySiteRef string                    `json:"authoritySiteRef"`
	Issuer           string                    `json:"issuer"`
	Applications     []JoinedApplicationClient `json:"applications"`
	BoundAt          time.Time                 `json:"boundAt"`
	Signature        OwnerPolicyStateSignature `json:"signature"`
}

func joinedApplicationClientsBytes(record JoinedApplicationClients) ([]byte, error) {
	record.Signature = OwnerPolicyStateSignature{}
	return json.Marshal(record)
}

// StoreJoinedApplicationClients replaces the record with the complete set the
// current Authority issued.
func StoreJoinedApplicationClients(workspaceRoot string, applications []JoinedApplicationClient, now time.Time) (JoinedApplicationClients, error) {
	joined, err := LoadJoinedCore(workspaceRoot)
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	record := JoinedApplicationClients{
		APIVersion: JoinedApplicationClientsAPIVersion, OwnerRef: joined.OwnerRef, AuthoritySiteRef: joined.AuthoritySiteRef,
		Issuer: "https://" + joined.AuthorityIdentityHost, Applications: append([]JoinedApplicationClient{}, applications...),
		BoundAt: now.UTC().Truncate(time.Second),
	}
	if !validJoinedApplicationClients(record.Applications) {
		return JoinedApplicationClients{}, errors.New("localevidence: the joined application clients are invalid")
	}
	signing, err := joinedApplicationClientsBytes(record)
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	if record.Signature, err = SignOwnerPolicyState(workspaceRoot, signing); err != nil {
		return JoinedApplicationClients{}, err
	}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	path, err := confinedCustodyPath(workspaceRoot, joinedApplicationClientsRelPath)
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	staged := filepath.Join(filepath.Dir(path), ".joined-application-clients.next")
	if err := writePrivateRuntimeFile(staged, raw); err != nil {
		return JoinedApplicationClients{}, err
	}
	if err := os.Rename(staged, path); err != nil {
		return JoinedApplicationClients{}, err
	}
	return record, nil
}

func validJoinedApplicationClients(applications []JoinedApplicationClient) bool {
	seen := map[string]bool{}
	for _, application := range applications {
		if !joinedApplicationRef.MatchString(application.WorkloadRef) || seen[application.WorkloadRef] ||
			!joinedApplicationClientID.MatchString(application.ClientID) || !joinedApplicationDeclaration.MatchString(application.Declaration) {
			return false
		}
		seen[application.WorkloadRef] = true
	}
	return true
}

// LoadJoinedApplicationClients verifies the record against this server's Owner
// and the Authority it is joined to now. A server that joined another Authority
// has no clients there.
func LoadJoinedApplicationClients(workspaceRoot string) (JoinedApplicationClients, error) {
	joined, err := LoadJoinedCore(workspaceRoot)
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	record, err := readJoinedApplicationClients(workspaceRoot)
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	signing, err := joinedApplicationClientsBytes(record)
	if err != nil || VerifyOwnerPolicyState(workspaceRoot, signing, record.Signature) != nil ||
		record.OwnerRef != joined.OwnerRef || !validJoinedApplicationClients(record.Applications) {
		return JoinedApplicationClients{}, errors.New("localevidence: the joined application clients do not verify")
	}
	if record.AuthoritySiteRef != joined.AuthoritySiteRef || record.Issuer != "https://"+joined.AuthorityIdentityHost {
		return JoinedApplicationClients{}, ErrJoinedApplicationClientMissing
	}
	return record, nil
}

func readJoinedApplicationClients(workspaceRoot string) (JoinedApplicationClients, error) {
	path, err := confinedCustodyPath(workspaceRoot, joinedApplicationClientsRelPath)
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	raw, err := os.ReadFile(path) //nolint:gosec // fixed custody path
	if errors.Is(err, os.ErrNotExist) {
		return JoinedApplicationClients{}, ErrJoinedApplicationClientMissing
	}
	if err != nil {
		return JoinedApplicationClients{}, err
	}
	if err := requirePrivateRuntimeFile(path); err != nil {
		return JoinedApplicationClients{}, err
	}
	var record JoinedApplicationClients
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&record) != nil || record.APIVersion != JoinedApplicationClientsAPIVersion {
		return JoinedApplicationClients{}, errors.New("localevidence: the joined application clients are unreadable")
	}
	return record, nil
}

// JoinedApplicationClientFor is the client the current Authority issued for
// exactly this declaration of the application.
func JoinedApplicationClientFor(workspaceRoot, workloadRef, declaration string) (JoinedApplicationClient, error) {
	record, err := LoadJoinedApplicationClients(workspaceRoot)
	if err != nil {
		return JoinedApplicationClient{}, err
	}
	index := slices.IndexFunc(record.Applications, func(application JoinedApplicationClient) bool {
		return application.WorkloadRef == workloadRef && (declaration == "" || application.Declaration == declaration)
	})
	if index < 0 {
		return JoinedApplicationClient{}, ErrJoinedApplicationClientMissing
	}
	return record.Applications[index], nil
}

// DiscardJoinedApplicationClients ends the record (leave): discard first drops
// each secret, so a crash leaves nothing unnamed. A record that cannot be read
// never keeps a server from leaving.
func DiscardJoinedApplicationClients(workspaceRoot string, discard func(JoinedApplicationClient) error) error {
	record, err := readJoinedApplicationClients(workspaceRoot)
	if errors.Is(err, ErrJoinedApplicationClientMissing) {
		return nil
	}
	if err == nil {
		for _, application := range record.Applications {
			if err := discard(application); err != nil {
				return err
			}
		}
	}
	path, err := confinedCustodyPath(workspaceRoot, joinedApplicationClientsRelPath)
	if err != nil {
		return err
	}
	return os.Remove(path)
}
