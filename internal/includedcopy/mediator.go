package includedcopy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5" // #nosec G501 -- the S3 protocol names an object's version by it; nothing trusts it.
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kombifyio/stackkits/internal/hostdrive"
)

const (
	methodList = "LIST"

	// Kopia writes packs of about 25 MB; its largest indexes stay far below this.
	objectLimit = 256 << 20
	// heldObjects bounds the memory: only one object is sent at a time.
	heldObjects = 3
)

// storePauses lets one lost answer pass without ending a copy that takes hours.
var storePauses = []time.Duration{2 * time.Second, 15 * time.Second}

// Mediator is the store as Kopia sees it, on the loopback address of this server
// for as long as one step runs. Every object it takes passes
// hostdrive.IncludedOffsite.StoreChunk; there is no other way to write.
type Mediator struct {
	client            *Client
	bucket            string
	copies, clean     hostdrive.IncludedOffsite
	copyKey, cleanKey string
	secret            string
	server            *http.Server
	listener          net.Listener
	stop              context.CancelFunc
	running           context.Context
	slots             chan struct{}
	mu                sync.Mutex
	parts             map[string]*upload
}

type upload struct {
	object string
	parts  map[int][]byte
	size   int64
}

// Serve starts the mediator for the objects of bucket.
func (c *Client) Serve(bucket string) (*Mediator, error) {
	keys := make([]string, 3)
	for index := range keys {
		random := make([]byte, 24)
		if _, err := rand.Read(random); err != nil {
			return nil, errors.New("the included copy cannot draw its local keys")
		}
		keys[index] = hex.EncodeToString(random)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("the included copy has no local address: %w", err)
	}
	running, stop := context.WithCancel(context.Background())
	m := &Mediator{client: c, bucket: bucket, copies: c.Offsite(), clean: c.maintenance(), copyKey: keys[0], cleanKey: keys[1], secret: keys[2],
		listener: listener, stop: stop, running: running, slots: make(chan struct{}, heldObjects), parts: map[string]*upload{}}
	m.server = &http.Server{Handler: m, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = m.server.Serve(listener) }()
	return m, nil
}

// Store is store with this mediator in front of it.
func (m *Mediator) Store(store hostdrive.OffsiteStore) hostdrive.OffsiteStore {
	store.Endpoint, store.Loopback = m.listener.Addr().String(), true
	store.AccessKeyID, store.MaintenanceKeyID, store.SecretAccessKey = m.copyKey, m.cleanKey, m.secret
	return store
}

// Close ends the mediator and every write it still holds.
func (m *Mediator) Close() {
	m.stop()
	_ = m.server.Close()
	// An object that was being sent is settled before the lease is given back.
	m.client.writing.Lock()
	defer m.client.writing.Unlock()
}

