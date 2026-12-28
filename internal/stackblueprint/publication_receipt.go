package stackblueprint

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/stackspecintent"
)

var errPublicationMismatch = errors.New("this blueprint differs from the signed publication")

// Missing trust and a different source are recoverable preview outcomes.
// Malformed inputs, unsafe files and invalid signatures remain hard errors.
func publicationIssue(err error) (Issue, bool) {
	issue := Issue{Severity: SeverityBlocked, Repairs: []Repair{}}
	switch {
	case errors.Is(err, errNoIndex), errors.Is(err, os.ErrNotExist):
		issue.Code = "publication_unavailable"
		issue.Message = "Verify the curator key and refresh the signed gallery index under this account."
	case errors.Is(err, errPublicationAbsent):
		issue.Code = "publication_not_found"
		issue.Message = "This version is absent from the trusted index. Refresh the gallery and check the publication digest."
	case errors.Is(err, errPublicationMismatch):
		issue.Code = "publication_mismatch"
		issue.Message = "This file differs from the signed version. Obtain the matching blueprint before importing it."
	default:
		return Issue{}, false
	}
	return issue, true
}

func reviewPublication(digest, source string) (*PublicationReview, error) {
	if !stackspecintent.IsCanonicalSHA256(digest) {
		return nil, errors.New("use the exact publication digest from the gallery")
	}
	g, err := Gallery()
	if err != nil {
		return nil, err
	}
	review, err := g.lookup(digest)
	if err != nil {
		return nil, err
	}
	if review.Publication.BlueprintDigest != source {
		return nil, errPublicationMismatch
	}
	return review, nil
}

// Validate the saved identity without consulting mutable trust. A revocation
// must never make the installed home or its private update history unreadable.
func (l Lock) checkProvenance() error {
	binding, public := l.Approval.Binds["publication"]
	retained, private := l.Approval.Binds["retainedPublication"]
	if !public && !private && l.Publication == nil && l.APIVersion != publicationLockVersion {
		return nil
	}
	invalid := fmt.Errorf("%s holds inconsistent publication provenance", LockPath)
	ref := l.Publication
	if public == private || ref == nil || l.APIVersion != publicationLockVersion || ref.Policy != trustPolicy || !stackspecintent.IsCanonicalSHA256(ref.Curator) || ref.Publication.BlueprintDigest != l.Source.Digest {
		return invalid
	}
	if private {
		binding = retained
	}
	data, err := json.Marshal(ref.Publication)
	if err != nil || parseDocument(data, publicationSchema, "BlueprintPublication", &Publication{}) != nil {
		return invalid
	}
	digest, err := resolvedplan.CanonicalSHA256(ref.Publication)
	if err != nil || digest != ref.Digest {
		return invalid
	}
	hash, err := resolvedplan.CanonicalSHA256(ref)
	if err != nil || hash != binding {
		return invalid
	}
	return nil
}

// GalleryReport keeps listing trust separate from the local home's receipt.
type GalleryReport struct {
	GalleryIndex
	Affected *PublicationNotice `json:"affectedHome,omitempty"`
	Warning  string             `json:"warning,omitempty"`
}

// Inspect adds the same read-only home notice to CLI and MCP results.
// One damaged workspace must not prevent a safety refresh for others.
func (g GalleryIndex) Inspect(workspace, spec, release string) GalleryReport {
	out := GalleryReport{GalleryIndex: g}
	warning := "Could not read the local import receipt. Check this home before reusing a public version."
	loader := config.NewLoader(workspace)
	if spec == "" {
		spec = loader.DefaultStackSpecPath()
	}
	target, _, _, err := loader.ResolveStackSpecPathForRead(spec)
	if err != nil {
		out.Warning = warning
		return out
	}
	p, err := NewPreviewer(release)
	var input PreviewInput
	if err == nil {
		err = p.ReadWorkspace(workspace, target, &input)
	}
	if errors.Is(err, errOriginalBlueprint) {
		out.Warning = "This older private receipt needs its original blueprint to check import history."
		return out
	}
	if err != nil {
		out.Warning = warning
		return out
	}
	out.Affected = g.Notice(input.Lock)
	if out.Affected != nil && out.Affected.Status == "stale" {
		out.Affected = nil
		out.Warning = "Public trust is out of date. Check the local clock and refresh before reusing this version."
	}
	return out
}

// PublicationNotice is local to the inspected home. It only names choices
// from that import and has no access to credentials, addresses or inventory.
type PublicationNotice struct {
	Digest    string   `json:"digest"`
	Status    string   `json:"status"`
	Workloads []string `json:"workloads"`
}

// Notice consults the effective receipt, including an intent saved just
// before an interruption. This never repairs or modifies that receipt.
func (g GalleryIndex) Notice(lock *Lock) *PublicationNotice {
	if lock == nil || lock.Publication == nil {
		return nil
	}
	ref := lock.Publication
	item, err := g.lookup(ref.Digest)
	state := "untrusted"
	if err == nil && item.Provenance == *ref {
		state = item.Status
	}
	if state == publicationListed {
		return nil
	}
	notice := &PublicationNotice{Digest: ref.Digest, Status: state, Workloads: []string{}}
	for _, group := range lock.Source.Document.Groups {
		for workload, choice := range group.Workloads {
			if choice.Choice != nil && !slices.Contains(lock.Omitted, workload) {
				notice.Workloads = append(notice.Workloads, workload)
			}
		}
	}
	slices.Sort(notice.Workloads)
	notice.Workloads = slices.Compact(notice.Workloads)
	return notice
}
