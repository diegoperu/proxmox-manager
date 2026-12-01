package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"proxmox-manager/internal/config"
	"proxmox-manager/internal/nodessh"
	"proxmox-manager/internal/snippetsync"
)

type fakeProfileAPI struct{ cicustom string }

func (f fakeProfileAPI) GetVMConfig(string, int) (json.RawMessage, error) {
	return json.RawMessage(`{"template":1,"name":"tpl","cicustom":"` + f.cicustom + `"}`), nil
}
func (f fakeProfileAPI) GetClusterStatus() (json.RawMessage, error) {
	return json.RawMessage(testClusterStatus), nil
}

func profileBuilder() *snippetsync.Builder {
	tree := fstest.MapFS{
		"bin/pmgr-os.sh":      {Data: []byte("#!/bin/bash\n")},
		"os.d/debian-13.conf": {Data: []byte("SNIPPET=vendor_debian_13.yaml\n")},
	}
	render := func(_ context.Context, _ string, args, _ []string) error {
		return os.WriteFile(filepath.Join(args[1], "vendor_debian_13.yaml"), []byte("#cloud-config\nruncmd:\n    - apt update\n\n    - reboot\n"), 0o644)
	}
	return snippetsync.NewBuilderWithRenderer(tree, render)
}

// a node that really receives what is pushed: the listing is updated with the hash of the staged files
func receivingSSH() *fakeSSH {
	f := &fakeSSH{pinned: map[string]string{"192.0.2.1": fpA}, lists: map[string]nodessh.Listing{"192.0.2.1": {Entries: []nodessh.Entry{}}}}
	f.onPush = func(host, dir, remote string) {
		entries, _ := os.ReadDir(dir)
		l := f.lists[host]
		for _, e := range entries {
			data, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			sum := sha256.Sum256(data)
			l.Entries = append(l.Entries, nodessh.Entry{Path: remote + "/" + e.Name(), Hash: hex.EncodeToString(sum[:])})
		}
		f.lists[host] = l
	}
	return f
}

