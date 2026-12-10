package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// Wings-owned game containers are outside the Compose graph the snapshot owner
// quiesces (ADR-0043). A game server that keeps running while its world is
// copied gives a crash-consistent world at best, and one that keeps running
// while a restore replaces its world writes the old state back. The hold
// stops every running game server with the game's own stop command (which
// saves the world), runs the operation, and starts exactly those servers
// again. A journal lets the next hold resume servers an interrupted one left
// stopped.

const gameServerHoldJournal = ".stackkit/backups/game-server-hold.json"

type gameServerHoldRecord struct {
	Servers   []string  `json:"servers"`
	StartedAt time.Time `json:"startedAt"`
}

// withGameServersHeld runs operation with the owner's running game servers
// stopped. Without an applied Game workload it runs operation directly. When
// required is false, a Panel that cannot be reached degrades to a warning so a
// crash-consistent backup still happens; restore passes required=true.
func withGameServersHeld(ctx context.Context, workspace string, required bool, operation func() error) error {
	resume, err := prepareGameServersHeld(ctx, workspace, required)
	if err != nil {
		return err
	}
	return errors.Join(operation(), resume())
}

// prepareGameServersHeld lets the restore lifecycle acquire the existing hold
// after locked admission and keep its matching resume inside that same lock.
func prepareGameServersHeld(ctx context.Context, workspace string, required bool) (func() error, error) {
	noop := func() error { return nil }
	authority, err := inspectNativeV2AppliedAuthority(ctx, workspace, specFile)
	if err != nil || !planSelectsWorkload(authority, "game") {
		return noop, nil
	}
	deployment, err := nativeAppliedWorkloadDeployment(authority, "game")
	if err != nil {
		return noop, holdUnavailable(required, err, func() error { return nil })
	}
	keys, err := gameCustodyKeys(workspace, deployment)
	if err != nil {
		return noop, holdUnavailable(required, err, func() error { return nil })
	}
	journalPath := filepath.Join(workspace, filepath.FromSlash(gameServerHoldJournal))
	panel := func(panelCtx context.Context, use func(panel appsetup.GamePanel) error) error {
		return nativehost.WithStandaloneComposeHTTP(panelCtx, workspace, deployment, func(client *http.Client, baseURL string) error {
			panel, err := keys.panel(client, baseURL)
			if err != nil {
				return err
			}
			return use(panel)
		})
	}
	held := readGameServerHold(journalPath)
	stopErr := panel(ctx, func(game appsetup.GamePanel) error {
		states, err := game.OwnedGameServers(ctx)
		if err != nil {
			return err
		}
		for identifier, state := range states {
			if state != "offline" && state != "" && !slices.Contains(held, identifier) {
				held = append(held, identifier)
			}
		}
		sort.Strings(held)
		if err := writeGameServerHold(journalPath, held); err != nil {
			return err
		}
		for _, identifier := range held {
			if states[identifier] == "offline" {
				continue
			}
			if err := game.StopGameServer(ctx, identifier, 3*time.Minute); err != nil {
				return err
			}
		}
		return nil
	})
	resume := func() error { return resumeGameServersHeld(ctx, journalPath, held, panel) }
	if stopErr != nil {
		if len(held) == 0 {
			return noop, holdUnavailable(required, stopErr, func() error { return nil })
		}
		return noop, errors.Join(fmt.Errorf("stop game servers before the operation: %w", stopErr), resume())
	}
	if len(held) > 0 {
		printInfo("Stopped %d game server(s) so their worlds are saved consistently", len(held))
	}
	return resume, nil
}

func resumeGameServersHeld(ctx context.Context, journalPath string, held []string, panel func(context.Context, func(appsetup.GamePanel) error) error) error {
	if len(held) == 0 {
		_ = os.Remove(journalPath)
		return nil
	}
	// The operation may have recreated the Panel; reconnect and give it
	// time to boot before the start signals.
	resumeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()
	for {
		pending := []string{}
		err := panel(resumeCtx, func(game appsetup.GamePanel) error {
			var errs []error
			for _, identifier := range held {
				if err := game.StartGameServer(resumeCtx, identifier); err != nil {
					pending = append(pending, identifier)
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		})
		if err == nil {
			_ = os.Remove(journalPath)
			printInfo("Started %d game server(s) again", len(held))
			return nil
		}
		if resumeCtx.Err() != nil {
			return fmt.Errorf("restart game servers after the operation (the next backup or restore retries them): %w", err)
		}
		if len(pending) > 0 {
			held = pending
		}
		select {
		case <-resumeCtx.Done():
			return fmt.Errorf("restart game servers after the operation (the next backup or restore retries them): %w", errors.Join(err, resumeCtx.Err()))
		case <-time.After(10 * time.Second):
		}
	}
}

func holdUnavailable(required bool, cause error, operation func() error) error {
	if required {
		return fmt.Errorf("game servers must be stopped first, but the game Panel is not usable: %w", cause)
	}
	printWarning("Game servers could not be stopped (%v); world copies in this snapshot are crash-consistent", cause)
	return operation()
}

func planSelectsWorkload(authority nativeV2AppliedAuthority, workload string) bool {
	for _, target := range authority.Plan.ApplyRequirements().RuntimeInstances {
		if target.WorkloadRef == workload {
			return true
		}
	}
	return false
}

func readGameServerHold(path string) []string {
	var record gameServerHoldRecord
	raw, err := os.ReadFile(path) // #nosec G304 -- This reads the local lifecycle hold record whose path the hold workflow constructed.
	if err != nil || json.Unmarshal(raw, &record) != nil {
		return nil
	}
	return record.Servers
}

func writeGameServerHold(path string, servers []string) error {
	raw, err := json.Marshal(gameServerHoldRecord{Servers: servers, StartedAt: time.Now().UTC()})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
