package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// runOwnApplicationTrial starts a drafted document in isolation before anybody
// approves it. It takes nothing but the document: no review, no secret and no
// approval belong to it, on a managed node as well as on a standalone one,
// because it changes nothing that outlasts the call.
func runOwnApplicationTrial(cmd *cobra.Command, name, document string, fail func(string, error) error) error {
	var foreign []string
	cmd.LocalNonPersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if flag.Changed && !slices.Contains([]string{"action", "name", "document", "json", "owner-approve"}, flag.Name) {
			foreign = append(foreign, "--"+flag.Name)
		}
	})
	if len(foreign) != 0 {
		return fail(ownAppReasonInvalidRequest, fmt.Errorf("--action trial takes only --document and --name, not %s; it makes the secrets it needs itself", strings.Join(foreign, ", ")))
	}
	if document == "" {
		return fail(ownAppReasonInvalidRequest, errors.New("--action trial needs the --document to try"))
	}
	raw, err := readOwnApplicationDocument(document)
	if err != nil {
		return fail(ownAppReasonDocumentInvalid, err)
	}
	application, err := contract.Parse(raw)
	if err != nil {
		return fail(ownAppReasonDocumentInvalid, err)
	}
	if name != "" && name != application.Name {
		return fail(ownAppReasonInvalidRequest, errors.New("--name differs from the name in the document"))
	}
	authority, err := inspectNativeV2AppliedAuthority(commandContext(cmd), getWorkDir(), specFile)
	if err != nil {
		return fail(ownAppReasonInstallation, fmt.Errorf("a trial requires an installed and verified Direct Compose node: %w", err))
	}
	installation, err := ownApplicationInstallation(authority)
	if err != nil {
		return fail(ownAppReasonInstallation, err)
	}
	// An interrupted trial removes what it created before the command ends.
	ctx, stop := signal.NotifyContext(commandContext(cmd), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	result, err := ownapplication.Trial(ctx, getWorkDir(), installation, application)
	if err != nil {
		return fail("", err)
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
}
