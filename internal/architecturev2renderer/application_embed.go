package architecturev2renderer

import (
	"strings"
	"sync"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/registry"
)

// ApplicationEmbedFrameAncestors is the Content-Security-Policy a route of an
// embeddable application answers with: only the application itself and
// kombify.io dashboards may frame it.
const ApplicationEmbedFrameAncestors = engine.ApplicationEmbedFrameAncestors

// embedAllowedModules holds the catalog application ids whose CUE
// presentation declares `embed: "allowed"` (#ApplicationPresentation), read
// once from the embedded CUE-generated registry snapshot. An unreadable
// snapshot embeds nothing.
var embedAllowedModules = sync.OnceValue(func() map[string]bool {
	allowed := map[string]bool{}
	snapshot, err := registry.EmbeddedSnapshot()
	if err != nil {
		return allowed
	}
	for _, application := range snapshot.Applications {
		if application.Embed == registry.EmbedAllowed && application.ModuleSlug != "" {
			allowed[application.ModuleSlug] = true
		}
	}
	return allowed
})

// applicationEmbedAllowed reports whether the application a workload module
// delivers may be framed by kombify dashboards. A workload module ref names
// its catalog application as stackkits-<application>-runtime; a module whose
// ref does not follow that shape is never embedded (fail closed).
func applicationEmbedAllowed(moduleRef string) bool {
	application, ok := strings.CutPrefix(moduleRef, "stackkits-")
	if !ok {
		return false
	}
	application, ok = strings.CutSuffix(application, "-runtime")
	if !ok || application == "" {
		return false
	}
	return embedAllowedModules()[application]
}

// ownEmbedImages names the published images of catalog applications people run
// as their own applications, so such an application follows that catalog
// application's embed decision.
var ownEmbedImages = map[string]string{
	"docker.io/louislam/uptime-kuma": "uptime-kuma",
	"ghcr.io/louislam/uptime-kuma":   "uptime-kuma",
}

// ownRouteEmbeds reports an address of an own application whose container runs
// the image of an application the catalog lets the kombify app show in a frame.
func ownRouteEmbeds(a ownapplication.Application, route ownapplication.Route) bool {
	image := a.Image
	for _, service := range a.Services {
		if service.Name == route.Service {
			image = service.Image
			if service.SourceImage != "" {
				image = service.SourceImage
			}
		}
	}
	image, _, _ = strings.Cut(image, "@")
	if tag := strings.LastIndex(image, ":"); tag > strings.LastIndex(image, "/") {
		image = image[:tag]
	}
	application, ok := ownEmbedImages[image]
	return ok && embedAllowedModules()[application]
}
