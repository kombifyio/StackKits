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
	"regexp"
	"slices"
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
	// photoImportConfirmedPath says when the owner confirmed which keys as gone. It
	// goes along in the home's record.
	photoImportConfirmedPath = homeVerifierDir + "/photo-import-confirmed.jsonl"
	photoImportConfirmedMax  = 50

	photoImportSchema = "stackkit.photo-import/v1"
	photoImportStart  = "photos.import.start"
	photoImportResume = "photos.import.resume"
	photoImportClear  = "photos.import.clear"
)

// PhotoImportRequest is the owner's own start or resume of a photo import, or
// their word that a stuck key is gone, passed on a private pipe by
// kombify-connect. The receipt signs exactly these values.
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
	// NoteRef names the PhotoImportStuck the owner has seen and confirms.
	NoteRef string `json:"noteRef,omitempty"`
}

// PhotoImportStuck is what this home cannot settle on its own: keys only the
// owner can still look for in Immich.
type PhotoImportStuck struct {
	// Ref stands for exactly these keys. The owner's confirmation names it.
	Ref string `json:"ref"`
	// Names are the names of the keys in Immich. With Damaged there is only the
	// beginning they all share, because the note names none any more.
	Names   []string `json:"names"`
	Damaged bool     `json:"damaged,omitempty"`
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
	// counts as settled. Damage is the digest of exactly this file.
	Damaged bool   `json:"-"`
	Damage  string `json:"-"`
}

// PhotoImportAsk is the owner's signed request, checked but not spent.
type PhotoImportAsk struct {
	PhotoAlbumRead
	// RequestID is the number of this request, Resumes that of the import it goes
	// on with. A start resumes nothing. Clears names the stuck keys the owner
	// confirms as gone; such a request starts and resumes nothing.
	RequestID, Resumes, Clears string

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
	return PhotoImportAsk{PhotoAlbumRead: photoRead(link, c), RequestID: c.RequestID, Resumes: request.ImportID, Clears: request.NoteRef,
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
	if (r.Operation == photoImportClear) != (r.NoteRef != "") {
		return "", ErrHomeAgentEnvelopeRefused
	}
	switch {
	case r.Operation == photoImportClear && photoImportStuckRef.MatchString(r.NoteRef) && r.FileIDs == "" && r.AccessRef == "" && r.TotalBytes == 0 && r.ImportID == "":
		params["noteRef"] = r.NoteRef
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

var photoImportStuckRef = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Stuck returns what only the owner can still settle: a note nobody can read, or
// open keys of a database that is gone or that stayed open for more than a day.
func (p PhotoImport) Stuck(now time.Time) (PhotoImportStuck, bool) {
	stuck := PhotoImportStuck{Damaged: p.Damaged}
	if p.Damaged {
		stuck.Names = []string{appsetup.PhotoImportKeyName}
	}
	for _, key := range p.Keys.Open {
		if key.Stuck(now) {
			stuck.Names = append(stuck.Names, appsetup.PhotoImportKeyName+key.Mark)
		}
	}
	if len(stuck.Names) == 0 {
		return PhotoImportStuck{}, false
	}
	raw, err := json.Marshal([]any{"stackkit.photo-import-stuck/v1", p.RequestID, stuck.Names, stuck.Damaged, p.Damage})
	hash := sha256.Sum256(raw)
	stuck.Ref = hex.EncodeToString(hash[:])
	return stuck, err == nil
}

// Confirm strikes off the keys the owner confirmed as gone, after writing down
// when and which. Nothing in Immich is touched, and an import that goes on keeps
// its key. The caller holds the import's lock.
func (p PhotoImport) Confirm(root string, stuck PhotoImportStuck, request string, now time.Time) error {
	if err := recordPhotoImportConfirmed(root, stuck, request, now); err != nil {
		return err
	}
	if p.Damaged {
		return DropPhotoImport(root)
	}
	p.Keys.Open = slices.DeleteFunc(slices.Clone(p.Keys.Open), func(key appsetup.PhotoImportKey) bool {
		return slices.Contains(stuck.Names, appsetup.PhotoImportKeyName+key.Mark)
	})
	if len(p.Keys.Open) == 0 && p.Keys.Current.Mark == "" && !p.Current(root, now) {
		return DropPhotoImport(root)
	}
	return SavePhotoImport(root, p)
}

// recordPhotoImportConfirmed keeps the last confirmations, the newest one last.
func recordPhotoImportConfirmed(root string, stuck PhotoImportStuck, request string, now time.Time) error {
	line, err := json.Marshal(struct {
		Time    time.Time `json:"time"`
		By      string    `json:"by"`
		Request string    `json:"requestId"`
		Keys    []string  `json:"keys"`
		Damaged bool      `json:"damagedNote,omitempty"`
	}{now.UTC().Truncate(time.Second), "owner", request, stuck.Names, stuck.Damaged})
	if err != nil {
		return err
	}
	earlier, err := readHomePrivate(root, photoImportConfirmedPath, 1<<20)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	lines := append(bytes.SplitAfter(earlier, []byte("\n")), line, []byte("\n"))
	return replaceHomeServed(root, photoImportConfirmedPath, bytes.Join(lines[max(0, len(lines)-photoImportConfirmedMax):], nil))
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
		damage, err := photoImportDamage(root)
		return PhotoImport{Schema: photoImportSchema, Ended: true, Damaged: true, Damage: damage}, true, err
	}
	return note, true, nil
}

// photoImportDamage is the digest of the note's file as it lies there, whatever
// it holds and however long it is.
func photoImportDamage(root string) (string, error) {
	workspace, err := confinedfs.Open(root)
	if err != nil {
		return "", err
	}
	defer func() { _ = workspace.Close() }()
	view, err := workspace.View(".")
	if err != nil {
		return "", err
	}
	file, err := view.Open(photoImportPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", ErrHomeAccessDenied
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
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
// first brings into the note what EndPhotoImports or ForgetPhotoImports said, and
// a time for an open key that has none to believe.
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
	if err != nil {
		return note, noted, err
	}
	if !ended {
		if noted && note.Keys.Date(time.Now()) {
			err = SavePhotoImport(root, note)
		}
		return note, noted, err
	}
	note.Keys.Date(time.Now())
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
