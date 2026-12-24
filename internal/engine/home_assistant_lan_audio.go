package engine

import "maps"

// The audio route of the managed Home Assistant. A voice device or an ESPHome
// speaker fetches a spoken answer over plain HTTP and can neither sign in nor
// trust the home's certificate. The router lets exactly two paths through to
// Home Assistant on its open HTTP listener; everything else there keeps going
// to HTTPS and the sign-in. Both paths end in 128 random bits that Home
// Assistant makes per piece of audio, and both are read only.
//
// It names no host, so it holds when the host gets another address: the
// integration in internal/hastackkits hands the device the current one, which
// it learns from the LAN discovery helper. Without that helper there is no
// audio route.
const homeAssistantLANAudioRule = "(Method(`GET`) || Method(`HEAD`)) && (" +
	"PathRegexp(`^/api/tts_proxy/[A-Za-z0-9_-]{22}\\.[a-z0-9]+$`) || " +
	"PathRegexp(`^/api/esphome/ffmpeg_proxy/[0-9a-f]{32}/[A-Za-z0-9_-]{22}\\.[a-z0-9]+$`))"

// addHomeAssistantLANAudioLabels adds the audio route to the entry component,
// for private addresses only. The rate bounds a neighbour who tries names.
func addHomeAssistantLANAudioLabels(labels map[string]string, router string) {
	audio := router + "-lan-audio"
	maps.Copy(labels, map[string]string{
		"traefik.http.routers." + audio + ".entrypoints":                      "web",
		"traefik.http.routers." + audio + ".rule":                             composeLiteral(homeAssistantLANAudioRule),
		"traefik.http.routers." + audio + ".priority":                         "10000",
		"traefik.http.routers." + audio + ".middlewares":                      audio + "-home@docker," + audio + "-rate@docker",
		"traefik.http.routers." + audio + ".service":                          router,
		"traefik.http.middlewares." + audio + "-home.ipallowlist.sourcerange": "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16",
		"traefik.http.middlewares." + audio + "-rate.ratelimit.average":       "10",
		"traefik.http.middlewares." + audio + "-rate.ratelimit.burst":         "50",
	})
}
