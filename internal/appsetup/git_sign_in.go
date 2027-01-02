package appsetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GitSignInSourceName is the sign-in source that Gitea and Forgejo carry for the
// Pocket ID of this homelab. It is also part of the callback address and the
// word on the button.
const GitSignInSourceName = "Homelab"

// GitSignInSource is what that source holds, and whose account is joined to it.
type GitSignInSource struct {
	Issuer   string
	ClientID string
	Secret   []byte
	Subject  string
}

// Digest names this exact source. The application's data keeps it, so an
// unchanged sign-in is left alone.
func (s GitSignInSource) Digest() string {
	sum := sha256.Sum256(bytes.Join([][]byte{[]byte(s.Issuer), []byte(s.ClientID), s.Secret, []byte(s.Subject)}, []byte{0}))
	return hex.EncodeToString(sum[:])
}

// ParseGitSignInSource reads "kept" or "set" and finds the source in the table
// of `admin auth list` behind it.
func ParseGitSignInSource(output []byte) (id int64, kept bool, err error) {
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		if len(fields) == 1 && fields[0] == "kept" {
			kept = true
		}
		if len(fields) < 2 || fields[1] != GitSignInSourceName {
			continue
		}
		if number, parseErr := strconv.ParseInt(fields[0], 10, 64); parseErr == nil && number > 0 {
			id = number
		}
	}
	if id == 0 {
		return 0, false, errors.New("the application lists no sign-in of this homelab")
	}
	return id, kept, nil
}

// GitOwnerSignInRequest joins the sign-in of the homelab's owner to the one
// administrator account StackKits created. No other account is created or
// joined, and the account keeps its password for Git and for its tokens.
type GitOwnerSignInRequest struct {
	Password []byte
	SourceID int64
	// Subject is the owner's account at Pocket ID.
	Subject string
}

// LinkGitOwnerSignIn joins the account and reads it back.
func LinkGitOwnerSignIn(ctx context.Context, client *http.Client, baseURL string, request GitOwnerSignInRequest) error {
	if client == nil || request.SourceID <= 0 || strings.TrimSpace(request.Subject) == "" || len(request.Password) == 0 {
		return errors.New("the Git sign-in needs its source, the owner's account and the installed custody")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := waitForGit(ctx, client, baseURL); err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"source_id": request.SourceID, "login_name": request.Subject})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, strings.TrimRight(baseURL, "/")+"/api/v1/admin/users/owner", bytes.NewReader(body))
	if err != nil {
		return errors.New("cannot construct the Git sign-in request")
	}
	req.SetBasicAuth("owner", string(request.Password))
	req.Header.Set("Content-Type", "application/json")
	session := &http.Client{Transport: client.Transport, Timeout: client.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := session.Do(req)
	if err != nil {
		return errors.New("the Git application did not answer the sign-in request")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the Git application refused to join the owner's sign-in (HTTP %d)", resp.StatusCode)
	}
	var joined struct {
		Username  string `json:"login"`
		LoginName string `json:"login_name"`
		SourceID  int64  `json:"source_id"`
		Admin     bool   `json:"is_admin"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&joined); err != nil {
		return errors.New("the Git application's answer about the owner's sign-in is invalid")
	}
	if joined.Username != "owner" || joined.LoginName != request.Subject || joined.SourceID != request.SourceID || !joined.Admin {
		return errors.New("the Git application did not join the owner's sign-in")
	}
	return nil
}

// waitForGit waits until the restarted application answers again.
func waitForGit(ctx context.Context, client *http.Client, baseURL string) error {
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/healthz", nil)
		if err != nil {
			return errors.New("cannot construct the Git health request")
		}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("the Git application did not answer after its restart")
		case <-time.After(time.Second):
		}
	}
}
