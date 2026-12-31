// Package commands implements the CLI commands for stackkit.
package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"
	"github.com/kombifyio/stackkits/cmd/stackkit/internal/catalogcmd"
	"github.com/kombifyio/stackkits/cmd/stackkit/user"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/logging"
	"github.com/kombifyio/stackkits/internal/publicpath"
	"github.com/kombifyio/stackkits/internal/rollout"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/telemetry"
	"github.com/spf13/cobra"
)

var (
	version   = "dev"
	gitCommit = "unknown"
	buildDate = "unknown"
)

const (
	noDeployObservabilityAnnotation = "stackkit.io/no-deploy-observability"
)

// SetVersionInfo sets version information from build
func SetVersionInfo(v, gc, bd string) {
	version = v
	gitCommit = gc
	buildDate = bd
}

// SetProgramName lets the explicitly tagged publisher entry point present a
// distinct executable identity while sharing command implementations.
func SetProgramName(name string) {
	if strings.TrimSpace(name) != "" {
		rootCmd.Use = strings.TrimSpace(name)
	}
}

// Color helpers
var (
	green  = color.New(color.FgGreen).SprintFunc()
	yellow = color.New(color.FgYellow).SprintFunc()
	red    = color.New(color.FgRed).SprintFunc()
	cyan   = color.New(color.FgCyan).SprintFunc()
	bold   = color.New(color.Bold).SprintFunc()
)

// Global flags
var (
	verbose                bool
	quiet                  bool
	workDir                string
	specFile               string
	noLog                  bool
	progressJSONL          string
	correlationID          string
	lifecycleJoinOperation string
	lifecycleJoinPhase     string
	lifecycleJoinNonce     string
)

// deployLog is the structured deploy logger for the current CLI run.
var deployLog *logging.DeployLogger

// rolloutRecorder writes product-facing evidence for the current CLI run.
var (
	rolloutRecorder       *rollout.Recorder
	rolloutRecorderClosed bool
	rolloutFailurePhase   string
	rolloutOTelRuntime    telemetry.OTelRuntime
	rolloutOTelShutdown   func(context.Context) error
	rolloutPhaseSpans     map[string]telemetry.SpanHandle
)

// rootCmd represents the base command
var rootCmd = &cobra.Command{
	Use:          "stackkit",
	Short:        "Set up and care for your own services with portable StackKits",
	Long:         rootLong(),
	SilenceUsage: true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		machineOutputCommandActive = commandRequestsMachineOutput(cmd)
		if spec := cmd.Flags().Lookup("spec"); spec != nil && !spec.Changed && specFile == spec.DefValue && cmd.Name() != "init" {
			specFile = config.NewLoader(getWorkDir()).DefaultStackSpecPath()
		}
		// Greeting only: root help and init. Apply prints progress instead;
		// a second ASCII logo looks like the command hung after a restart.
		name := cmd.Name()
		if !machineOutputCommandActive && (name == "stackkit" || name == "init") {
			printBanner()
		}
		if err := logging.ValidateCorrelationID(correlationID); err != nil {
			return machineAwareCommandError(cmd, fmt.Errorf("invalid --correlation-id: %w", err))
		}
		if machineOutputCommandActive && strings.TrimSpace(progressJSONL) == "-" {
			return machineAwareCommandError(cmd, fmt.Errorf("machine JSON output cannot share stdout with --progress-jsonl -; select a file path"))
		}
		if err := admitRILPrimitive(cmd); err != nil {
			return machineAwareCommandError(cmd, err)
		}
		if err := admitCommandBeforeDeployObservability(cmd); err != nil {
			return machineAwareCommandError(cmd, err)
		}
		if commandDisablesDeployObservability(cmd) {
			return nil
		}
		if cmd == verifyCmd && verifyOffline {
			return nil
		}

		// Initialize structured deploy logger (skip for help/completion/version)
		switch name {
		case "stackkit", "help", "completion", "version", "logs", "list", "agent", "install-plan", "self-check", "prompt", "mcp-config", "resolve", "migrate", "contract-proof", "ril-primitive-hash":
			// no logging for these commands
		default:
			if !noLog {
				initDeployLogger()
			}
		}
		return nil
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		closeRolloutRecorder(rollout.Summary{Status: "success"})
		if deployLog != nil {
			deployLog.Close()
		}
		machineOutputCommandActive = false
	},
}

