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

// A member workload removal grant is Home's Owner-signed approval to remove
// exactly one application from one Cloud member under the plan that member
// holds, keeping or deleting its data as the person chose. Homelab relays it;
// the member verifies it against the Home key it pinned at fleet join and
// never holds the Owner key (Cloud application removal brief).
const (
	WorkloadRemovalAPIVersion = "stackkit.member-workload-removal/v1"
	WorkloadRemovalKind       = "MemberWorkloadRemoval"

	// MaxWorkloadRemovalValidity bounds one grant: it is signed right before
	// the member runs the removal.
	MaxWorkloadRemovalValidity = 15 * time.Minute
	maxWorkloadRemovalBytes    = 64 << 10

	DataDispositionRetain = "retain"
	DataDispositionDelete = "delete"
)

var (
	// ErrWorkloadRemovalAuthorization refuses a grant that is not exactly for
	// this member, application, disposition and time.
	ErrWorkloadRemovalAuthorization = errors.New("member_removal_authorization: the Home removal grant is not valid for this member, application, data choice or time")
	// ErrWorkloadRemovalPlanChanged refuses a grant for another plan than
	// the one the member holds and applied.
	ErrWorkloadRemovalPlanChanged = errors.New("member_removal_plan_changed: the Home removal grant is for another plan than the one this member holds")
	// ErrWorkloadRemovalRequired refuses a member removal without a grant.
	ErrWorkloadRemovalRequired = errors.New("member_removal_authorization_required: a Cloud member removes an application only with Home's signed removal grant (--home-authorization)")
	// ErrWorkloadRemovalNotAdmitted refuses a grant for a node Home never admitted.
	ErrWorkloadRemovalNotAdmitted = errors.New("member_removal_not_admitted: Home holds no admission for this member")

	workloadRefPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
)

// WorkloadRemoval is the signed grant.
type WorkloadRemoval struct {
	APIVersion      string                                  `json:"apiVersion"`
	Kind            string                                  `json:"kind"`
	StackID         string                                  `json:"stackId"`
	Authority       ExecutionBinding                        `json:"authority"`
	Member          ExecutionBinding                        `json:"member"`
	WorkloadRef     string                                  `json:"workloadRef"`
	PlanHash        string                                  `json:"planHash"`
	DataDisposition string                                  `json:"dataDisposition"`
	Verifier        HomeVerifier                            `json:"verifier"`
	IssuedAt        time.Time                               `json:"issuedAt"`
	ValidUntil      time.Time                               `json:"validUntil"`
	Signature       localevidence.OwnerPolicyStateSignature `json:"signature"`
}

// SigningBytes are the canonical bytes the Owner signs.
func (r WorkloadRemoval) SigningBytes() ([]byte, error) {
	r.Signature = localevidence.OwnerPolicyStateSignature{}
	return resolvedplan.CanonicalJSON(r)
}

// IssueWorkloadRemoval signs a grant on Home for the member of admission, the
// latest admission Home issued for that node, so the grant binds the plan
// the member was admitted under.
func IssueWorkloadRemoval(workspaceRoot string, admission Admission, workloadRef, disposition string, now time.Time) (WorkloadRemoval, error) {
	if !workloadRefPattern.MatchString(workloadRef) {
		return WorkloadRemoval{}, fmt.Errorf("member workload removal needs one workload reference, got %q", workloadRef)
	}
	if disposition != DataDispositionRetain && disposition != DataDispositionDelete {
		return WorkloadRemoval{}, errors.New("member workload removal data disposition must be retain or delete")
	}
	if !digestPattern.MatchString(admission.PlanHash) || admission.StackID == "" || admission.Member.NodeRef == "" {
		return WorkloadRemoval{}, ErrWorkloadRemovalNotAdmitted
	}
	issuedAt := now.UTC().Truncate(time.Second)
	grant := WorkloadRemoval{
		APIVersion: WorkloadRemovalAPIVersion, Kind: WorkloadRemovalKind,
		StackID: admission.StackID, Authority: admission.Authority, Member: admission.Member,
		WorkloadRef: workloadRef, PlanHash: admission.PlanHash, DataDisposition: disposition,
		Verifier: admission.Verifier, IssuedAt: issuedAt, ValidUntil: issuedAt.Add(MaxWorkloadRemovalValidity),
	}
	signing, err := grant.SigningBytes()
	if err != nil {
		return WorkloadRemoval{}, err
	}
	signature, err := localevidence.SignOwnerMemberWorkloadRemoval(workspaceRoot, signing)
	if err != nil {
		return WorkloadRemoval{}, err
	}
	if signature.OwnerRef != admission.Verifier.OwnerRef || signature.KeyID != admission.Verifier.KeyID {
		return WorkloadRemoval{}, errors.New("member workload removal signer differs from the Home key that admitted the member")
	}
	grant.Signature = signature
	return grant, nil
}

