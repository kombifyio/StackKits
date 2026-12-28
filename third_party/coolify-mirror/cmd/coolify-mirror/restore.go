package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/dbx"
	"github.com/mtalavi/coolify-mirror/internal/docker"
	"github.com/mtalavi/coolify-mirror/internal/engine"
	"github.com/mtalavi/coolify-mirror/internal/ui"

	"golang.org/x/term"
)

// --- restore ---------------------------------------------------------------------

func cmdRestore(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	key := fs.String("key", "", "")
	yes := fs.Bool("yes", false, "")
	onConflict := fs.String("on-conflict", "copy", "")
	team := fs.Int64("team", 0, "")
	noStart := fs.Bool("no-start", false, "")
	verifyRedeploy := fs.Bool("verify-redeploy", false, "")
	keepDownload := fs.Bool("keep-download", false, "")
	expectedPlan := fs.String("expected-plan", "", "")
	receiptFile := fs.String("receipt-file", "", "")
	transferID := fs.String("transfer-id", "", "")
	var setDomains multiFlag
	fs.Var(&setDomains, "set-domain", "")
	src, rest := firstArg(args)
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if src == "" {
		// kombify fork: a share code carries the share secret, so a caller
		// passes it in the environment instead of argv.
		src = os.Getenv(SourceEnv)
	}
	if src == "" {
		return errors.New("usage: coolify-mirror restore CODE|LINK|FILE")
	}
	// In a terminal without options: the same interactive restore as the menu.
	if !*yes && *key == "" && !*noStart && !*verifyRedeploy && len(setDomains) == 0 &&
		term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		return ui.RunRestore(ctx, src)
	}
	if *key == "" {
		*key = os.Getenv(engine.KeyEnv)
	}
	domainMap, err := parseSetDomains(setDomains)
	if err != nil {
		return err
	}
	in, err := detect(ctx)
	if err != nil {
		return err
	}
	pr := engine.NewProgress("Download")
	stop := printProgress(pr)
	f, err := engine.Fetch(ctx, src, *key, pr)
	stop()
	if err != nil {
		return err
	}
	m := f.Manifest
	if *expectedPlan != "" {
		raw, err := os.ReadFile(*expectedPlan)
		if err != nil {
			return err
		}
		if err := engine.MatchRelocationManifest(raw, m); err != nil {
			return err
		}
	}
	if *receiptFile != "" && (*noStart || *expectedPlan == "") {
		return errors.New("a relocation receipt requires the checked plan and verified start")
	}
	fmt.Printf("\nBackup from %s (%s, Coolify %s) taken %s - %s, %d resource(s), %s of data\n",
		m.Source.Hostname, m.Source.IPv4, m.Source.CoolifyVersion, m.CreatedAt.Local().Format("2006-01-02 15:04"),
		m.Mode, len(m.Resources), engine.HumanBytes(m.TotalBytes))
	for _, r := range m.Resources {
		fmt.Printf("  - %-12s %-28s %s\n", r.Label(), r.Name, strings.Join(hosts(r.Domains), ", "))
	}

	var report *engine.RestoreReport
	shown := map[string]bool{}
	if m.Mode == engine.ModeFull {
		if *receiptFile != "" {
			return errors.New("checked relocation requires selective resources; full controller replacement has no safe abort authority")
		}
		chk, err := engine.CheckFull(ctx, in, f)
		if err != nil {
			return err
		}
		if len(chk.Blockers) > 0 {
			return errors.New("restore not allowed:\n  - " + strings.Join(chk.Blockers, "\n  - "))
		}
		for _, w := range chk.CoolifyWarnings {
			fmt.Println("Coolify:", w)
		}
		if chk.ArchProblem != "" {
			fmt.Println("WARNING:", chk.ArchProblem)
		}
		if len(chk.ExistingVolumes) > 0 {
			fmt.Printf("Volumes that already exist here get the backup's data (their current data is kept in *.cm-old-* volumes): %s\n", strings.Join(chk.ExistingVolumes, ", "))
		}
		fmt.Println("\nFULL RESTORE: this empty Coolify becomes an exact copy of the source (users, settings, keys, every resource).")
		if len(chk.RemoteServers) > 0 {
			fmt.Printf("The restored Coolify will also manage these remote servers: %s - stop the old Coolify to avoid two controllers.\n", strings.Join(chk.RemoteServers, ", "))
		}
		if !*yes && !confirm("Type 'yes' to replace this Coolify") {
			return errors.New("aborted")
		}
		pr := engine.NewProgress("Restore")
		stop := printProgress(pr)
		report, err = engine.ApplyFull(ctx, in, f, pr)
		stop()
		if err != nil {
			return err
		}
		// Coolify now runs with the source APP_KEY.
		if in, err = coolify.Detect(ctx); err != nil {
			return err
		}
	} else {
		if b := engine.PreflightSelective(ctx, in, f); len(b) > 0 {
			return errors.New("restore not allowed:\n  - " + strings.Join(b, "\n  - "))
		}
		sr, err := engine.PrepareSelective(ctx, in, f, *team)
		if err != nil {
			return err
		}
		decisions := map[string]dbx.Decision{}
		for _, c := range sr.Conflicts {
			d := dbx.NewCopy
			if *onConflict == "skip" {
				d = dbx.Skip
			}
			decisions[c.UUID] = d
			fmt.Printf("  ! %s %q already exists here - %s\n", c.Label(), c.Name, map[dbx.Decision]string{dbx.NewCopy: "restoring as a copy", dbx.Skip: "skipped"}[d])
		}
		if err := sr.Build(ctx, decisions); err != nil {
			return err
		}
		for _, n := range sr.Plan.Notes {
			shown[n] = true
			fmt.Println("  note:", n)
		}
		for _, v := range sr.ExistingVolumes {
			fmt.Println("  ! volume exists (gets the backup's data; its current data is kept aside):", v)
		}
		for _, h := range sr.HostPaths {
			switch {
			case h.Same:
				fmt.Println("  host file already identical here, kept:", h.Path)
			case h.Shared:
				fmt.Println("  ! host folder shared with the original resource, not overwritten:", h.Path)
			case h.Exists:
				fmt.Println("  ! host folder exists (current content moved aside, then restored):", h.Path)
			default:
				fmt.Println("  host folder restored:", h.Path)
			}
		}
		for _, d := range sr.DomainClashes {
			fmt.Println("  ! domain clash:", d)
		}
		for _, w := range sr.Warnings {
			fmt.Println("  !", w)
		}
		for _, w := range sr.CoolifyWarnings {
			fmt.Println("  coolify:", w)
		}
		if !*yes && !confirm("Restore these resources into this Coolify?") {
			return errors.New("aborted")
		}
		pr := engine.NewProgress("Restore")
		stop := printProgress(pr)
		if *receiptFile != "" {
			raw, err := os.ReadFile(*expectedPlan)
			if err != nil {
				return err
			}
			sr.BeforeApply = func() error {
				_, err := engine.RecordRelocationIntent(engine.RelocationIntentPath(*receiptFile), *transferID, raw, "effects_started")
				return err
			}
		}
		report, err = sr.Apply(ctx, pr)
		stop()
		if err != nil {
			return err
		}
	}
	for _, n := range report.Notes {
		if !shown[n] {
			shown[n] = true
			fmt.Println("  note:", n)
		}
	}
	if err := cliDomains(ctx, in, report, domainMap, !*yes); err != nil {
		// The resources are restored; a clashing one simply stays stopped.
		if *receiptFile != "" || len(domainMap) > 0 {
			return fmt.Errorf("requested relocation domains were not changed: %w", err)
		}
		fmt.Println("  ! domains were not changed:", err, "- change them in Coolify")
	}
	for _, p := range report.Problems {
		fmt.Println("  ✗", p)
	}
	if *noStart {
		if len(report.Problems) > 0 {
			return fmt.Errorf("restored, but %d dependency problem(s) remain - the next deploy would fail", len(report.Problems))
		}
		fmt.Println("\nRestored. Start the resources from the Coolify dashboard.")
		return nil
	}
	fmt.Println("\nStarting resources through Coolify…")
	pr = engine.NewProgress("Start")
	stop = printProgress(pr)
	results, err := engine.StartResources(ctx, in, report.Resources, pr)
	stop()
	if err != nil {
		return err
	}
	failed, held, stopped := 0, 0, 0
	for _, r := range results {
		mark := "✓"
		switch {
		case !r.OK:
			mark, failed = "✗", failed+1
		case r.Resource.Hold != "":
			mark, held = "!", held+1
		case r.Stopped:
			mark, stopped = "-", stopped+1
		}
		fmt.Printf("  %s %-28s %s\n", mark, r.Resource.Name, r.Message)
	}
	if v := engine.Verdict(failed, held, report.Problems); v != "" {
		return errors.New(v)
	}
	if *receiptFile != "" {
		raw, err := os.ReadFile(*expectedPlan)
		if err != nil {
			return err
		}
		receipt, err := engine.RelocationReceipt(results, raw, *transferID)
		if err != nil {
			return err
		}
		archive, err := os.Open(f.Path) // #nosec G703 -- f.Path is the archive named by the operator on this CLI invocation or the file this run downloaded itself
		if err != nil {
			return err
		}
		h := sha256.New()
		_, hashErr := io.Copy(h, archive)
		closeErr := archive.Close()
		if hashErr != nil {
			return hashErr
		}
		if closeErr != nil {
			return closeErr
		}
		receipt.ArchiveSHA256 = fmt.Sprintf("sha256:%x", h.Sum(nil))
		if err := writeJSON(*receiptFile, receipt); err != nil {
			return err
		}
	}
	redeployed := false
	if *verifyRedeploy {
		fmt.Println("\nRebuilding the applications on this server to prove the next deploy works…")
		pr = engine.NewProgress("Redeploy check")
		stop = printProgress(pr)
		checks, err := engine.VerifyRedeploy(ctx, in, report.Resources, pr)
		stop()
		if err != nil {
			return err
		}
		bad := 0
		for _, r := range checks {
			mark := "✓"
			if !r.OK {
				mark, bad = "✗", bad+1
			}
			fmt.Printf("  %s %-28s %s\n", mark, r.Resource.Name, r.Message)
		}
		if bad > 0 {
			return fmt.Errorf("Restored and running, but NOT redeployable: %d application(s) failed to rebuild here - a dependency of their build is missing on this server (see the deployment log in Coolify)", bad)
		}
		redeployed = len(checks) > 0
	}
	if f.Downloaded && !*keepDownload {
		if err := os.Remove(f.Path); err == nil { // #nosec G703 -- removes only the file this run downloaded (f.Downloaded) unless --keep-download
			fmt.Println("  note: the downloaded backup copy was deleted (the source server still has it)")
		}
	}
	if stopped > 0 {
		fmt.Printf("\nDone. %d resource(s) are stopped, as they were on the source; everything else is running and verified.\n", stopped)
	} else {
		fmt.Println("\nSUCCESS. Every resource is running, stable and reachable through the proxy.")
	}
	if redeployed {
		fmt.Println("Every application was also rebuilt here from its source and runs: later deploys work on this server.")
	}
	fmt.Println("Scheduled tasks/backups run here now too - disable them on the old server once you switch.")
	return nil
}

