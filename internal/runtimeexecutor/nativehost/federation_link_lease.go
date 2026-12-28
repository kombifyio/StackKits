package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/fleetmember"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	federationLinkLeaseSchema = "stackkit.federation-link-lease/v1"
	// FederationLinkLeaseMin and FederationLinkLeaseMax bound notAfter -
	// issuedAt of every lease; FederationLinkLeaseMax is also the longest
	// kernel timeout a lease installs.
	FederationLinkLeaseMin = 2 * time.Minute
	FederationLinkLeaseMax = 24 * time.Hour
	// federationLinkLeaseFloor is the least time a lease must have left to be
	// installed, by `lease install` or by Apply.
	federationLinkLeaseFloor = 60 * time.Second
	federationLinkLeaseAhead = 10 * time.Second
	// federationLinkLeaseReadbackSlack is how far the kernel's remaining
	// timeout may lag the requested one in the readback.
	federationLinkLeaseReadbackSlack = 5
)

// Refusals of the lease. Each message starts with its code.
var (
	ErrLinkNotBound       = errors.New("link_not_bound: this node holds no link custody for the binding in its Inventory; run 'stackkit federation link bind' first")
	ErrLinkLeaseInvalid   = errors.New("link_lease_invalid: the link lease is malformed")
	ErrLinkLeaseSignature = errors.New("link_lease_signature: the link lease is not signed by the pinned Home key")
	ErrLinkLeaseBinding   = errors.New("link_lease_binding: the link lease names another stack, fabric or binding than the link custody")
	ErrLinkLeaseWindow    = errors.New("link_lease_window: a link lease is valid for at least 2 minutes and at most 24 hours")
	ErrLinkLeaseFuture    = errors.New("link_lease_future: the link lease is issued more than 10 seconds in the future")
	ErrLinkLeaseReplayed  = errors.New("link_lease_replayed: the link lease is not newer than the installed one; ask Home for a new lease")
	ErrLinkLeaseExpired   = errors.New("link_lease_expired: Home must renew the link lease")
	ErrLinkLeaseMissing   = errors.New("link_lease_missing: no link lease is installed; install a lease signed by Home first")
	ErrLinkLeaseReadback  = errors.New("link_lease_readback: the kernel peer set does not hold the leased peer with the lease's timeout")
)

// FederationLinkLease is Home's signed lease: it keeps the peer admitted in
// the kernel until notAfter, at most 24 hours. issuedAt is truncated to
// milliseconds; its Unix milliseconds are the lease's version.
type FederationLinkLease struct {
	Schema      string        `json:"schema"`
	StackID     string        `json:"stackId"`
	FabricRef   string        `json:"fabricRef"`
	BindingHash string        `json:"bindingHash"`
	IssuedAt    string        `json:"issuedAt"`
	NotAfter    string        `json:"notAfter"`
	Signature   LinkSignature `json:"signature"`
}

// SigningBytes is the canonical JSON of the lease with its signature zeroed.
func (l FederationLinkLease) SigningBytes() ([]byte, error) {
	l.Signature = LinkSignature{}
	return resolvedplan.CanonicalJSON(l)
}

// LinkLeaseSignResult is the result of `federation link lease sign`.
type LinkLeaseSignResult struct {
	FabricRef string          `json:"fabricRef"`
	IssuedAt  string          `json:"issuedAt"`
	NotAfter  string          `json:"notAfter"`
	Lease     json.RawMessage `json:"lease"`
}

// LinkLeaseInstallResult is the result of `federation link lease install`.
// Kernel is "installed" when the kernel link holds the lease, or "pending-apply"
// when the link is not up and the next Apply creates it from the custody.
type LinkLeaseInstallResult struct {
	FabricRef      string `json:"fabricRef"`
	IssuedAt       string `json:"issuedAt"`
	NotAfter       string `json:"notAfter"`
	Kernel         string `json:"kernel"`
	TimeoutSeconds int64  `json:"timeoutSeconds"`
}

// holdsBinding reports whether the custody was bound for exactly this binding,
// or for the same link under another StackSpec. A StackSpec change that leaves
// the link alone (an application that moves to the other server) carries its
// binding over: the binding hash changes and the link contract hash does not.
// Both servers cannot take such a change at one moment, so neither can bind
// again in between.
func (c federationLinkCustody) holdsBinding(bindingHash, linkContractHash string) bool {
	return c.BindingHash == bindingHash || (c.LinkContractHash != "" && c.LinkContractHash == linkContractHash)
}

