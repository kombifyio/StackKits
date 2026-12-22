package diagnose

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/mcpagents"
	"github.com/kombifyio/stackkits/internal/nodelease"
)

const (
	SpoolPendingRelDir  = spoolDir + "/pending"
	SpoolReceiptsRelDir = spoolDir + "/receipts"
	SpoolJobSchema      = "stackkit.host-exec-job/v1"
	SpoolReceiptSchema  = "stackkit.host-exec-receipt/v1"
)

// SpoolJob is written by stackkit-server into the host-owned spool directory
// and consumed by the host-side `stackkit host-exec` oneshot (ADR-0051).
// Jobs carry argument values and workspace references only — NEVER secret values.
type SpoolJob struct {
	SchemaVersion string       `json:"schemaVersion"`
	JobID         string       `json:"jobId"`
	AgentID       string       `json:"agentId"`
	Action        RepairAction `json:"action"`
	SignatureID   string       `json:"signatureId,omitempty"`
	Target        string       `json:"target,omitempty"`
	Argv          []string     `json:"argv,omitempty"`
	ApprovalID    string       `json:"approvalId,omitempty"`
	Digest        string       `json:"digest"`
	CreatedAt     time.Time    `json:"createdAt"`
}

// SpoolReceipt is the durable, tamper-evident host-exec outcome record.
type SpoolReceipt struct {
	SchemaVersion string       `json:"schemaVersion"`
	JobID         string       `json:"jobId"`
	AgentID       string       `json:"agentId"`
	Action        RepairAction `json:"action"`
	Status        string       `json:"status"` // succeeded, denied_revoked, denied_approval, denied_circuit_breaker, denied_hard_stop, failed
	Detail        string       `json:"detail"`
	ExecutedAt    time.Time    `json:"executedAt"`
}

// WatchdogDNSPlan describes the exact fallback DNS policy when AdGuard dies
// (ADR-0051 / §6.1.3).
type WatchdogDNSPlan struct {
	OfflineLocalOnly bool     `json:"offlineLocalOnly"`
	FallbackDNS      []string `json:"fallbackDns,omitempty"`
	DegradedOnly     bool     `json:"degradedOnly"`
	Detail           string   `json:"detail"`
}

// ResolveWatchdogDNS enforces the strict ADR-0051 DNS resilience boundary:
//   - Connected mode: uses pinned fallback resolvers (Quad9/Cloudflare) if AdGuard dies.
//   - Offline / Local-Only mode (lab.home): uses ONLY an explicit local LAN/host
//     fallback resolver or reports `degraded` — NEVER public DNS!
func ResolveWatchdogDNS(offlineLocalOnly bool, localLANFallback string) WatchdogDNSPlan {
	if offlineLocalOnly {
		lan := strings.TrimSpace(localLANFallback)
		if lan != "" && isPrivateOrLoopbackIP(lan) {
			return WatchdogDNSPlan{
				OfflineLocalOnly: true,
				FallbackDNS:      []string{lan},
				DegradedOnly:     false,
				Detail:           "offline/local-only mode uses local LAN fallback resolver only (zero public DNS)",
			}
		}
		return WatchdogDNSPlan{
			OfflineLocalOnly: true,
			FallbackDNS:      nil,
			DegradedOnly:     true,
			Detail:           "offline/local-only mode refuses public DNS fallback; reporting degraded until local AdGuard recovers",
		}
	}
	return WatchdogDNSPlan{
		OfflineLocalOnly: false,
		FallbackDNS:      []string{"9.9.9.9", "1.1.1.1"},
		DegradedOnly:     false,
		Detail:           "connected mode uses pinned fallback resolvers while AdGuard recovers",
	}
}

func isPrivateOrLoopbackIP(ip string) bool {
	return strings.HasPrefix(ip, "127.") ||
		strings.HasPrefix(ip, "10.") ||
		strings.HasPrefix(ip, "192.168.") ||
		strings.HasPrefix(ip, "172.16.") ||
		strings.HasPrefix(ip, "172.17.") ||
		strings.HasPrefix(ip, "172.18.") ||
		strings.HasPrefix(ip, "172.19.") ||
		strings.HasPrefix(ip, "172.2") ||
		strings.HasPrefix(ip, "172.30.") ||
		strings.HasPrefix(ip, "172.31.") ||
		ip == "::1" ||
		strings.HasPrefix(strings.ToLower(ip), "fd")
}

