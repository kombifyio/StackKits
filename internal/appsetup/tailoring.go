package appsetup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/kombifyio/stackkits/internal/brandpicture"
	"github.com/kombifyio/stackkits/internal/engine"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// Tailoring executes the tailoring declaration of an application module
// (foundation #AppModuleV3Tailoring) against the running application. Every
// application follows the same rules:
//
//   - A value is written only while it is the application's own default or the
//     value StackKits set last. A value a person changed is theirs for good, and
//     an entry they removed is not added again.
//   - An installation a person already arranged before StackKits first looked
//     stays as it is until the owner asks for it.
//   - The record on the node holds digests, the receipt names settings. Neither
//     holds a value.
type Tailoring struct {
	request  TailoringRequest
	session  *tailoringSession
	record   TailoringRecord
	first    bool // this installation has no record yet
	arranged bool // and a person had set it up already
	settings []engine.PersonalizedSetting
	changes  []tailoringChange
	written  int
}

// TailoringRequest is one tailoring of one applied workload.
type TailoringRequest struct {
	Declaration engine.AppModuleV3Tailoring
	Facts       TailoringFacts
	// Account holds username, email and password of the owner account the
	// setup action keeps on the node; AccountFile names it in an error.
	Account     map[string]string
	AccountFile string
	Client      *http.Client
	BaseURL     string
	Records     TailoringRecords
	// OwnerAsked also fills what still is a default in an installation a
	// person arranged. It never touches a value a person set.
	OwnerAsked bool
}

// TailoringFacts are what the applied plan says about the household. Identity
// is nil for a homelab without a Stack Identity.
type TailoringFacts struct {
	HomeName, Locale, TimeZone string
	Identity                   *resolvedplan.BrandProjection
}

// tailoringLook is what a receipt says instead of a long value.
const tailoringLook = "the look of this homelab"

// TailoringRecords keeps the record of one workload on the node.
type TailoringRecords interface {
	Load() (TailoringRecord, error)
	Save(TailoringRecord) error
}

// TailoringRecord remembers what StackKits set, as keyed digests.
type TailoringRecord struct {
	APIVersion   string                          `json:"apiVersion"`
	Installation string                          `json:"installation"`
	Key          string                          `json:"key"`
	Entries      map[string]TailoringRecordEntry `json:"entries"`
}

// TailoringRecordEntry is one setting. Intent is written before the change and
// Set after it was read back, so an interrupted run knows its own value again.
type TailoringRecordEntry struct {
	Set      string `json:"set,omitempty"`
	Intent   string `json:"intent,omitempty"`
	Released bool   `json:"released,omitempty"`
}

// TailoringRecordAPIVersion is the record format.
const TailoringRecordAPIVersion = "stackkit.application-tailoring/v1"

type tailoringChange struct {
	key      string
	digest   string
	receipt  int
	document *engine.AppModuleV3TailoringDocument
	field    string
	value    string
	before   any
	picture  *engine.AppModuleV3TailoringPicture
	content  []byte
	folders  *engine.AppModuleV3TailoringFolders
	kind     string
	name     string
	location string
	starter  starterLibrary
}

// NewTailoring prepares one run. The caller closes it.
func NewTailoring(request TailoringRequest) *Tailoring { return &Tailoring{request: request} }

// Settings is the receipt of the last Plan or Apply.
func (t *Tailoring) Settings() []engine.PersonalizedSetting { return slices.Clone(t.settings) }

// Arranged reports that a person had set the installation up before StackKits
// first looked at it; only a run the owner asks for changes it.
func (t *Tailoring) Arranged() bool { return t.arranged }

// Close ends the application session. An application that keeps the session
// refuses nothing else, so the caller decides whether to report the error.
func (t *Tailoring) Close(ctx context.Context) error {
	session := t.session
	t.session = nil
	if session == nil {
		return nil
	}
	return session.signOut(ctx, t.request.Declaration.SignIn)
}

