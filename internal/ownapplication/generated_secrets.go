package ownapplication

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"os"
	"slices"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

// makeSecrets fills the secret variables whose values the node makes itself.
// A value that already exists is kept, also after an interrupted creation: the
// application's database may already have been set up with it.
func (x *execution) makeSecrets() error {
	application := x.bundle.Application
	values := map[string]string{}
	for _, declared := range application.GeneratedSecrets {
		value, err := ensureSecret(x.workspace, application.GeneratedSecretRef(declared.Name), func() (string, error) { return randomSecret(declared) })
		if err != nil {
			return err
		}
		values[declared.Name] = value
	}
	slots := application.GeneratedSlots()
	for _, slot := range slices.Sorted(maps.Keys(slots)) {
		text, err := contract.RenderGenerated(slots[slot], func(name string) (string, error) {
			value, ok := values[name]
			if !ok {
				return "", errors.New("own application refers to an undeclared generated secret")
			}
			return value, nil
		})
		if err != nil {
			return err
		}
		ref := application.ExpectedSecretRef(slot)
		if current, err := localevidence.ResolveEncryptedLocalIssuedSecret(x.workspace, ref); err == nil && string(current) == text {
			continue
		}
		if err := localevidence.StoreEncryptedLocalIssuedSecret(x.workspace, ref, []byte(text)); err != nil {
			return errors.New("own application secret custody write pending")
		}
	}
	return nil
}

// ensureSecret returns the value in custody, or makes and stores one when
// custody holds none. Custody that cannot be read is never replaced.
func ensureSecret(workspace, ref string, generate func() (string, error)) (string, error) {
	current, err := localevidence.ResolveEncryptedLocalIssuedSecret(workspace, ref)
	if err == nil {
		return string(current), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("own application secret custody is unreadable; nothing was replaced")
	}
	value, err := generate()
	if err != nil {
		return "", err
	}
	if err := localevidence.StoreEncryptedLocalIssuedSecret(workspace, ref, []byte(value)); err != nil {
		return "", errors.New("own application secret custody write pending")
	}
	return value, nil
}

const alphanumeric = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func randomSecret(declared contract.GeneratedSecret) (string, error) {
	random := func(size int) ([]byte, error) {
		raw := make([]byte, size)
		_, err := rand.Read(raw)
		return raw, err
	}
	switch declared.Format {
	case contract.SecretFormatAlphanumeric:
		value := make([]byte, declared.Length)
		for index := range value {
			position, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphanumeric))))
			if err != nil {
				return "", err
			}
			value[index] = alphanumeric[position.Int64()]
		}
		return string(value), nil
	case contract.SecretFormatHex:
		raw, err := random(declared.Length / 2)
		return hex.EncodeToString(raw), err
	case contract.SecretFormatBase64:
		raw, err := random(declared.Length)
		return base64.StdEncoding.EncodeToString(raw), err
	case contract.SecretFormatUUID:
		raw, err := random(16)
		if err != nil {
			return "", err
		}
		raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:]), nil
	}
	return "", errors.New("own application declares an unknown secret format")
}
