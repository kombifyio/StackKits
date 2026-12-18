---
name: wiki-first
description: Consult the installed personal IT Wiki before planning or changing this server, or when looking up its services and relationships.
---

Read the person's IT facts through the server's StackKits MCP `wiki_read` tool.
Start with `view: pages`, search the relevant service with `view: search`, then
read its page with `view: page` and `pageSlug`. Use `view: graph` for dependencies.
Cite the page and generation returned by the Wiki when it informs a change.

If the optional Wiki is absent or unavailable, report that fact before using
other evidence. The Board carries current discussion; the Wiki carries IT facts.

## First-run starter and verification

After `stackkit apply` on a fresh local Wiki, run
`stackkit setup wiki --owner-approve --json` to seed the 3-page personal IT
starter example (`personal-wiki`, `home-server`, `wiki-backup`) when the local
writer is still empty and verify:

1. Unauthenticated access to `/`, `/v1/wiki/pages`, and `/mcp` fails closed (`401`).
2. The read bearer cannot write (`POST /v1/wiki/refresh` fails closed).
3. The private HTML reader (`/` and `/pages/<slug>`), lexical search, relation
   graph, and read-only MCP (`wiki_read`) all return the verified entry.

On an already populated or restored Wiki, `stackkit setup wiki --owner-approve`
never overwrites existing pages; it verifies the existing data in place.

## Custody and recovery

The server resolves the reader credential from its own custody. Keep credentials
out of tool arguments and generated client configuration. A replica is read-only;
changes belong to its fenced writer. Account replication remains off until the
owner configures a replica connection in local custody.

For recovery drills, protect the `wiki/state` volume (`/var/lib/wiki/wiki.db`)
with the service stopped, restore it onto a clean test installation, and confirm
that the same page slug, generation, search hit, and relation graph reappear.
