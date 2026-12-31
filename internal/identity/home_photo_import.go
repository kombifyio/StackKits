package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/guardenrollment"
)

// PhotoImportAllowance is how long one start of the owner lets the paired host
// go on with an import, also after a restart. Then the owner starts again.
const PhotoImportAllowance = 7 * 24 * time.Hour

const (
	homeVerifierDir = ".stackkit/custody/home-verifier"
	photoImportPath = homeVerifierDir + "/photo-import.json"
	// The two marks say what must become of the note, without its lock: the
	// import is over, or its keys went with the data of Photos.
	photoImportEndedPath = homeVerifierDir + "/photo-import-ended"
	photoImportGonePath  = homeVerifierDir + "/photo-import-gone"

	photoImportSchema = "stackkit.photo-import/v1"
	photoImportStart  = "photos.import.start"
	photoImportResume = "photos.import.resume"
)

// PhotoImportRequest is the owner's own start or resume of a photo import, passed
// on a private pipe by kombify-connect. The receipt signs exactly these values.
type PhotoImportRequest struct {
	Receipt    string `json:"receipt"`
	RequestID  string `json:"requestId"`
	OwnerID    string `json:"ownerId"`
	TenantID   string `json:"tenantId"`
	ServerID   string `json:"serverId"`
	Revision   int64  `json:"revision"`
	InstanceID string `json:"connectorInstanceId"`
	Operation  string `json:"operation"`
	FileIDs    string `json:"fileIds,omitempty"`
	AccessRef  string `json:"accessRef,omitempty"`
	TotalBytes int64  `json:"totalBytes,omitempty"`
	// ImportID names the import a resume goes on with.
	ImportID string `json:"importId,omitempty"`
}

// PhotoImport is this node's note of the one import its owner allowed. The
// request number of the owner's start names it: the Gateway chose and signed
// it, so the paired host can neither name another import nor prolong this one.
// It holds no secret. What it says about the key is written before the key is
// asked for and goes only after Immich confirmed that this one is gone, so an
// ended import stays noted while one is open.
type PhotoImport struct {
	Schema    string `json:"schema"`
	RequestID string `json:"requestId"`
	// Receipt is the number of the newest start or resume that took effect. The
	// same one asked again gets the same answer.
	Receipt  string `json:"receipt"`
	ServerID string `json:"serverId"`
	Account  string `json:"account"`
	LinkRef  string `json:"linkRef"`
	// AllowedUntil comes from the owner's start. Nothing moves it.
	AllowedUntil time.Time `json:"allowedUntil"`
	// Paused refuses a key until the owner resumes this import.
	Paused bool `json:"paused,omitempty"`
	// Ended refuses the import for good while its key still has to go.
	Ended bool `json:"ended,omitempty"`
	// Keys names the import's key and every key that still has to go, also of
	// earlier imports. Its installation is the Photos the import runs into.
	Keys appsetup.PhotoImportKeys `json:"keys"`
	// Damaged is a note nobody can read any more. It names no key, so it never
	// counts as settled.
	Damaged bool `json:"-"`
}

// PhotoImportAsk is the owner's signed start or resume, checked but not spent.
type PhotoImportAsk struct {
	PhotoAlbumRead
	// RequestID is the number of this request, Resumes that of the import it goes
	// on with. A start resumes nothing.
	RequestID, Resumes string

	issued  time.Time
	linkKey string
}

// VerifyPhotoImportRequest checks who signed the request and that it is exactly
// this one. Whether it still counts now is for Current to say: an answer that
// got lost can be asked for again after the receipt's half minute.
func VerifyPhotoImportRequest(root string, request PhotoImportRequest) (PhotoImportAsk, error) {
	link, body, kid, err := verifyPinnedHomeSignature(root, request.Receipt, "kombify-photos-import+jwt")
	if err != nil || kid != link.Key.Kid || request.Revision < 1 || !homeAgentJTI.MatchString(request.RequestID) ||
		!homeAgentClaimRef.MatchString(request.InstanceID) {
		return PhotoImportAsk{}, ErrHomeAgentEnvelopeRefused
	}
	digest, err := request.digest()
	if err != nil {
		return PhotoImportAsk{}, err
	}
	var c albumClaims
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF ||
		!c.admits(link, PhotoAlbumRequest{RequestID: request.RequestID, OwnerID: request.OwnerID, TenantID: request.TenantID,
			ServerID: request.ServerID, Revision: request.Revision, InstanceID: request.InstanceID}, digest, time.Unix(c.Issued, 0)) ||
		// Only the owner's own act, never a standing permission of an agent or a member.
		c.Lease != "owner-direct" {
		return PhotoImportAsk{}, ErrHomeAgentEnvelopeRefused
	}
	return PhotoImportAsk{PhotoAlbumRead: photoRead(link, c), RequestID: c.RequestID, Resumes: request.ImportID,
		issued: time.Unix(c.Issued, 0), linkKey: homeAgentLinkKeyRef(link)}, nil
}

