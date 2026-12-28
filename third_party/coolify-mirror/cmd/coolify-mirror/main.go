// Command coolify-mirror backs up Coolify resources (or a whole Coolify
// server) into one encrypted file, shares it over HTTP, and restores it on
// another Coolify server as an exact mirror.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mtalavi/coolify-mirror/internal/archive"
	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/engine"
	"github.com/mtalavi/coolify-mirror/internal/run"
	"github.com/mtalavi/coolify-mirror/internal/ui"

	"golang.org/x/term"
)

func main() {
	os.Exit(realMain(os.Args[1:]))
}

func realMain(args []string) int {
	// SIGHUP (the SSH connection dropped) cancels like Ctrl+C, so paused
	// containers are resumed and a failed restore is rolled back.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
		args = args[1:]
	}
	if cmd != "serve-internal" {
		openLog(cmd)
	}
	var err error
	switch cmd {
	case "":
		if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
			usage()
			return 2
		}
		err = ui.Run(ctx)
	case "list", "ls":
		err = cmdList(ctx, args)
	case "backup":
		err = cmdBackup(ctx, args)
	case "restore":
		err = cmdRestore(ctx, args)
	case "serve", "share":
		err = cmdServe(ctx, args)
	case "serve-internal":
		err = cmdServeInternal(ctx, args)
	case "start-all":
		err = cmdStartAll(ctx)
	case "update":
		err = cmdUpdate(ctx)
	case "files":
		err = cmdFiles(ctx, args)
	case "plan":
		err = cmdPlan(ctx, args)
	case "drain":
		err = cmdDrain(ctx, args)
	case "undrain":
		err = cmdUndrain(ctx, args)
	case "relocation-resume":
		err = cmdRelocationResume(ctx, args)
	case "relocation-abort":
		err = cmdRelocationAbort(ctx, args)
	case "relocation-status":
		err = cmdRelocationStatus(ctx, args)
	case "check":
		err = cmdCheck(ctx, args)
	case "version", "--version", "-v":
		if len(args) > 0 && args[0] == "--json" {
			_ = writeJSON("", engine.Tool())
			return 0
		}
		fmt.Println("coolify-mirror", engine.Version, engine.ForkRevision)
		return 0
	case "help", "--help", "-h":
		usage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		return 2
	}
	if err != nil {
		var nr notReadyError
		if errors.As(err, &nr) {
			fmt.Fprintln(os.Stderr, nr.Error())
			return exitNotReady
		}
		if errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "\ncancelled")
			return 130
		}
		fmt.Fprintln(os.Stderr, "\nERROR:", err)
		if logPath != "" {
			fmt.Fprintln(os.Stderr, "details:", logPath)
		}
		return 1
	}
	return 0
}

func usage() {
	fmt.Print(`coolify-mirror ` + engine.Version + ` - full backup & restore / mirror for Coolify

Run it as root on a Coolify server:

  ./coolify-mirror                      interactive menu (arrow keys)

  ./coolify-mirror list                 show the projects, their resources and domains
  ./coolify-mirror backup [flags]       create a backup
        --project NAME,…                whole projects: everything in them (name as in Coolify,
                                        name/environment, or a domain of the project)
        --full                          whole Coolify server (instead of selected resources)
        --domain a.com,b.com            back up the resources serving these domains
        --uuid x,y                      back up these resources (uuid)
        --all                           every resource on this server
        --no-deps                       do not add databases the resources depend on
        --consistency pause|stop|live   how running containers are handled (default pause)
        --images apps|all|none          which docker images to include (default apps)
        --include-backups               full mode: include /data/coolify/backups
        --output DIR                    where to write the file (default /data/coolify-mirror/backups)
        --serve                         share the file over HTTPS when done
  ./coolify-mirror serve FILE [flags]   share an existing backup file
        --mode direct|proxy             direct HTTPS port (default 8123) or through Coolify's proxy on port 443
        --port 8123  --host IP  --open-firewall  --detach  --ttl 24h
  ./coolify-mirror restore CODE        download, verify and restore a shared backup
                                        (CODE = HOST/xxxx-xxxx-… shown on the source; a link or a .cmb file also works)
        --key KEY                       if the link has no #key=... part
        --yes                           do not ask for confirmation
        --on-conflict copy|skip         selective restore: resource already exists here
        --team ID                       selective restore: target team (default 0)
        --no-start                      do not start/deploy restored resources
        --verify-redeploy               after starting, rebuild every application Coolify builds
                                        (same commit, no cache) to prove the next deploy works here
        --keep-download                 keep the downloaded file after a successful restore
        --set-domain OLD=NEW            replace a restored domain (repeatable, e.g. a.com=b.com);
                                        without --yes every domain is asked for at the end
  ./coolify-mirror files                list what coolify-mirror keeps here (backups, downloads,
                                        safety copies of restores, logs) with sizes
  ./coolify-mirror files delete NAME…   delete them to free disk space (NAME as listed)
        --backups                       every backup (made here or downloaded) not in use
        --all                           everything that is not in use
        --yes                           do not ask for confirmation
  ./coolify-mirror plan [flags]         read-only inventory of what a backup would take
                                        (same selection flags as backup; --json, --output FILE)
  ./coolify-mirror check --plan FILE    on the destination: can that plan be restored here?
                                        (--json; exit code 3 when blocked)
  ./coolify-mirror drain --plan FILE    on the source: stop the planned apps and services
                                        (databases keep running; --output FILE, --json)
  ./coolify-mirror undrain --record FILE
                                        start again what that drain stopped (--json)
  ./coolify-mirror version [--json]     build identity (upstream commit, kombify fork revision)
  ./coolify-mirror start-all            ask Coolify to start every resource on this server
                                        that has no running container (recovery helper)

Guide with a screenshot of every screen: ` + engine.SiteURL + `
Source, releases and issues:            ` + engine.RepoURL + `
`)
}