// boundLinkCustody is this node's custody of the binding in its Inventory.
func boundLinkCustody(root string, id linkLocalIdentity, binding *LinkBinding) (federationLinkCustody, error) {
	record, err := loadFederationLinkCustody(root, id, binding.FabricRef)
	if errors.Is(err, os.ErrNotExist) {
		return federationLinkCustody{}, ErrLinkNotBound
	}
	if err != nil {
		return federationLinkCustody{}, err
	}
	if record.StackID != binding.StackID || !record.holdsBinding(binding.BindingHash, binding.LinkContractHash) || record.CustodyAttestationRef != binding.CustodyAttestationRef {
		return federationLinkCustody{}, fmt.Errorf("%w: the custody belongs to another binding", ErrLinkNotBound)
	}
	return record, nil
}

// peerPinCurrent is Home's check of the bound member's pin: pinned for the
// custody's stack and peer, not revoked, the bound member key not among the
// revoked keys, and still the pinned key. Pin errors pass through.
func peerPinCurrent(root string, record federationLinkCustody) error {
	pin, err := fleetmember.ReadMemberKeyPin(root, record.Peer.NodeRef)
	if err != nil {
		return err
	}
	if pin.StackID != record.StackID || pin.Member.SiteRef != record.Peer.SiteRef || pin.Member.NodeRef != record.Peer.NodeRef {
		return fmt.Errorf("%w: node %s is pinned for another StackInstance or Site", fleetmember.ErrMemberKeyPinned, record.Peer.NodeRef)
	}
	if pin.State == fleetmember.MemberKeyRevoked || slices.Contains(pin.RevokedKeyIDs, record.Peer.MemberKeyID) {
		return fmt.Errorf("%w: node %s", fleetmember.ErrMemberRevoked, record.Peer.NodeRef)
	}
	if pin.KeyID != record.Peer.MemberKeyID {
		return fmt.Errorf("%w: node %s is pinned to key %s, the link to %s", fleetmember.ErrMemberKeyPinned, record.Peer.NodeRef, pin.KeyID, record.Peer.MemberKeyID)
	}
	return nil
}

// peerStillAdmitted is the pin check of lease install and Apply: any pin
// that no longer admits the bound member key is member_revoked.
func peerStillAdmitted(root string, record federationLinkCustody) error {
	err := peerPinCurrent(root, record)
	if err == nil || errors.Is(err, fleetmember.ErrMemberRevoked) {
		return err
	}
	return fmt.Errorf("%w: the pin no longer carries the bound member key: %v", fleetmember.ErrMemberRevoked, err)
}

// SignLease signs a lease for the bound link of binding, valid for validFor
// (2 minutes to 24 hours). Only Home signs, under the pin lock, and only
// while the pin of the bound member still carries the bound member key.
func (o *OSFederationLinkOperations) SignLease(binding *LinkBinding, validFor time.Duration, now time.Time) (LinkLeaseSignResult, error) {
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return LinkLeaseSignResult{}, err
	}
	if id.siteKind != "home" {
		return LinkLeaseSignResult{}, fmt.Errorf("%w: only Home signs a link lease", ErrLinkCustodyUnavailable)
	}
	if _, _, err := resolveLinkBinding(binding, id); err != nil {
		return LinkLeaseSignResult{}, err
	}
	if validFor < FederationLinkLeaseMin || validFor > FederationLinkLeaseMax {
		return LinkLeaseSignResult{}, ErrLinkLeaseWindow
	}
	releasePins, err := lockLinkMemberPins(o.root)
	if err != nil {
		return LinkLeaseSignResult{}, err
	}
	defer releasePins()
	record, err := boundLinkCustody(o.root, id, binding)
	if err != nil {
		return LinkLeaseSignResult{}, err
	}
	if err := peerPinCurrent(o.root, record); err != nil {
		return LinkLeaseSignResult{}, err
	}
	issued := now.UTC().Truncate(time.Millisecond)
	lease := FederationLinkLease{
		Schema: federationLinkLeaseSchema, StackID: record.StackID, FabricRef: record.FabricRef, BindingHash: record.BindingHash,
		IssuedAt: issued.Format(time.RFC3339Nano), NotAfter: issued.Add(validFor).Format(time.RFC3339Nano),
	}
	signing, err := lease.SigningBytes()
	if err != nil {
		return LinkLeaseSignResult{}, err
	}
	signature, err := localevidence.SignOwnerFederationLinkLease(o.root, signing)
	if err != nil {
		return LinkLeaseSignResult{}, err
	}
	lease.Signature = LinkSignature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value}
	raw, err := resolvedplan.CanonicalJSON(lease)
	if err != nil {
		return LinkLeaseSignResult{}, err
	}
	return LinkLeaseSignResult{FabricRef: lease.FabricRef, IssuedAt: lease.IssuedAt, NotAfter: lease.NotAfter, Lease: raw}, nil
}

