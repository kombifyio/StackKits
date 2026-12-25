package fleetmember

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// A member restore drill grant is Home's Owner-signed approval of one restore
// drill on one Cloud member: that member restores one of its own backups into
// its isolated staging area, checks it and removes it again. Home holds the
// Owner key and the imported Advanced trust, so Home verifies the capability
// and names it here; Homelab relays the document. The member verifies it
// against the Home key it pinned at fleet join. The grant gives Home no access
// to the member's backup and the member no right on Home.
const (
	RestoreDrillAPIVersion = "stackkit.member-restore-drill/v1"
	RestoreDrillKind       = "MemberRestoreDrill"

	// MaxRestoreDrillValidity bounds one grant: Home signs it right before the
	// member runs the drill.
	MaxRestoreDrillValidity = 15 * time.Minute
	maxRestoreDrillBytes    = 64 << 10
)

var (
	// ErrRestoreDrillAuthorization refuses a grant that is not exactly for this
	// member, backup, drill and time.
	ErrRestoreDrillAuthorization = errors.New("member_restore_drill_authorization: Home's restore drill approval is not valid for this member, backup, drill or time")
	// ErrRestoreDrillPlanChanged refuses a grant for another plan than the one
	// the member holds.
	ErrRestoreDrillPlanChanged = errors.New("member_restore_drill_plan_changed: Home's restore drill approval is for another plan than the one this member holds")
	// ErrRestoreDrillRequired refuses a drill on a member without a grant.
	ErrRestoreDrillRequired = errors.New("member_restore_drill_authorization_required: a Cloud member runs a restore drill only with Home's signed approval (--home-authorization)")
	// ErrRestoreDrillNotAdmitted refuses a grant for a node Home never admitted.
	ErrRestoreDrillNotAdmitted = errors.New("member_restore_drill_not_admitted: Home holds no admission for this member")

	drillIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{7,99}$`)
)

// RestoreDrill is the signed grant.
type RestoreDrill struct {
	APIVersion       string                                  `json:"apiVersion"`
	Kind             string                                  `json:"kind"`
	StackID          string                                  `json:"stackId"`
	Authority        ExecutionBinding                        `json:"authority"`
	Member           ExecutionBinding                        `json:"member"`
	PlanHash         string                                  `json:"planHash"`
	CapabilityID     string                                  `json:"capabilityId"`
	CapabilitySHA256 string                                  `json:"capabilitySha256"`
	DrillID          string                                  `json:"drillId"`
	SnapshotAnchorID string                                  `json:"snapshotAnchorId"`
	Verifier         HomeVerifier                            `json:"verifier"`
	IssuedAt         time.Time                               `json:"issuedAt"`
	ValidUntil       time.Time                               `json:"validUntil"`
	Signature        localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// RestoreDrillRequest names the one drill a grant approves and the capability
// Home verified for it. A grant never outlives that capability.
type RestoreDrillRequest struct {
	CapabilityID        string
	CapabilitySHA256    string
	CapabilityExpiresAt time.Time
	DrillID             string
	SnapshotAnchorID    string
}

// SigningBytes are the canonical bytes the Owner signs.
func (r RestoreDrill) SigningBytes() ([]byte, error) {
	r.Signature = localevidence.OwnerPolicyStateSignature{}
	return resolvedplan.CanonicalJSON(r)
}

// IssueRestoreDrill signs a grant on Home for the member of admission, the
// latest admission Home issued for that node. Like the approval of its backup
// target it requires that the person confirmed the Cloud server at home and
// that Home still certifies its key.
func IssueRestoreDrill(workspaceRoot string, issuer HomeVerifier, admission Admission, request RestoreDrillRequest, now time.Time) (RestoreDrill, error) {
	if !digestPattern.MatchString(admission.PlanHash) || admission.StackID == "" || admission.Member.NodeRef == "" || admission.Verifier != issuer {
		return RestoreDrill{}, ErrRestoreDrillNotAdmitted
	}
	if request.CapabilityID == "" || !digestPattern.MatchString(request.CapabilitySHA256) ||
		!drillIDPattern.MatchString(request.DrillID) || !digestPattern.MatchString(request.SnapshotAnchorID) {
		return RestoreDrill{}, errors.New("a member restore drill approval requires the capability, the drill ID and the snapshot anchor of the member's backup")
	}
	release, err := LockMemberKeyPins(workspaceRoot)
	if err != nil {
		return RestoreDrill{}, err
	}
	defer release()
	pin, err := ReadMemberKeyPin(workspaceRoot, admission.Member.NodeRef)
	if errors.Is(err, ErrMemberUnpinned) {
		return RestoreDrill{}, fmt.Errorf("%w: node %s has no certified member key", ErrRestoreDrillNotAdmitted, admission.Member.NodeRef)
	}
	if err != nil {
		return RestoreDrill{}, err
	}
	if _, err := RequirePinnedMemberKey(workspaceRoot, issuer, admission.StackID, MemberRef{SiteRef: admission.Member.SiteRef, NodeRef: admission.Member.NodeRef}, pin.KeyID, now); err != nil {
		return RestoreDrill{}, err
	}
	if pin.State != MemberKeyPinnedOwnerConfirmed {
		return RestoreDrill{}, fmt.Errorf("%w (node %s is %s)", ErrMemberNotConfirmed, admission.Member.NodeRef, pin.State)
	}
	issuedAt := now.UTC().Truncate(time.Second)
	validUntil := issuedAt.Add(MaxRestoreDrillValidity)
	if expires := request.CapabilityExpiresAt.UTC().Truncate(time.Second); expires.Before(validUntil) {
		validUntil = expires
	}
	if !validUntil.After(issuedAt) {
		return RestoreDrill{}, errors.New("the capability behind this restore drill approval is no longer valid")
	}
	grant := RestoreDrill{
		APIVersion: RestoreDrillAPIVersion, Kind: RestoreDrillKind,
		StackID: admission.StackID, Authority: admission.Authority, Member: admission.Member, PlanHash: admission.PlanHash,
		CapabilityID: request.CapabilityID, CapabilitySHA256: request.CapabilitySHA256,
		DrillID: request.DrillID, SnapshotAnchorID: request.SnapshotAnchorID,
		Verifier: admission.Verifier, IssuedAt: issuedAt, ValidUntil: validUntil,
	}
	signing, err := grant.SigningBytes()
	if err != nil {
		return RestoreDrill{}, err
	}
	signature, err := localevidence.SignOwnerMemberRestoreDrill(workspaceRoot, signing)
	if err != nil {
		return RestoreDrill{}, err
	}
	if signature.OwnerRef != issuer.OwnerRef || signature.KeyID != issuer.KeyID {
		return RestoreDrill{}, errors.New("member restore drill signer differs from the Home key that admitted the member")
	}
	grant.Signature = signature
	return grant, nil
}

// VerifyRestoreDrill verifies a grant on the member: the signature by the
// pinned Home key, the exact stack, authority, member and plan it holds, and
// the drill and backup this run names. The member holds no Advanced trust, so
// it only reports the capability Home verified.
func VerifyRestoreDrill(custody Custody, raw []byte, drillID, snapshotAnchorID string, now time.Time) (RestoreDrill, error) {
	if len(raw) == 0 || len(raw) > maxRestoreDrillBytes {
		return RestoreDrill{}, ErrRestoreDrillAuthorization
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var grant RestoreDrill
	if err := decoder.Decode(&grant); err != nil {
		return RestoreDrill{}, fmt.Errorf("%w: %v", ErrRestoreDrillAuthorization, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return RestoreDrill{}, ErrRestoreDrillAuthorization
	}
	if grant.APIVersion != RestoreDrillAPIVersion || grant.Kind != RestoreDrillKind || grant.Verifier != custody.Verifier {
		return RestoreDrill{}, ErrRestoreDrillAuthorization
	}
	public, err := base64.RawStdEncoding.Strict().DecodeString(custody.Verifier.PublicKey)
	if err != nil {
		return RestoreDrill{}, ErrRestoreDrillAuthorization
	}
	signing, err := grant.SigningBytes()
	if err != nil {
		return RestoreDrill{}, err
	}
	if err := localevidence.VerifyOwnerMemberRestoreDrill(signing, grant.Signature, custody.Verifier.OwnerRef, custody.Verifier.KeyID, ed25519.PublicKey(public)); err != nil {
		return RestoreDrill{}, fmt.Errorf("%w: %v", ErrRestoreDrillAuthorization, err)
	}
	held := custody.Admission
	if grant.StackID != custody.StackID || grant.Authority != held.Authority || grant.Member != held.Member ||
		!digestPattern.MatchString(grant.CapabilitySHA256) || grant.CapabilityID == "" ||
		grant.DrillID != drillID || grant.SnapshotAnchorID != snapshotAnchorID {
		return RestoreDrill{}, ErrRestoreDrillAuthorization
	}
	now = now.UTC()
	if grant.IssuedAt.Location() != time.UTC || grant.ValidUntil.Location() != time.UTC ||
		!grant.ValidUntil.After(grant.IssuedAt) || grant.ValidUntil.Sub(grant.IssuedAt) > MaxRestoreDrillValidity ||
		grant.IssuedAt.Before(held.IssuedAt) ||
		now.Add(workloadRemovalClockSkew).Before(grant.IssuedAt) || !now.Before(grant.ValidUntil) {
		return RestoreDrill{}, ErrRestoreDrillAuthorization
	}
	if grant.PlanHash != held.PlanHash {
		return RestoreDrill{}, ErrRestoreDrillPlanChanged
	}
	return grant, nil
}
