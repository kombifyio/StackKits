package appsetup

import "regexp"

var joinedServerSignInClient = regexp.MustCompile(`^stackkit-joined-[0-9a-f]{16}-(.+)$`)

// IsApplicationSignInClient reports whether clientID is the Pocket ID client of
// one application: its fixed name at the Authority, or the client the Authority
// registered for that application on a joined server.
func IsApplicationSignInClient(clientID, workloadRef string) bool {
	if clientID == "stackkit-"+workloadRef {
		return true
	}
	joined := joinedServerSignInClient.FindStringSubmatch(clientID)
	return joined != nil && joined[1] == workloadRef
}
