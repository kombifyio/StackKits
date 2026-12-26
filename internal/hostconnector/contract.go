// Package hostconnector installs and keeps the optional kombify connector as a
// managed service of this server, exactly as addons/host-connector declares it.
// It is off until the owner pairs the server, and it only runs the program that
// the signed runtime tree of this server carries.
package hostconnector

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"cuelang.org/go/cue"
	"cuelang.org/go/cue/cuecontext"
	connectoraddon "github.com/kombifyio/stackkits/addons/host-connector"
)

type setting struct {
	Flag     string `json:"flag"`
	Env      string `json:"env"`
	Pattern  string `json:"pattern"`
	Required bool   `json:"required"`
}

// contract is the part of the declared service that this package acts on.
type contract struct {
	Kits    []string `json:"kits"`
	Program struct {
		Path   string `json:"path"`
		Record string `json:"record"`
	} `json:"program"`
	State struct {
		Directory    string `json:"directory"`
		SettingsFile string `json:"settingsFile"`
		Connector    string `json:"connector"`
	} `json:"state"`
	Pairing struct {
		Command  string             `json:"command"`
		Secret   setting            `json:"secret"`
		Settings map[string]setting `json:"settings"`
	} `json:"pairing"`
	Service struct {
		Name           string `json:"name"`
		UnpairedStatus int    `json:"unpairedStatus"`
		Unit           string `json:"unit"`
	} `json:"service"`
	SelfInstalled struct {
		Glob   string `json:"glob"`
		Marker string `json:"marker"`
	} `json:"selfInstalled"`
}

var loadContract = sync.OnceValues(func() (contract, error) {
	var declared contract
	value := cuecontext.New().CompileString(connectoraddon.ContractCUE).LookupPath(cue.ParsePath("Contract"))
	if err := errors.Join(value.Validate(cue.Concrete(true)), value.Decode(&declared)); err != nil {
		return contract{}, fmt.Errorf("the embedded connector contract does not evaluate: %w", err)
	}
	return declared, nil
})

// pairing is what the person pasted: settings to keep and the one-time token.
type pairing struct {
	settings map[string]string
	serverID string
	token    string
}

const pasteAgain = "copy the whole pairing command from kombify and paste it again"

// parsePairing reads the pairing command kombify shows. No error repeats a part
// of it, because every part may be the token.
func (declared contract) parsePairing(raw string) (pairing, error) {
	fields, err := declared.pairingFields(raw)
	if err != nil {
		return pairing{}, err
	}
	result := pairing{settings: map[string]string{}}
	for index := 0; index < len(fields); index += 2 {
		name, dashed := strings.CutPrefix(fields[index], "--")
		value := fields[index+1]
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		secret := name == declared.Pairing.Secret.Flag
		accepted, known := declared.Pairing.Settings[name]
		if secret {
			accepted, known = declared.Pairing.Secret, true
		}
		if !dashed || !known {
			return pairing{}, errors.New("the pairing holds a setting this StackKits release does not know; update StackKits or " + pasteAgain)
		}
		pattern, err := regexp.Compile(accepted.Pattern)
		if err != nil {
			return pairing{}, fmt.Errorf("the embedded connector contract holds an invalid pattern for %s: %w", name, err)
		}
		_, repeated := result.settings[accepted.Env]
		if !pattern.MatchString(value) || repeated || secret && result.token != "" {
			return pairing{}, fmt.Errorf("the pairing has no valid %s; %s", name, pasteAgain)
		}
		switch {
		case secret:
			result.token = value
			continue
		case name == "server-id":
			result.serverID = value
		}
		result.settings[accepted.Env] = value
	}
	if result.token == "" {
		return pairing{}, errors.New("the pairing has no one-time token; " + pasteAgain)
	}
	for name, accepted := range declared.Pairing.Settings {
		if _, given := result.settings[accepted.Env]; accepted.Required && !given {
			return pairing{}, fmt.Errorf("the pairing names no %s; create it in kombify for this server and %s", name, pasteAgain)
		}
	}
	return result, nil
}

// pairingFields returns the flags and values after the command itself.
func (declared contract) pairingFields(raw string) ([]string, error) {
	fields := strings.Fields(raw)
	if len(fields) > 0 && fields[0] == "sudo" {
		fields = fields[1:]
	}
	command := strings.Fields(declared.Pairing.Command)
	if len(fields) < len(command) || strings.Join(fields[:len(command)], " ") != declared.Pairing.Command {
		return nil, errors.New("this is not a pairing of the kombify connector; " + pasteAgain)
	}
	fields = fields[len(command):]
	if len(fields)%2 != 0 {
		return nil, errors.New("the pairing is incomplete; " + pasteAgain)
	}
	return fields, nil
}
