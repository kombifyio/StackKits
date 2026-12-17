package dokuwiki

import "github.com/kombifyio/stackkits/foundation"

Contract: foundation.SingleServiceModules["dokuwiki"].contract

// AppModuleV3 shares the public recipe and the exact image with the native workload.
AppModuleV3: foundation.SingleServiceModules["dokuwiki"].deployment
