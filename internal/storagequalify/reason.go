package storagequalify

// ReasonCode names why a decision came out the way it did. Every refusal
// carries one; ReasonQualified is the only code of a pass.
type ReasonCode string

const (
	// ReasonQualified is the code of an admitted placement or a passed
	// qualification.
	ReasonQualified ReasonCode = "qualified"

	// Placement.
	ReasonUnknownTarget         ReasonCode = "unknown-target-type"
	ReasonUnknownClass          ReasonCode = "unknown-data-class"
	ReasonUnknownApp            ReasonCode = "unknown-app"
	ReasonSystemOnRemote        ReasonCode = "system-on-remote-storage"
	ReasonDatabaseOnRemote      ReasonCode = "database-on-remote-storage"
	ReasonUnsupportedPair       ReasonCode = "unsupported-combination"
	ReasonMountNotQualified     ReasonCode = "mount-not-qualified"
	ReasonMountOtherProtocol    ReasonCode = "mount-qualified-for-other-protocol"
	ReasonMountAccessTooNarrow  ReasonCode = "mount-access-below-class-need"
	ReasonBucketNotQualified    ReasonCode = "bucket-not-qualified"
	ReasonQualificationMismatch ReasonCode = "qualification-for-other-target"

	// NAS trust boundary.
	ReasonNASProtocol          ReasonCode = "nas-protocol-unsupported"
	ReasonNASIncomplete        ReasonCode = "nas-mount-incomplete"
	ReasonNASEndpointUnknown   ReasonCode = "nas-endpoint-unverified"
	ReasonNASEndpointNotLAN    ReasonCode = "nas-endpoint-not-lan"
	ReasonNASAuthUnknown       ReasonCode = "nas-auth-unverified"
	ReasonNASAuthContradiction ReasonCode = "nas-auth-contradicts-options"
	ReasonNASAnonymousWrite    ReasonCode = "nas-anonymous-writable"
	ReasonNASInlineSecret      ReasonCode = "nas-secret-in-mount-options"
	ReasonNASInsecureProtocol  ReasonCode = "nas-insecure-protocol-version"
	ReasonNASNotBootSafe       ReasonCode = "nas-mount-not-boot-safe"
	ReasonNASAccessNeed        ReasonCode = "nas-access-need-unknown"

	// NAS probes.
	ReasonProbeMissing      ReasonCode = "probe-missing"
	ReasonNASAccessProbe    ReasonCode = "nas-access-probe-failed"
	ReasonNASAccessMismatch ReasonCode = "nas-access-mismatch"
	ReasonNASRemount        ReasonCode = "nas-remount-failed"
	ReasonNASBootBlocked    ReasonCode = "nas-outage-blocks-boot"
	ReasonNASOutage         ReasonCode = "nas-outage-undetected"
	ReasonNASLatency        ReasonCode = "nas-latency-out-of-bounds"

	// S3 backup target.
	ReasonS3Endpoint         ReasonCode = "s3-endpoint-invalid"
	ReasonS3NotTLS           ReasonCode = "s3-endpoint-not-tls"
	ReasonS3Scope            ReasonCode = "s3-scope-missing"
	ReasonS3Encryption       ReasonCode = "s3-encryption-not-owner-only"
	ReasonS3ProbeWrite       ReasonCode = "s3-probe-write-failed"
	ReasonS3ProbeRead        ReasonCode = "s3-probe-read-failed"
	ReasonS3ProbeMismatch    ReasonCode = "s3-probe-checksum-mismatch"
	ReasonS3ProbeCleanup     ReasonCode = "s3-probe-cleanup-failed"
	ReasonS3ProbeEntropy     ReasonCode = "s3-probe-entropy-unavailable"
	ReasonS3ProbeOutsideName ReasonCode = "s3-probe-key-outside-scope"

	// Independence.
	ReasonRAIDNotACopy      ReasonCode = "raid-redundancy-is-not-a-copy"
	ReasonSharedBacking     ReasonCode = "shared-backing"
	ReasonBackingUnverified ReasonCode = "backing-identity-unverified"
)

// Check is one step of a qualification and how it ended.
type Check struct {
	Name   string     `json:"name"`
	Passed bool       `json:"passed"`
	Reason ReasonCode `json:"reason,omitempty"`
	Detail string     `json:"detail,omitempty"`
}

// Access is what a class of data needs from its storage, or what a mount was
// found to give.
type Access string

const (
	// AccessReadOnly is reading what is already there.
	AccessReadOnly Access = "read-only"
	// AccessReadWrite is reading and adding or changing.
	AccessReadWrite Access = "read-write"
)

// covers reports whether an access that was verified is enough for a need.
// An unknown value on either side covers nothing.
func (a Access) covers(need Access) bool {
	switch need {
	case AccessReadOnly:
		return a == AccessReadOnly || a == AccessReadWrite
	case AccessReadWrite:
		return a == AccessReadWrite
	default:
		return false
	}
}
