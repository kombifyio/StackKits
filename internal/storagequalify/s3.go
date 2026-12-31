package storagequalify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// S3Encryption says who can read what lies in the bucket.
type S3Encryption string

// S3EncryptionOwnerClientSide is the only boundary a backup bucket is admitted
// with: the data is encrypted on the server before it leaves, with a key that
// only the owner holds. Encryption that the store does by itself may come on
// top of it and never replaces it.
const S3EncryptionOwnerClientSide S3Encryption = "owner-client-side"

// S3TargetConfig describes a bucket that is to take backups. It holds no
// secret: the keys of the store go to the probe, the key of the backup goes
// nowhere near this package.
type S3TargetConfig struct {
	// Endpoint is the address of the store, https://host[:port].
	Endpoint string
	// Region is the signing region. Empty means us-east-1, which is what most
	// compatible stores expect.
	Region string
	// Bucket is the one bucket the backup may use.
	Bucket string
	// Prefix is the part of the bucket the backup may use. It is required, so
	// that the keys of the store can be limited to it.
	Prefix string
	// WholeBucket admits an empty prefix, for a store that takes the copies of
	// this server already. A store that is newly chosen needs a prefix.
	WholeBucket bool
	// Encryption is who can read the data.
	Encryption S3Encryption
	// LocalTest admits plain HTTP, and only for a store on this very machine.
	LocalTest bool
}

// ErrS3ObjectNotFound is what an S3Probe returns from Get when there is no
// object under the key.
var ErrS3ObjectNotFound = errors.New("storagequalify: no object under this key")

// S3Probe writes, reads and deletes single objects of one bucket. QualifyS3
// calls it with one key only, the probe key it made up itself.
type S3Probe interface {
	Put(ctx context.Context, key string, body []byte) error
	// Get returns ErrS3ObjectNotFound when the key holds nothing.
	Get(ctx context.Context, key string) ([]byte, error)
	Delete(ctx context.Context, key string) error
}

// S3ProbeFolder is the folder below the prefix that probe objects live in.
// Nothing of a backup is ever written there.
const S3ProbeFolder = ".stackkit-qualify/"

const (
	s3ProbeSize       = 1024
	s3CleanupDeadline = 30 * time.Second
)

// S3Qualification is the result of QualifyS3. Only QualifyS3 can produce one
// that passed: the zero value, a value built by hand and a value read back
// from JSON all report Qualified() == false.
type S3Qualification struct {
	// Endpoint is scheme and host of the store.
	Endpoint string `json:"endpoint"`
	Bucket   string `json:"bucket"`
	// Prefix is the scope in its normal form, ending in a slash.
	Prefix string     `json:"prefix"`
	Reason ReasonCode `json:"reason"`
	Detail string     `json:"detail,omitempty"`
	// ProbeKey is the one object that was written, and ProbeSHA256 what it
	// held. Both are set once the round trip started.
	ProbeKey    string  `json:"probeKey,omitempty"`
	ProbeSHA256 string  `json:"probeSha256,omitempty"`
	Checks      []Check `json:"checks,omitempty"`

	passed bool
}

// Qualified reports whether the bucket passed the review and the round trip.
func (q S3Qualification) Qualified() bool {
	return q.passed && q.Reason == ReasonQualified
}

// MarshalJSON adds the verdict to the report.
func (q S3Qualification) MarshalJSON() ([]byte, error) {
	type report S3Qualification
	return json.Marshal(struct {
		Qualified bool `json:"qualified"`
		report
	}{q.Qualified(), report(q)})
}

func (q *S3Qualification) refuse(check string, reason ReasonCode, format string, args ...any) S3Qualification {
	detail := fmt.Sprintf(format, args...)
	q.Checks = append(q.Checks, Check{Name: check, Reason: reason, Detail: detail})
	q.Reason, q.Detail, q.passed = reason, detail, false
	return *q
}

func (q *S3Qualification) pass(check string) {
	q.Checks = append(q.Checks, Check{Name: check, Passed: true})
}

