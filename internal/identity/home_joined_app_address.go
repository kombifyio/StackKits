package identity

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// Personal app addresses of applications on a joined server. The Authority
// alone issues, lists, renews and ends them; the joined server learns its own
// ones, as hashes, with the verification state it reads anyway
// (home_join_state.go), and its Access Gate checks them against that state.
//
// The joined server is trusted less than the Authority. With each read it
// reports which applications it serves and which addresses were used. A report
// counts only for the server whose key signed the read, only for hosts inside
// the names the Owner approved for it, and only for addresses issued for it
// that have not ended. It creates no address, brings none back and does not
// touch the person's device.
const (
	// The records have a file of their own: a release that does not know them
	// reads the Authority's own addresses as before.
	homeJoinedAppAddressesFile    = ".stackkit/custody/home-verifier/joined-app-addresses.json"
	homeJoinedAppAddressesSchema  = "stackkit.home-joined-app-addresses/v1"
	homeJoinedAppAddressesMaxSize = 256 << 10
	homeJoinedAppRoutesFile       = ".stackkit/custody/home-verifier/joined-app-routes.json"
	homeJoinedAppRoutesSchema     = "stackkit.home-joined-app-routes/v1"
	// One account holds an eighth of all active addresses on joined servers at
	// most, as with personal app hosts.
	homeJoinedAppAddressesPerAccount = 32
	homeJoinedAppAddressesCap        = 256

	// homeJoinedAppAddressMaxStateAge is how old the last verified state may be
	// for a joined server to admit a personal address.
	homeJoinedAppAddressMaxStateAge = time.Hour
	// A new address works on the joined server after its next read of the state.
	homeJoinedAppAddressStart = 2 * homeJoinedStateRefresh

	homeJoinReportHeader    = "Stackkit-Join-Report"
	homeJoinReportMaxBytes  = 16 << 10
	homeJoinReportMaxRoutes = 16
	// One server's routes are bounded so that those of every joined server fit
	// into the file, and written at most this often.
	homeJoinedServerRoutesMaxBytes = 6 << 10
	homeJoinedAppRoutesMaxSize     = homeJoinMaxServers*(homeJoinedServerRoutesMaxBytes+512) + 1<<10
	homeJoinedAppRoutesEvery       = time.Minute
	homeJoinReportMaxUses          = 32
	homeJoinReportMaxGroups        = 32

	// homeJoinedStateAgeFile keeps how old the held state is, for a server that
	// starts again with a clock that was set back.
	homeJoinedStateAgeFile   = ".stackkit/custody/home-verifier/joined-state-age.json"
	homeJoinedStateAgeSchema = "stackkit.home-joined-state-age/v1"
	homeJoinedStateAgeStep   = time.Minute
	// homeJoinedStateAgeNoted bounds a noted age; more is as good as this.
	homeJoinedStateAgeNoted = 365 * 24 * time.Hour
)

// homeJoinedAppAddress is one address at the Authority. ServerJoin is the
// serial the Authority drew for the intermediate when the Owner approved the
// join the address was issued under. Whatever a removed server presents to join
// again, its next approval has another one, so no address of it comes back.
type homeJoinedAppAddress struct {
	HomeAppOIDCSession
	Hash      string `json:"hash"`
	ServerRef string `json:"serverRef"`
	// ServerJoin is homeJoinedServer.IntermediateSerial.
	ServerJoin string `json:"serverJoin"`
}

func (a homeJoinedAppAddress) active(now time.Time) bool {
	return a.RevokedAt == nil && now.Before(a.ExpiresAt)
}

func (a homeJoinedAppAddress) of(server homeJoinedServer) bool {
	return a.ServerRef == server.Server.OwnerRef && a.ServerJoin != "" && a.ServerJoin == server.IntermediateSerial
}

type homeJoinedAppAddresses struct {
	Schema    string                 `json:"schema"`
	Addresses []homeJoinedAppAddress `json:"addresses"`
}

// homeJoinedStateAddress is one active address in the state of its server.
type homeJoinedStateAddress struct {
	ID        string `json:"id"`
	Hash      string `json:"hash"`
	Host      string `json:"host"`
	Account   string `json:"account"`
	Device    string `json:"device"`
	ExpiresAt int64  `json:"expiresAt"`
}

// homeJoinReport is what a joined server says with one read of the state. The
// proof of that read carries its digest.
type homeJoinReport struct {
	Routes []homeJoinedAppRoute `json:"routes"`
	Used   []homeJoinedAppUse   `json:"used,omitempty"`
}

