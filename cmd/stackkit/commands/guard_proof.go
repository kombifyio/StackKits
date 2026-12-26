package commands

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/guardproof/attackpath"
	"github.com/kombifyio/stackkits/internal/guardproof/backupsurvival"
	"github.com/kombifyio/stackkits/internal/guardproof/exposureproof"
	"github.com/kombifyio/stackkits/internal/guardproof/fencedrecovery"
	"github.com/kombifyio/stackkits/internal/guardproof/offlinerecovery"
	"github.com/spf13/cobra"
)

const maxGuardProofDocumentBytes = 8 << 20

func init() {
	rootCmd.AddCommand(newGuardProofCommand())
}

func newGuardProofCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "guard-proof",
		Short: "Evaluate and verify deterministic Guard proof evidence and receipts (Standard Mode)",
		Long: `Run deterministic, fail-closed Guard proof evaluators and receipt verifiers
for attack paths, backup survival, exposure proofs, fenced recovery, and
offline cached recovery.

All commands stay within the Standard Mode boundary: they never act as a
standalone Advanced executor and never invent passing evidence when inputs are
missing, malformed, or stale.`,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
	}
	cmd.AddCommand(
		newGuardProofAttackPathCommand(),
		newGuardProofBackupSurvivalCommand(),
		newGuardProofExposureCommand(),
		newGuardProofFencedRecoveryCommand(),
		newGuardProofOfflineRecoveryCommand(),
	)
	return cmd
}

// ---------------------------------------------------------------------------
// 1. Guard B — Attack paths (internal/guardproof/attackpath)
// ---------------------------------------------------------------------------

func newGuardProofAttackPathCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "attack-path",
		Short: "Evaluate consequential attack paths and verify repair closure",
	}

	var snapshotFile, nowText, outputPath string
	evaluate := &cobra.Command{
		Use:   "evaluate",
		Short: "Evaluate an attack-path Snapshot JSON into a stackkit.attack-path-report/v1 report",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			now, err := parseOptionalRFC3339(nowText)
			if err != nil {
				return err
			}
			var snapshot attackpath.Snapshot
			if err := readGuardProofJSON(snapshotFile, "attack-path snapshot", &snapshot); err != nil {
				return err
			}
			report := attackpath.Evaluate(snapshot, now)
			return writeGuardProofJSON(cmd.OutOrStdout(), outputPath, report)
		},
	}
	evaluate.Flags().StringVar(&snapshotFile, "snapshot", "", "Attack-path Snapshot JSON file")
	evaluate.Flags().StringVar(&nowText, "now", "", "Evaluation timestamp in RFC3339 UTC (default: current UTC time)")
	evaluate.Flags().StringVarP(&outputPath, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = evaluate.MarkFlagRequired("snapshot")

	var beforeFile, afterFile, pathID, intentsFile, closureOut string
	var strictClosure bool
	closure := &cobra.Command{
		Use:   "closure",
		Short: "Verify that a repair broke an attack path while preserving intended access",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var before, after attackpath.Report
			if err := readGuardProofJSON(beforeFile, "before attack-path report", &before); err != nil {
				return err
			}
			if err := readGuardProofJSON(afterFile, "after attack-path report", &after); err != nil {
				return err
			}
			var intents []attackpath.Intent
			if err := readGuardProofJSON(intentsFile, "intended access list", &intents); err != nil {
				return err
			}
			result := attackpath.Closure(before, after, pathID, intents)
			if err := writeGuardProofJSON(cmd.OutOrStdout(), closureOut, result); err != nil {
				return err
			}
			if strictClosure && result.Verdict != attackpath.VerdictRepaired {
				return fmt.Errorf("attack-path closure verdict is %q, not %q", result.Verdict, attackpath.VerdictRepaired)
			}
			return nil
		},
	}
	closure.Flags().StringVar(&beforeFile, "before", "", "Before-repair attack-path Report JSON file")
	closure.Flags().StringVar(&afterFile, "after", "", "After-repair attack-path Report JSON file")
	closure.Flags().StringVar(&pathID, "path-id", "", "Confirmed path ID from the before report")
	closure.Flags().StringVar(&intentsFile, "intents", "", "JSON array of intended accesses ({id, route})")
	closure.Flags().BoolVar(&strictClosure, "strict", false, "Return non-zero unless the closure verdict is repaired")
	closure.Flags().StringVarP(&closureOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = closure.MarkFlagRequired("before")
	_ = closure.MarkFlagRequired("after")
	_ = closure.MarkFlagRequired("path-id")
	_ = closure.MarkFlagRequired("intents")

	cmd.AddCommand(evaluate, closure)
	return cmd
}

