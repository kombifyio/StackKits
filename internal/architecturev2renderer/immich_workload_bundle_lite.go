package architecturev2renderer

import (
	"context"
	"encoding/json"
)

const (
	immichLiteWorkloadModuleID    = "stackkits-immich-lite-runtime"
	immichLiteWorkloadTemplateRef = "builtin://workloads/immich-lite/bundle/v2.json"
	immichLiteWorkloadOutputRef   = "workloads/immich-lite/bundle.json"
)

const immichLiteWorkloadRendererSchema = `stackkit.workload-bundle/v2|ImmichWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:server,postgres,postgres-init,valkey|native-oidc:pocketid-confidential-pkce|mobile-oauth:immich-app-and-kombify-app-link-v2|immich-config:runtime-owner-only|secret-material:not-included|machine-learning:omitted-and-disabled`

func ImmichLiteWorkloadBundleRendererContract() RendererContract {
	return RendererContract{
		Kind: "native-config", RendererRef: immichWorkloadRendererRef,
		TemplateRef: immichLiteWorkloadTemplateRef, Version: immichWorkloadVersion,
		ContractHash: hashRendererSchema(immichLiteWorkloadRendererSchema),
	}
}

type immichLiteWorkloadBundleRenderer struct{ contract RendererContract }

func newImmichLiteWorkloadBundleRenderer() immichLiteWorkloadBundleRenderer {
	return immichLiteWorkloadBundleRenderer{contract: ImmichLiteWorkloadBundleRendererContract()}
}

func (r immichLiteWorkloadBundleRenderer) RenderUnit(ctx context.Context, unit RenderUnit) ([]UnitOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bundle, err := validateImmichWorkloadUnit(unit, r.contract, immichLiteWorkloadModuleID, true)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.immich-lite-workload", "marshal governed workload bundle", err)
	}
	data = append(data, '\n')
	return []UnitOutput{{Ref: immichLiteWorkloadOutputRef, Bytes: data}}, nil
}

var _ UnitRenderer = immichLiteWorkloadBundleRenderer{}