// Names of the checks of a bucket qualification.
const (
	CheckS3Transport  = "transport"
	CheckS3Scope      = "scope"
	CheckS3Encryption = "encryption"
	CheckS3Write      = "probe-write"
	CheckS3Read       = "probe-read"
	CheckS3Checksum   = "probe-checksum"
	CheckS3Cleanup    = "probe-cleanup"
)

// s3Target is a config that passed the review, in the form requests use.
type s3Target struct {
	endpoint *url.URL
	region   string
	bucket   string
	prefix   string
}

var s3BucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// reviewS3Target checks transport, scope and the encryption boundary. It
// touches no network.
func reviewS3Target(cfg S3TargetConfig, q *S3Qualification) (s3Target, bool) {
	q.Bucket = strings.TrimSpace(cfg.Bucket)

	endpoint, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	switch {
	case err != nil || endpoint.Hostname() == "":
		q.refuse(CheckS3Transport, ReasonS3Endpoint, "the endpoint is not an address of the form https://host")
		return s3Target{}, false
	case endpoint.User != nil:
		q.refuse(CheckS3Transport, ReasonS3Endpoint, "the endpoint carries a login; keys do not belong in an address")
		return s3Target{}, false
	case endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/"):
		q.refuse(CheckS3Transport, ReasonS3Endpoint, "the endpoint is scheme and host only; bucket and prefix are given separately")
		return s3Target{}, false
	}
	endpoint.Scheme = strings.ToLower(endpoint.Scheme)
	endpoint.Host = strings.ToLower(endpoint.Host)
	endpoint.Path = ""
	q.Endpoint = endpoint.Scheme + "://" + endpoint.Host
	switch endpoint.Scheme {
	case "https":
	case "http":
		if !cfg.LocalTest || !loopbackHost(endpoint.Hostname()) {
			q.refuse(CheckS3Transport, ReasonS3NotTLS, "backups travel over TLS; plain HTTP is admitted only for a test store on this machine that is marked as one")
			return s3Target{}, false
		}
	default:
		q.refuse(CheckS3Transport, ReasonS3NotTLS, "%q is not a transport a backup bucket is reached over", endpoint.Scheme)
		return s3Target{}, false
	}
	q.pass(CheckS3Transport)

	if !s3BucketName.MatchString(q.Bucket) || strings.Contains(q.Bucket, "..") {
		q.refuse(CheckS3Scope, ReasonS3Scope, "one bucket has to be named, in lower case")
		return s3Target{}, false
	}
	prefix, ok := normalPrefix(cfg.Prefix)
	if !ok && (!cfg.WholeBucket || cfg.Prefix != "") {
		q.refuse(CheckS3Scope, ReasonS3Scope, "a prefix inside the bucket has to be named, without empty or dotted parts")
		return s3Target{}, false
	}
	q.Prefix = prefix
	q.pass(CheckS3Scope)

	if cfg.Encryption != S3EncryptionOwnerClientSide {
		q.refuse(CheckS3Encryption, ReasonS3Encryption, "a backup bucket is used only with data encrypted on the server under the owner's key; %q leaves the key or the data with someone else", cfg.Encryption)
		return s3Target{}, false
	}
	q.pass(CheckS3Encryption)

	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	return s3Target{endpoint: endpoint, region: region, bucket: q.Bucket, prefix: prefix}, true
}

// normalPrefix returns the prefix with exactly one trailing slash, or false
// when it names the whole bucket or steps outside itself.
func normalPrefix(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "/") {
		return "", false
	}
	trimmed := strings.TrimSuffix(raw, "/")
	for _, part := range strings.Split(trimmed, "/") {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
		for _, r := range part {
			if r < 0x20 || r == 0x7f {
				return "", false
			}
		}
	}
	return trimmed + "/", true
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.Unmap().IsLoopback()
}