// ---------------------------------------------------------------------------
// 2. Guard G — Backup survival (internal/guardproof/backupsurvival)
// ---------------------------------------------------------------------------

func newGuardProofBackupSurvivalCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "backup-survival",
		Short: "Validate bindings, execute local survival proofs, and verify backup survival receipts",
	}

	var bindingFile, validateOut string
	validateCmd := &cobra.Command{
		Use:   "validate-binding",
		Short: "Validate a backupsurvival Binding JSON and print its canonical digest",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var binding backupsurvival.Binding
			if err := readGuardProofJSON(bindingFile, "backup survival binding", &binding); err != nil {
				return err
			}
			if err := binding.Validate(); err != nil {
				return err
			}
			digest, err := binding.Digest()
			if err != nil {
				return err
			}
			return writeGuardProofJSON(cmd.OutOrStdout(), validateOut, map[string]any{
				"valid":         true,
				"backendRef":    binding.BackendRef,
				"canaryPrefix":  binding.CanaryPrefix,
				"bindingDigest": digest,
			})
		},
	}
	validateCmd.Flags().StringVar(&bindingFile, "binding", "", "Backup survival Binding JSON file")
	validateCmd.Flags().StringVarP(&validateOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = validateCmd.MarkFlagRequired("binding")

	var runBindingFile, storeDir, restoreDir, nonce, nodeID, workloadID, runOut string
	var quotaBytes int64
	runLocalCmd := &cobra.Command{
		Use:   "run-local",
		Short: "Run a local Standard Mode backup-survival proof against a policy-enforcing local store directory and isolated restore target",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var binding backupsurvival.Binding
			if err := readGuardProofJSON(runBindingFile, "backup survival binding", &binding); err != nil {
				return err
			}
			if strings.TrimSpace(storeDir) == "" {
				return errors.New("--store-dir is required")
			}
			if strings.TrimSpace(restoreDir) == "" {
				return errors.New("--restore-dir is required")
			}
			wd := getWorkDir()
			absStore, err := filepath.Abs(resolvePathFromWorkDir(wd, storeDir))
			if err != nil {
				return fmt.Errorf("resolve --store-dir: %w", err)
			}
			absRestore, err := filepath.Abs(resolvePathFromWorkDir(wd, restoreDir))
			if err != nil {
				return fmt.Errorf("resolve --restore-dir: %w", err)
			}
			backend, err := newLocalPolicyBackupBackend(absStore, binding, quotaBytes)
			if err != nil {
				return err
			}
			target, err := backupsurvival.NewDirTarget(absRestore)
			if err != nil {
				return err
			}
			defer func() { _ = target.Close() }()
			receipt, runErr := backupsurvival.Run(commandContext(cmd), backupsurvival.Input{
				Binding:    binding,
				Backend:    backend,
				Target:     target,
				NodeID:     nodeID,
				WorkloadID: workloadID,
				Nonce:      nonce,
				Now:        time.Now,
			})
			if receipt.APIVersion != "" {
				if writeErr := writeGuardProofJSON(cmd.OutOrStdout(), runOut, receipt); writeErr != nil {
					return errors.Join(runErr, writeErr)
				}
			}
			return runErr
		},
	}
	runLocalCmd.Flags().StringVar(&runBindingFile, "binding", "", "Backup survival Binding JSON file")
	runLocalCmd.Flags().StringVar(&storeDir, "store-dir", "", "Local directory backing the versioned immutable canary store")
	runLocalCmd.Flags().StringVar(&restoreDir, "restore-dir", "", "Empty directory for the isolated clean-room restore target")
	runLocalCmd.Flags().StringVar(&nonce, "nonce", "", "Unique 8..64 char [a-z0-9-] canary nonce")
	runLocalCmd.Flags().StringVar(&nodeID, "node-id", "", "Optional node ID bound into the receipt genesis")
	runLocalCmd.Flags().StringVar(&workloadID, "workload-id", "", "Optional workload ID bound into the receipt genesis")
	runLocalCmd.Flags().Int64Var(&quotaBytes, "quota-bytes", 64<<20, "Local store quota in bytes used for capacity checks")
	runLocalCmd.Flags().StringVarP(&runOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = runLocalCmd.MarkFlagRequired("binding")
	_ = runLocalCmd.MarkFlagRequired("store-dir")
	_ = runLocalCmd.MarkFlagRequired("restore-dir")
	_ = runLocalCmd.MarkFlagRequired("nonce")

	var receiptFile, pubKeyFile, verifyOut string
	verifyCmd := &cobra.Command{
		Use:   "verify-receipt",
		Short: "Verify a sealed stackkit.guard-backup-survival-receipt/v1 receipt and optional Ed25519 signature",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var receipt backupsurvival.Receipt
			if err := readGuardProofJSON(receiptFile, "backup survival receipt", &receipt); err != nil {
				return err
			}
			signed := false
			if strings.TrimSpace(pubKeyFile) != "" {
				pubKey, err := readEd25519PublicKeyFile(pubKeyFile)
				if err != nil {
					return err
				}
				if err := receipt.VerifyWithPublicKey(pubKey); err != nil {
					return err
				}
				signed = true
			} else if err := receipt.Verify(); err != nil {
				return err
			}
			return writeGuardProofJSON(cmd.OutOrStdout(), verifyOut, map[string]any{
				"valid":         true,
				"apiVersion":    receipt.APIVersion,
				"verdict":       receipt.Verdict,
				"bindingDigest": receipt.BindingDigest,
				"receiptDigest": receipt.ReceiptDigest,
				"headHash":      receipt.HeadHash,
				"signed":        signed,
			})
		},
	}
	verifyCmd.Flags().StringVar(&receiptFile, "receipt", "", "Backup survival Receipt JSON file")
	verifyCmd.Flags().StringVar(&pubKeyFile, "public-key", "", "Optional Ed25519 public key file (PEM or base64 raw 32 bytes)")
	verifyCmd.Flags().StringVarP(&verifyOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = verifyCmd.MarkFlagRequired("receipt")

	cmd.AddCommand(validateCmd, runLocalCmd, verifyCmd)
	return cmd
}