// Execute runs the root command
func Execute() error {
	if err := runtimeprofile.Boot(); err != nil {
		fmt.Fprintln(rootCmd.ErrOrStderr(), err)
		return err
	}
	configureCommandGroups()
	defer func() {
		closeRolloutRecorder(rollout.Summary{Status: "success"})
		if deployLog != nil {
			deployLog.Close()
			deployLog = nil
		}
		rolloutRecorder = nil
		rolloutRecorderClosed = false
		rolloutFailurePhase = ""
		rolloutOTelRuntime = telemetry.OTelRuntime{}
		rolloutOTelShutdown = nil
		rolloutPhaseSpans = nil
		machineOutputCommandActive = false
	}()
	cmd, err := rootCmd.ExecuteC()
	var candidateRejected *applyCandidateRejection
	candidateResult := cmd == resolveCmd && commandRequestsMachineOutput(cmd)
	if !candidateResult && !errors.As(err, &candidateRejected) {
		handWorkspaceToOwner(getWorkDir())
	}
	if err != nil && !commandRequestsMachineOutput(cmd) {
		_, detail := commandFailureDetail(cmd, err)
		rootCmd.PrintErrf("[%s] %s Next: %s\n", detail.ReasonCode, detail.Message, detail.UserGuidance[0])
	}
	if diagnostic := localApplyDiagnostic(err); diagnostic != "" {
		rootCmd.PrintErrln("Apply evidence diagnostic: " + diagnostic)
	}
	return err
}

// handWorkspaceToOwner gives what a command run with sudo wrote into the
// homelab's folder to the account that owns the folder; otherwise that
// account's next command ends with "permission denied". Every command writes
// there (journals, locks, backup records, generated files), so it runs after
// each one, also after a failed one. Modes stay, so secrets stay private.
func handWorkspaceToOwner(workspace string) {
	if _, err := os.Lstat(filepath.Join(workspace, ".stackkit")); err != nil {
		return
	}
	err := localevidence.HandCoreCustodyToWorkspaceOwner(workspace, ".stackkit", ".stackkits-control", config.GetDeployDir())
	for _, name := range []string{config.GetDefaultSpecPath(), config.GetSpecAliasPath(), config.HomelabStackSpecPath, "inventory.yaml", "inventory.json"} {
		err = errors.Join(err, localevidence.HandWorkspaceFileToOwner(workspace, name))
	}
	if err != nil {
		rootCmd.PrintErrf("Some files of this homelab still belong to root: %v\n", err)
	}
}

