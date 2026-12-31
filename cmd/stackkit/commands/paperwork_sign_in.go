package commands

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/hostcustody"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/pkg/hostdelivery"
	"github.com/spf13/cobra"
)

const paperworkSignInRef = "secret://stackkit/paperwork/linked-sign-in"

var paperworkOrigin = regexp.MustCompile(`^https://[a-z0-9]([a-z0-9-]{0,46}[a-z0-9])?-paperwork-[0-9a-f]{4}\.kombify\.me$`)

func isValidPaperworkClientID(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isValidPaperworkClientSecret(s string) bool {
	if len(s) < 16 || len(s) > 1000 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func isValidPaperworkHostID(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z') || (c0 >= '0' && c0 <= '9')) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '-' {
			continue
		}
		return false
	}
	return true
}

type paperworkSignInCredential struct {
	Origin          string `json:"origin"`
	ClientID        string `json:"client_id"`
	ClientSecret    string `json:"client_secret,omitempty"`
	GuardGeneration uint64 `json:"guard_generation"`
}

type paperworkSignInRecord struct {
	Tenant       string                    `json:"tenant"`
	Server       string                    `json:"server"`
	Revision     uint64                    `json:"revision"`
	DeliveryHash [sha256.Size]byte         `json:"delivery_hash"`
	Revoked      bool                      `json:"revoked"`
	Credential   paperworkSignInCredential `json:"credential"`
}

func parsePaperworkSignIn(raw []byte, importing bool) (paperworkSignInCredential, error) {
	var credential paperworkSignInCredential
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&credential); err != nil || decoder.Decode(new(json.RawMessage)) != io.EOF ||
		!validPaperworkSignIn(credential, importing) {
		return paperworkSignInCredential{}, errors.New("linked Paperwork credential is invalid")
	}
	return credential, nil
}

func validPaperworkSignIn(credential paperworkSignInCredential, importing bool) bool {
	return paperworkOrigin.MatchString(credential.Origin) && isValidPaperworkClientID(credential.ClientID) &&
		credential.GuardGeneration > 0 && ((importing && isValidPaperworkClientSecret(credential.ClientSecret)) ||
		(!importing && credential.ClientSecret == ""))
}

func readPaperworkSignInRecord(workspace string) (paperworkSignInRecord, error) {
	material, err := localevidence.ResolveEncryptedLocalIssuedSecret(workspace, paperworkSignInRef)
	if err != nil {
		return paperworkSignInRecord{}, err
	}
	defer clear(material)
	var record paperworkSignInRecord
	if json.Unmarshal(material, &record) != nil || !isValidPaperworkHostID(record.Tenant) ||
		!isValidPaperworkHostID(record.Server) || record.Revision == 0 || !validPaperworkSignIn(record.Credential, !record.Revoked) {
		return paperworkSignInRecord{}, errors.New("linked Paperwork custody record is invalid")
	}
	return record, nil
}

func newApplyPaperworkSignInCommand() *cobra.Command {
	var tenant, server string
	var generation, since uint64
	var approved bool
	cmd := &cobra.Command{
		Use:    "apply-paperwork-sign-in",
		Short:  "Apply a linked Paperwork sign-in delivery from stdin to local custody",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !approved || !isValidPaperworkHostID(tenant) || !isValidPaperworkHostID(server) || generation == 0 {
				return errors.New("linked Paperwork custody requires an approved tenant, server and Guard generation")
			}
			raw, err := readSealedEnvelope(cmd)
			if err != nil {
				return err
			}
			workspace := getWorkDir()
			return withLifecycleMutation(workspace, "host delivery apply-paperwork-sign-in", func() error {
				state, err := applyPaperworkSignIn(workspace, tenant, server, guardGenerations{since: since, current: generation}, raw)
				if err != nil {
					return err
				}
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]string{"state": state})
			})
		},
	}
	cmd.Flags().StringVar(&tenant, "tenant-ref", "", "Enrolled tenant from the Guard")
	cmd.Flags().StringVar(&server, "server-id", "", "Enrolled server from the Guard")
	cmd.Flags().Uint64Var(&generation, "guard-generation", 0, "Current enrolled Guard generation")
	cmd.Flags().Uint64Var(&since, "guard-generation-since", 0, "First Guard generation of the present approval; without it only the current one counts")
	cmd.Flags().BoolVar(&approved, "owner-approve", false, "Authorize the linked sign-in custody change")
	return cmd
}

