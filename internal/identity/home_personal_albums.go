package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/guardenrollment"
)

// PhotoAlbumRequest is passed on a private pipe by kombify-connect after its
// relay re-check. No URL, login material, file name or key comes from the caller.
type PhotoAlbumRequest struct {
	Receipt    string `json:"receipt"`
	RequestID  string `json:"requestId"`
	OwnerID    string `json:"ownerId"`
	TenantID   string `json:"tenantId"`
	ServerID   string `json:"serverId"`
	Revision   int64  `json:"revision"`
	InstanceID string `json:"connectorInstanceId"`
	Limit      int    `json:"limit,omitempty"`
}

type albumClaims struct {
	Issuer     string `json:"iss"`
	Audience   string `json:"aud"`
	Owner      string `json:"sub"`
	Tenant     string `json:"tid"`
	Generation int64  `json:"gen"`
	Lease      string `json:"lid"`
	Server     string `json:"srv"`
	Revision   int64  `json:"rev"`
	Instance   string `json:"instance"`
	Apply      string `json:"apply"`
	RequestID  string `json:"jti"`
	Digest     string `json:"request"`
	Issued     int64  `json:"iat"`
	Expires    int64  `json:"exp"`
}

// PhotoAlbumRead identifies the local account and Apply receipt the workload
// must match. It only survives for the duration of this one command.
type PhotoAlbumRead struct {
	Account                     string
	ApplyResultHash             string
	Limit                       int
	ExpiresAt                   time.Time
	serverID, tenantID, linkRef string
}

var albumApplyHash = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// ConsumePhotoAlbumRequest checks the owner and the pinned node signature.
// A new process handles each read, so consumption must survive a process exit.
func ConsumePhotoAlbumRequest(root string, request PhotoAlbumRequest, now time.Time) (PhotoAlbumRead, error) {
	link, body, kid, err := verifyPinnedHomeSignature(root, request.Receipt, "kombify-photos-albums+jwt")
	if err != nil || kid != link.Key.Kid || request.Limit < 0 || request.Limit > 100 ||
		request.Revision < 1 || !homeAgentJTI.MatchString(request.RequestID) || !homeAgentClaimRef.MatchString(request.InstanceID) {
		return PhotoAlbumRead{}, ErrHomeAgentEnvelopeRefused
	}
	digest, err := request.digest()
	if err != nil {
		return PhotoAlbumRead{}, ErrHomeAgentEnvelopeRefused
	}
	var c albumClaims
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF || !c.admits(link, request, digest, now) ||
		c.Lease == "owner-direct" || c.Lease == "member-direct" {
		return PhotoAlbumRead{}, ErrHomeAgentEnvelopeRefused
	}
	read := photoRead(link, c)
	if read.Limit = request.Limit; read.Limit == 0 {
		read.Limit = 25
	}
	if !read.Current(root, now) || !spendAlbumRead(root, c.RequestID, now) {
		return PhotoAlbumRead{}, ErrHomeAgentEnvelopeRefused
	}
	return read, nil
}

// admits reports whether the signed claims name the pinned link, exactly this
// request and the present half minute. The caller decides which lease it takes.
func (c albumClaims) admits(link HomeAgentLink, request PhotoAlbumRequest, digest string, now time.Time) bool {
	return c.Issuer == HomeAgentEnvelopeIssuer && c.Audience == link.Key.Aud && c.Generation == link.Key.BindingGeneration &&
		c.Owner == link.OwnerSubject && c.Owner == request.OwnerID && c.Tenant == link.TenantID && c.Tenant == request.TenantID &&
		c.Server == link.ServerID && c.Server == request.ServerID && c.Revision == request.Revision && c.Instance == request.InstanceID &&
		homeAgentClaimRef.MatchString(c.Lease) && albumApplyHash.MatchString(c.Apply) && c.RequestID == request.RequestID && c.Digest == digest &&
		c.Issued <= now.Unix() && c.Issued >= now.Unix()-30 && c.Expires > now.Unix() && c.Expires <= c.Issued+30
}

func photoRead(link HomeAgentLink, c albumClaims) PhotoAlbumRead {
	return PhotoAlbumRead{Account: link.Subjects[0].Account, ApplyResultHash: c.Apply, ExpiresAt: time.Unix(c.Expires, 0),
		serverID: link.ServerID, tenantID: link.TenantID, linkRef: homeAgentLinkRef(link)}
}

// Current also checks this machine's enrollment. A restored workspace can
// contain the same link and Apply bytes on a different server.
func (read PhotoAlbumRead) Current(root string, now time.Time) bool {
	if !now.Before(read.ExpiresAt) {
		return false
	}
	enrollment, err := guardenrollment.Read()
	if err != nil || enrollment.ServerID != read.serverID {
		return false
	}
	link, err := LoadHomeAgentLink(root)
	return err == nil && link.ServerID == read.serverID && link.TenantID == read.tenantID && homeAgentLinkRef(link) == read.linkRef
}

// Match homelabAppRequestDigest exactly. The instance id is an ASCII
// reference and the sole optional parameter is an integer.
func (r PhotoAlbumRequest) digest() (string, error) {
	params := map[string]int{}
	if r.Limit > 0 {
		params["limit"] = r.Limit
	}
	return photosRequestDigest("photos.albums.list", r.InstanceID, params)
}

const albumReadDir = ".stackkit/custody/home-verifier/album-reads"

func albumReadPath(id string) string {
	hash := sha256.Sum256([]byte(id))
	return albumReadDir + "/" + hex.EncodeToString(hash[:])
}

// Store only a digest of the random request ID. A new receipt with the
// same ID cannot repeat the read, even across command restarts.
func spendAlbumRead(root, id string, now time.Time) bool {
	if writeHomePrivate(root, albumReadPath(id), nil, true) != nil {
		return false
	}
	pruneAlbumReads(root, now.Add(-5*time.Minute))
	return true
}

func pruneAlbumReads(root string, before time.Time) {
	fs, err := confinedfs.Open(root)
	if err != nil {
		return
	}
	defer func() { _ = fs.Close() }()
	tx, err := fs.BeginTransaction()
	if err != nil {
		return
	}
	defer func() { _ = tx.Close() }()
	entries, err := tx.Walk(albumReadDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.Info.Mode().IsRegular() || !entry.Info.ModTime().Before(before) || path.Dir(entry.Path) != albumReadDir {
			continue
		}
		if digest, err := hex.DecodeString(path.Base(entry.Path)); err == nil && len(digest) == sha256.Size {
			_ = tx.RemoveRegularFile(entry.Path, entry.Info)
		}
	}
}
