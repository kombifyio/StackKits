// An index signs immutable publication records. The portable blueprint stays
// a separate document, so its original private digest never changes.
package foundation

import "list"

#BlueprintPublication: {
	apiVersion!:      "stackkit.blueprint-publication/v1"
	publisher!:       =~"^[a-z][a-z0-9-]{0,62}$"
	id!:              =~"^[a-z][a-z0-9-]{0,62}$"
	version!:         =~"^(0|[1-9][0-9]{0,8})\\.(0|[1-9][0-9]{0,8})\\.(0|[1-9][0-9]{0,8})$"
	license!:         "CC0-1.0" | "CC-BY-4.0" | "CC-BY-SA-4.0" | "MIT" | "Apache-2.0"
	blueprintDigest!: #BlueprintPublicationDigest
	// The parent publication digest binds its publisher, license and version.
	forkOf?: #BlueprintPublicationDigest
}

#BlueprintPublicationDigest: =~"^sha256:[a-f0-9]{64}$"

#BlueprintIndexInstant: =~"^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$"

#BlueprintIndexEntry: {
	publication!: #BlueprintPublication
	state!:       "listed" | "withdrawn" | "revoked"
}

#BlueprintIndex: {
	apiVersion!: "stackkit.blueprint-index/v1"
	sequence!:   int & >=1 & <=9007199254740991
	issuedAt!:   #BlueprintIndexInstant
	expiresAt!:  #BlueprintIndexInstant
	entries!:    [...#BlueprintIndexEntry] & list.MaxItems(512)
}

#SignedBlueprintIndex: {
	index!:     #BlueprintIndex
	signature!: =~"^[A-Za-z0-9+/]{86}==$"
}