// guardGenerations are those the owner's present approval has stood for: routine
// key renewals raise the current one. An emergency replacement and a new pairing
// end the approval, so what was delivered before them is below since.
type guardGenerations struct{ since, current uint64 }

func (g guardGenerations) include(generation uint64) bool {
	since := g.since
	if since == 0 {
		since = g.current
	}
	return generation >= since && generation <= g.current
}

func applyPaperworkSignIn(workspace, tenant, server string, generations guardGenerations, raw []byte) (string, error) {
	current, err := readPaperworkSignInRecord(workspace)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	hash := sha256.Sum256(raw)
	if err == nil && current.DeliveryHash == hash && current.Tenant == tenant && current.Server == server &&
		(current.Revoked || generations.include(current.Credential.GuardGeneration)) {
		if current.Revoked {
			return "removed", nil
		}
		return "stored", nil
	}
	store := backupcustody.HostStore(workspace)
	delivery, err := hostcustody.OpenPaperworkSignInDelivery(store, raw, tenant, time.Now().UTC())
	if err != nil {
		return "", err
	}
	defer clear(delivery.Plaintext)
	importing := delivery.Context.Operation == hostdelivery.OperationPaperworkSignIn
	credential, err := parsePaperworkSignIn(delivery.Plaintext, importing)
	// The credential names the generation the owner approved. A removal may name an
	// earlier one: it only takes something away.
	if err != nil || credential.GuardGeneration > generations.current ||
		(importing && !generations.include(credential.GuardGeneration)) || delivery.Context.DeliveryRef != "paperwork-sign-in:"+server {
		return "", errors.New("linked Paperwork delivery does not match this Guard binding")
	}
	if importing && !linkedPaperworkInstallEnabled() {
		return "", errors.New("linked Paperwork sign-in is disabled on this node")
	}
	next := paperworkSignInRecord{Tenant: tenant, Server: server, Revision: delivery.Context.ItemVersion, DeliveryHash: hash, Revoked: !importing, Credential: credential}
	if err := checkPaperworkSignInTransition(current, next); err != nil {
		return "", err
	}
	record, err := json.Marshal(next)
	if err != nil {
		return "", errors.New("linked Paperwork custody record could not be encoded")
	}
	defer clear(record)
	if err := localevidence.StoreEncryptedLocalIssuedSecret(workspace, paperworkSignInRef, record); err != nil {
		return "", err
	}
	confirmed, err := readPaperworkSignInRecord(workspace)
	if err != nil || confirmed != next {
		return "", errors.New("linked Paperwork custody write did not read back")
	}
	if importing {
		return "stored", nil
	}
	return "removed", nil
}

func checkPaperworkSignInTransition(current, next paperworkSignInRecord) error {
	if next.Revision == 0 {
		return errors.New("linked Paperwork delivery requires a positive revision")
	}
	if current.Revision == 0 {
		return nil
	}
	if current.Tenant != next.Tenant || current.Server != next.Server {
		return errors.New("linked Paperwork custody belongs to another Guard binding")
	}
	before, after := current.Credential, next.Credential
	if after.GuardGeneration < before.GuardGeneration || (after.GuardGeneration == before.GuardGeneration && next.Revision < current.Revision) {
		return errors.New("linked Paperwork delivery is older than node custody")
	}
	if after.GuardGeneration == before.GuardGeneration && next.Revision == current.Revision {
		if after.ClientID != before.ClientID || after.Origin != before.Origin ||
			(!next.Revoked && (current.Revoked || after.ClientSecret != before.ClientSecret)) {
			return errors.New("linked Paperwork delivery conflicts with the current credential or its revocation")
		}
	}
	return nil
}