// Current reports whether the request may still take effect.
func (a PhotoImportAsk) Current(root string, now time.Time) bool {
	return !now.Before(a.issued) && a.PhotoAlbumRead.Current(root, now)
}

// Spend uses the receipt up. It never takes effect twice.
func (a PhotoImportAsk) Spend(root string, now time.Time) bool {
	return a.Current(root, now) && spendAlbumRead(root, a.RequestID, now)
}

// Outcome is what became of this request when it took effect, noted with Settle.
// Empty means that a break came in between.
func (a PhotoImportAsk) Outcome(root string) (outcome string, spent bool, err error) {
	raw, err := readHomePrivate(root, albumReadPath(a.RequestID), 256)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return string(raw), true, err
}

// Settle notes what became of the spent request, for whoever asks again.
func (a PhotoImportAsk) Settle(root, outcome string) error {
	return replaceHomeServed(root, albumReadPath(a.RequestID), []byte(outcome))
}

// Start is the note of a new import. Its end is fixed here for good.
func (a PhotoImportAsk) Start(now time.Time) PhotoImport {
	return PhotoImport{Schema: photoImportSchema, RequestID: a.RequestID, Receipt: a.RequestID, ServerID: a.serverID, Account: a.Account,
		LinkRef: a.linkKey, AllowedUntil: now.Add(PhotoImportAllowance).UTC().Truncate(time.Second)}
}

// digest matches homelabAppRequestDigest of the Gateway: the exact operation,
// instance and parameters of the owner's request.
func (r PhotoImportRequest) digest() (string, error) {
	params := map[string]any{}
	if r.AccessRef != "" {
		params["accessRef"] = r.AccessRef
	}
	switch {
	case r.Operation == photoImportStart && r.ImportID == "" && r.FileIDs != "" && r.AccessRef != "" && r.TotalBytes >= 0:
		params["fileIds"] = r.FileIDs
		if r.TotalBytes > 0 {
			params["totalBytes"] = r.TotalBytes
		}
	case r.Operation == photoImportResume && homeAgentJTI.MatchString(r.ImportID) && r.FileIDs == "" && r.TotalBytes == 0:
		params["importId"] = r.ImportID
	default:
		return "", ErrHomeAgentEnvelopeRefused
	}
	return photosRequestDigest(r.Operation, r.InstanceID, params)
}

// Allowed reports whether the import may have a key now.
func (p PhotoImport) Allowed(root string, now time.Time) bool {
	return !p.Paused && p.Current(root, now)
}

// Current reports whether the import is not over: the owner's start is younger
// than its allowance, nothing ended it, and this machine still holds the link of
// that start. A restored workspace on another server is refused.
func (p PhotoImport) Current(root string, now time.Time) bool {
	for _, path := range []string{photoImportEndedPath, photoImportGonePath} {
		if over, err := marked(root, path); over || err != nil {
			return false
		}
	}
	if p.Ended || !now.Before(p.AllowedUntil) || p.AllowedUntil.After(now.Add(PhotoImportAllowance+time.Minute)) {
		return false
	}
	enrollment, err := guardenrollment.Read()
	if err != nil || enrollment.ServerID != p.ServerID {
		return false
	}
	link, err := LoadHomeAgentLink(root)
	return err == nil && homeAgentLinkKeyRef(link) == p.LinkRef && link.Subjects[0].Account == p.Account
}

