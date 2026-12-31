// Package ownapplication records node custody for Homelab-owned application
// intent. Catalog and own workloads share the standalone Compose halves in
// internal/runtimeexecutor/nativehost; only own workloads are started there.
package ownapplication

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

const statePath = ".stackkit/own-applications/state.json"
const stateVersion = "stackkit.own-application-custody/v1"

type Record struct {
	TransitionFrom        *contract.Bundle `json:"transitionFrom,omitempty"`
	SecretsKept           bool             `json:"secretsKept,omitempty"`
	Generation            string           `json:"generation"`
	Bundle                contract.Bundle  `json:"bundle"`
	PreviousImage         string           `json:"previousImage,omitempty"`
	PreviousResolvedImage string           `json:"previousResolvedImage,omitempty"`
	// PreviousImages and PreviousResolvedImages carry the rollback custody of a
	// project, keyed by service name.
	PreviousImages         map[string]string `json:"previousImages,omitempty"`
	PreviousResolvedImages map[string]string `json:"previousResolvedImages,omitempty"`
	// Admission is the Guard C image identity of the running image, when the
	// update that installed it supplied one. PreviousAdmission is the identity
	// of the image a rollback restores, retained next to the image custody.
	Admission         *ImageAdmission `json:"admission,omitempty"`
	PreviousAdmission *ImageAdmission `json:"previousAdmission,omitempty"`
	State             string          `json:"state"`
	// Checkpoint is the data checkpoint of the latest tag update; its retained
	// copies stay until a later checkpoint or a data-deleting removal.
	Checkpoint *DataCheckpoint `json:"checkpoint,omitempty"`
	Revision   string          `json:"revision"`
	Operation  Operation       `json:"operation"`
}
type Operation struct {
	Firewall       *ownappfirewall.Receipt `json:"firewall,omitempty"`
	FirewallAction string                  `json:"firewallAction,omitempty"`
	ID             string                  `json:"id"`
	Action         string                  `json:"action"`
	RequestDigest  string                  `json:"requestDigest"`
	ReviewDigest   string                  `json:"reviewDigest"`
	Status         string                  `json:"status"`
	At             time.Time               `json:"at"`
}
type State struct {
	APIVersion   string                                        `json:"apiVersion"`
	Applications map[string]Record                             `json:"applications"`
	Signature    localevidence.OwnerLifecycleMutationSignature `json:"signature"`
}
type Request struct {
	Action           string                `json:"action"`
	Name             string                `json:"name"`
	Application      *contract.Application `json:"application,omitempty"`
	KeepSecrets      bool                  `json:"keepSecrets,omitempty"`
	ResolvedImage    string                `json:"resolvedImage,omitempty"`
	ResolvedImages   map[string]string     `json:"resolvedImages,omitempty"`
	SecretMaterial   map[string]string     `json:"-"`
	SecretCommitment string                `json:"secretCommitment,omitempty"`
	DeleteData       bool                  `json:"deleteData,omitempty"`
	OperationID      string                `json:"operationId,omitempty"`
	ReviewDigest     string                `json:"reviewDigest,omitempty"`
	DryRun           bool                  `json:"dryRun,omitempty"`
	OwnerApproved    bool                  `json:"-"`
	// ImageTag and AllowMajor name a tag update (UpdateImage), Service the
	// service of a v5 application it updates; Checkpoint names the data
	// checkpoint a rollback restores (RollbackWithCheckpoint). Each is part of
	// the request and so of the review digest.
	ImageTag   string `json:"imageTag,omitempty"`
	Service    string `json:"service,omitempty"`
	AllowMajor bool   `json:"allowMajor,omitempty"`
	Checkpoint string `json:"checkpoint,omitempty"`
	// ImageIdentity is the Guard C evidence of a tag update; Admission and
	// Canary are the receipt and failed-canary evidence of a reversal. Each is
	// part of the request and so of the review digest.
	ImageIdentity *ImageIdentityEvidence `json:"imageIdentity,omitempty"`
	Admission     *ImageAdmission        `json:"admission,omitempty"`
	Canary        *CanaryOutcome         `json:"canary,omitempty"`
}
type Result struct {
	FirewallRulesetDigest string                 `json:"firewallRulesetDigest,omitempty"`
	FirewallPolicyDigest  string                 `json:"firewallPolicyDigest,omitempty"`
	APIVersion            string                 `json:"apiVersion"`
	NetworkNotice         string                 `json:"networkNotice"`
	Action                string                 `json:"action"`
	DryRun                bool                   `json:"dryRun"`
	ReviewDigest          string                 `json:"reviewDigest,omitempty"`
	Record                Record                 `json:"record"`
	Compose               string                 `json:"compose,omitempty"`
	Route                 *accessgatetable.Route `json:"route,omitempty"`
	// Routes are the Access Gate entries of every web address of a v5
	// application, Route's first, with the paths each opens without the
	// Homelab sign-in.
	Routes           []accessgatetable.Route `json:"routes,omitempty"`
	BackupVolumes    []string                `json:"backupVolumes"`
	Observation      json.RawMessage         `json:"observation,omitempty"`
	ObservationError string                  `json:"observationError,omitempty"`
	// Trial is the answer of an isolated trial run (Trial), which has no record.
	Trial *TrialReport `json:"trial,omitempty"`
	// Outcome is the stable outcome code of this call: reviewed (dry run or
	// render), observed or observation_unavailable (status, logs), and for an
	// executed mutation created, updated, rolled_back, started, stopped,
	// restarted or removed; tried for a trial, whatever its verdict. A refused,
	// pending or denied call carries that outcome with a stable reasonCode and
	// the message in reason (OutcomeFor).
	Outcome    string `json:"outcome,omitempty"`
	ReasonCode string `json:"reasonCode,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// ErrPending marks a mutation whose runtime step failed after its signed
// write-ahead custody: its outcome is uncertain until status is inspected and a
// new reviewed operation reconciles it.
var ErrPending = errors.New("own application operation pending")

var observeFirewall = ownappfirewall.New

// executedOutcome names the outcome code of a completed mutation.
func executedOutcome(action string) string {
	switch action {
	case "create":
		return "created"
	case "update":
		return "updated"
	case "rollback":
		return "rolled_back"
	case "start":
		return "started"
	case "stop":
		return "stopped"
	case "restart":
		return "restarted"
	case "remove":
		return "removed"
	}
	return "observed"
}

// refusalCode is the reason code a refused image, trial, host protection or
// Internet access names itself.
func refusalCode(err error) string {
	var image *nativehost.ImageRefusal
	var trial *nativehost.TrialRefusal
	var unprotected *ownappfirewall.HostRefusal
	var unconnected *ownappfirewall.EgressRefusal
	switch {
	case errors.As(err, &image):
		return image.Code
	case errors.As(err, &trial):
		return trial.Code
	case errors.As(err, &unprotected):
		return ownappfirewall.HostRefusalCode
	case errors.As(err, &unconnected):
		return ownappfirewall.EgressRefusalCode
	}
	return ""
}

// OutcomeFor is the result a failed call reports: pending (reasonCode
// operation_pending) when signed custody already records the mutation as
// started, refused with the given reason code when nothing changed. Without
// one a refused image, trial, host protection or Internet access names its own.
func OutcomeFor(action, code string, err error) Result {
	outcome := "refused"
	if code == "" {
		code = refusalCode(err)
	}
	if errors.Is(err, ErrPending) {
		outcome, code = "pending", ReasonPending
	}
	return Result{APIVersion: "stackkit.own-application-result/v1", Action: action, Outcome: outcome, ReasonCode: code, Reason: err.Error(), BackupVolumes: []string{}}
}

func Mutating(action string) bool {
	return action == "create" || action == "update" || action == "rollback" || action == "start" || action == "stop" || action == "restart" || action == "remove"
}
func Execute(ctx context.Context, workspace string, installation contract.Installation, req Request) (Result, error) {
	if !contract.ValidName(req.Name) {
		return Result{}, errors.New("valid own application name is required")
	}
	switch req.Action {
	case "create", "update", "rollback", "start", "stop", "restart", "remove", "status", "logs", "render":
	default:
		return Result{}, errors.New("action must be create, update, rollback, start, stop, restart, remove, status, logs or render")
	}
	if req.KeepSecrets && (req.Action != "remove" || req.DeleteData) {
		return Result{}, errors.New("keep-secrets requires remove with retained data")
	}
	if req.SecretMaterial != nil {
		if req.Action != "create" && req.Action != "update" {
			return Result{}, errors.New("secret input is only admitted on create/update")
		}
		if req.Application == nil {
			return Result{}, errors.New("secret input needs its own application document")
		}
		for key, value := range req.SecretMaterial {
			if req.Application.ExpectedSecretRef(key) == "" || len(value) == 0 || len(value) > 8192 || strings.ContainsAny(value, "\x00\r\n") {
				return Result{}, errors.New("secret input must contain only declared own-application variables with bounded single-line values")
			}
		}
		raw, _ := json.Marshal(req.SecretMaterial)
		commitment, e := localevidence.OwnApplicationSecretCommitment(workspace, req.Name, raw)
		clear(raw)
		if e != nil {
			return Result{}, errors.New("secret review requires the existing private installation authority; offline render accepts references only")
		}
		req.SecretCommitment = commitment
	} else {
		req.SecretCommitment = ""
	}
	if (req.ImageTag != "" || req.AllowMajor) && req.Action != "update" {
		return Result{}, errors.New("image-tag and allow-major belong to a tag update")
	}
	if req.Service != "" && req.ImageTag == "" {
		return Result{}, errors.New("service belongs to a tag update")
	}
	if req.Checkpoint != "" && req.Action != "rollback" {
		return Result{}, errors.New("checkpoint belongs to a rollback that restores data")
	}
	if req.ImageIdentity != nil && req.Action != "update" {
		return Result{}, errors.New("image identity evidence belongs to one tag update")
	}
	if req.Admission != nil && req.Action != "rollback" {
		return Result{}, errors.New("image admission belongs to the reversal of one update")
	}
	if (req.Canary == nil) != (req.Admission == nil) {
		return Result{}, errors.New("a reversal requires both the image admission and the failed canary outcome")
	}
	if req.Canary != nil {
		if err := req.Canary.validate(time.Now().UTC()); err != nil {
			return Result{}, err
		}
	}
	if req.DeleteData && req.Action != "remove" {
		return Result{}, errors.New("delete-data is only admitted for remove")
	}
	if req.ResolvedImage != "" && (req.DryRun || req.Action != "create" && req.Action != "update") {
		return Result{}, errors.New("resolved-image is only admitted for executing create/update")
	}
	if len(req.ResolvedImages) != 0 && (req.DryRun || req.Action != "create" && req.Action != "update") {
		return Result{}, errors.New("resolved-images is only admitted for executing create/update")
	}
	if len(req.ResolvedImages) != 0 && req.Application != nil && !req.Application.IsProject() {
		return Result{}, errors.New("resolved-images belongs to a project application only")
	}
	var result Result
	run := func() error { var err error; result, err = execute(ctx, workspace, installation, req); return err }
	mutate := func() error { clearInterruptedTrial(ctx, workspace); return run() }
	if Mutating(req.Action) && !req.DryRun {
		if !req.OwnerApproved || !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`).MatchString(req.OperationID) {
			return result, errors.New("own application mutation requires --owner-approve and a stable --operation-id")
		}
		if req.ReviewDigest == "" {
			return result, errors.New("render the exact action with --dry-run, then pass its --review-digest")
		}
		err := lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, mutate)
		return result, err
	}
	err := run()
	return result, err
}
