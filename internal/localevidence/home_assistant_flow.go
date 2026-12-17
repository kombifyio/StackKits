package localevidence

import (
	"encoding/base64"
	"errors"
)

// A continuation authorizes only the original HA setup flow. Keep its
// signing domain distinct from Apply, restoration and connector custody.
const homeAssistantFlowDomain = "stackkit.owner-signed-home-assistant-flow/v1\x00"

func SignHomeAssistantFlow(workspace string, canonical []byte) (string, error) {
	value, _, _, err := signOwnerRestore(workspace, canonical, homeAssistantFlowDomain, "Home Assistant setup flow")
	if err != nil {
		return "", err
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(value)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func VerifyHomeAssistantFlow(workspace string, canonical []byte, signature string) error {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(signature)
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) != signature {
		return errors.New("invalid Home Assistant setup flow signature")
	}
	owner, err := LoadOwnerCustody(workspace)
	if err != nil {
		return err
	}
	return verifyOwnerRestore(workspace, canonical, homeAssistantFlowDomain, owner.OwnerRef, owner.KeyID, base64.RawStdEncoding.EncodeToString(raw), "Home Assistant setup flow")
}
