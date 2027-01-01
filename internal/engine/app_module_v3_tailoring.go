package engine

import (
	"slices"
	"strings"

	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// AppModuleV3Tailoring says what the tailored level sets in an application and
// through which part of its API (foundation/app_module_v3.cue).
type AppModuleV3Tailoring struct {
	Installation AppModuleV3TailoringInstallation `json:"installation"`
	Answer       *AppModuleV3TailoringAnswer      `json:"answer,omitempty"`
	SignIn       AppModuleV3TailoringSignIn       `json:"signIn"`
	Documents    []AppModuleV3TailoringDocument   `json:"documents,omitempty"`
	Folders      []AppModuleV3TailoringFolders    `json:"folders,omitempty"`
	Pictures     []AppModuleV3TailoringPicture    `json:"pictures,omitempty"`
	// Starter names the adapter for the content of an empty library.
	Starter string `json:"starter,omitempty"`
}

// The adapters for starter content (internal/appsetup/tailoring_starter.go).
const (
	StarterImmichPhotos   = "immich-photos"
	StarterCloudreveFiles = "cloudreve-files"
	// StarterSettingID is its name in a receipt and a record.
	StarterSettingID = "starter-content"
)

// AppModuleV3TailoringInstallation is what stays the same for one installation.
type AppModuleV3TailoringInstallation struct {
	AppModuleV3APIField
	SignedIn bool `json:"signedIn,omitempty"`
}

// AppModuleV3TailoringAnswer is the wrapping of an application that reports
// success in the body: code 0, and the answer itself in a field.
type AppModuleV3TailoringAnswer struct {
	CodeField string `json:"codeField"`
	DataField string `json:"dataField"`
}

// AppModuleV3IdentityTemplate makes a value from the Stack Identity
// (resolvedplan.BrandProjection.FillTemplate).
type AppModuleV3IdentityTemplate struct {
	Format string   `json:"format"`
	Parts  []string `json:"parts"`
}

// AppModuleV3TailoringPicture is one picture the application keeps as a file.
type AppModuleV3TailoringPicture struct {
	ID       string                            `json:"id"`
	Title    string                            `json:"title"`
	Picture  string                            `json:"picture"`
	Path     string                            `json:"path"`
	Encoding string                            `json:"encoding"`
	Enabled  AppModuleV3TailoringPictureSwitch `json:"enabled"`
}

// AppModuleV3TailoringPictureSwitch is the setting that shows the picture.
type AppModuleV3TailoringPictureSwitch struct {
	Path        string `json:"path"`
	WriteMethod string `json:"writeMethod"`
	Field       string `json:"field"`
}

// AppModuleV3APIField is one field of the JSON an API path answers.
type AppModuleV3APIField struct {
	Path  string `json:"path"`
	Field string `json:"field"`
}

// AppModuleV3TailoringSignIn exchanges the owner account for a session.
type AppModuleV3TailoringSignIn struct {
	Path           string            `json:"path"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           map[string]string `json:"body"`
	TokenField     string            `json:"tokenField"`
	SessionHeaders map[string]string `json:"sessionHeaders"`
	SignOutPath    string            `json:"signOutPath,omitempty"`
	// SignOutMethod is POST unless the application wants DELETE. Body and
	// headers may name {refreshToken}, read from RefreshTokenField.
	SignOutMethod     string            `json:"signOutMethod,omitempty"`
	RefreshTokenField string            `json:"refreshTokenField,omitempty"`
	SignOutBody       map[string]string `json:"signOutBody,omitempty"`
	SignOutHeaders    map[string]string `json:"signOutHeaders,omitempty"`
}

// AppModuleV3TailoringDocument is one JSON settings document.
type AppModuleV3TailoringDocument struct {
	Path        string                        `json:"path"`
	WriteMethod string                        `json:"writeMethod"`
	WriteBody   string                        `json:"writeBody"`
	ReadBody    map[string]any                `json:"readBody,omitempty"`
	WriteField  string                        `json:"writeField,omitempty"`
	Settings    []AppModuleV3TailoringSetting `json:"settings"`
}

// AppModuleV3TailoringSetting binds one field to a household fact.
type AppModuleV3TailoringSetting struct {
	ID       string                       `json:"id"`
	Title    string                       `json:"title"`
	Field    string                       `json:"field"`
	Fact     string                       `json:"fact"`
	Defaults []*string                    `json:"defaults"`
	Allowed  *AppModuleV3APIField         `json:"allowed,omitempty"`
	Template *AppModuleV3IdentityTemplate `json:"template,omitempty"`
}

// AppModuleV3TailoringFolders turns existing folders into entries.
type AppModuleV3TailoringFolders struct {
	ID       string                      `json:"id"`
	Title    string                      `json:"title"`
	Entries  AppModuleV3TailoringEntries `json:"entries"`
	Prepared []string                    `json:"prepared,omitempty"`
	Browse   AppModuleV3TailoringBrowse  `json:"browse"`
	Create   AppModuleV3TailoringCreate  `json:"create"`
	Kinds    []AppModuleV3TailoringKind  `json:"kinds"`
}

// AppModuleV3TailoringEntries lists the entries an application has.
type AppModuleV3TailoringEntries struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Locations string `json:"locations"`
}

// AppModuleV3TailoringBrowse lists the folders an application can read.
type AppModuleV3TailoringBrowse struct {
	Path     string            `json:"path"`
	Query    map[string]string `json:"query,omitempty"`
	Name     string            `json:"name"`
	Location string            `json:"location"`
}

// AppModuleV3TailoringCreate adds one entry.
type AppModuleV3TailoringCreate struct {
	Path  string            `json:"path"`
	Query map[string]string `json:"query,omitempty"`
	Body  map[string]any    `json:"body,omitempty"`
}

// AppModuleV3TailoringKind is one kind of folder and the names it goes by.
type AppModuleV3TailoringKind struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	Kind  string   `json:"kind"`
	Names []string `json:"names"`
}

// Household facts a tailoring setting may use.
const (
	HouseholdFactHomeName = "home-name"
	HouseholdFactLanguage = "language"
	HouseholdFactLocale   = "locale"
	HouseholdFactCountry  = "country"
	HouseholdFactTimeZone = "time-zone"
	HouseholdFactIdentity = "identity"
)

// Pictures of the Stack Identity an application may keep as a file.
const (
	IdentityPictureLogo            = "logo"
	IdentityPictureBackgroundDark  = "background-dark"
	IdentityPictureBackgroundLight = "background-light"
)

// validateAppModuleV3Tailoring checks what the CUE schema cannot: the
// declaration and its adapter belong together, and every setting has one name.
func validateAppModuleV3Tailoring(lifecycle AppModuleV3Lifecycle, path string) error {
	tailoring := lifecycle.Tailoring
	if (tailoring != nil) != (lifecycle.OptionalPersonalizationRef == PersonalizeApplicationSettings) {
		return fail(ErrInvalidModule, path, "tailoring and %s belong together", PersonalizeApplicationSettings)
	}
	if tailoring == nil {
		return nil
	}
	if len(lifecycle.SetupActionRefs) != 1 {
		return fail(ErrInvalidModule, path, "tailoring signs in with the owner account of exactly one setup action")
	}
	if len(tailoring.Documents) == 0 && len(tailoring.Folders) == 0 && len(tailoring.Pictures) == 0 && tailoring.Starter == "" {
		return fail(ErrInvalidModule, path, "tailoring declares nothing to set")
	}
	paths := []string{tailoring.Installation.Path, tailoring.SignIn.Path}
	if tailoring.SignIn.SignOutPath != "" {
		paths = append(paths, tailoring.SignIn.SignOutPath)
	}
	seen := map[string]bool{}
	once := func(id string) error {
		if id == "" || seen[id] {
			return fail(ErrInvalidModule, path, "setting %q is unnamed or declared twice", id)
		}
		seen[id] = true
		return nil
	}
	for _, document := range tailoring.Documents {
		paths = append(paths, document.Path)
		if !slices.Contains([]string{"POST", "PUT", "PATCH"}, document.WriteMethod) || document.WriteBody != "document" && document.WriteBody != "fields" {
			return fail(ErrInvalidModule, path, "document %q has an unknown way of writing", document.Path)
		}
		for _, setting := range document.Settings {
			if err := once(setting.ID); err != nil {
				return err
			}
			if !slices.Contains([]string{HouseholdFactHomeName, HouseholdFactLanguage, HouseholdFactLocale, HouseholdFactCountry, HouseholdFactTimeZone, HouseholdFactIdentity}, setting.Fact) || len(setting.Defaults) == 0 {
				return fail(ErrInvalidModule, path, "setting %q needs a known household fact and the application's default", setting.ID)
			}
			if setting.Allowed != nil {
				paths = append(paths, setting.Allowed.Path)
			}
			if (setting.Template != nil) != (setting.Fact == HouseholdFactIdentity) {
				return fail(ErrInvalidModule, path, "setting %q: the identity and a template belong together", setting.ID)
			}
			if setting.Template != nil {
				if err := resolvedplan.CheckBrandTemplate(setting.Template.Format, setting.Template.Parts); err != nil {
					return fail(ErrInvalidModule, path, "setting %q: %v", setting.ID, err)
				}
			}
		}
	}
	for _, folders := range tailoring.Folders {
		paths = append(paths, folders.Entries.Path, folders.Browse.Path, folders.Create.Path)
		if err := once(folders.ID); err != nil {
			return err
		}
		for _, kind := range folders.Kinds {
			if err := once(folders.ID + "/" + kind.ID); err != nil {
				return err
			}
		}
	}
	for _, picture := range tailoring.Pictures {
		paths = append(paths, picture.Path, picture.Enabled.Path)
		if err := once(picture.ID); err != nil {
			return err
		}
		if !slices.Contains([]string{IdentityPictureLogo, IdentityPictureBackgroundDark, IdentityPictureBackgroundLight}, picture.Picture) ||
			picture.Encoding != "raw" && picture.Encoding != "base64" || picture.Enabled.Field == "" {
			return fail(ErrInvalidModule, path, "picture %q is not fully declared", picture.ID)
		}
	}
	if tailoring.Starter != "" {
		if !slices.Contains([]string{StarterImmichPhotos, StarterCloudreveFiles}, tailoring.Starter) {
			return fail(ErrInvalidModule, path, "starter content %q has no adapter", tailoring.Starter)
		}
		if err := once(StarterSettingID); err != nil {
			return err
		}
	}
	for _, apiPath := range paths {
		if !strings.HasPrefix(apiPath, "/") || strings.Contains(apiPath, "..") || strings.Contains(apiPath, "//") || strings.ContainsAny(apiPath, "?#%\\ ") {
			return fail(ErrInvalidModule, path, "%q is not a plain API path", apiPath)
		}
	}
	return nil
}
