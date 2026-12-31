package architecturev2

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/contracts/runtimeapply"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
)

// RetainedApplyRecord is the part of a persisted Apply result that names what
// was applied. It is read by field, so a result written by any release stays
// readable, and it is untrusted until the caller has verified the owner's
// signature over the exact bytes ResultHash addresses.
type RetainedApplyRecord struct {
	Binding               generationartifact.PlanBinding
	ManifestHash          string
	GenerationReceiptHash string
	ResultHash            string
	AppliedAt             time.Time
	Workloads             []AppliedWorkloadIdentity
	artifactSetHash       string
	requestDigest         string
}

// RetainedArtifact is one generated file of a signed Apply with its content.
type RetainedArtifact struct {
	ID, Path, Kind, Format, Mode, SHA256 string
	ExecutionClass, OwnerKind            string
	ModuleRef, UnitRef, InstanceRef      string
	OutputRef                            string
	SiteRefs, NodeRefs                   []string
	Content                              []byte
}

// RetainedApply is the last state this node was brought to: the signed result
// plus every generated file it bound, byte for byte. It reads neither the
// StackSpec nor the output directory and needs no compiler, so it does not age
// with a release. It never authorizes an Apply.
type RetainedApply struct {
	RetainedApplyRecord
	KitSlug    string
	OutputRoot string
	// OffsiteTargetSites are the Sites the Apply bound to an off-site backup
	// target.
	OffsiteTargetSites []string
	artifacts          []RetainedArtifact
}

// Artifacts returns a defensive copy of the generated files.
func (a RetainedApply) Artifacts() []RetainedArtifact {
	result := slices.Clone(a.artifacts)
	for index := range result {
		result[index].SiteRefs = slices.Clone(result[index].SiteRefs)
		result[index].NodeRefs = slices.Clone(result[index].NodeRefs)
		result[index].Content = slices.Clone(result[index].Content)
	}
	return result
}

// RequestDigest addresses the applied runtime request, and with it the records
// a removal of this Apply left.
func (r RetainedApplyRecord) RequestDigest() string { return r.requestDigest }

// PlacesWorkload reports whether this Apply ran the application on the node.
func (r RetainedApplyRecord) PlacesWorkload(workloadRef, nodeRef string) bool {
	return slices.ContainsFunc(r.Workloads, func(workload AppliedWorkloadIdentity) bool {
		return workload.WorkloadRef == workloadRef && slices.ContainsFunc(workload.Placements, func(placement AppliedWorkloadPlacement) bool {
			return placement.NodeRef == nodeRef
		})
	})
}

// InspectRetainedApplyRecord reads the identity of one persisted Apply result.
func InspectRetainedApplyRecord(signedResult []byte) (RetainedApplyRecord, error) {
	var envelope struct {
		APIVersion            string                         `json:"apiVersion"`
		Kind                  string                         `json:"kind"`
		Binding               generationartifact.PlanBinding `json:"binding"`
		ManifestHash          string                         `json:"manifestHash"`
		GenerationReceiptHash string                         `json:"generationReceiptHash"`
		ArtifactSetHash       string                         `json:"artifactSetHash"`
		SharedRequestDigest   string                         `json:"sharedRequestDigest"`
		AppliedAt             string                         `json:"appliedAt"`
		AppliedWorkloads      []AppliedWorkloadIdentity      `json:"appliedWorkloads"`
	}
	if err := json.Unmarshal(signedResult, &envelope); err != nil {
		return RetainedApplyRecord{}, fmt.Errorf("decode retained Apply result: %w", err)
	}
	if envelope.APIVersion != verifiedApplyResultAPIVersion || envelope.Kind != verifiedApplyResultKind {
		return RetainedApplyRecord{}, errors.New("retained Apply result has an unsupported contract")
	}
	at, err := time.Parse(time.RFC3339Nano, envelope.AppliedAt)
	if err != nil || at.IsZero() {
		return RetainedApplyRecord{}, errors.New("retained Apply result has no Apply time")
	}
	for _, hash := range []string{envelope.ManifestHash, envelope.GenerationReceiptHash, envelope.ArtifactSetHash} {
		if !validApplySHA256(hash) {
			return RetainedApplyRecord{}, errors.New("retained Apply result does not name its exact generation")
		}
	}
	digest := sha256.Sum256(signedResult)
	return RetainedApplyRecord{
		Binding: envelope.Binding, ManifestHash: envelope.ManifestHash,
		GenerationReceiptHash: envelope.GenerationReceiptHash,
		ResultHash:            "sha256:" + hex.EncodeToString(digest[:]), AppliedAt: at.UTC(),
		Workloads:       cloneAppliedWorkloadIdentities(envelope.AppliedWorkloads),
		artifactSetHash: envelope.ArtifactSetHash, requestDigest: envelope.SharedRequestDigest,
	}, nil
}