// QualifyS3 decides whether a bucket may take backups. It first reviews the
// config: TLS, one bucket and a prefix, and the owner-only encryption
// boundary. Then it proves that the keys work inside that scope by writing one
// object of random bytes under a key of its own, reading it back, comparing
// the SHA-256, deleting it and checking that it is gone.
//
// The proof never lists, reads, overwrites or deletes anything else: the probe
// key lies in S3ProbeFolder below the prefix and carries a random name. The
// probe object is random data, so the round trip neither needs nor sees the
// owner's backup key. A write, read, checksum or cleanup that fails is a
// refusal, and after a failed step the probe object is still removed where
// that is possible.
func QualifyS3(ctx context.Context, cfg S3TargetConfig, probe S3Probe) S3Qualification {
	var q S3Qualification
	target, ok := reviewS3Target(cfg, &q)
	if !ok {
		return q
	}
	return roundTripS3(ctx, target, probe, &q)
}

func roundTripS3(ctx context.Context, target s3Target, probe S3Probe, q *S3Qualification) S3Qualification {
	if probe == nil {
		return q.refuse(CheckS3Write, ReasonProbeMissing, "the bucket was not tried")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	random := make([]byte, 16+s3ProbeSize)
	if _, err := rand.Read(random); err != nil {
		return q.refuse(CheckS3Write, ReasonS3ProbeEntropy, "no random bytes for the probe object: %v", err)
	}
	key := target.prefix + S3ProbeFolder + hex.EncodeToString(random[:16]) + ".probe"
	if !probeKeyInScope(target.prefix, key) {
		return q.refuse(CheckS3Write, ReasonS3ProbeOutsideName, "the probe key left its folder")
	}
	body := random[16:]
	sum := sha256.Sum256(body)
	q.ProbeKey, q.ProbeSHA256 = key, hex.EncodeToString(sum[:])

	// The object is removed even when the caller gives up meanwhile.
	remove := func() error {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3CleanupDeadline)
		defer cancel()
		if err := probe.Delete(cleanup, key); err != nil {
			return fmt.Errorf("delete: %w", err)
		}
		left, err := probe.Get(cleanup, key)
		switch {
		case errors.Is(err, ErrS3ObjectNotFound):
			return nil
		case err != nil:
			return fmt.Errorf("check after delete: %w", err)
		default:
			return fmt.Errorf("the object is still there after its delete (%d bytes)", len(left))
		}
	}
	leftover := func() string {
		if err := remove(); err != nil {
			return fmt.Sprintf("; the probe object %s could not be removed either: %v", key, err)
		}
		return ""
	}

	if err := probe.Put(ctx, key, bytes.Clone(body)); err != nil {
		// A write that failed may still have left something behind.
		_ = remove()
		return q.refuse(CheckS3Write, ReasonS3ProbeWrite, "the probe object could not be written: %v", err)
	}
	q.pass(CheckS3Write)

	got, err := probe.Get(ctx, key)
	if err != nil {
		return q.refuse(CheckS3Read, ReasonS3ProbeRead, "the probe object could not be read back: %v%s", err, leftover())
	}
	q.pass(CheckS3Read)

	if gotSum := sha256.Sum256(got); gotSum != sum {
		return q.refuse(CheckS3Checksum, ReasonS3ProbeMismatch, "the store returned %d bytes with SHA-256 %s, written were %d bytes with %s%s",
			len(got), hex.EncodeToString(gotSum[:]), len(body), q.ProbeSHA256, leftover())
	}
	q.pass(CheckS3Checksum)

	if err := remove(); err != nil {
		return q.refuse(CheckS3Cleanup, ReasonS3ProbeCleanup, "the probe object %s could not be removed: %v", key, err)
	}
	q.pass(CheckS3Cleanup)

	q.Reason, q.Detail, q.passed = ReasonQualified, "", true
	return *q
}

// probeKeyInScope reports whether key is a single object directly inside the
// probe folder of the prefix.
func probeKeyInScope(prefix, key string) bool {
	name, ok := strings.CutPrefix(key, prefix+S3ProbeFolder)
	return ok && name != "" && !strings.ContainsAny(name, "/\\") && !strings.Contains(name, "..")
}