func init() {
	// Global flags
	rootCmd.PersistentFlags().BoolVarP(&verbose, "verbose", "v", false, "Enable verbose output")
	rootCmd.PersistentFlags().BoolVarP(&quiet, "quiet", "q", false, "Suppress non-essential output")
	rootCmd.PersistentFlags().StringVarP(&workDir, "chdir", "C", ".", "Change to directory before running")
	rootCmd.PersistentFlags().StringVarP(&specFile, "spec", "s", "stack-spec.yaml", "Path to stack specification file (kombination.yaml is accepted when the default is missing)")
	rootCmd.PersistentFlags().BoolVar(&noLog, "no-log", false, "Disable structured deploy logging")
	rootCmd.PersistentFlags().StringVar(&progressJSONL, "progress-jsonl", "", "Write redacted machine-readable rollout progress JSONL to a path, or '-' for stdout")
	rootCmd.PersistentFlags().StringVar(&correlationID, "correlation-id", "", "Validated caller correlation ID recorded in local rollout evidence")
	rootCmd.PersistentFlags().StringVar(
		&lifecycleJoinOperation, "internal-lifecycle-operation", "",
		"Internal exact lifecycle mutation operation.",
	)
	rootCmd.PersistentFlags().StringVar(
		&lifecycleJoinPhase, "internal-lifecycle-phase", "",
		"Internal exact lifecycle mutation phase.",
	)
	rootCmd.PersistentFlags().StringVar(
		&lifecycleJoinNonce, "internal-lifecycle-nonce", "",
		"Internal one-use lifecycle mutation nonce.",
	)
	_ = rootCmd.PersistentFlags().MarkHidden("internal-lifecycle-operation")
	_ = rootCmd.PersistentFlags().MarkHidden("internal-lifecycle-phase")
	_ = rootCmd.PersistentFlags().MarkHidden("internal-lifecycle-nonce")

	catalogcmd.Register(rootCmd, catalogcmd.Output{
		Success: printSuccess, Warning: printWarning, Error: printError, Info: printInfo,
	})

	// Add subcommands
	rootCmd.AddCommand(initCmd)
	rootCmd.AddCommand(newImageCommand())
	rootCmd.AddCommand(newBundleCommand())
	rootCmd.AddCommand(newBlueprintCommand())
	rootCmd.AddCommand(prepareCmd)
	rootCmd.AddCommand(generateCmd)
	rootCmd.AddCommand(planCmd)
	rootCmd.AddCommand(newCapacityCommand())
	rootCmd.AddCommand(newFailuresCommand())
	rootCmd.AddCommand(newFeasibilityCommand())
	rootCmd.AddCommand(applyCmd)
	rootCmd.AddCommand(verifyCmd)
	rootCmd.AddCommand(removeCmd)
	rootCmd.AddCommand(statusCmd)
	rootCmd.AddCommand(validateCmd)
	rootCmd.AddCommand(resolveCmd)
	rootCmd.AddCommand(migrateCmd)
	rootCmd.AddCommand(contractProofCmd)
	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(completionCmd)
	rootCmd.AddCommand(appCmd)
	rootCmd.AddCommand(compatCmd)
	rootCmd.AddCommand(docsCmd)
	rootCmd.AddCommand(agentCmd)
	rootCmd.AddCommand(hostCmd)
	rootCmd.AddCommand(newWalletItemCommand())
	rootCmd.AddCommand(serviceCmd)
	rootCmd.AddCommand(newAddressCommand())
	rootCmd.AddCommand(newCoolifyCommand())
	rootCmd.AddCommand(newAdoptCommand())
	rootCmd.AddCommand(newNetworkCommand())
	rootCmd.AddCommand(newRelocateCommand())
	rootCmd.AddCommand(newDeviceCommand())
	rootCmd.AddCommand(newDriveCommand())
	rootCmd.AddCommand(newPeripheralCommand())
	rootCmd.AddCommand(newConnectCommand())
	rootCmd.AddCommand(newConnectorCommand())
	rootCmd.AddCommand(newVPNCommand())
	rootCmd.AddCommand(newReachCommand())
	rootCmd.AddCommand(outputTransactionCmd)
	rootCmd.AddCommand(user.NewCommandWithFilesProvisioner(nativeFilesHouseholdProvisioner{}, resyncHomeOverlayIfActive, homelabDomainChange{}))
}

func commandDisablesDeployObservability(cmd *cobra.Command) bool {
	// A fresh image admission must precede all writes, including the logger's
	// .stackkit directory. Normal init keeps its existing observability.
	if cmd == initCmd && strings.TrimSpace(initPreinstalledManifest) != "" {
		return true
	}
	for current := cmd; current != nil; current = current.Parent() {
		if current.Annotations[noDeployObservabilityAnnotation] == "true" {
			return true
		}
	}
	return false
}

// Helper functions for output

var (
	humanOutputMu           sync.Mutex
	lifecycleHeartbeatEvery = 20 * time.Second
)