// ComputeSpoolJobDigest binds agent, action, target, and argv deterministically.
func ComputeSpoolJobDigest(job SpoolJob) string {
	payload := strings.Join([]string{
		strings.TrimSpace(job.AgentID),
		string(job.Action),
		strings.TrimSpace(job.Target),
		strings.Join(job.Argv, "\x00"),
	}, "|")
	sum := sha256.Sum256([]byte(payload))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// EnqueueSpoolJob writes a validated job into `.stackkit/mcp/spool/pending/`.
func EnqueueSpoolJob(workspace string, job SpoolJob) (string, error) {
	if strings.TrimSpace(job.JobID) == "" || strings.TrimSpace(job.AgentID) == "" || strings.TrimSpace(string(job.Action)) == "" {
		return "", errors.New("spool job requires jobId, agentId, and action")
	}
	if strings.ContainsAny(job.JobID, "/\\..") {
		return "", errors.New("spool jobId must be a safe single filename token")
	}
	job.SchemaVersion = SpoolJobSchema
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now().UTC()
	}
	job.Digest = ComputeSpoolJobDigest(job)

	name := job.JobID + ".json"
	target := path.Join(SpoolPendingRelDir, name)
	err := withRepairSpool(workspace, func(s repairSpool) error {
		if err := s.tx.MkdirAll(SpoolPendingRelDir, 0o700); err != nil {
			return err
		}
		// The first job may have created the whole directory chain. Persist
		// each parent entry before acknowledging the job itself.
		for dir := spoolDir; ; dir = path.Dir(dir) {
			if err := s.syncDir(dir); err != nil {
				return err
			}
			if dir == "." {
				break
			}
		}
		if err := s.requireUnused(name); err != nil {
			return err
		}
		return s.publish(target, job)
	})
	if err != nil {
		return "", err
	}
	return filepath.Join(workspace, filepath.FromSlash(target)), nil
}

// ProcessSpoolOnce drains pending host-exec jobs under ADR-0051 rules:
// 1. Verifies digest integrity.
// 2. Discards any job from a revoked agent (recording denied_revoked receipt).
// 3. Evaluates hard-stop snapshot posture & effect-based authorization.
// 4. Enforces circuit breaker (max 2 auto-repairs/signature/hour) on open-default runs.
// 5. Runs executor callback and writes durable receipt.
//
// A disk-floor hard stop still admits the bounded gc-dangling-images self-heal
// (D-2026-12-11-02 Rule 7); a stale snapshot blocks every action.
func ProcessSpoolOnce(
	workspace string,
	snapshot ObservationSnapshot,
	now time.Time,
	execute func(job SpoolJob) error,
) ([]SpoolReceipt, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if _, err := os.Stat(filepath.Join(workspace, filepath.FromSlash(spoolDir))); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	// Host jobs change the node, so a batch runs only under the unified node
	// action_lease. A held lease leaves every job queued for the next run and
	// returns *nodelease.HeldError (ADR-0054 §1, ADR-0051).
	lease, err := nodelease.Acquire(workspace, nodelease.ActorHostExec, "host-exec-spool")
	if err != nil {
		return nil, err
	}
	defer func() { _ = lease.Release() }()
	var receipts []SpoolReceipt
	err = withRepairSpool(workspace, func(s repairSpool) error {
		policy, err := LoadRepairPolicy(workspace)
		if err != nil {
			return err
		}
		batch := hostJobBatch{
			now: now.UTC(), snapshot: snapshot, policy: policy, execute: execute,
			agents: mcpagents.Open(workspace), breaker: OpenCircuitBreaker(workspace),
		}
		batch.breaker.Now = func() time.Time { return now }
		receipts, err = s.drain(batch.process)
		return err
	})
	return receipts, err
}

type hostJobBatch struct {
	now      time.Time
	snapshot ObservationSnapshot
	policy   RepairPolicy
	agents   *mcpagents.Store
	breaker  *CircuitBreakerStore
	execute  func(SpoolJob) error
}

