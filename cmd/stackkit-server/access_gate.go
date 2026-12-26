package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/auth/accessgate"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/stackkitmcp"
)

// accessGateRoutesEnvironment is the compiler-owned route table the core
// Compose artifact gives this process.
const accessGateRoutesEnvironment = "STACKKIT_ACCESS_GATE_ROUTES"

// loadAccessGateTable reads and validates the route table. A missing or
// invalid table fails closed: the process does not start, so every
// forward-auth call fails and every gated route stays closed.
func loadAccessGateTable() (accessgate.Table, error) {
	raw := os.Getenv(accessGateRoutesEnvironment)
	if strings.TrimSpace(raw) == "" {
		return accessgate.Table{}, fmt.Errorf("%s is required with --access-gate-listen", accessGateRoutesEnvironment)
	}
	return accessgate.ParseTable([]byte(raw))
}

// accessGateAppHosts are the hosts with a route the Owner opened to app
// passes away; the Hub issues passes for these only.
func accessGateAppHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.AppAccessAway && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// accessGateAppOIDCHosts are the hosts with a route that admits Hub-issued,
// device-bound Pocket ID app OIDC sessions, in the app's personal server
// address or in a request header; the Hub issues app OIDC sessions for these only.
func accessGateAppOIDCHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if (route.AppAddress != "" || route.AppOIDCSessionAllowed(route.Path)) && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// accessGateAppAddressHosts are the hosts whose apps take a personal server
// address.
func accessGateAppAddressHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.AppAddress != "" && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	return hosts
}

// accessGateAppHostServices are the routes of the services whose apps get a
// personal host name.
func accessGateAppHostServices(table accessgate.Table) []accessgate.Route {
	return slices.DeleteFunc(slices.Clone(table.Routes), func(route accessgate.Route) bool { return route.AppHost == "" })
}

// accessGateLaunchHosts are the hosts a browser session opens; the Hub signs
// launch proofs for these only.
func accessGateLaunchHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.LaunchHostRoute() && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// accessGateKombifyLaunchHosts are the hosts with an AuthenticationHuman
// PrivilegeUser route that admits kombify-account sessions (excludes Vault and
// every privileged route).
func accessGateKombifyLaunchHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if route.KombifySessionAllowed(route.Path) && !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

func serveAccessGate(server *http.Server) {
	servePlainListener("access gate", server)
}

// servePlainListener serves a core-network listener the routers call; a
// failure stops the process, so the service restarts instead of half-running.
func servePlainListener(name string, server *http.Server) {
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error(name+" listener failed", "error", err)
			os.Exit(1)
		}
	}()
	slog.Info(name+" listening", "addr", server.Addr)
}

// identityMCPAgentEnvelopes is the /mcp side of the agent class: it verifies
// the envelope the gate admitted with the exact body and spends the gate's
// admission (identity.ConsumeHomeAgentEnvelope).
type identityMCPAgentEnvelopes struct{ root string }

func (a identityMCPAgentEnvelopes) ConsumeAgentEnvelope(envelope, method, path string, body []byte) (stackkitmcp.AgentEnvelopePrincipal, error) {
	principal, err := identity.ConsumeHomeAgentEnvelope(a.root, envelope, method, path, body, time.Now())
	if err != nil {
		return stackkitmcp.AgentEnvelopePrincipal{}, err
	}
	slog.Info("agent call reached /mcp", "sub", principal.CloudSubject, "act", principal.AgentInstance, "lid", principal.LeaseID, "jti", principal.JTI)
	return stackkitmcp.AgentEnvelopePrincipal{
		Account: principal.Account, AgentInstance: principal.AgentInstance, LeaseID: principal.LeaseID, Capability: principal.Capability,
		LinkRef: principal.LinkRef,
	}, nil
}

// accessGateHosts are every host of the route table.
func accessGateHosts(table accessgate.Table) []string {
	hosts := []string{}
	for _, route := range table.Routes {
		if !slices.Contains(hosts, route.Host) {
			hosts = append(hosts, route.Host)
		}
	}
	return hosts
}
