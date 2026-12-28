package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/engine"

	"golang.org/x/term"
)

func hosts(ds []string) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = coolify.ShowHost(d)
	}
	return out
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// parseSetDomains checks --set-domain OLD=NEW values before anything is
// restored. NEW "-" removes the domain.
func parseSetDomains(set []string) (map[string]string, error) {
	repl := map[string]string{}
	for _, kv := range set {
		old, nw, ok := strings.Cut(kv, "=")
		old, nw = strings.TrimSpace(old), strings.TrimSpace(nw)
		if !ok || old == "" || nw == "" {
			return nil, fmt.Errorf("--set-domain %q: use OLD=NEW (NEW - removes the domain)", kv)
		}
		if nw != "-" {
			if strings.Contains(nw, ",") {
				return nil, fmt.Errorf("--set-domain %q: one domain per flag", kv)
			}
			if _, err := engine.NormalizeDomains(nw); err != nil {
				return nil, fmt.Errorf("--set-domain %q: %w", kv, err)
			}
		}
		repl[coolify.Host(old)] = nw
	}
	return repl, nil
}

// cliDomains applies --set-domain OLD=NEW and, when interactive, asks for
// every restored domain as the last step before starting.
func cliDomains(ctx context.Context, in *coolify.Instance, rep *engine.RestoreReport, repl map[string]string, ask bool) error {
	fields, err := engine.DomainFields(ctx, in, rep.Resources)
	if err != nil {
		return err
	}
	if len(fields) == 0 {
		if len(repl) > 0 {
			return errors.New("requested domain switches match no restored domain")
		}
		return nil
	}
	ask = ask && term.IsTerminal(int(os.Stdin.Fd()))
	if ask {
		fmt.Println("\nDomains (last step before starting). Enter = keep, '-' = no domain, several: comma separated.")
	}
	rd := bufio.NewReader(os.Stdin)
	for i := range fields {
		f := &fields[i]
		var parts []string
		for _, d := range coolify.SplitDomains(f.Value) {
			scheme := "https://"
			if strings.HasPrefix(d, "http://") {
				scheme = "http://"
			}
			if nw, ok := repl[coolify.Host(d)]; ok {
				if nw == "-" {
					continue
				}
				if !strings.Contains(nw, "://") {
					nw = scheme + nw
				}
				d = nw
			}
			parts = append(parts, d)
		}
		f.Value = strings.Join(parts, ",")
		for ask {
			fmt.Printf("  %s [%s]: ", f.Label, f.Value)
			line, _ := rd.ReadString('\n')
			line = strings.TrimSpace(line)
			if line == "" {
				break
			}
			if line == "-" {
				f.Value = ""
				break
			}
			v, err := engine.NormalizeDomains(line)
			if err != nil {
				fmt.Println("   ", err)
				continue
			}
			f.Value = v
			break
		}
		if v, err := engine.NormalizeDomains(f.Value); err != nil {
			return fmt.Errorf("%s: %w", f.Label, err)
		} else {
			f.Value = v
		}
	}
	if len(repl) > 0 {
		matched := map[string]bool{}
		for _, f := range fields {
			for _, d := range coolify.SplitDomains(f.Original) {
				if _, ok := repl[coolify.Host(d)]; ok {
					matched[coolify.Host(d)] = true
				}
			}
		}
		for old := range repl {
			if !matched[old] {
				return fmt.Errorf("requested domain %s is absent from restored selection", old)
			}
		}
	}
	if err := engine.ApplyDomains(ctx, in, rep.Resources, fields); err != nil {
		return err
	}
	actual, err := engine.DomainFields(ctx, in, rep.Resources)
	if err != nil {
		return err
	}
	values := map[string]string{}
	key := func(f engine.DomainField) string {
		return fmt.Sprintf("%s/%s/%s/%d", f.Resource, f.Kind, f.Service, f.ID)
	}
	for _, f := range actual {
		values[key(f)] = f.Value
	}
	for _, f := range fields {
		if values[key(f)] != f.Value {
			return fmt.Errorf("domain readback differs for %s", f.Label)
		}
	}
	return nil
}
