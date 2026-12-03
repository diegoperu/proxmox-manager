package handlers

import (
	"testing"
	"time"

	"proxmox-manager/internal/history"
)

func TestGuestUID(t *testing.T) {
	for in, want := range map[string]string{
		"25yheybse7bdnnqbcv2z": "25yheybse7bdnnqbcv2z",
		"":                     "", "SHORT": "", "25YHEYBSE7BDNNQBCV2Z": "", "25yheybse7bdnnqbcv2z\n": "", "25yheybse7bdnnqbcv2z1": "",
	} {
		if got := guestUID(map[string]interface{}{"uid": in}); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	if guestUID(map[string]interface{}{"uid": 12.0}) != "" || guestUID(map[string]interface{}{}) != "" {
		t.Error("a non-string or missing uid must read as empty")
	}
	for _, c := range []struct {
		a, b string
		ok   bool
	}{{"", "", true}, {"", "x", true}, {"x", "", true}, {"x", "x", true}, {"x", "y", false}} {
		if uidCompatible(c.a, c.b) != c.ok {
			t.Errorf("uidCompatible(%q,%q) != %v", c.a, c.b, c.ok)
		}
	}
}

// D161 A: a first uid links to the instance already recorded; a different uid is a different guest even
// with the same VMID and name (the heuristic alone could not tell); guests without a uid keep the old method.
func TestVMUseUIDLinksAndSeparates(t *testing.T) {
	v, f, store, now := newVMUseTest(t)
	const (
		uidA = "aaaaaaaaaaaaaaaaaaaa"
		uidB = "bbbbbbbbbbbbbbbbbbbb"
		uidC = "cccccccccccccccccccc"
	)
	mk := func(vmid int, kind, name, uid string) map[string]interface{} {
		g := vmGuest(vmid, kind, name)
		if uid != "" {
			g["uid"] = uid
		}
		return g
	}
	f.guests = []map[string]interface{}{
		mk(104, "lxc", "ct-old", uidA),  // LXC recorded before 9.3 (no uid): links to its instance
		mk(105, "lxc", "ct-same", uidB), // LXC recorded with another uid, same name: a new guest
		mk(106, "lxc", "ct-none", ""),   // LXC with no uid at all: old method
		mk(101, "qemu", "vm", uidC),     // QEMU: instance stays the smbios uuid, uid is recorded
	}
	f.uuid[101] = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	for _, id := range []int{101, 104, 105, 106} {
		f.cpu[id] = 0.2
	}
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	before := today.AddDate(0, 0, -vmUseBackfillDays-1).Format("2006-01-02")
	row := func(vmid int, inst, name, uid string) history.VMUseDay {
		return history.VMUseDay{Day: before, Cluster: "CALCOLO", VMID: vmid, Inst: inst, UID: uid, Kind: "lxc", Name: name, Group: "altro",
			Node: "pve1", StepS: 1800, Points: 48, CPUAvg: 1, CPUP95: 1, CPUMax: 1, MemAvg: 1, MemP95: 1, MemMax: 1}
	}
	old := []history.VMUseDay{
		row(104, "l:"+before, "ct-old", ""),
		row(105, "i:"+uidA, "ct-same", uidA),
		row(106, "l:"+before, "ct-none", ""),
	}
	if err := store.SaveVMUseDay(before, "CALCOLO", old, *now); err != nil {
		t.Fatal(err)
	}
	v.collectCluster(store, vmUseCluster)
	first := today.AddDate(0, 0, -vmUseBackfillDays).Format("2006-01-02")
	got := rowsByVM(t, store, first, today.Format("2006-01-02"))

	for _, r := range got[104] {
		if r.Inst != "l:"+before || r.UID != uidA {
			t.Fatalf("LXC 104: a first uid must link to the recorded instance and be stored: %+v", r)
		}
	}
	for _, r := range got[105] {
		if r.Inst != "i:"+uidB || r.UID != uidB {
			t.Fatalf("LXC 105: another uid with the same name must be a new instance: %+v", r)
		}
	}
	for _, r := range got[106] {
		if r.Inst != "l:"+before || r.UID != "" {
			t.Fatalf("LXC 106: without a uid the old continuity applies: %+v", r)
		}
	}
	for _, r := range got[101] {
		if r.Inst != "u:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa" || r.UID != uidC {
			t.Fatalf("QEMU 101: instance is the smbios uuid, uid recorded next to it: %+v", r)
		}
	}
	if len(got[104]) == 0 || len(got[105]) == 0 || len(got[106]) == 0 || len(got[101]) == 0 {
		t.Fatalf("every guest must have rows: %d %d %d %d", len(got[104]), len(got[105]), len(got[106]), len(got[101]))
	}
}
