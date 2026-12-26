// Package hostconnector embeds the contract of the optional kombify connector,
// so the stackkit CLI runs exactly the service connector.cue declares.
package hostconnector

import _ "embed"

// ContractCUE is connector.cue. It imports nothing and evaluates on its own.
//
//go:embed connector.cue
var ContractCUE string
