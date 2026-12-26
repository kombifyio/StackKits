package commands

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

type upgradeProgress struct {
	mu      sync.Mutex
	step    string
	waiting string
	done    chan struct{}
	wg      sync.WaitGroup
	once    sync.Once
}

var (
	upgradeProgressMu     sync.Mutex
	activeUpgradeProgress *upgradeProgress
)

// startUpgradeProgressHeartbeat prints an initial upgrade status line and a
// periodic heartbeat every lifecycleHeartbeatEvery while an upgrade or recovery
// is running. Like Apply's heartbeat, it stays silent in --quiet and machine
// (--json) modes so stdout remains a single JSON document for automated callers.
func startUpgradeProgressHeartbeat(startedMessage, waitingMessage string) *upgradeProgress {
	if humanOutputSuppressed() || publicUpgradeJSON || quiet {
		return nil
	}
	interval := lifecycleHeartbeatEvery
	p := &upgradeProgress{
		waiting: strings.TrimSpace(waitingMessage),
		done:    make(chan struct{}),
	}
	if p.waiting == "" {
		p.waiting = "Still upgrading"
	}
	upgradeProgressMu.Lock()
	previous := activeUpgradeProgress
	activeUpgradeProgress = p
	upgradeProgressMu.Unlock()
	if previous != nil {
		previous.Stop()
	}
	if strings.TrimSpace(startedMessage) != "" {
		printInfo("%s", startedMessage)
	}
	started := time.Now()
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-p.done:
				return
			case now := <-ticker.C:
				elapsed := now.Sub(started).Round(time.Second)
				p.mu.Lock()
				step := p.step
				waiting := p.waiting
				p.mu.Unlock()
				if step != "" {
					printInfo("%s (%s elapsed): %s", waiting, elapsed, step)
				} else {
					printInfo("%s (%s elapsed).", waiting, elapsed)
				}
			}
		}
	}()
	return p
}

func (p *upgradeProgress) setStep(message string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.step = strings.TrimSpace(message)
	p.mu.Unlock()
}

func (p *upgradeProgress) Stop() {
	if p == nil {
		return
	}
	p.once.Do(func() {
		close(p.done)
		p.wg.Wait()
		upgradeProgressMu.Lock()
		if activeUpgradeProgress == p {
			activeUpgradeProgress = nil
		}
		upgradeProgressMu.Unlock()
	})
}

// reportUpgradeStep prints a named upgrade phase line for human callers and
// updates the active upgrade heartbeat so periodic status lines name the step
// currently running. Silent in --quiet and machine (--json) modes.
func reportUpgradeStep(format string, args ...any) {
	if publicUpgradeJSON {
		return
	}
	message := strings.TrimSpace(fmt.Sprintf(format, args...))
	if message == "" {
		return
	}
	upgradeProgressMu.Lock()
	current := activeUpgradeProgress
	upgradeProgressMu.Unlock()
	if current != nil {
		current.setStep(message)
	}
	printInfo("%s", message)
}
