# Gitea 29

[Upstream changes](https://github.com/go-gitea/gitea/releases/tag/v29.0.0)
include a new wiki layout, changes to outbound request rules and removal of
local repository adoption. Review custom egress settings before updating.
Use authorization headers instead of query-string tokens. Specify the state
when listing pull requests, since the API now defaults to open ones.
The rootless StackKits service disables SSH and Actions. It keeps the same
SQLite database, data and configuration volumes, environment and port 3000.

Take a consistent backup first. The existing startup command runs
`gitea migrate` before checking the owner and serving requests. To roll back,
restore the pre-upgrade volumes with the previous image. Do not start the old
binary against a migrated database.
