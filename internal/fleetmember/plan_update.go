package fleetmember

import (
	"errors"
	"time"
)

// A plan update is a later admission for the same member tuple: the Home
// owner runs admit-member again, and the joined member moves to it with
// fleet update-plan without leaving (fabric design revision 5, section 4.3).
// Its IssuedAt is the revision; there is no counter.
var (
	ErrMemberPlanUpdateNotNewer        = errors.New("member_plan_update_not_newer: the admission is not newer than the one this member holds")
	ErrMemberPlanUpdateOtherMember     = errors.New("member_plan_update_other_member: the admission is for another Home key, StackInstance, member or authority tuple")
	ErrMemberPlanUpdateInventoryFormat = errors.New("member_plan_update_inventory_format: the admission carries the Inventory in another format")
)

// VerifyPlanUpdate verifies a later admission against the custody of a joined
// member: the signature by the pinned Home key, the admission window and
// clock skew (Verify), the same Home key, StackInstance, member and authority
// tuple, the same Inventory format, and an IssuedAt strictly after the held
// admission's. It writes nothing.
func VerifyPlanUpdate(custody Custody, raw []byte, now time.Time) (Verified, error) {
	verified, err := Verify(raw, custody.Verifier.KeyID, now)
	if err != nil {
		return Verified{}, err
	}
	admission, held := verified.Admission, custody.Admission
	if admission.Verifier != custody.Verifier || admission.StackID != held.StackID ||
		admission.Member != held.Member || admission.Authority != held.Authority {
		return Verified{}, ErrMemberPlanUpdateOtherMember
	}
	if admission.Inventory.Format != held.Inventory.Format {
		return Verified{}, ErrMemberPlanUpdateInventoryFormat
	}
	if !admission.IssuedAt.After(held.IssuedAt) {
		return Verified{}, ErrMemberPlanUpdateNotNewer
	}
	return verified, nil
}

// CommitPlanUpdate installs a plan update whose StackSpec the caller already
// stored. It runs under the caller's workspace lifecycle lock and re-reads and
// re-verifies the member custody there, so an update that is no longer newer
// than the custody another run installed meanwhile writes nothing. It then
// replaces the Inventory through writeInventory, keeps the replaced admission
// when the StackSpec changes, and installs the new custody last: any failure
// before leaves the held custody in place.
func CommitPlanUpdate(workspaceRoot string, raw []byte, now time.Time, writeInventory func(Verified) error) (Custody, error) {
	custody, err := LoadCustody(workspaceRoot)
	if err != nil {
		return Custody{}, err
	}
	verified, err := VerifyPlanUpdate(custody, raw, now)
	if err != nil {
		return Custody{}, err
	}
	if err := writeInventory(verified); err != nil {
		return Custody{}, err
	}
	if err := retainPreviousAdmission(workspaceRoot, custody.Admission, verified.Admission); err != nil {
		return Custody{}, err
	}
	updated := NewCustody(verified, now)
	if err := Persist(workspaceRoot, updated); err != nil {
		return Custody{}, err
	}
	return updated, nil
}

// AdmittedStackSpec returns the exact StackSpec bytes of the admission this
// custody holds.
func (c Custody) AdmittedStackSpec() ([]byte, error) {
	return c.Admission.StackSpec.decode("")
}