// LoadRetainedApply opens the generated files the Apply kept beside its result.
// Their set hash is part of the signed result, so nothing else in the capsule
// has to be understood or trusted.
func (j *ProductApplyFileJournal) LoadRetainedApply(ctx context.Context, record RetainedApplyRecord) (RetainedApply, error) {
	if !validApplySHA256(record.requestDigest) {
		return RetainedApply{}, errors.New("retained Apply result keeps no copy of its generated files")
	}
	_, data, err := j.readProductApplyRecovery(ctx, record.requestDigest)
	if err != nil {
		return RetainedApply{}, err
	}
	var capsule struct {
		OutputRoot string `json:"output_root"`
		Request    struct {
			Artifacts []applyArtifactSnapshot `json:"artifacts"`
		} `json:"request"`
	}
	if err := json.Unmarshal(data, &capsule); err != nil {
		return RetainedApply{}, fmt.Errorf("decode the generated files of the retained Apply: %w", err)
	}
	setHash, err := hashApplyArtifactSet(capsule.Request.Artifacts)
	if err != nil {
		return RetainedApply{}, fmt.Errorf("verify the generated files of the retained Apply: %w", err)
	}
	if setHash != record.artifactSetHash {
		return RetainedApply{}, errors.New("the generated files of the retained Apply differ from its signed result")
	}
	result := RetainedApply{RetainedApplyRecord: record, artifacts: make([]RetainedArtifact, 0, len(capsule.Request.Artifacts))}
	for _, artifact := range capsule.Request.Artifacts {
		result.artifacts = append(result.artifacts, RetainedArtifact{
			ID: artifact.ID, Path: artifact.Path, Kind: artifact.Kind, Format: artifact.Format, Mode: artifact.Mode, SHA256: artifact.SHA256,
			ExecutionClass: artifact.ExecutionClass, OwnerKind: artifact.OwnerKind,
			ModuleRef: artifact.ModuleRef, UnitRef: artifact.UnitRef, InstanceRef: artifact.InstanceRef, OutputRef: artifact.OutputRef,
			SiteRefs: artifact.SiteRefs, NodeRefs: artifact.NodeRefs, Content: artifact.Content,
		})
	}
	if err := result.readSignedPlan(); err != nil {
		return RetainedApply{}, err
	}
	if capsule.OutputRoot != result.OutputRoot {
		return RetainedApply{}, errors.New("the retained Apply names another output root than its signed plan")
	}
	return result, nil
}

// ApplyUnfinishedSince reports an Apply that wrote its journal after the given
// Apply and neither completed nor was rolled back. It reads the records by
// field, so one written by any release counts.
func (j *ProductApplyFileJournal) ApplyUnfinishedSince(ctx context.Context, applied time.Time) (unfinished bool, returnErr error) {
	err := j.eachUnfinishedApplySince(ctx, applied, func(string, []string) (bool, error) {
		unfinished = true
		return false, nil
	})
	return unfinished, err
}

// ChangedSince reports an Apply that began to change this server after the
// given one and was not rolled back, also one that ended: without a signed
// result of its own, nobody stated what it left.
//
// The journal names the last Apply that began and the records before it, so
// neither the clock nor the time of a file decides, and an Apply by a release
// that keeps no such note is still seen. A server whose Applies all come from
// such a release is judged by the time of its records; the given Apply's own
// records are not a later one, they end after its time.
func (j *ProductApplyFileJournal) ChangedSince(ctx context.Context, apply RetainedApplyRecord) (bool, error) {
	var standing string
	if err := j.inspectApplyJournal(ctx, func(transaction *confinedfs.Transaction) error {
		last, err := readLastApplyNote(transaction)
		if err != nil {
			return err
		}
		standing, err = last.standing(transaction)
		return err
	}); err != nil {
		return false, err
	}
	if standing != "" {
		return standing != apply.requestDigest, nil
	}
	stepsOf := map[string][]string{}
	if err := j.eachApplySince(ctx, apply.AppliedAt, func(record productApplyRecord) (bool, error) {
		if record.state != runtimeapply.OperationCompensated {
			stepsOf[record.requestDigest] = record.steps
		}
		return true, nil
	}); err != nil {
		return false, err
	}
	var own func(digest string)
	own = func(digest string) {
		steps := stepsOf[digest]
		delete(stepsOf, digest)
		for _, step := range steps {
			own(step)
		}
	}
	own(apply.requestDigest)
	return len(stepsOf) != 0, nil
}

