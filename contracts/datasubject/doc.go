// Package datasubject defines the shared wire contract for account export and
// erasure requests between the Cloud coordinator and every service that stores
// data about a subject.
//
// # Authority
//
// Cloud owns the account, the subject reference and the lifecycle request and
// is the only coordinator. Each participant owns, exports and erases the data it
// holds. This package owns only the stable JSON shape, local validation and the
// completion rule; it performs no network I/O and persists nothing.
//
// # Subject reference
//
// SubjectRef is an opaque identifier resolved by Cloud. A raw e-mail address is
// never a valid subject.
//
// # Reset
//
// A reset (KindReset) is the product-scoped counterpart of an erasure: "reset
// my Homelab data, keep my kombify account". Request.Scope names the product
// and the keep categories; ResetKeepOptions declares the resettable products
// ("homelab", "ai-platform", "paperwork", "sites") and, per product, the
// categories that can be kept (only "paperwork" has any: "mail", "documents").
// Scope is required for a reset and forbidden for every other kind.
//
// A reset is delivered only to the participant named by Scope.Product, never
// to the others. It deletes all of that person's content in the product except
// the keep categories, keeps the person's account and identity binding, the
// billing records and the audit trail that an erasure keeps too, and leaves the
// product in a fresh first-use state. It is idempotent on RequestID. Cloud
// never deletes the Auth0 identity for a reset.
//
// The receipt of a reset is erased, nothing_held, blocked or failed, never
// exported. A kept category is reported as a Dataset with Action "kept" and
// Rows set to the count kept; it is not Retained. A participant that receives
// a reset for another product answers failed.
//
// # Receipts
//
// A participant answers with a Receipt signed with its own Ed25519 key over the
// canonical JSON of the receipt without its signature. Backups and logs that age
// out later are reported as retained with a retained_until instant, never
// claimed as erased. The aggregate receipt carries no subject, tenant, user or
// job identifier.
package datasubject