// ---------------------------------------------------------------------------
// 3. Guard J — Exposure proof (internal/guardproof/exposureproof)
// ---------------------------------------------------------------------------

func newGuardProofExposureCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "exposure",
		Short: "Observe, evaluate, and verify IPv4/IPv6 direct-origin exposure proofs",
	}

	var obsScopeFile, vantageID, vantageKind, obsOut string
	var families []string
	var probeTimeout time.Duration
	observeCmd := &cobra.Command{
		Use:   "observe",
		Short: "Run bounded TCP exposure probes strictly within a validated Scope JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var scope exposureproof.Scope
			if err := readGuardProofJSON(obsScopeFile, "exposure scope", &scope); err != nil {
				return err
			}
			vantage := exposureproof.Vantage{
				ID:   strings.TrimSpace(vantageID),
				Kind: exposureproof.VantageKind(strings.TrimSpace(vantageKind)),
			}
			for _, f := range families {
				vantage.Families = append(vantage.Families, exposureproof.Family(strings.TrimSpace(f)))
			}
			prober, err := exposureproof.NewTCPProber(scope, vantage, probeTimeout)
			if err != nil {
				return err
			}
			observations, err := exposureproof.Observe(commandContext(cmd), scope, prober, time.Now)
			if err != nil {
				return err
			}
			return writeGuardProofJSON(cmd.OutOrStdout(), obsOut, observations)
		},
	}
	observeCmd.Flags().StringVar(&obsScopeFile, "scope", "", "Exposure Scope JSON file")
	observeCmd.Flags().StringVar(&vantageID, "vantage-id", "", "Declared vantage identifier")
	observeCmd.Flags().StringVar(&vantageKind, "vantage-kind", string(exposureproof.VantageExternal), "Declared vantage kind: external, lan, or host-local")
	observeCmd.Flags().StringArrayVar(&families, "family", []string{string(exposureproof.FamilyIPv4)}, "Declared address families this vantage speaks (ipv4, ipv6)")
	observeCmd.Flags().DurationVar(&probeTimeout, "timeout", exposureproof.DefaultProbeTimeout, "Per-probe TCP connect timeout")
	observeCmd.Flags().StringVarP(&obsOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = observeCmd.MarkFlagRequired("scope")
	_ = observeCmd.MarkFlagRequired("vantage-id")

	var evalScopeFile, observationsFile, journeysFile, evalNow, evalOut string
	var maxObsAge, maxAddrAge time.Duration
	var evalStrict bool
	evaluateCmd := &cobra.Command{
		Use:   "evaluate",
		Short: "Evaluate exposure observations and route journeys into a stackkit.exposure-proof/v1 report",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			now, err := parseOptionalRFC3339(evalNow)
			if err != nil {
				return err
			}
			var scope exposureproof.Scope
			if err := readGuardProofJSON(evalScopeFile, "exposure scope", &scope); err != nil {
				return err
			}
			var observations []exposureproof.Observation
			if err := readGuardProofJSON(observationsFile, "exposure observations", &observations); err != nil {
				return err
			}
			var journeys []exposureproof.Journey
			if strings.TrimSpace(journeysFile) != "" {
				if err := readGuardProofJSON(journeysFile, "route journeys", &journeys); err != nil {
					return err
				}
			}
			policy := exposureproof.Policy{
				MaxObservationAge: maxObsAge,
				MaxAddressAge:     maxAddrAge,
			}.Normalize()
			report, err := exposureproof.Evaluate(scope, observations, journeys, policy, now)
			if err != nil {
				return err
			}
			if err := writeGuardProofJSON(cmd.OutOrStdout(), evalOut, report); err != nil {
				return err
			}
			if evalStrict && report.Overall != exposureproof.StateCompliant {
				return fmt.Errorf("exposure proof overall state is %q, not %q", report.Overall, exposureproof.StateCompliant)
			}
			return nil
		},
	}
	evaluateCmd.Flags().StringVar(&evalScopeFile, "scope", "", "Exposure Scope JSON file")
	evaluateCmd.Flags().StringVar(&observationsFile, "observations", "", "JSON array of exposure Observation records")
	evaluateCmd.Flags().StringVar(&journeysFile, "journeys", "", "Optional JSON array of intended route Journey records")
	evaluateCmd.Flags().DurationVar(&maxObsAge, "max-observation-age", exposureproof.DefaultPolicy().MaxObservationAge, "Maximum age of probe/journey observations")
	evaluateCmd.Flags().DurationVar(&maxAddrAge, "max-address-age", exposureproof.DefaultPolicy().MaxAddressAge, "Maximum age of address ownership bindings")
	evaluateCmd.Flags().StringVar(&evalNow, "now", "", "Evaluation timestamp in RFC3339 UTC (default: current UTC time)")
	evaluateCmd.Flags().BoolVar(&evalStrict, "strict", false, "Return non-zero unless overall state is compliant")
	evaluateCmd.Flags().StringVarP(&evalOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = evaluateCmd.MarkFlagRequired("scope")
	_ = evaluateCmd.MarkFlagRequired("observations")

	var expBeforeFile, expAfterFile, expClosureOut string
	var expClosureStrict bool
	closureCmd := &cobra.Command{
		Use:   "closure",
		Short: "Verify that a correction closed prior exposure findings while preserving intended routes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var before, after exposureproof.Report
			if err := readGuardProofJSON(expBeforeFile, "before exposure report", &before); err != nil {
				return err
			}
			if err := readGuardProofJSON(expAfterFile, "after exposure report", &after); err != nil {
				return err
			}
			result := exposureproof.Closure(before, after)
			if err := writeGuardProofJSON(cmd.OutOrStdout(), expClosureOut, result); err != nil {
				return err
			}
			if expClosureStrict && !result.Closed {
				return errors.New("exposure closure did not verify all findings closed with working intended journeys")
			}
			return nil
		},
	}
	closureCmd.Flags().StringVar(&expBeforeFile, "before", "", "Before-correction exposure Report JSON file")
	closureCmd.Flags().StringVar(&expAfterFile, "after", "", "After-correction exposure Report JSON file")
	closureCmd.Flags().BoolVar(&expClosureStrict, "strict", false, "Return non-zero unless closed is true")
	closureCmd.Flags().StringVarP(&expClosureOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = closureCmd.MarkFlagRequired("before")
	_ = closureCmd.MarkFlagRequired("after")

	cmd.AddCommand(observeCmd, evaluateCmd, closureCmd)
	return cmd
}