// homeJoinedAppRoute is one application on a joined server whose apps take a
// personal address. App is the Route.AppAddress of the server's own table.
type homeJoinedAppRoute struct {
	Host     string   `json:"host"`
	App      string   `json:"app"`
	Groups   []string `json:"groups,omitempty"`
	HomeOnly bool     `json:"homeOnly,omitempty"`
}

type homeJoinedAppUse struct {
	ID string `json:"id"`
	At int64  `json:"at"`
}

type homeJoinedAppRoutes struct {
	Schema string `json:"schema"`
	// Servers are the routes by the server's owner reference.
	Servers map[string]homeJoinedServerRoutes `json:"servers"`
}

type homeJoinedServerRoutes struct {
	// Join is homeJoinedServer.IntermediateSerial.
	Join   string               `json:"join"`
	Routes []homeJoinedAppRoute `json:"routes"`
}

// ---- the Authority: what a joined server reports -------------------------------

// takeHomeJoinReport applies the report of one authenticated state read. A
// report that does not fit is ignored; it never keeps the server from its state.
func takeHomeJoinReport(root string, server homeJoinedServer, proof homeJoinProofClaims, header http.Header, now time.Time) {
	if server.MemberKeyID != "" {
		return
	}
	if !proof.AppAddresses {
		// An earlier release runs there again: its gate refuses the addresses, so
		// the Hub no longer offers them.
		recordHomeJoinedAppRoutes(root, server, nil, now)
		return
	}
	values := header.Values(homeJoinReportHeader)
	if proof.Report == "" || len(values) != 1 || len(values[0]) > homeJoinReportMaxBytes || homeTokenHash(values[0]) != proof.Report {
		return
	}
	raw, err := base64.RawURLEncoding.DecodeString(values[0])
	var report homeJoinReport
	if err != nil || json.Unmarshal(raw, &report) != nil {
		return
	}
	recordHomeJoinedAppRoutes(root, server, report.Routes, now)
	if err := renewHomeJoinedAppAddresses(root, server, report.Used, now); err != nil {
		slog.Warn("the use of personal addresses on a joined server was not recorded; it is reported again", "error", err)
	}
}

// admittedHomeJoinedAppRoutes are the reported routes a joined server may have:
// a known application at a host inside the names the Owner approved for it, each
// application once, at an address that opens away from home if it has one.
func admittedHomeJoinedAppRoutes(root string, server homeJoinedServer, reported []homeJoinedAppRoute) []homeJoinedAppRoute {
	result := []homeJoinedAppRoute{}
	if len(reported) == 0 {
		return result
	}
	address, err := homeIdentityAddress(root)
	if err != nil {
		return result
	}
	names := append(homeJoinIdentityNames(address), loadHomeAuthorityHosts(root)...)
	for _, route := range reported[:min(len(reported), homeJoinReportMaxRoutes)] {
		if accessgatetable.AppAddressService(route.App) == "" || len(route.Host) > 253 || homeJoinedHostRefusal(server.Server, names, route.Host) != "" ||
			len(route.Groups) > homeJoinReportMaxGroups || slices.ContainsFunc(route.Groups, func(group string) bool { return !homeGroupName.MatchString(group) }) ||
			slices.ContainsFunc(result, func(known homeJoinedAppRoute) bool { return known.Host == route.Host }) {
			continue
		}
		next := slices.Clone(result)
		if known := slices.IndexFunc(next, func(known homeJoinedAppRoute) bool { return known.App == route.App }); known < 0 {
			next = append(next, route)
		} else if next[known].HomeOnly && !route.HomeOnly {
			next[known] = route
		} else {
			continue
		}
		if raw, err := json.Marshal(next); err == nil && len(raw) <= homeJoinedServerRoutesMaxBytes {
			result = next
		}
	}
	return result
}

// homeJoinedAppRoutesWritten is when each server's report was last written.
var homeJoinedAppRoutesWritten sync.Map

