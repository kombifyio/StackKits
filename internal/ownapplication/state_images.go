package ownapplication

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// resolveProjectImages resolves and pins the image of every service of a
// project. An offline render requires digest-pinned images; a dry review
// resolves every tag from the public registry; an execution takes the exact
// digests that review returned. A tag update names one service: every other
// service keeps the exact image current holds for it, also when its tag has
// moved in the registry meanwhile.
func resolveProjectImages(ctx context.Context, b *contract.Bundle, req Request, current contract.Bundle) error {
	for name := range req.ResolvedImages {
		if _, ok := b.Application.Service(name); !ok {
			return errors.New("resolved-images names a service the application does not declare")
		}
	}
	resolved := map[string]string{}
	for _, s := range b.Application.Services {
		_, digest, _ := contract.SplitImage(s.Image)
		switch {
		case req.Service != "" && s.Name != req.Service:
			kept, declared := current.Application.Service(s.Name)
			if !declared || kept.Image != s.Image || current.ResolvedImages[s.Name] == "" {
				return errors.New("a tag update changes only the image of the service it names")
			}
			resolved[s.Name] = current.ResolvedImages[s.Name]
		case req.Action == "render":
			if digest == "" {
				return errors.New("offline render requires a digest-pinned image for every service; use create/update dry review to resolve a tag")
			}
			resolved[s.Name] = s.Image
		case req.DryRun:
			if digest != "" {
				resolved[s.Name] = s.Image
				continue
			}
			pinned, err := nativehost.ResolveOwnApplicationImage(ctx, s.Image)
			if err != nil {
				return err
			}
			resolved[s.Name] = pinned
		case digest != "":
			if supplied := req.ResolvedImages[s.Name]; supplied != "" && supplied != s.Image {
				return errors.New("resolved-images differs from desired digest")
			}
			resolved[s.Name] = s.Image
		default:
			supplied := req.ResolvedImages[s.Name]
			if supplied == "" {
				return errors.New("tagged execution requires the resolved-images from the reviewed registry manifest")
			}
			resolved[s.Name] = supplied
		}
	}
	b.ResolvedImages = resolved
	return nil
}

// advanceImageCustody rotates the previous image and identity custody in
// lockstep. The previous image fields rotate only for a settled operation; a
// pending write-ahead record keeps the earlier previous side. The admission
// receipts follow exactly that rotation, so a rollback of a failed, still
// pending update never leaves an admission describing an image the record no
// longer names.
func advanceImageCustody(current Record, next *Record, b contract.Bundle, action string, admitted *ImageAdmission) {
	rotated := false
	if (action == "update" || action == "rollback") && current.Operation.Status != "pending" {
		if b.Application.IsProject() {
			if !ownApplicationSameImages(current.Bundle.Application, b.Application) {
				next.PreviousImages = ownApplicationServiceImages(current.Bundle.Application)
				next.PreviousResolvedImages = maps.Clone(current.Bundle.ResolvedImages)
				rotated = true
			}
		} else if current.Bundle.Application.Image != b.Application.Image {
			next.PreviousImage = current.Bundle.Application.Image
			next.PreviousResolvedImage = current.Bundle.ResolvedImage
			rotated = true
			if action == "update" {
				next.PreviousAdmission = current.Admission
			}
		}
	}
	switch action {
	case "update":
		// An admitted image carries its identity receipt into custody. An
		// unadmitted image change drops the earlier receipt rather than letting
		// it describe an image the application no longer runs.
		if admitted != nil {
			next.Admission = admitted
		} else if current.Bundle.ResolvedImage != b.ResolvedImage {
			next.Admission = nil
		}
	case "rollback":
		if current.Bundle.ResolvedImage != b.ResolvedImage {
			// The restored image's receipt becomes current. Only a rotated
			// previous side can also receive the failed image's receipt.
			next.Admission = current.PreviousAdmission
			if rotated {
				next.PreviousAdmission = current.Admission
			}
		}
	}
}