func (batch hostJobBatch) process(id string, raw []byte) SpoolReceipt {
	receipt := SpoolReceipt{SchemaVersion: SpoolReceiptSchema, JobID: id, ExecutedAt: batch.now}
	var job SpoolJob
	if err := json.Unmarshal(raw, &job); err != nil || job.SchemaVersion != SpoolJobSchema || id == "" || job.JobID != id {
		receipt.Status = "failed"
		receipt.Detail = "invalid host job record"
		return receipt
	}
	receipt.AgentID, receipt.Action = job.AgentID, job.Action

	// 1. Verify digest.
	if job.Digest != ComputeSpoolJobDigest(job) {
		receipt.Status = "failed"
		receipt.Detail = "spool job digest mismatch; discarded"
		return receipt
	}

	// 2. Verify agent is not revoked (local agents stored in .stackkit/mcp/agents.json).
	if !mcpagents.IsGatewayAgent(job.AgentID) && job.AgentID != "owner-cli" && job.AgentID != "watchdog" {
		known, active, checkErr := isAgentActive(batch.agents, job.AgentID)
		if checkErr != nil || !known || !active {
			receipt.Status = "denied_revoked"
			receipt.Detail = "agent credential is unknown or revoked; queued job discarded"
			return receipt
		}
	}

	// 3. Hard-stop check on stale or host-degraded snapshot. A stale snapshot
	//    always blocks; a disk-floor hard stop admits only the bounded
	//    gc-dangling-images self-heal (D-2026-12-11-02 Rule 7).
	stale := batch.snapshot.IsStale(batch.now, DefaultMaxSnapshotAge)
	if stale || (len(batch.snapshot.HardStopReasons) > 0 && !hardStopAdmitsDiskSelfHeal(batch.snapshot, job.Action)) {
		receipt.Status = "denied_hard_stop"
		receipt.Detail = fmt.Sprintf("hard-stop active (stale=%v reasons=%v); manual intervention required", stale, batch.snapshot.HardStopReasons)
		return receipt
	}

	// 4. Verify effect-based authorization (and owner approval if required).
	hasApproval := strings.TrimSpace(job.ApprovalID) != ""
	decision, authErr := EvaluateRepairAuthorization(job.Action, batch.policy, hasApproval)
	if authErr != nil {
		receipt.Status = "denied_approval"
		receipt.Detail = authErr.Error()
		return receipt
	}

	// An admitted job has no effect until an executor actually runs.
	if batch.execute == nil {
		receipt.Status = "failed"
		receipt.Detail = "Host repair executor unavailable. No action ran."
		return receipt
	}

	// 5. Enforce circuit breaker on open-default autonomous repairs.
	if decision.AllowedWithoutApprove {
		sig := strings.TrimSpace(job.SignatureID)
		if sig == "" {
			sig = string(job.Action)
		}
		if _, cbErr := batch.breaker.CheckAndRecord(sig); cbErr != nil {
			receipt.Status = "denied_circuit_breaker"
			receipt.Detail = cbErr.Error()
			return receipt
		}
	}

	if execErr := batch.execute(job); execErr != nil {
		receipt.Status = "failed"
		receipt.Detail = RedactSecrets(execErr.Error())
	} else {
		receipt.Status = "succeeded"
		receipt.Detail = decision.Reason
	}
	return receipt
}

// hardStopAdmitsDiskSelfHeal reports whether a repair may still run while the
// snapshot is hard-stopped. Only gc-dangling-images is admitted, only when the
// sole hard-stop reason is disk-full-floor, and only through the ordinary
// authorization path, so owner narrowing (RequireApprovalFor /
// DisableAutoRepairGlobal) and the 2/signature/hour circuit breaker still apply.
// Any other action or hard-stop reason stays blocked (D-2026-12-11-02 Rule 7).
func hardStopAdmitsDiskSelfHeal(snapshot ObservationSnapshot, action RepairAction) bool {
	if action != RepairGCDanglingImages {
		return false
	}
	return len(snapshot.HardStopReasons) == 1 && snapshot.HardStopReasons[0] == "disk-full-floor"
}

func isAgentActive(store *mcpagents.Store, agentID string) (known bool, active bool, err error) {
	list, err := store.List()
	if err != nil {
		return false, false, err
	}
	for _, a := range list {
		if a.ID == agentID {
			return true, a.Active(), nil
		}
	}
	return false, false, nil
}

// RenderSystemdUnits returns the host-side systemd unit definitions for
// `stackkit-watchdog.timer` (5-min oneshot) and `stackkit-host-exec.path`
// (ADR-0051 — zero always-on daemon).
func RenderSystemdUnits(stackkitBinary, workspace string) map[string]string {
	return map[string]string{
		"stackkit-watchdog.service": fmt.Sprintf(`[Unit]
Description=StackKits Host-Side Watchdog & Redacted Observation Snapshot (ADR-0051)
After=network-online.target docker.service

[Service]
Type=oneshot
WorkingDirectory=%s
ExecStart=%s watchdog --once
`, workspace, stackkitBinary),
		"stackkit-watchdog.timer": `[Unit]
Description=Run StackKits host-side watchdog every 5 minutes (ADR-0051)

[Timer]
OnBootSec=2min
OnUnitActiveSec=5min
AccuracySec=30s

[Install]
WantedBy=timers.target
`,
		"stackkit-host-exec.path": fmt.Sprintf(`[Unit]
Description=Watch StackKits MCP host-exec spool directory (ADR-0051)

[Path]
DirectoryNotEmpty=%s/.stackkit/mcp/spool/pending
MakeDirectory=true

[Install]
WantedBy=multi-user.target
`, workspace),
		"stackkit-host-exec.service": fmt.Sprintf(`[Unit]
Description=Execute one queued StackKits MCP host-exec repair spool batch (ADR-0051)
After=docker.service

[Service]
Type=oneshot
WorkingDirectory=%s
ExecStart=%s host-exec --once
`, workspace, stackkitBinary),
	}
}
