package appsetup

import "github.com/kombifyio/stackkits/internal/architecturev2renderer"

// releaseAdmitted reports a release an application may run when its owner is
// set up or read back: the catalog default, a tested catalog release or an
// owner-accepted in-track update of the entry image.
func releaseAdmitted(moduleRef, pinned, version string) bool {
	if version == pinned {
		return true
	}
	for _, release := range architecturev2renderer.AdmittedWorkloadReleases(moduleRef) {
		if release.Release == version {
			return true
		}
	}
	return architecturev2renderer.WorkloadReleaseInTrack(moduleRef, version)
}

// CloudreveReleaseAdmitted reports a Files release the owner setup admits.
func CloudreveReleaseAdmitted(version string) bool {
	return releaseAdmitted("stackkits-cloudreve-runtime", CloudrevePinnedVersion, version)
}

// EmbyReleaseAdmitted reports an Emby release the owner check admits.
func EmbyReleaseAdmitted(version string) bool {
	return releaseAdmitted("stackkits-emby-runtime", EmbyPinnedVersion, version)
}