// InstallLease installs Home's lease on this node (design 4.3). On Home it
// takes the pin lock, then the link lock; every check runs under the link
// lock, in the order of brief S1b item 8. When the link is active and its guard
// table exists, one nft transaction replaces the peer element with the lease's
// timeout and a readback proves it; otherwise only the custody records the
// lease for the next Apply, because the kernel may still hold the previous
// peer's key. The custody is written only after every check and a good
// readback, so a refused lease changes nothing on disk. now is the time of the
// call; the checks advance it by the time spent waiting for the locks.
//
// With the lease stored, an active link follows it: its relay gets the new end,
// and a link that did not come back after a restart of this node, because its
// lease had ended or its clock never reports to be synchronized, comes back as
// the last Apply left it.
func (o *OSFederationLinkOperations) InstallLease(ctx context.Context, binding *LinkBinding, raw []byte, now time.Time) (LinkLeaseInstallResult, error) {
	result, record, err := o.storeLease(ctx, binding, raw, now)
	if err != nil || !record.Activated {
		return result, err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.followLease(ctx, record, result.Kernel == "installed"); err != nil {
		slog.Warn("the lease is installed, but the link is not up with it; run stackkit apply", "reason", err)
		result.Kernel, result.TimeoutSeconds = "pending-apply", 0
	} else if result.Kernel != "installed" {
		notAfter, err := exactFederationLinkTime(result.NotAfter)
		if err != nil {
			return LinkLeaseInstallResult{}, err
		}
		result.Kernel, result.TimeoutSeconds = "installed", leaseKernelTimeout(notAfter, time.Now())
	}
	return result, nil
}

// followLease takes an active link along with its new lease: an open one gets a
// relay with the new end, a closed one is brought back. guarded says that the
// guard already holds the lease.
func (o *OSFederationLinkOperations) followLease(ctx context.Context, record federationLinkCustody, guarded bool) error {
	// A boot unit that is still trying ends here, so what follows is this
	// call's alone.
	if err := o.haltLinkBoot(ctx, false); err != nil {
		return err
	}
	up, err := o.linkUp(ctx, WireGuardFabricInterface(record.FabricRef))
	if err != nil {
		return err
	}
	if up && guarded {
		return o.extendRelay(ctx, record)
	}
	return o.reopenLink(ctx)
}

// storeLease checks the lease, renews the peer element of an open link with it
// and stores it.
func (o *OSFederationLinkOperations) storeLease(ctx context.Context, binding *LinkBinding, raw []byte, now time.Time) (LinkLeaseInstallResult, federationLinkCustody, error) {
	refuse := func(err error) (LinkLeaseInstallResult, federationLinkCustody, error) {
		return LinkLeaseInstallResult{}, federationLinkCustody{}, err
	}
	start := time.Now()
	id, err := loadLinkLocalIdentity(o.root)
	if err != nil {
		return refuse(err)
	}
	if _, _, err := resolveLinkBinding(binding, id); err != nil {
		return refuse(err)
	}
	if id.siteKind == "home" {
		releasePins, err := lockLinkMemberPins(o.root)
		if err != nil {
			return refuse(err)
		}
		defer releasePins()
	}
	release, err := lockFederationLink(o.root, binding.FabricRef)
	if err != nil {
		return refuse(err)
	}
	defer release()
	// Every check and the kernel timeout run at the time after the locks.
	now = now.Add(time.Since(start))
	record, err := boundLinkCustody(o.root, id, binding)
	if err != nil {
		return refuse(err)
	}
	lease, issued, notAfter, err := o.admitLease(id, record, binding, raw, now)
	if err != nil {
		return refuse(err)
	}
	result := LinkLeaseInstallResult{FabricRef: record.FabricRef, IssuedAt: lease.IssuedAt, NotAfter: lease.NotAfter, Kernel: "pending-apply"}
	name := WireGuardFabricInterface(record.FabricRef)
	table, err := o.nftTableExists(ctx, name)
	if err != nil {
		return refuse(err)
	}
	if table && record.Activated {
		timeout := leaseKernelTimeout(notAfter, now)
		if err := o.replacePeerElement(ctx, name, record.Peer.Address, timeout); err != nil {
			return refuse(err)
		}
		result.Kernel, result.TimeoutSeconds = "installed", timeout
	}
	record.Lease = federationLinkLease{IssuedAt: lease.IssuedAt, NotAfter: lease.NotAfter}
	record.LastInstalledLeaseIssuedAt = issued.Format(time.RFC3339Nano)
	if err := writeFederationLinkCustody(o.root, id, record); err != nil {
		return refuse(err)
	}
	return result, record, nil
}

// admitLease runs the install checks in order: shape, signature by the
// pinned Home key, binding, window, (Home) the member pin, future, replay,
// time left. binding is the one of this node's Inventory that the custody was
// already proven to hold: while a carried-over binding waits for this node's
// Apply, Home may name it or the one the custody still names.
func (o *OSFederationLinkOperations) admitLease(id linkLocalIdentity, record federationLinkCustody, binding *LinkBinding, raw []byte, now time.Time) (FederationLinkLease, time.Time, time.Time, error) {
	fail := func(err error) (FederationLinkLease, time.Time, time.Time, error) {
		return FederationLinkLease{}, time.Time{}, time.Time{}, err
	}
	lease, issued, notAfter, signing, err := decodeLinkLease(raw)
	if err != nil {
		return fail(err)
	}
	if err := o.verifyLeaseSignature(id, signing, lease.Signature); err != nil {
		return fail(fmt.Errorf("%w: %v", ErrLinkLeaseSignature, err))
	}
	if lease.StackID != record.StackID || lease.FabricRef != record.FabricRef ||
		(lease.BindingHash != record.BindingHash && lease.BindingHash != binding.BindingHash) {
		return fail(ErrLinkLeaseBinding)
	}
	if window := notAfter.Sub(issued); window < FederationLinkLeaseMin || window > FederationLinkLeaseMax {
		return fail(ErrLinkLeaseWindow)
	}
	if id.siteKind == "home" {
		if err := peerStillAdmitted(o.root, record); err != nil {
			return fail(err)
		}
	}
	if issued.After(now.Add(federationLinkLeaseAhead)) {
		return fail(ErrLinkLeaseFuture)
	}
	if record.LastInstalledLeaseIssuedAt != "" {
		last, err := exactFederationLinkTime(record.LastInstalledLeaseIssuedAt)
		if err != nil || !issued.After(last) {
			return fail(ErrLinkLeaseReplayed)
		}
	}
	if notAfter.Sub(now) < federationLinkLeaseFloor {
		return fail(fmt.Errorf("%w: installation requires at least 60 seconds remaining", ErrLinkLeaseExpired))
	}
	return lease, issued, notAfter, nil
}

// decodeLinkLease is the shape check: strict decode within 64 KiB, the
// schema, canonical times with issuedAt in whole milliseconds, and an Owner
// signature. It returns the lease, its times and its signing bytes.
func decodeLinkLease(raw []byte) (lease FederationLinkLease, issued, notAfter time.Time, signing []byte, err error) {
	if err := decodeFederationLinkDocument(raw, &lease); err != nil {
		return lease, issued, notAfter, nil, fmt.Errorf("%w: %v", ErrLinkLeaseInvalid, err)
	}
	issued, issuedErr := exactFederationLinkTime(lease.IssuedAt)
	notAfter, notAfterErr := exactFederationLinkTime(lease.NotAfter)
	if lease.Schema != federationLinkLeaseSchema || issuedErr != nil || notAfterErr != nil || !issued.Equal(issued.Truncate(time.Millisecond)) ||
		lease.Signature.OwnerRef == "" || lease.Signature.KeyID == "" || lease.Signature.Value == "" {
		return lease, issued, notAfter, nil, ErrLinkLeaseInvalid
	}
	if signing, err = lease.SigningBytes(); err != nil {
		return lease, issued, notAfter, nil, ErrLinkLeaseInvalid
	}
	return lease, issued, notAfter, signing, nil
}

// verifyLeaseSignature checks the lease under the Home Owner key: on Home its
// own, on the Cloud the key it pinned at join.
func (o *OSFederationLinkOperations) verifyLeaseSignature(id linkLocalIdentity, signing []byte, signature LinkSignature) error {
	owner := localevidence.OwnerPolicyStateSignature{OwnerRef: signature.OwnerRef, KeyID: signature.KeyID, Value: signature.Value}
	if id.siteKind == "home" {
		return localevidence.VerifyOwnerFederationLinkLease(o.root, signing, owner)
	}
	public, err := id.pinnedHomeKey()
	if err != nil {
		return err
	}
	return localevidence.VerifyOwnerFederationLinkLeaseByPinnedOwner(signing, owner, id.verifier.OwnerRef, id.verifier.KeyID, public)
}

// leaseKernelTimeout is T = min(notAfter - now, 24 h) in whole seconds.
func leaseKernelTimeout(notAfter, now time.Time) int64 {
	return int64(min(notAfter.Sub(now), FederationLinkLeaseMax) / time.Second)
}

// replacePeerElement flushes the peer set and adds the peer with timeout in
// one nft transaction, then reads back exactly that element with expires in
// [timeout - 5, timeout].
func (o *OSFederationLinkOperations) replacePeerElement(ctx context.Context, name, peer string, timeout int64) error {
	set := func(fields map[string]any) map[string]any {
		fields["family"], fields["table"], fields["name"] = "inet", name, "peer"
		return fields
	}
	transaction, err := json.Marshal(map[string]any{"nftables": []map[string]any{
		{"flush": map[string]any{"set": set(map[string]any{})}},
		{"add": map[string]any{"element": set(map[string]any{"elem": []any{map[string]any{"elem": map[string]any{"val": peer, "timeout": timeout}}}})}},
	}})
	if err != nil {
		return err
	}
	if _, err := o.run(ctx, transaction, "nft", "-j", "-f", "-"); err != nil {
		return err
	}
	raw, err := o.run(ctx, nil, "nft", "-j", "list", "set", "inet", name, "peer")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrLinkLeaseReadback, err)
	}
	expires, err := leasedPeerExpiry(raw, name, peer)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrLinkLeaseReadback, err)
	}
	if expires < timeout-federationLinkLeaseReadbackSlack || expires > timeout {
		return fmt.Errorf("%w: the element expires in %d s, the lease asked for %d s", ErrLinkLeaseReadback, expires, timeout)
	}
	return nil
}

