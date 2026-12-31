package storagequalify

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// RAIDKind is a way several disks are joined into one volume.
type RAIDKind string

const (
	// RAIDNone is a volume on a single disk, or one that joins nothing.
	RAIDNone RAIDKind = "none"
	// RAIDMdadm is a Linux software array.
	RAIDMdadm RAIDKind = "mdadm"
	// RAIDZFSMirror is a ZFS pool with mirror vdevs.
	RAIDZFSMirror RAIDKind = "zfs-mirror"
	// RAIDZFSRAIDZ is a ZFS pool with raidz vdevs.
	RAIDZFSRAIDZ RAIDKind = "zfs-raidz"
	// RAIDBtrfs is a Btrfs filesystem with a raid profile over several disks.
	RAIDBtrfs RAIDKind = "btrfs-raid"
	// RAIDLVMMirror is a mirrored or parity logical volume.
	RAIDLVMMirror RAIDKind = "lvm-mirror"
	// RAIDLVMStripe is a logical volume striped over several disks.
	RAIDLVMStripe RAIDKind = "lvm-stripe"
	// RAIDHardware is a logical disk of a RAID controller.
	RAIDHardware RAIDKind = "hardware-raid"
)

// BackingFacts are what the server reports about the storage under a path.
// Fields that were not read stay empty.
type BackingFacts struct {
	// BlockTypes are the lsblk TYPE values of the device and of everything
	// below it: disk, part, lvm, raid1, raid5, md and so on.
	BlockTypes []string
	// ZFSVdevs are the vdev names of the pool as zpool status prints them:
	// mirror-0, raidz1-0, raidz2-1.
	ZFSVdevs []string
	// BtrfsDataProfile is the data profile of the filesystem: single, dup,
	// raid0, raid1, raid1c3, raid10, raid5, raid6.
	BtrfsDataProfile string
	// LVMSegmentType is the segment type of the logical volume: linear,
	// striped, mirror, raid1, raid5 and so on.
	LVMSegmentType string
	// HardwareRAID is that the disk is a logical volume of a RAID controller.
	HardwareRAID bool
}

// IdentifyRAID names the array the facts describe, the outermost first. A
// stripe is named as well: it has no redundancy, and its disks still are one
// place to lose data in.
func IdentifyRAID(facts BackingFacts) RAIDKind {
	for _, vdev := range facts.ZFSVdevs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(vdev)), "raidz") {
			return RAIDZFSRAIDZ
		}
	}
	for _, vdev := range facts.ZFSVdevs {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(vdev)), "mirror") {
			return RAIDZFSMirror
		}
	}
	switch profile := strings.ToLower(strings.TrimSpace(facts.BtrfsDataProfile)); {
	case strings.HasPrefix(profile, "raid"):
		return RAIDBtrfs
	}
	switch segment := strings.ToLower(strings.TrimSpace(facts.LVMSegmentType)); {
	case segment == "striped" || segment == "raid0" || segment == "raid0_meta":
		return RAIDLVMStripe
	case segment == "mirror" || strings.HasPrefix(segment, "raid"):
		return RAIDLVMMirror
	}
	for _, blockType := range facts.BlockTypes {
		blockType = strings.ToLower(strings.TrimSpace(blockType))
		if strings.HasPrefix(blockType, "raid") || blockType == "md" || blockType == "linear" {
			return RAIDMdadm
		}
	}
	if facts.HardwareRAID {
		return RAIDHardware
	}
	return RAIDNone
}

// CopyTarget is one place a copy of the data lies, or would lie.
type CopyTarget struct {
	// Name is how the target is called in reports.
	Name string
	Type TargetType
	// BackingID is the identity of what the copy rests on and would be lost
	// with: the serial or WWN of a single disk, the UUID or GUID of an array
	// or pool, the host of a NAS, the host of an S3 endpoint. It is never the
	// name of a partition, a dataset, a share or a bucket, because those are
	// cut from something. Empty means the backing is not known.
	BackingID string
	// Members are further identities the target rests on: the disks of an
	// array or pool, the addresses of a NAS. Two targets that have any
	// identity in common are one failure domain.
	Members []string
	// RAID is how the disks of the target are joined, where they are.
	RAID RAIDKind
}