// cmdStartAll starts, through Coolify, every local resource without a running
// container (for example after an interrupted restore).
func cmdStartAll(ctx context.Context) error {
	in, err := detect(ctx)
	if err != nil {
		return err
	}
	rs, err := in.ListResources(ctx)
	if err != nil {
		return err
	}
	var todo []dbx.PlannedResource
	for _, r := range rs {
		if !r.Local() {
			continue
		}
		cs, err := docker.Containers(ctx, "label=com.docker.compose.project="+r.UUID, "status=running")
		if err == nil && len(cs) > 0 {
			continue
		}
		pr := dbx.PlannedResource{Resource: r, SourceUUID: r.UUID, WasRunning: true}
		if r.Table == "applications" {
			// The commit of its last successful deployment: its images are
			// tagged with it (a restored application can start from them).
			pr.Commit, _ = in.Scalar(ctx, "SELECT q.commit FROM application_deployment_queues q JOIN applications a ON a.id::text = q.application_id"+
				" WHERE a.uuid = "+coolify.SQLString(r.UUID)+" AND q.status = 'finished' AND q.pull_request_id = 0 ORDER BY q.id DESC LIMIT 1")
		}
		todo = append(todo, pr)
		fmt.Printf("  - %s (%s)\n", r.Name, r.Label())
	}
	if len(todo) == 0 {
		fmt.Println("Every resource on this server already has running containers.")
		return nil
	}
	pr := engine.NewProgress("Start")
	stop := printProgress(pr)
	results, err := engine.StartResources(ctx, in, todo, pr)
	stop()
	if err != nil {
		return err
	}
	failed := 0
	for _, r := range results {
		if !r.OK {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d resource(s) did not start - see the Coolify dashboard", failed)
	}
	return nil
}

// SourceEnv carries the restore source (a share code) instead of argv.
const SourceEnv = "COOLIFY_MIRROR_SOURCE"
