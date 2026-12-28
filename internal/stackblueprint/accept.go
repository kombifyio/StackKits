package stackblueprint

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

// LockPath retains what the household accepted, beside the native StackSpec.
const LockPath = ".stackkit/blueprint-lock.json"

// ErrStaleApproval means something the approval covers has changed.
var ErrStaleApproval = errors.New("the approval no longer matches this preview. Nothing was written. Review stackkit blueprint preview again")

var errOriginalBlueprint = fmt.Errorf("preview and accept the originally approved blueprint before updating %s", LockPath)

// Lock is the local record of the last accepted import. It keeps the source as
// it was read, so a later version can be compared against the same original.
type Lock struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	CLIVersion string `json:"cliVersion"`
	// CatalogDigest is the catalog the home's own choices were accepted in. The
	// source may come from an older one.
	CatalogDigest        string      `json:"catalogDigest"`
	Source               LockSource  `json:"source"`
	Publication          *Provenance `json:"publication,omitempty"`
	Approval             Approval    `json:"approval"`
	Binding              Binding     `json:"binding"`
	Omitted              []string    `json:"omitted"`
	Overrides            []Override  `json:"overrides"`
	MaterializedDefaults []string    `json:"materializedDefaults,omitempty"`
}

// LockSource is the unchanged source document with its frozen defaults.
type LockSource struct {
	SourceRef
	Document Blueprint `json:"document"`
}

// Override is one value the household keeps against the blueprint.
type Override struct {
	Path      string   `json:"path"`
	From      []string `json:"from,omitempty"`
	Home      any      `json:"home,omitempty"`
	Blueprint any      `json:"blueprint,omitempty"`
}

const (
	lockAPIVersion         = "stackkit.blueprint-lock/v2"
	publicationLockVersion = "stackkit.blueprint-lock/v3"
	maxLockBytes           = 16 * MaxBytes
)

func decodeLock(data []byte, original *Blueprint) (*Lock, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%s is not UTF-8", LockPath)
	}
	scan := json.NewDecoder(bytes.NewReader(data))
	scan.UseNumber()
	nodes := 0
	if err := scanBoundedJSON(scan, 1, &nodes, MaxDepth+4, 4*MaxNodes); err != nil {
		return nil, fmt.Errorf("read %s: %w", LockPath, err)
	}
	if _, err := scan.Token(); err != io.EOF {
		return nil, fmt.Errorf("%s requires exactly one JSON document", LockPath)
	}
	var lock Lock
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&lock); err != nil {
		return nil, fmt.Errorf("read %s: %w", LockPath, err)
	}
	if lock.Kind != "BlueprintLock" || !catalogDigest.MatchString(lock.CatalogDigest) {
		return nil, fmt.Errorf("%s has no valid import identity", LockPath)
	}
	checksum, err := resolvedplan.CanonicalSHA256(lock.Approval.Binds)
	if err != nil || checksum != lock.Approval.Digest {
		return nil, fmt.Errorf("%s has an inconsistent approval", LockPath)
	}
	bindingHash, err := resolvedplan.CanonicalSHA256(lock.Binding)
	if err != nil || bindingHash != lock.Approval.Binds["binding"] {
		return nil, fmt.Errorf("%s no longer matches the approved local decisions", LockPath)
	}
	switch lock.APIVersion {
	case "stackkit.blueprint-lock/v1":
		// The first lock format stored only the original's digest. Upgrade
		// on explicit acceptance of that same document, never by guessing
		// the ancestor from an update or the locally edited StackSpec.
		if original == nil || lock.Source.Digest != "" {
			return nil, fmt.Errorf("%s needs the originally accepted blueprint to upgrade", LockPath)
		}
		ref, err := sourceRef(*original)
		if err != nil || ref.Digest != lock.Approval.Binds["blueprint"] || ref.CatalogDigest != lock.CatalogDigest {
			return nil, errOriginalBlueprint
		}
		lock.Source = LockSource{SourceRef: ref, Document: *original}
	case lockAPIVersion, publicationLockVersion:
		// Locks from before target binding have neither identity. Once
		// present, the target and the local merge decisions travel together.
		binds := lock.Approval.Binds
		if binds["target"] != "" || binds["localChoices"] != "" {
			choices, err := localChoicesDigest(lock.Omitted, lock.Overrides)
			if err != nil || choices != binds["localChoices"] || !stackspecintent.IsCanonicalSHA256(binds["target"]) {
				return nil, fmt.Errorf("%s no longer matches the accepted target and local choices", LockPath)
			}
		}
		defaultsHash, err := resolvedplan.CanonicalSHA256(lock.MaterializedDefaults)
		if err != nil || defaultsHash != lock.Approval.Binds["materializedDefaults"] || lock.CatalogDigest != lock.Approval.Binds["blueprintCatalog"] {
			return nil, fmt.Errorf("%s no longer matches the accepted catalog and defaults", LockPath)
		}
	default:
		return nil, fmt.Errorf("%s has an unsupported blueprint lock version", LockPath)
	}
	document, err := json.Marshal(lock.Source.Document)
	if err != nil {
		return nil, err
	}
	if _, err := Parse(document); err != nil {
		return nil, fmt.Errorf("read %s source: %w", LockPath, err)
	}
	source, err := sourceRef(lock.Source.Document)
	if err != nil {
		return nil, err
	}
	if source != lock.Source.SourceRef || source.Digest != lock.Approval.Binds["blueprint"] {
		return nil, fmt.Errorf("%s holds another source document than the one it names", LockPath)
	}
	if err := lock.checkProvenance(); err != nil {
		return nil, err
	}
	return &lock, nil
}

