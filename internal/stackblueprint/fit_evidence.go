package stackblueprint

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"

	oscompat "github.com/kombifyio/stackkits/docs/data/os-compat"
	"golang.org/x/mod/semver"
)

// Generated from the release's own receipts by
// scripts/compat/bind-resource-evidence.mjs. Never edit it by hand.
//
//go:embed fit_evidence.json
var fitEvidenceJSON []byte

// Configuration is everything a support statement depends on. Two homes with
// equal configurations differ only in names, addresses and paths.
type Configuration struct {
	Release        string                        `json:"release"`
	CatalogDigest  string                        `json:"catalogDigest"`
	Kit            string                        `json:"kit"`
	KitVersion     string                        `json:"kitVersion"`
	Mode           string                        `json:"mode"`
	InstallMode    string                        `json:"installMode"`
	SetupLevel     string                        `json:"setupLevel"`
	FoundationHash string                        `json:"foundationHash"`
	ModuleSetHash  string                        `json:"moduleSetHash"`
	Nodes          []ConfiguredNode              `json:"nodes"`
	Workloads      map[string]ConfiguredWorkload `json:"workloads"`
	Effects        []string                      `json:"effects"` // rights no application owns
}

type ConfiguredNode struct {
	AuthoritySite bool     `json:"authoritySite"`
	ControlPlane  bool     `json:"controlPlane"`
	Zone          string   `json:"zone"`
	Architecture  string   `json:"architecture"`
	System        string   `json:"system"`
	Roles         []string `json:"roles"`
	Workloads     []string `json:"workloads"`
}

type ConfiguredWorkload struct {
	Alternative   string                      `json:"alternative"`
	Adapter       string                      `json:"adapter,omitempty"`
	SetupLevel    string                      `json:"setupLevel"`
	Zones         []string                    `json:"zones"`
	Architectures []string                    `json:"architectures"`
	OptionsHash   string                      `json:"optionsHash"`
	Modules       map[string]ConfiguredModule `json:"modules"`
	Effects       []string                    `json:"effects"`
}

type ConfiguredModule struct {
	Version            string `json:"version"`
	ContractHash       string `json:"contractHash"`
	ComputeProfile     string `json:"computeProfile,omitempty"`
	AcceleratorProfile string `json:"acceleratorProfile,omitempty"`
	StorageProfile     string `json:"storageProfile,omitempty"`
}

// ConfigurationReceipt is a completed lifecycle run of one configuration.
type ConfigurationReceipt struct {
	Configuration Configuration `json:"configuration"`
	Phases        []string      `json:"phases"`
	ReceiptSHA256 string        `json:"receiptSha256"`
}

// lifecycle is what a support statement needs. A run that stops earlier proves
// no support, whatever it graded.
var lifecycle = []string{"install", "verify", "backup", "restore"}

