package authoritysources

var contractFixture = []string{
	"cue.mod/module.cue",
	"foundation/use_case_identity.cue",
	"foundation/architecture_v2_profiles.cue",
	"foundation/architecture_v2.cue",
	"foundation/platform_catalog.cue",
	"foundation/placement.cue",
	"foundation/architecture_v2_module_profiles.cue",
	"foundation/architecture_v2_smart_home.cue",
	"foundation/architecture_v2_storage.cue",
	"foundation/architecture_v2_backup.cue",
	"foundation/application_lifecycle.cue",
	"foundation/architecture_v2_definition_binding.cue",
	"foundation/app_module_v3_settings.cue",
	"foundation/app_settings_shared.cue",
	"foundation/app_settings_ai.cue",
	"foundation/app_settings_automation_dev.cue",
	"foundation/app_settings_files.cue",
	"foundation/app_settings_home.cue",
	"foundation/architecture_v2_catalog.cue",
	"foundation/architecture_v2_marketplace.cue",
	"foundation/architecture_v2_marketplace_backup.cue",
	"foundation/architecture_v2_guacamole.cue",
	"foundation/architecture_v2_ntfy.cue",
	"foundation/architecture_v2_n8n.cue",
	"foundation/architecture_v2_activepieces.cue",
	"foundation/architecture_v2_workbench_host.cue",
	"foundation/architecture_v2_opencode.cue",
	"foundation/architecture_v2_dev_ci.cue",
	"foundation/architecture_v2_dev_test_emulators.cue",
	"foundation/architecture_v2_wiki.cue",
	"foundation/architecture_v2_adguard_home.cue",
	"foundation/architecture_v2_application_choices.cue",
	"foundation/architecture_v2_platform_choices.cue",
	"foundation/architecture_v2_cloud_core.cue",
	"architecture/v2/contractfixture/catalog.cue",
	"basement-kit/stackfile.cue",
}

func ContractFixture() []string {
	return append([]string(nil), contractFixture...)
}
