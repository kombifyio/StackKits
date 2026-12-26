package architecturev2renderer

const workbenchHostWorkloadModuleID = "stackkits-workbench-host-runtime"

func workbenchHostWorkload() singleContainerWorkload {
	command, err := pinnedStringListClone(workbenchHostCommandJSON)
	if err != nil {
		panic(err)
	}
	return singleContainerWorkload{
		kind: "WorkbenchHostWorkloadBundle", name: "Workbench host", moduleID: workbenchHostWorkloadModuleID, unitID: "workbench-host",
		workloadRef: "dev-workbench", alternativeRef: "workbench-host", release: workbenchHostRelease,
		imageRef: workbenchHostImageRef, imageDigest: workbenchHostImageDigest, port: 3773,
		dataBinding:    "dev-workbench",
		schemaBoundary: "|archive:workbench-host-cloud-v0.8.16:sha256:c0b389aec8289c9e4387060bba65d3d940f1e4913ca355ed79a3c8478dd07c92|rights:workspace-only|peer:none", requiredPrivilege: "admin", ingressAuth: "forward-auth",
		component: selectedPaaSRuntimeComponent{
			ID: "workbench-host", Role: "application", Lifecycle: "daemon", Egress: true, Init: true,
			Image:     selectedPaaSRuntimeImage{Ref: workbenchHostImageRef, Digest: workbenchHostImageDigest},
			DependsOn: []string{}, NetworkRefs: []string{"workbench-host-internal"},
			Command:   command,
			Volumes:   []selectedPaaSRuntimeVolume{{ID: "state", Target: "/var/lib/workbench-host", Class: "persistent", Backup: true}, {ID: "archive-cache", Target: "/var/cache/workbench-host", Class: "cache", Backup: false}},
			Health:    selectedPaaSRuntimeHealth{Kind: "http", Path: "/.well-known/kombify-workbench-host", Port: 3773},
			Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "4g", MemoryReservation: "512m"},
		},
	}
}
func ParseWorkbenchHostWorkloadBundle(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	return workbenchHostWorkload().parse(data)
}

func init() { registerSingleContainerApplication("Workbench host", workbenchHostWorkload) }