var (
	stableRelease = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	receiptDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func (r ConfigurationReceipt) complete(release string) bool {
	return stableRelease.MatchString(release) && r.Configuration.Release == release &&
		receiptDigest.MatchString(r.ReceiptSHA256) && subset(lifecycle, r.Phases)
}

// Covers reports a receipt for exactly this configuration on exactly this
// release. One different level, option, module, node or right is another
// configuration.
func (r ConfigurationReceipt) Covers(configuration Configuration) bool {
	return r.complete(configuration.Release) && known(configuration) && sameDocument(r.Configuration, configuration)
}

// proves reports a receipt whose run held these applications as they are here,
// under the same kit, mode and stack level.
func (r ConfigurationReceipt) proves(configuration Configuration, workloads ...string) bool {
	tested := r.Configuration
	if len(workloads) == 0 || !known(configuration) || !known(tested) || !r.complete(configuration.Release) ||
		!slices.Equal(tested.Effects, configuration.Effects) || tested.CatalogDigest != configuration.CatalogDigest || tested.Kit != configuration.Kit ||
		tested.KitVersion != configuration.KitVersion || tested.Mode != configuration.Mode ||
		tested.InstallMode != configuration.InstallMode || tested.SetupLevel != configuration.SetupLevel || tested.FoundationHash != configuration.FoundationHash {
		return false
	}
	for _, id := range workloads {
		want, selected := configuration.Workloads[id]
		have, ran := tested.Workloads[id]
		if !selected || !ran || len(want.Architectures) == 0 || !sameDocument(want, have) {
			return false
		}
	}
	got, want := placement(tested, workloads), placement(configuration, workloads)
	return len(got) > 0 && slices.Equal(got, want)
}

// Compare the actual assignment of roles, OS, architecture and zone for
// these workloads. The names of other occupants are deliberately excluded.
func placement(c Configuration, workloads []string) []string {
	var keys []string
	for _, node := range c.Nodes {
		node.Workloads = slices.DeleteFunc(slices.Clone(node.Workloads), func(id string) bool { return !slices.Contains(workloads, id) })
		if len(node.Workloads) > 0 {
			raw, err := json.Marshal(node)
			if err != nil {
				return nil
			}
			keys = append(keys, string(raw))
		}
	}
	slices.Sort(keys)
	return keys
}

// known reports that every node states what a receipt would be compared with.
// Two absent facts are not equal facts.
func known(configuration Configuration) bool {
	if configuration.CatalogDigest == "" || configuration.Kit == "" || configuration.KitVersion == "" ||
		configuration.ModuleSetHash == "" || configuration.FoundationHash == "" || configuration.Mode == "" || configuration.InstallMode == "" || configuration.SetupLevel == "" ||
		len(configuration.Nodes) == 0 || len(configuration.Workloads) == 0 {
		return false
	}
	placed := make(map[string]bool)
	for _, node := range configuration.Nodes {
		if node.Architecture == "" || node.System == "" || node.Zone == "" || len(node.Roles) == 0 {
			return false
		}
		for _, id := range node.Workloads {
			if _, exists := configuration.Workloads[id]; !exists {
				return false
			}
			placed[id] = true
		}
	}
	for id, app := range configuration.Workloads {
		if !placed[id] || app.Alternative == "" || app.OptionsHash == "" || app.SetupLevel == "" ||
			len(app.Zones) == 0 || len(app.Architectures) == 0 || len(app.Modules) == 0 {
			return false
		}
		for _, module := range app.Modules {
			if module.Version == "" || module.ContractHash == "" {
				return false
			}
		}
	}
	return true
}

func sameDocument(left, right any) bool {
	a, leftErr := json.Marshal(left)
	b, rightErr := json.Marshal(right)
	var x, y any
	return leftErr == nil && rightErr == nil && json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// PhasePeak is the highest load one module profile reached in one phase.
type PhasePeak struct {
	Architecture string   `json:"architecture"`
	Phase        string   `json:"phase"`
	MemoryMiB    float64  `json:"memoryMiB"`
	CPUPercent   float64  `json:"cpuPercent"` // 100 is one fully used core
	Observations int      `json:"observations"`
	Releases     []string `json:"releases"`
}

type profilePeaks struct {
	ModuleID       string      `json:"moduleId"`
	ComputeProfile string      `json:"computeProfile"`
	EvidenceRef    string      `json:"evidenceRef"`
	Peaks          []PhasePeak `json:"peaks"`
}

// matrixGrade is one row of the public compatibility matrix.
type matrixGrade struct {
	Grade               string   `json:"grade"`
	ReasonCodes         []string `json:"reasonCodes"`
	VerifiedPhases      []string `json:"verifiedPhases"`
	LastVerifiedRelease string   `json:"lastVerifiedRelease"`
}

// passed reports a row that is evidence at all: a supported grade that its own
// phases bear out, on the release the matrix is about.
func (g matrixGrade) passed(release string) bool {
	return g.Grade == "supported" && len(g.ReasonCodes) == 0 && g.LastVerifiedRelease == release && subset(lifecycle, g.VerifiedPhases)
}

type matrix struct {
	SchemaVersion    int    `json:"schemaVersion"`
	StackKitsVersion string `json:"stackkitsVersion"`
	Results          []struct {
		OS struct {
			Distribution string `json:"distribution"`
			Version      string `json:"version"`
		} `json:"os"`
		Architectures []string `json:"architectures"`
		matrixGrade
	} `json:"results"`
	Applications []struct {
		UseCase string `json:"useCase"`
		Adapter string `json:"adapter"`
		matrixGrade
	} `json:"applications"`
	Environments []struct {
		Kit         string `json:"kit"`
		Environment string `json:"environment"`
		matrixGrade
	} `json:"environments"`
}

// fitEvidence is the release's own evidence. It comes only from embedded files.
// No field of a blueprint, binding, Inventory or StackSpec is ever added to it.
type fitEvidence struct {
	peaks    map[string]profilePeaks
	receipts []ConfigurationReceipt
	matrix   matrix
}

func embeddedFitEvidence() (fitEvidence, error) {
	raw, err := oscompat.FS.ReadFile("latest.json")
	if err != nil {
		return fitEvidence{}, err
	}
	return readFitEvidence(fitEvidenceJSON, raw)
}

func readFitEvidence(measured, compatibility []byte) (fitEvidence, error) {
	evidence := fitEvidence{peaks: map[string]profilePeaks{}}
	var document struct {
		SchemaVersion  string                 `json:"schemaVersion"`
		Profiles       []profilePeaks         `json:"profiles"`
		Configurations []ConfigurationReceipt `json:"configurations"`
	}
	decoder := json.NewDecoder(bytes.NewReader(measured))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return evidence, fmt.Errorf("read released fit evidence: %w", err)
	}
	if document.SchemaVersion != "stackkits-fit-evidence/v1" {
		return evidence, fmt.Errorf("released fit evidence has the unknown schema %q", document.SchemaVersion)
	}
	for _, profile := range document.Profiles {
		key := profile.ModuleID + "/" + profile.ComputeProfile
		if _, twice := evidence.peaks[key]; twice || profile.EvidenceRef != peakRef(profile.ModuleID, profile.ComputeProfile) {
			return evidence, fmt.Errorf("released fit evidence of %s is ambiguous", key)
		}
		for _, peak := range profile.Peaks {
			if !positive(peak.MemoryMiB) || math.IsNaN(peak.CPUPercent) || math.IsInf(peak.CPUPercent, 0) || peak.CPUPercent < 0 ||
				peak.Observations < 1 || peak.Architecture == "" || peak.Phase == "" || len(peak.Releases) > 1 {
				return evidence, fmt.Errorf("released fit evidence of %s has an invalid measurement", key)
			}
		}
		evidence.peaks[key] = profile
	}
	for _, receipt := range document.Configurations {
		if !receipt.complete(receipt.Configuration.Release) || !known(receipt.Configuration) {
			return evidence, fmt.Errorf("released fit evidence has an incomplete configuration receipt %q", receipt.ReceiptSHA256)
		}
		evidence.receipts = append(evidence.receipts, receipt)
	}
	if err := json.Unmarshal(compatibility, &evidence.matrix); err != nil {
		return evidence, fmt.Errorf("read released compatibility matrix: %w", err)
	}
	if evidence.matrix.SchemaVersion != 3 {
		return evidence, fmt.Errorf("released compatibility matrix has the unknown schema %d", evidence.matrix.SchemaVersion)
	}
	return evidence, nil
}

func positive(value float64) bool { return value > 0 && !math.IsInf(value, 0) }

func peakRef(module, profile string) string {
	return "docs/data/resource-evidence/" + module + "/" + profile + ".json"
}

// measuredPeaks returns the peaks of a resolved module on one architecture. The
// pinned catalog has to size the profile from that same measurement, and no
// measurement covers a graphics processor.
func (e fitEvidence) measuredPeaks(module map[string]any, architecture, release string) []PhasePeak {
	id, profile := text(module["id"]), text(module["computeProfile"])
	adopted := object(object(object(module["computeProfileBinding"])["provenance"])["recommended"])
	if adopted["source"] != "measured" || adopted["ref"] != peakRef(id, profile) || !withoutAccelerator(text(module["acceleratorProfile"])) {
		return nil
	}
	// Prefer this release per phase. Older or unpinned observations are
	// estimates only and never get added to the same phase a second time.
	byPhase := map[string]PhasePeak{}
	for _, peak := range e.peaks[id+"/"+profile].Peaks {
		if peak.Architecture != architecture {
			continue
		}
		prior, exists := byPhase[peak.Phase]
		if !exists || peak.current(release) || (!prior.current(release) && semver.Compare(peak.pin(), prior.pin()) > 0) {
			byPhase[peak.Phase] = peak
		}
	}
	var peaks []PhasePeak
	for _, phase := range slices.Sorted(maps.Keys(byPhase)) {
		peaks = append(peaks, byPhase[phase])
	}
	return peaks
}

func (peak PhasePeak) pin() string {
	if len(peak.Releases) == 1 {
		return peak.Releases[0]
	}
	return ""
}

func (peak PhasePeak) current(release string) bool {
	return stableRelease.MatchString(release) && peak.pin() == release
}

func withoutAccelerator(profile string) bool {
	return profile == "" || profile == "cpu" || profile == "none"
}

// systems lists the operating systems the matrix release passed on one
// architecture.
func (e fitEvidence) systems(architecture string) []string {
	names := []string{}
	for _, row := range e.matrix.Results {
		if slices.Contains(row.Architectures, architecture) && row.passed(e.matrix.StackKitsVersion) {
			names = append(names, row.OS.Distribution+" "+row.OS.Version)
		}
	}
	return uniqueSorted(names)
}

func (e fitEvidence) kits() []string {
	var kits []string
	for _, row := range e.matrix.Environments {
		if row.passed(e.matrix.StackKitsVersion) {
			kits = append(kits, row.Kit)
		}
	}
	return uniqueSorted(kits)
}

// application returns the phases the matrix release passed for a use case.
// The row names neither kit nor architecture. It therefore counts only while
// the whole matrix covers a single one of each and both are the ones here.
func (e fitEvidence) application(useCase, adapter, kit, architecture string) []string {
	var architectures []string
	for _, row := range e.matrix.Results {
		if row.passed(e.matrix.StackKitsVersion) {
			architectures = append(architectures, row.Architectures...)
		}
	}
	if !slices.Equal(uniqueSorted(architectures), []string{architecture}) || !slices.Equal(e.kits(), []string{kit}) {
		return nil
	}
	for _, row := range e.matrix.Applications {
		if row.UseCase == useCase && row.Adapter == adapter && row.passed(e.matrix.StackKitsVersion) {
			return sortedIDs(row.VerifiedPhases)
		}
	}
	return nil
}

// releaseTag spells a CLI version the way receipts name a release.
func releaseTag(version string) string {
	if tag := "v" + strings.TrimPrefix(version, "v"); stableRelease.MatchString(tag) {
		return tag
	}
	return version
}
