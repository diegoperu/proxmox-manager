package handlers

import "proxmox-manager/internal/config"

// clusterRAMLimits returns the RAM limits of a cluster (nil = built-in defaults), one source for the new-VM
// advice, the check before a start and the balance (D181).
func clusterRAMLimits(idx int) *config.RAMLimits {
	cl, err := config.GetCluster(idx)
	if err != nil || cl.Network == nil {
		return nil
	}
	return cl.Network.RAM
}
