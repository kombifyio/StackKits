package pocketid

// Login logo, favicon and login background (Pocket ID application assets):
//
//   - PUT /api/admin/application-assets/logo?light=true|false, .../favicon and
//     .../background take a multipart "file"; the file name's extension selects
//     the type. An SVG is stored unchanged: metadata stripping only rewrites
//     JPEG, PNG and WebP.
//   - GET /api/application-assets/logo?light=...&default=false returns the
//     stored bytes, or 404 when no custom logo is set (default=true would fall
//     back to the bundled Pocket ID logo). The favicon and the background answer
//     their bundled picture while no other one is stored.
//
// The SVGs are the Stack Identity logo and background StackKits renders on the
// node from the closed brand projection (resolvedplan.BrandProjection.LogoSVG
// and BackgroundSVG); this client never accepts a URL or a person-authored file.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"unicode/utf8"
)

// maxBrandingLogoSize bounds the uploaded logo and every image readback.
const maxBrandingLogoSize = 256 << 10

const brandingLogoFileName = "logo.svg"

// ErrInvalidBrandingLogo indicates a logo that is not a bounded SVG document.
var ErrInvalidBrandingLogo = errors.New("pocketid: branding logo is not an SVG document")

type brandingImage struct {
	put string
	get string
}

// brandingLogoImages are the application images the logo replaces: the light
// and dark login logo and the favicon.
var brandingLogoImages = []brandingImage{
	{put: "/api/admin/application-assets/logo?light=true", get: "/api/application-assets/logo?light=true&default=false"},
	{put: "/api/admin/application-assets/logo?light=false", get: "/api/application-assets/logo?light=false&default=false"},
	{put: "/api/admin/application-assets/favicon", get: "/api/application-assets/favicon?default=false"},
}

// brandingBackgroundImages is the picture behind the sign-in.
var brandingBackgroundImages = []brandingImage{
	{put: "/api/admin/application-assets/background", get: "/api/application-assets/background"},
}

func validateBrandingLogo(svg []byte) error {
	if len(svg) == 0 || len(svg) > maxBrandingLogoSize || !utf8.Valid(svg) ||
		!bytes.HasPrefix(svg, []byte("<svg ")) || !bytes.HasSuffix(bytes.TrimRight(svg, "\n"), []byte("</svg>")) {
		return ErrInvalidBrandingLogo
	}
	return nil
}

// ConfigureLogo sets svg as Pocket ID's light and dark login logo and its
// favicon under the configuration lock. Only images whose stored bytes differ
// are uploaded, and every upload is read back.
func (c *Client) ConfigureLogo(ctx context.Context, svg []byte) error {
	return c.configureImages(ctx, "logo", brandingLogoImages, svg)
}

// ConfigureBackground sets svg as the picture behind Pocket ID's sign-in.
func (c *Client) ConfigureBackground(ctx context.Context, svg []byte) error {
	return c.configureImages(ctx, "background", brandingBackgroundImages, svg)
}

func (c *Client) configureImages(ctx context.Context, what string, images []brandingImage, svg []byte) error {
	if err := validateBrandingLogo(svg); err != nil {
		return err
	}
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, image := range images {
		current, err := c.readApplicationImage(ctx, image.get)
		if err != nil {
			return fmt.Errorf("configure %s: %w", what, err)
		}
		if bytes.Equal(current, svg) {
			continue
		}
		if err := c.uploadApplicationImage(ctx, image.put, svg); err != nil {
			return fmt.Errorf("configure %s: %w", what, err)
		}
		readback, err := c.readApplicationImage(ctx, image.get)
		if err != nil {
			return fmt.Errorf("configure %s: %w", what, err)
		}
		if !bytes.Equal(readback, svg) {
			return fmt.Errorf("configure %s: %s: %w", what, image.get, ErrBrandingReadbackMismatch)
		}
	}
	return nil
}

// BrandingState is what Pocket ID shows now. The pictures are what it serves: a
// missing logo is nil, the favicon and the background are its own while nobody
// stored another one.
type BrandingState struct {
	AppName     string
	AccentColor string
	// Logo holds the light and the dark login logo and the favicon.
	Logo       [][]byte
	Background []byte
}

// DefaultAppName is the name Pocket ID carries until somebody gives it one.
const DefaultAppName = "Pocket ID"

// Untouched reports whether nobody has given Pocket ID a look of its own.
func (s BrandingState) Untouched() bool {
	return s.AppName == DefaultAppName && s.AccentColor == "" && s.Logo[0] == nil && s.Logo[1] == nil
}

// Branding reads the current look under the configuration lock.
func (c *Client) Branding(ctx context.Context) (BrandingState, error) {
	var state BrandingState
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return state, err
	}
	defer unlock()
	configuration, err := c.readApplicationConfiguration(ctx)
	if err != nil {
		return state, err
	}
	state.AppName = configuration["appName"]
	if state.AccentColor, err = appearancePrimary(configuration["appearance"]); err != nil {
		return state, err
	}
	for _, image := range brandingLogoImages {
		content, err := c.readApplicationImage(ctx, image.get)
		if err != nil {
			return state, fmt.Errorf("read logo: %w", err)
		}
		state.Logo = append(state.Logo, content)
	}
	if state.Background, err = c.readApplicationImage(ctx, brandingBackgroundImages[0].get); err != nil {
		return state, fmt.Errorf("read background: %w", err)
	}
	return state, nil
}

// readApplicationImage returns the stored image bytes, or nil when Pocket ID
// has no custom image (404). A body over maxBrandingLogoSize is returned
// truncated, so it never equals a valid logo.
func (c *Client) readApplicationImage(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if c.AdminToken != "" {
		req.Header.Set(apiKeyHeader, c.AdminToken)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBrandingLogoSize+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode/100 != 2 {
		return nil, &HTTPError{StatusCode: resp.StatusCode, Method: http.MethodGet, Path: path, Body: string(body)}
	}
	return body, nil
}

// uploadApplicationImage replaces one application image with content, sent as
// the multipart file logo.svg.
func (c *Client) uploadApplicationImage(ctx context.Context, path string, content []byte) error {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", brandingLogoFileName)
	if err != nil {
		return err
	}
	if _, err := part.Write(content); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.BaseURL+path, &body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	if c.AdminToken != "" {
		req.Header.Set(apiKeyHeader, c.AdminToken)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if resp.StatusCode/100 != 2 {
		return &HTTPError{StatusCode: resp.StatusCode, Method: http.MethodPut, Path: path, Body: string(respBody)}
	}
	return nil
}