func writeHumanLine(format string, args ...interface{}) {
	humanOutputMu.Lock()
	defer humanOutputMu.Unlock()
	fmt.Printf(format, args...)
	_ = os.Stdout.Sync()
}

// printSuccess prints a success message
func printSuccess(format string, args ...interface{}) {
	if !quiet && !humanOutputSuppressed() {
		writeHumanLine("%s %s\n", green("✓"), fmt.Sprintf(format, args...))
	}
}

// printWarning prints a warning message
func printWarning(format string, args ...interface{}) {
	if !quiet && !humanOutputSuppressed() {
		writeHumanLine("%s %s\n", yellow("⚠"), fmt.Sprintf(format, args...))
	}
}

// printError prints an error message
func printError(format string, args ...interface{}) {
	_, _ = fmt.Fprintf(os.Stderr, "%s %s\n", red("✗"), fmt.Sprintf(format, args...))
}

// printInfo prints an info message
func printInfo(format string, args ...interface{}) {
	if !quiet && !humanOutputSuppressed() {
		writeHumanLine("%s %s\n", cyan("ℹ"), fmt.Sprintf(format, args...))
	}
}

// printVerbose prints verbose output
func printVerbose(format string, args ...interface{}) {
	if verbose && !humanOutputSuppressed() {
		writeHumanLine("  %s\n", fmt.Sprintf(format, args...))
	}
}

// startLifecycleHeartbeat tells a human operator that a long, otherwise silent
// lifecycle command is still working. Docker Compose Apply captures process
// output and waits up to 10 minutes per `up --wait`, so the ASCII banner
// otherwise looks like a hang. Machine JSON and --quiet stay silent.
func startLifecycleHeartbeat(startedMessage, waitingMessage string) func() {
	if quiet || humanOutputSuppressed() {
		return func() {}
	}
	printInfo("%s", startedMessage)
	ctx, cancel := context.WithCancel(context.Background())
	started := time.Now()
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(lifecycleHeartbeatEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				printInfo("%s (%s elapsed)", waitingMessage, time.Since(started).Round(time.Second))
			}
		}
	})
	return func() {
		cancel()
		// Finish any in-flight print before Cobra resets the output flags.
		wg.Wait()
	}
}

func initDeployLogger() {
	if deployLog != nil {
		deployLog.Close()
		deployLog = nil
	}
	closeRolloutRecorder(rollout.Summary{Status: "success"})
	rolloutRecorder = nil
	rolloutRecorderClosed = false
	rolloutFailurePhase = ""

	wd := getWorkDir()
	logDir := filepath.Join(wd, ".stackkit", "logs")
	var err error
	deployLog, err = logging.NewWithCorrelation(logDir, correlationID)
	if err != nil {
		deployLog = nil
		printVerbose("structured deploy logging disabled: %v", err)
	}
	initRolloutRecorder(wd)
}

func initRolloutRecorder(wd string) {
	runID := ""
	if deployLog != nil {
		runID = deployLog.RunID()
	}
	labels := map[string]string{}
	if strings.TrimSpace(correlationID) != "" {
		labels["correlationId"] = strings.TrimSpace(correlationID)
	}
	rec, err := rollout.NewRecorder(filepath.Join(wd, ".stackkit"), rollout.Metadata{
		RunID:       runID,
		Environment: firstEnv("STACKKIT_ENVIRONMENT", "GO_ENV"),
		Labels:      labels,
	})
	if err != nil {
		printVerbose("rollout evidence disabled: %v", err)
		return
	}
	rolloutRecorder = rec
	rolloutFailurePhase = ""
	initRolloutTelemetry(runID)
}

