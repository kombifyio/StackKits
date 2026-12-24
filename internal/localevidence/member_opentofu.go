package localevidence

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// The Cloud member of a Modern Homelab runs its own OpenTofu and Terramate
// roots. It holds no Owner key, so both secrets of a root come from its member
// evidence key: the state encryption key by HKDF under its own domain, and the
// ownership receipts under a signing domain of their own. Neither domain is
// used anywhere else, and both bind the StackInstance and the exact member
// tuple, so a key or a receipt of one member never fits another one.
const (
	memberOpenTofuStateKeyDomain = "stackkit.member-custodied-opentofu-state-key/v1\x00"
	memberOpenTofuRootDomain     = "stackkit.member-opentofu-root/v1\x00"
)

// OpenTofuRootRecord names the closed set of local ownership records of
// OpenTofu roots. A member signature covers the record kind.
type OpenTofuRootRecord string

const (
	OpenTofuRootPreparation  OpenTofuRootRecord = "root-preparation"
	OpenTofuAdoptionRegistry OpenTofuRootRecord = "adoption-registry"
)

func (r OpenTofuRootRecord) validate() error {
	switch r {
	case OpenTofuRootPreparation, OpenTofuAdoptionRegistry:
		return nil
	}
	return fmt.Errorf("localevidence: %q is not an OpenTofu root record", string(r))
}

// SignLocalOpenTofuRoot signs one canonical ownership record of this
// workspace's OpenTofu roots. With Owner custody it is SignOwnerExecutorState,
// byte for byte; a Fleet member signs with its member evidence key under the
// member OpenTofu root domain.
func SignLocalOpenTofuRoot(workspaceRoot string, record OpenTofuRootRecord, canonical []byte) (OwnerExecutorStateSignature, error) {
	if err := record.validate(); err != nil {
		return OwnerExecutorStateSignature{}, err
	}
	key, member, err := memberOpenTofuKey(workspaceRoot)
	if err != nil {
		return OwnerExecutorStateSignature{}, err
	}
	if !member {
		return SignOwnerExecutorState(workspaceRoot, canonical)
	}
	if len(canonical) == 0 {
		return OwnerExecutorStateSignature{}, errors.New("localevidence: an OpenTofu root record requires content")
	}
	signature, err := signMember(key, memberOpenTofuRootDomain, memberOpenTofuContext(key, string(record), string(canonical)))
	if err != nil {
		return OwnerExecutorStateSignature{}, err
	}
	return OwnerExecutorStateSignature{OwnerRef: MemberLocalOwnerRef(key.Binding), KeyID: signature.KeyID, Value: signature.Value}, nil
}

// VerifyLocalOpenTofuRoot verifies a record SignLocalOpenTofuRoot wrote on
// this workspace. An Owner record never verifies on a member and a member
// record never verifies on an Owner workspace.
func VerifyLocalOpenTofuRoot(workspaceRoot string, record OpenTofuRootRecord, canonical []byte, signature OwnerExecutorStateSignature) error {
	if err := record.validate(); err != nil {
		return err
	}
	key, member, err := memberOpenTofuKey(workspaceRoot)
	if err != nil {
		return err
	}
	if !member {
		return VerifyOwnerExecutorState(workspaceRoot, canonical, signature)
	}
	if len(canonical) == 0 || signature.OwnerRef != MemberLocalOwnerRef(key.Binding) || signature.KeyID != key.KeyID {
		return errors.New("localevidence: OpenTofu root record is not signed by this member's key")
	}
	return verifyMember(memberOpenTofuRootDomain, memberOpenTofuContext(key, string(record), string(canonical)),
		MemberEvidenceSignature{KeyID: signature.KeyID, Value: signature.Value}, key.Public())
}

// memberOpenTofuStateKey derives the state encryption key of one portable root
// from the member evidence key. The caller clears the returned key.
func memberOpenTofuStateKey(key MemberEvidenceKey, portableRoot string) ([]byte, error) {
	seed := key.private.Seed()
	defer clear(seed)
	info := memberOpenTofuStateKeyDomain + string(memberOpenTofuContext(key, portableRoot))
	derived, err := hkdf.Key(sha256.New, seed, []byte(memberOpenTofuStateKeyDomain), info, sha256.Size)
	if err != nil {
		return nil, fmt.Errorf("localevidence: derive the member OpenTofu state key: %w", err)
	}
	return derived, nil
}

// memberOpenTofuKey returns the member evidence key when this workspace is a
// Fleet member. Owner custody decides first, so an Owner workspace never reads
// a member key. A member without its evidence key, or with the key of another
// StackInstance or member tuple, is an error and never an Owner fallback.
func memberOpenTofuKey(workspaceRoot string) (MemberEvidenceKey, bool, error) {
	member, err := IsFleetMember(workspaceRoot)
	if err != nil || !member {
		return MemberEvidenceKey{}, false, err
	}
	raw, err := ReadMemberCustody(workspaceRoot)
	if err != nil {
		return MemberEvidenceKey{}, false, fmt.Errorf("localevidence: read member custody for OpenTofu roots: %w", err)
	}
	var custody struct {
		StackID string       `json:"stackId"`
		Binding LocalBinding `json:"localBinding"`
	}
	if err := json.Unmarshal(raw, &custody); err != nil {
		return MemberEvidenceKey{}, false, fmt.Errorf("localevidence: decode member custody for OpenTofu roots: %w", err)
	}
	key, err := LoadMemberEvidenceKey(workspaceRoot)
	if err != nil {
		return MemberEvidenceKey{}, false, fmt.Errorf("localevidence: load the member evidence key for OpenTofu roots: %w", err)
	}
	if strings.TrimSpace(custody.StackID) == "" || key.StackID != custody.StackID || key.Binding != custody.Binding {
		return MemberEvidenceKey{}, false, errors.New("localevidence: the member evidence key belongs to another StackInstance or member tuple than this workspace's member custody")
	}
	return key, true, nil
}

// memberOpenTofuContext frames the StackInstance, the member tuple and the
// given fields with their lengths, so no two different inputs share one
// encoding.
func memberOpenTofuContext(key MemberEvidenceKey, fields ...string) []byte {
	var framed []byte
	for _, field := range append([]string{key.StackID, key.Binding.SiteRef, key.Binding.NodeRef, key.Binding.ChannelRef}, fields...) {
		framed = binary.BigEndian.AppendUint64(framed, uint64(len(field)))
		framed = append(framed, field...)
	}
	return framed
}
