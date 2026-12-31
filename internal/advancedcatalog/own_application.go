package advancedcatalog

import "github.com/kombifyio/stackkits/internal/advancedcapability"

// ownApplicationOperations operate one own application (homelab.own-application,
// including one taken over with "Stack it") like a catalog application: create,
// logs, status, start, stop, restart, a tag update with automatic rollback, the
// backup that holds its volume and the return of its data from one. A mutation is reviewed first: its dry run
// returns the review digest the execution names. On a Homelab-managed node an
// executed start, stop, restart, update, rollback or restore-data needs an
// own-application.lifecycle capability bound to the application, the action,
// the operation ID and the review digest of its dry run (at most 15 minutes);
// a standalone node runs it under Owner approval alone. Create and remove take
// no capability on either node: Owner approval and the review digest admit them.
func ownApplicationOperations() []Operation {
	result := []Outcome{{Status: "success", ContractRef: ref("stackkit.own-application-result/v1", "internal/ownapplication/state.go"), Description: "Raw own-application result (no command-result envelope): outcome reviewed, created, observed, observation_unavailable, started, stopped or restarted, or refused, pending or denied with reason; the signed record, review digest and, for logs, redacted text."}}
	update := []Outcome{{Status: "success", ContractRef: ref("stackkit.own-application-update/v1", "internal/ownapplication/image_update.go"), Description: "Raw tag update result (no command-result envelope): outcome reviewed, updated, refused, rolled_back (prior image and checkpoint data both back), rollback_failed or discarded with reasonCode, allowMajor, targetCheck not_checked_by_kombify, prior and target image, the data checkpoint (state planned, taken, retained, restored, kept or discarded, retainedBytes, and the exact restoreCommand and discardCommand) and the update and rollback results."}}
	restored := []Outcome{{Status: "success", ContractRef: ref("stackkit.own-application-update/v1", "internal/ownapplication/data_restore.go"), Description: "Raw result (no command-result envelope): outcome reviewed, restored, refused, rolled_back (the earlier data is back and verified) or rollback_failed with reasonCode, restoreResultId, snapshotAnchorId and the data checkpoint (state planned, retained, restored or kept, retainedBytes, and the exact restoreCommand and discardCommand)."}}
	base := []string{"app", "own", "--name", "{ownApplicationName}"}
	read := func(operation, summary string, argv []string, results []Outcome) Operation {
		return Operation{Operation: operation, Status: StatusAvailable, SinceRelease: SincePending, Summary: summary, Command: "stackkit app own", Argv: append(append([]string{}, base...), argv...), OptionalArgs: []OptionalArgs{}, Requires: Requirements{}, Inputs: []Input{}, Results: results, Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed}}
	}
	mutate := func(operation, summary string, argv []string, results []Outcome) Operation {
		return Operation{Operation: operation, Status: StatusAvailable, SinceRelease: SincePending, Summary: summary, Command: "stackkit app own", Argv: append(append(append([]string{}, base...), argv...), "--review-digest", "{reviewDigest}", "--operation-id", "{operationId}", "--owner-approve", "--json"),
			OptionalArgs: []OptionalArgs{{Argv: []string{"--capability", "{capabilityFile}"}, Description: "Managed node: the Homelab own-application.lifecycle capability for exactly this application, action, operation ID and review digest (at most 15 minutes); required there, refused on a standalone node."}},
			Mutates:      true, Requires: Requirements{Capability: true, CapabilityOperation: advancedcapability.OperationOwnApplicationLifecycle, TrustImported: true, OwnerApproval: true},
			Inputs: []Input{capabilityInput}, Results: append(append([]Outcome{}, results...), denialOutcome), Events: []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability}}
	}
	// Create takes the desired document as a file. The secrets file is optional
	// only for an application that declares no secret; the review binds its
	// content, so both calls name the same file.
	document := Input{Placeholder: "ownApplicationDocumentFile", ContractRef: ref("homelab.own-application/v5", "schemas/homelab-own-application-v5.schema.json"),
		Description: "Desired own application: homelab.own-application/v5 (1 to 8 services with their own start command, several named volumes, configuration files, passwords the node makes itself, several web addresses, sign-in exceptions and outbound Internet), or the earlier v1 or v2 (one container) or v3 (a project), each under its own schema. Its name equals ownApplicationName; it holds secret references, never values. A v4 document is refused: only Stack it writes one."}
	secrets := OptionalArgs{Argv: []string{"--secrets-file", "{ownApplicationSecretsFile}"}, Description: "Required when the document declares secrets the node does not make itself (generatedSecrets of a v5 document): private JSON file (0600) of those keys and single-line values, the same content for the review and the execution. Values never appear in a result."}
	// Without a service the review of an application with several refuses with
	// service_required, so a caller that predates v5 never updates a wrong one.
	updatedService := OptionalArgs{Argv: []string{"--service", "{ownApplicationService}"}, Description: "homelab.own-application/v5: the service to update, the same in the review and the execution. Required when the application has several services, refused for v1, v2 and v4."}
	withService := func(operation Operation) Operation {
		operation.OptionalArgs = append(operation.OptionalArgs, updatedService)
		return operation
	}
	create := []string{"--action", "create", "--document", "{ownApplicationDocumentFile}"}
	operations := []Operation{
		{
			Operation: "own-application.create.review", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Review a new own application from its document: name, hostname, sign-in, network, volume and backup coverage, and every image tag resolved to its registry digest (record.bundle.resolvedImage or resolvedImages). Returns the review digest. Pulls nothing, starts nothing and writes no custody.",
			Command: "stackkit app own", Argv: append(append(append([]string{}, base...), create...), "--dry-run", "--json"),
			OptionalArgs: []OptionalArgs{secrets},
			Requires:     Requirements{}, Inputs: []Input{document}, Results: result, Events: []EventPhase{},
			Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
		{
			Operation: "own-application.create", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Create the reviewed own application: pull exactly the reviewed digests, start it, require its containers ready and an HTTP answer on its private port, then open its route. Refused when the document, the installation or a resolved image differs from the review. A failed start keeps the route closed and the operation pending; its record names what the node holds.",
			Command: "stackkit app own", Argv: append(append(append([]string{}, base...), create...), "--review-digest", "{reviewDigest}", "--operation-id", "{operationId}", "--owner-approve", "--json"),
			OptionalArgs: []OptionalArgs{
				{Argv: []string{"--resolved-image", "{resolvedImage}"}, Description: "One container named by tag: the digest reference its review resolved. Required then."},
				{Argv: []string{"--resolved-images-file", "{resolvedImagesFile}"}, Description: "A project with an image named by tag: JSON object of service name and reviewed digest reference. Required then."},
				secrets,
			},
			Mutates: true, Requires: Requirements{OwnerApproval: true}, Inputs: []Input{document}, Results: result, Events: []EventPhase{},
			Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
		{
			Operation: "own-application.trial", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Try a drafted document before anybody approves it: import its images, start its services in a throwaway project without Internet, home network, host, route or published port, with empty volumes and made-up secrets, wait for every declared web port (at most 3 minutes, 10 in all) and remove everything again, images included. Returns trial with a verdict (works, fails or inconclusive), stable reason codes and the facts of each service. It mutates the node only while it runs: it holds the lifecycle lock, so no other mutation runs beside it, and touches no application, custody or backup. Therefore no owner approval, review digest or capability belongs to it. Do not repeat it unchanged; correct the document first.",
			Command: "stackkit app own", Argv: append(append([]string{}, base...), "--action", "trial", "--document", "{ownApplicationDocumentFile}", "--json"),
			OptionalArgs: []OptionalArgs{}, Mutates: true, Requires: Requirements{}, Inputs: []Input{document},
			Results: []Outcome{{Status: "success", ContractRef: ref("stackkit.own-application-result/v1", "internal/ownapplication/trial.go"), Description: "Raw own-application result (no command-result envelope): outcome tried with trial, also when the verdict is fails; or refused with a reasonCode such as image_import_failed, image_unsupported, memory_insufficient, disk_insufficient, trial_time_limit or trial_removal_incomplete. Log text comes from an untrusted image."}},
			Events:  []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
		read("own-application.status", "Read the signed own-application record and its runtime: container state and health, route answer and firewall grant. Changes nothing.", []string{"--action", "status", "--json"}, result),
		read("own-application.logs", "Read the last 100 log lines of every container of the own application; secret values are redacted.", []string{"--action", "logs", "--json"}, result),
		read("own-application.review", "Review start, stop, restart, rollback or remove: returns the review digest bound to the current signed record, installation and, for a firewalled application, the freshly observed host rules. Changes nothing.", []string{"--action", "{ownApplicationAction}", "--dry-run", "--json"}, result),
		mutate("own-application.start", "Start a stopped own application from its signed bundle and admitted local image; a firewalled application starts only through the verified host firewall watcher (never docker start around it).", []string{"--action", "start"}, result),
		mutate("own-application.stop", "Stop the own application; its data, secrets and firewall grant stay, and its route closes.", []string{"--action", "stop"}, result),
		mutate("own-application.restart", "Stop and start the running own application again through the same path as start.", []string{"--action", "restart"}, result),
		withService(read("own-application.update.review", "Review a tag update: the same image repository, a newer version tag with the same major and variant (--allow-major admits another major or a running image that names no version), resolved to its registry digest. Returns resolvedImage, the review digest and replacesCheckpoint (state and size of the retained copy this update's checkpoint replaces); the target is not checked by kombify.", []string{"--action", "update", "--image-tag", "{imageTag}", "--dry-run", "--json"}, update)),
		{
			Operation: "own-application.update", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Update to the reviewed tag: re-resolve its digest and refuse a moved tag before stopping; for an application with a volume stop it and take an application-scoped data checkpoint (free space measured before anything stops; an operation-bound copy of its volumes read back by a digest over contents, mode, owner, symlink targets and empty directories; fails closed without the installed backup helper; refused while an earlier checkpoint is kept or unfinished); recreate on the new image and require it running and, with an image healthcheck, healthy through the stability window. On any failure stop it, restore the checkpoint data, return to the prior image and verify again: rolled_back only when image and data are both back, otherwise rollback_failed with the checkpoint and its exact restore command. The target is not checked by kombify.",
			Command: "stackkit app own",
			Argv: append(append([]string{}, base...), "--action", "update", "--image-tag", "{imageTag}", "--resolved-image", "{resolvedImage}",
				"--review-digest", "{reviewDigest}", "--operation-id", "{operationId}", "--owner-approve", "--json"),
			OptionalArgs: []OptionalArgs{
				updatedService,
				{Argv: []string{"--allow-major"}, Description: "The review admitted another major version or an unversioned running image."},
				{Argv: []string{"--capability", "{capabilityFile}"}, Description: "Managed node: the Homelab own-application.lifecycle capability for exactly this application, action, operation ID and review digest (at most 15 minutes); required there, refused on a standalone node."},
			},
			Mutates: true, Requires: Requirements{Capability: true, CapabilityOperation: advancedcapability.OperationOwnApplicationLifecycle, TrustImported: true, OwnerApproval: true},
			Inputs: []Input{capabilityInput}, Results: append(append([]Outcome{}, update...), denialOutcome), Events: []EventPhase{},
			Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionCapability},
		},
		mutate("own-application.rollback", "Return to the prior image held in signed custody; the data stays as it is (own-application.checkpoint-rollback restores a tag update's data as well).", []string{"--action", "rollback"}, result),
		{
			Operation: "own-application.remove", Status: StatusAvailable, SinceRelease: SincePending,
			Summary:      "Remove the own application from the node after owner review; its named volume is retained in backup unless deletion is explicitly approved with a decision receipt.",
			Command:      "stackkit app own",
			Argv:         append(append([]string{}, base...), "--action", "remove", "--review-digest", "{reviewDigest}", "--operation-id", "{operationId}", "--owner-approve", "--json"),
			OptionalArgs: []OptionalArgs{},
			Mutates:      true, Requires: Requirements{OwnerApproval: true},
			Inputs: []Input{}, Results: result, Events: []EventPhase{},
			Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
		read("own-application.checkpoint-rollback.review", "Review restoring the data checkpoint a tag update took and returning to the image it recorded; returns the review digest. Changes nothing.", []string{"--action", "rollback", "--checkpoint", "{checkpointOperationId}", "--dry-run", "--json"}, update),
		read("own-application.checkpoint-discard.review", "Review removing the retained copy of a tag update's data checkpoint (its size is checkpoint.retainedBytes); returns the review digest. Changes nothing.", []string{"--action", "discard-checkpoint", "--checkpoint", "{checkpointOperationId}", "--dry-run", "--json"}, update),
		mutate("own-application.checkpoint-discard", "Remove the retained copy of a tag update's data checkpoint, also one a failed rollback kept (the owner then accepts the live data as it is); refused while its update has not finished (checkpoint_in_flight). State, review digest, removal and the signed record are checked and written under one lifecycle lock. A kept or unfinished checkpoint blocks new tag updates and remove --delete-data until it is restored or discarded.", []string{"--action", "discard-checkpoint", "--checkpoint", "{checkpointOperationId}"}, update),
		mutate("own-application.checkpoint-rollback", "Stop the application, restore the data checkpoint the tag update took (read back by digest), return to its prior image and verify it; the manual form of the automatic rollback and the restore command a rollback_failed result names.", []string{"--action", "rollback", "--checkpoint", "{checkpointOperationId}"}, update),
		read("own-application.data-restore.review", "Review putting the data of this one application back from a staged backup (backup.restore returns the restore result ID). Refused with restore_volumes_changed when the backup does not hold exactly the data volumes the application has now. Everything the application saved after the backup is replaced; images, configuration and secrets stay. Returns the review digest. Changes nothing.", []string{"--action", "restore-data", "--restore-result", "{restoreResultId}", "--dry-run", "--json"}, restored),
		mutate("own-application.data-restore", "Put the data of this one application back from the staged backup: read the staged data back and measure free space before anything stops, stop the application, take its data checkpoint, copy the staged data into its volumes and compare it, start and verify it. On any failure the checkpoint data returns and the application starts again. Every other application keeps running. The checkpoint stays: own-application.checkpoint-rollback with this operation ID undoes the restore.", []string{"--action", "restore-data", "--restore-result", "{restoreResultId}"}, restored),
		{
			Operation: "own-application.backup", Status: StatusAvailable, SinceRelease: SincePending,
			Summary: "Take a node backup snapshot now; it holds the volume of every own application with data under the installation's existing user-content coverage. Changes no intent.",
			Command: "stackkit backup run", Argv: []string{"backup", "run", "--operation-id", "{operationId}", "--json"}, OptionalArgs: []OptionalArgs{},
			Mutates: true, Requires: Requirements{}, Inputs: []Input{},
			Results: []Outcome{{Status: "success", ContractRef: ref(CommandResultSchemaVersion, CommandResultSchema), Description: "data.id is the snapshot anchor ID for backup restore."}},
			Events:  []EventPhase{}, Modes: Modes{Standard: AdmissionAllowed, Advanced: AdmissionAllowed},
		},
	}
	return operations
}