// workloadRemovalClockSkew tolerates a grant that appears to come from the
// future on the member's clock; nothing else.
const workloadRemovalClockSkew = 10 * time.Second

// VerifyWorkloadRemoval verifies a grant on the member: the signature by the
// pinned Home key, the exact stack, authority and member tuple of the held
// custody, the workload and data disposition this removal runs, the window
// and freshness. Home signed it after the admission the member holds and not
// before the member's last Apply (appliedAt), so an old grant never removes
// an application that was removed and added again. The plan it names is the
// held one or a later one Home admitted.
func VerifyWorkloadRemoval(custody Custody, raw []byte, workloadRef, disposition string, appliedAt, now time.Time) (WorkloadRemoval, error) {
	if len(raw) == 0 || len(raw) > maxWorkloadRemovalBytes {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var grant WorkloadRemoval
	if err := decoder.Decode(&grant); err != nil {
		return WorkloadRemoval{}, fmt.Errorf("%w: %v", ErrWorkloadRemovalAuthorization, err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	if grant.APIVersion != WorkloadRemovalAPIVersion || grant.Kind != WorkloadRemovalKind || grant.Verifier != custody.Verifier {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	public, err := base64.RawStdEncoding.Strict().DecodeString(custody.Verifier.PublicKey)
	if err != nil {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	signing, err := grant.SigningBytes()
	if err != nil {
		return WorkloadRemoval{}, err
	}
	if err := localevidence.VerifyOwnerMemberWorkloadRemoval(signing, grant.Signature, custody.Verifier.OwnerRef, custody.Verifier.KeyID, ed25519.PublicKey(public)); err != nil {
		return WorkloadRemoval{}, fmt.Errorf("%w: %v", ErrWorkloadRemovalAuthorization, err)
	}
	held := custody.Admission
	if grant.StackID != custody.StackID || grant.Authority != held.Authority || grant.Member != held.Member ||
		grant.WorkloadRef != workloadRef || grant.DataDisposition != disposition {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	now = now.UTC()
	if grant.IssuedAt.Location() != time.UTC || grant.ValidUntil.Location() != time.UTC ||
		!grant.ValidUntil.After(grant.IssuedAt) || grant.ValidUntil.Sub(grant.IssuedAt) > MaxWorkloadRemovalValidity ||
		now.Add(workloadRemovalClockSkew).Before(grant.IssuedAt) || !now.Before(grant.ValidUntil) {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	if !digestPattern.MatchString(grant.PlanHash) {
		return WorkloadRemoval{}, ErrWorkloadRemovalAuthorization
	}
	// Home stamps the held admission and the grant: a grant counts only when
	// Home signed it after the admission the member holds, whatever plan it
	// names, and not before the member's last Apply. A grant from the same
	// second is refused; a new grant is.
	if appliedAt.IsZero() || !grant.IssuedAt.After(held.IssuedAt) || grant.IssuedAt.Before(appliedAt) {
		return WorkloadRemoval{}, ErrWorkloadRemovalPlanChanged
	}
	return grant, nil
}
