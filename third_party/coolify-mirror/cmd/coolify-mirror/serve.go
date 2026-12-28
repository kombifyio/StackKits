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
	"time"

	"github.com/mtalavi/coolify-mirror/internal/coolify"
	"github.com/mtalavi/coolify-mirror/internal/engine"
	"github.com/mtalavi/coolify-mirror/internal/transfer"
)

// --- serve -----------------------------------------------------------------------

func cmdServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	key := fs.String("key", "", "")
	mode := fs.String("mode", engine.ShareDirect, "")
	port := fs.Int("port", engine.DefaultPort, "")
	host := fs.String("host", "", "")
	openFW := fs.Bool("open-firewall", false, "")
	detach := fs.Bool("detach", false, "")
	ttl := fs.Duration("ttl", 24*time.Hour, "")
	token := fs.String("token", "", "")
	_ = fs.Bool("foreground", false, "")
	once := fs.Bool("once", false, "")
	noCode := fs.Bool("no-code", false, "")
	file, rest := firstArg(args)
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if file == "" {
		return errors.New("usage: coolify-mirror serve FILE")
	}
	if *key == "" {
		*key = os.Getenv(engine.KeyEnv)
	}
	if *key == "" {
		if b, err := os.ReadFile(file + ".key"); err == nil { // #nosec G703 -- file is the operator-supplied FILE argument of the serve command
			*key = strings.TrimSpace(string(b))
		}
	}
	if *key == "" {
		return errors.New("no key: pass --key (it was printed when the backup was created)")
	}
	_ = token // accepted for compatibility; the share code is kept with COOLIFY_MIRROR_SECRET
	opt := engine.ShareOptions{Mode: *mode, Port: *port, Host: *host, OpenFirewall: *openFW, Secret: os.Getenv(engine.SecretEnv), Dedicated: true}
	if *detach {
		pid, logf, err := engine.Detach(file, *key, opt, *ttl)
		if err != nil {
			return err
		}
		fmt.Printf("sharing in the background (pid %d, stops after %s); the link is in %s\n", pid, *ttl, logf)
		return nil
	}
	in, err := detect(ctx)
	if err != nil {
		return err
	}
	return serveLoop(ctx, in, file, *key, opt, *ttl, serveFlags{once: *once, noCode: *noCode})
}

// serveFlags are the kombify fork's serve options: once stops sharing after
// the first complete download (exit 0; a share that expires first exits 1);
// noCode never prints the share code or commands containing it, for a caller
// that holds the share secret itself (COOLIFY_MIRROR_SECRET).
type serveFlags struct {
	once, noCode bool
}

func serveLoop(ctx context.Context, in *coolify.Instance, file, key string, opt engine.ShareOptions, ttl time.Duration, sf serveFlags) error {
	if sf.noCode && opt.Secret == "" {
		return errors.New("--no-code needs the share secret in " + engine.SecretEnv)
	}
	if opt.Mode == engine.ShareDirect && engine.UFWBlocks(ctx, opt.Port) && !opt.OpenFirewall {
		fmt.Printf("note: ufw is active and port %d is not open; add --open-firewall or run: ufw allow %d/tcp\n", opt.Port, opt.Port)
	}
	sh, err := engine.StartShare(ctx, in, file, key, opt)
	if err != nil {
		return err
	}
	defer sh.Stop()
	if sf.noCode {
		fmt.Printf("\nSharing %s (%s mode) at %s; the share code is held by the caller\n", filepath.Base(file), sh.Mode, shareHost(sh.Code))
	} else {
		fmt.Printf("\nSharing %s (%s mode)\n\n  On the other Coolify server, run this one command (installs coolify-mirror and restores):\n\n    %s\n\n", filepath.Base(file), sh.Mode, sh.RestoreCommand())
		fmt.Printf("  Share code: %s  (coolify-mirror already there? sudo coolify-mirror restore %s)\n", sh.Code, sh.Code)
		fmt.Printf("  No GitHub access there? This gets the tool from this server instead:\n    %s\n\n", sh.ToolCommand())
	}
	fmt.Println("Waiting for downloads - press Ctrl+C to stop sharing.")
	var expire <-chan time.Time
	if ttl > 0 {
		expire = time.After(ttl)
	}
	last := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-expire:
			fmt.Println("share expired")
			if sf.once {
				return errors.New("the share expired before a complete download")
			}
			return nil
		case e := <-sh.Events:
			if e.Complete {
				fmt.Printf("  ✓ %s downloaded the complete backup (%s)\n", e.Remote, engine.HumanBytes(e.Total))
				if sf.once {
					return nil
				}
			} else if time.Since(last) > 2*time.Second {
				last = time.Now()
				fmt.Printf("  … %s: %s / %s\n", e.Remote, engine.HumanBytes(e.Sent), engine.HumanBytes(e.Total))
			}
		}
	}
}

func cmdServeInternal(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve-internal", flag.ContinueOnError)
	file := fs.String("file", "", "")
	binary := fs.String("binary", "", "")
	token := fs.String("token", "", "")
	listen := fs.String("listen", ":8080", "")
	ttl := fs.Duration("ttl", 24*time.Hour, "")
	tlsDir := fs.String("tls-dir", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	certPEM, err := os.ReadFile(filepath.Join(*tlsDir, "cert.pem"))
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(filepath.Join(*tlsDir, "key.pem"))
	if err != nil {
		return err
	}
	cert, err := transfer.LoadCert(certPEM, keyPEM)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	srv := &transfer.Server{File: *file, Token: *token, Binary: *binary, Cert: cert, OnEvent: func(e transfer.Event) { _ = enc.Encode(e) }}
	if b, err := os.ReadFile(filepath.Join(*tlsDir, "key.blob")); err == nil {
		srv.KeyBlob = b
	}
	if _, err := srv.Listen(*listen); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
	case <-time.After(*ttl): // never share forever, even if the parent is gone
	}
	srv.Close()
	return nil
}

// shareHost is the address part of a share code, without its secret.
func shareHost(code string) string {
	host, _, _ := strings.Cut(code, "/")
	return host
}