// FailureDomain is a group of targets that can be lost together.
type FailureDomain struct {
	// ID is the backing identity of the first target of the group, or
	// UnverifiedDomainID.
	ID      string   `json:"id"`
	Targets []string `json:"targets"`
	// Verified is that the backing of every target of the group is known.
	Verified bool `json:"verified"`
	// Counted is that the group adds one to IndependentCount.
	Counted bool `json:"counted"`
}

// UnverifiedDomainID is the ID of the one domain that holds every target whose
// backing is not known.
const UnverifiedDomainID = "unverified"

// NotIndependentReason says why targets were not counted as separate copies.
type NotIndependentReason struct {
	Code    ReasonCode `json:"code"`
	Targets []string   `json:"targets"`
	Detail  string     `json:"detail"`
}

// IndependenceReport is the answer of EvaluateIndependence.
type IndependenceReport struct {
	// IndependentCount is the largest number of targets of which each one is
	// known to survive the loss of every other.
	IndependentCount int `json:"independentCount"`
	// FailureDomains are the targets grouped by what they can be lost with,
	// in the order their first target was given.
	FailureDomains []FailureDomain `json:"failureDomains"`
	// NotIndependentReasons explain every target that added nothing to the
	// count, and every array whose redundancy was not counted as a copy.
	NotIndependentReasons []NotIndependentReason `json:"notIndependentReasons"`
}

// NormalizeBackingID is the form identities are compared in.
func NormalizeBackingID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// S3BackingID is the identity of an S3 target for independence: the host of
// its endpoint, without the port, because two buckets and two ports of one
// store are lost together. It is empty for an endpoint that cannot be read.
func S3BackingID(endpoint string) string {
	parsed, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return ""
	}
	return NormalizeBackingID(parsed.Hostname())
}

// BackingID is the identity of the qualified bucket for independence.
func (q S3Qualification) BackingID() string { return S3BackingID(q.Endpoint) }

// BackingID is the identity of the qualified mount for independence: the NAS,
// whichever share of it is mounted. Give the addresses of the NAS as Members
// of the CopyTarget, so that a second mount by address is recognised.
func (q NASQualification) BackingID() string { return NormalizeBackingID(q.Host) }