func recordHomeJoinedAppRoutes(root string, server homeJoinedServer, reported []homeJoinedAppRoute, now time.Time) {
	routes := admittedHomeJoinedAppRoutes(root, server, reported)
	same := func(record homeJoinedAppRoutes) bool {
		known, listed := record.Servers[server.Server.OwnerRef]
		return !listed && len(routes) == 0 || listed && known.Join == server.IntermediateSerial && slices.EqualFunc(known.Routes, routes, func(a, b homeJoinedAppRoute) bool {
			return a.Host == b.Host && a.App == b.App && a.HomeOnly == b.HomeOnly && slices.Equal(a.Groups, b.Groups)
		})
	}
	if record, err := loadHomeJoinedAppRoutes(root); err == nil && same(record) {
		return
	}
	// A server that keeps changing its mind causes no more than one write a
	// minute. It reports again with its next read, so nothing is lost.
	written := root + "\x00" + server.Server.OwnerRef
	if last, ok := homeJoinedAppRoutesWritten.Load(written); ok && now.Sub(last.(time.Time)).Abs() < homeJoinedAppRoutesEvery {
		return
	}
	homeJoinedAppRoutesWritten.Store(written, now)
	err := updateHomeJoinedAppRoutes(root, func(record *homeJoinedAppRoutes) {
		if len(routes) == 0 {
			delete(record.Servers, server.Server.OwnerRef)
			return
		}
		record.Servers[server.Server.OwnerRef] = homeJoinedServerRoutes{Join: server.IntermediateSerial, Routes: routes}
	}, now)
	if err != nil {
		slog.Warn("the applications of a joined server were not recorded; it reports them again", "error", err)
	}
}

func updateHomeJoinedAppRoutes(root string, mutate func(*homeJoinedAppRoutes), now time.Time) error {
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedAppRoutesFile, 101)
	if err != nil {
		return err
	}
	defer release()
	// The servers report again, so an unreadable record is simply replaced.
	record, err := loadHomeJoinedAppRoutes(root)
	if err != nil {
		record = homeJoinedAppRoutes{Schema: homeJoinedAppRoutesSchema, Servers: map[string]homeJoinedServerRoutes{}}
	}
	mutate(&record)
	servers, err := loadHomeJoinedServers(root)
	if err != nil {
		return err
	}
	for ref, known := range record.Servers {
		if !slices.ContainsFunc(servers.Servers, func(entry homeJoinedServer) bool {
			return entry.current(now) && entry.Server.OwnerRef == ref && entry.IntermediateSerial == known.Join
		}) {
			delete(record.Servers, ref)
		}
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(raw) > homeJoinedAppRoutesMaxSize {
		return ErrHomeRegistryFull
	}
	return writeHomePrivate(root, homeJoinedAppRoutesFile, raw, false)
}

func loadHomeJoinedAppRoutes(root string) (homeJoinedAppRoutes, error) {
	record := homeJoinedAppRoutes{Schema: homeJoinedAppRoutesSchema, Servers: map[string]homeJoinedServerRoutes{}}
	err := readHomeRecords(root, homeJoinedAppRoutesFile, homeJoinedAppRoutesMaxSize, &record)
	if err == nil && (record.Schema != homeJoinedAppRoutesSchema || record.Servers == nil) {
		err = errors.New("identity: unreadable applications of the joined servers")
	}
	return record, err
}

// homeJoinedServerApp is an application a current joined server serves.
type homeJoinedServerApp struct {
	homeJoinedAppRoute
	Server homeJoinedServer
}

func (a homeJoinedServerApp) admits(groups []string) bool {
	return len(a.Groups) == 0 || slices.ContainsFunc(groups, func(group string) bool { return slices.Contains(a.Groups, group) })
}

// homeJoinedServerApps are the applications of the joined servers that are
// current now, at hosts that are still theirs.
func homeJoinedServerApps(root string, now time.Time) []homeJoinedServerApp {
	result := []homeJoinedServerApp{}
	record, err := loadHomeJoinedAppRoutes(root)
	if err != nil || len(record.Servers) == 0 {
		return result
	}
	servers, err := loadHomeJoinedServers(root)
	if err != nil {
		return result
	}
	for _, entry := range servers.Servers {
		known, listed := record.Servers[entry.Server.OwnerRef]
		if !listed || known.Join != entry.IntermediateSerial || !entry.current(now) || entry.MemberKeyID != "" {
			continue
		}
		for _, route := range admittedHomeJoinedAppRoutes(root, entry, known.Routes) {
			result = append(result, homeJoinedServerApp{homeJoinedAppRoute: route, Server: entry})
		}
	}
	return result
}