// ---------------------------------------------------------------------------
// 4. Guard F — Fenced recovery (internal/guardproof/fencedrecovery)
// ---------------------------------------------------------------------------

func newGuardProofFencedRecoveryCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fenced-recovery",
		Short: "Initialize, step, and replay-verify Guard F fenced recovery receipts",
	}

	var topoFile, initOut string
	var maxEvidenceAge, clockSkew time.Duration
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Create an initial steady-state stackkit.fenced-recovery-receipt/v1 receipt from Topology JSON",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var topo fencedrecovery.Topology
			if err := readGuardProofJSON(topoFile, "fenced recovery topology", &topo); err != nil {
				return err
			}
			policy := fencedrecovery.Policy{MaxEvidenceAge: maxEvidenceAge, ClockSkew: clockSkew}
			machine, err := fencedrecovery.New(topo, policy)
			if err != nil {
				return err
			}
			return writeGuardProofJSON(cmd.OutOrStdout(), initOut, machine.Receipt())
		},
	}
	initCmd.Flags().StringVar(&topoFile, "topology", "", "Fenced recovery Topology JSON file")
	initCmd.Flags().DurationVar(&maxEvidenceAge, "max-evidence-age", fencedrecovery.DefaultPolicy().MaxEvidenceAge, "Maximum age of fencing/promotion/drain/failback evidence")
	initCmd.Flags().DurationVar(&clockSkew, "clock-skew", fencedrecovery.DefaultPolicy().ClockSkew, "Maximum tolerated clock skew between sites")
	initCmd.Flags().StringVarP(&initOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = initCmd.MarkFlagRequired("topology")

	var transReceiptFile, kind, evidenceFile, transNow, transOut string
	transitionCmd := &cobra.Command{
		Use:   "transition",
		Short: "Apply one fenced-recovery transition (fence, promote, drain, failback) to a verified receipt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			now, err := parseOptionalRFC3339(transNow)
			if err != nil {
				return err
			}
			var receipt fencedrecovery.Receipt
			if err := readGuardProofJSON(transReceiptFile, "fenced recovery receipt", &receipt); err != nil {
				return err
			}
			machine, err := fencedrecovery.Restore(receipt)
			if err != nil {
				return err
			}
			var stepErr error
			switch fencedrecovery.Kind(strings.ToLower(strings.TrimSpace(kind))) {
			case fencedrecovery.KindFence:
				var ev fencedrecovery.FenceEvidence
				if err := readGuardProofJSON(evidenceFile, "fence evidence", &ev); err != nil {
					return err
				}
				stepErr = machine.Fence(ev, now)
			case fencedrecovery.KindPromote:
				var ev fencedrecovery.PromotionEvidence
				if err := readGuardProofJSON(evidenceFile, "promotion evidence", &ev); err != nil {
					return err
				}
				stepErr = machine.Promote(ev, now)
			case fencedrecovery.KindDrain:
				var ev fencedrecovery.DrainEvidence
				if err := readGuardProofJSON(evidenceFile, "drain evidence", &ev); err != nil {
					return err
				}
				stepErr = machine.Drain(ev, now)
			case fencedrecovery.KindFailback:
				var ev fencedrecovery.FailbackEvidence
				if err := readGuardProofJSON(evidenceFile, "failback evidence", &ev); err != nil {
					return err
				}
				stepErr = machine.Failback(ev, now)
			default:
				return fmt.Errorf("unsupported --kind %q (expected fence, promote, drain, or failback)", kind)
			}
			// Always emit the updated hash-chained receipt (including refused attempts).
			if writeErr := writeGuardProofJSON(cmd.OutOrStdout(), transOut, machine.Receipt()); writeErr != nil {
				return errors.Join(stepErr, writeErr)
			}
			return stepErr
		},
	}
	transitionCmd.Flags().StringVar(&transReceiptFile, "receipt", "", "Prior fenced-recovery Receipt JSON file")
	transitionCmd.Flags().StringVar(&kind, "kind", "", "Transition kind: fence, promote, drain, or failback")
	transitionCmd.Flags().StringVar(&evidenceFile, "evidence", "", "Transition evidence JSON matching --kind")
	transitionCmd.Flags().StringVar(&transNow, "now", "", "Decision timestamp in RFC3339 UTC (default: current UTC time)")
	transitionCmd.Flags().StringVarP(&transOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = transitionCmd.MarkFlagRequired("receipt")
	_ = transitionCmd.MarkFlagRequired("kind")
	_ = transitionCmd.MarkFlagRequired("evidence")

	var verifyReceiptFile, verifyOut string
	verifyCmd := &cobra.Command{
		Use:   "verify",
		Short: "Replay and verify a stackkit.fenced-recovery-receipt/v1 receipt",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var receipt fencedrecovery.Receipt
			if err := readGuardProofJSON(verifyReceiptFile, "fenced recovery receipt", &receipt); err != nil {
				return err
			}
			if err := fencedrecovery.Verify(receipt); err != nil {
				return err
			}
			return writeGuardProofJSON(cmd.OutOrStdout(), verifyOut, map[string]any{
				"valid":      true,
				"apiVersion": receipt.APIVersion,
				"phase":      receipt.Final.Phase,
				"writer":     receipt.Final.Writer,
				"epoch":      receipt.Final.Epoch,
				"entries":    len(receipt.Entries),
				"digest":     receipt.Digest,
			})
		},
	}
	verifyCmd.Flags().StringVar(&verifyReceiptFile, "receipt", "", "Fenced recovery Receipt JSON file")
	verifyCmd.Flags().StringVarP(&verifyOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = verifyCmd.MarkFlagRequired("receipt")

	cmd.AddCommand(initCmd, transitionCmd, verifyCmd)
	return cmd
}

