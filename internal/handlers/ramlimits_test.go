package handlers

import (
	"testing"
	"time"

	"proxmox-manager/internal/balance"
	"proxmox-manager/internal/config"
)

func TestExecMinimumFollowsTheClusterLimits(t *testing.T) {
	small := &config.RAMLimits{Mode: config.RAMModeFixed, HostGB: 2, PerOSDGB: 4, Percent: 10, Nodes: map[string]float64{"arm": 1.5}}
	q := balanceQuery{P: balance.DefaultParams(), Reserves: map[string]int64{}}
	if !q.execReserveOK(small) {
		t.Fatal("configured limits without explicit values are executable")
	}
	q.Explicit, q.P.HostReserve = true, 1*balance.GiB
	if q.execReserveOK(small) {
		t.Fatal("explicit 1 GiB is under the configured 2 GiB")
	}
	q.P.HostReserve = 2 * balance.GiB
	if !q.execReserveOK(small) {
		t.Fatal("explicit 2 GiB equals the configured minimum")
	}
	q.Reserves["arm"] = 1 * balance.GiB // under the node exception (1.5 GiB)
	if q.execReserveOK(small) {
		t.Fatal("node reserve under its exception accepted")
	}
	q.Reserves["arm"] = 3 * balance.GiB / 2
	if !q.execReserveOK(small) {
		t.Fatal("node reserve equal to its exception refused")
	}
	// the floor of 1 GiB holds even if the administrator configures less
	zero := &config.RAMLimits{Mode: config.RAMModeFixed, HostGB: 0}
	z := balanceQuery{P: balance.DefaultParams(), Reserves: map[string]int64{"n": balance.GiB / 2}, Explicit: true}
	if z.execReserveOK(zero) {
		t.Fatal("half a GiB must stay a simulation")
	}
	if got := execMinReserve(zero); got != balance.GiB {
		t.Fatalf("floor: %d", got)
	}
}

func TestBalanceUsesTheClusterRAMLimits(t *testing.T) {
	reportSettingsTestRouter(t)
	f, q := stepFixture()
	before, err := buildBalance(f, "C", 0, q, time.Now())
	if err != nil || len(before.Nodes) == 0 {
		t.Fatalf("%v %d", err, len(before.Nodes))
	}
	lim := config.DefaultRAMLimits()
	lim.HostGB, lim.PerOSDGB = 2, 0
	if err := config.SetNetworkSettings(0, &config.NetworkSettings{RAM: &lim}); err != nil {
		t.Fatal(err)
	}
	after, err := buildBalance(f, "C", 0, q, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range after.Nodes {
		if n.Reserve != 2*balance.GiB {
			t.Errorf("%s: cluster limit not used, reserve %d GiB", n.Name, n.Reserve/balance.GiB)
		}
	}
	if before.Nodes[0].Reserve == after.Nodes[0].Reserve {
		t.Error("the limit changed nothing")
	}
	// an explicit request value is a simulation over the saved limits
	sim, _ := parseBalanceQuery(query("cold", "1", "host_reserve_gb", "5", "per_osd_gb", "0"))
	res, err := buildBalance(f, "C", 0, sim, time.Now())
	if err != nil || res.Nodes[0].Reserve != 5*balance.GiB {
		t.Fatalf("explicit reserve ignored: %v %d", err, res.Nodes[0].Reserve/balance.GiB)
	}
	if res.Meta.ExecAllowed != true || after.Meta.ExecMinReserveGB != 2 {
		t.Errorf("exec rules: %v min %d", res.Meta.ExecAllowed, after.Meta.ExecMinReserveGB)
	}
}
