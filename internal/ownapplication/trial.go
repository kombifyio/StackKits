package ownapplication

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// Verdicts of a trial.
const (
	// TrialWorks: every web address answered and every service stayed up.
	TrialWorks = "works"
	// TrialFails: the document needs a correction, the reasons say which.
	TrialFails = "fails"
	// TrialInconclusive: it did not start here, but a trial withholds something
	// the real creation gives: the Internet, or a secret only a person has.
	TrialInconclusive = "inconclusive"
)

// Reason codes of a trial that was refused before anything started; the ones of
// its run are nativehost.TrialRefusal and nativehost.ImageRefusal.
const (
	// TrialDocumentInvalid: this installation could not create the document.
	TrialDocumentInvalid = "document_invalid"
	// TrialServerBusy: another mutation or trial runs; the same call works later.
	TrialServerBusy = "server_busy"
)

// Reason codes of a trial, for each service in the order an agent should act
// on them: a cause comes before its symptom.
const (
	TrialOutOfMemory      = "out_of_memory"
	TrialUnknownHost      = "unknown_host"
	TrialNeedsInternet    = "needs_internet"
	TrialPermissionDenied = "permission_denied"
	TrialPlaceholder      = "placeholder_secret"
	TrialStartFailed      = "start_failed"
	TrialProcessExited    = "process_exited"
	TrialNotReady         = "not_ready_in_time"
	TrialPortClosed       = "port_not_listening"
	TrialPortLoopback     = "port_loopback_only"
	TrialPortNotHTTP      = "port_not_http"
	TrialHTTPStatus       = "http_status_refused"
	TrialUnhealthy        = "unhealthy"
)

// TrialReport is the answer of one isolated trial run of a document. The trial
// itself is gone when it is returned.
type TrialReport struct {
	Verdict string        `json:"verdict"`
	Reasons []TrialReason `json:"reasons"`
	// DocumentDigest identifies the tried document. It approves nothing.
	DocumentDigest string `json:"documentDigest"`
	// PlaceholderSecrets are the secrets a person has to provide. The trial
	// used a random value for each.
	PlaceholderSecrets []string                  `json:"placeholderSecrets"`
	Seconds            int                       `json:"seconds"`
	Services           []nativehost.TrialService `json:"services"`
}

// TrialReason is one finding about one service.
type TrialReason struct {
	Code    string `json:"code"`
	Service string `json:"service"`
	Message string `json:"message"`
}

// Trial starts the services of a drafted document in isolation, reports what
// happened and removes everything again. It needs no approval, because nothing
// it does outlasts it and no application, custody or backup is touched. It
// holds the lifecycle lock, so it never runs beside another mutation.
func Trial(ctx context.Context, workspace string, installation contract.Installation, a contract.Application) (Result, error) {
	report := TrialReport{DocumentDigest: hash(a)}
	started := time.Now()
	b := contract.Bundle{APIVersion: contract.BundleVersion, Application: a, Installation: installation}
	if err := b.Validate(); err != nil {
		return Result{}, &nativehost.TrialRefusal{Code: TrialDocumentInvalid, Err: err}
	}
	err := lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		if err := resolveTrialImages(ctx, &b); err != nil {
			return &nativehost.ImageRefusal{Code: nativehost.ImageRefusalImport, Err: err}
		}
		secrets, placeholders, err := trialSecrets(a)
		if err != nil {
			return err
		}
		report.PlaceholderSecrets = placeholders
		runtime, err := nativehost.NewOwnApplicationRuntime(workspace)
		if err != nil {
			return err
		}
		report.Services, err = runtime.Trial(ctx, b, secrets, custodyNamesImage(workspace))
		return err
	})
	if err != nil {
		return Result{}, trialRefused(err)
	}
	report.Seconds = int(time.Since(started).Seconds())
	report.Verdict, report.Reasons = judgeTrial(a, report.Services, report.PlaceholderSecrets)
	return Result{APIVersion: "stackkit.own-application-result/v1", Action: "trial", Outcome: "tried", BackupVolumes: []string{}, NetworkNotice: "isolated trial: no Internet, home network, host or route; everything it created is removed again", Trial: &report}, nil
}

