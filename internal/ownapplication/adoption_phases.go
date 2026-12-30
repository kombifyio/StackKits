package ownapplication

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const (
	// adoptionRetention is the window in which --restore-original returns to
	// the original. The original is never deleted automatically.
	adoptionRetention = 7 * 24 * time.Hour
	// adoptionStabilityWindow is how long the rebuilt container must keep
	// running without a restart before the adoption counts as successful.
	adoptionStabilityWindow = 2 * time.Minute
	// adoptionCopyRate is the conservative copy rate the downtime estimate
	// assumes (bytes per second).
	adoptionCopyRate = 50 << 20
)

var operationID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,100}$`)
var verifyAdoptionImageDigest = nativehost.VerifyOwnApplicationImageDigest

// plan adds the node: the admitted document, its own-application review, the
// registry check, the data copy size and the expected downtime.
func plan(ctx context.Context, workspace string, docker nativehost.OwnAdoptionDocker, req AdoptionRequest) (*adoptionPlan, error) {
	p, err := observe(ctx, docker, req)
	if err != nil {
		return nil, err
	}
	app := p.result.Application
	i := req.Installation
	app.Hostname = app.WorkloadRef() + "." + i.Domain
	for idx := range app.Routes {
		app.Routes[idx].Hostname = app.Hostname
	}
	if app.IsProject() {
		for idx := range p.result.ServiceData {
			sd := &p.result.ServiceData[idx]
			volume := localbackuppolicy.StandaloneComposeVolumeName(app.WorkloadRef(), i.NodeRef, sd.Service, sd.volumeName())
			sd.Volume = volume
			if _, err := docker.InspectVolume(ctx, volume); err == nil {
				prior, found, err := loadCheckpoint(workspace, app.Name)
				reusable := false
				if err == nil && found && prior.ContainerID == p.result.ContainerID && prior.Phase == "rolled-back" {
					for _, orig := range prior.originals() {
						if orig.copiedInto(volume) {
							reusable = true
							break
						}
					}
				}
				if reusable {
					p.row("data_volume_replaced", sd.field()+"-volume", RowChanged, volume, "replaced", "the copy a rolled-back adoption of this project left is replaced by a fresh copy", "volume", volume, "service", sd.Service)
				} else {
					p.refuse("refused_existing_application_volume", sd.field()+"-volume", volume, "the application volume already exists and may hold retained data (for example of a removed or restored application); remove it yourself or choose another --name", "volume", volume, "service", sd.Service)
				}
			}
		}
	} else if p.result.Data != nil {
		volume := localbackuppolicy.StandaloneComposeVolumeName(app.WorkloadRef(), i.NodeRef, "app", "data")
		p.result.Data.Volume = volume
		// The copy empties its destination first, so an existing volume is
		// only reused when it is the copy a rolled-back adoption of this same
		// container left. Retained data of any other application is refused.
		if _, err := docker.InspectVolume(ctx, volume); err == nil {
			prior, found, err := loadCheckpoint(workspace, app.Name)
			switch {
			case err == nil && found && prior.ContainerID == p.result.ContainerID && prior.DataVolume == volume && prior.Phase == "rolled-back":
				p.row("data_volume_replaced", "data-volume", RowChanged, volume, "replaced", "the copy a rolled-back adoption of this container left is replaced by a fresh copy", "volume", volume)
			default:
				p.refuse("refused_existing_application_volume", "data-volume", volume, "the application volume already exists and may hold retained data (for example of a removed or restored application); remove it yourself or choose another --name", "volume", volume)
			}
		}
	}
	admissible := !hasRefusal(p.result.Rows)
	if admissible {
		if err := app.Validate(); err != nil {
			p.refuse("refused_contract", "contract", "", err.Error())
			admissible = false
		}
	}
	if admissible {
		if app.IsProject() {
			for _, svc := range app.Services {
				if err := verifyAdoptionImageDigest(ctx, svc.Image); err != nil {
					p.refuse("refused_registry_image", svc.Name+".registry", svc.Image, err.Error(), "image", svc.Image, "service", svc.Name)
					admissible = false
				}
			}
		} else if err := verifyAdoptionImageDigest(ctx, app.Image); err != nil {
			p.refuse("refused_registry_image", "registry", app.Image, err.Error(), "image", app.Image)
			admissible = false
		}
	}
	if admissible {
		review := Request{Action: "create", Name: app.Name, Application: app, DryRun: true, SecretMaterial: secretMaterial(p.secrets)}
		if req.Offline {
			review = Request{Action: "render", Name: app.Name, Application: app, DryRun: true}
		}
		reviewed, err := Execute(ctx, workspace, i, review)
		switch {
		case err != nil && app.OutboundEnabled():
			p.refuse("refused_review_outbound", "review", "", err.Error()+"; to adopt without Internet access (published ports stay), plan again with --no-outbound")
			admissible = false
		case err != nil:
			p.refuse("refused_review", "review", "", err.Error())
			admissible = false
		default:
			p.result.ReviewDigest = reviewed.ReviewDigest
		}
	}
	var copySeconds int64
	if app.IsProject() && len(p.result.ServiceData) > 0 {
		var totalBytes, minFree int64
		hasFree := false
		for idx := range p.result.ServiceData {
			sd := &p.result.ServiceData[idx]
			switch {
			case req.Offline || req.HelperImage == "":
				p.volatile("data_size_not_measured", sd.field()+"-size", RowKept, sd.Source, "", "not measured: an offline plan has no installed backup helper", "source", sd.Source, "service", sd.Service)
			default:
				files, bytes, free, err := docker.Measure(ctx, req.HelperImage, "measure-"+app.Name+"-"+sd.key(), p.serviceSources[sd.key()])
				if err != nil {
					p.volatile("refused_data_unmeasurable", sd.field()+"-size", RowRefused, sd.Source, "", "the data source could not be measured: "+err.Error(), "source", sd.Source, "service", sd.Service)
					admissible = false
					continue
				}
				totalBytes += bytes
				if !hasFree || free < minFree {
					minFree = free
					hasFree = true
				}
				if 2*bytes > free || 2*totalBytes > minFree {
					p.volatile("refused_data_disk_space", sd.field()+"-size", RowRefused, fmt.Sprintf("%d bytes", totalBytes), fmt.Sprintf("%d bytes free", minFree), "the copy needs at least twice its size free on the Docker volume filesystem", "bytes", strconv.FormatInt(totalBytes, 10), "freeBytes", strconv.FormatInt(minFree, 10), "service", sd.Service)
					admissible = false
					continue
				}
				sd.Measured, sd.Files, sd.Bytes, sd.FreeBytes = true, files, bytes, free
				copySeconds += 2 * bytes / adoptionCopyRate
				p.volatile("data_size_measured", sd.field()+"-size", RowKept, fmt.Sprintf("%d bytes in %d files", bytes, files), fmt.Sprintf("%d bytes free (at least 2x needed)", free), "copied with the source mounted read-only and checked by checksum; the original volume is never changed or renamed", "bytes", strconv.FormatInt(bytes, 10), "files", strconv.FormatInt(files, 10), "freeBytes", strconv.FormatInt(free, 10), "service", sd.Service)
			}
		}
	} else if p.source != nil {
		switch {
		case req.Offline || req.HelperImage == "":
			p.volatile("data_size_not_measured", "data-size", RowKept, p.result.Data.Source, "", "not measured: an offline plan has no installed backup helper", "source", p.result.Data.Source)
		default:
			files, bytes, free, err := docker.Measure(ctx, req.HelperImage, "measure-"+app.Name, *p.source)
			switch {
			case err != nil:
				p.volatile("refused_data_unmeasurable", "data-size", RowRefused, p.result.Data.Source, "", "the data source could not be measured: "+err.Error(), "source", p.result.Data.Source)
				admissible = false
			case 2*bytes > free:
				p.volatile("refused_data_disk_space", "data-size", RowRefused, fmt.Sprintf("%d bytes", bytes), fmt.Sprintf("%d bytes free", free), "the copy needs at least twice its size free on the Docker volume filesystem", "bytes", strconv.FormatInt(bytes, 10), "freeBytes", strconv.FormatInt(free, 10))
				admissible = false
			default:
				p.result.Data.Measured, p.result.Data.Files, p.result.Data.Bytes, p.result.Data.FreeBytes = true, files, bytes, free
				copySeconds = 2 * bytes / adoptionCopyRate // copy plus checksum
				p.volatile("data_size_measured", "data-size", RowKept, fmt.Sprintf("%d bytes in %d files", bytes, files), fmt.Sprintf("%d bytes free (at least 2x needed)", free), "copied with the source mounted read-only and checked by checksum; the original volume is never changed or renamed", "bytes", strconv.FormatInt(bytes, 10), "files", strconv.FormatInt(files, 10), "freeBytes", strconv.FormatInt(free, 10))
			}
		}
	}
	downtime := 30 + copySeconds + 60
	p.result.DowntimeSeconds = downtime
	p.volatile("downtime_estimated", "downtime", RowChanged, "running", fmt.Sprintf("about %d s, at most %d s before rollback", downtime, downtime+int64(adoptionStabilityWindow.Seconds())), "stop (up to 30 s), data copy and checksum, start and HTTP readiness (up to 60 s); the new container then has to stay up for a 2-minute stability window", "seconds", strconv.FormatInt(downtime, 10), "maxSeconds", strconv.FormatInt(downtime+int64(adoptionStabilityWindow.Seconds()), 10))
	readinessPort := app.HTTPPort
	if app.IsProject() {
		readinessPort = app.RouteList()[0].Port
	}
	p.result.Rows = append(p.result.Rows, readinessRow(ctx, p, readinessPort))
	p.result.Admissible = admissible
	p.result.PlanDigest = planDigest(p, req)
	p.result.Outcome = "planned"
	if admissible {
		p.result.Notice = "Nothing has changed yet. Adopting stops the original and recreates it as a new container (new container ID) with about " + strconv.FormatInt(downtime, 10) + " s of downtime. Run --phase adopt --plan-digest " + p.result.PlanDigest + " --operation-id <id> --owner-approve; on any failure the original starts again."
	} else {
		p.result.Outcome = "refused"
		p.result.Notice = "Not admissible: see the refused rows. Nothing has changed."
	}
	if req.Offline {
		p.result.Notice += " Offline plan: adoption needs the installed node."
	}
	return p, nil
}

func (p *adoptionPlan) volatile(code, field, status, observed, adopted, reason string, values ...string) {
	p.result.Rows = append(p.result.Rows, AdoptionRow{Code: code, Values: rowValues(values), Field: field, Status: status, Observed: observed, Adopted: adopted, Reason: reason, volatile: true})
}

// readinessRow probes the original as the rebuilt application will be
// probed: HTTP 2xx/3xx on / at the routed port, no redirects followed.
func readinessRow(ctx context.Context, p *adoptionPlan, port int) AdoptionRow {
	row := AdoptionRow{Code: "readiness_not_probed", Values: map[string]string{"port": strconv.Itoa(port)}, Field: "readiness", Status: RowKept, Reason: "the application must answer HTTP 2xx/3xx on / at its web port before the route opens", volatile: true}
	address, err := netip.ParseAddr(p.address)
	if !p.running || port == 0 || err != nil || !address.IsPrivate() {
		row.Observed = "not probed (original not running or has no private bridge address)"
		return row
	}
	status, err := probeHTTP(ctx, net.JoinHostPort(address.String(), strconv.Itoa(port)))
	if err != nil {
		row.Code, row.Status, row.Observed = "readiness_no_answer", RowChanged, "no answer from the original: "+err.Error()
		row.Reason += "; adopt fails safely and restarts the original if the rebuilt one does not answer"
		return row
	}
	row.Code, row.Observed = "readiness_answered", "original answered HTTP "+strconv.Itoa(status)
	row.Values["httpStatus"] = strconv.Itoa(status)
	if status < 200 || status >= 400 {
		row.Code, row.Status = "readiness_wrong_status", RowChanged
		row.Reason += "; this original does not, so adopt would fail safely and restart it — choose another --http-port"
	}
	return row
}

func probeHTTP(ctx context.Context, hostPort string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+hostPort+"/", nil)
	if err != nil {
		return 0, err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{Proxy: nil}}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	response.Body.Close()
	return response.StatusCode, nil
}

func planDigest(p *adoptionPlan, req AdoptionRequest) string {
	rows := []AdoptionRow{}
	for _, row := range p.result.Rows {
		if !row.volatile {
			rows = append(rows, row)
		}
	}
	return hash(struct {
		ContainerID           string
		Application           *contract.Application
		HiddenKeys            []string
		SecretKeys            []string
		Rows                  []AdoptionRow
		Source                *nativehost.OwnAdoptionMount
		ServiceSources        map[string]nativehost.OwnAdoptionMount
		Originals             []AdoptionOriginalContainer
		AdoptComposeProject   bool
		HTTPService           string
		SecurityObservability bool
		MonitoringIntegration bool
		Installation          contract.Installation
		HelperImage           string
		Offline               bool
	}{p.result.ContainerID, p.result.Application, p.result.HiddenKeys, p.result.SecretKeys, rows, p.source, p.serviceSources, p.originals, req.AdoptComposeProject, req.HTTPService, req.SecurityObservability, req.MonitoringIntegration, req.Installation, req.HelperImage, req.Offline})
}
