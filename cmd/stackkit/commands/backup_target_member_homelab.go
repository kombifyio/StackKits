package commands

import (
	"encoding/json"
	"errors"

	"github.com/kombifyio/stackkits/internal/fleetmember"
)

const otherHomelabRefusal = "this copy is of another homelab, and this Cloud server does not restore it"

// refuseOtherMemberHomelab refuses a member copy whose plan does not name this
// server's StackInstance, Site and node. LoadCustody failing means refuse:
// there is no second identity to fall back to. Nothing has been changed yet.
func refuseOtherMemberHomelab(root string, plan []byte) error {
	custody, err := fleetmember.LoadCustody(root)
	if err != nil {
		return errors.New(otherHomelabRefusal)
	}
	if !planNamesThisMember(plan, custody.StackID, custody.Binding.SiteRef, custody.Binding.NodeRef) {
		return errors.New(otherHomelabRefusal)
	}
	return nil
}

// planNamesThisMember reads stackId and nodes[].id, nodes[].siteRef only.
// A plan whose nodes are not that list does not name this server.
func planNamesThisMember(plan []byte, stack, site, node string) bool {
	if stack == "" || site == "" || node == "" {
		return false
	}
	var doc struct {
		StackID string `json:"stackId"`
		Nodes   []struct {
			ID      string `json:"id"`
			SiteRef string `json:"siteRef"`
		} `json:"nodes"`
	}
	if json.Unmarshal(plan, &doc) != nil || doc.StackID != stack {
		return false
	}
	for _, named := range doc.Nodes {
		if named.ID == node && named.SiteRef == site {
			return true
		}
	}
	return false
}
