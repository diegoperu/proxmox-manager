package history

import (
	"path/filepath"
	"testing"
	"time"
)

const testKey = "cid:phmhxhqwgipqolrhhjhh"

// D162: every table with a cluster column moves from the label to the Cluster ID key, idempotently, and
// nothing is deleted when a row would collide.
func TestLinkClusterMovesAllTables(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Unix(2000, 0)
	if err := s.Save(sample("2026-11-18")); err != nil { // inv_meta, inv_node, inv_group, inv_gpu
		t.Fatal(err)
	}
	if err := s.Save(sample("2026-11-19")); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveVMUseDay("2026-11-19", "CALCOLO", []VMUseDay{vmRow("2026-11-19", 101, u1)}, now); err != nil { // vm_use_day, vm_use_meta
		t.Fatal(err)
	}
	if err := s.UpsertGPUUse([]GPUUseDay{gpuRow("2026-11-19", 101)}); err != nil { // gpu_use_day
		t.Fatal(err)
	}
	// another cluster must not be touched
	other := sample("2026-11-19")
	other.Cluster = "HOSTING"
	if err := s.Save(other); err != nil {
		t.Fatal(err)
	}
	// a row already present under the key for the same day: it must win, the label row stays (not deleted)
	pre := sample("2026-11-19")
	pre.Cluster = testKey
	if err := s.Save(pre); err != nil {
		t.Fatal(err)
	}

	moved, kept, err := s.LinkCluster("CALCOLO", testKey, now)
	if err != nil {
		t.Fatal(err)
	}
	if moved == 0 || kept == 0 {
		t.Fatalf("expected moved and kept rows, got moved=%d kept=%d", moved, kept)
	}
	if days, _ := s.Days(testKey, "2026-01-01", "2026-12-31"); len(days) != 2 {
		t.Fatalf("both snapshot days must be under the key: %+v", days)
	}
	if vr, _ := s.VMUseDays(testKey, "2026-11-19", "2026-11-19"); len(vr) != 1 || vr[0].Cluster != testKey {
		t.Fatalf("vm usage not relinked: %+v", vr)
	}
	if has, _ := s.HasVMUseDay("2026-11-19", testKey); !has {
		t.Fatal("vm_use_meta not relinked")
	}
	if gr, _ := s.GPUUseDays(testKey, "2026-11-19", "2026-11-19"); len(gr) != 1 {
		t.Fatalf("gpu usage not relinked: %+v", gr)
	}
	if left, _ := s.Days("CALCOLO", "2026-01-01", "2026-12-31"); len(left) != 1 || left[0].Day != "2026-11-19" {
		t.Fatalf("only the colliding day may stay under the label: %+v", left)
	}
	if h, _ := s.Days("HOSTING", "2026-01-01", "2026-12-31"); len(h) != 1 {
		t.Fatalf("another cluster was touched: %+v", h)
	}
	if key, ok, err := s.ClusterLink("CALCOLO"); err != nil || !ok || key != testKey {
		t.Fatalf("link not recorded: %q %v %v", key, ok, err)
	}
	// idempotent: a second run moves nothing more
	if moved2, kept2, err := s.LinkCluster("CALCOLO", testKey, now); err != nil || moved2 != 0 || kept2 != kept {
		t.Fatalf("second run: moved=%d kept=%d err=%v", moved2, kept2, err)
	}
	// a rename after the link: the new label is linked, the series stays under the key
	if _, _, err := s.LinkCluster("CALCOLO-2", testKey, now); err != nil {
		t.Fatal(err)
	}
	if key, ok, _ := s.ClusterLink("CALCOLO-2"); !ok || key != testKey {
		t.Fatal("renamed label not linked")
	}
}

func TestLinkClusterRejectsBadInput(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "l.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, c := range []struct{ label, key string }{
		{"", testKey}, {"cid:abcdefgh", testKey}, {"bad\nlabel", testKey},
		{"CALCOLO", "CALCOLO"}, {"CALCOLO", "cid:SHORT"}, {"CALCOLO", "cid:abc"}, {"CALCOLO", "cid:abcdefgh'; DROP TABLE x"},
	} {
		if _, _, err := s.LinkCluster(c.label, c.key, time.Now()); err == nil {
			t.Errorf("LinkCluster(%q, %q) must fail", c.label, c.key)
		}
	}
	if _, ok, err := s.ClusterLink("never"); err != nil || ok {
		t.Fatalf("unknown label: ok=%v err=%v", ok, err)
	}
}
