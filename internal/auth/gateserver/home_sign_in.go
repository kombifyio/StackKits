package gateserver

import (
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/auth/accessgate"
)

// homeSignIn is the second forward-auth call of a LAN router whose host has a
// TinyAuth zone. A device session of the gate that the route admits, its
// household groups included, needs no TinyAuth and therefore no Pocket ID.
// Every other request gets the answer of the zone's TinyAuth unchanged.
type homeSignIn struct {
	gate      *accessgate.Gate
	transport http.RoundTripper
}

func newHomeSignIn(gate *accessgate.Gate) homeSignIn {
	return homeSignIn{gate: gate, transport: &http.Transport{Proxy: nil, DisableCompression: true, MaxIdleConnsPerHost: 16, IdleConnTimeout: time.Minute}}
}

func (s homeSignIn) register(mux *http.ServeMux) {
	mux.Handle(accessgate.PathHomeSignIn+"{service}", s)
}

func (s homeSignIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	service := r.PathValue("service")
	if !accessgatetable.HomeSignInService(service) {
		http.NotFound(w, r)
		return
	}
	if s.gate.ServeHomeSession(w, r) {
		return
	}
	proxy := httputil.ReverseProxy{
		Transport: s.transport,
		Rewrite: func(call *httputil.ProxyRequest) {
			call.Out.URL = &url.URL{Scheme: "http", Host: service + ":3000", Path: "/api/auth/traefik"}
			call.Out.Host = ""
			// The router wrote these from the request itself; TinyAuth decides by
			// them and leads the person back to them.
			for _, name := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
				if values := call.In.Header.Values(name); len(values) != 0 {
					call.Out.Header[name] = values
				}
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			slog.Warn("the sign-in service did not answer", "service", service)
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}
