// Package startercontent is what the tailored level puts into an empty photo
// library and an empty file store: a few example photos, and the logo,
// wallpapers and letter template of the household's own Stack Identity. Everything
// is made on the node from the applied plan; only the photos come with StackKits.
package startercontent

import (
	"embed"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/internal/brandpicture"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// Version names this content in a record. What a household once received is not
// sent again, whatever a later release brings.
const Version = "1"

//go:embed photos/*.jpg
var photos embed.FS

// File is one file under the name a person reads.
type File struct {
	Name, MediaType string
	Content         []byte
}

// Collection is a folder or an album with a line that says what it is.
type Collection struct {
	Name, Note string
	Files      []File
}

// Photos are the example photos, followed by the logo and the wallpapers of a
// homelab with a Stack Identity. The photos are AI-generated and say so in their
// own metadata.
func Photos(brand *resolvedplan.BrandProjection, language string) (Collection, error) {
	words := wordsFor(language)
	out := Collection{Name: words.Album, Note: words.AlbumNote}
	for _, photo := range []struct{ file, name string }{
		{"lake", words.Lake}, {"dog", words.Dog}, {"picnic", words.Picnic}, {"bikes", words.Bikes},
	} {
		content, err := photos.ReadFile("photos/" + photo.file + ".jpg")
		if err != nil {
			return Collection{}, err
		}
		out.Files = append(out.Files, File{Name: photo.name + ".jpg", MediaType: "image/jpeg", Content: content})
	}
	if brand == nil {
		return out, nil
	}
	pictures, err := pictures(brand, words)
	out.Files = append(out.Files, pictures...)
	return out, err
}

// Files are the household's own logo, wallpapers and letter template. A homelab
// without a Stack Identity has none.
func Files(brand *resolvedplan.BrandProjection, language, country string) (Collection, error) {
	words := wordsFor(language)
	out := Collection{Name: words.Folder, Note: words.FolderNote}
	if brand == nil {
		return out, nil
	}
	logo, err := brand.LogoSVG()
	if err == nil {
		out.Files = append(out.Files, File{Name: words.Logo + ".svg", MediaType: resolvedplan.BrandLogoMediaType, Content: logo})
	} else if !errors.Is(err, resolvedplan.ErrNoBrandLogo) {
		return Collection{}, err
	}
	pictures, err := pictures(brand, words)
	if err != nil {
		return Collection{}, err
	}
	out.Files = append(out.Files, pictures...)
	letter, err := letter(brand, words, country)
	if err != nil {
		return Collection{}, fmt.Errorf("make the letter template: %w", err)
	}
	out.Files = append(out.Files, File{Name: words.Letter + ".docx", MediaType: letterMediaType, Content: letter})
	return out, nil
}

// pictures are the logo as PNG and a wallpaper for a computer and a phone. What
// this identity has no picture for is left out.
func pictures(brand *resolvedplan.BrandProjection, words words) ([]File, error) {
	var out []File
	logo, err := brandpicture.Logo(brand, 1024)
	if err == nil {
		out = append(out, File{Name: words.Logo + ".png", MediaType: "image/png", Content: logo})
	} else if !withoutPicture(err) {
		return nil, err
	}
	for _, size := range []struct {
		name          string
		width, height int
	}{{words.WallpaperComputer, 2560, 1440}, {words.WallpaperPhone, 1290, 2796}} {
		picture, err := brandpicture.Background(brand, size.width, size.height, true)
		if withoutPicture(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, File{Name: size.name + ".jpg", MediaType: "image/jpeg", Content: picture})
	}
	return out, nil
}

func withoutPicture(err error) bool {
	return errors.Is(err, resolvedplan.ErrNoBrandLogo) || errors.Is(err, brandpicture.ErrLetters)
}