// trialRefused gives every refused trial a reason code.
func trialRefused(err error) error {
	var trial *nativehost.TrialRefusal
	var image *nativehost.ImageRefusal
	switch {
	case errors.As(err, &trial) || errors.As(err, &image):
		return err
	case errors.Is(err, confinedfs.ErrOutputLockBusy):
		return &nativehost.TrialRefusal{Code: TrialServerBusy, Err: err}
	}
	return &nativehost.TrialRefusal{Code: nativehost.TrialUnavailable, Err: err}
}

func resolveTrialImages(ctx context.Context, b *contract.Bundle) error {
	if b.Application.IsProject() {
		return resolveProjectImages(ctx, b, Request{Action: "create", DryRun: true}, contract.Bundle{})
	}
	var err error
	b.ResolvedImage, err = nativehost.ResolveOwnApplicationImage(ctx, b.Application.Image)
	return err
}

// custodyNamesImage reports whether the signed state of the applications names
// a local image. A state that cannot be read keeps every image.
func custodyNamesImage(workspace string) func(id string) bool {
	return func(id string) bool {
		raw, err := os.ReadFile(filepath.Join(workspace, filepath.FromSlash(statePath))) // #nosec G304 -- fixed path of the workspace
		return err != nil && !errors.Is(err, os.ErrNotExist) || bytes.Contains(raw, []byte(id))
	}
}

// clearInterruptedTrial removes what a killed trial left, before another
// mutation runs. What it cannot remove, the next trial reports.
func clearInterruptedTrial(ctx context.Context, workspace string) {
	if runtime, err := nativehost.NewOwnApplicationRuntime(workspace); err == nil {
		_ = runtime.ClearTrial(ctx, custodyNamesImage(workspace))
	}
}

// trialSecrets makes a value for every secret reference of the document, in
// memory and for this trial alone. The secrets a person has to provide get a
// random placeholder and are listed.
func trialSecrets(a contract.Application) (map[string]string, []string, error) {
	made := map[string]string{}
	for _, declared := range a.GeneratedSecrets {
		value, err := randomSecret(declared)
		if err != nil {
			return nil, nil, err
		}
		made[declared.Name] = value
	}
	values, placeholders, generated, slots := map[string]string{}, []string{}, a.GeneratedSlots(), a.SecretSlots()
	for _, slot := range slices.Sorted(maps.Keys(slots)) {
		text, filled := generated[slot]
		var err error
		if filled {
			text, err = contract.RenderGenerated(text, func(name string) (string, error) {
				value, ok := made[name]
				if !ok {
					return "", errors.New("own application refers to an undeclared generated secret")
				}
				return value, nil
			})
		} else {
			placeholders = append(placeholders, slot)
			text, err = randomSecret(contract.GeneratedSecret{Format: contract.SecretFormatAlphanumeric, Length: 32})
		}
		if err != nil {
			return nil, nil, err
		}
		values[slots[slot]] = text
	}
	for name, value := range made {
		values[a.GeneratedSecretRef(name)] = value
	}
	return values, placeholders, nil
}

var (
	// "No route to host" is left out: it names a stopped sibling.
	trialNetworkFailure = regexp.MustCompile(`(?i)network is unreachable|enetunreach|temporary failure in name resolution|name or service not known|name does not resolve|nodename nor servname|server misbehaving|no such host|eai_again|enotfound|getaddrinfo failed|could(?: not|n't) resolve|could not translate host name|unknownhostexception|bad address`)
	trialFailedHost     = regexp.MustCompile(`(?i)(?:resolve(?: host)?:?|translate host name|getaddrinfo (?:enotfound|eai_again)|getaddrinfo for|lookup|bad address|unknownhostexception:?)\s+["'(]*([a-z0-9](?:[a-z0-9._-]*[a-z0-9])?)`)
	trialDenied         = regexp.MustCompile(`(?i)permission denied|eacces|operation not permitted|eperm\b|read-only file system`)
)