// leasedPeerExpiry reads `nft -j list set inet <iface> peer`: exactly one set
// named peer holding exactly one element, the peer. It returns the element's
// expires, which is 0 for one that never does. nft lists no timeout of an
// element when it equals the set's own, so its absence says nothing.
func leasedPeerExpiry(raw []byte, name, peer string) (int64, error) {
	var listing struct {
		Objects []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return 0, fmt.Errorf("the peer set cannot be read: %w", err)
	}
	var sets []json.RawMessage
	for _, object := range listing.Objects {
		if set, ok := object["set"]; ok {
			sets = append(sets, set)
		}
	}
	if len(sets) != 1 {
		return 0, errors.New("the peer set cannot be read back")
	}
	var fields struct {
		Family   string `json:"family"`
		Name     string `json:"name"`
		Table    string `json:"table"`
		Elements []struct {
			Elem struct {
				Val     string `json:"val"`
				Expires int64  `json:"expires"`
			} `json:"elem"`
		} `json:"elem"`
	}
	if err := json.Unmarshal(sets[0], &fields); err != nil || fields.Family != "inet" || fields.Name != "peer" || fields.Table != name {
		return 0, errors.New("the peer set cannot be read back")
	}
	if len(fields.Elements) != 1 || fields.Elements[0].Elem.Val != peer {
		return 0, errors.New("the peer set does not hold exactly the leased peer")
	}
	return fields.Elements[0].Elem.Expires, nil
}

