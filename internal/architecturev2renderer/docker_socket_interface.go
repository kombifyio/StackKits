package architecturev2renderer

import (
	"fmt"
	"slices"
)

type dockerSocketRequiredInterfaceContract struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Protocol string `json:"protocol"`
	Version  string `json:"version"`
	Endpoint struct {
		Visibility string `json:"visibility"`
		Transport  string `json:"transport"`
		PathSource string `json:"pathSource"`
	} `json:"endpoint"`
	Scopes        []string `json:"scopes"`
	CoLocation    string   `json:"coLocation"`
	DaemonRef     string   `json:"daemonRef"`
	PolicyProfile string   `json:"policyProfile"`
}

func exactStringList(left, right []string) bool {
	return slices.Equal(left, right)
}

func stringListContains(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func errOrCount(err error, got, want int) error {
	if err != nil {
		return err
	}
	return fmt.Errorf("contains %d entries, want %d", got, want)
}