// homeHubJoinedServerApps are those of them this person may open, for the Hub.
// An application the home server has too appears once for each server, and the
// Hub shows where.
func homeHubJoinedServerApps(root, listener string, owner bool, groups []string, now time.Time) []homeHubApp {
	result := []homeHubApp{}
	for _, app := range homeJoinedServerApps(root, now) {
		if owner || app.admits(groups) {
			result = append(result, homeHubApp{
				Service: accessgatetable.AppAddressService(app.App), Host: app.Host, Path: "/",
				Name:     applicationName("stackkits-" + app.App + "-runtime"),
				Open:     listener != accessgatetable.ListenerRemote || !app.HomeOnly,
				PhoneApp: accessgatetable.Route{AppAddress: app.App}.AppAddressName(), Joined: true,
			})
		}
	}
	return result
}

// ---- the Authority: the addresses ----------------------------------------------

// issueHomeJoinedAppAddress gives the calling device its address for an
// application on a joined server. It asks for the same passkey sign-in as an
// address of this server, and for an account the application admits.
func (v *HomeVerifier) issueHomeJoinedAppAddress(caller HomeAuthentication, req HomeAppOIDCSessionRequest) (string, HomeAppOIDCSession, error) {
	refuse := func(err error) (string, HomeAppOIDCSession, error) { return "", HomeAppOIDCSession{}, err }
	now := v.now().UTC()
	if homeJoined(v.root) || !ValidHomeDeviceName(req.Name) {
		return refuse(ErrHomeNoticeNotFound)
	}
	apps := homeJoinedServerApps(v.root, now)
	index := slices.IndexFunc(apps, func(app homeJoinedServerApp) bool { return app.Host == req.Host })
	if index < 0 {
		return refuse(ErrHomeNoticeNotFound)
	}
	app := apps[index]
	if groups, _ := HomeAccountGroups(v.root, caller.Subject, now); !app.admits(groups) || homeAppToActivate(v.root, accessgatetable.AppAddressService(app.App), caller, now) {
		return refuse(ErrHomeNoticeNotFound)
	}
	secret, session, err := v.newHomeAppOIDCSession(caller, req, now)
	if err != nil {
		return refuse(err)
	}
	err = updateHomeJoinedAppAddresses(v.root, func(record *homeJoinedAppAddresses) error {
		record.trim(now)
		active, own := 0, 0
		for _, existing := range record.Addresses {
			if existing.active(now) {
				active++
				if existing.Account == session.Account {
					own++
				}
			}
		}
		if own >= homeJoinedAppAddressesPerAccount || active >= homeJoinedAppAddressesCap {
			return ErrHomeEnrollmentRateLimited
		}
		record.Addresses = append(record.Addresses, homeJoinedAppAddress{HomeAppOIDCSession: session, Hash: homeTokenHash(secret),
			ServerRef: app.Server.Server.OwnerRef, ServerJoin: app.Server.IntermediateSerial})
		return nil
	})
	if err != nil {
		return refuse(err)
	}
	return secret, session, nil
}

// trim drops ended addresses after a week and all but the last few of an
// account. The newest are at the end.
func (r *homeJoinedAppAddresses) trim(now time.Time) {
	r.Addresses = trimEndedAppAddresses(r.Addresses, now, func(address homeJoinedAppAddress) (string, time.Time, *time.Time) {
		return address.Account, address.ExpiresAt, address.RevokedAt
	})
}

// homeJoinedAddressesInForce tells which addresses of server the Authority
// stands by now: active, at a host that is still the server's, of a person who
// was not removed, on a device nobody took back. A device entry that only
// lapsed unused does not end an address in use: a phone may never open the Hub
// again, and what a joined server reports must not keep the device's entry alive.
func homeJoinedAddressesInForce(root string, server homeJoinedServer, now time.Time) (func(homeJoinedAppAddress) bool, error) {
	registry, err := loadHomeDeviceRegistry(root)
	if err != nil {
		return nil, err
	}
	ended := append([]string{}, registry.RemovedAccounts...)
	if state, stateErr := loadHomeVerifierState(root); stateErr == nil {
		ended = append(ended, state.Trust.RevokedSubjects...)
	}
	return func(record homeJoinedAppAddress) bool {
		if server.MemberKeyID != "" || !record.of(server) || !record.active(now) || slices.Contains(ended, record.Account) ||
			slices.Contains(registry.RevokedKeys, record.Device) || homeJoinedHostRefusal(server.Server, nil, record.Host) != "" {
			return false
		}
		device, known := findHomeDevice(registry.Devices, record.Device)
		return !known || !device.Revoked && device.AccountSubject == record.Account
	}, nil
}

