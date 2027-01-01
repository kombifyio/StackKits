package ownapplication

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/confinedfs"
)

type AdoptionData struct {
	Service string `json:"service,omitempty"`
	// Name is the storage name inside a homelab.own-application/v5 service;
	// every earlier version keeps one volume named data per service.
	Name      string `json:"name,omitempty"`
	Source    string `json:"source"`
	MountPath string `json:"mountPath"`
	Volume    string `json:"volume"`
	Measured  bool   `json:"measured"`
	Files     int64  `json:"files,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"`
	FreeBytes int64  `json:"freeBytes,omitempty"`
	Digest    string `json:"digest,omitempty"`
}

func (d AdoptionData) volumeName() string {
	if d.Name == "" {
		return "data"
	}
	return d.Name
}

// key names one data source of a project: its service, or the service and the
// volume when services keep several.
func (d AdoptionData) key() string {
	if d.Name == "" {
		return d.Service
	}
	return d.Service + "-" + d.Name
}

// field is the plan row prefix of the data source.
func (d AdoptionData) field() string {
	if d.Name == "" {
		return d.Service + ".data"
	}
	return d.Service + ".data." + d.Name
}

// AdoptionOriginalContainer records one retained original container of a
// multi-service Compose project adoption so rollback, restore and release
// operate on every container of the project.
type AdoptionOriginalContainer struct {
	Service       string `json:"service,omitempty"`
	ContainerID   string `json:"containerId"`
	Running       bool   `json:"running"`
	RestartPolicy string `json:"restartPolicy"`
	DataSource    string `json:"dataSource,omitempty"`
	DataVolume    string `json:"dataVolume,omitempty"`
	DataDigest    string `json:"dataDigest,omitempty"`
	// Data replaces the three fields above in a homelab.own-application/v5
	// adoption, whose services keep several named volumes.
	Data []AdoptionOriginalData `json:"data,omitempty"`
}

// AdoptionOriginalData is one data source of a retained original, the named
// volume it was copied into and the checksum both had.
type AdoptionOriginalData struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Volume string `json:"volume,omitempty"`
	Digest string `json:"digest,omitempty"`
}

func (o AdoptionOriginalContainer) dataSources() []string {
	if len(o.Data) == 0 && o.DataSource != "" {
		return []string{o.DataSource}
	}
	sources := make([]string, 0, len(o.Data))
	for _, data := range o.Data {
		sources = append(sources, data.Source)
	}
	return sources
}

func (o AdoptionOriginalContainer) copiedInto(volume string) bool {
	return o.DataVolume == volume || slices.ContainsFunc(o.Data, func(data AdoptionOriginalData) bool { return data.Volume == volume })
}

// recordCopy keeps the volume, and once copied the checksum, of one data source.
func (o *AdoptionOriginalContainer) recordCopy(sd AdoptionData) {
	if sd.Name == "" {
		o.DataVolume, o.DataDigest = sd.Volume, sd.Digest
		return
	}
	for i := range o.Data {
		if o.Data[i].Name == sd.Name {
			o.Data[i].Volume, o.Data[i].Digest = sd.Volume, sd.Digest
		}
	}
}

type AdoptionCheckpoint struct {
	APIVersion         string                      `json:"apiVersion"`
	Name               string                      `json:"name"`
	ContainerID        string                      `json:"containerId"`
	ComposeProject     string                      `json:"composeProject,omitempty"`
	OriginalContainers []AdoptionOriginalContainer `json:"originalContainers,omitempty"`
	PlanDigest         string                      `json:"planDigest"`
	OperationID        string                      `json:"operationId"`
	// Generation is the generation of the application this adoption created. It
	// stays through every later start, stop, restart and update, unlike the
	// operation, and ends with the removal of that application.
	Generation            string                       `json:"generation,omitempty"`
	OriginalRunning       bool                         `json:"originalRunning"`
	OriginalRestartPolicy string                       `json:"originalRestartPolicy"`
	DataSource            string                       `json:"dataSource,omitempty"`
	DataVolume            string                       `json:"dataVolume,omitempty"`
	DataDigest            string                       `json:"dataDigest,omitempty"`
	Phase                 string                       `json:"phase"`
	Error                 string                       `json:"error,omitempty"`
	SourceImage           string                       `json:"sourceImage,omitempty"`
	SourceImages          map[string]string            `json:"sourceImages,omitempty"`
	IntegrationOptions    *contract.IntegrationOptions `json:"integrationOptions,omitempty"`
	At                    time.Time                    `json:"at"`
	// RetainUntil ends the --restore-original window of an adopted original.
	RetainUntil time.Time `json:"retainUntil,omitzero"`
}

