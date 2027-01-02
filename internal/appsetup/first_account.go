package appsetup

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/engine"
)

// FirstAccountHubLink is the ownAccount of a module whose first account the Owner
// creates with a one-time link the Hub asks the running application for.
const FirstAccountHubLink = "hub-link"

// ErrFirstAccountExists says that there is no first account to make: the
// application has or had a user.
var ErrFirstAccountExists = errors.New("appsetup: the application already has its first account")

// ErrFirstAccountUnchecked says that the application runs in another version than
// the one its steps here were checked with. Nothing was done there.
var ErrFirstAccountUnchecked = errors.New("appsetup: the steps for the first account are not checked with the installed version of the application")

// ErrFirstAccountLogged says that the running container would write the one-time
// link into its log when it is opened. An Apply replaces the container.
var ErrFirstAccountLogged = errors.New("appsetup: the application's container is from before its log left out opened addresses")

// ErrFirstAccountUnreadable says that nobody can tell what the container logs.
var ErrFirstAccountUnreadable = errors.New("appsetup: the log settings of the application's container cannot be read")

// errFirstAccount never carries what the container printed: it can hold the link.
var errFirstAccount = errors.New("appsetup: the application gave no link for its first account")

const firstAccountTimeout = 40 * time.Second

//go:embed passbolt_first_account.php
var passboltFirstAccount string

// firstAccountCommands is what runs inside the entry container, by module. The
// container's shell reads its environment file, as Passbolt's own commands need.
var firstAccountCommands = map[string][]string{
	"stackkits-passbolt-runtime": {"bash", "-c", `source /etc/environment && exec php -r "$0"`, passboltFirstAccount},
}

// firstAccountWithheld is why the steps keep out of a container, by their answer.
var firstAccountWithheld = map[string]error{
	"version": ErrFirstAccountUnchecked, "log": ErrFirstAccountLogged, "unreadable": ErrFirstAccountUnreadable,
}

// FirstAccountWithheld reports whether the steps kept out of the container.
func FirstAccountWithheld(err error) bool {
	for _, withheld := range firstAccountWithheld {
		if errors.Is(err, withheld) {
			return true
		}
	}
	return false
}

// FirstAccountOwner is the person the account is for.
type FirstAccountOwner struct{ Email, DisplayName string }

// FirstAccountExists reports whether FirstAccountLink would return
// ErrFirstAccountExists for this Owner now. It changes nothing.
func FirstAccountExists(ctx context.Context, module engine.AppModuleV3, nodeRef string, owner FirstAccountOwner) (bool, error) {
	_, err := runFirstAccount(ctx, module, nodeRef, owner, true)
	if errors.Is(err, ErrFirstAccountExists) {
		return true, nil
	}
	return false, err
}

// FirstAccountLink has the application make the Owner's administrator account, or
// take the one nobody opened yet, and returns a new one-time link for it. Every
// earlier link ends. Otherwise it changes nothing and returns
// ErrFirstAccountExists.
func FirstAccountLink(ctx context.Context, module engine.AppModuleV3, nodeRef string, owner FirstAccountOwner) ([]byte, error) {
	link, err := runFirstAccount(ctx, module, nodeRef, owner, false)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(link)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, errFirstAccount
	}
	return []byte(link), nil
}

func runFirstAccount(ctx context.Context, module engine.AppModuleV3, nodeRef string, owner FirstAccountOwner, look bool) (string, error) {
	command, ok := firstAccountCommands[module.ModuleRef]
	if !ok || owner.Email == "" {
		return "", errFirstAccount
	}
	// Passbolt wants both names; whoever has one keeps it in both.
	first, last, _ := strings.Cut(strings.TrimSpace(owner.DisplayName), " ")
	if first == "" {
		first, _, _ = strings.Cut(owner.Email, "@")
	}
	if last = strings.TrimSpace(last); last == "" {
		last = first
	}
	input, err := json.Marshal(map[string]any{"email": owner.Email, "first": first, "last": last, "look": look})
	if err != nil {
		return "", errFirstAccount
	}
	client := docker.NewLocalClient(docker.WithTimeout(firstAccountTimeout))
	container, err := client.ResolveComposeServiceContainer(ctx, engine.AppModuleComposeProjectName(module.WorkloadRef, nodeRef), module.EntryComponent)
	if err != nil {
		return "", err
	}
	output, err := client.ExecWithStdin(ctx, container.ID, command, input)
	if err != nil {
		return "", errFirstAccount
	}
	var answer struct {
		Withheld string `json:"withheld"`
		Exists   *bool  `json:"exists"`
		Link     string `json:"link"`
	}
	err = json.Unmarshal([]byte(output), &answer)
	if withheld := firstAccountWithheld[answer.Withheld]; err == nil && withheld != nil {
		return "", withheld
	}
	if err != nil || answer.Exists == nil {
		return "", errFirstAccount
	}
	if *answer.Exists {
		return "", ErrFirstAccountExists
	}
	return answer.Link, nil
}
