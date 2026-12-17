package pihole

import "github.com/kombifyio/stackkits/foundation"

Contract: foundation.SingleServiceModules["pihole"].contract

// AppModuleV3 shares the public recipe and the exact image with the native workload.
AppModuleV3: foundation.SingleServiceModules["pihole"].deployment