// clearPreviousImageCustody drops the previous generation's image custody from
// a record. A create starts a new generation, and the removed record's custody
// belongs to the old form: the one-container custody names an image and a port
// the project form does not have, and the project custody names services the
// new document may not declare.
func clearPreviousImageCustody(r *Record) {
	r.PreviousImage = ""
	r.PreviousResolvedImage = ""
	r.PreviousImages = nil
	r.PreviousResolvedImages = nil
	r.Admission = nil
	r.PreviousAdmission = nil
}

// ownApplicationServiceImages maps every declared project service to its
// desired image.
func ownApplicationServiceImages(a contract.Application) map[string]string {
	images := map[string]string{}
	for _, s := range a.Services {
		images[s.Name] = s.Image
	}
	return images
}

// serviceNames lists the declared services of a project in document order.
func serviceNames(a contract.Application) []string {
	names := make([]string, 0, len(a.Services))
	for _, s := range a.Services {
		names = append(names, s.Name)
	}
	return names
}

// ownApplicationSameImages reports whether two applications declare the same
// images: one container, or every service of a project.
func ownApplicationSameImages(prior, next contract.Application) bool {
	if prior.IsProject() && next.IsProject() {
		return reflect.DeepEqual(ownApplicationServiceImages(prior), ownApplicationServiceImages(next))
	}
	return prior.Image == next.Image
}

// ownApplicationSameIntegrationOptions treats nil and an all-false struct as
// equivalent (both opt-in flags off).
func ownApplicationSameIntegrationOptions(prior, next *contract.IntegrationOptions) bool {
	var a, b contract.IntegrationOptions
	if prior != nil {
		a = *prior
	}
	if next != nil {
		b = *next
	}
	return a == b
}

// ownApplicationVolumesDiffer reports whether the declared named volumes of a
// project differ, so retained data never changes its mount path.
func ownApplicationVolumesDiffer(prior, next contract.Application) bool {
	volumes := func(a contract.Application) map[string]string {
		declared := map[string]string{}
		for _, s := range a.Services {
			for _, volume := range s.VolumeList() {
				declared[s.Name+"-"+volume.Name] = volume.MountPath
			}
		}
		return declared
	}
	return !reflect.DeepEqual(volumes(prior), volumes(next))
}

// firewallNotice states what the managed host firewall grants a firewalled
// application: public IPv4 Internet, explicit per-target allowlist, or with
// published ports only, nothing but replies to connections made to it.
func firewallNotice(a contract.Application) string {
	const reboot = "IPv6 disabled; after a host reboot it starts again only once the reviewed rules are restored and verified"
	if !a.OutboundEnabled() {
		if len(a.EgressAllowlist) > 0 {
			return fmt.Sprintf("no general outbound Internet; explicit IPv4 egress allowlist (%s) and inbound replies only, through verified host firewall; %s", egressTargets(a), reboot)
		}
		return "no outbound Internet; published ports and its hostname only answer connections made to it, through verified host firewall; " + reboot
	}
	if len(a.EgressAllowlist) > 0 {
		return fmt.Sprintf("public IPv4 Internet plus explicit IPv4 egress allowlist (%s) through verified host firewall; no other home, host or special-use destinations; %s", egressTargets(a), reboot)
	}
	return "public IPv4 Internet only through verified host firewall; no home, host or special-use destinations; " + reboot
}

// egressTargets names every target of the allowlist in the order of its
// address. The contract admits at most MaxEgressAllowlist targets, each an exact
// IPv4 address with port and protocol, so the text stays short.
func egressTargets(a contract.Application) string {
	targets := slices.Clone(a.EgressAllowlist)
	slices.SortFunc(targets, func(left, right contract.EgressTarget) int {
		l, _ := netip.ParseAddr(left.Host)
		r, _ := netip.ParseAddr(right.Host)
		return cmp.Or(l.Compare(r), cmp.Compare(left.Port, right.Port), cmp.Compare(left.Protocol, right.Protocol))
	})
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, fmt.Sprintf("%s:%d/%s", target.Host, target.Port, target.Protocol))
	}
	return strings.Join(names, ", ")
}

func stoppedRecord(r Record) Record {
	if r.Bundle.Application.Firewalled() {
		r.Operation.FirewallAction = "retained"
	}
	r.State = "stopped"
	return r
}
