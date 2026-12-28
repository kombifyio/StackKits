package architecturev2renderer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

var (
	pinnedStringListCache sync.Map // string -> []string
	pinnedStringListCount atomic.Int32
)

const maxPinnedStringListEntries = 64

func pinnedStringListReadOnly(raw string) ([]string, error) {
	if cached, ok := pinnedStringListCache.Load(raw); ok {
		return cached.([]string), nil
	}
	var parsed []string
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, err
	}
	if pinnedStringListCount.Load() < maxPinnedStringListEntries {
		if _, loaded := pinnedStringListCache.LoadOrStore(raw, parsed); !loaded {
			pinnedStringListCount.Add(1)
		}
	}
	return parsed, nil
}

func pinnedStringListClone(raw string) ([]string, error) {
	list, err := pinnedStringListReadOnly(raw)
	if err != nil {
		return nil, err
	}
	return slices.Clone(list), nil
}

var forbiddenApplicationRouteAuthorityKeys = map[string]struct{}{
	"credential": {}, "credentials": {}, "credentialref": {}, "credentialrefs": {},
	"secret": {}, "secrets": {}, "secretref": {}, "secretrefs": {},
	"managementaddress": {}, "managementaddresses": {}, "socketpath": {},
	"daemonref": {}, "daemoninstanceref": {}, "providerendpoint": {},
	"providertoken": {}, "accountref": {}, "resourceid": {}, "leaseid": {},
}

func isForbiddenApplicationRouteAuthorityKey(key string) bool {
	var stack [32]byte
	if len(key) <= len(stack) {
		hasUpper := false
		for i := 0; i < len(key); i++ {
			c := key[i]
			if c >= 0x80 {
				_, blocked := forbiddenApplicationRouteAuthorityKeys[strings.ToLower(key)]
				return blocked
			}
			if c >= 'A' && c <= 'Z' {
				hasUpper = true
			}
		}
		if !hasUpper {
			_, blocked := forbiddenApplicationRouteAuthorityKeys[key]
			return blocked
		}
		buf := stack[:len(key)]
		for i := 0; i < len(key); i++ {
			c := key[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			buf[i] = c
		}
		_, blocked := forbiddenApplicationRouteAuthorityKeys[string(buf)]
		return blocked
	}
	_, blocked := forbiddenApplicationRouteAuthorityKeys[strings.ToLower(key)]
	return blocked
}

func rejectForbiddenApplicationRouteAuthority(raw []byte, path string) error {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return wrap(ErrInvalidPlan, path, "decode route projection", err)
	}
	var visit func(any) error
	visit = func(current any) error {
		switch typed := current.(type) {
		case map[string]any:
			for key, child := range typed {
				if isForbiddenApplicationRouteAuthorityKey(key) {
					return fail(ErrInvalidPlan, path+"."+key, "route projection contains forbidden provider, credential, or host authority")
				}
				if err := visit(child); err != nil {
					return err
				}
			}
		case []any:
			for index, child := range typed {
				if err := visit(child); err != nil {
					return fmt.Errorf("%s[%d]: %w", path, index, err)
				}
			}
		}
		return nil
	}
	return visit(value)
}

// governedMediaLibraryMounts lists the only workload components that may bind
// the owner-custodied media root, each read-only at one exact target.
var governedMediaLibraryMounts = map[string]struct{ component, target string }{
	jellyfinWorkloadModuleID:       {component: "jellyfin", target: "/media"},
	embyWorkloadModuleID:           {component: "emby", target: "/media"},
	navidromeWorkloadModuleID:      {component: "navidrome", target: "/music"},
	audiobookshelfWorkloadModuleID: {component: "audiobookshelf", target: "/audiobooks"},
}

// GovernedMediaLibraryMount reports whether a host source is the declared
// read-only media library of that workload module and component.
func GovernedMediaLibraryMount(moduleRef, componentID, volumeID, target string) bool {
	mount, ok := governedMediaLibraryMounts[moduleRef]
	return ok && volumeID == "library" && mount.component == componentID && mount.target == target
}

// sameEnvironment compares declared component environments; an omitted and an
// empty environment are the same closed contract.
func sameEnvironment(actual, expected map[string]string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for key, value := range expected {
		if got, ok := actual[key]; !ok || got != value {
			return false
		}
	}
	return true
}