// judgeTrial turns the observed facts into a verdict and the reasons for it.
func judgeTrial(a contract.Application, services []nativehost.TrialService, placeholders []string) (string, []TrialReason) {
	reasons, certain, withheld := []TrialReason{}, false, false
	granted := a.OutboundEnabled() || len(a.EgressAllowlist) != 0
	for _, s := range services {
		found := trialReasons(a, s, services, granted, slices.ContainsFunc(placeholders, func(slot string) bool {
			return !a.IsProject() || strings.HasPrefix(slot, s.Name+".")
		}))
		for _, reason := range found {
			switch reason.Code {
			case TrialNeedsInternet:
				withheld, certain = withheld || granted, certain || !granted
			case TrialPlaceholder:
				withheld = true
			case TrialProcessExited, TrialNotReady:
				// The end of a process proves nothing about its cause.
			default:
				certain = true
			}
		}
		reasons = append(reasons, found...)
	}
	switch {
	case len(reasons) == 0:
		return TrialWorks, reasons
	case withheld && !certain:
		return TrialInconclusive, reasons
	}
	return TrialFails, reasons
}

type trialFinding func(code, format string, values ...any)

func trialReasons(a contract.Application, s nativehost.TrialService, services []nativehost.TrialService, granted, placeholder bool) []TrialReason {
	found := []TrialReason{}
	add := func(code, format string, values ...any) {
		found = append(found, TrialReason{Code: code, Service: s.Name, Message: fmt.Sprintf(format, values...)})
	}
	if s.OutOfMemory {
		add(TrialOutOfMemory, "The service needed more than its limit of %d MiB of memory. Raise resources.memoryMiB.", s.MemoryLimitMiB)
	}
	unanswered := slices.ContainsFunc(s.Answers, func(answer nativehost.TrialAnswer) bool { return !answer.Ready })
	switch {
	case s.State != "running" || unanswered:
	case s.Health == "unhealthy":
		add(TrialUnhealthy, "The service runs, but the health check of its image fails.")
		return found
	case s.Health == "starting":
		add(TrialNotReady, "The service runs, but the health check of its image did not pass in time.")
		return found
	default:
		return found
	}
	down := s.State != "running" || len(s.Listening) == 0
	// A service that is up, only elsewhere, has no cause to look for in its log.
	broken := down || slices.ContainsFunc(s.Answers, func(answer nativehost.TrialAnswer) bool { return answer.HTTPStatus >= 500 })
	if broken && !s.OutOfMemory {
		trialCauses(a, s, services, granted, add)
		if placeholder && down {
			add(TrialPlaceholder, "The service ran with random placeholders for the secrets a person has to provide. It may not accept them.")
		}
		if len(found) == 0 && granted && down {
			add(TrialNeedsInternet, "The document grants the service outbound access, a trial never has any. The service did not say why it failed, so this may be the cause.")
		}
	}
	switch {
	case s.StartError != "":
		add(TrialStartFailed, "The container could not start: %s", s.StartError)
	case s.State != "running":
		message := "The process ended with exit code %d after %d restarts. An application's service has to keep running; its last lines are in logTail."
		if len(found) == 0 {
			message += " If they name no cause, it may be the Internet, which a trial never has."
		}
		add(TrialProcessExited, message, s.ExitCode, s.Restarts)
	case down:
		add(TrialNotReady, "The service runs but listens on no port yet, so nothing answered in time.")
	default:
		for _, answer := range s.Answers {
			trialPortReason(s, answer, add)
		}
	}
	return found
}

