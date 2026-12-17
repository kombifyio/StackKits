package pocketid

// Login logo and favicon (Pocket ID v3.0.0 application assets):
//
//   - PUT /api/admin/application-assets/logo?light=true|false and
//     PUT /api/admin/application-assets/favicon take a multipart "file"; the file
//     name's extension selects the type. An SVG is stored unchanged: metadata
//     stripping only rewrites JPEG, PNG and WebP.
//   - GET /api/application-assets/logo?light=...&default=false returns the
//     stored bytes, or 404 when no custom logo is set (default=true would fall
//     back to the bundled Pocket ID logo). The favicon has no bundled default.
//
// The SVG is the Stack Identity logo StackKits renders on the node from the
// closed brand projection (resolvedplan.BrandProjection.LogoSVG); this client
// never accepts a URL or a person-authored file.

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
	if err := validateBrandingLogo(svg); err != nil {
		return err
	}
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, image := range brandingLogoImages {
		current, err := c.readApplicationImage(ctx, image.get)
		if err != nil {
			return fmt.Errorf("configure logo: %w", err)
		}
		if bytes.Equal(current, svg) {
			continue
		}
		if err := c.uploadApplicationImage(ctx, image.put, svg); err != nil {
			return fmt.Errorf("configure logo: %w", err)
		}
		readback, err := c.readApplicationImage(ctx, image.get)
		if err != nil {
			return fmt.Errorf("configure logo: %w", err)
		}
		if !bytes.Equal(readback, svg) {
			return fmt.Errorf("configure logo: %s: %w", image.get, ErrBrandingReadbackMismatch)
		}
	}
	return nil
}

// VerifyLogo reads the light and dark login logo and the favicon under the
// configuration lock and returns ErrBrandingReadbackMismatch when one of them
// is not svg.
func (c *Client) VerifyLogo(ctx context.Context, svg []byte) error {
	if err := validateBrandingLogo(svg); err != nil {
		return err
	}
	unlock, err := c.lockConfiguration(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	for _, image := range brandingLogoImages {
		actual, err := c.readApplicationImage(ctx, image.get)
		if err != nil {
			return fmt.Errorf("verify logo: %w", err)
		}
		if !bytes.Equal(actual, svg) {
			return fmt.Errorf("verify logo: %s: %w", image.get, ErrBrandingReadbackMismatch)
		}
	}
	return nil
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