// homeJoinedStateAddresses are the addresses the state of server names.
func homeJoinedStateAddresses(root string, server homeJoinedServer, now time.Time) ([]homeJoinedStateAddress, error) {
	record, err := loadHomeJoinedAppAddresses(root)
	if err != nil || len(record.Addresses) == 0 {
		return nil, err
	}
	inForce, err := homeJoinedAddressesInForce(root, server, now)
	if err != nil {
		return nil, err
	}
	result := []homeJoinedStateAddress{}
	for _, address := range record.Addresses {
		if inForce(address) {
			result = append(result, homeJoinedStateAddress{ID: address.ID, Hash: address.Hash, Host: address.Host,
				Account: address.Account, Device: address.Device, ExpiresAt: address.ExpiresAt.Unix()})
		}
	}
	return result, nil
}

// renewHomeJoinedAppAddresses lets addresses of server that were used last
// another lifetime from that use, about once a day. A report about any other
// address changes nothing.
func renewHomeJoinedAppAddresses(root string, server homeJoinedServer, uses []homeJoinedAppUse, now time.Time) error {
	if len(uses) == 0 || len(uses) > homeJoinReportMaxUses {
		return nil
	}
	inForce, err := homeJoinedAddressesInForce(root, server, now)
	if err != nil {
		return err
	}
	renew := func(record *homeJoinedAppAddresses) bool {
		changed := false
		for _, use := range uses {
			at := time.Unix(use.At, 0).UTC()
			if at.After(now) {
				at = now.Truncate(time.Second)
			}
			for index := range record.Addresses {
				address := &record.Addresses[index]
				if address.ID == use.ID && inForce(*address) && address.ExpiresAt.Sub(at) <= HomeAppOIDCSessionLifetime-homeAppOIDCRenewAfter {
					address.ExpiresAt, changed = at.Add(HomeAppOIDCSessionLifetime), true
				}
			}
		}
		return changed
	}
	record, err := loadHomeJoinedAppAddresses(root)
	if err != nil || !renew(&record) {
		return err
	}
	return updateHomeJoinedAppAddresses(root, func(record *homeJoinedAppAddresses) error {
		renew(record)
		return nil
	})
}

// homeJoinedAppAddressIDs names the listed sessions that are for a joined server
// among those actor sees.
func homeJoinedAppAddressIDs(root string, actor HomeActor) []string {
	record, _ := loadHomeJoinedAppAddresses(root)
	ids := []string{}
	for _, address := range record.Addresses {
		if actor.Owner || address.Account == actor.Account {
			ids = append(ids, address.ID)
		}
	}
	return ids
}

// endHomeJoinedAppAddresses takes back every active address that match names.
func endHomeJoinedAppAddresses(root string, now time.Time, match func(homeJoinedAppAddress) bool) (int, error) {
	record, err := loadHomeJoinedAppAddresses(root)
	if err == nil && !slices.ContainsFunc(record.Addresses, func(address homeJoinedAppAddress) bool {
		return address.RevokedAt == nil && match(address)
	}) {
		return 0, nil
	}
	ended := 0
	err = updateHomeJoinedAppAddresses(root, func(record *homeJoinedAppAddresses) error {
		for index := range record.Addresses {
			if address := &record.Addresses[index]; address.RevokedAt == nil && match(*address) {
				at := now.UTC()
				address.RevokedAt, ended = &at, ended+1
			}
		}
		return nil
	})
	return ended, err
}

// homeJoinedAppAddressesAfter tells what becomes of the active addresses of entry
// when server replaces it: nothing to say, "go on", or "must be set up again" when
// at least one ends.
func homeJoinedAppAddressesAfter(root string, entry homeJoinedServer, server HomeJoinServer, same bool, now time.Time) string {
	record, err := loadHomeJoinedAppAddresses(root)
	if err != nil {
		return "must be set up again"
	}
	after := ""
	for _, address := range record.Addresses {
		if !address.of(entry) || !address.active(now) {
			continue
		}
		if !same || homeJoinedHostRefusal(server, nil, address.Host) != "" {
			return "must be set up again"
		}
		after = "go on"
	}
	return after
}