// LoadPhotoImport returns the note, or false when no import is noted. A note
// that cannot be understood counts as an ended one: its key still has to go.
func LoadPhotoImport(root string) (PhotoImport, bool, error) {
	raw, err := readHomePrivate(root, photoImportPath, 16<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return PhotoImport{}, false, nil
	}
	if err != nil && !errors.Is(err, errHomePrivateTooLarge) {
		return PhotoImport{}, false, err
	}
	var note PhotoImport
	if err != nil || json.Unmarshal(raw, &note) != nil || note.Schema != photoImportSchema || !homeAgentJTI.MatchString(note.RequestID) {
		return PhotoImport{Schema: photoImportSchema, Ended: true, Damaged: true}, true, nil
	}
	return note, true, nil
}

// SavePhotoImport keeps the note. Through sudo an existing one keeps its owner.
func SavePhotoImport(root string, note PhotoImport) error {
	raw, err := json.Marshal(note)
	if err != nil {
		return err
	}
	return replaceHomeServed(root, photoImportPath, raw)
}

// EndPhotoImports ends whatever import is noted, for good and without its lock:
// whoever holds that may take longer than Photos still runs. A node that never
// had a link has no import.
func EndPhotoImports(root string) error { return markPhotoImports(root, photoImportEndedPath) }

// ForgetPhotoImports says that Photos went with its data, and every key with it.
func ForgetPhotoImports(root string) error { return markPhotoImports(root, photoImportGonePath) }

func markPhotoImports(root, path string) error {
	if there, err := marked(root, path); there || err != nil {
		return err
	}
	if custody, err := lookPrivate(root, homeVerifierDir); custody == nil || err != nil {
		return err
	}
	return writeHomePrivate(root, path, nil, false)
}

// marked reports whether the mark is there. A failed look says neither.
func marked(root, path string) (bool, error) {
	info, err := lookPrivate(root, path)
	if err != nil || info == nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, ErrHomeAccessDenied
	}
	return true, nil
}

// lookPrivate returns nothing when the path is not there.
func lookPrivate(root, path string) (os.FileInfo, error) {
	workspace, err := confinedfs.Open(root)
	if err == nil {
		defer func() { _ = workspace.Close() }()
		var view confinedfs.View
		if view, err = workspace.View("."); err == nil {
			var info os.FileInfo
			if info, err = view.Lstat(path); err == nil {
				return info, nil
			}
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return nil, err
}

// TakePhotoImport is LoadPhotoImport for whoever holds the import's lock. It
// first brings into the note what EndPhotoImports or ForgetPhotoImports said.
// When it cannot tell whether they did, it changes nothing.
func TakePhotoImport(root string) (PhotoImport, bool, error) {
	gone, err := marked(root, photoImportGonePath)
	if err != nil {
		return PhotoImport{}, false, err
	}
	if gone {
		return PhotoImport{}, false, ClearPhotoImport(root)
	}
	ended, err := marked(root, photoImportEndedPath)
	if err != nil {
		return PhotoImport{}, false, err
	}
	note, noted, err := LoadPhotoImport(root)
	if err != nil || !ended {
		return note, noted, err
	}
	if note.Ended = true; noted && !note.Damaged {
		if err := SavePhotoImport(root, note); err != nil {
			return note, noted, err
		}
	}
	return note, noted, dropHomePrivate(root, photoImportEndedPath)
}

// ClearPhotoImport removes the note and the marks, once Photos went with its data.
// The mark that says so goes last.
func ClearPhotoImport(root string) error {
	for _, path := range []string{photoImportPath, photoImportEndedPath, photoImportGonePath} {
		if err := dropHomePrivate(root, path); err != nil {
			return err
		}
	}
	return nil
}

// DropPhotoImport removes the note after Immich confirmed that the key is gone.
func DropPhotoImport(root string) error { return dropHomePrivate(root, photoImportPath) }

func dropHomePrivate(root, path string) error {
	err := os.Remove(filepath.Join(root, filepath.FromSlash(path)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func photosRequestDigest(operation, instance string, params any) (string, error) {
	body, err := json.Marshal(struct {
		App       string `json:"a"`
		Operation string `json:"o"`
		Instance  string `json:"i"`
		Params    any    `json:"p"`
	}{"photos", operation, instance, params})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(body)
	return hex.EncodeToString(hash[:]), nil
}
