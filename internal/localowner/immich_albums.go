package localowner

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/kombifyio/stackkits/internal/appsetup"
)

// ImmichAlbumRead uses the local owner's existing setup material only for
// this request. Current rechecks the owner link before any data is read.
type ImmichAlbumRead struct {
	Email, Password, PocketIDSubject, Release string
	Limit                                     int
	Current                                   func() bool
}

// ImmichAlbum is the entire projection allowed to leave the node.
type ImmichAlbum struct {
	ID         string `json:"id"`
	AlbumName  string `json:"albumName"`
	AssetCount int    `json:"assetCount"`
}

var errPersonalAlbums = errors.New("personal albums are unavailable for this installation or owner")

// ReadImmichOwnerAlbums accepts the retained read-only Compose transport.
// It never creates an account, issues a key or changes the application setup.
func ReadImmichOwnerAlbums(ctx context.Context, client *http.Client, origin string, request ImmichAlbumRead) (result []ImmichAlbum, err error) {
	endpoint, parseErr := url.Parse(origin)
	if parseErr != nil || endpoint.Scheme != "http" || (endpoint.Hostname() != "127.0.0.1" && endpoint.Hostname() != "::1") ||
		origin != "http://"+endpoint.Host || client == nil || request.Email == "" || request.Password == "" || request.PocketIDSubject == "" ||
		request.Limit < 1 || request.Limit > 100 || request.Current == nil || !request.Current() {
		return nil, errPersonalAlbums
	}
	port, portErr := strconv.ParseUint(endpoint.Port(), 10, 16)
	if portErr != nil || port == 0 {
		return nil, errPersonalAlbums
	}
	bounded := *client
	bounded.Jar = nil
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	var version struct{ Major, Minor, Patch int }
	if appsetup.ImmichRequest(ctx, &bounded, origin, http.MethodGet, "/api/server/version", nil, "", &version) != nil ||
		fmt.Sprintf("v%d.%d.%d", version.Major, version.Minor, version.Patch) != request.Release || !request.Current() {
		return nil, errPersonalAlbums
	}
	var login struct {
		AccessToken string `json:"accessToken"`
		UserID      string `json:"userId"`
		IsAdmin     bool   `json:"isAdmin"`
	}
	if appsetup.ImmichRequest(ctx, &bounded, origin, http.MethodPost, "/api/auth/login", map[string]string{"email": request.Email, "password": request.Password}, "", &login) != nil ||
		strings.TrimSpace(login.AccessToken) == "" {
		return nil, errPersonalAlbums
	}
	defer func() {
		if appsetup.LogoutImmichSession(context.WithoutCancel(ctx), &bounded, origin, login.AccessToken) != nil {
			result, err = nil, errPersonalAlbums
		}
	}()
	if login.UserID == "" || !login.IsAdmin {
		return nil, errPersonalAlbums
	}
	var user struct {
		ID      string `json:"id"`
		IsAdmin bool   `json:"isAdmin"`
		OAuthID string `json:"oauthId"`
	}
	if appsetup.ImmichRequest(ctx, &bounded, origin, http.MethodGet, "/api/users/me", nil, login.AccessToken, &user) != nil ||
		!user.IsAdmin || user.ID != login.UserID || user.OAuthID != request.PocketIDSubject || !request.Current() {
		return nil, errPersonalAlbums
	}
	return readOwnedAlbums(ctx, &bounded, origin, login.AccessToken, user.ID, request.Limit)
}

func readOwnedAlbums(ctx context.Context, client *http.Client, origin, session, owner string, limit int) ([]ImmichAlbum, error) {
	var rows []struct {
		ID         string  `json:"id"`
		AlbumName  *string `json:"albumName"`
		AssetCount *int    `json:"assetCount"`
		Users      []struct {
			Role string `json:"role"`
			User struct {
				ID string `json:"id"`
			} `json:"user"`
		} `json:"albumUsers"`
	}
	if appsetup.ImmichRequest(ctx, client, origin, http.MethodGet, "/api/albums?isOwned=true", nil, session, &rows) != nil || rows == nil {
		return nil, errPersonalAlbums
	}
	albums := make([]ImmichAlbum, 0, min(len(rows), limit))
	for _, row := range rows {
		// Immich v3 lists the owner first. Never return an album merely shared
		// with the signed-in user, even if a server ignores the query filter.
		if len(row.Users) == 0 || row.Users[0].Role != "owner" || row.Users[0].User.ID != owner {
			continue
		}
		id, err := uuid.Parse(row.ID)
		if err != nil || id.String() != row.ID || row.AssetCount == nil || *row.AssetCount < 0 ||
			row.AlbumName == nil || len(*row.AlbumName) > 512 {
			return nil, errPersonalAlbums
		}
		albums = append(albums, ImmichAlbum{ID: row.ID, AlbumName: *row.AlbumName, AssetCount: *row.AssetCount})
		if len(albums) == limit {
			break
		}
	}
	return albums, nil
}
