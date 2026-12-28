package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/engine"
)

// --- backup ----------------------------------------------------------------------

func cmdBackup(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	full := fs.Bool("full", false, "")
	projects := fs.String("project", "", "")
	domains := fs.String("domain", "", "")
	uuids := fs.String("uuid", "", "")
	all := fs.Bool("all", false, "")
	noDeps := fs.Bool("no-deps", false, "")
	consistency := fs.String("consistency", engine.ConsistencyPause, "")
	images := fs.String("images", engine.ImagesApps, "")
	includeBackups := fs.Bool("include-backups", false, "")
	output := fs.String("output", engine.BackupsDir, "")
	serve := fs.Bool("serve", false, "")
	mode := fs.String("mode", engine.ShareDirect, "")
	port := fs.Int("port", engine.DefaultPort, "")
	host := fs.String("host", "", "")
	openFW := fs.Bool("open-firewall", false, "")
	drainedPath := fs.String("drained", "", "")
	expectedPlan := fs.String("expected-plan", "", "")
	transferID := fs.String("transfer-id", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	in, err := detect(ctx)
	if err != nil {
		return err
	}
	req := engine.BackupRequest{Mode: engine.ModeSelective, OutputDir: *output, Consistency: *consistency,
		Images: *images, IncludeBackups: *includeBackups, Key: os.Getenv(engine.KeyEnv)}
	if *expectedPlan != "" {
		raw, err := os.ReadFile(*expectedPlan)
		if err != nil {
			return err
		}
		req.ExpectedPlan = raw
	}
	if *drainedPath != "" {
		rec, err := readDrainRecord(*drainedPath)
		if err != nil {
			return err
		}
		req.Drained = rec.Running()
		if len(req.ExpectedPlan) > 0 && (!rec.Complete() || rec.TransferID != *transferID || rec.PlanSHA256 != fmt.Sprintf("sha256:%x", sha256.Sum256(req.ExpectedPlan)) || rec.Server != in.Hostname) {
			return errors.New("source drain does not match this exact plan, transfer and server")
		}
		if len(req.ExpectedPlan) > 0 {
			if err := engine.VerifySourceDrain(ctx, rec); err != nil {
				return err
			}
		}
	}
	if len(req.ExpectedPlan) > 0 && *drainedPath == "" {
		return errors.New("checked relocation backup requires its completed source drain")
	}
	if *full {
		req.Mode = engine.ModeFull
	} else {
		rs, err := in.ListResources(ctx)
		if err != nil {
			return err
		}
		sel, err := selectResources(rs, *all, splitList(*projects), splitList(*domains), splitList(*uuids))
		if err != nil {
			return err
		}
		if !*noDeps {
			deps, err := engine.ResolveDependencies(ctx, in, sel, rs)
			if err != nil {
				return err
			}
			for _, d := range deps {
				fmt.Printf("+ adding %s %q - %s\n", d.Resource.Label(), d.Resource.Name, d.Reason)
				sel = append(sel, d.Resource)
			}
		}
		req.Resources = sel
	}
	pr := engine.NewProgress("Backup")
	stopPrint := printProgress(pr)
	res, err := engine.Backup(ctx, in, req, pr)
	stopPrint()
	if err != nil {
		return err
	}
	shownKey := res.Key
	if req.Key != "" {
		shownKey = "(held by the caller)"
	}
	fmt.Printf("\nBackup complete in %s\n  file: %s\n  size: %s (data: %s)\n  key:  %s\n",
		engine.HumanDuration(res.Duration), res.Path, engine.HumanBytes(res.Size), engine.HumanBytes(res.RawBytes), shownKey)
	if !*serve {
		fmt.Printf("\nShare it with:  %s serve %s\n", os.Args[0], res.Path)
		return nil
	}
	return serveLoop(ctx, in, res.Path, res.Key, engine.ShareOptions{Mode: *mode, Port: *port, Host: *host, OpenFirewall: *openFW, Dedicated: true}, 0, serveFlags{})
}

func selectResources(rs []coolify.Resource, all bool, projects, domains, uuids []string) ([]coolify.Resource, error) {
	var sel []coolify.Resource
	seen := map[string]bool{}
	add := func(r coolify.Resource) {
		if !seen[r.UUID] {
			seen[r.UUID] = true
			sel = append(sel, r)
		}
	}
	for _, r := range rs {
		if all && r.Local() {
			add(r)
		}
	}
	// A project brings everything in it (all its environments, unless named
	// as project/environment); resources on remote servers are left out.
	grouped := coolify.GroupProjects(rs)
	for _, name := range projects {
		found := false
		for _, p := range grouped {
			if !coolify.MatchProject(p, name) {
				continue
			}
			found = true
			local, remote := p.Local()
			for _, r := range local {
				add(r)
			}
			if len(remote) > 0 {
				fmt.Printf("! project %s: %d resource(s) on remote servers are not included\n", p.Title(), len(remote))
			}
		}
		if !found {
			return nil, fmt.Errorf("no project %q (use its name as in Coolify, name/environment, or one of its domains - see: coolify-mirror list)", name)
		}
	}
	for _, d := range domains {
		found := false
		for _, r := range rs {
			for _, rd := range r.Domains {
				if strings.EqualFold(coolify.Host(rd), coolify.Host(d)) || strings.EqualFold(strings.Split(coolify.Host(rd), "/")[0], d) {
					add(r)
					found = true
				}
			}
		}
		if !found {
			return nil, fmt.Errorf("no resource serves domain %q", d)
		}
	}
	for _, u := range uuids {
		found := false
		for _, r := range rs {
			if r.UUID == u {
				add(r)
				found = true
			}
		}
		if !found {
			return nil, fmt.Errorf("no resource with uuid %q", u)
		}
	}
	if len(sel) == 0 {
		return nil, errors.New("nothing selected: use --project, --domain, --uuid, --all or --full")
	}
	return sel, nil
}