func initRolloutTelemetry(runID string) {
	rolloutOTelRuntime = telemetry.OTelRuntime{}
	rolloutOTelShutdown = nil
	rolloutPhaseSpans = nil
	runtime, shutdown, err := telemetry.SetupOTel(context.Background(), telemetry.OTelConfig{
		ServiceName:    "stackkit-cli",
		ServiceVersion: version,
		RunID:          runID,
		StackKit:       firstEnv("STACKKIT_STACKKIT", "STACKKIT_KIT"),
		Environment:    firstEnv("STACKKIT_ENVIRONMENT", "GO_ENV"),
		NodeID:         firstEnv("STACKKIT_NODE_ID", "STACKKIT_TARGET_NODE_ID"),
	})
	if err != nil {
		// Only the exporter failed: local tracing is installed and shutdown stays
		// owned here, so keep both and report that export is unavailable.
		printVerbose("otel export unavailable, local tracing stays on: %s", telemetry.RedactTelemetryValue(err.Error()))
	}
	rolloutOTelRuntime = runtime
	rolloutOTelShutdown = shutdown
	if runtime.Enabled {
		rolloutPhaseSpans = map[string]telemetry.SpanHandle{}
	}
}

// rolloutEventMu serializes the rollout sinks. Apply reports owner liveness
// from a second goroutine while an owner runs, and the sinks keep process-wide
// state (the span table, the failure phase).
var rolloutEventMu sync.Mutex

func rolloutEvent(phase, status, message string, attrs map[string]string) {
	rolloutRecordEvent(rollout.Event{
		Phase:      phase,
		Status:     status,
		Message:    message,
		Attributes: attrs,
	})
}

// rolloutRecordEvent delivers one event to every rollout sink: the
// --progress-jsonl spool, the deploy log, the OTel span and the run recorder.
func rolloutRecordEvent(event rollout.Event) {
	rolloutEventMu.Lock()
	defer rolloutEventMu.Unlock()
	emitRolloutProgress(event)
	mirrorRolloutEventToDeployLog(event)
	recordRolloutSpanEvent(event.Phase, event.Status, event.Message, event.Attributes, nil)
	if rolloutRecorder == nil {
		return
	}
	rolloutRecorder.Event(event)
}

// rolloutProgressSinkActive reports whether any rollout sink would record an
// event, so liveness work is not started for a run nobody observes.
func rolloutProgressSinkActive() bool {
	return strings.TrimSpace(progressJSONL) != "" || rolloutRecorder != nil || deployLog != nil || rolloutOTelRuntime.Enabled
}

func rolloutFailure(phase string, err error) {
	if err == nil {
		return
	}
	rolloutEventMu.Lock()
	defer rolloutEventMu.Unlock()
	event := rollout.Event{
		Phase:        phase,
		Status:       "failed",
		Message:      err.Error(),
		FailureClass: rollout.ClassifyFailure(err.Error()),
	}
	if errors.Is(err, errRestoreDrillCheckInterrupted) {
		event.FailureClass = "cancelled"
	}
	if phase == "apply" {
		diagnostic := diagnoseExecutorFailure(err)
		event.Attributes = map[string]string{"executorDiagnosticCode": diagnostic.Code}
		if diagnostic.BoundaryField != "" {
			event.Attributes["executorBoundaryField"] = diagnostic.BoundaryField
		}
	}
	emitRolloutProgress(event)
	mirrorRolloutEventToDeployLog(event)
	if rolloutRecorder == nil {
		return
	}
	if rolloutFailurePhase == "" || rolloutFailurePhase == "apply" {
		rolloutFailurePhase = phase
	}
	recordRolloutSpanEvent(phase, "failed", err.Error(), map[string]string{
		"failure_class": event.FailureClass,
	}, err)
	rolloutRecorder.Event(event)
}

