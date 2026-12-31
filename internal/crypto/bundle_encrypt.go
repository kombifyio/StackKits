package crypto

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"

	"filippo.io/age"
)

// EncryptWithPassphrase encrypts plaintext using age with a scrypt-passphrase recipient.
func EncryptWithPassphrase(plaintext []byte, pass string) ([]byte, error) {
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		return nil, fmt.Errorf("scrypt recipient: %w", err)
	}
	return encryptTo(recipient, plaintext)
}

// derivedKeyWorkFactor is the lowest scrypt work factor age accepts.
const derivedKeyWorkFactor = 1

// EncryptWithDerivedKey encrypts plaintext under a 32-byte key that a machine
// derived from a random one. scrypt is slow to protect words a person chose;
// nobody can guess 256 random bits, so the lowest work factor is used. Never
// give it anything a person could have chosen. The format stays the same:
// DecryptWithPassphrase opens it with the unpadded base64 of the key.
func EncryptWithDerivedKey(plaintext, key []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("derived key must be 32 bytes")
	}
	recipient, err := age.NewScryptRecipient(base64.RawStdEncoding.EncodeToString(key))
	if err != nil {
		return nil, fmt.Errorf("scrypt recipient: %w", err)
	}
	recipient.SetWorkFactor(derivedKeyWorkFactor)
	return encryptTo(recipient, plaintext)
}

// DerivedKeyWork reports whether ciphertext already carries the work factor of
// EncryptWithDerivedKey. It reads the public header only.
func DerivedKeyWork(ciphertext []byte) bool {
	_, rest, _ := bytes.Cut(ciphertext, []byte("\n"))
	stanza, _, _ := bytes.Cut(rest, []byte("\n"))
	fields := bytes.Fields(stanza)
	return len(fields) == 4 && string(fields[1]) == "scrypt" && string(fields[3]) == strconv.Itoa(derivedKeyWorkFactor)
}

func encryptTo(recipient age.Recipient, plaintext []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, recipient)
	if err != nil {
		return nil, fmt.Errorf("age encrypt: %w", err)
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecryptWithPassphrase decrypts age-encrypted ciphertext using the given passphrase.
func DecryptWithPassphrase(ciphertext []byte, pass string) ([]byte, error) {
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		return nil, fmt.Errorf("scrypt identity: %w", err)
	}
	r, err := age.Decrypt(bytes.NewReader(ciphertext), identity)
	if err != nil {
		return nil, fmt.Errorf("age decrypt: %w", err)
	}
	return io.ReadAll(r)
}
