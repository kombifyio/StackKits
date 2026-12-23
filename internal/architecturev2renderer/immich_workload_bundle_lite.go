package architecturev2renderer

const immichLiteWorkloadRendererSchema = `stackkit.workload-bundle/v2|ImmichWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:server,postgres,postgres-init,valkey|native-oidc:pocketid-confidential-pkce|mobile-oauth:immich-app-and-kombify-app-link-v2|immich-config:runtime-owner-only|secret-material:not-included|machine-learning:omitted-and-disabled`

const immichLiteWorkloadModuleID = "stackkits-immich-lite-runtime"

func immichLiteWorkload() governedWorkload {
	return newImmichWorkload("immich-lite", "Immich Lite", immichLiteWorkloadRendererSchema, true)
}

func init() { registerGovernedApplication(immichLiteWorkload) }
