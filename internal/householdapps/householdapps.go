// Package householdapps names the node apps an owner can grant a household
// member individually and the Pocket ID groups that carry the grants.
package householdapps

import (
	"slices"
	"strings"
)

const (
	// OpenGroup admits a member to every user-tier app. It is the default and
	// the state of members created before per-app grants.
	OpenGroup = "household-open"
	// AppGroupPrefix names the on-demand group of one app's grants.
	AppGroupPrefix = "household-app-"
	// AtHomeSuffix marks a grant that a device activates in the home network
	// once: "smart-home.at-home" is the app smart-home, which opens on a device,
	// at home and away, after that device was connected at home.
	AtHomeSuffix = ".at-home"
	// AtHomeGroupPrefix names the group that carries this condition beside the
	// app's own group.
	AtHomeGroupPrefix = "household-at-home-"
)

// Grantable lists the app IDs a member can be granted, including independently
// selected add-ons. The IDs equal the application workload refs behind the Pocket
// ID client IDs and the TinyAuth route service refs. Vault and the kombify
// account link are never member-grantable.
var Grantable = []string{
	"ai", "automation", "dev", "documents", "files", "game", "mail",
	"marketplace", "media", "media-audiobooks", "network", "photos", "remote", "smart-home",
}

// IsGrantable reports whether app is a member-grantable app ID.
func IsGrantable(app string) bool { return slices.Contains(Grantable, app) }

// AppGroup is the Pocket ID group holding one app's grants.
func AppGroup(app string) string { return AppGroupPrefix + app }

// AtHomeGroup is the Pocket ID group that holds app's grants back until the
// person's device was connected in the home network.
func AtHomeGroup(app string) string { return AtHomeGroupPrefix + app }

// SplitGrant reads one grant: the app and whether a device activates it at home.
func SplitGrant(grant string) (app string, atHome bool) {
	return strings.CutSuffix(grant, AtHomeSuffix)
}

// GrantGroups are the Pocket ID groups that carry one grant.
func GrantGroups(grant string) []string {
	app, atHome := SplitGrant(grant)
	if atHome {
		return []string{AppGroup(app), AtHomeGroup(app)}
	}
	return []string{AppGroup(app)}
}

// Grants reads the grants back from an account's group names, sorted.
func Grants(groups []string) []string {
	grants := []string{}
	for _, name := range groups {
		if app, ok := strings.CutPrefix(name, AppGroupPrefix); ok {
			if slices.Contains(groups, AtHomeGroup(app)) {
				app += AtHomeSuffix
			}
			grants = append(grants, app)
		}
	}
	slices.Sort(grants)
	return grants
}

// AtHomeApps are the apps of these groups that a device activates at home.
func AtHomeApps(groups []string) []string {
	var apps []string
	for _, name := range groups {
		if app, ok := strings.CutPrefix(name, AtHomeGroupPrefix); ok {
			apps = append(apps, app)
		}
	}
	return apps
}

// IsGrantGroup reports whether a group belongs to the per-app grants.
func IsGrantGroup(name string) bool {
	return strings.HasPrefix(name, AppGroupPrefix) || strings.HasPrefix(name, AtHomeGroupPrefix)
}