var logPath string

func openLog(cmd string) {
	if os.Geteuid() != 0 {
		return
	}
	if err := os.MkdirAll(engine.LogsDir, 0o700); err != nil {
		return
	}
	if cmd == "" {
		cmd = "menu"
	}
	logPath = filepath.Join(engine.LogsDir, time.Now().Format("20060102-150405")+"-"+cmd+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		logPath = ""
		return
	}
	run.SetLog(f)
	archive.SetDebugLog(func(s string) { run.Logf("%s", s) })
	ui.LogPath = logPath
	engine.CurrentLog = logPath
	run.Logf("coolify-mirror %s %s", engine.Version, cmd)
}

func detect(ctx context.Context) (*coolify.Instance, error) {
	in, err := coolify.Detect(ctx)
	if err != nil {
		return nil, err
	}
	if msg := engine.RecoverPaused(ctx); msg != "" {
		fmt.Println("note:", msg)
	}
	return in, nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdUpdate(ctx context.Context) error {
	v, err := engine.SelfUpdate(ctx)
	if err != nil {
		return err
	}
	if v == "" {
		fmt.Println("coolify-mirror", engine.Version, "is the latest release.")
		return nil
	}
	fmt.Printf("Updated coolify-mirror %s -> %s\n", engine.Version, v)
	return nil
}

// printProgress prints step changes and a percentage line (non-interactive mode).
func printProgress(pr *engine.Progress) func() {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		states := map[int]engine.StepState{}
		lastPct := time.Now()
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		emit := func(v engine.View) {
			for i, s := range v.Steps {
				prev, seen := states[i]
				if seen && prev == s.State {
					continue
				}
				states[i] = s.State
				switch s.State {
				case engine.Running:
					fmt.Printf("  … %s %s\n", s.Title, s.Detail)
				case engine.Done:
					fmt.Printf("  ✓ %s  %s\n", s.Title, s.Note)
				case engine.Failed:
					fmt.Printf("  ✗ %s  %v\n", s.Title, s.Err)
				case engine.Skipped:
					fmt.Printf("  - %s  %s\n", s.Title, s.Note)
				}
			}
		}
		for {
			v := pr.Snapshot()
			emit(v)
			if time.Since(lastPct) > 5*time.Second && !v.Finished && v.TotalBytes > 0 {
				lastPct = time.Now()
				fmt.Printf("  [%3.0f%%] %s / %s  (%s)\n", v.Fraction()*100, engine.HumanBytes(v.DoneBytes), engine.HumanBytes(v.TotalBytes), engine.HumanDuration(v.Elapsed))
			}
			select {
			case <-done:
				v := pr.Snapshot()
				emit(v)
				for _, w := range v.Warnings {
					fmt.Println("  ! " + w)
				}
				return
			case <-tick.C:
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

func firstArg(args []string) (string, []string) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a, append(append([]string{}, args[:i]...), args[i+1:]...)
		}
	}
	return "", args
}

func confirm(q string) bool {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return false
	}
	flushInput(int(os.Stdin.Fd()))
	fmt.Printf("%s [yes/No]: ", q)
	asked := time.Now()
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadString('\n')
		s := strings.ToLower(strings.TrimSpace(line))
		// An empty line faster than anyone can type is the tail of the
		// Enter that started the command (CR LF terminals), not an answer.
		if s == "" && err == nil && time.Since(asked) < 150*time.Millisecond {
			continue
		}
		return s == "y" || s == "yes"
	}
}
