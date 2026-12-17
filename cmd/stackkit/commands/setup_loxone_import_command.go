package commands

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/homegraph"
	"github.com/spf13/cobra"
)

const (
	loxoneImportCredentialSchema = "stackkit.loxone-credential/v1" // #nosec G101 -- This is a credential document schema identifier, not a credential.
	loxoneImportResultSchema     = "stackkit.loxone-import-result/v1"

	loxoneUnavailable = "loxone_miniserver_unavailable"
	loxoneInvalid     = "loxone_import_request_invalid"
)

// loxoneCredentialDocument is the on-node Miniserver access. It is read from a
// private workspace file and never leaves this command. It is omitted from the
// result and from all error messages. CAPEM optionally pins the Miniserver's
// self-signed certificate.
type loxoneCredentialDocument struct {
	SchemaVersion string `json:"schemaVersion"`
	BaseURL       string `json:"baseUrl"`
	User          string `json:"user"`
	Password      string `json:"password"`
	CAPEM         string `json:"caPem,omitempty"`
}

// loxoneImportResult is the read-only outcome: the merged home graph proposal
// and the added counts. kombify never writes to the Miniserver, so differences
// remain Loxone Config tasks for the owner.
type loxoneImportResult struct {
	SchemaVersion string          `json:"schemaVersion"`
	Graph         homegraph.Graph `json:"graph"`
	RoomsAdded    int             `json:"roomsAdded"`
	DevicesAdded  int             `json:"devicesAdded"`
	ReadOnly      bool            `json:"readOnly"`
}

type loxoneImportFailure struct {
	reason   string
	message  string
	guidance string
	retry    bool
}

func (e *loxoneImportFailure) Error() string { return e.reason + ": " + e.message }

func (e *loxoneImportFailure) ActionableError() actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", e.reason, e.message, []string{e.guidance}, e.retry)
}

func (e *loxoneImportFailure) ActionableStatus() string { return "failed" }

func newLoxoneImportCommand() *cobra.Command {
	var credentialFile, structureFile, graphFile string
	var ownerApprove, outputJSON bool
	command := &cobra.Command{
		Use:         "loxone-import",
		Short:       "Read the Loxone Miniserver structure file and merge its rooms and controls into the home graph (read-only)",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLoxoneImport(cmd, credentialFile, structureFile, graphFile, ownerApprove, outputJSON)
		},
	}
	command.Flags().StringVar(&credentialFile, "credential-file", "", "Workspace-relative private stackkit.loxone-credential/v1 JSON with baseUrl, user, password and optional caPem")
	command.Flags().StringVar(&structureFile, "structure-file", "", "Workspace-relative private LoxAPP3.json export (mode 0600, at most 16 MiB, requires --owner-approve)")
	command.Flags().BoolVar(&ownerApprove, "owner-approve", false, "Explicitly approve importing an owner-supplied offline --structure-file")
	command.Flags().StringVar(&graphFile, "graph-file", "", "Workspace-relative private kombify.home_graph.v1 JSON (at most 512 KiB)")
	command.Flags().BoolVar(&outputJSON, "json", false, "Emit the stackkit.loxone-import-result/v1 result")
	return command
}

