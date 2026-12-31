package standaloneoperations

func init() {
	catalog = append(catalog, Contract{
		ID: "stackkit.app.own", ToolName: "stackkit_own_application", Title: "Operate an own application",
		Description: "Use to run one extra container image, run a Compose project of several containers, or adopt an existing container/Compose project via Stack it (--from-container). Dry-run the exact action or plan the adoption to review Compose, routing, backup and opt-in integrations, then repeat with the returned digest; remove keeps data unless deletion is explicit.",
		Command:     []string{"app", "own", "--json", "--owner-approve"}, Mutation: true, Destructive: true, Idempotent: true, OwnerApproval: true,
		Arguments: []Argument{
			enumFlagArg("action", "--action", "Exact lifecycle action; trial starts the document_file in isolation without a review, reports per service what works or why not, and removes everything again", "render", "create", "update", "rollback", "start", "stop", "restart", "remove", "status", "logs", "discard-checkpoint", "restore-data", "trial"),
			flagArg("name", ArgumentString, "--name", "Application DNS name without own- (required for lifecycle actions; optional override for --from-container)"),
			flagArg("from_container", ArgumentString, "--from-container", "Stack it: existing container ID or name to inspect, plan, adopt, verify, restore or release"),
			enumFlagArg("phase", "--phase", "Stack it adoption phase with --from-container", "inspect", "plan", "adopt", "verify"),
			flagArg("plan_digest", ArgumentString, "--plan-digest", "Stack it: exact adoption plan digest returned by --phase plan; required for --phase adopt"),
			flagArg("adopt_compose_project", ArgumentBoolean, "--adopt-compose-project", "Stack it: adopt all services (2..8) of the container's Compose project together as homelab.own-application/v3, or v5 when a service keeps several data mounts"),
			flagArg("http_service", ArgumentString, "--http-service", "Stack it (--adopt-compose-project): Compose service that serves the routed HTTP port"),
			flagArg("restore_original", ArgumentBoolean, "--restore-original", "Stack it: within 7 days of adoption, remove the rebuilt application and start the original container again"),
			flagArg("release_original", ArgumentBoolean, "--release-original", "Stack it: remove the stopped original container after adoption; volumes and bind sources stay"),
			flagArg("security_observability", ArgumentBoolean, "--enable-security-observability", "Opt into Guard update & CVE observability and vulnerability notifications for this stacked application (default false)"),
			flagArg("monitoring_integration", ArgumentBoolean, "--enable-monitoring-integration", "Opt into native integration with the active monitoring stack (Uptime Kuma / OTel hooks, default false)"),
			flagArg("document_file", ArgumentString, "--document", "Local Homelab own-application/v5 JSON file (1 to 8 services with start command, several volumes, configuration files, several web addresses, sign-in exceptions and outbound Internet), or v1, v2 or v3; custody references only"),
			flagArg("installation_file", ArgumentString, "--installation-file", "Offline context for dry_run only; never admitted for a live mutation"),
			flagArg("dry_run", ArgumentBoolean, "--dry-run", "Review inputs and render with no Docker, custody writes or machine access"),
			flagArg("resolved_image", ArgumentString, "--resolved-image", "Exact immutable image from dry review for a tagged execution"),
			flagArg("image_tag", ArgumentString, "--image-tag", "Update only: newer version tag of the application's own image; re-resolved before stopping, checkpoint, verify, automatic rollback"),
			flagArg("service", ArgumentString, "--service", "With image_tag: the service of an own-application/v5 application to update; required when it has several; every other service keeps its exact image"),
			flagArg("allow_major", ArgumentBoolean, "--allow-major", "With image_tag: admit another major version or an unversioned running image; never a downgrade or another variant"),
			flagArg("checkpoint", ArgumentString, "--checkpoint", "Rollback: restore the data checkpoint this tag update operation took, then return to its prior image; discard-checkpoint: remove its retained copy"),
			flagArg("restore_result", ArgumentString, "--restore-result", "Restore-data: ID (sha256:…) of the staged result stackkit backup restore returned; only the data of this application goes back, with a data checkpoint, verification and automatic return"),
			flagArg("capability_file", ArgumentString, "--capability", "Managed node only: Homelab own-application.lifecycle capability bound to this application, action, operation ID and review digest"),
			flagArg("resolved_images_file", ArgumentString, "--resolved-images-file", "JSON object of service and digest pairs from dry review for a tagged execution of a project or an own-application/v5 document"),
			flagArg("secrets_file", ArgumentString, "--secrets-file", "Private JSON input for this application namespace; never inline secret values"),
			flagArg("keep_secrets", ArgumentBoolean, "--keep-secrets", "Remove only: explicitly retain secrets with the retained volumes"),
			flagArg("review_digest", ArgumentString, "--review-digest", "Exact review digest from dry-run of this action"),
			flagArg("operation_id", ArgumentString, "--operation-id", "Stable exact-call identity"),
			flagArg("delete_data", ArgumentBoolean, "--delete-data", "Explicitly delete data on remove; default retains it"),
			flagArg("decision_receipt", ArgumentString, "--decision-receipt", "Compact decision receipt (JWS) that carries the Owner's confirmation of this exact removal; required when remove deletes data outside a dry run, refused otherwise"),
		},
	})
}