func (m *Mediator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	included, known := m.caller(r)
	if !known {
		refuse(w, http.StatusForbidden, "AccessDenied", "the local key is not valid")
		return
	}
	bucket, object, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != m.bucket {
		refuse(w, http.StatusForbidden, "AccessDenied", "the included copy has one store")
		return
	}
	query := r.URL.Query()
	switch {
	case object == "":
		m.serveBucket(w, r)
	case r.Method == http.MethodGet && len(query) == 0, r.Method == http.MethodHead:
		m.pass(w, r, r.Method, object, nil)
	case r.Method == http.MethodPut && query.Get("uploadId") == "" && r.Header.Get("X-Amz-Copy-Source") == "":
		m.putObject(w, r, included, object)
	case r.Method == http.MethodPost && query.Has("uploads"):
		m.beginUpload(w, r, object)
	case r.Method == http.MethodPut && r.Header.Get("X-Amz-Copy-Source") == "":
		m.putPart(w, r, object, query.Get("uploadId"), query.Get("partNumber"))
	case r.Method == http.MethodPost && query.Get("uploadId") != "":
		m.finishUpload(w, r, included, object, query.Get("uploadId"))
	case r.Method == http.MethodDelete && query.Get("uploadId") != "":
		m.takeUpload(object, query.Get("uploadId"))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodDelete && len(query) == 0:
		if err := m.client.remove(r.Context(), object); err != nil {
			refuse(w, http.StatusForbidden, "AccessDenied", err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		refuse(w, http.StatusNotImplemented, "NotImplemented", "the included copy does not need this")
	}
}

// caller tells a copy from a clean-up by the local key that signed the request.
// The keys are random, live for one step and never leave this server.
func (m *Mediator) caller(r *http.Request) (hostdrive.IncludedOffsite, bool) {
	_, credential, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
	key, _, _ := strings.Cut(credential, "/")
	switch {
	case subtle.ConstantTimeCompare([]byte(key), []byte(m.copyKey)) == 1:
		return m.copies, true
	case subtle.ConstantTimeCompare([]byte(key), []byte(m.cleanKey)) == 1:
		return m.clean, true
	}
	return hostdrive.IncludedOffsite{}, false
}

func (m *Mediator) serveBucket(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	switch {
	case r.Method == http.MethodHead:
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet && query.Has("location"):
		writeXML(w, struct {
			XMLName xml.Name `xml:"LocationConstraint"`
		}{})
	case r.Method == http.MethodGet && query.Get("list-type") == "2":
		named := map[string]string{}
		for name := range query {
			named[name] = query.Get(name)
		}
		m.pass(w, r, methodList, "", named)
	default:
		refuse(w, http.StatusNotImplemented, "NotImplemented", "the included copy does not need this")
	}
}

func (m *Mediator) pass(w http.ResponseWriter, r *http.Request, method, object string, query map[string]string) {
	response, err := m.client.read(r.Context(), method, object, query, r.Header)
	if err != nil {
		refuse(w, http.StatusServiceUnavailable, "ServiceUnavailable", "the off-site store could not be read")
		return
	}
	defer func() { _ = response.Body.Close() }()
	for _, name := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Etag", "Last-Modified"} {
		if value := response.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (m *Mediator) putObject(w http.ResponseWriter, r *http.Request, included hostdrive.IncludedOffsite, object string) {
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	case <-r.Context().Done():
		return
	}
	body, err := objectBody(r, objectLimit)
	if err != nil {
		refuse(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	if !m.store(w, included, object, body) {
		return
	}
	w.Header().Set("Etag", etag(body))
	w.WriteHeader(http.StatusOK)
}

// store sends one whole object. It goes on when Kopia hangs up, because a write
// that has begun is settled in any case.
func (m *Mediator) store(w http.ResponseWriter, included hostdrive.IncludedOffsite, object string, body []byte) bool {
	// Once an object of the copies was refused the copy cannot finish, so
	// nothing more of it is stored. A clean-up has its own room.
	err := error(nil)
	if !included.Maintenance {
		err = m.client.Refused()
	}
	if err == nil {
		_, err = included.StoreChunk(m.running, object, body)
		for _, pause := range storePauses {
			if !errors.Is(err, hostdrive.ErrOffsiteUnverified) {
				break
			}
			select {
			case <-m.running.Done():
			case <-time.After(pause):
				_, err = included.StoreChunk(m.running, object, body)
			}
		}
		if err != nil && !included.Maintenance && m.running.Err() == nil {
			m.client.refuse(err)
		}
	}
	if err != nil {
		refuse(w, http.StatusForbidden, "AccessDenied", err.Error())
		return false
	}
	return true
}

// A larger object arrives in parts. They are put together here, so that the
// store sees one write of a size that was reserved.
func (m *Mediator) beginUpload(w http.ResponseWriter, r *http.Request, object string) {
	select {
	case m.slots <- struct{}{}:
	case <-r.Context().Done():
		return
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		<-m.slots
		refuse(w, http.StatusInternalServerError, "InternalError", "no upload id")
		return
	}
	id := hex.EncodeToString(random)
	m.mu.Lock()
	m.parts[id] = &upload{object: object, parts: map[int][]byte{}}
	m.mu.Unlock()
	writeXML(w, struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		Bucket   string
		Key      string
		UploadID string `xml:"UploadId"`
	}{Bucket: m.bucket, Key: object, UploadID: id})
}

func (m *Mediator) putPart(w http.ResponseWriter, r *http.Request, object, id, number string) {
	part, err := strconv.Atoi(number)
	if err != nil || part < 1 || part > 10000 {
		refuse(w, http.StatusBadRequest, "InvalidPart", "the part has no number")
		return
	}
	body, err := objectBody(r, objectLimit)
	if err != nil {
		refuse(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	held := m.parts[id]
	if held == nil || held.object != object {
		refuse(w, http.StatusNotFound, "NoSuchUpload", "the upload is not open")
		return
	}
	size := held.size - int64(len(held.parts[part])) + int64(len(body))
	if size > objectLimit {
		refuse(w, http.StatusBadRequest, "EntityTooLarge", "the object is larger than a copy needs")
		return
	}
	held.parts[part], held.size = body, size
	w.Header().Set("Etag", etag(body))
	w.WriteHeader(http.StatusOK)
}

func (m *Mediator) takeUpload(object, id string) *upload {
	m.mu.Lock()
	defer m.mu.Unlock()
	held := m.parts[id]
	if held == nil || held.object != object {
		return nil
	}
	delete(m.parts, id)
	<-m.slots
	return held
}

func (m *Mediator) finishUpload(w http.ResponseWriter, r *http.Request, included hostdrive.IncludedOffsite, object, id string) {
	var finish struct {
		Parts []struct {
			PartNumber int
			ETag       string
		} `xml:"Part"`
	}
	raw, err := objectBody(r, 1<<20)
	if err == nil {
		err = xml.Unmarshal(raw, &finish)
	}
	held := m.takeUpload(object, id)
	if held == nil {
		refuse(w, http.StatusNotFound, "NoSuchUpload", "the upload is not open")
		return
	}
	if err != nil || len(finish.Parts) == 0 || len(finish.Parts) != len(held.parts) {
		refuse(w, http.StatusBadRequest, "InvalidPart", "the upload is not complete")
		return
	}
	body := make([]byte, 0, held.size)
	for index, part := range finish.Parts {
		content, there := held.parts[part.PartNumber]
		if !there || index > 0 && part.PartNumber <= finish.Parts[index-1].PartNumber || strings.Trim(part.ETag, `"`) != strings.Trim(etag(content), `"`) {
			refuse(w, http.StatusBadRequest, "InvalidPart", "the upload is not complete")
			return
		}
		body = append(body, content...)
		held.parts[part.PartNumber] = nil
	}
	if !m.store(w, included, object, body) {
		return
	}
	writeXML(w, struct {
		XMLName xml.Name `xml:"CompleteMultipartUploadResult"`
		Bucket  string
		Key     string
		ETag    string
	}{Bucket: m.bucket, Key: object, ETag: etag(body)})
}

// objectBody reads what a request stores. Without TLS the client sends the
// content in signed chunks; their frame is taken off here.
func objectBody(r *http.Request, limit int64) ([]byte, error) {
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || int64(len(body)) > limit || r.ContentLength >= 0 && int64(len(body)) != r.ContentLength {
			return nil, errors.New("the object did not arrive completely")
		}
		return body, nil
	}
	size, err := strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64)
	if err != nil || size < 0 || size > limit {
		return nil, errors.New("the object names no usable length")
	}
	body, frames := make([]byte, 0, size), bufio.NewReader(r.Body)
	for {
		line, err := frames.ReadSlice('\n')
		if err != nil {
			return nil, errors.New("the object did not arrive completely")
		}
		length, _, _ := bytes.Cut(bytes.TrimSpace(line), []byte(";"))
		chunk, err := strconv.ParseInt(string(length), 16, 64)
		if err != nil || chunk < 0 || chunk > size-int64(len(body)) {
			return nil, errors.New("the object is not framed as announced")
		}
		if chunk == 0 {
			break
		}
		start := len(body)
		body = slices.Grow(body, int(chunk))[:start+int(chunk)]
		if _, err := io.ReadFull(frames, body[start:]); err != nil {
			return nil, errors.New("the object did not arrive completely")
		}
		if end, err := frames.ReadSlice('\n'); err != nil || len(bytes.TrimSpace(end)) != 0 {
			return nil, errors.New("the object is not framed as announced")
		}
	}
	if int64(len(body)) != size {
		return nil, errors.New("the object did not arrive completely")
	}
	return body, nil
}

func etag(body []byte) string {
	sum := md5.Sum(body) // #nosec G401 -- see the import.
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

func writeXML(w http.ResponseWriter, value any) {
	raw, err := xml.Marshal(value)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write(append([]byte(xml.Header), raw...))
}

func refuse(w http.ResponseWriter, status int, code, message string) {
	raw, _ := xml.Marshal(struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
		Message string
	}{Code: code, Message: message})
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}