// ---------------------------------------------------------------------------
// 5. Guard H — Offline cached recovery (internal/guardproof/offlinerecovery)
// ---------------------------------------------------------------------------

func newGuardProofOfflineRecoveryCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "offline-recovery",
		Short: "Admit and execute a signed local cached recovery recipe or inspect its durable receipt (Standard Mode)",
	}

	var planFile, authorityFile, cacheRoot, runOut string
	runCmd := &cobra.Command{
		Use:   "run",
		Short: "Execute one Owner-authorized local cached recovery plan (materialize, local Compose restart/verify) without network or Advanced execution",
		Long: `Admit and execute one Owner-signed local cached recovery plan in Standard Mode.

Materialize steps copy SHA-256-verified cached artifacts beneath the operation's
workspace directory. Restart and verify steps run only through the node-local
Compose service-control adapter with same-node Owner custody, digest-pinned
executor identity, and network/shell access disabled.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var plan offlinerecovery.Plan
			if err := readGuardProofJSON(planFile, "offline recovery plan", &plan); err != nil {
				return err
			}
			wd := getWorkDir()
			authRaw, err := readAdvancedRegular(resolvePathFromWorkDir(wd, authorityFile), offlinerecovery.MaxAuthorityBytes, "offline recovery authority")
			if err != nil {
				return err
			}
			if strings.TrimSpace(cacheRoot) == "" {
				return errors.New("--cache-root is required")
			}
			absCache, err := filepath.Abs(resolvePathFromWorkDir(wd, cacheRoot))
			if err != nil {
				return fmt.Errorf("resolve --cache-root: %w", err)
			}
			receipt, runErr := offlinerecovery.Run(commandContext(cmd), offlinerecovery.Request{
				WorkspaceRoot: wd,
				CacheRoot:     absCache,
				Plan:          plan,
				AuthorityRaw:  authRaw,
				Clock:         offlinerecovery.SystemClock,
				Executor:      newLocalOfflineRecoveryExecutor(wd),
			})
			if receipt.APIVersion != "" {
				if writeErr := writeGuardProofJSON(cmd.OutOrStdout(), runOut, receipt); writeErr != nil {
					return errors.Join(runErr, writeErr)
				}
			}
			return runErr
		},
	}
	runCmd.Flags().StringVar(&planFile, "plan", "", "Offline recovery Plan JSON file")
	runCmd.Flags().StringVar(&authorityFile, "authority", "", "Owner-signed offline recovery Authority JSON file")
	runCmd.Flags().StringVar(&cacheRoot, "cache-root", "", "Local directory holding the plan's cached artifacts")
	runCmd.Flags().StringVarP(&runOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = runCmd.MarkFlagRequired("plan")
	_ = runCmd.MarkFlagRequired("authority")
	_ = runCmd.MarkFlagRequired("cache-root")

	var operationID, receiptOut string
	receiptCmd := &cobra.Command{
		Use:   "receipt",
		Short: "Load and verify one durable offline recovery receipt from this workspace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			receipt, err := offlinerecovery.LoadReceipt(getWorkDir(), strings.TrimSpace(operationID))
			if err != nil {
				return err
			}
			if err := receipt.Verify(); err != nil {
				return err
			}
			return writeGuardProofJSON(cmd.OutOrStdout(), receiptOut, receipt)
		},
	}
	receiptCmd.Flags().StringVar(&operationID, "operation-id", "", "Operation ID of the durable offline recovery receipt")
	receiptCmd.Flags().StringVarP(&receiptOut, "output", "o", "-", "Output destination ('-' for JSON on stdout)")
	_ = receiptCmd.MarkFlagRequired("operation-id")

	cmd.AddCommand(runCmd, receiptCmd)
	return cmd
}

// ---------------------------------------------------------------------------
// Shared fail-closed JSON & key helpers
// ---------------------------------------------------------------------------

func decodeStrictSingleJSON(raw []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("JSON document must contain exactly one value")
		}
		return err
	}
	return nil
}

func readGuardProofJSON(path, label string, dst any) error {
	resolved := resolvePathFromWorkDir(getWorkDir(), path)
	raw, err := readAdvancedRegular(resolved, maxGuardProofDocumentBytes, label)
	if err != nil {
		return err
	}
	if err := decodeStrictSingleJSON(raw, dst); err != nil {
		return fmt.Errorf("decode %s: %w", label, err)
	}
	return nil
}

func writeGuardProofJSON(stdout io.Writer, outputPath string, payload any) error {
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("encode guard-proof output: %w", err)
	}
	encoded = append(encoded, '\n')
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" || trimmed == "-" {
		_, err = stdout.Write(encoded)
		return err
	}
	resolved := resolvePathFromWorkDir(getWorkDir(), trimmed)
	return writeNewFileAtomic0600(resolved, encoded)
}

func parseOptionalRFC3339(value string) (time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Now().UTC(), nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --now RFC3339 timestamp: %w", err)
	}
	return parsed.UTC(), nil
}

func readEd25519PublicKeyFile(path string) (ed25519.PublicKey, error) {
	resolved := resolvePathFromWorkDir(getWorkDir(), path)
	raw, err := readAdvancedRegular(resolved, 64<<10, "Ed25519 public key")
	if err != nil {
		return nil, err
	}
	if block, _ := pem.Decode(raw); block != nil {
		parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PEM public key: %w", err)
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("public key is not Ed25519")
		}
		return pub, nil
	}
	trimmed := strings.TrimSpace(string(raw))
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decoded) == ed25519.PublicKeySize {
		return ed25519.PublicKey(decoded), nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(decoded) == ed25519.PublicKeySize {
		return ed25519.PublicKey(decoded), nil
	}
	if len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(raw), nil
	}
	return nil, errors.New("unsupported Ed25519 public key encoding (expected PEM or 32-byte raw/base64)")
}