func (c AdoptionCheckpoint) originals() []AdoptionOriginalContainer {
	if len(c.OriginalContainers) > 0 {
		return c.OriginalContainers
	}
	return []AdoptionOriginalContainer{{
		ContainerID:   c.ContainerID,
		Running:       c.OriginalRunning,
		RestartPolicy: c.OriginalRestartPolicy,
		DataSource:    c.DataSource,
		DataVolume:    c.DataVolume,
		DataDigest:    c.DataDigest,
	}}
}

type AdoptionResult struct {
	APIVersion    string                `json:"apiVersion"`
	Phase         string                `json:"phase"`
	ContainerID   string                `json:"containerId"`
	ContainerName string                `json:"containerName"`
	Name          string                `json:"name,omitempty"`
	Admissible    bool                  `json:"admissible"`
	PlanDigest    string                `json:"planDigest,omitempty"`
	Rows          []AdoptionRow         `json:"rows"`
	Application   *contract.Application `json:"application,omitempty"`
	// HiddenKeys names every environment variable whose value moved into
	// secret custody (all non-empty values); SecretKeys the ones classified as
	// credentials by name or --secret-env. Values never appear.
	HiddenKeys []string `json:"hiddenKeys"`
	SecretKeys []string `json:"secretKeys"`
	// Outcome is the machine outcome a control plane notifies on: inspected,
	// planned, refused, adopted, rolled_back, rollback_failed, verified,
	// unhealthy, restored, released.
	Outcome string `json:"outcome"`
	// RetainUntil is the end of the window in which --restore-original
	// returns to the original; the original is never deleted automatically.
	RetainUntil        *time.Time                   `json:"retainUntil,omitempty"`
	OutboundInternet   bool                         `json:"outboundInternet"`
	PublishedPorts     []contract.PublishedPort     `json:"publishedPorts"`
	SourceImage        string                       `json:"sourceImage,omitempty"`
	SourceImages       map[string]string            `json:"sourceImages,omitempty"`
	IntegrationOptions *contract.IntegrationOptions `json:"integrationOptions,omitempty"`
	Data               *AdoptionData                `json:"data,omitempty"`
	ServiceData        []AdoptionData               `json:"serviceData,omitempty"`
	// DowntimeSeconds estimates the downtime of the recreation (stop, copy,
	// start); the stability window follows it with the application running.
	DowntimeSeconds int64               `json:"downtimeSeconds,omitempty"`
	ReviewDigest    string              `json:"reviewDigest,omitempty"`
	Checkpoint      *AdoptionCheckpoint `json:"checkpoint,omitempty"`
	OwnApplication  *Result             `json:"ownApplication,omitempty"`
	// Target is the installed application --into fills with the data instead
	// of rebuilding the container.
	Target        *ImportTarget     `json:"target,omitempty"`
	OriginalState string            `json:"originalState,omitempty"`
	PortProbes    map[string]string `json:"portProbes,omitempty"`
	Notice        string            `json:"notice"`
}

func checkpointPath(name string) string { return adoptionDirectory + "/" + name + ".json" }

func loadCheckpoint(workspace, name string) (AdoptionCheckpoint, bool, error) {
	var checkpoint AdoptionCheckpoint
	if !contract.ValidName(name) {
		return checkpoint, false, errors.New("valid own application name is required")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return checkpoint, false, err
	}
	defer root.Close()
	t, err := root.BeginTransaction()
	if err != nil {
		return checkpoint, false, err
	}
	defer t.Close()
	raw, _, err := t.ReadStableBounded(checkpointPath(name), 64<<10)
	if errors.Is(err, os.ErrNotExist) {
		return checkpoint, false, nil
	}
	if err != nil {
		return checkpoint, false, err
	}
	if json.Unmarshal(raw, &checkpoint) != nil || checkpoint.APIVersion != adoptionCheckpointVersion || checkpoint.Name != name {
		return checkpoint, false, errors.New("own application adoption checkpoint is malformed")
	}
	return checkpoint, true, nil
}

func listCheckpoints(workspace string) ([]AdoptionCheckpoint, error) {
	state, err := Load(workspace)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for name := range state.Applications {
		names[name] = true
	}
	entries, err := os.ReadDir(workspace + "/" + adoptionDirectory)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		if name, ok := strings.CutSuffix(entry.Name(), ".json"); ok && contract.ValidName(name) {
			names[name] = true
		}
	}
	var checkpoints []AdoptionCheckpoint
	for name := range names {
		checkpoint, found, err := loadCheckpoint(workspace, name)
		if err != nil {
			return nil, err
		}
		if found {
			checkpoints = append(checkpoints, checkpoint)
		}
	}
	return checkpoints, nil
}

func saveCheckpoint(workspace string, checkpoint AdoptionCheckpoint) error {
	raw, err := json.Marshal(checkpoint)
	if err != nil {
		return err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	t, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	if err = t.MkdirAll(adoptionDirectory, 0700); err != nil {
		t.Close()
		return err
	}
	t.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(checkpointPath(checkpoint.Name), raw)
	return err
}
