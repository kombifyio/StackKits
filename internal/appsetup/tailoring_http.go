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

	"github.com/kombifyio/stackkits/internal/engine"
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
	answer   *engine.AppModuleV3TailoringAnswer
	headers  map[string]string
	signedIn bool
	// refreshToken is what some applications want back to end the session.
	refreshToken string
}

func newTailoringSession(client *http.Client, baseURL string, answer *engine.AppModuleV3TailoringAnswer) *tailoringSession {
	session := &http.Client{Transport: &http.Transport{Proxy: nil}}
	if client != nil && client.Transport != nil {
		session.Transport = client.Transport
	}
	session.Timeout = tailoringCallTimeout
	session.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &tailoringSession{client: session, baseURL: baseURL, answer: answer}
}

type tailoringHTTPError struct {
	status int
	code   string // of an application that reports errors in its answer
	path   string
}

func (e *tailoringHTTPError) Error() string {
	if e.status == 0 {
		return "the application did not answer at " + e.path
	}
	if e.code != "" {
		return fmt.Sprintf("the application refused %s (code %s)", e.path, e.code)
	}
	return fmt.Sprintf("the application refused %s (HTTP %d)", e.path, e.status)
}

// call sends and reads JSON. An application that wraps its answers reports an
// error in the body, which counts the same as an HTTP status.
func (s *tailoringSession) call(ctx context.Context, method, apiPath string, query map[string]string, body, out any) error {
	var encoded []byte
	contentType := ""
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return errors.New("the settings could not be encoded")
		}
		contentType = "application/json"
	}
	data, err := s.send(ctx, method, apiPath, query, contentType, encoded)
	if err != nil {
		return err
	}
	return s.decode(apiPath, data, out)
}

// callRaw sends bytes as they are and reads the same answers as call.
func (s *tailoringSession) callRaw(ctx context.Context, method, apiPath string, body []byte) error {
	data, err := s.send(ctx, method, apiPath, nil, "application/octet-stream", body)
	if err != nil {
		return err
	}
	return s.decode(apiPath, data, nil)
}

func (s *tailoringSession) decode(apiPath string, data []byte, out any) (err error) {
	unknown := errors.New("the application answered " + apiPath + " in an unknown form")
	if s.answer != nil {
		var wrapped any
		if err := tailoringDecode(data, &wrapped); err != nil {
			return unknown
		}
		code, _ := tailoringField(wrapped, s.answer.CodeField).(json.Number)
		if code == "" {
			return unknown
		}
		if code != "0" {
			return &tailoringHTTPError{status: http.StatusOK, code: code.String(), path: apiPath}
		}
		if out == nil {
			return nil
		}
		if data, err = json.Marshal(tailoringField(wrapped, s.answer.DataField)); err != nil {
			return unknown
		}
	}
	if out == nil {
		return nil
	}
	if tailoringDecode(data, out) != nil {
		return unknown
	}
	return nil
}

// tailoringDecode keeps numbers as they came: a document goes back with them.
func tailoringDecode(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	return decoder.Decode(out)
}

func (s *tailoringSession) send(ctx context.Context, method, apiPath string, query map[string]string, contentType string, body []byte) ([]byte, error) {
	endpoint, err := tailoringEndpoint(s.baseURL, apiPath, query)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if contentType != "" {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, errors.New("the application has no plain local address")
	}
	request.Header.Set("Accept", "application/json, image/*")
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	for name, value := range s.headers {
		request.Header.Set(name, value)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, &tailoringHTTPError{path: apiPath}
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, tailoringResponseLimit+1))
	if err != nil {
		return nil, &tailoringHTTPError{path: apiPath}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &tailoringHTTPError{status: response.StatusCode, path: apiPath}
	}
	if len(data) > tailoringResponseLimit {
		return nil, errors.New("the application answered " + apiPath + " in an unknown form")
	}
	return data, nil
}
