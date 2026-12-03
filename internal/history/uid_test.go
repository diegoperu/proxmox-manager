package history

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// D161: the Proxmox VE 9.3 guest uid is stored next to the instance id, validated, and optional.
func TestUIDStoredAndValidated(t *testing.T) {
	s, err := New(filepath.Join(t.TempDir(), "u.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const uid = "25yheybse7bdnnqbcv2z"

	v := vmRow("2026-11-19", 101, "u:aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	v.UID = uid
	g := gpuRow("2026-11-19", 101)
	g.UID = uid
	if err := s.SaveVMUseDay("2026-11-19", "CALCOLO", []VMUseDay{v, vmRow("2026-11-19", 102, "l:2026-11-19")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertGPUUse([]GPUUseDay{g, gpuRow("2026-11-19", 102)}); err != nil {
		t.Fatal(err)
	}
	vr, _ := s.VMUseDays("CALCOLO", "2026-11-19", "2026-11-19")
	gr, _ := s.GPUUseDays("CALCOLO", "2026-11-19", "2026-11-19")
	if len(vr) != 2 || vr[0].UID != uid || vr[1].UID != "" {
		t.Fatalf("vm uid not round-tripped: %+v", vr)
	}
	if len(gr) != 2 || gr[0].UID != uid || gr[1].UID != "" {
		t.Fatalf("gpu uid not round-tripped: %+v", gr)
	}
	last, found, err := s.VMUseLastBefore("CALCOLO", 101, "qemu", "2026-11-20")
	if err != nil || !found || last.UID != uid {
		t.Fatalf("last row must carry the uid: %+v %v %v", last, found, err)
	}
	// the uid can be filled in later on the same instance (a 9.3 node rewrote the config)
	g2 := gpuRow("2026-11-19", 102)
	g2.UID = "mg7dokamwqrlr2mgdb32"
	if err := s.UpsertGPUUse([]GPUUseDay{g2}); err != nil {
		t.Fatal(err)
	}
	if gr, _ = s.GPUUseDays("CALCOLO", "2026-11-19", "2026-11-19"); gr[1].UID != "mg7dokamwqrlr2mgdb32" {
		t.Fatalf("uid not linked on upsert: %+v", gr[1])
	}
	for _, bad := range []string{"SHORT", "25YHEYBSE7BDNNQBCV2Z", "25yheybse7bdnnqbcv2z1", "25yheybse7bdnnqbcv2'", "../etc/passwd/aaaaaa"} {
		b := vmRow("2026-11-19", 103, "l:2026-11-19")
		b.UID = bad
		if ValidVMUse(b) == nil {
			t.Errorf("vm uid %q must be rejected", bad)
		}
		bg := gpuRow("2026-11-19", 103)
		bg.UID = bad
		if ValidGPUUse(bg) == nil {
			t.Errorf("gpu uid %q must be rejected", bad)
		}
	}
	if !InstPattern.MatchString("i:" + uid) || InstPattern.MatchString("i:SHORT") {
		t.Error("instance pattern must accept i:<uid> only")
	}
}

// An existing database without the uid columns is upgraded in place and keeps its rows.
func TestUIDColumnMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveVMUseDay("2026-11-19", "CALCOLO", []VMUseDay{vmRow("2026-11-19", 101, "l:2026-11-19")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertGPUUse([]GPUUseDay{gpuRow("2026-11-19", 101)}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`ALTER TABLE vm_use_day DROP COLUMN uid`, `ALTER TABLE gpu_use_day DROP COLUMN uid`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err = New(path)
	if err != nil {
		t.Fatalf("reopening an old schema: %v", err)
	}
	defer s.Close()
	vr, err := s.VMUseDays("CALCOLO", "2026-11-19", "2026-11-19")
	if err != nil || len(vr) != 1 || vr[0].UID != "" {
		t.Fatalf("old vm rows must survive with an empty uid: %+v %v", vr, err)
	}
	gr, err := s.GPUUseDays("CALCOLO", "2026-11-19", "2026-11-19")
	if err != nil || len(gr) != 1 || gr[0].UID != "" {
		t.Fatalf("old gpu rows must survive with an empty uid: %+v %v", gr, err)
	}
}
