package snippetsync

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"proxmox-manager/internal/pkgcatalog"
)

func baseFile(t *testing.T, name string) File {
	t.Helper()
	return newFile("snippets", name, []byte("#cloud-config\n\nruncmd:\n    - apt update\n    - sudo systemctl restart fail2ban\n\n    - reboot\n"), false)
}

func TestProfileFileInsertsBlockBeforeReboot(t *testing.T) {
	c, _ := pkgcatalog.Get()
	f, res, err := ProfileFile(baseFile(t, "vendor_ubuntu_24.04.yaml"), c, []string{"nginx", "git", "slurm-client"}, "ubuntu-24.04", "pabcdef01")
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != "vendor_ubuntu_24.04_pabcdef01.yaml" || f.Dir != "snippets" {
		t.Fatalf("name %s/%s", f.Dir, f.Path)
	}
	text := string(f.data)
	if !strings.HasSuffix(text, "    # pmgr:profile-end\n    - reboot\n") || strings.Count(text, "    - reboot") != 1 {
		t.Fatalf("reboot must stay last and unique:\n%s", text)
	}
	for _, want := range []string{"for p in git nginx slurm-client;", "apt-get install -y \"$p\"", "systemctl enable --now nginx || true"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if len(res.Skipped) != 0 {
		t.Errorf("skipped %v", res.Skipped)
	}
	r, _, err := ProfileFile(baseFile(t, "vendor_rocky_9.yaml"), c, []string{"nginx", "slurm-client", "git"}, "rocky-9", "pabcdef01")
	if err != nil {
		t.Fatal(err)
	}
	rt := string(r.data)
	if !strings.Contains(rt, "dnf install -y") || strings.Contains(rt, "slurm-client") || strings.Contains(rt, "apt-get") {
		t.Errorf("rocky:\n%s", rt)
	}
	// same inputs, same bytes
	f2, _, _ := ProfileFile(baseFile(t, "vendor_ubuntu_24.04.yaml"), c, []string{"nginx", "git", "slurm-client"}, "ubuntu-24.04", "pabcdef01")
	if f.Hash != f2.Hash {
		t.Error("not deterministic")
	}
}

func TestProfileFileRejects(t *testing.T) {
	c, _ := pkgcatalog.Get()
	b := baseFile(t, "vendor_ubuntu_24.04.yaml")
	for _, ids := range [][]string{{"nope"}, {"git; id"}, {"$(id)"}} {
		if _, _, err := ProfileFile(b, c, ids, "ubuntu-24.04", "pabcdef01"); err == nil {
			t.Errorf("ids %v accepted", ids)
		}
	}
	for _, key := range []string{"", "q1234567", "pXYZ", "p../x", "pabcdef01\nreboot", "pabcdef0123456789"} {
		if _, _, err := ProfileFile(b, c, []string{"git"}, "ubuntu-24.04", key); err == nil {
			t.Errorf("key %q accepted", key)
		}
	}
	if _, _, err := ProfileFile(b, c, []string{"git"}, "windows", "pabcdef01"); err == nil {
		t.Error("unknown OS accepted")
	}
	noReboot := newFile("snippets", "vendor_ubuntu_24.04.yaml", []byte("#cloud-config\nruncmd:\n    - echo hi\n"), false)
	if _, _, err := ProfileFile(noReboot, c, []string{"git"}, "ubuntu-24.04", "pabcdef01"); err == nil {
		t.Error("snippet without final reboot accepted")
	}
}

func TestOSSnippetsAndSelectionKey(t *testing.T) {
	fsys := fstest.MapFS{
		"os.d/ubuntu-22.04.conf": {Data: []byte("FAMILY=ubuntu\nSNIPPET=vendor_ubuntu.yaml\n")},
		"os.d/rocky-9.conf":      {Data: []byte("SNIPPET=vendor_rocky_9.yaml\n")},
		"os.d/other.conf":        {Data: []byte("SNIPPET=vendor_other.yaml\n")},
	}
	m, err := OSSnippets(fsys)
	if err != nil || len(m) != 2 || m["ubuntu-22.04"] != "vendor_ubuntu.yaml" || OSOfSnippet(m, "vendor_rocky_9.yaml") != "rocky-9" || OSOfSnippet(m, "x") != "" {
		t.Fatalf("%v %v", m, err)
	}
	if SelectionKey([]string{"b", "a"}) != SelectionKey([]string{"a", "b"}) || SelectionKey([]string{"a"}) == SelectionKey([]string{"b"}) {
		t.Error("selection key must depend only on the set")
	}
	if k := SelectionKey([]string{"a"}); len(k) != 13 || k[0] != 'x' {
		t.Errorf("key %s", k)
	}
}

func TestBundleWithKeepsTheCachedBundle(t *testing.T) {
	b := &Bundle{Profile: "standard", Files: []File{baseFile(t, "vendor_a.yaml")}}
	b.Digest = digest(b.Files)
	n := b.With([]File{baseFile(t, "vendor_b.yaml")})
	if len(b.Files) != 1 || len(n.Files) != 2 || n.Digest == b.Digest {
		t.Fatalf("%d %d", len(b.Files), len(n.Files))
	}
	if _, ok := n.Find("snippets/vendor_b.yaml"); !ok {
		t.Error("find")
	}
}

func TestStageModesIgnoreTheUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	b := &Bundle{Files: []File{baseFile(t, "vendor_a.yaml"), newFile("pmgr-scripts", "bin/x.sh", []byte("#!/bin/sh\n"), true)}}
	for dir, want := range map[string]os.FileMode{"snippets": 0o644, "pmgr-scripts": 0o755} {
		stage, err := Stage(b, dir, []string{"snippets/vendor_a.yaml", "pmgr-scripts/bin/x.sh"})
		if err != nil || stage == "" {
			t.Fatal(err)
		}
		name := "vendor_a.yaml"
		if dir == "pmgr-scripts" {
			name = "bin/x.sh"
		}
		st, err := os.Stat(filepath.Join(stage, name))
		os.RemoveAll(stage)
		if err != nil || st.Mode().Perm() != want {
			t.Errorf("%s: %v %v", dir, st.Mode().Perm(), err)
		}
	}
}