func profilePlan(t *testing.T, req provReq) provPlan {
	t.Helper()
	req.TemplateNode, req.TemplateVMID, req.TargetNode, req.Name, req.Cores, req.Memory, req.DiskDevice = "n1", 9000, "n1", "vm1", 1, 1024, "virtio0"
	p, err := validateProvReq(req)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func refusalReason(err error) string {
	var r *provRefusal
	if errors.As(err, &r) {
		return r.Reason
	}
	if err != nil {
		return "error:" + err.Error()
	}
	return ""
}

func TestPrepareProfileOneOffSelection(t *testing.T) {
	reportSettingsTestRouter(t)
	f := receivingSSH()
	h := &Handler{}
	h.SetNodeSSH(f)
	h.SetSnippetBuilder(profileBuilder())
	api := fakeProfileAPI{cicustom: "user=local:snippets/u.yaml,vendor=local:snippets/vendor_debian_13.yaml"}
	cl := config.ClusterConfig{Label: "C"}

	none := profilePlan(t, provReq{})
	if err := h.prepareProfile(context.Background(), api, 0, cl, &none); err != nil || none.cicustom != "" || len(f.pushed) != 0 {
		t.Fatalf("no packages: %v %q", err, none.cicustom)
	}

	p := profilePlan(t, provReq{Packages: []string{"nginx", "git", "slurm-client"}})
	if err := h.prepareProfile(context.Background(), api, 0, cl, &p); err != nil {
		t.Fatal(err)
	}
	key := snippetsync.SelectionKey([]string{"nginx", "git", "slurm-client"})
	want := "user=local:snippets/u.yaml,vendor=local:snippets/vendor_debian_13_" + key + ".yaml"
	if p.cicustom != want || len(f.pushed) != 1 || f.pushed[0] != "192.0.2.1 snippets" {
		t.Fatalf("cicustom %q pushed %v", p.cicustom, f.pushed)
	}
	if !strings.Contains(p.profileNote, "3 pacchetti") && !strings.Contains(p.profileNote, "pacchetti al primo avvio") {
		t.Errorf("note %q", p.profileNote)
	}
	// the same selection again: already on the node, nothing pushed
	q := profilePlan(t, provReq{Packages: []string{"git", "nginx", "slurm-client"}})
	if err := h.prepareProfile(context.Background(), api, 0, cl, &q); err != nil || len(f.pushed) != 1 || q.cicustom != want {
		t.Fatalf("second time: %v pushed %v", err, f.pushed)
	}
}

func TestPrepareProfileSavedMustBeSynchronised(t *testing.T) {
	reportSettingsTestRouter(t)
	f := receivingSSH()
	h := &Handler{}
	h.SetNodeSSH(f)
	h.SetSnippetBuilder(profileBuilder())
	api := fakeProfileAPI{cicustom: "vendor=local:snippets/vendor_debian_13.yaml"}
	s, err := config.AddSoftTemplate(config.SoftTemplate{Name: "Web", Packages: []string{"nginx"}})
	if err != nil {
		t.Fatal(err)
	}
	p := profilePlan(t, provReq{Profile: s.ID})
	if r := refusalReason(h.prepareProfile(context.Background(), api, 0, config.ClusterConfig{}, &p)); r != "profile_not_synced" || len(f.pushed) != 0 || p.cicustom != "" {
		t.Fatalf("not synced: %s pushed %v", r, f.pushed)
	}
	// put the exact file on the node (as the synchronisation would), then it is accepted without any push
	bundle, _ := profileBuilder().Build(context.Background(), "standard")
	files, _ := withProfileSnippets(fakeTemplateAPI{cfg: map[int]string{9000: "vendor=local:snippets/vendor_debian_13.yaml", 9001: ""}}, bundle)
	pf, ok := files.Find("snippets/vendor_debian_13_" + s.ID + ".yaml")
	if !ok {
		t.Fatal("profile file not in the plan")
	}
	f.lists["192.0.2.1"] = nodessh.Listing{Entries: []nodessh.Entry{{Path: pf.Key(), Hash: pf.Hash}}}
	if err := h.prepareProfile(context.Background(), api, 0, config.ClusterConfig{}, &p); err != nil || len(f.pushed) != 0 || p.cicustom != "vendor=local:snippets/"+pf.Path {
		t.Fatalf("synced: %v %q pushed %v", err, p.cicustom, f.pushed)
	}
	// a stale copy (different content) is refused, never used
	f.lists["192.0.2.1"] = nodessh.Listing{Entries: []nodessh.Entry{{Path: pf.Key(), Hash: strings.Repeat("0", 64)}}}
	p2 := profilePlan(t, provReq{Profile: s.ID})
	if r := refusalReason(h.prepareProfile(context.Background(), api, 0, config.ClusterConfig{}, &p2)); r != "profile_not_synced" {
		t.Errorf("stale: %s", r)
	}
	gone := profilePlan(t, provReq{Profile: "p00000000"})
	if r := refusalReason(h.prepareProfile(context.Background(), api, 0, config.ClusterConfig{}, &gone)); r != "profile_unknown" {
		t.Errorf("unknown profile: %s", r)
	}
}

func TestPrepareProfileRefusals(t *testing.T) {
	reportSettingsTestRouter(t)
	cl := config.ClusterConfig{}
	pk := func() provPlan { return profilePlan(t, provReq{Packages: []string{"nginx"}}) }
	newH := func(f *fakeSSH) *Handler {
		h := &Handler{}
		h.SetNodeSSH(f)
		h.SetSnippetBuilder(profileBuilder())
		return h
	}
	good := fakeProfileAPI{cicustom: "vendor=local:snippets/vendor_debian_13.yaml"}
	cases := []struct {
		name string
		h    *Handler
		api  fakeProfileAPI
		want string
	}{
		{"no ssh", &Handler{}, good, "profile_unavailable"},
		{"other storage", newH(receivingSSH()), fakeProfileAPI{cicustom: "vendor=nfs:snippets/vendor_debian_13.yaml"}, "profile_template"},
		{"no vendor", newH(receivingSSH()), fakeProfileAPI{cicustom: "user=local:snippets/u.yaml"}, "profile_template"},
		{"foreign snippet", newH(receivingSSH()), fakeProfileAPI{cicustom: "vendor=local:snippets/mine.yaml"}, "profile_template"},
		{"node not pinned", newH(&fakeSSH{pinned: map[string]string{}, lists: map[string]nodessh.Listing{}}), good, "profile_node"},
		{"push fails", newH(&fakeSSH{pinned: map[string]string{"192.0.2.1": fpA}, lists: map[string]nodessh.Listing{"192.0.2.1": {}}, pushErr: errors.New("rsync")}), good, "profile_delivery"},
		{"push not landed", newH(&fakeSSH{pinned: map[string]string{"192.0.2.1": fpA}, lists: map[string]nodessh.Listing{"192.0.2.1": {}}}), good, "profile_delivery"},
	}
	for _, c := range cases {
		p := pk()
		if r := refusalReason(c.h.prepareProfile(context.Background(), c.api, 0, cl, &p)); r != c.want || p.cicustom != "" {
			t.Errorf("%s: %s (cicustom %q)", c.name, r, p.cicustom)
		}
	}
	// a selection that installs nothing on this release
	h := newH(receivingSSH())
	p := profilePlan(t, provReq{Packages: []string{"nikto"}})
	if r := refusalReason(h.prepareProfile(context.Background(), good, 0, cl, &p)); r != "profile_empty" {
		t.Errorf("empty: %s", r)
	}
}

func TestProvReqProfileValidation(t *testing.T) {
	base := provReq{TemplateNode: "n1", TemplateVMID: 9000, TargetNode: "n1", Name: "vm1", Cores: 1, Memory: 1024, DiskDevice: "virtio0"}
	for name, mod := range map[string]func(*provReq){
		"both":    func(r *provReq) { r.Profile, r.Packages = "p0000000a", []string{"git"} },
		"bad id":  func(r *provReq) { r.Profile = "../x" },
		"bad pkg": func(r *provReq) { r.Packages = []string{"git; id"} },
		"dup pkg": func(r *provReq) { r.Packages = []string{"git", "git"} },
		"too many": func(r *provReq) {
			r.Packages = make([]string, 81)
			for i := range r.Packages {
				r.Packages[i] = "p" + strings.Repeat("a", i%30+1) + string(rune('a'+i%26))
			}
		},
	} {
		r := base
		mod(&r)
		if _, err := validateProvReq(r); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	r := base
	r.Profile = "p0000000a"
	if _, err := validateProvReq(r); err != nil {
		t.Error(err)
	}
	if withVendor("user=local:snippets/u.yaml, vendor=local:snippets/a.yaml,network=local:snippets/n.yaml", "local:snippets/b.yaml") != "user=local:snippets/u.yaml,network=local:snippets/n.yaml,vendor=local:snippets/b.yaml" {
		t.Error("withVendor")
	}
}