// Plan reads the application and decides what a run would set. It changes
// nothing in the application or on the node.
func (t *Tailoring) Plan(ctx context.Context) error {
	t.settings, t.changes, t.arranged = nil, nil, false
	declaration := t.request.Declaration
	if t.session == nil {
		t.session = newTailoringSession(t.request.Client, t.request.BaseURL, declaration.Answer)
	}
	installation := ""
	if !declaration.Installation.SignedIn {
		var err error
		if installation, err = t.installation(ctx); err != nil {
			return err
		}
	}
	if err := t.session.signIn(ctx, declaration.SignIn, t.request.Account); errors.Is(err, errTailoringAccount) {
		return fmt.Errorf("%w in %s; put the working account there", err, t.request.AccountFile)
	} else if err != nil {
		return err
	}
	if declaration.Installation.SignedIn {
		var err error
		if installation, err = t.installation(ctx); err != nil {
			return err
		}
	}
	if err := t.open(installation); err != nil {
		return err
	}
	for index := range declaration.Documents {
		if err := t.planDocument(ctx, &declaration.Documents[index]); err != nil {
			return err
		}
	}
	for index := range declaration.Pictures {
		if err := t.planPicture(ctx, &declaration.Pictures[index]); err != nil {
			return err
		}
	}
	for index := range declaration.Folders {
		if err := t.planFolders(ctx, &declaration.Folders[index]); err != nil {
			return err
		}
	}
	if declaration.Starter != "" {
		if err := t.planStarter(ctx); err != nil {
			return err
		}
	}
	if t.arranged && !t.request.OwnerAsked {
		for _, change := range t.changes {
			t.settings[change.receipt].State = engine.PersonalizedKept
		}
		t.changes = nil
	}
	return nil
}

func (t *Tailoring) installation(ctx context.Context) (string, error) {
	declaration := t.request.Declaration.Installation
	var answer any
	if err := t.session.call(ctx, http.MethodGet, declaration.Path, nil, nil, &answer); err != nil {
		return "", err
	}
	installation, _ := tailoringField(answer, declaration.Field).(string)
	if strings.TrimSpace(installation) == "" {
		return "", errors.New("the application does not name its installation")
	}
	return installation, nil
}

