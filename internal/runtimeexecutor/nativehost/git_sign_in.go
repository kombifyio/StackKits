package nativehost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

// gitSignInCommands are the admin commands of the two Git applications. Gitea
// takes the client secret on standard input; Forgejo has only the argument.
var gitSignInCommands = map[string]struct{ service, admin, set string }{
	"stackkits-gitea-runtime":   {"gitea", `gitea -c "$GITEA_APP_INI" admin auth`, `printf %s "$secret" | $admin "$@" --secret-file -`},
	"stackkits-forgejo-runtime": {"forgejo", `forgejo admin auth`, `$admin "$@" --secret "$secret"`},
}

// gitSignInMark keeps the digest of a finished sign-in beside the application's
// database, so both are restored together.
const gitSignInMark = "/var/lib/gitea/stackkits-sign-in"

// GitSignIn is the sign-in source of this homelab in a running Git application.
type GitSignIn struct {
	ID int64
	// Kept says that the source and the joined account were already in place.
	Kept   bool
	finish func(context.Context) error
}

// Finish records that the owner's account is joined, so the next Apply leaves
// this sign-in alone.
func (s GitSignIn) Finish(ctx context.Context) error { return s.finish(ctx) }

// SetGitSignInSource adds the sign-in of this homelab to the running
// application or renews it, and restarts the application so that it takes it.
func SetGitSignInSource(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment, source appsetup.GitSignInSource) (GitSignIn, error) {
	command, ok := gitSignInCommands[deployment.ModuleRef]
	if !ok {
		return GitSignIn{}, errors.New("this application has no Git sign-in")
	}
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return GitSignIn{}, err
	}
	o, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return GitSignIn{}, errors.New("standalone Compose operations have an unexpected implementation")
	}
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return GitSignIn{}, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return GitSignIn{}, err
	}
	compose := func(stdin io.Reader, args ...string) ([]byte, error) {
		args = append([]string{
			"compose", "--project-name", project.name, "--env-file", filepath.Join(project.directory, ".env"),
			"-f", filepath.Join(project.directory, "compose.yaml"),
		}, args...)
		runner, ok := o.runner.(interface {
			RunWithInput(context.Context, []string, string, io.Reader) ([]byte, error)
		})
		if !ok {
			return nil, errors.New("standalone Compose runner does not support stdin secret piping")
		}
		return runner.RunWithInput(ctx, args, project.directory, stdin)
	}
	script := `set -eu; read -r digest; read -r issuer; read -r client; read -r secret; mark=` + gitSignInMark + `
admin() { ` + command.admin + ` "$@"; }; admin=admin
id=$(admin list | awk '$2 == "` + appsetup.GitSignInSourceName + `" {print $1; exit}')
if [ -n "$id" ] && [ "$(cat "$mark" 2>/dev/null || true)" = "$digest" ]; then echo kept; else
if [ -n "$id" ]; then set -- update-oauth --id "$id"; else set -- add-oauth; fi
set -- "$@" --name ` + appsetup.GitSignInSourceName + ` --provider openidConnect --key "$client" --auto-discover-url "$issuer/.well-known/openid-configuration" --scopes openid --scopes email --scopes profile
rm -f "$mark"; ` + command.set + ` >/dev/null; echo set; fi
admin list`
	input := bytes.Join([][]byte{[]byte(source.Digest()), []byte(source.Issuer), []byte(source.ClientID), source.Secret, nil}, []byte("\n"))
	defer clear(input)
	raw, err := compose(bytes.NewReader(input), "exec", "-T", command.service, "/bin/sh", "-c", script)
	if err != nil {
		return GitSignIn{}, errors.New("the application could not add it; it needs the home's sign-in page to answer")
	}
	id, kept, err := appsetup.ParseGitSignInSource(raw)
	if err != nil {
		return GitSignIn{}, err
	}
	if !kept {
		if _, err := compose(nil, "restart", command.service); err != nil {
			return GitSignIn{}, errors.New("the application did not restart with it")
		}
	}
	return GitSignIn{ID: id, Kept: kept, finish: func(context.Context) error {
		if _, err := compose(bytes.NewReader([]byte(source.Digest()+"\n")), "exec", "-T", command.service, "/bin/sh", "-c", "umask 077; cat > "+gitSignInMark); err != nil {
			return errors.New("the application did not keep the record of its sign-in")
		}
		return nil
	}}, nil
}
