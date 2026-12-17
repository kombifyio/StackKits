// Public Automation entry: self-hosted n8n visual workflows (owner hardware,
// workload automation-workflows) and the explicit ntfy live relay (workload
// automation-notifications). The internal automation engine stays outside the
// public export.

package foundation

UseCaseCatalog: entries: automation: {
	slug:        "automation"
	displayName: "Automation"
	description: "Self-hosted visual workflows with n8n (owner home hardware default, Sustainable Use License) or Activepieces Community Edition (MIT core, home and cloud) plus optional live notifications through a private ntfy relay. Runs without a kombify plan."
	owner:       "stackkits"
	mainUseCase: id: "automation"
	docs: "/guides/stackkits/use-cases/automation"
	components: {
		n8n:          {id: "n8n", name: "n8n", role: "primary", kind: "application"}
		activepieces: {id: "activepieces", name: "Activepieces", role: "supporting", kind: "application"}
		"ntfy-live":  {id: "ntfy-live", name: "ntfy live relay", role: "supporting", kind: "application"}
	}
}