// trialCauses adds what the network and the log of a broken service say.
func trialCauses(a contract.Application, s nativehost.TrialService, services []nativehost.TrialService, granted bool, add trialFinding) {
	siblingsRun := !slices.ContainsFunc(services, func(other nativehost.TrialService) bool {
		return other.Name != s.Name && other.State != "running"
	})
	network, host := trialNetworkCause(a, s, siblingsRun)
	switch {
	case host != "":
		add(TrialUnknownHost, "The service looks for a host named %q, and no service of the document has that name. Rename the service or correct the setting that names it.", host)
	case network && granted:
		add(TrialNeedsInternet, "The service tried to reach an address outside at start and could not. The document grants it outbound access, a trial never has any: only the real creation can show whether it works.")
	case network:
		add(TrialNeedsInternet, "The service tried to reach an address outside at start and could not. With outboundInternet false it cannot do so after the creation either.")
	}
	if line := trialLogLine(s.LogTail, trialDenied); line != "" {
		add(TrialPermissionDenied, "The service was refused access to a file or an operation: %s. It needs a volume there that its user may write to, or an image that runs as another user.", line)
	}
}

// trialPortReason names why one declared web port of a running service did not
// answer as the real creation requires.
func trialPortReason(s nativehost.TrialService, answer nativehost.TrialAnswer, add trialFinding) {
	others := []string{}
	loopback := false
	for _, listener := range s.Listening {
		loopback = loopback || listener.Port == answer.Port && listener.LoopbackOnly
		if listener.Port != answer.Port && !listener.LoopbackOnly {
			others = append(others, fmt.Sprint(listener.Port))
		}
	}
	switch {
	case answer.Ready:
	case loopback:
		add(TrialPortLoopback, "The service listens on port %d for its own container only (127.0.0.1). Set it to listen on 0.0.0.0.", answer.Port)
	case !answer.Connected && len(others) != 0:
		add(TrialPortClosed, "Nothing listens on the declared port %d. The service listens on %s.", answer.Port, strings.Join(others, ", "))
	case !answer.Connected:
		add(TrialPortClosed, "Nothing listens on the declared port %d.", answer.Port)
	case answer.HTTPStatus == 0:
		add(TrialPortNotHTTP, "Port %d accepts connections but does not answer plain HTTP. The router speaks HTTP to it; choose the port without TLS.", answer.Port)
	default:
		add(TrialHTTPStatus, "Port %d answers GET / with status %d. The application's own address needs a status from 200 to 399, a further one below 500.", answer.Port, answer.HTTPStatus)
	}
}

// trialNetworkCause reports whether the service failed to reach something
// outside, or else the name of a sibling the document does not have. A name
// that did not resolve while a sibling was down proves neither.
func trialNetworkCause(a contract.Application, s nativehost.TrialService, siblingsRun bool) (network bool, host string) {
	network = s.ReachedOut
	for _, line := range strings.Split(s.LogTail, "\n") {
		if !trialNetworkFailure.MatchString(line) {
			continue
		}
		match := trialFailedHost.FindStringSubmatch(line)
		if match == nil {
			network = network || siblingsRun
			continue
		}
		name := strings.ToLower(match[1])
		if _, sibling := a.Service(name); sibling || name == "localhost" {
			continue
		}
		if strings.Contains(name, ".") {
			return true, ""
		}
		host = name
	}
	if network {
		host = ""
	}
	return network, host
}

// trialLogLine returns the last line of a log that matches, shortened.
func trialLogLine(log string, pattern *regexp.Regexp) string {
	lines := strings.Split(log, "\n")
	for _, line := range slices.Backward(lines) {
		if pattern.MatchString(line) {
			if line = strings.TrimSpace(line); len(line) > 200 {
				line = strings.ToValidUTF8(line[:200], "") + "…"
			}
			return line
		}
	}
	return ""
}