// mirrorRolloutEventToDeployLog writes a rollout event into the run's
// structured deploy log, which `stackkit logs` reads. Architecture v2 Apply
// reports only through rollout events, so without the mirror its log run
// stayed empty even for a failed Apply. The logger redacts message and values.
func mirrorRolloutEventToDeployLog(event rollout.Event) {
	if deployLog == nil {
		return
	}
	attrs := []slog.Attr{slog.String("phase", event.Phase), slog.String("status", event.Status)}
	if event.Message != "" {
		attrs = append(attrs, slog.String("message", event.Message))
	}
	if event.FailureClass != "" {
		attrs = append(attrs, slog.String("failure_class", event.FailureClass))
	}
	for _, key := range slices.Sorted(maps.Keys(event.Attributes)) {
		attrs = append(attrs, slog.String(key, event.Attributes[key]))
	}
	msg := "rollout." + event.Phase
	if event.Status == "failed" {
		deployLog.Error(msg, attrs...)
		return
	}
	deployLog.Event(msg, attrs...)
}

func emitRolloutProgress(event rollout.Event) {
	target := strings.TrimSpace(progressJSONL)
	if target == "" {
		return
	}
	if event.Time.IsZero() {
		event.Time = time.Now().UTC()
	}
	event.Message = rollout.Redact(event.Message)
	if event.FailureClass == "" && event.Status == "failed" && event.Message != "" {
		event.FailureClass = rollout.ClassifyFailure(event.Message)
	}
	if len(event.Attributes) > 0 {
		redacted := make(map[string]string, len(event.Attributes))
		for key, value := range event.Attributes {
			redacted[key] = rollout.Redact(value)
		}
		event.Attributes = redacted
	}
	data, err := json.Marshal(event)
	if err != nil {
		printVerbose("progress jsonl disabled for malformed event: %v", err)
		return
	}
	data = append(data, '\n')
	if target == "-" {
		_, _ = os.Stdout.Write(data)
		return
	}
	file, err := os.OpenFile(filepath.Clean(target), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		printVerbose("progress jsonl write failed: %v", err)
		return
	}
	defer func() { _ = file.Close() }()
	_, _ = file.Write(data)
}

func closeRolloutRecorder(summary rollout.Summary) {
	if rolloutRecorder == nil || rolloutRecorderClosed {
		return
	}
	if len(summary.Artifacts) == 0 && deployLog != nil && deployLog.LogPath() != "" {
		summary.Artifacts = []string{deployLog.LogPath()}
	}
	if summary.Status == "" {
		summary.Status = "success"
	}
	if summary.Message != "" && summary.FailureClass == "" {
		summary.FailureClass = rollout.ClassifyFailure(summary.Message)
	}
	if summary.Status == "failed" {
		if sentryArtifact := captureSentryFailureEvidence(summary); sentryArtifact != "" {
			summary.Artifacts = append(summary.Artifacts, sentryArtifact)
		}
	}
	closeRolloutTelemetry(summary)
	_ = rolloutRecorder.Close(summary)
	rolloutRecorderClosed = true
}

func recordRolloutSpanEvent(phase, status, message string, attrs map[string]string, err error) {
	if rolloutOTelShutdown == nil {
		return
	}
	phase = strings.TrimSpace(phase)
	if phase == "" {
		phase = "rollout"
	}
	status = strings.TrimSpace(status)
	if rolloutPhaseSpans == nil {
		rolloutPhaseSpans = map[string]telemetry.SpanHandle{}
	}
	span, open := rolloutPhaseSpans[phase]
	spanAttrs := rolloutSpanAttributes(phase, status, message, attrs)
	terminal := rolloutSpanStatusTerminal(status)
	if !open {
		_, span = telemetry.StartSpan(context.Background(), "stackkit.rollout."+phase, spanAttrs)
		if !terminal {
			rolloutPhaseSpans[phase] = span
		}
		// Content-free local-tracing diagnostic from the span that was created.
		printVerbose("otel rollout span recording=%t export=%t", span.IsRecording(), rolloutOTelRuntime.Enabled)
	} else {
		span.AddEvent("rollout."+status, spanAttrs)
		span.SetAttributes(spanAttrs)
	}
	if err != nil {
		span.RecordError(err)
	}
	span.SetRolloutStatus(status, message)
	if terminal {
		span.End()
		delete(rolloutPhaseSpans, phase)
	}
}

