package identity

import "slices"

// HomeAgentAppRight is what the assistant may do in one application: the kind
// of credential the paired host gets for it and the application's own names of
// what that credential allows.
type HomeAgentAppRight struct {
	Credential  string   `json:"credential"`
	Permissions []string `json:"permissions,omitempty"`
}

// HomeAgentRights are the rights by application ("<use case>/<alternative>").
// The Owner confirms the rights a release declares together with the agent link.
// What a later release adds stays closed until the Owner confirms again.
type HomeAgentRights map[string]HomeAgentAppRight

// homeAgentRightsBefore are the rights of a link confirmed before the
// confirmation named any: exactly what releases up to then gave. It never grows.
var homeAgentRightsBefore = HomeAgentRights{
	"dev/forgejo":          {Credential: "scoped-key", Permissions: []string{"read:issue", "read:notification", "read:organization", "read:repository", "read:user"}},
	"dev/gitea":            {Credential: "scoped-key", Permissions: []string{"read:issue", "read:notification", "read:organization", "read:repository", "read:user"}},
	"files/nextcloud":      {Credential: "app-password"},
	"files/opencloud":      {Credential: "restricted-account", Permissions: []string{"User"}},
	"files/paperless-ngx":  {Credential: "restricted-account", Permissions: []string{"view_correspondent", "view_customfield", "view_document", "view_documenttype", "view_note", "view_storagepath", "view_tag"}},
	"files/papra":          {Credential: "scoped-key", Permissions: []string{"documents:read", "organizations:read", "tags:read"}},
	"marketplace/coolify":  {Credential: "scoped-key", Permissions: []string{"read"}},
	"media/audiobookshelf": {Credential: "restricted-account", Permissions: []string{"accessAllLibraries", "accessAllTags", "accessExplicitContent"}},
	"media/emby":           {Credential: "restricted-account", Permissions: []string{"EnableAllFolders"}},
	"media/jellyfin":       {Credential: "restricted-account", Permissions: []string{"EnableAllFolders"}},
	"media/navidrome":      {Credential: "restricted-account", Permissions: []string{"library.read"}},
	"photos/immich":        {Credential: "scoped-key", Permissions: []string{"user.read", "server.statistics", "adminSession.read", "session.read", "asset.statistics", "album.read"}},
	"photos/immich-lite":   {Credential: "scoped-key", Permissions: []string{"user.read", "server.statistics", "adminSession.read", "session.read", "asset.statistics", "album.read"}},
}

// Within returns the part of declared the Owner confirmed for app, in declared's
// order. confirmed is false when the Owner confirmed nothing for it.
func (r HomeAgentRights) Within(app string, declared HomeAgentAppRight) (permissions []string, confirmed bool) {
	right, ok := r[app]
	if !ok || right.Credential != declared.Credential {
		return nil, false
	}
	for _, permission := range declared.Permissions {
		if slices.Contains(right.Permissions, permission) {
			permissions = append(permissions, permission)
		}
	}
	return permissions, len(permissions) > 0 || len(declared.Permissions) == 0
}

// covers reports whether every declared right is confirmed.
func (r HomeAgentRights) covers(declared HomeAgentRights) bool {
	for app, right := range declared {
		if within, ok := r.Within(app, right); !ok || len(within) != len(right.Permissions) {
			return false
		}
	}
	return true
}

// ConfirmedHomeAgentRights returns what the Owner confirmed for the pinned link.
func ConfirmedHomeAgentRights(root string) (HomeAgentRights, error) {
	state, err := loadHomeAgentLinkState(root)
	if err != nil {
		return nil, err
	}
	return state.confirmedRights(), nil
}