// leaseInForce is the lease check of Apply and Verify: a lease is installed
// and has not ended.
func leaseInForce(record federationLinkCustody, now time.Time) (time.Time, error) {
	if record.Lease == (federationLinkLease{}) {
		return time.Time{}, ErrLinkLeaseMissing
	}
	notAfter, err := exactFederationLinkTime(record.Lease.NotAfter)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %v", ErrLinkCustodyInvalid, err)
	}
	if !now.Before(notAfter) {
		return time.Time{}, fmt.Errorf("%w: the lease has ended", ErrLinkLeaseExpired)
	}
	return notAfter, nil
}

// leaseGuardTimeout is the guard's set timeout in Apply: the lease must have
// at least 60 s left; T = min(notAfter - now, 24 h).
func leaseGuardTimeout(record federationLinkCustody, now time.Time) (time.Duration, error) {
	notAfter, err := leaseInForce(record, now)
	if err != nil {
		return 0, err
	}
	if notAfter.Sub(now) < federationLinkLeaseFloor {
		return 0, fmt.Errorf("%w: bringing the link up requires at least 60 seconds remaining", ErrLinkLeaseExpired)
	}
	return time.Duration(leaseKernelTimeout(notAfter, now)) * time.Second, nil
}

// sameLinkBinding reports two custody records of one bound link that differ
// at most in lease, activation and signature.
func sameLinkBinding(a, b federationLinkCustody) bool {
	for _, record := range []*federationLinkCustody{&a, &b} {
		record.Lease, record.LastInstalledLeaseIssuedAt, record.Activated, record.Signature = federationLinkLease{}, "", false, LinkSignature{}
	}
	return reflect.DeepEqual(a, b)
}