func closeRolloutTelemetry(summary rollout.Summary) {
	if rolloutOTelShutdown != nil {
		for phase, span := range rolloutPhaseSpans {
			spanAttrs := rolloutSpanAttributes(phase, summary.Status, summary.Message, map[string]string{
				"failure_class": summary.FailureClass,
			})
			span.SetAttributes(spanAttrs)
			span.SetRolloutStatus(summary.Status, summary.Message)
			span.End()
			delete(rolloutPhaseSpans, phase)
		}
	}
	if rolloutOTelShutdown != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := rolloutOTelShutdown(ctx); err != nil {
			printVerbose("otel telemetry shutdown failed: %v", err)
		}
		cancel()
	}
	rolloutOTelRuntime = telemetry.OTelRuntime{}
	rolloutOTelShutdown = nil
	rolloutPhaseSpans = nil
}

func rolloutSpanAttributes(phase, status, message string, attrs map[string]string) map[string]string {
	spanAttrs := map[string]string{
		"stackkit.rollout.phase":  phase,
		"stackkit.rollout.status": status,
	}
	if strings.TrimSpace(message) != "" {
		spanAttrs["stackkit.rollout.message"] = telemetry.RedactTelemetryValue(message)
	}
	for key, value := range attrs {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		spanAttrs["stackkit.rollout."+key] = value
	}
	return spanAttrs
}

func rolloutSpanStatusTerminal(status string) bool {
	switch strings.TrimSpace(status) {
	case "succeeded", "success", "skipped", "failed":
		return true
	default:
		return false
	}
}

func captureSentryFailureEvidence(summary rollout.Summary) string {
	if rolloutRecorder == nil || rolloutRecorder.Root() == "" {
		return ""
	}
	phase := rolloutFailurePhase
	if phase == "" {
		phase = "rollout"
	}
	failureClass := summary.FailureClass
	if failureClass == "" && summary.Message != "" {
		failureClass = rollout.ClassifyFailure(summary.Message)
	}
	path, runtime, err := telemetry.CaptureSentryFailure(rolloutRecorder.Root(), telemetry.SentryConfig{
		RunID:        rolloutRecorder.RunID(),
		StackKit:     firstEnv("STACKKIT_STACKKIT", "STACKKIT_KIT"),
		Environment:  firstEnv("STACKKIT_ENVIRONMENT", "GO_ENV"),
		Phase:        phase,
		FailureClass: failureClass,
		RolloutMode:  "cli",
	}, summary.Message, nil)
	if err != nil {
		printVerbose("sentry failure evidence unavailable: %v", err)
		return ""
	}
	if runtime.ForbiddenAuthToken {
		printVerbose("sentry failure evidence disabled: Sentry auth/API token is not allowed on target nodes")
	}
	return path
}

// getLogDir returns the log directory path for the current working directory.
func getLogDir() string {
	return filepath.Join(getWorkDir(), ".stackkit", "logs")
}

// getWorkDir returns one absolute workspace root so downstream path resolvers
// cannot interpret an already workspace-relative path against that root again.
func getWorkDir() string {
	wd, err := filepath.Abs(workDir)
	if err != nil {
		return workDir
	}
	return wd
}

func rootLong() string {
	return fmt.Sprintf(`Run your own services from a portable StackKit definition.
The standalone local path needs no kombify account or Homelab.

Start in a dedicated deployment directory:
  %s

Then review your saved choices and follow the next step printed by init.
Nothing is installed by init. Catalog defaults come from the selected Kit;
explicit flags let you change its choices.

Your local workflow:
  init       Save your desired configuration
  validate   Check the configuration
  generate   Prepare the deployment artifacts
  plan       Review infrastructure changes
  apply      Execute the admitted changes
  verify     Check the result
  drift      Compare the running deployment with the applied plan

Returning to an existing deployment? Run stackkit verify and stackkit drift detect in its directory.
Use stackkit <command> --help for examples and detailed options.`, publicpath.InitCommand(publicpath.InitOptions{Kit: "basement-kit"}))
}
