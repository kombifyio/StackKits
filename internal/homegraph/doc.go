// Package homegraph is the StackKits node side of the household home
// graph: it holds the Go types of the wire contract kombify.home_graph.v1
// (Cloud serves it at GET /api/v1/household/{space}/home), synchronizes Home
// Assistant (floors, areas, labels, device placement and entity-based device
// classification for mirror_classes) with it over the Home Assistant WebSocket
// registry API, plans the adoption of an existing Home Assistant installation,
// and counts the rooms and controls of a Loxone Miniserver structure file
// read-only. Loxone rooms reach the household through kombify-connect.
//
// Target: HOME-GRAPH-TARGET.md in the kombify workspace, sections 3 to 8.
// Owner decision: D-2026-11-09-03.
//
// Home Assistant access tokens and Loxone credentials stay on the node. No
// type in this package serializes one, no error carries one and nothing logs
// one. kombify deletes nothing in Home Assistant on its own: plans contain no
// delete operation. A sync removes only an empty, unused area kombify created,
// and only with a fresh confirmation (SyncRequest.RemoveAreaRefs). Nothing here
// writes to a Loxone Miniserver: the structure file is read-only and Loxone
// Config owns the configuration. The node runs the projection with `stackkit
// setup home-graph` and the adoption of an existing Home Assistant, as well as a
// later leader change, with `stackkit setup home-graph-adopt` (RunAdoption).
package homegraph