// carryHomeJoinedAppAddresses keeps the addresses of a server the Owner approved
// again, as when its 90 days ran out. The caller has proof that it is the same.
func carryHomeJoinedAppAddresses(root string, before, after homeJoinedServer) {
	record, err := loadHomeJoinedAppAddresses(root)
	if err == nil && !slices.ContainsFunc(record.Addresses, func(address homeJoinedAppAddress) bool { return address.of(before) }) {
		return
	}
	err = updateHomeJoinedAppAddresses(root, func(record *homeJoinedAppAddresses) error {
		for index := range record.Addresses {
			if record.Addresses[index].of(before) {
				record.Addresses[index].ServerJoin = after.IntermediateSerial
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("the personal addresses of a joined server were not carried to its new approval; people get new ones in the Hub", "error", err)
	}
}

// endHomeJoinedServerAppAddresses runs when a joined server was removed: its
// applications leave the Hub and its addresses are ended. The server learns no
// state any more and refuses them by itself within
// homeJoinedAppAddressMaxStateAge.
func endHomeJoinedServerAppAddresses(root string, removed []homeJoinedServer, now time.Time) {
	_, err := endHomeJoinedAppAddresses(root, now, func(address homeJoinedAppAddress) bool {
		return slices.ContainsFunc(removed, address.of)
	})
	if record, loadErr := loadHomeJoinedAppRoutes(root); err == nil && (loadErr != nil || len(record.Servers) != 0) {
		err = updateHomeJoinedAppRoutes(root, func(*homeJoinedAppRoutes) {}, now)
	}
	if err != nil {
		slog.Warn("the personal addresses of a removed joined server were not marked as ended; none of them is in any state", "error", err)
	}
}

func updateHomeJoinedAppAddresses(root string, mutate func(*homeJoinedAppAddresses) error) error {
	release, err := localevidence.AcquireCustodyLock(root, homeJoinedAppAddressesFile, 101)
	if err != nil {
		return err
	}
	defer release()
	record, err := loadHomeJoinedAppAddresses(root)
	if err != nil {
		return err
	}
	if err := mutate(&record); err != nil {
		return err
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(raw) > homeJoinedAppAddressesMaxSize {
		return ErrHomeRegistryFull
	}
	return writeHomePrivate(root, homeJoinedAppAddressesFile, raw, false)
}

func loadHomeJoinedAppAddresses(root string) (homeJoinedAppAddresses, error) {
	record := homeJoinedAppAddresses{Schema: homeJoinedAppAddressesSchema, Addresses: []homeJoinedAppAddress{}}
	err := readHomeRecords(root, homeJoinedAppAddressesFile, homeJoinedAppAddressesMaxSize, &record)
	if err == nil && record.Schema != homeJoinedAppAddressesSchema {
		err = errors.New("identity: unreadable personal addresses of the joined servers")
	}
	return record, err
}

// ---- the joined server ---------------------------------------------------------

// newHomeJoinReport is what this joined server says with its next read: the
// applications of its own route table whose apps take a personal address, and
// the addresses used since the last read.
func newHomeJoinReport(root string, table []accessgatetable.Route) homeJoinReport {
	report := homeJoinReport{Routes: []homeJoinedAppRoute{}, Used: homeJoinedAppUses.pending(root)}
	for _, route := range table {
		if route.AppAddress != "" && len(report.Routes) < homeJoinReportMaxRoutes {
			report.Routes = append(report.Routes, homeJoinedAppRoute{Host: route.Host, App: route.AppAddress, Groups: route.Groups,
				HomeOnly: route.Exposure == accessgatetable.ExposureLocalOnly})
		}
	}
	return report
}

func (r homeJoinReport) encode() (string, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	if len(encoded) > homeJoinReportMaxBytes {
		return "", errors.New("identity: the report to the Authority is too large")
	}
	return encoded, nil
}

// verifyHomeJoinedAppAddress admits an address on a joined server: one of this
// server's own in the last verified state, for its host, before its end and
// while the state revokes neither device nor person. A state older than an hour
// admits none, whether or not the application has household groups, so an
// address ends within the hour on a server that lost its Authority or was
// removed.
func (v *HomeVerifier) verifyHomeJoinedAppAddress(secret, host string) (HomeAppOIDCSession, error) {
	now := v.now().UTC()
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.joinedLocked(now) {
		return HomeAppOIDCSession{}, ErrHomeAccessDenied
	}
	age := v.snapshot.joinedAge(now)
	if age > homeJoinedAppAddressMaxStateAge || !v.snapshot.noted || v.snapshot.noteFailed || v.snapshot.stateAt.After(now.Add(HomeClockLeeway)) {
		return HomeAppOIDCSession{}, ErrHomeAccessDenied
	}
	address, known := v.snapshot.appAddresses[homeTokenHash(secret)]
	// The end counts by the later of the clock and the state's own time.
	at := now
	if counted := v.snapshot.stateAt.Add(age); counted.After(at) {
		at = counted
	}
	expires := time.Unix(address.ExpiresAt, 0).UTC()
	if !known || address.Host != host || !at.Before(expires) || !v.snapshot.joinedActive(address.Device, address.Account) {
		return HomeAppOIDCSession{}, ErrHomeAccessDenied
	}
	if expires.Sub(at) <= HomeAppOIDCSessionLifetime-homeAppOIDCRenewAfter {
		homeJoinedAppUses.add(v.root, address.ID, at)
	}
	return HomeAppOIDCSession{ID: address.ID, Host: address.Host, Account: address.Account, Device: address.Device, ExpiresAt: expires}, nil
}

// joinedLocked brings the snapshot up to date and reports whether it is a joined
// server's.
func (v *HomeVerifier) joinedLocked(now time.Time) bool {
	v.refreshLocked(now, now.Sub(v.attempted).Abs() >= homeRevocationRefresh)
	return v.snapshot != nil && v.snapshot.joined
}

// answersAsJoined tells a joined server from an Authority for one request. A
// joined server's snapshot says so itself, at most homeRevocationRefresh old like
// every other decision by it. Without one the trust file decides, so a server
// that becomes joined stops using its own records with that same request.
func (v *HomeVerifier) answersAsJoined() bool {
	now := v.now().UTC()
	v.mu.Lock()
	joined := v.snapshot != nil && v.snapshot.joined && v.joinedLocked(now)
	v.mu.Unlock()
	return joined || homeJoined(v.root)
}

// homeJoinedAppUseLog keeps in memory which addresses were used and not yet
// reported. A use lost with the process is made up for by the next one.
type homeJoinedAppUseLog struct {
	mu   sync.Mutex
	uses map[string]map[string]time.Time
}

var homeJoinedAppUses = homeJoinedAppUseLog{uses: map[string]map[string]time.Time{}}

func (l *homeJoinedAppUseLog) add(root, id string, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.uses[root] == nil {
		l.uses[root] = map[string]time.Time{}
	}
	l.uses[root][id] = at.Truncate(time.Second)
}

// pending are the oldest unreported uses, as many as one report carries.
func (l *homeJoinedAppUseLog) pending(root string) []homeJoinedAppUse {
	l.mu.Lock()
	defer l.mu.Unlock()
	result := []homeJoinedAppUse{}
	for id, at := range l.uses[root] {
		result = append(result, homeJoinedAppUse{ID: id, At: at.Unix()})
	}
	slices.SortFunc(result, func(a, b homeJoinedAppUse) int {
		if a.At != b.At {
			return int(a.At - b.At)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return result[:min(len(result), homeJoinReportMaxUses)]
}

// reported forgets uses the Authority has taken.
func (l *homeJoinedAppUseLog) reported(root string, uses []homeJoinedAppUse) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, use := range uses {
		if at, ok := l.uses[root][use.ID]; ok && at.Unix() <= use.At {
			delete(l.uses[root], use.ID)
		}
	}
}

// ---- how old the held state is -------------------------------------------------

// homeJoinedStateAge is the note of how old the state signed at StateAt was. A
// personal address opens only while a well-formed note for exactly the held
// state exists: without one nothing tells a state put back or a clock set back.
// Everything else on the joined server does without it.
type homeJoinedStateAge struct {
	Schema   string `json:"schema"`
	StateAt  int64  `json:"stateAt"`
	AgeInSec int64  `json:"ageSeconds"`
}

// joinedAge is how old the state is by the wall clock, by the running process
// and by the note, whichever is most. A clock that is set back makes no state
// younger.
func (s *homeDeviceSnapshot) joinedAge(now time.Time) time.Duration {
	s.aged = max(s.aged, now.Sub(s.stateAt), s.aged+now.Sub(s.agedAt))
	s.agedAt = now
	return s.aged
}

// age is the noted age, bounded so that no number overflows.
func (n homeJoinedStateAge) age() time.Duration {
	return time.Duration(min(max(n.AgeInSec, 0), int64(homeJoinedStateAgeNoted/time.Second))) * time.Second
}

// takeAge continues the age of the state a new snapshot holds from the previous
// snapshot and from the note. It reports false for a state that is older than the
// one the process already held, which is a file put back.
func (s *homeDeviceSnapshot) takeAge(prior *homeDeviceSnapshot, now time.Time) bool {
	s.agedAt = now
	s.takeNote(s.note)
	if s.noted {
		s.aged = s.note.age()
	}
	if prior != nil && prior.joined && prior.issuer.keyID == s.issuer.keyID {
		// A held state from the future was signed before the clocks were set
		// back; it is no measure for a newer one (acceptHomeJoinedState).
		if s.stateAt.Before(prior.stateAt) && !prior.stateAt.After(now.Add(HomeClockLeeway)) {
			prior.takeNote(s.note)
			return false
		}
		if s.stateAt.Equal(prior.stateAt) {
			s.aged, s.noteFailed, s.noteTried = max(s.aged, prior.joinedAge(now)), prior.noteFailed, prior.noteTried
		}
	}
	return true
}

// takeNote keeps the note as read and whether it is one of the held state.
func (s *homeDeviceSnapshot) takeNote(note homeJoinedStateAge) {
	s.note = note
	s.noted = note.Schema == homeJoinedStateAgeSchema && note.AgeInSec >= 0 && note.StateAt == s.stateAt.Unix()
}

// readHomeJoinedStateAge returns the note, or one that fits no state.
func readHomeJoinedStateAge(root string) homeJoinedStateAge {
	var note homeJoinedStateAge
	raw, err := readHomePrivate(root, homeJoinedStateAgeFile, 4<<10)
	if err != nil || decodeHomeJoinStrict(raw, &note) != nil {
		return homeJoinedStateAge{}
	}
	return note
}

// homeJoinedStateAgeFailing holds the workspaces whose note could not be
// written, so a lasting fault is logged once and not with every read.
var homeJoinedStateAgeFailing sync.Map

// writeHomeJoinedStateAge notes the age. Where that fails the earlier note goes, so
// it cannot vouch for an earlier state after a restart.
func writeHomeJoinedStateAge(root string, stateAt time.Time, age time.Duration) error {
	// Rounded up: a note never says less than the age, or the last one could stay
	// just within the hour.
	raw, err := json.Marshal(homeJoinedStateAge{Schema: homeJoinedStateAgeSchema, StateAt: stateAt.Unix(), AgeInSec: int64((max(age, 0) + time.Second - 1) / time.Second)})
	if err == nil {
		err = replaceHomeServed(root, homeJoinedStateAgeFile, raw)
	}
	if err == nil {
		if _, failing := homeJoinedStateAgeFailing.LoadAndDelete(root); failing {
			slog.Info("the age of the Authority's verification state is noted again")
		}
		return nil
	}
	_ = removeHomePrivate(root, homeJoinedStateAgeFile)
	if _, failing := homeJoinedStateAgeFailing.LoadOrStore(root, true); !failing {
		slog.Warn("the age of the Authority's verification state cannot be noted; personal app addresses are refused until it can", "error", err)
	}
	return err
}

// removeHomeJoinedStateAge takes the note away. Without one no address opens.
func removeHomeJoinedStateAge(root string) {
	if err := removeHomePrivate(root, homeJoinedStateAgeFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("the noted age of an earlier verification state was not removed", "error", err)
	}
}

// keepHomeJoinedStateAge runs after every read, whether or not it brought a
// state and whether or not anybody uses an address. It takes the held state into
// memory, so its age counts from here on by the running process, and notes that
// age about once a minute until the state is too old for a personal address. A
// process that just started writes the note once at once: where that fails, a
// restart would forget how old the state is.
//
// A note that cannot be written is taken away, so a restart finds none, and tried
// again at the same pace while the state could still open an address.
func keepHomeJoinedStateAge(root string, started bool) {
	v, err := HomeVerifierFor(root)
	if err != nil {
		return
	}
	now := v.now().UTC()
	v.mu.Lock()
	defer v.mu.Unlock()
	v.refreshLocked(now, true)
	s := v.snapshot
	// Without a valid note the true age is unknown and none is made up, unless this
	// process knew it when writing the note failed.
	if s == nil || !s.joined || !s.noted && !s.noteFailed {
		return
	}
	age, last := s.joinedAge(now), s.noteTried
	if s.noted {
		last = max(last, s.note.age())
	}
	if !started && (last > homeJoinedAppAddressMaxStateAge || age-last < homeJoinedStateAgeStep) {
		return
	}
	s.noteTried = age
	s.noteFailed = writeHomeJoinedStateAge(v.root, s.stateAt, age) != nil
	if s.noteFailed {
		s.noted = false
		return
	}
	s.takeNote(readHomeJoinedStateAge(v.root))
}