func runLoxoneImport(cmd *cobra.Command, credentialFile, structureFile, graphFile string, ownerApprove, outputJSON bool) error {
	if !outputJSON {
		return errors.New("loxone-import requires --graph-file, --json and either --credential-file or --structure-file with --owner-approve")
	}
	hasCred := strings.TrimSpace(credentialFile) != ""
	hasStruct := strings.TrimSpace(structureFile) != ""
	if strings.TrimSpace(graphFile) == "" {
		return machineAwareCommandError(cmd, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "graph-file is required",
			guidance: "Provide a workspace-relative private " + homegraph.SchemaID + " file with --graph-file.",
		})
	}
	if hasCred == hasStruct {
		return machineAwareCommandError(cmd, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "specify exactly one of --credential-file or --structure-file",
			guidance: "Use --credential-file for live HTTPS import or --structure-file with --owner-approve for an offline export.",
		})
	}
	if hasStruct && !ownerApprove {
		return machineAwareCommandError(cmd, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "importing --structure-file requires explicit --owner-approve",
			guidance: "Verify the exported LoxAPP3.json file and re-run with --owner-approve.",
		})
	}

	workspace := getWorkDir()
	var graph homegraph.Graph
	if err := readNativeSetupPrivateJSON(workspace, graphFile, &graph, homegraph.MaxSyncDocumentBytes); err != nil {
		return machineAwareCommandError(cmd, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "home graph is not readable as a closed JSON object within 512 KiB",
			guidance: "Provide a private 0600 " + homegraph.SchemaID + " document within the workspace.",
		})
	}
	if err := graph.Validate(); err != nil {
		return machineAwareCommandError(cmd, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  err.Error(),
			guidance: "Correct the home graph and run the import again.",
		})
	}

	var (
		raw     []byte
		failure *loxoneImportFailure
	)
	if hasStruct {
		raw, failure = loadLoxoneStructureFromFile(workspace, structureFile)
	} else {
		raw, failure = loadLoxoneStructureFromMiniserver(cmd, workspace, credentialFile)
	}
	if failure != nil {
		return machineAwareCommandError(cmd, failure)
	}
	defer clear(raw)

	imp, err := homegraph.ParseLoxoneStructure(raw)
	if err != nil {
		return machineAwareCommandError(cmd, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the Loxone structure file is not valid",
			guidance: "Provide a valid LoxAPP3.json structure document within 16 MiB.",
		})
	}

	merged := homegraph.MergeLoxone(graph, imp)
	validated, failure := validateLoxoneMergedGraph(merged)
	if failure != nil {
		return machineAwareCommandError(cmd, failure)
	}

	return writeCommandResult(cmd, cmd.CommandPath(), loxoneImportResult{
		SchemaVersion: loxoneImportResultSchema,
		Graph:         validated,
		RoomsAdded:    len(validated.Rooms) - len(graph.Rooms),
		DevicesAdded:  len(validated.Devices) - len(graph.Devices),
		ReadOnly:      true,
	})
}

func loadLoxoneStructureFromFile(workspace, path string) ([]byte, *loxoneImportFailure) {
	raw, err := readLoxonePrivateStructureFile(workspace, path)
	if err != nil {
		return nil, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "Loxone structure file is not readable as a private file within 16 MiB",
			guidance: "Place the exported LoxAPP3.json inside the workspace as a regular 0600 file of at most 16 MiB.",
		}
	}
	return raw, nil
}

func readLoxonePrivateStructureFile(workspace, path string) ([]byte, error) {
	if !filepath.IsLocal(path) {
		return nil, errors.New("structure file must be workspace-relative")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer transaction.Close()
	if err := backupcustody.RequirePrivatePath(filepath.Join(root.Name(), path), false); err != nil {
		return nil, err
	}
	raw, _, err := transaction.ReadStableBounded(filepath.ToSlash(path), int64(homegraph.MaxLoxoneBytes)+1)
	if err != nil {
		return nil, err
	}
	if len(raw) > homegraph.MaxLoxoneBytes {
		clear(raw)
		return nil, homegraph.ErrLoxoneStructureTooLarge
	}
	return raw, nil
}

func loadLoxoneStructureFromMiniserver(cmd *cobra.Command, workspace, credentialFile string) ([]byte, *loxoneImportFailure) {
	var credential loxoneCredentialDocument
	defer func() { credential = loxoneCredentialDocument{} }()
	if err := readNativeSetupCredentialJSON(workspace, credentialFile, &credential); err != nil ||
		credential.SchemaVersion != loxoneImportCredentialSchema ||
		strings.TrimSpace(credential.BaseURL) == "" ||
		credential.User == "" ||
		credential.Password == "" {
		return nil, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "Miniserver credential file is not readable",
			guidance: "Provide a workspace-relative private " + loxoneImportCredentialSchema + " file with baseUrl, user and password.",
		}
	}
	client, err := loxoneHTTPClient(credential.CAPEM)
	if err != nil {
		return nil, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "caPem is not a valid certificate",
			guidance: "Provide the Miniserver certificate as PEM or omit caPem.",
		}
	}
	ctx, cancel := context.WithTimeout(commandContext(cmd), 2*time.Minute)
	defer cancel()
	raw, err := homegraph.FetchLoxoneStructureWith(ctx, client, credential.BaseURL, credential.User, credential.Password)
	if err != nil {
		return nil, classifyLoxoneFetchError(err)
	}
	return raw, nil
}

