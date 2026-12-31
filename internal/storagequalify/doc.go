// Package storagequalify decides which storage a homelab may put which data
// on, and how many independent copies a set of backup targets really is.
//
// It answers four questions and refuses whenever it cannot answer one:
//
//   - EvaluatePlacement: may this application keep this class of data on this
//     kind of target? Only pairs recorded in the matrix are admitted. The
//     system and every database stay on the server's own disks.
//   - QualifyNAS: may this SMB or NFS mount be used? The trust boundary is
//     reviewed before anything is probed, then access, remount, outage and
//     latency are measured through a NASProbe.
//   - QualifyS3: may this S3-compatible bucket take backups? Transport, scope
//     and the owner-only encryption boundary are reviewed, then one probe
//     object is written, read back, compared by SHA-256 and deleted.
//   - EvaluateIndependence: how many of these copies survive the loss of one
//     of the others? RAID members, datasets of one pool, shares of one NAS and
//     buckets of one endpoint are one failure domain, and a target whose
//     backing is unknown is independent of nothing.
//
// The package holds no pricing, plan or billing rule and reads nothing from
// the host by itself: callers hand in observed facts and probes. A missing
// fact, a missing probe and a failed probe are refusals with a reason code,
// never a pass.
package storagequalify
