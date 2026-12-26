package architecturev2renderer

import "strings"

// RemoteReachConnectorImage is the pinned cloudflared image (ref@digest) of
// the remote reach connector that carries kombify.me tunnel mode or the
// Owner's own Cloudflare Tunnel to the remote listener (homelab identity
// target §8). It is the catalog's Cloudflare Tunnel connector pin, the same
// upstream image as the kombify AI connector, so one pin moves both.
func RemoteReachConnectorImage() string {
	return kombifyAIConnectorImageRef + "@" + kombifyAIConnectorImageDigest
}

// RemoteReachDoorImage is the router image of the sign-in connector's door: the
// pin of the Basement core's remote router, which every home server runs, so
// the door needs no further download and one pin moves both.
func RemoteReachDoorImage() string {
	_, router, _ := strings.Cut(basementCoreCompose, "\n  router-remote:\n    image: ")
	image, _, _ := strings.Cut(router, "\n")
	return image
}
