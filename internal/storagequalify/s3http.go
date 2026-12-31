package storagequalify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// S3Credentials are the keys of the store. They are used to sign requests and
// appear in no result, log line or error of this package.
type S3Credentials struct {
	AccessKeyID     string `json:"-"`
	SecretAccessKey string `json:"-"`
	// SessionToken is set for temporary keys only.
	SessionToken string `json:"-"`
}

const (
	s3HTTPTimeout = 30 * time.Second
	// s3MaxProbeRead bounds what is read back, so a store that answers with
	// something else cannot fill the memory.
	s3MaxProbeRead = 1 << 20
	s3ErrorExcerpt = 4096
)

// HTTPS3Probe is the S3Probe that talks to a store itself: path-style
// requests, signed with AWS Signature Version 4. It serves keys inside the
// prefix of its config and refuses every other key.
type HTTPS3Probe struct {
	target s3Target
	keys   S3Credentials
	client *http.Client
	now    func() time.Time
}

// NewHTTPS3Probe returns a probe for the bucket of cfg, or the refusal the
// review of cfg ends in. A nil client means one with a timeout. The client is
// copied and its copy follows no redirect, so a signed request never goes to
// another host or down to plain HTTP; a client that does not verify
// certificates is refused.
func NewHTTPS3Probe(cfg S3TargetConfig, keys S3Credentials, client *http.Client) (*HTTPS3Probe, S3Qualification) {
	var q S3Qualification
	target, ok := reviewS3Target(cfg, &q)
	if !ok {
		return nil, q
	}
	probe, err := newHTTPS3Probe(target, keys, client)
	if err != nil {
		return nil, q.refuse(CheckS3Transport, ReasonS3NotTLS, "%v", err)
	}
	return probe, q
}

func newHTTPS3Probe(target s3Target, keys S3Credentials, client *http.Client) (*HTTPS3Probe, error) {
	if keys.AccessKeyID == "" || keys.SecretAccessKey == "" {
		return nil, errors.New("the keys of the store are missing")
	}
	own := http.Client{Timeout: s3HTTPTimeout}
	if client != nil {
		own = *client
		if own.Timeout <= 0 {
			own.Timeout = s3HTTPTimeout
		}
	}
	if transport, ok := own.Transport.(*http.Transport); ok && transport != nil &&
		transport.TLSClientConfig != nil && transport.TLSClientConfig.InsecureSkipVerify {
		return nil, errors.New("the HTTP client does not verify certificates")
	}
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HTTPS3Probe{target: target, keys: keys, client: &own, now: time.Now}, nil
}

// QualifyS3HTTP qualifies the bucket of cfg with a probe built from that same
// config, so what is reviewed and what is tried cannot differ.
func QualifyS3HTTP(ctx context.Context, cfg S3TargetConfig, keys S3Credentials, client *http.Client) S3Qualification {
	var q S3Qualification
	target, ok := reviewS3Target(cfg, &q)
	if !ok {
		return q
	}
	probe, err := newHTTPS3Probe(target, keys, client)
	if err != nil {
		return q.refuse(CheckS3Transport, ReasonS3NotTLS, "%v", err)
	}
	return roundTripS3(ctx, target, probe, &q)
}

// Put writes one object.
func (p *HTTPS3Probe) Put(ctx context.Context, key string, body []byte) error {
	response, err := p.do(ctx, http.MethodPut, key, body)
	if err != nil {
		return err
	}
	defer drain(response)
	switch response.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	default:
		return statusError(response)
	}
}

// Get reads one object, or returns ErrS3ObjectNotFound.
func (p *HTTPS3Probe) Get(ctx context.Context, key string) ([]byte, error) {
	response, err := p.do(ctx, http.MethodGet, key, nil)
	if err != nil {
		return nil, err
	}
	defer drain(response)
	switch response.StatusCode {
	case http.StatusOK:
		body, err := io.ReadAll(io.LimitReader(response.Body, s3MaxProbeRead+1))
		if err != nil {
			return nil, fmt.Errorf("reading the object: %w", err)
		}
		if len(body) > s3MaxProbeRead {
			return nil, fmt.Errorf("the object is larger than %d bytes", s3MaxProbeRead)
		}
		return body, nil
	case http.StatusNotFound:
		return nil, ErrS3ObjectNotFound
	default:
		return nil, statusError(response)
	}
}

