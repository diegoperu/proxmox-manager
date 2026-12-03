package handlers

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"proxmox-manager/internal/config"
	"proxmox-manager/internal/history"
)

type fakeHistStatus struct {
	raw   json.RawMessage
	err   error
	calls int
}

func (f *fakeHistStatus) GetClusterStatus() (json.RawMessage, error) {
	f.calls++
	return f.raw, f.err
}

const statusWithID = `[{"type":"cluster","id":"cluster","name":"calcolo","cluster-id":"phmhxhqwgipqolrhhjhh","quorate":1,"version":11,"nodes":11},
	{"type":"node","name":"n1","id":"node/n1","online":1}]`

func TestParseClusterID(t *testing.T) {
	for raw, want := range map[string]string{
		statusWithID:                                              "phmhxhqwgipqolrhhjhh",
		`[{"type":"node","name":"n1"}]`:                           "", // standalone node
		`[{"type":"cluster","name":"c"}]`:                         "", // before 9.3
		`[{"type":"cluster","cluster-id":"BAD ID"}]`:              "",
		`[{"type":"cluster","cluster-id":"../../etc/passwdxxx"}]`: "",
		`[{"type":"cluster","cluster-id":12345678}]`:              "",
	} {
		got, err := parseClusterID(json.RawMessage(raw))
		if err != nil || got != want {
			t.Errorf("%s -> %q %v, want %q", raw, got, err, want)
		}
	}
	if _, err := parseClusterID(json.RawMessage(`{"not":"a list"}`)); err == nil {
		t.Error("an unreadable status must be an error")
	}
}

func TestHistoryKeyResolution(t *testing.T) {
	resetHistKeys()
	t.Cleanup(resetHistKeys)
	st, err := history.New(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.Local)
	cl := config.ClusterConfig{Label: "CALCOLO", URL: "https://pve.example:8006"}
	if err := st.SaveVMUseDay("2026-12-01", "CALCOLO", []history.VMUseDay{{Day: "2026-12-01", Cluster: "CALCOLO", VMID: 101,
		Inst: "l:2026-12-01", Kind: "lxc", Name: "ct", Group: "altro", Node: "pve1", StepS: 1800, Points: 48}}, now); err != nil {
		t.Fatal(err)
	}

	// cluster with an id: key = cid, old rows relinked, cached
	f := &fakeHistStatus{raw: json.RawMessage(statusWithID)}
	key, err := historyKey(st, cl, f, now)
	if err != nil || key != "cid:phmhxhqwgipqolrhhjhh" {
		t.Fatalf("key %q %v", key, err)
	}
	if rows, _ := st.VMUseDays(key, "2026-12-01", "2026-12-01"); len(rows) != 1 {
		t.Fatalf("label rows not relinked: %+v", rows)
	}
	if _, err := historyKey(st, cl, f, now.Add(time.Minute)); err != nil || f.calls != 1 {
		t.Fatalf("second call must hit the cache: calls=%d err=%v", f.calls, err)
	}

	// cluster unreachable, cache expired: the recorded link is used
	down := &fakeHistStatus{err: errors.New("timeout")}
	if key2, err := historyKey(st, cl, down, now.Add(time.Hour)); err != nil || key2 != key {
		t.Fatalf("down with a link: %q %v", key2, err)
	}

	// never linked and unreachable: unknown, collectors skip; readers fall back to the label
	other := config.ClusterConfig{Label: "NEW", URL: "https://new.example:8006"}
	if _, err := historyKey(st, other, down, now); !errors.Is(err, errHistKeyUnknown) {
		t.Fatalf("expected errHistKeyUnknown, got %v", err)
	}
	if got := historyKeyOrLabel(st, other, down, now); got != "NEW" {
		t.Fatalf("reader fallback: %q", got)
	}

	// standalone node: the label stays the key, nothing linked
	arm := config.ClusterConfig{Label: "ARM", URL: "https://arm.example:8006"}
	if k, err := historyKey(st, arm, &fakeHistStatus{raw: json.RawMessage(`[{"type":"node","name":"arm"}]`)}, now); err != nil || k != "ARM" {
		t.Fatalf("standalone: %q %v", k, err)
	}
	if _, ok, _ := st.ClusterLink("ARM"); ok {
		t.Fatal("a standalone node must not be linked")
	}

	// no database: key computed, no panic on a nil store
	resetHistKeys()
	if k, err := historyKey(linkerOf(nil), cl, &fakeHistStatus{raw: json.RawMessage(statusWithID)}, now); err != nil || k != key {
		t.Fatalf("nil store: %q %v", k, err)
	}
}