func classifyLoxoneFetchError(err error) *loxoneImportFailure {
	switch {
	case errors.Is(err, homegraph.ErrLoxoneInvalidBaseURL):
		return &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "Miniserver baseUrl must be an https URL without embedded credentials",
			guidance: "Set baseUrl to an https:// Miniserver address without userinfo.",
		}
	case errors.Is(err, homegraph.ErrLoxoneStructureTooLarge):
		return &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the Miniserver structure file exceeds 16 MiB",
			guidance: "Reduce the Miniserver structure file size to at most 16 MiB.",
		}
	case errors.Is(err, homegraph.ErrLoxoneRedirectRefused):
		return &loxoneImportFailure{
			reason:   loxoneUnavailable,
			message:  "the Miniserver redirected the structure request",
			guidance: "Point baseUrl directly at the Miniserver HTTPS endpoint without redirects.",
		}
	case errors.Is(err, homegraph.ErrLoxoneAuthRejected):
		return &loxoneImportFailure{
			reason:   loxoneUnavailable,
			message:  "the Miniserver rejected the configured credentials",
			guidance: "Verify the read-only Miniserver user and password in the private credential file.",
		}
	default:
		return &loxoneImportFailure{
			reason:   loxoneUnavailable,
			message:  "the Miniserver structure file could not be read",
			guidance: "Verify the Miniserver address, certificate and user, then retry.",
			retry:    true,
		}
	}
}

func validateLoxoneMergedGraph(merged homegraph.Graph) (homegraph.Graph, *loxoneImportFailure) {
	if err := merged.Validate(); err != nil {
		return homegraph.Graph{}, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the merged home graph is not valid: " + err.Error(),
			guidance: "Reduce the home graph or the Miniserver structure to the schema limits.",
		}
	}
	encoded, err := json.Marshal(merged)
	if err != nil || int64(len(encoded)) > int64(homegraph.MaxSyncDocumentBytes) {
		return homegraph.Graph{}, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the merged home graph exceeds 512 KiB",
			guidance: "Reduce the home graph or the Miniserver structure to the schema limits.",
		}
	}
	var readback homegraph.Graph
	dec := json.NewDecoder(bytes.NewReader(encoded))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&readback); err != nil {
		return homegraph.Graph{}, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the merged home graph failed readback decoding",
			guidance: "Reduce the home graph or the Miniserver structure to the schema limits.",
		}
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return homegraph.Graph{}, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the merged home graph produced trailing readback data",
			guidance: "Reduce the home graph or the Miniserver structure to the schema limits.",
		}
	}
	if err := readback.Validate(); err != nil {
		return homegraph.Graph{}, &loxoneImportFailure{
			reason:   loxoneInvalid,
			message:  "the merged home graph failed readback validation: " + err.Error(),
			guidance: "Reduce the home graph or the Miniserver structure to the schema limits.",
		}
	}
	return readback, nil
}

// loxoneHTTPClient returns nil (default TLS 1.2+ client) without a pinned
// certificate, or a client that trusts exactly the supplied PEM certificate.
func loxoneHTTPClient(caPEM string) (*http.Client, error) {
	if caPEM == "" {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, errors.New("invalid certificate")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: 30 * time.Second, Transport: transport}, nil
}
