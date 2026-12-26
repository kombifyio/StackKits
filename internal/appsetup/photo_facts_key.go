package appsetup

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/kombifyio/stackkits/internal/localevidence"
)

// PhotoFactsKeyName names the host connector's key inside Immich, where the
// owner sees it.
const PhotoFactsKeyName = "stackkits-kombify-connect"

// photoFactsKeyRef is the encrypted local custody slot of that key.
const photoFactsKeyRef = "secret://workloads/" + "photos-kombify-connect/immich-api-key" // #nosec G101 -- A custody reference, not a credential.

// photoFactsPermissions is what the first steps of Photos are read with: who
// uses this library, how many photos each person has, which phones talk to it
// and how many albums are shared. The key opens no photo and changes nothing.
func photoFactsPermissions() []string {
	return []string{"user.read", "server.statistics", "adminSession.read", "session.read", "asset.statistics", "album.read"}
}

// EnsurePhotoFactsKey returns the connector's Immich key. The key is issued on
// first use and again when it can no longer be used, for example after a
// restore. An Immich that does not answer never costs the existing key.
func EnsurePhotoFactsKey(ctx context.Context, client *http.Client, origin, email, password, workspace string) ([]byte, error) {
	key, err := localevidence.ResolveEncryptedLocalIssuedSecret(workspace, photoFactsKeyRef)
	if err == nil {
		known, checkErr := immichKnowsKey(ctx, client, origin, string(key))
		if checkErr == nil && known {
			return key, nil
		}
		clear(key)
		if checkErr != nil {
			return nil, checkErr
		}
	}
	// Absent, unknown to Immich or no longer readable with this owner's key: a
	// new one replaces it.
	issued, issueErr := IssueImmichAddOnAPIKey(ctx, client, origin, email, password, PhotoFactsKeyName, photoFactsPermissions())
	if issueErr != nil {
		return nil, issueErr
	}
	key = []byte(issued.Secret)
	if err := localevidence.StoreEncryptedLocalIssuedSecret(workspace, photoFactsKeyRef, key); err != nil {
		clear(key)
		return nil, fmt.Errorf("custody the photo facts key: %w", err)
	}
	return key, nil
}

// immichKnowsKey asks for the household's counts, which only an
// administrator's key with these permissions gets.
func immichKnowsKey(ctx context.Context, client *http.Client, origin, key string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/server/statistics", nil)
	if err != nil {
		return false, err
	}
	request.Header.Set("x-api-key", key)
	response, err := client.Do(request)
	if err != nil {
		return false, err
	}
	_ = response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return false, nil
	}
	return false, fmt.Errorf("Immich answered %d to the photo facts key", response.StatusCode)
}