// The VM usage collector writes under the Cluster ID and relinks the days stored before under the label.
func TestVMUseWritesUnderClusterID(t *testing.T) {
	resetHistKeys()
	t.Cleanup(resetHistKeys)
	v, f, store, now := newVMUseTest(t)
	f.status = json.RawMessage(statusWithID)
	f.guests = []map[string]interface{}{vmGuest(101, "qemu", "vm")}
	f.uuid[101] = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	f.cpu[101] = 0.2
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	before := today.AddDate(0, 0, -vmUseBackfillDays-1).Format("2006-01-02")
	old := []history.VMUseDay{{Day: before, Cluster: "CALCOLO", VMID: 101, Inst: "u:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", Kind: "qemu",
		Name: "vm", Group: "altro", Node: "pve1", StepS: 1800, Points: 48}}
	if err := store.SaveVMUseDay(before, "CALCOLO", old, *now); err != nil {
		t.Fatal(err)
	}
	if saved := v.collectCluster(store, vmUseCluster); saved == 0 {
		t.Fatal("nothing saved")
	}
	key := "cid:phmhxhqwgipqolrhhjhh"
	rows, _ := store.VMUseDays(key, before, today.Format("2006-01-02"))
	if len(rows) < 2 || rows[0].Day != before {
		t.Fatalf("old and new days must be under the key: %d rows", len(rows))
	}
	if left, _ := store.VMUseDays("CALCOLO", before, today.Format("2006-01-02")); len(left) != 0 {
		t.Fatalf("nothing may stay under the label: %+v", left)
	}

	// unreachable and never linked: the round is skipped, nothing written under the label
	resetHistKeys()
	v2, f2, store2, _ := newVMUseTest(t)
	f2.statusErr = errors.New("timeout")
	f2.guests = []map[string]interface{}{vmGuest(101, "qemu", "vm")}
	if saved := v2.collectCluster(store2, vmUseCluster); saved != 0 {
		t.Fatal("a round with an unknown key must be skipped")
	}
}

// The GPU collector accumulates and writes under the Cluster ID key; the live view stays per label.
func TestGPUUseWritesUnderClusterID(t *testing.T) {
	resetHistKeys()
	t.Cleanup(resetHistKeys)
	f := newFakeGPUAPI()
	f.status = json.RawMessage(statusWithID)
	f.addVM(101, "running", "rossi-gpu-1", "gruppo-rossi", &fakeGPUGuest{out: gpuLineBusy})
	g, clk, store := newTestCollector(t, f, gpuTestInventory(101))
	g.cycle(testClusters)
	g.flush(clk.now())
	day := clk.now().Format("2006-01-02")
	if rows, _ := store.GPUUseDays("cid:phmhxhqwgipqolrhhjhh", day, day); len(rows) != 1 {
		t.Fatalf("rows under the key: %+v", rows)
	}
	if rows, _ := store.GPUUseDays(testClusters[0].Label, day, day); len(rows) != 0 {
		t.Fatalf("nothing under the label: %+v", rows)
	}
	if live := g.snapshotLive(testClusters[0].Label); len(live) != 1 {
		t.Fatalf("live view must stay per label: %+v", live)
	}
}
