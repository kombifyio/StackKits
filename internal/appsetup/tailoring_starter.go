package appsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/startercontent"
)

// starterLibrary is a photo library or a file store that starter content goes
// into. fill continues an interrupted run and adds nothing twice.
type starterLibrary interface {
	empty(ctx context.Context) (bool, error)
	fill(ctx context.Context) error
	filled(ctx context.Context) (bool, error)
}

// StarterContent is the household's folder for an empty file store, or with
// photos its album for an empty photo library, in the language of the homelab.
func (f TailoringFacts) StarterContent(photos bool) (startercontent.Collection, error) {
	language, country := "", ""
	if candidates := f.candidates(engine.HouseholdFactLanguage); len(candidates) > 0 {
		language = candidates[0]
	}
	if candidates := f.candidates(engine.HouseholdFactCountry); len(candidates) > 0 {
		country = candidates[0]
	}
	if photos {
		return startercontent.Photos(f.Identity, language)
	}
	return startercontent.Files(f.Identity, language, country)
}

// planStarter offers the starter content to an empty library, once. A library
// that already holds something is the household's own and stays without it.
func (t *Tailoring) planStarter(ctx context.Context) error {
	receipt := engine.PersonalizedSetting{ID: engine.StarterSettingID, Fact: engine.HouseholdFactIdentity}
	// Drawing takes a moment, so a library that has its content is not asked
	// for it again.
	entry, photos := t.record.Entries[engine.StarterSettingID], t.request.Declaration.Starter == engine.StarterImmichPhotos
	receipt.Title, receipt.Value = "Logo, wallpapers and letter template", "a folder with the look of this homelab"
	if photos {
		receipt.Title, receipt.Value = "Example photos", "an album with example photos and the look of this homelab"
	}
	if entry.Set != "" || entry.Released {
		receipt.State = engine.PersonalizedCurrent
		if entry.Released {
			receipt.State = engine.PersonalizedKept
		}
		t.settings = append(t.settings, receipt)
		return nil
	}
	content, err := t.request.Facts.StarterContent(photos)
	if err != nil {
		return err
	}
	var library starterLibrary = &cloudreveStarter{session: t.session, content: content}
	if photos {
		library = &immichStarter{session: t.session, content: content}
	}
	empty, err := library.empty(ctx)
	if err != nil {
		return err
	}
	switch {
	case len(content.Files) == 0:
		receipt.State = engine.PersonalizedNoSource
	case !empty && entry.Intent == "":
		receipt.State = engine.PersonalizedKept
		t.release(engine.StarterSettingID)
	default:
		receipt.State = engine.PersonalizedPlanned
		t.changes = append(t.changes, tailoringChange{
			key: engine.StarterSettingID, digest: t.digest(engine.StarterSettingID, startercontent.Version), receipt: len(t.settings), starter: library,
		})
	}
	t.settings = append(t.settings, receipt)
	return nil
}

// immichStarter puts the photos into an album of the owner's library. Immich
// recognizes a photo it already has by its content.
type immichStarter struct {
	session *tailoringSession
	content startercontent.Collection
}

type immichAlbum struct {
	ID         string `json:"id"`
	AlbumName  string `json:"albumName"`
	AssetCount int    `json:"assetCount"`
}

func (l *immichStarter) empty(ctx context.Context) (bool, error) {
	var statistics struct {
		Total *int `json:"total"`
	}
	if err := l.session.call(ctx, http.MethodGet, "/api/assets/statistics", nil, nil, &statistics); err != nil {
		return false, err
	}
	if statistics.Total == nil {
		return false, errors.New("the photo library does not say how much it holds")
	}
	return *statistics.Total == 0, nil
}

func (l *immichStarter) album(ctx context.Context) (immichAlbum, error) {
	var albums []immichAlbum
	if err := l.session.call(ctx, http.MethodGet, "/api/albums", nil, nil, &albums); err != nil {
		return immichAlbum{}, err
	}
	if index := slices.IndexFunc(albums, func(album immichAlbum) bool { return album.AlbumName == l.content.Name }); index >= 0 {
		return albums[index], nil
	}
	return immichAlbum{}, nil
}

