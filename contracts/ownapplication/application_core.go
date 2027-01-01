package ownapplication

import "errors"

// The cores an own application runs beside. The joined Cloud server of a Modern
// Homelab is none of them: it holds no Owner key and no application secrets.
const (
	HomeCoreModuleRef  = "stackkits-basement-core-lite-runtime"
	CloudCoreModuleRef = "stackkits-cloud-core-standalone-runtime"
)

// AdmitCloudServer names what an own application may not ask for on a Cloud Kit
// server. The server has a public address and no home network around it, so
// everybody on the Internet would reach an address without the Homelab sign-in
// and every published port. The reviewed way out to the Internet needs the
// connection of a home to kombify, which such a server does not have.
func (a Application) AdmitCloudServer() error {
	for _, route := range a.RouteList() {
		if !route.Protected() {
			return errors.New("an own application on a cloud server always has the Homelab sign-in; signIn false is for a home network")
		}
	}
	if len(a.PublishedPorts) != 0 {
		return errors.New("an own application on a cloud server publishes no ports; it is reached at its web address")
	}
	if a.OutboundEnabled() || len(a.EgressAllowlist) != 0 {
		return errors.New("an own application on a cloud server has no outbound Internet access in this version")
	}
	return nil
}