// open loads the record of this installation, or starts one.
func (t *Tailoring) open(installation string) error {
	record, err := t.request.Records.Load()
	if err != nil {
		return err
	}
	t.record, t.first = record, false
	if record.Key != "" && record.Installation == t.digest("installation", installation) {
		return nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	t.first = true
	t.record = TailoringRecord{APIVersion: TailoringRecordAPIVersion, Key: hex.EncodeToString(key), Entries: map[string]TailoringRecordEntry{}}
	t.record.Installation = t.digest("installation", installation)
	return nil
}

func (t *Tailoring) digest(name string, value any) string {
	encoded, _ := json.Marshal([]any{name, value})
	mac := hmac.New(sha256.New, []byte(t.record.Key))
	_, _ = mac.Write(encoded)
	return hex.EncodeToString(mac.Sum(nil))
}

// read answers the current settings of a document.
func (t *Tailoring) read(ctx context.Context, document *engine.AppModuleV3TailoringDocument) (any, error) {
	method, body := http.MethodGet, any(nil)
	if document.ReadBody != nil {
		method, body = http.MethodPost, document.ReadBody
	}
	var current any
	err := t.session.call(ctx, method, document.Path, nil, body, &current)
	return current, err
}

func (t *Tailoring) planDocument(ctx context.Context, document *engine.AppModuleV3TailoringDocument) error {
	current, err := t.read(ctx, document)
	if err != nil {
		return err
	}
	for _, setting := range document.Settings {
		value, present := tailoringLookup(current, setting.Field)
		isDefault := slices.ContainsFunc(setting.Defaults, func(standard *string) bool {
			if standard == nil {
				return value == nil
			}
			return value == *standard
		})
		if !present && !isDefault {
			// The pinned release no longer has the field the module declares.
			return fmt.Errorf("the application does not know the declared setting %q", setting.ID)
		}
		desired, err := t.desired(ctx, setting)
		if err != nil {
			return err
		}
		found := t.digest(setting.ID, value)
		entry := t.settle(setting.ID, found)
		ours := entry.Set != "" && entry.Set == found
		untouched := entry.Set == "" && isDefault
		receipt := engine.PersonalizedSetting{ID: setting.ID, Title: setting.Title, Fact: setting.Fact, Value: desired}
		if setting.Template != nil {
			receipt.Value = tailoringLook
		}
		switch {
		case entry.Released:
			receipt.State = engine.PersonalizedKept
		case !ours && !untouched && value != desired:
			receipt.State = engine.PersonalizedKept
			t.arranged = t.arranged || t.first
			t.release(setting.ID)
		case desired == "":
			receipt.State = engine.PersonalizedNoSource
		case value == desired:
			receipt.State = engine.PersonalizedCurrent
		default:
			receipt.State = engine.PersonalizedPlanned
			t.changes = append(t.changes, tailoringChange{
				key: setting.ID, digest: t.digest(setting.ID, desired), receipt: len(t.settings),
				document: document, field: setting.Field, value: desired, before: value,
			})
		}
		t.settings = append(t.settings, receipt)
	}
	return nil
}

// settle closes an interrupted change whose value the application shows.
func (t *Tailoring) settle(key, found string) TailoringRecordEntry {
	entry := t.record.Entries[key]
	if entry.Intent != "" && entry.Intent == found {
		entry.Set, entry.Intent = entry.Intent, ""
		t.record.Entries[key] = entry
	}
	return entry
}

// release leaves a setting or an entry to the person from now on.
func (t *Tailoring) release(key string) {
	entry := t.record.Entries[key]
	entry.Released, entry.Intent = true, ""
	t.record.Entries[key] = entry
}

// desired turns a household fact into the spelling the application offers. An
// empty result means that the plan or the application has no such value.
func (t *Tailoring) desired(ctx context.Context, setting engine.AppModuleV3TailoringSetting) (string, error) {
	if setting.Template != nil {
		return t.request.Facts.Identity.FillTemplate(setting.Template.Format, setting.Template.Parts)
	}
	candidates := t.request.Facts.candidates(setting.Fact)
	if len(candidates) == 0 {
		return "", nil
	}
	if setting.Allowed == nil {
		return candidates[0], nil
	}
	var offered []any
	if err := t.session.call(ctx, http.MethodGet, setting.Allowed.Path, nil, nil, &offered); err != nil {
		return "", err
	}
	for _, candidate := range candidates {
		for _, option := range offered {
			value, _ := tailoringField(option, setting.Allowed.Field).(string)
			if value != "" && strings.EqualFold(strings.ReplaceAll(value, "_", "-"), candidate) {
				return value, nil
			}
		}
	}
	return "", nil
}

// candidates returns the spellings of one fact, best first.
func (f TailoringFacts) candidates(fact string) []string {
	locale, _, _ := strings.Cut(f.Locale, ".")
	language, country, _ := strings.Cut(locale, "_")
	language, country = strings.ToLower(language), strings.ToUpper(country)
	var values []string
	switch fact {
	case engine.HouseholdFactHomeName:
		values = []string{strings.TrimSpace(f.HomeName)}
	case engine.HouseholdFactLanguage:
		values = []string{language}
	case engine.HouseholdFactLocale:
		if language != "" && country != "" {
			values = append(values, language+"-"+country)
		}
		values = append(values, language)
	case engine.HouseholdFactCountry:
		if len(country) == 2 {
			values = []string{country}
		}
	case engine.HouseholdFactTimeZone:
		values = []string{strings.TrimSpace(f.TimeZone)}
	}
	return slices.DeleteFunc(values, func(value string) bool { return value == "" })
}

// picture draws what a declaration names. A homelab without an identity, or
// without a logo, has no such picture.
func (f TailoringFacts) picture(name string) ([]byte, string, error) {
	if f.Identity == nil {
		return nil, "", nil
	}
	if name == engine.IdentityPictureLogo {
		picture, err := brandpicture.Logo(f.Identity, 512)
		if errors.Is(err, resolvedplan.ErrNoBrandLogo) || errors.Is(err, brandpicture.ErrLetters) {
			return nil, "", nil
		}
		return picture, "image/png", err
	}
	picture, err := brandpicture.Background(f.Identity, 1920, 1080, name == engine.IdentityPictureBackgroundDark)
	if errors.Is(err, brandpicture.ErrLetters) {
		return nil, "", nil
	}
	return picture, "image/jpeg", err
}

// shown reads the picture the application shows; nil while it shows none.
func (t *Tailoring) shown(ctx context.Context, picture *engine.AppModuleV3TailoringPicture) (found []byte, enabled bool, err error) {
	var settings any
	if err := t.session.call(ctx, http.MethodGet, picture.Enabled.Path, nil, nil, &settings); err != nil {
		return nil, false, err
	}
	value, present := tailoringLookup(settings, picture.Enabled.Field)
	enabled, known := value.(bool)
	if present && value != nil && !known {
		return nil, false, fmt.Errorf("the application does not know the declared setting %q", picture.ID)
	}
	if !enabled {
		return nil, false, nil
	}
	found, err = t.session.send(ctx, http.MethodGet, picture.Path, nil, "", nil)
	var refused *tailoringHTTPError
	if errors.As(err, &refused) && refused.status == http.StatusNotFound {
		return nil, true, nil
	}
	return found, true, err
}

func (t *Tailoring) planPicture(ctx context.Context, picture *engine.AppModuleV3TailoringPicture) error {
	found, enabled, err := t.shown(ctx, picture)
	if err != nil {
		return err
	}
	desired, _, err := t.request.Facts.picture(picture.Picture)
	if err != nil {
		return err
	}
	shown, wanted := "", t.digest(picture.ID, desired)
	if enabled {
		shown = t.digest(picture.ID, found)
	}
	entry := t.settle(picture.ID, shown)
	receipt := engine.PersonalizedSetting{ID: picture.ID, Title: picture.Title, Fact: engine.HouseholdFactIdentity, Value: tailoringLook}
	switch {
	case entry.Released:
		receipt.State = engine.PersonalizedKept
	case entry.Set != shown && shown != wanted:
		// Somebody chose another picture, or switched ours off.
		receipt.State = engine.PersonalizedKept
		t.arranged = t.arranged || t.first
		t.release(picture.ID)
	case desired == nil:
		receipt.State = engine.PersonalizedNoSource
	case shown == wanted:
		receipt.State = engine.PersonalizedCurrent
	default:
		receipt.State = engine.PersonalizedPlanned
		t.changes = append(t.changes, tailoringChange{key: picture.ID, digest: wanted, receipt: len(t.settings), picture: picture, content: desired})
	}
	t.settings = append(t.settings, receipt)
	return nil
}

// writePicture stores the picture and then lets the application show it.
func (t *Tailoring) writePicture(ctx context.Context, change tailoringChange) error {
	picture := change.picture
	_, mediaType, err := t.request.Facts.picture(picture.Picture)
	if err != nil {
		return err
	}
	content := change.content
	if picture.Encoding == "base64" {
		content = []byte(base64.StdEncoding.EncodeToString(content))
	}
	if _, err := t.session.send(ctx, http.MethodPost, picture.Path, nil, mediaType, content); err != nil {
		return err
	}
	var settings any
	if err := t.session.call(ctx, http.MethodGet, picture.Enabled.Path, nil, nil, &settings); err != nil {
		return err
	}
	document, ok := settings.(map[string]any)
	if !ok {
		return errors.New("the application answered its settings in an unknown form")
	}
	if tailoringField(document, picture.Enabled.Field) == true {
		t.written++
		return nil
	}
	tailoringAssign(document, picture.Enabled.Field, true)
	return t.write(ctx, picture.Enabled.WriteMethod, picture.Enabled.Path, nil, document, 1)
}

type tailoringEntry struct {
	name      string
	locations []string
}

func (t *Tailoring) entries(ctx context.Context, folders *engine.AppModuleV3TailoringFolders) ([]tailoringEntry, error) {
	var listed []any
	if err := t.session.call(ctx, http.MethodGet, folders.Entries.Path, nil, nil, &listed); err != nil {
		return nil, err
	}
	entries := make([]tailoringEntry, 0, len(listed))
	for _, item := range listed {
		entry := tailoringEntry{}
		entry.name, _ = tailoringField(item, folders.Entries.Name).(string)
		locations, _ := tailoringField(item, folders.Entries.Locations).([]any)
		for _, location := range locations {
			if value, ok := location.(string); ok {
				entry.locations = append(entry.locations, path.Clean(value))
			}
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (t *Tailoring) planFolders(ctx context.Context, folders *engine.AppModuleV3TailoringFolders) error {
	entries, err := t.entries(ctx, folders)
	if err != nil {
		return err
	}
	key := func(location string) string { return folders.ID + "/" + t.digest(folders.ID, location) }
	theirs := t.record.Entries[folders.ID].Released
	for _, entry := range entries {
		known := slices.ContainsFunc(entry.locations, func(location string) bool {
			record, recorded := t.record.Entries[key(location)]
			return slices.Contains(folders.Prepared, location) || recorded && !record.Released
		})
		if !known {
			theirs, t.arranged = true, t.arranged || t.first
			t.release(folders.ID)
		}
	}
	var browsed []any
	if err := t.session.call(ctx, http.MethodGet, folders.Browse.Path, folders.Browse.Query, nil, &browsed); err != nil {
		return err
	}
	found := false
	for _, item := range browsed {
		name, _ := tailoringField(item, folders.Browse.Name).(string)
		location, _ := tailoringField(item, folders.Browse.Location).(string)
		index := slices.IndexFunc(folders.Kinds, func(kind engine.AppModuleV3TailoringKind) bool {
			return slices.ContainsFunc(kind.Names, func(known string) bool { return tailoringFolderName(known) == tailoringFolderName(name) })
		})
		if index < 0 || !path.IsAbs(location) {
			continue
		}
		found = true
		kind, location := folders.Kinds[index], path.Clean(location)
		id := key(location)
		_, recorded := t.record.Entries[id]
		covered := slices.ContainsFunc(entries, func(entry tailoringEntry) bool {
			return entry.name == name || slices.ContainsFunc(entry.locations, func(existing string) bool {
				return existing == location || strings.HasPrefix(location, strings.TrimSuffix(existing, "/")+"/") || strings.HasPrefix(existing, location+"/")
			})
		})
		record := t.record.Entries[id]
		if covered && recorded {
			record = t.settle(id, record.Intent)
		}
		receipt := engine.PersonalizedSetting{ID: folders.ID + "/" + kind.ID, Title: folders.Title + ": " + kind.Title, Value: name}
		switch {
		case record.Released:
			receipt.State = engine.PersonalizedKept
		case covered && recorded:
			receipt.State = engine.PersonalizedCurrent
		case covered:
			receipt.State = engine.PersonalizedKept
			t.release(id)
		case record.Set != "":
			// It was there and a person removed it.
			receipt.State = engine.PersonalizedKept
			t.release(id)
		case theirs && !t.request.OwnerAsked:
			receipt.State = engine.PersonalizedKept
		default:
			receipt.State = engine.PersonalizedPlanned
			t.changes = append(t.changes, tailoringChange{
				key: id, digest: t.digest(folders.ID, location), receipt: len(t.settings),
				folders: folders, kind: kind.Kind, name: name, location: location,
			})
		}
		t.settings = append(t.settings, receipt)
	}
	if !found {
		t.settings = append(t.settings, engine.PersonalizedSetting{ID: folders.ID, Title: folders.Title, State: engine.PersonalizedNoSource})
	}
	return nil
}

// tailoringFolderName compares folder names without case, separators and the
// way an accent is stored.
func tailoringFolderName(name string) string {
	return strings.Join(strings.FieldsFunc(norm.NFC.String(strings.ToLower(name)), func(r rune) bool {
		return unicode.IsSpace(r) || r == '-' || r == '_' || r == '.'
	}), " ")
}

// Apply plans and writes. Before a change it records what it is about to set,
// so that a run that ends in between recognizes its own value the next time.
func (t *Tailoring) Apply(ctx context.Context, _ any) error {
	t.written = 0
	if err := t.Plan(ctx); err != nil {
		return t.explain(err)
	}
	if t.arranged && !t.request.OwnerAsked {
		return nil // No record either: the owner may still ask.
	}
	for _, change := range t.changes {
		entry := t.record.Entries[change.key]
		entry.Intent = change.digest
		t.record.Entries[change.key] = entry
	}
	if err := t.request.Records.Save(t.record); err != nil {
		return t.explain(err)
	}
	for index := range t.request.Declaration.Documents {
		if err := t.writeDocument(ctx, &t.request.Declaration.Documents[index]); err != nil {
			return t.explain(err)
		}
	}
	for _, change := range t.changes {
		if change.picture != nil {
			if err := t.writePicture(ctx, change); err != nil {
				return t.explain(err)
			}
		}
		if change.starter != nil {
			if err := change.starter.fill(ctx); err != nil {
				return t.explain(err)
			}
			t.written++
		}
		if change.folders == nil {
			continue
		}
		replace := strings.NewReplacer("{name}", change.name, "{location}", change.location, "{kind}", change.kind)
		query := map[string]string{}
		for name, value := range change.folders.Create.Query {
			query[name] = replace.Replace(value)
		}
		var body any
		if change.folders.Create.Body != nil {
			body = tailoringTemplate(change.folders.Create.Body, replace)
		}
		if err := t.write(ctx, http.MethodPost, change.folders.Create.Path, query, body, 1); err != nil {
			return t.explain(err)
		}
	}
	return nil
}

// write counts what may have arrived: a change without an answer is not known
// to have failed.
func (t *Tailoring) write(ctx context.Context, method, apiPath string, query map[string]string, body any, settings int) error {
	err := t.session.call(ctx, method, apiPath, query, body, nil)
	var refused *tailoringHTTPError
	if err == nil || !errors.As(err, &refused) || refused.status == 0 {
		t.written += settings
	}
	return err
}

func (t *Tailoring) writeDocument(ctx context.Context, document *engine.AppModuleV3TailoringDocument) error {
	changes := slices.DeleteFunc(slices.Clone(t.changes), func(change tailoringChange) bool { return change.document != document })
	if len(changes) == 0 {
		return nil
	}
	// Read again right before writing: the whole document goes back, and a
	// person may have saved something since the plan was made.
	current, err := t.read(ctx, document)
	if err != nil {
		return err
	}
	root, ok := current.(map[string]any)
	if !ok {
		return errors.New("the application answered its settings in an unknown form")
	}
	body := root
	if document.WriteBody == "fields" {
		body = map[string]any{}
	}
	for _, change := range changes {
		if tailoringField(root, change.field) != change.before {
			return errors.New("the application's settings changed while they were being set; run it again")
		}
		tailoringAssign(body, change.field, change.value)
	}
	if document.WriteField != "" {
		wrapped := map[string]any{}
		tailoringAssign(wrapped, document.WriteField, body)
		body = wrapped
	}
	return t.write(ctx, document.WriteMethod, document.Path, nil, body, len(changes))
}

// VerifyReadback reads every written value back and only then records it as
// set.
func (t *Tailoring) VerifyReadback(ctx context.Context, _ any) error {
	documents := map[*engine.AppModuleV3TailoringDocument]any{}
	lists := map[*engine.AppModuleV3TailoringFolders][]tailoringEntry{}
	missing := 0
	for _, change := range t.changes {
		confirmed := false
		switch {
		case change.document != nil:
			if _, read := documents[change.document]; !read {
				current, err := t.read(ctx, change.document)
				if err != nil {
					return t.explain(err)
				}
				documents[change.document] = current
			}
			confirmed = tailoringField(documents[change.document], change.field) == change.value
		case change.picture != nil:
			found, enabled, err := t.shown(ctx, change.picture)
			if err != nil {
				return t.explain(err)
			}
			confirmed = enabled && bytes.Equal(found, change.content)
		case change.starter != nil:
			var err error
			if confirmed, err = change.starter.filled(ctx); err != nil {
				return t.explain(err)
			}
		default:
			if _, read := lists[change.folders]; !read {
				entries, err := t.entries(ctx, change.folders)
				if err != nil {
					return t.explain(err)
				}
				lists[change.folders] = entries
			}
			confirmed = slices.ContainsFunc(lists[change.folders], func(entry tailoringEntry) bool { return slices.Contains(entry.locations, change.location) })
		}
		if !confirmed {
			missing++
			continue
		}
		t.record.Entries[change.key] = TailoringRecordEntry{Set: change.digest}
		t.settings[change.receipt].State = engine.PersonalizedSet
	}
	if len(t.changes) > 0 {
		if err := t.request.Records.Save(t.record); err != nil {
			return t.explain(err)
		}
	}
	if missing > 0 {
		return fmt.Errorf("%w: the application accepted %d settings and does not show them", engine.ErrReadbackMismatch, missing)
	}
	return nil
}

// Cleanup refuses: what was set belongs to the household, and the application
// may have used it since.
func (t *Tailoring) Cleanup(context.Context, any) error {
	return errors.New("tailored application settings stay; change them in the application")
}

func (t *Tailoring) explain(err error) error {
	if t.written == 0 {
		return fmt.Errorf("%w; nothing was changed", err)
	}
	return fmt.Errorf("%w; %d settings were already sent and the next run checks them", err, t.written)
}

var errTailoringAccount = errors.New("the application did not accept the owner account")

// tailoringSignOutTimeout bounds the sign-out after the run's own time is up.
const tailoringSignOutTimeout = 5 * time.Second

func (s *tailoringSession) signIn(ctx context.Context, declaration engine.AppModuleV3TailoringSignIn, account map[string]string) error {
	if s.headers != nil {
		return nil
	}
	body := map[string]any{}
	for name, template := range declaration.Body {
		value := template
		for _, field := range []string{"username", "email", "password"} {
			if !strings.Contains(value, "{"+field+"}") {
				continue
			}
			if account[field] == "" {
				return fmt.Errorf("the owner account has no %s", field)
			}
			if value == "{"+field+"}" {
				value = account[field]
				break // A password may itself contain braces.
			}
			return fmt.Errorf("sign-in field %q mixes text with the owner account", name)
		}
		body[name] = value
	}
	s.headers = declaration.Headers
	var answer any
	if err := s.call(ctx, http.MethodPost, declaration.Path, nil, body, &answer); err != nil {
		s.headers = nil
		var refused *tailoringHTTPError
		if errors.As(err, &refused) && (refused.status == http.StatusUnauthorized || refused.status == http.StatusForbidden || refused.status == http.StatusBadRequest || refused.code != "") {
			return errTailoringAccount
		}
		return err
	}
	token, _ := tailoringField(answer, declaration.TokenField).(string)
	if token == "" || strings.ContainsFunc(token, func(r rune) bool { return r <= ' ' || r > '~' || r == '"' || r == '\\' }) {
		s.headers = nil
		return errors.New("the application did not open a session")
	}
	s.headers = map[string]string{}
	for name, template := range declaration.SessionHeaders {
		s.headers[name] = strings.ReplaceAll(template, "{token}", token)
	}
	s.signedIn = true
	if declaration.RefreshTokenField != "" {
		s.refreshToken, _ = tailoringField(answer, declaration.RefreshTokenField).(string)
	}
	return nil
}

func (s *tailoringSession) signOut(ctx context.Context, declaration engine.AppModuleV3TailoringSignIn) error {
	defer s.client.CloseIdleConnections()
	if !s.signedIn || declaration.SignOutPath == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), tailoringSignOutTimeout)
	defer cancel()
	method := cmp.Or(declaration.SignOutMethod, http.MethodPost)
	var body any
	if len(declaration.SignOutBody) != 0 {
		fields := map[string]string{}
		for name, template := range declaration.SignOutBody {
			fields[name] = strings.ReplaceAll(template, "{refreshToken}", s.refreshToken)
		}
		body = fields
	}
	for name, template := range declaration.SignOutHeaders {
		s.headers[name] = strings.ReplaceAll(template, "{refreshToken}", s.refreshToken)
	}
	err := s.call(ctx, method, declaration.SignOutPath, nil, body, nil)
	s.headers, s.signedIn, s.refreshToken = nil, false, ""
	return err
}

func tailoringLookup(document any, field string) (any, bool) {
	for _, part := range strings.Split(field, ".") {
		object, ok := document.(map[string]any)
		if !ok {
			return nil, false
		}
		if document, ok = object[part]; !ok {
			return nil, false
		}
	}
	return document, true
}

func tailoringField(document any, field string) any {
	value, _ := tailoringLookup(document, field)
	return value
}

func tailoringAssign(document map[string]any, field string, value any) {
	parts := strings.Split(field, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := document[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			document[part] = next
		}
		document = next
	}
	document[parts[len(parts)-1]] = value
}

func tailoringTemplate(value any, replace *strings.Replacer) any {
	switch typed := value.(type) {
	case string:
		return replace.Replace(typed)
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = tailoringTemplate(item, replace)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(typed))
		for name, item := range typed {
			out[name] = tailoringTemplate(item, replace)
		}
		return out
	default:
		return value
	}
}

// tailoringEndpoint joins a declared path to the admitted local address.
func tailoringEndpoint(baseURL, apiPath string, query map[string]string) (string, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/"))
	if err != nil || base.Host == "" || base.Scheme != "http" && base.Scheme != "https" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", errors.New("the application has no plain local address")
	}
	values := url.Values{}
	for name, value := range query {
		values.Set(name, value)
	}
	base.Path, base.RawPath, base.RawQuery = base.Path+apiPath, "", values.Encode()
	return base.String(), nil
}
