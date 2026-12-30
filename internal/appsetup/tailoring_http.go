package appsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	tailoringResponseLimit = 4 << 20
	tailoringCallTimeout   = 20 * time.Second
)

// tailoringSession speaks JSON with one application on this server. It keeps
// the admitted transport of the setup adapter, follows no redirect and puts
// neither an answer nor a sent value into an error.
type tailoringSession struct {
	client   *http.Client
	baseURL  string
	headers  map[string]string
	signedIn bool
}

func newTailoringSession(client *http.Client, baseURL string) *tailoringSession {
	session := &http.Client{Transport: &http.Transport{Proxy: nil}}
	if client != nil && client.Transport != nil {
		session.Transport = client.Transport
	}
	session.Timeout = tailoringCallTimeout
	session.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &tailoringSession{client: session, baseURL: baseURL}
}

type tailoringHTTPError struct {
	status int
	path   string
}

func (e *tailoringHTTPError) Error() string {
	if e.status == 0 {
		return "the application did not answer at " + e.path
	}
	return fmt.Sprintf("the application refused %s (HTTP %d)", e.path, e.status)
}

func (s *tailoringSession) call(ctx context.Context, method, apiPath string, query map[string]string, body, out any) error {
	endpoint, err := tailoringEndpoint(s.baseURL, apiPath, query)
	if err != nil {
		return err
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return errors.New("the settings could not be encoded")
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return errors.New("the application has no plain local address")
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for name, value := range s.headers {
		request.Header.Set(name, value)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return &tailoringHTTPError{path: apiPath}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, tailoringResponseLimit+1))
	if err != nil {
		return &tailoringHTTPError{path: apiPath}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return &tailoringHTTPError{status: response.StatusCode, path: apiPath}
	}
	if out == nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber() // A document goes back with the numbers it came with.
	if len(data) > tailoringResponseLimit || decoder.Decode(out) != nil {
		return errors.New("the application answered " + apiPath + " in an unknown form")
	}
	return nil
}