// Delete removes one object. A store that reports the object as already gone
// is taken at its word; QualifyS3 reads the key again afterwards.
func (p *HTTPS3Probe) Delete(ctx context.Context, key string) error {
	response, err := p.do(ctx, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	defer drain(response)
	switch response.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return statusError(response)
	}
}

func (p *HTTPS3Probe) do(ctx context.Context, method, key string, body []byte) (*http.Response, error) {
	if !strings.HasPrefix(key, p.target.prefix) || len(key) == len(p.target.prefix) || strings.Contains(key, "/../") {
		return nil, fmt.Errorf("key %q lies outside the prefix %q", key, p.target.prefix)
	}
	plain := "/" + p.target.bucket + "/" + key
	address := url.URL{Scheme: p.target.endpoint.Scheme, Host: p.target.endpoint.Host, Path: plain, RawPath: s3EscapePath(plain)}
	request, err := http.NewRequestWithContext(ctx, method, address.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("building the request: %w", err)
	}
	request.ContentLength = int64(len(body))
	p.sign(request, body)
	response, err := p.client.Do(request)
	if err != nil {
		if wrapped := (*url.Error)(nil); errors.As(err, &wrapped) {
			err = wrapped.Err // without the address of the object
		}
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	return response, nil
}

// sign adds an AWS Signature Version 4 for the service s3. Host, date, payload
// hash and, where there is one, the session token are signed.
func (p *HTTPS3Probe) sign(request *http.Request, body []byte) {
	at := p.now().UTC()
	stamp, day := at.Format("20060102T150405Z"), at.Format("20060102")
	payload := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(payload[:])

	request.Header.Set("X-Amz-Date", stamp)
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)
	names := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	values := map[string]string{"host": request.URL.Host, "x-amz-content-sha256": payloadHash, "x-amz-date": stamp}
	if p.keys.SessionToken != "" {
		request.Header.Set("X-Amz-Security-Token", p.keys.SessionToken)
		names = append(names, "x-amz-security-token")
		values["x-amz-security-token"] = p.keys.SessionToken
	}
	var headers strings.Builder
	for _, name := range names {
		headers.WriteString(name + ":" + strings.TrimSpace(values[name]) + "\n")
	}
	signed := strings.Join(names, ";")

	canonical := strings.Join([]string{request.Method, request.URL.EscapedPath(), request.URL.RawQuery, headers.String(), signed, payloadHash}, "\n")
	canonicalHash := sha256.Sum256([]byte(canonical))
	scope := day + "/" + p.target.region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(canonicalHash[:])

	key := hmacSHA256([]byte("AWS4"+p.keys.SecretAccessKey), day)
	for _, part := range []string{p.target.region, "s3", "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	request.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+p.keys.AccessKeyID+"/"+scope+
		", SignedHeaders="+signed+", Signature="+hex.EncodeToString(hmacSHA256(key, toSign)))
}

func hmacSHA256(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}

// s3EscapePath escapes a path the way the signature expects it: every byte but
// letters, digits, '-', '.', '_', '~' and the slashes between its parts.
func s3EscapePath(path string) string {
	const upperHex = "0123456789ABCDEF"
	var escaped strings.Builder
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '~', c == '/':
			escaped.WriteByte(c)
		default:
			escaped.WriteByte('%')
			escaped.WriteByte(upperHex[c>>4])
			escaped.WriteByte(upperHex[c&15])
		}
	}
	return escaped.String()
}

func drain(response *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, s3MaxProbeRead))
	_ = response.Body.Close()
}

var s3ErrorCode = regexp.MustCompile(`<Code>([A-Za-z0-9]{1,64})</Code>`)

// statusError names the status and the error code of the store. The rest of
// the answer is left out: stores repeat the access key and the path in it.
func statusError(response *http.Response) error {
	excerpt, _ := io.ReadAll(io.LimitReader(response.Body, s3ErrorExcerpt))
	if code := s3ErrorCode.FindSubmatch(excerpt); code != nil {
		return fmt.Errorf("the store answered %s: %s", response.Status, code[1])
	}
	return fmt.Errorf("the store answered %s", response.Status)
}