// UnfinishedApplyPlacesWorkload reports whether an Apply that wrote its journal
// after the given one, and neither completed nor was rolled back, was to run
// the application on the node. An unfinished Apply whose request is unreadable
// is an error: it cannot be shown to have left the application alone.
//
// An Apply also journals its runtime operations as records of their own, names
// them as its steps, and keeps the request for all of them. Such a record has no
// request to read; it is answered only by an unfinished Apply whose request was
// read here.
func (j *ProductApplyFileJournal) UnfinishedApplyPlacesWorkload(ctx context.Context, applied time.Time, workloadRef, nodeRef string) (bool, error) {
	var requests []string
	stepsOf := map[string][]string{}
	if err := j.eachUnfinishedApplySince(ctx, applied, func(requestDigest string, steps []string) (bool, error) {
		requests = append(requests, requestDigest)
		stepsOf[requestDigest] = steps
		return true, nil
	}); err != nil {
		return false, err
	}
	answered := map[string]bool{}
	var answer func(digest string)
	answer = func(digest string) {
		if !answered[digest] {
			answered[digest] = true
			for _, step := range stepsOf[digest] {
				answer(step)
			}
		}
	}
	var withoutRequest []string
	for _, digest := range requests {
		_, data, err := j.readProductApplyRecovery(ctx, digest)
		if errors.Is(err, errProductApplyRecoveryAbsent) {
			withoutRequest = append(withoutRequest, digest)
			continue
		}
		if err != nil {
			return false, fmt.Errorf("read the request of an unfinished Apply: %w", err)
		}
		var capsule struct {
			Shared struct {
				RequestDigest  string `json:"request_digest"`
				RuntimeTargets []struct {
					WorkloadRef string   `json:"workload_ref"`
					NodeRefs    []string `json:"node_refs"`
				} `json:"runtime_targets"`
			} `json:"shared_request"`
		}
		if err := json.Unmarshal(data, &capsule); err != nil || capsule.Shared.RequestDigest != digest {
			return false, errors.Join(errors.New("the request of an unfinished Apply is unreadable"), err)
		}
		for _, target := range capsule.Shared.RuntimeTargets {
			if target.WorkloadRef == workloadRef && slices.Contains(target.NodeRefs, nodeRef) {
				return true, nil
			}
		}
		answer(digest)
	}
	for _, digest := range withoutRequest {
		if !answered[digest] {
			return false, fmt.Errorf("read the request of an unfinished Apply: %w", errProductApplyRecoveryAbsent)
		}
	}
	return false, nil
}

// eachUnfinishedApplySince visits the request digest and the step digests of
// every unfinished Apply record until visit returns false.
func (j *ProductApplyFileJournal) eachUnfinishedApplySince(ctx context.Context, applied time.Time, visit func(requestDigest string, steps []string) (bool, error)) error {
	return j.eachApplySince(ctx, applied, func(record productApplyRecord) (bool, error) {
		if record.state == runtimeapply.OperationCompleted || record.state == runtimeapply.OperationCompensated {
			return true, nil
		}
		return visit(record.requestDigest, record.steps)
	})
}

type productApplyRecord struct {
	requestDigest string
	steps         []string
	state         runtimeapply.OperationState
}

// eachApplySince visits every Apply record written after applied until visit
// returns false.
func (j *ProductApplyFileJournal) eachApplySince(ctx context.Context, applied time.Time, visit func(productApplyRecord) (bool, error)) error {
	return j.inspectApplyJournal(ctx, func(transaction *confinedfs.Transaction) error {
		entries, err := applyRecords(transaction)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.Info.ModTime().After(applied) {
				continue
			}
			record, err := readProductApplyRecord(transaction, entry.Path)
			if err != nil {
				return err
			}
			if more, err := visit(record); err != nil || !more {
				return err
			}
		}
		return nil
	})
}

