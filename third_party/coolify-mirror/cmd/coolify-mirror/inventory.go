package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/engine"
)

// --- files -----------------------------------------------------------------------

func cmdFiles(ctx context.Context, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("files", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "")
	all := fs.Bool("all", false, "")
	backups := fs.Bool("backups", false, "")
	var names []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		names = append(names, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if os.Geteuid() != 0 {
		return errors.New("run it as root: sudo coolify-mirror files")
	}
	list, err := engine.ListStored(ctx)
	if err != nil {
		return err
	}
	switch sub {
	case "list", "ls":
		free, total := engine.DiskSpace(engine.HomeDir)
		fmt.Printf("coolify-mirror keeps %s on this server (disk: %s free of %s)\n\n",
			engine.HumanBytes(engine.StoredTotal(list)), engine.HumanBytes(free), engine.HumanBytes(total))
		if len(list) == 0 {
			fmt.Println("Nothing - no backups, downloads or safety copies are kept here.")
			return nil
		}
		// The NAME column fits the longest name: names are typed to delete, never cut.
		nameW := 4
		for _, f := range list {
			nameW = max(nameW, len(f.Name))
		}
		fmt.Printf("%-12s %-*s %10s  %-16s  %s\n", "KIND", nameW, "NAME", "SIZE", "DATE", "ABOUT")
		for _, f := range list {
			about := f.About
			if len(f.Shares) > 0 {
				about += "  [shared right now]"
			}
			if f.Busy != "" {
				about += "  [in use: " + f.Busy + "]"
			}
			fmt.Printf("%-12s %-*s %10s  %-16s  %s\n", engine.KindLabel(f.Kind), nameW, f.Name, engine.HumanBytes(f.Size), f.ModTime.Format("2006-01-02 15:04"), about)
		}
		fmt.Println("\nDelete with: coolify-mirror files delete NAME [NAME...]")
		fmt.Println("        or: coolify-mirror files delete --backups   (every backup not in use)")
		fmt.Println("        or: coolify-mirror files delete --all       (everything not in use)")
		return nil
	case "delete", "rm":
	default:
		return fmt.Errorf("unknown files command %q (use: files, files delete NAME...)", sub)
	}
	var todo []engine.StoredFile
	byName := map[string]engine.StoredFile{}
	ready := map[string]bool{}
	for _, f := range engine.ReadyBackups(list) {
		ready[f.Name] = true
	}
	for _, f := range list {
		byName[f.Name] = f
		if (*all || *backups && ready[f.Name]) && f.Busy == "" {
			todo = append(todo, f)
		}
	}
	for _, n := range names {
		f, ok := byName[strings.TrimPrefix(n, engine.BackupsDir+"/")]
		if !ok {
			f, ok = byName[filepath.Base(n)]
		}
		if !ok {
			return fmt.Errorf("%q is not in the list - see: coolify-mirror files", n)
		}
		if f.Busy != "" {
			return fmt.Errorf("%s cannot be deleted now: %s", f.Name, f.Busy)
		}
		// Not already in the list from --all / --backups.
		if !*all && !(*backups && ready[f.Name]) {
			todo = append(todo, f)
		}
	}
	if len(todo) == 0 && *backups && len(names) == 0 {
		return errors.New("no backups to delete here (not in use) - see: coolify-mirror files")
	}
	if len(todo) == 0 {
		return errors.New("nothing to delete: name the files (see: coolify-mirror files), or use --backups or --all")
	}
	for _, f := range todo {
		fmt.Printf("  - %-12s %s (%s)\n", engine.KindLabel(f.Kind), f.Name, engine.HumanBytes(f.Size))
		for _, w := range engine.DeleteWarnings(f) {
			fmt.Println("      !", w)
		}
	}
	if !*yes && !confirm(fmt.Sprintf("Delete %d item(s) and free %s?", len(todo), engine.HumanBytes(engine.StoredTotal(todo)))) {
		return errors.New("aborted - nothing was deleted")
	}
	var freed int64
	failed := 0
	for _, f := range todo {
		if err := engine.DeleteStored(ctx, f); err != nil {
			failed++
			fmt.Printf("  ✗ %s: %v\n", f.Name, err)
			continue
		}
		freed += f.Size
		fmt.Printf("  ✓ deleted %s\n", f.Name)
	}
	free, _ := engine.DiskSpace(engine.HomeDir)
	fmt.Printf("\nFreed %s - %s free now.\n", engine.HumanBytes(freed), engine.HumanBytes(free))
	if failed > 0 {
		return fmt.Errorf("%d item(s) were not deleted", failed)
	}
	return nil
}

// --- list ------------------------------------------------------------------------

func cmdList(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	in, err := detect(ctx)
	if err != nil {
		return err
	}
	rs, err := in.ListResources(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(rs, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	projects := coolify.GroupProjects(rs)
	fmt.Printf("Coolify %s on %s - %d project(s), %d resource(s)\n", in.Version, in.Hostname, len(projects), len(rs))
	// Columns as wide as their longest value (capped); longer names are cut and
	// several domains that do not fit show as "first +N" (all of them: --json).
	domainsOf := func(r coolify.Resource) string {
		if len(r.Domains) == 0 {
			return "-"
		}
		hs := make([]string, len(r.Domains))
		for i, d := range r.Domains {
			hs[i] = coolify.ShowHost(d)
		}
		coolify.SortMainFirst(hs)
		if all := strings.Join(hs, ", "); len(hs) == 1 || len([]rune(all)) <= 40 {
			return all
		}
		return fmt.Sprintf("%s +%d", hs[0], len(hs)-1)
	}
	domW, kindW, nameW, statW := 6, 4, 4, 6
	for _, r := range rs {
		domW = max(domW, len([]rune(domainsOf(r))))
		kindW = max(kindW, len(r.Label()))
		nameW = max(nameW, len([]rune(r.Name)))
		statW = max(statW, len(r.Status))
	}
	domW, nameW = min(domW, 44), min(nameW, 36)
	// col cuts s to n characters or pads it to n (by characters, not bytes).
	col := func(s string, n int) string {
		r := []rune(s)
		if len(r) > n {
			return string(r[:n-1]) + "…"
		}
		return s + strings.Repeat(" ", n-len(r))
	}
	for _, p := range projects {
		run := "stopped"
		switch p.RunState() {
		case "running":
			run = "running"
		case "partly":
			run = "partly running"
			if p.Degraded() == 0 {
				run = fmt.Sprintf("%d of %d running", p.Running(), len(p.Resources))
			}
		}
		fmt.Printf("\n%s  (%s · %s)\n", p.Title(), p.Kinds(), run)
		for _, r := range p.Resources {
			where := ""
			if !r.Local() {
				where = "  [remote: " + r.ServerName + "]"
			}
			fmt.Printf("  %s  %s  %s  %s  %s%s\n", col(domainsOf(r), domW), col(r.Label(), kindW),
				col(r.Name, nameW), col(r.Status, statW), r.UUID, where)
		}
	}
	fmt.Println("\nBack up a whole project: coolify-mirror backup --project NAME (or one of its domains)")
	fmt.Println("Every domain and field: coolify-mirror list --json")
	return nil
}
