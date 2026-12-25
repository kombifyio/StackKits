package nativehost

import (
	"net/netip"
)

// HomeCloudServerAddress is the public IPv4 address of the Cloud server this
// Home is linked to, from the signed link custody: the address Home dials. It
// answers false while no link is bound.
func HomeCloudServerAddress(root string) (netip.Addr, bool, error) {
	id, err := loadLinkLocalIdentity(root)
	if err != nil || id.siteKind != "home" {
		return netip.Addr{}, false, err
	}
	records, err := federationLinkCustodies(root, id)
	if err != nil {
		return netip.Addr{}, false, err
	}
	var endpoint string
	for _, record := range records {
		if endpoint == "" || record.Activated {
			endpoint = record.Peer.Endpoint
		}
	}
	if endpoint == "" {
		return netip.Addr{}, false, nil
	}
	address, err := netip.ParseAddrPort(endpoint)
	return address.Addr(), err == nil, err
}
