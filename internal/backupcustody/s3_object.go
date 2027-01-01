package backupcustody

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
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/backupexec"
	"github.com/kombifyio/stackkits/internal/includedcopy"
)

// PutS3TargetObject stores one already encrypted object below the bound
// target's prefix with a single SigV4-signed PUT, for artifacts that must be
// readable without the Kopia repository: the identity recovery set needs only
// the Owner's recovery key, never the repository passphrase held on the lost
// host. Kopia blob IDs are lower-case, so a name that starts with an
// upper-case letter is never listed or collected by Kopia maintenance. It
// returns the s3://bucket/key location.
func PutS3TargetObject(ctx context.Context, workspace string, authority S3TargetAuthority, name string, body []byte) (string, error) {
	material, err := LoadS3Target(workspace, authority)
	defer Clear(material.Passphrase)
	if err != nil {
		return "", err
	}
	return putS3Object(ctx, material, name, body)
}

// PutAttachedTargetObject stores one already encrypted object in the store
// attached to this server, for the same purpose as PutS3TargetObject.
func PutAttachedTargetObject(ctx context.Context, workspace, name string, body []byte) (string, error) {
	attached, err := LoadAttachedS3Target(workspace)
	if err != nil {
		return "", err
	}
	defer Clear(attached.Material.Passphrase)
	if len(attached.Material.Passphrase) == 0 {
		_, passphrase, err := Load(workspace)
		if err != nil {
			return "", err
		}
		attached.Material.Passphrase = passphrase
		defer Clear(passphrase)
	}
	return putS3Object(ctx, attached.Material, name, body)
}

// PutTargetObject stores one already encrypted object in exactly this store,
// also when another one was attached meanwhile. The material needs no passphrase.
func PutTargetObject(ctx context.Context, material S3TargetMaterial, name string, body []byte) error {
	if len(material.Passphrase) == 0 {
		material.Passphrase = []byte("none") // only its form is checked
	}
	_, err := putS3Object(ctx, material, name, body)
	return err
}

// GetTargetObject reads one object that PutS3TargetObject or
// PutAttachedTargetObject stored, or returns ErrMissing. The material needs no
// passphrase: the object is what a reader without one starts with.
func GetTargetObject(ctx context.Context, material S3TargetMaterial, name string, maxBytes int64) ([]byte, error) {
	if len(material.Passphrase) == 0 {
		material.Passphrase = []byte("none") // only its form is checked
	}
	repository, key, err := targetObject(material, name)
	if err != nil {
		return nil, err
	}
	if included, err := material.IncludedCopy("", ""); err != nil {
		return nil, err
	} else if included != nil {
		body, err := included.Get(ctx, key, maxBytes)
		if errors.Is(err, includedcopy.ErrMissing) {
			return nil, ErrMissing
		}
		return body, err
	}
	request, err := signedS3Request(ctx, http.MethodGet, repository, key, nil, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	response, err := s3ObjectClient().Do(request)
	if err != nil {
		return nil, errors.New("backupcustody: the backup target did not answer")
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrMissing
	default:
		return nil, fmt.Errorf("backupcustody: the backup target refused to read the object (HTTP %d)", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil || int64(len(body)) > maxBytes {
		return nil, errors.New("backupcustody: the object could not be read completely")
	}
	return body, nil
}

func s3ObjectClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func targetObject(material S3TargetMaterial, name string) (backupexec.S3Repository, string, error) {
	if name == "" || name[0] < 'A' || name[0] > 'Z' || strings.Contains(name, "..") || strings.ContainsAny(name, "\\\r\n\x00") {
		return backupexec.S3Repository{}, "", errors.New("backupcustody: invalid object name")
	}
	repository, err := backupexec.CanonicalS3Repository(material.repository(), material.Passphrase)
	return repository, material.Prefix + name, err
}

func putS3Object(ctx context.Context, material S3TargetMaterial, name string, body []byte) (string, error) {
	repository, key, err := targetObject(material, name)
	if err != nil {
		return "", err
	}
	if included, err := material.IncludedCopy("", ""); err != nil {
		return "", err
	} else if included != nil {
		if err := included.PutRecovery(ctx, key, body); err != nil {
			return "", err
		}
		return "s3://" + repository.Bucket + "/" + key, nil
	}
	request, err := signedS3Request(ctx, http.MethodPut, repository, key, body, time.Now().UTC())
	if err != nil {
		return "", err
	}
	response, err := s3ObjectClient().Do(request)
	if err != nil {
		return "", errors.New("backupcustody: the backup target did not accept the object")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("backupcustody: the backup target refused the object (HTTP %d)", response.StatusCode)
	}
	return "s3://" + repository.Bucket + "/" + key, nil
}

// signedS3Request builds an AWS Signature Version 4 request. Amazon endpoints use
// virtual-hosted addressing (path style for bucket names with dots, which a
// wildcard certificate cannot cover), every other S3-compatible endpoint path
// style, as Kopia's client does by default.
func signedS3Request(ctx context.Context, method string, repository backupexec.S3Repository, key string, body []byte, now time.Time) (*http.Request, error) {
	host, objectPath := repository.Endpoint, "/"+repository.Bucket+"/"+s3EscapePath(key)
	if hostname := strings.Split(repository.Endpoint, ":")[0]; strings.HasSuffix(hostname, ".amazonaws.com") && !strings.Contains(repository.Bucket, ".") {
		host, objectPath = repository.Bucket+"."+repository.Endpoint, "/"+s3EscapePath(key)
	}
	region := repository.Region
	if region == "" {
		region = "us-east-1"
	}
	request, err := http.NewRequestWithContext(ctx, method, "https://"+host+objectPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.URL.RawPath = objectPath
	request.ContentLength = int64(len(body))
	payload := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(payload[:])
	stamp, day := now.Format("20060102T150405Z"), now.Format("20060102")
	request.Header.Set("Content-Type", "application/octet-stream")
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)
	request.Header.Set("X-Amz-Date", stamp)
	signedHeaders := "content-type;host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{
		method, objectPath, "",
		"content-type:application/octet-stream\nhost:" + host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + stamp + "\n",
		signedHeaders, payloadHash,
	}, "\n")
	scope := day + "/" + region + "/s3/aws4_request"
	canonicalHash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(canonicalHash[:])
	signingKey := []byte("AWS4" + repository.SecretAccessKey)
	for _, part := range []string{day, region, "s3", "aws4_request"} {
		signingKey = s3HMAC(signingKey, part)
	}
	signature := hex.EncodeToString(s3HMAC(signingKey, toSign))
	request.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+repository.AccessKeyID+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+signature)
	return request, nil
}

func s3HMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

// s3EscapePath encodes a key as SigV4 requires for S3: every byte except the
// unreserved characters and the slash as %XX.
func s3EscapePath(key string) string {
	const hexDigits = "0123456789ABCDEF"
	var out strings.Builder
	for index := 0; index < len(key); index++ {
		c := key[index]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' || c == '/' {
			out.WriteByte(c)
			continue
		}
		out.WriteByte('%')
		out.WriteByte(hexDigits[c>>4])
		out.WriteByte(hexDigits[c&0x0f])
	}
	return out.String()
}