// applyRecords are the records of every Apply the journal keeps, without the
// requests stored beside them.
func applyRecords(transaction *confinedfs.Transaction) ([]confinedfs.TreeEntry, error) {
	entries, err := transaction.Walk(productApplyJournalRoot)
	if err != nil {
		return nil, fmt.Errorf("read the Product Apply journal: %w", err)
	}
	return slices.DeleteFunc(entries, func(entry confinedfs.TreeEntry) bool {
		return path.Dir(entry.Path) != productApplyJournalRoot || !entry.Info.Mode().IsRegular() ||
			!strings.HasSuffix(entry.Path, ".json") || strings.HasSuffix(entry.Path, ".recovery.json")
	}), nil
}

// applyRecordName is the start of the content address a record is stored under;
// 64 bits tell the records of one server apart.
func applyRecordName(recordPath string) string {
	name := strings.TrimSuffix(path.Base(recordPath), ".json")
	return name[:min(len(name), 16)]
}

func applyRecordNames(transaction *confinedfs.Transaction) ([]string, error) {
	entries, err := applyRecords(transaction)
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = applyRecordName(entry.Path)
	}
	return names, err
}

// inspectApplyJournal reads an existing journal; a server without one has
// nothing to read.
func (j *ProductApplyFileJournal) inspectApplyJournal(ctx context.Context, read func(*confinedfs.Transaction) error) (returnErr error) {
	if err := validateProductApplyJournalContext(ctx); err != nil {
		return err
	}
	j.mu.RLock()
	defer j.mu.RUnlock()
	if j.root == nil {
		return errors.New("Product Apply journal is closed")
	}
	transaction, err := j.root.BeginTransaction()
	if err != nil {
		return fmt.Errorf("begin Product Apply journal inspection: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, transaction.Close()) }()
	if exists, _, err := transaction.Exists(productApplyJournalRoot); err != nil || !exists {
		return err
	}
	return read(transaction)
}

// readProductApplyRecord reads one record by field, so one written by any
// release counts.
func readProductApplyRecord(transaction *confinedfs.Transaction, recordPath string) (productApplyRecord, error) {
	data, _, err := transaction.ReadStable(recordPath)
	if err != nil {
		return productApplyRecord{}, fmt.Errorf("read Product Apply journal record: %w", err)
	}
	var record struct {
		Operation struct {
			ParentRequestDigest string `json:"parent_request_digest"`
			Steps               []struct {
				RequestDigest string `json:"request_digest"`
			} `json:"steps"`
		} `json:"operation"`
		Snapshot struct {
			State runtimeapply.OperationState `json:"state"`
		} `json:"snapshot"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return productApplyRecord{}, fmt.Errorf("decode Product Apply journal record: %w", err)
	}
	steps := make([]string, len(record.Operation.Steps))
	for i, step := range record.Operation.Steps {
		steps[i] = step.RequestDigest
	}
	return productApplyRecord{requestDigest: record.Operation.ParentRequestDigest, steps: steps, state: record.Snapshot.State}, nil
}

// readSignedPlan takes the kit, the output root and the off-site targets from
// the plan inside the signed file set; the capsule's own output root is not
// signed.
func (a *RetainedApply) readSignedPlan() error {
	for _, artifact := range a.artifacts {
		// The Terramate stack graph belongs to the plan too.
		if artifact.OwnerKind != "plan" || artifact.ID != "resolved-plan" {
			continue
		}
		var plan struct {
			PlanHash string `json:"planHash"`
			Kit      struct {
				Slug string `json:"slug"`
			} `json:"kit"`
			Generation struct {
				OutputRoot string `json:"outputRoot"`
			} `json:"generation"`
			OffsiteTargets map[string]map[string]json.RawMessage `json:"externalBackupTargetBindings"`
		}
		if err := json.Unmarshal(artifact.Content, &plan); err != nil {
			return fmt.Errorf("read the plan of the retained Apply: %w", err)
		}
		if plan.PlanHash != a.Binding.PlanHash || plan.Generation.OutputRoot == "" {
			return errors.New("the plan of the retained Apply differs from its signed result or names no output root")
		}
		a.KitSlug, a.OutputRoot = plan.Kit.Slug, plan.Generation.OutputRoot
		for site, targets := range plan.OffsiteTargets {
			if len(targets) != 0 {
				a.OffsiteTargetSites = append(a.OffsiteTargetSites, site)
			}
		}
		slices.Sort(a.OffsiteTargetSites)
		return nil
	}
	return errors.New("the retained Apply keeps no plan")
}
