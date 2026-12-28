package releaseindex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
)

const (
	AppUpdateQualificationSchemaVersion      = "stackkit.app-update-qualification/v1"
	AppUpdateQualificationIndexSchemaVersion = "stackkit.app-update-qualification-index/v1"
	AppReleasesPointerSchemaVersion          = "stackkit.application-releases-pointer/v1"

	QualificationModeStandard      = "standard"
	QualificationModeAdvancedGuard = "advanced_guard"

	AppReleasesFeedWorkflowRef            = "kombify/kombify-StackKits/.github/workflows/application-releases-feed.yml@refs/heads/main"
	RackKVMQualificationWorkflowRef       = "kombify/kombify-StackKits/.github/workflows/rack-kvm-compat.yml@refs/heads/main"
	RuntimeWindowQualificationWorkflowRef = "kombify/kombify-StackKits/.github/workflows/runtime-scenario-window.yml@refs/heads/main"

	DefaultQualificationBaseURL = "https://assets.kombify.io/stackkits/applications/qualifications"
)

var (
	prefixedSHA256Pattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	gitCommitSHAPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	positiveDigitsPattern = regexp.MustCompile(`^[1-9][0-9]*$`)
	// The receipt schema, R2 uploader and Homelab appreleases use the same runtime ID.
	qualificationModuleID = regexp.MustCompile(`^stackkits-[a-z0-9]+(-[a-z0-9]+)*-runtime$`)
	safePathSegment       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

func validQualificationModule(module string) bool {
	return safePathSegment.MatchString(module) && qualificationModuleID.MatchString(module)
}

// AppUpdateQualificationReceipt matches schemas/stackkit-app-update-qualification-v1.schema.json.
type AppUpdateQualificationReceipt struct {
	SchemaVersion             string `json:"schemaVersion"`
	Mode                      string `json:"mode"`
	WorkflowRepo              string `json:"workflow_repo"`
	WorkflowRef               string `json:"workflow_ref"`
	WorkflowRunID             string `json:"workflow_run_id"`
	RunAttempt                int    `json:"run_attempt"`
	ProducingRunID            string `json:"producing_run_id"`
	RackJob                   string `json:"rack_job"`
	ArtifactDigest            string `json:"artifact_digest"`
	SourceSHA                 string `json:"source_sha"`
	Module                    string `json:"module"`
	OldTag                    string `json:"old_tag"`
	OldPlatformManifestDigest string `json:"old_platform_manifest_digest"`
	NewTag                    string `json:"new_tag"`
	NewPlatformManifestDigest string `json:"new_platform_manifest_digest"`
	TargetIndexDigest         string `json:"target_index_digest"`
	PlatformArch              string `json:"platform_arch"`
	Kit                       string `json:"kit"`
	OSPin                     string `json:"os_pin"`
	CLISHA256                 string `json:"cli_sha256"`
	GuardVersion              string `json:"guard_version"`
	VerifierPolicySHA256      string `json:"verifier_policy_sha256"`
	UpgradeOK                 bool   `json:"upgrade_ok"`
	FailureInjectedRollbackOK bool   `json:"failure_injected_rollback_ok"`
	DataPreservedOK           bool   `json:"data_preserved_ok"`
	IssuedAt                  string `json:"issued_at"`
	ExpiresAt                 string `json:"expires_at"`
}

// AppUpdateQualificationIndex matches schemas/stackkit-app-update-qualification-index-v1.schema.json.
type AppUpdateQualificationIndex struct {
	SchemaVersion string                             `json:"schemaVersion"`
	Sequence      uint64                             `json:"sequence"`
	GeneratedAt   string                             `json:"generatedAt"`
	V1FeedSHA256  string                             `json:"v1FeedSha256"`
	Entries       []AppUpdateQualificationIndexEntry `json:"entries"`
}

// AppUpdateQualificationIndexEntry represents one verified receipt in the companion index.
type AppUpdateQualificationIndexEntry struct {
	ReceiptURL                string `json:"receipt_url"`
	ReceiptSHA256             string `json:"receipt_sha256"`
	BundleSHA256              string `json:"bundle_sha256"`
	Mode                      string `json:"mode"`
	Module                    string `json:"module"`
	Kit                       string `json:"kit"`
	OSPin                     string `json:"os_pin"`
	PlatformArch              string `json:"platform_arch"`
	TargetIndexDigest         string `json:"target_index_digest"`
	OldPlatformManifestDigest string `json:"old_platform_manifest_digest"`
	NewPlatformManifestDigest string `json:"new_platform_manifest_digest"`
	GuardVersion              string `json:"guard_version"`
	ExpiresAt                 string `json:"expires_at"`
}

// VerifiedQualificationRecord pairs an offline-verified receipt with its raw
// receipt and bundle digests and canonical publication URL.
type VerifiedQualificationRecord struct {
	Receipt       AppUpdateQualificationReceipt
	ReceiptSHA256 string
	BundleSHA256  string
	ReceiptURL    string
}

// Validate enforces the schema and proof invariants of a qualification receipt.
func (r AppUpdateQualificationReceipt) Validate(now time.Time) error {
	if r.SchemaVersion != AppUpdateQualificationSchemaVersion {
		return fmt.Errorf("qualification receipt schemaVersion %q is unsupported", r.SchemaVersion)
	}
	if r.Mode != QualificationModeStandard && r.Mode != QualificationModeAdvancedGuard {
		return fmt.Errorf("qualification receipt mode %q is unsupported", r.Mode)
	}
	if r.WorkflowRepo != previewCandidateRepository {
		return fmt.Errorf("qualification receipt workflow_repo %q is not trusted", r.WorkflowRepo)
	}
	if r.WorkflowRef != "refs/heads/main" {
		return fmt.Errorf("qualification receipt workflow_ref %q must be refs/heads/main", r.WorkflowRef)
	}
	if !positiveDigitsPattern.MatchString(r.WorkflowRunID) || r.RunAttempt < 1 {
		return errors.New("qualification receipt workflow_run_id and run_attempt must be positive")
	}
	if !positiveDigitsPattern.MatchString(r.ProducingRunID) || strings.TrimSpace(r.RackJob) == "" {
		return errors.New("qualification receipt producing_run_id and rack_job are required")
	}
	if !gitCommitSHAPattern.MatchString(r.SourceSHA) {
		return errors.New("qualification receipt source_sha must be a 40-char lowercase commit SHA")
	}
	if !validQualificationModule(r.Module) {
		return errors.New("qualification receipt module must be a complete catalog runtime ID")
	}
	for label, value := range map[string]string{
		"old_tag":       r.OldTag,
		"new_tag":       r.NewTag,
		"platform_arch": r.PlatformArch,
		"kit":           r.Kit,
		"os_pin":        r.OSPin,
	} {
		if strings.TrimSpace(value) == "" || strings.Contains(value, "..") || strings.ContainsAny(value, "\\\x00\r\n") {
			return fmt.Errorf("qualification receipt %s %q is invalid", label, value)
		}
	}
	for label, digest := range map[string]string{
		"artifact_digest":              r.ArtifactDigest,
		"old_platform_manifest_digest": r.OldPlatformManifestDigest,
		"new_platform_manifest_digest": r.NewPlatformManifestDigest,
		"target_index_digest":          r.TargetIndexDigest,
		"cli_sha256":                   r.CLISHA256,
		"verifier_policy_sha256":       r.VerifierPolicySHA256,
	} {
		if !prefixedSHA256Pattern.MatchString(digest) {
			return fmt.Errorf("qualification receipt %s %q is not a canonical sha256 digest", label, digest)
		}
	}
	if r.Mode == QualificationModeAdvancedGuard && strings.TrimSpace(r.GuardVersion) == "" {
		return errors.New("advanced_guard qualification receipt requires guard_version")
	}
	if !r.UpgradeOK || !r.FailureInjectedRollbackOK || !r.DataPreservedOK {
		return errors.New("qualification receipt requires upgrade_ok, failure_injected_rollback_ok, and data_preserved_ok to be true")
	}
	issuedAt, err := time.Parse(time.RFC3339, r.IssuedAt)
	if err != nil {
		return fmt.Errorf("qualification receipt issued_at: %w", err)
	}
	expiresAt, err := time.Parse(time.RFC3339, r.ExpiresAt)
	if err != nil {
		return fmt.Errorf("qualification receipt expires_at: %w", err)
	}
	if !expiresAt.After(issuedAt) {
		return errors.New("qualification receipt expires_at must be after issued_at")
	}
	if !now.IsZero() && !now.Before(expiresAt) {
		return fmt.Errorf("qualification receipt expired at %s", r.ExpiresAt)
	}
	return nil
}

// Validate enforces the schema and integrity invariants of a qualification index.
func (idx AppUpdateQualificationIndex) Validate() error {
	if idx.SchemaVersion != AppUpdateQualificationIndexSchemaVersion {
		return fmt.Errorf("qualification index schemaVersion %q is unsupported", idx.SchemaVersion)
	}
	if idx.Sequence < 1 {
		return errors.New("qualification index sequence must be >= 1")
	}
	if _, err := time.Parse(time.RFC3339, idx.GeneratedAt); err != nil {
		return fmt.Errorf("qualification index generatedAt: %w", err)
	}
	if !prefixedSHA256Pattern.MatchString(idx.V1FeedSHA256) {
		return errors.New("qualification index v1FeedSha256 must be a canonical sha256 digest")
	}
	for i, entry := range idx.Entries {
		if !strings.HasPrefix(entry.ReceiptURL, "https://") {
			return fmt.Errorf("entries[%d]: receipt_url must use https://", i)
		}
		if entry.Mode != QualificationModeStandard && entry.Mode != QualificationModeAdvancedGuard {
			return fmt.Errorf("entries[%d]: unsupported mode %q", i, entry.Mode)
		}
		for field, digest := range map[string]string{
			"receipt_sha256":               entry.ReceiptSHA256,
			"bundle_sha256":                entry.BundleSHA256,
			"target_index_digest":          entry.TargetIndexDigest,
			"old_platform_manifest_digest": entry.OldPlatformManifestDigest,
			"new_platform_manifest_digest": entry.NewPlatformManifestDigest,
		} {
			if !prefixedSHA256Pattern.MatchString(digest) {
				return fmt.Errorf("entries[%d]: %s is not a canonical sha256 digest", i, field)
			}
		}
		if _, err := time.Parse(time.RFC3339, entry.ExpiresAt); err != nil {
			return fmt.Errorf("entries[%d]: expires_at: %w", i, err)
		}
	}
	return nil
}

func (verifier SigstoreVerifier) internalWorkflowTrustPolicy() (*previewCandidateTrustPolicy, []string, error) {
	trust := mustLoadReleaseTrustPolicy().PreviewCandidate
	if trust == nil || trust.SchemaVersion != "stackkit.preview-candidate-trust/v1" || trust.VerificationMode != "github-rfc3161" || trust.SourceRepositoryIdentifier != "1129956899" || trust.SourceRepositoryOwnerIdentifier != "249091777" || trust.SourceRepositoryVisibilityAtSigning != "internal" || len(trust.SigstoreTrustedRootDocumentSHA256) == 0 {
		return nil, nil, errors.New("explicit reviewed internal workflow trust policy required")
	}
	rootDigests := verifier.trustedRootDocumentSHA256
	if len(rootDigests) == 0 {
		rootDigests = trust.SigstoreTrustedRootDocumentSHA256
	}
	return trust, rootDigests, nil
}

// VerifyApplicationReleasesFeed offline-verifies an attested application releases feed
// signed by kombify/kombify-StackKits/.github/workflows/application-releases-feed.yml@refs/heads/main
// on a GitHub-hosted runner.
func (verifier SigstoreVerifier) VerifyApplicationReleasesFeed(
	ctx context.Context,
	trustedRootJSON []byte,
	feedJSON []byte,
	bundleJSONL []byte,
	subjectName string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(feedJSON) == 0 || len(bundleJSONL) == 0 {
		return errors.New("application releases feed and attestation bundle are required")
	}
	if subjectName == "" {
		subjectName = "feed.json"
	}
	if path.Base(subjectName) != subjectName {
		return fmt.Errorf("application releases feed subject %q must be a base filename", subjectName)
	}
	trust, rootDigests, err := verifier.internalWorkflowTrustPolicy()
	if err != nil {
		return err
	}
	roots, err := selectTrustedRootDocuments(trustedRootJSON, rootDigests)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(feedJSON)
	digestHex := hex.EncodeToString(sum[:])
	identity := "https://github.com/" + AppReleasesFeedWorkflowRef
	return verifyBundle(
		ctx,
		roots,
		bundleJSONL,
		sum[:],
		GitHubOIDCIssuer,
		identity,
		subjectName,
		GitHubAttestationPredicate,
		digestHex,
		"application releases feed",
		bundleVerificationPolicy{
			mode: trust.VerificationMode,
			extensions: certificate.Extensions{
				BuildSignerURI:                      identity,
				RunnerEnvironment:                   "github-hosted",
				SourceRepositoryURI:                 "https://github.com/" + previewCandidateRepository,
				SourceRepositoryRef:                 "refs/heads/main",
				BuildConfigURI:                      identity,
				SourceRepositoryVisibilityAtSigning: trust.SourceRepositoryVisibilityAtSigning,
				SourceRepositoryIdentifier:          trust.SourceRepositoryIdentifier,
				SourceRepositoryOwnerIdentifier:     trust.SourceRepositoryOwnerIdentifier,
			},
		},
	)
}

// VerifyQualificationIndex offline-verifies a signed companion qualification-index-v1.json
// produced by application-releases-feed.yml on a GitHub-hosted runner.
func (verifier SigstoreVerifier) VerifyQualificationIndex(
	ctx context.Context,
	trustedRootJSON []byte,
	indexJSON []byte,
	bundleJSONL []byte,
	subjectName string,
) (AppUpdateQualificationIndex, error) {
	if err := ctx.Err(); err != nil {
		return AppUpdateQualificationIndex{}, err
	}
	if len(indexJSON) == 0 || len(bundleJSONL) == 0 {
		return AppUpdateQualificationIndex{}, errors.New("qualification index and attestation bundle are required")
	}
	if subjectName == "" {
		subjectName = "qualification-index-v1.json"
	}
	if path.Base(subjectName) != subjectName {
		return AppUpdateQualificationIndex{}, fmt.Errorf("qualification index subject %q must be a base filename", subjectName)
	}
	trust, rootDigests, err := verifier.internalWorkflowTrustPolicy()
	if err != nil {
		return AppUpdateQualificationIndex{}, err
	}
	roots, err := selectTrustedRootDocuments(trustedRootJSON, rootDigests)
	if err != nil {
		return AppUpdateQualificationIndex{}, err
	}
	sum := sha256.Sum256(indexJSON)
	digestHex := hex.EncodeToString(sum[:])
	identity := "https://github.com/" + AppReleasesFeedWorkflowRef
	if err := verifyBundle(
		ctx,
		roots,
		bundleJSONL,
		sum[:],
		GitHubOIDCIssuer,
		identity,
		subjectName,
		GitHubAttestationPredicate,
		digestHex,
		"qualification index",
		bundleVerificationPolicy{
			mode: trust.VerificationMode,
			extensions: certificate.Extensions{
				BuildSignerURI:                      identity,
				RunnerEnvironment:                   "github-hosted",
				SourceRepositoryURI:                 "https://github.com/" + previewCandidateRepository,
				SourceRepositoryRef:                 "refs/heads/main",
				BuildConfigURI:                      identity,
				SourceRepositoryVisibilityAtSigning: trust.SourceRepositoryVisibilityAtSigning,
				SourceRepositoryIdentifier:          trust.SourceRepositoryIdentifier,
				SourceRepositoryOwnerIdentifier:     trust.SourceRepositoryOwnerIdentifier,
			},
		},
	); err != nil {
		return AppUpdateQualificationIndex{}, err
	}
	var idx AppUpdateQualificationIndex
	if err := decodePreviewCandidateJSON(indexJSON, &idx); err != nil {
		return AppUpdateQualificationIndex{}, fmt.Errorf("decode qualification index: %w", err)
	}
	if err := idx.Validate(); err != nil {
		return AppUpdateQualificationIndex{}, err
	}
	return idx, nil
}

// VerifyQualificationReceipt offline-verifies a renewable immutable qualification receipt
// signed by the mode-matching hosted workflow signer (rack-kvm-compat.yml for standard,
// runtime-scenario-window.yml for advanced_guard).
func (verifier SigstoreVerifier) VerifyQualificationReceipt(
	ctx context.Context,
	trustedRootJSON []byte,
	receiptJSON []byte,
	bundleJSONL []byte,
	subjectName string,
	now time.Time,
) (VerifiedQualificationRecord, error) {
	if err := ctx.Err(); err != nil {
		return VerifiedQualificationRecord{}, err
	}
	if len(receiptJSON) == 0 || len(bundleJSONL) == 0 {
		return VerifiedQualificationRecord{}, errors.New("qualification receipt and attestation bundle are required")
	}
	var receipt AppUpdateQualificationReceipt
	if err := decodePreviewCandidateJSON(receiptJSON, &receipt); err != nil {
		return VerifiedQualificationRecord{}, fmt.Errorf("decode qualification receipt: %w", err)
	}
	if err := receipt.Validate(now); err != nil {
		return VerifiedQualificationRecord{}, err
	}
	var expectedWorkflowRef string
	switch receipt.Mode {
	case QualificationModeStandard:
		expectedWorkflowRef = RackKVMQualificationWorkflowRef
	case QualificationModeAdvancedGuard:
		expectedWorkflowRef = RuntimeWindowQualificationWorkflowRef
	default:
		return VerifiedQualificationRecord{}, fmt.Errorf("unsupported qualification mode %q", receipt.Mode)
	}
	sum := sha256.Sum256(receiptJSON)
	receiptHex := hex.EncodeToString(sum[:])
	bundleSum := sha256.Sum256(bundleJSONL)
	bundleHex := hex.EncodeToString(bundleSum[:])
	if subjectName == "" {
		subjectName = receiptHex + ".json"
	}
	if path.Base(subjectName) != subjectName {
		return VerifiedQualificationRecord{}, fmt.Errorf("qualification receipt subject %q must be a base filename", subjectName)
	}
	trust, rootDigests, err := verifier.internalWorkflowTrustPolicy()
	if err != nil {
		return VerifiedQualificationRecord{}, err
	}
	roots, err := selectTrustedRootDocuments(trustedRootJSON, rootDigests)
	if err != nil {
		return VerifiedQualificationRecord{}, err
	}
	identity := "https://github.com/" + expectedWorkflowRef
	runInvocation := "https://github.com/" + previewCandidateRepository + "/actions/runs/" + receipt.WorkflowRunID + "/attempts/" + strconv.Itoa(receipt.RunAttempt)
	if err := verifyBundle(
		ctx,
		roots,
		bundleJSONL,
		sum[:],
		GitHubOIDCIssuer,
		identity,
		subjectName,
		GitHubAttestationPredicate,
		receiptHex,
		"qualification receipt",
		bundleVerificationPolicy{
			mode: trust.VerificationMode,
			extensions: certificate.Extensions{
				BuildSignerURI:                      identity,
				RunnerEnvironment:                   "github-hosted",
				SourceRepositoryURI:                 "https://github.com/" + previewCandidateRepository,
				SourceRepositoryRef:                 "refs/heads/main",
				BuildConfigURI:                      identity,
				RunInvocationURI:                    runInvocation,
				SourceRepositoryVisibilityAtSigning: trust.SourceRepositoryVisibilityAtSigning,
				SourceRepositoryIdentifier:          trust.SourceRepositoryIdentifier,
				SourceRepositoryOwnerIdentifier:     trust.SourceRepositoryOwnerIdentifier,
			},
		},
	); err != nil {
		return VerifiedQualificationRecord{}, err
	}
	receiptDigest := "sha256:" + receiptHex
	receiptURL, err := QualificationReceiptURL(DefaultQualificationBaseURL, receipt, receiptDigest)
	if err != nil {
		return VerifiedQualificationRecord{}, err
	}
	return VerifiedQualificationRecord{
		Receipt:       receipt,
		ReceiptSHA256: receiptDigest,
		BundleSHA256:  "sha256:" + bundleHex,
		ReceiptURL:    receiptURL,
	}, nil
}

// QualificationReceiptURL builds the collision-free renewable immutable URL for a receipt.
// All path segments are colon-free for GitHub artifact and cross-OS compatibility.
func QualificationReceiptURL(baseURL string, receipt AppUpdateQualificationReceipt, receiptSHA256 string) (string, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasPrefix(baseURL, "https://") {
		return "", fmt.Errorf("qualification base URL %q must use https://", baseURL)
	}
	archSlug := strings.ReplaceAll(strings.TrimSpace(receipt.PlatformArch), "/", "-")
	newHex, err := stripSHA256Prefix(receipt.NewPlatformManifestDigest)
	if err != nil {
		return "", fmt.Errorf("new_platform_manifest_digest: %w", err)
	}
	oldHex, err := stripSHA256Prefix(receipt.OldPlatformManifestDigest)
	if err != nil {
		return "", fmt.Errorf("old_platform_manifest_digest: %w", err)
	}
	receiptHex, err := stripSHA256Prefix(receiptSHA256)
	if err != nil {
		return "", fmt.Errorf("receipt_sha256: %w", err)
	}
	segments := []string{
		receipt.Module,
		receipt.Mode,
		receipt.Kit,
		receipt.OSPin,
		archSlug,
		newHex,
		oldHex,
		receiptHex + ".json",
	}
	for _, seg := range segments {
		if !safePathSegment.MatchString(seg) || strings.Contains(seg, "..") {
			return "", fmt.Errorf("unsafe qualification URL path segment %q", seg)
		}
	}
	return baseURL + "/" + strings.Join(segments, "/"), nil
}

func stripSHA256Prefix(digest string) (string, error) {
	if !prefixedSHA256Pattern.MatchString(digest) {
		return "", fmt.Errorf("digest %q must match sha256:<64-hex>", digest)
	}
	return strings.TrimPrefix(digest, "sha256:"), nil
}

// BuildQualificationIndex assembles a deterministic, validated companion index bound
// to the exact bytes of the published V1 feed.
func BuildQualificationIndex(
	sequence uint64,
	generatedAt time.Time,
	v1FeedBytes []byte,
	records []VerifiedQualificationRecord,
) (AppUpdateQualificationIndex, error) {
	if sequence < 1 {
		return AppUpdateQualificationIndex{}, errors.New("qualification index sequence must be >= 1")
	}
	if len(v1FeedBytes) == 0 {
		return AppUpdateQualificationIndex{}, errors.New("v1 feed bytes are required to bind qualification index")
	}
	generatedAt = generatedAt.UTC()
	feedSum := sha256.Sum256(v1FeedBytes)
	seen := make(map[string]struct{}, len(records))
	entries := make([]AppUpdateQualificationIndexEntry, 0, len(records))
	for _, rec := range records {
		if err := rec.Receipt.Validate(generatedAt); err != nil {
			continue
		}
		receiptURL := rec.ReceiptURL
		if receiptURL == "" {
			var err error
			receiptURL, err = QualificationReceiptURL(DefaultQualificationBaseURL, rec.Receipt, rec.ReceiptSHA256)
			if err != nil {
				return AppUpdateQualificationIndex{}, err
			}
		}
		entry := AppUpdateQualificationIndexEntry{
			ReceiptURL:                receiptURL,
			ReceiptSHA256:             rec.ReceiptSHA256,
			BundleSHA256:              rec.BundleSHA256,
			Mode:                      rec.Receipt.Mode,
			Module:                    rec.Receipt.Module,
			Kit:                       rec.Receipt.Kit,
			OSPin:                     rec.Receipt.OSPin,
			PlatformArch:              rec.Receipt.PlatformArch,
			TargetIndexDigest:         rec.Receipt.TargetIndexDigest,
			OldPlatformManifestDigest: rec.Receipt.OldPlatformManifestDigest,
			NewPlatformManifestDigest: rec.Receipt.NewPlatformManifestDigest,
			GuardVersion:              rec.Receipt.GuardVersion,
			ExpiresAt:                 rec.Receipt.ExpiresAt,
		}
		dedupKey := strings.Join([]string{
			entry.Mode, entry.Module, entry.Kit, entry.OSPin, entry.PlatformArch,
			entry.TargetIndexDigest, entry.OldPlatformManifestDigest, entry.NewPlatformManifestDigest,
			entry.GuardVersion, entry.ReceiptSHA256,
		}, "\x00")
		if _, dup := seen[dedupKey]; dup {
			continue
		}
		seen[dedupKey] = struct{}{}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		for _, pair := range [][2]string{
			{a.Module, b.Module},
			{a.Mode, b.Mode},
			{a.Kit, b.Kit},
			{a.OSPin, b.OSPin},
			{a.PlatformArch, b.PlatformArch},
			{a.TargetIndexDigest, b.TargetIndexDigest},
			{a.OldPlatformManifestDigest, b.OldPlatformManifestDigest},
			{a.NewPlatformManifestDigest, b.NewPlatformManifestDigest},
			{a.GuardVersion, b.GuardVersion},
			{a.ReceiptSHA256, b.ReceiptSHA256},
		} {
			if pair[0] != pair[1] {
				return pair[0] < pair[1]
			}
		}
		return false
	})
	idx := AppUpdateQualificationIndex{
		SchemaVersion: AppUpdateQualificationIndexSchemaVersion,
		Sequence:      sequence,
		GeneratedAt:   generatedAt.Format(time.RFC3339),
		V1FeedSHA256:  "sha256:" + hex.EncodeToString(feedSum[:]),
		Entries:       entries,
	}
	if err := idx.Validate(); err != nil {
		return AppUpdateQualificationIndex{}, err
	}
	return idx, nil
}

// CandidateAllPlatformsQualified returns true ONLY when every platform declared in
// platforms has an unexpired verified qualification entry matching module,
// targetIndexDigest, platform_arch, and the exact per-platform new manifest digest.
// This enforces conservative V1 candidates[].tested semantics on multi-arch images.
func CandidateAllPlatformsQualified(
	index AppUpdateQualificationIndex,
	module string,
	targetIndexDigest string,
	platforms map[string]string,
	now time.Time,
) bool {
	if len(platforms) == 0 || !validQualificationModule(module) || !prefixedSHA256Pattern.MatchString(targetIndexDigest) {
		return false
	}
	for arch, manifestDigest := range platforms {
		if !prefixedSHA256Pattern.MatchString(manifestDigest) {
			return false
		}
		matched := false
		for _, entry := range index.Entries {
			if entry.Module != module ||
				entry.TargetIndexDigest != targetIndexDigest ||
				entry.PlatformArch != arch ||
				entry.NewPlatformManifestDigest != manifestDigest {
				continue
			}
			expiresAt, err := time.Parse(time.RFC3339, entry.ExpiresAt)
			if err != nil || !now.Before(expiresAt) {
				continue
			}
			matched = true
			break
		}
		if !matched {
			return false
		}
	}
	return true
}