func (l *immichStarter) fill(ctx context.Context) error {
	// The first photo is the newest one, so that the pictures come last.
	now, ids := time.Now().UTC(), make([]string, 0, len(l.content.Files))
	for index, file := range l.content.Files {
		id, err := l.upload(ctx, file, now.Add(-time.Duration(index)*time.Minute))
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	album, err := l.album(ctx)
	if err != nil {
		return err
	}
	if album.ID == "" {
		return l.session.call(ctx, http.MethodPost, "/api/albums", nil, map[string]any{
			"albumName": l.content.Name, "description": l.content.Note, "assetIds": ids,
		}, nil)
	}
	return l.session.call(ctx, http.MethodPut, "/api/albums/"+url.PathEscape(album.ID)+"/assets", nil, map[string]any{"ids": ids}, nil)
}

func (l *immichStarter) upload(ctx context.Context, file startercontent.File, taken time.Time) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	stamp := taken.Format("2006-01-02T15:04:05.000Z")
	for _, field := range [][2]string{{"fileCreatedAt", stamp}, {"fileModifiedAt", stamp}, {"filename", file.Name}} {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return "", err
		}
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", multipart.FileContentDisposition("assetData", file.Name))
	header.Set("Content-Type", file.MediaType)
	part, err := form.CreatePart(header)
	if err != nil {
		return "", err
	}
	_, _ = part.Write(file.Content)
	if err := form.Close(); err != nil {
		return "", err
	}
	answer, err := l.session.send(ctx, http.MethodPost, "/api/assets", nil, form.FormDataContentType(), body.Bytes())
	if err != nil {
		return "", err
	}
	var asset struct {
		ID string `json:"id"`
	}
	if tailoringDecode(answer, &asset) != nil || asset.ID == "" {
		return "", errors.New("the photo library did not name an uploaded photo")
	}
	return asset.ID, nil
}

func (l *immichStarter) filled(ctx context.Context) (bool, error) {
	album, err := l.album(ctx)
	return album.AssetCount >= len(l.content.Files), err
}

// cloudreveStarter puts the files into a folder of the owner's own files.
type cloudreveStarter struct {
	session *tailoringSession
	content startercontent.Collection
}

const cloudreveOwnFiles = "cloudreve://my"

type cloudreveListing struct {
	Files []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"files"`
	StoragePolicy struct {
		ID string `json:"id"`
	} `json:"storage_policy"`
}

// missing are the files the folder does not have yet.
func (l cloudreveListing) missing(files []startercontent.File) []startercontent.File {
	return slices.DeleteFunc(slices.Clone(files), func(file startercontent.File) bool {
		return slices.ContainsFunc(l.Files, func(found struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		}) bool {
			return found.Name == file.Name && found.Size == int64(len(file.Content))
		})
	})
}

func (l *cloudreveStarter) list(ctx context.Context, uri string) (cloudreveListing, error) {
	var listing cloudreveListing
	err := l.session.call(ctx, http.MethodGet, "/api/v4/file", map[string]string{"uri": uri, "page": "0", "page_size": "50"}, nil, &listing)
	return listing, err
}

func (l *cloudreveStarter) folder() string {
	return cloudreveOwnFiles + "/" + url.PathEscape(l.content.Name)
}

func (l *cloudreveStarter) empty(ctx context.Context) (bool, error) {
	listing, err := l.list(ctx, cloudreveOwnFiles)
	return len(listing.Files) == 0, err
}

func (l *cloudreveStarter) fill(ctx context.Context) error {
	if err := l.session.call(ctx, http.MethodPost, "/api/v4/file/create", nil, map[string]any{
		"uri": l.folder(), "type": "folder", "err_on_conflict": false,
	}, nil); err != nil {
		return err
	}
	listing, err := l.list(ctx, l.folder())
	if err != nil {
		return err
	}
	for _, file := range listing.missing(l.content.Files) {
		if err := l.upload(ctx, file, listing.StoragePolicy.ID); err != nil {
			return err
		}
	}
	return nil
}

func (l *cloudreveStarter) upload(ctx context.Context, file startercontent.File, policy string) error {
	var upload struct {
		SessionID string `json:"session_id"`
		ChunkSize int    `json:"chunk_size"`
	}
	if err := l.session.call(ctx, http.MethodPut, "/api/v4/file/upload", nil, map[string]any{
		"uri": l.folder() + "/" + url.PathEscape(file.Name), "size": len(file.Content), "policy_id": policy,
		"last_modified": time.Now().UnixMilli(), "mime_type": file.MediaType,
	}, &upload); err != nil {
		return err
	}
	if upload.SessionID == "" || strings.ContainsAny(upload.SessionID, "/.?#%") {
		return errors.New("the file store did not open an upload")
	}
	size := upload.ChunkSize
	if size <= 0 {
		size = len(file.Content)
	}
	index := 0
	for chunk := range slices.Chunk(file.Content, size) {
		if err := l.session.callRaw(ctx, http.MethodPost, fmt.Sprintf("/api/v4/file/upload/%s/%s", upload.SessionID, strconv.Itoa(index)), chunk); err != nil {
			return err
		}
		index++
	}
	return nil
}

func (l *cloudreveStarter) filled(ctx context.Context) (bool, error) {
	listing, err := l.list(ctx, l.folder())
	return len(listing.missing(l.content.Files)) == 0, err
}