// Accepted is the outcome of one accept.
type Accepted struct {
	Outcome  string   `json:"outcome"`
	Resumed  bool     `json:"resumed,omitempty"`
	SpecHash string   `json:"specHash"`
	PlanHash string   `json:"planHash"`
	Approval Approval `json:"approval"`
}

// Accept recomputes the candidate from the current local inputs. It
// writes nothing without a matching approval. Replaying a known receipt can
// only finish or confirm the identical, already installed configuration.
// The StackSpec store then compares the base intent again under its lock.
func (p *Previewer) Accept(workspace, specPath, digest string, input PreviewInput) (Accepted, error) {
	if input.PublicationDigest == "" {
		return p.accept(workspace, specPath, digest, input)
	}
	// Never let a concurrent refresh cross the final trust check and write.
	var saved Accepted
	err := withIndexStore(true, func(indexStore) error {
		var err error
		saved, err = p.accept(workspace, specPath, digest, input)
		return err
	})
	return saved, err
}

func (p *Previewer) accept(workspace, specPath, digest string, input PreviewInput) (Accepted, error) {
	preview, err := p.Preview(input)
	if err != nil {
		return Accepted{}, err
	}
	if preview.Status != StatusReady || preview.Approval == nil {
		return Accepted{}, fmt.Errorf("the preview is %s and cannot be accepted. Nothing was written", preview.Status)
	}
	if preview.Execution.Dispatch != "stackkits" {
		return Accepted{}, errors.New("advanced layouts can be dispatched only by Homelab Runtime. Nothing was written")
	}
	lock, err := p.lock(preview, input)
	if err != nil {
		return Accepted{}, err
	}
	resume := digest != preview.Approval.Digest
	if resume && !lock.resumes(input.Lock, digest) {
		return Accepted{}, ErrStaleApproval
	}
	result, err := stackspecintent.PersistApproved(stackspecintent.Request{
		WorkspaceRoot: workspace, SpecPath: specPath, Candidate: preview.Candidate,
		ExpectedSpecHash: preview.BaseSpecHash, BuildVersion: p.release, Authority: p.service,
	}, p.prepareReceipt(workspace, input, lock, resume))
	if err != nil {
		var conflict *stackspecintent.Error
		if errors.As(err, &conflict) && (conflict.Code == stackspecintent.ErrCASConflict || conflict.Code == stackspecintent.ErrCASRequired || conflict.Code == stackspecintent.ErrMissingTarget) {
			return Accepted{}, fmt.Errorf("%w (%w)", ErrStaleApproval, err)
		}
		return Accepted{}, err
	}
	approval := *preview.Approval
	if resume {
		approval = input.Lock.Approval
	}
	return Accepted{Outcome: string(result.Outcome), Resumed: resume, SpecHash: result.SpecHash, PlanHash: preview.PlanHash, Approval: approval}, nil
}

func (p *Previewer) lock(preview Preview, input PreviewInput) (Lock, error) {
	lock := Lock{
		APIVersion: lockAPIVersion, Kind: "BlueprintLock", CLIVersion: p.release, CatalogDigest: p.digest,
		MaterializedDefaults: preview.Update.materializedDefaults(),
		Source:               LockSource{SourceRef: preview.Update.Source, Document: input.Blueprint},
		Approval:             *preview.Approval, Binding: input.Binding,
	}
	if preview.Publication != nil {
		lock.Publication = &preview.Publication.Provenance
	} else {
		lock.Publication = preview.RetainedPublication
	}
	if lock.Publication != nil {
		lock.APIVersion = publicationLockVersion
	}
	lock.Omitted, lock.Overrides = localChoices(preview)
	// The record is compared with what a later read returns, so it takes the
	// same shape now.
	data, err := json.Marshal(lock)
	if err != nil {
		return Lock{}, err
	}
	var stored Lock
	err = json.Unmarshal(data, &stored)
	return stored, err
}

func localChoices(preview Preview) ([]string, []Override) {
	omitted, overrides := []string{}, []Override{}
	for _, choice := range preview.Choices {
		if !choice.retained() && !slices.Contains(choice.Because, removedFromHome) {
			omitted = append(omitted, choice.Workload)
		}
	}
	for _, field := range preview.Update.Fields {
		if field.Owner == OwnerHome && field.Outcome != OutcomeReleased && !reflect.DeepEqual(field.Result, field.Incoming) {
			overrides = append(overrides, Override{Path: field.Path, From: field.From, Home: field.Result, Blueprint: field.Incoming})
		}
	}
	// New choices and existing values are merged in different passes. A
	// replay sees all of them as existing and must write the same record.
	slices.SortFunc(overrides, func(a, b Override) int { return cmp.Compare(a.Path, b.Path) })
	return omitted, overrides
}

func localChoicesDigest(omitted []string, overrides []Override) (string, error) {
	return resolvedplan.CanonicalSHA256(struct {
		Omitted   []string
		Overrides []Override
	}{omitted, overrides})
}

// The starting configuration changes after the first accept. A switch
// between verified and privately retained attribution is a new decision,
// even if the source, resulting configuration and publisher are identical.
func (l Lock) repeats(previous *Lock) bool {
	if previous == nil || l.Approval.Binds["publication"] != previous.Approval.Binds["publication"] ||
		l.Approval.Binds["retainedPublication"] != previous.Approval.Binds["retainedPublication"] {
		return false
	}
	l.Approval = previous.Approval
	return reflect.DeepEqual(l, *previous)
}