// EvaluateIndependence groups targets by what they can be lost with and
// counts the groups.
//
// Two targets are one failure domain when they have a backing identity or a
// member in common: two partitions of one disk, two datasets of one pool, a
// pool and one of its disks, two shares of one NAS, two buckets of one store.
// Being in one domain carries over, so a target that shares with two others
// joins them.
//
// The redundancy of an array is not a copy: a mirror of two disks is one
// target in one domain and counts once, whatever kind of array it is.
//
// A target without a backing identity is independent of nothing. All such
// targets form one unverified domain, which counts only when there is no
// verified domain at all, because then the copies are at least one.
func EvaluateIndependence(targets []CopyTarget) IndependenceReport {
	report := IndependenceReport{FailureDomains: []FailureDomain{}, NotIndependentReasons: []NotIndependentReason{}}
	if len(targets) == 0 {
		return report
	}

	names := make([]string, len(targets))
	identities := make([][]string, len(targets))
	parent := make([]int, len(targets))
	for i, target := range targets {
		names[i] = strings.TrimSpace(target.Name)
		if names[i] == "" {
			names[i] = fmt.Sprintf("target-%d", i+1)
		}
		parent[i] = i
		backing := NormalizeBackingID(target.BackingID)
		if backing == "" {
			continue // unverified: its members prove nothing either
		}
		identities[i] = append(identities[i], backing)
		for _, member := range target.Members {
			if member = NormalizeBackingID(member); member != "" {
				identities[i] = append(identities[i], member)
			}
		}
	}

	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	// The earlier target stays the root, so a domain is named after its first.
	union := func(a, b int) {
		a, b = find(a), find(b)
		if a == b {
			return
		}
		if b < a {
			a, b = b, a
		}
		parent[b] = a
	}

	holders := map[string][]int{} // identity -> targets that rest on it
	for i := range targets {
		for _, identity := range identities[i] {
			held := holders[identity]
			if len(held) > 0 && held[len(held)-1] == i {
				continue // named twice by the same target
			}
			if len(held) > 0 {
				union(held[0], i)
			}
			holders[identity] = append(held, i)
		}
	}

	// RAID first: the reader should see why an array is one copy.
	for i, target := range targets {
		kind := RAIDKind(strings.ToLower(strings.TrimSpace(string(target.RAID))))
		if kind == "" || kind == RAIDNone {
			if target.Type != TargetRAIDPool {
				continue
			}
			kind = "raid"
		}
		detail := fmt.Sprintf("%s is an array (%s): its redundancy keeps it running when a disk fails and is one copy, not one per disk", names[i], kind)
		if disks := len(target.Members); disks > 0 {
			detail = fmt.Sprintf("%s is an array (%s) of %d disks: its redundancy keeps it running when a disk fails and is one copy, not %d", names[i], kind, disks, disks)
		}
		report.NotIndependentReasons = append(report.NotIndependentReasons, NotIndependentReason{Code: ReasonRAIDNotACopy, Targets: []string{names[i]}, Detail: detail})
	}

	domainOf := map[int]int{} // root -> index in report.FailureDomains
	sharedBy := map[int][]string{}
	for identity, held := range holders {
		if len(held) > 1 {
			root := find(held[0])
			sharedBy[root] = append(sharedBy[root], identity)
		}
	}
	var unverified []string
	for i := range targets {
		if len(identities[i]) == 0 {
			unverified = append(unverified, names[i])
			continue
		}
		root := find(i)
		at, ok := domainOf[root]
		if !ok {
			at = len(report.FailureDomains)
			domainOf[root] = at
			report.FailureDomains = append(report.FailureDomains, FailureDomain{ID: identities[root][0], Targets: []string{}, Verified: true, Counted: true})
			report.IndependentCount++
		}
		report.FailureDomains[at].Targets = append(report.FailureDomains[at].Targets, names[i])
	}
	for root, at := range domainOf {
		domain := report.FailureDomains[at]
		if len(domain.Targets) < 2 {
			continue
		}
		common := sharedBy[root]
		slices.Sort(common)
		report.NotIndependentReasons = append(report.NotIndependentReasons, NotIndependentReason{
			Code:    ReasonSharedBacking,
			Targets: append([]string{}, domain.Targets...),
			Detail: fmt.Sprintf("%s rest on the same backing (%s) and are lost together: %d targets, one copy",
				strings.Join(domain.Targets, ", "), strings.Join(common, ", "), len(domain.Targets)),
		})
	}
	sortReasons(report.NotIndependentReasons, names)

	if len(unverified) > 0 {
		counted := report.IndependentCount == 0
		if counted {
			report.IndependentCount = 1
		}
		report.FailureDomains = append(report.FailureDomains, FailureDomain{ID: UnverifiedDomainID, Targets: unverified, Verified: false, Counted: counted})
		detail := fmt.Sprintf("the backing of %s is not known, so none of them counts as separate from any other target", strings.Join(unverified, ", "))
		if counted {
			detail += "; together they count as one copy because no target is verified"
		}
		report.NotIndependentReasons = append(report.NotIndependentReasons, NotIndependentReason{Code: ReasonBackingUnverified, Targets: append([]string{}, unverified...), Detail: detail})
	}
	return report
}

// sortReasons keeps RAID reasons in front and orders shared-backing reasons by
// the first target they name, so that a report reads the same every time.
func sortReasons(reasons []NotIndependentReason, order []string) {
	position := map[string]int{}
	for i, name := range order {
		if _, seen := position[name]; !seen {
			position[name] = i
		}
	}
	rank := func(r NotIndependentReason) (int, int) {
		class := 0
		if r.Code != ReasonRAIDNotACopy {
			class = 1
		}
		first := len(order)
		if len(r.Targets) > 0 {
			first = position[r.Targets[0]]
		}
		return class, first
	}
	slices.SortStableFunc(reasons, func(a, b NotIndependentReason) int {
		aClass, aFirst := rank(a)
		bClass, bFirst := rank(b)
		if aClass != bClass {
			return cmp.Compare(aClass, bClass)
		}
		return cmp.Compare(aFirst, bFirst)
	})
}
