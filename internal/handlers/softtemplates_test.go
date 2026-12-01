package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-chi/chi/v5"
	"proxmox-manager/internal/config"
	"proxmox-manager/internal/snippetsync"
)

func softRouter(t *testing.T) chi.Router {
	t.Helper()
	reportSettingsTestRouter(t)
	h := &Handler{}
	r := chi.NewRouter()
	r.Get("/api/package-catalog", h.GetPackageCatalog)
	r.Get("/api/soft-templates", h.GetSoftTemplates)
	r.Post("/api/soft-templates", h.PostSoftTemplate)
	r.Put("/api/soft-templates/{id}", h.PutSoftTemplate)
	r.Delete("/api/soft-templates/{id}", h.DeleteSoftTemplate)
	return r
}

func TestSoftTemplatesLifecycle(t *testing.T) {
	r := softRouter(t)
	w := reportRequest(r, "GET", "/api/package-catalog", "")
	var cat catalogView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &cat) != nil || len(cat.Packages) < 50 || len(cat.Systems) != 8 {
		t.Fatalf("catalog %d", w.Code)
	}
	for _, p := range cat.Packages {
		if p.ID == "slurm-client" && (len(p.AvailableOn) != 5 || strings.Contains(strings.Join(p.AvailableOn, ","), "rocky")) {
			t.Errorf("slurm availability %v", p.AvailableOn)
		}
	}
	body := `{"name":"Web PHP","description":"nginx e PHP","packages":["nginx","php-fpm","git"]}`
	w = reportRequest(r, "POST", "/api/soft-templates", body)
	var made config.SoftTemplate
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &made) != nil || !config.IsSoftTemplateID(made.ID) || made.Updated == 0 {
		t.Fatalf("create %d %s", w.Code, w.Body)
	}
	if w = reportRequest(r, "POST", "/api/soft-templates", body); w.Code != 409 {
		t.Errorf("duplicate name: %d", w.Code)
	}
	w = reportRequest(r, "GET", "/api/soft-templates", "")
	var list struct {
		Templates []config.SoftTemplate `json:"templates"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Templates) != 1 || list.Templates[0].ID != made.ID {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	if w = reportRequest(r, "PUT", "/api/soft-templates/"+made.ID, `{"name":"Web PHP 2","description":"","packages":["nginx"]}`); w.Code != 200 {
		t.Fatalf("edit %d %s", w.Code, w.Body)
	}
	got, ok := config.GetSoftTemplate(made.ID)
	if !ok || got.Name != "Web PHP 2" || len(got.Packages) != 1 || got.ID != made.ID {
		t.Errorf("after edit %+v", got)
	}
	if err := config.Load(); err != nil {
		t.Fatal(err)
	}
	if again, ok := config.GetSoftTemplate(made.ID); !ok || again.Name != "Web PHP 2" {
		t.Error("not persisted")
	}
	if w = reportRequest(r, "PUT", "/api/soft-templates/p00000000", `{"name":"X","packages":["git"]}`); w.Code != 404 {
		t.Errorf("edit missing: %d", w.Code)
	}
	if w = reportRequest(r, "DELETE", "/api/soft-templates/"+made.ID, ""); w.Code != 200 {
		t.Errorf("delete %d", w.Code)
	}
	if w = reportRequest(r, "DELETE", "/api/soft-templates/"+made.ID, ""); w.Code != 404 {
		t.Errorf("delete twice %d", w.Code)
	}
}

func TestSoftTemplatesRejectBadInput(t *testing.T) {
	r := softRouter(t)
	bad := []string{
		`{"name":"","packages":["git"]}`,
		`{"name":"ok","packages":[]}`,
		`{"name":"ok","packages":["git; id"]}`,
		`{"name":"ok","packages":["nope"]}`,
		`{"name":"ok","packages":["git","git"]}`,
		`{"name":"<b>x</b>","packages":["git"]}`,
		`{"name":"ok","description":"<script>","packages":["git"]}`,
		`{"name":"ok","packages":["git"],"extra":1}`,
		`{"name":"ok","packages":["git"]} {}`,
		`not json`,
		`{"name":"` + strings.Repeat("a", 60) + `","packages":["git"]}`,
	}
	for _, b := range bad {
		if w := reportRequest(r, "POST", "/api/soft-templates", b); w.Code != 400 {
			t.Errorf("accepted %.40s: %d", b, w.Code)
		}
	}
	if got := config.SoftTemplates(); len(got) != 0 {
		t.Errorf("something was saved: %v", got)
	}
	for _, id := range []string{"x", "p1234567", "pGGGGGGGG", "p123456789"} {
		if w := reportRequest(r, "DELETE", "/api/soft-templates/"+id, ""); w.Code != 400 {
			t.Errorf("id %s: %d", id, w.Code)
		}
	}
}

func TestSoftTemplatesLimit(t *testing.T) {
	r := softRouter(t)
	for i := 0; i < config.SoftTemplatesMax; i++ {
		w := reportRequest(r, "POST", "/api/soft-templates", `{"name":"t`+strings.Repeat("a", i%5)+`-`+string(rune('a'+i%26))+string(rune('a'+i/26))+`","packages":["git"]}`)
		if w.Code != 200 {
			t.Fatalf("create %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := reportRequest(r, "POST", "/api/soft-templates", `{"name":"one more","packages":["git"]}`); w.Code != 409 {
		t.Errorf("over the limit: %d", w.Code)
	}
}

type fakeTemplateAPI struct{ cfg map[int]string }

func (f fakeTemplateAPI) GetClusterResources(string) (json.RawMessage, error) {
	return json.RawMessage(`[{"type":"qemu","vmid":9000,"node":"n1","template":1,"status":"stopped"},
{"type":"qemu","vmid":9001,"node":"n1","template":1,"status":"stopped"},{"type":"qemu","vmid":100,"node":"n1","status":"running"}]`), nil
}
func (f fakeTemplateAPI) GetVMConfig(_ string, id int) (json.RawMessage, error) {
	return json.RawMessage(`{"cicustom":"` + f.cfg[id] + `"}`), nil
}

func TestProfileSnippetsJoinTheSyncPlan(t *testing.T) {
	reportSettingsTestRouter(t)
	tree := fstest.MapFS{
		"bin/pmgr-os.sh":         {Data: []byte("#!/bin/bash\n")},
		"os.d/debian-13.conf":    {Data: []byte("SNIPPET=vendor_debian_13.yaml\n")},
		"os.d/ubuntu-24.04.conf": {Data: []byte("SNIPPET=vendor_ubuntu_24.04.yaml\n")},
	}
	render := func(_ context.Context, _ string, args, _ []string) error {
		for _, n := range []string{"vendor_debian_13.yaml", "vendor_ubuntu_24.04.yaml"} {
			if err := os.WriteFile(filepath.Join(args[1], n), []byte("#cloud-config\nruncmd:\n    - apt update\n\n    - reboot\n"), 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	base, err := snippetsync.NewBuilderWithRenderer(tree, render).Build(context.Background(), "standard")
	if err != nil {
		t.Fatal(err)
	}
	api := fakeTemplateAPI{cfg: map[int]string{9000: "vendor=local:snippets/vendor_debian_13.yaml", 9001: "user=local:snippets/x.yaml"}}

	// no saved profile: the bundle is returned unchanged
	same, err := withProfileSnippets(api, base)
	if err != nil || same != base {
		t.Fatalf("no profiles: %v", err)
	}
	made, err := config.AddSoftTemplate(config.SoftTemplate{Name: "Web", Packages: []string{"nginx", "git"}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := withProfileSnippets(api, base)
	if err != nil {
		t.Fatal(err)
	}
	// only the release the cluster has a template for (debian 13), not ubuntu 24.04
	key := "snippets/vendor_debian_13_" + made.ID + ".yaml"
	f, ok := got.Find(key)
	if !ok || len(got.Files) != len(base.Files)+1 || !strings.Contains(string(f.Content()), "nginx") {
		t.Fatalf("profile snippet missing: %v %d", ok, len(got.Files))
	}
	if _, ok := got.Find("snippets/vendor_ubuntu_24.04_" + made.ID + ".yaml"); ok {
		t.Error("a release without template got a profile snippet")
	}
	if got.Digest == base.Digest || len(base.Files) != len(got.Files)-1 {
		t.Error("the cached base bundle must stay unchanged")
	}
	// a client that cannot read templates: no profile files, never a guess
	if b2, err := withProfileSnippets(struct{}{}, base); err != nil || b2 != base {
		t.Error("client without template API")
	}
	if vendorSnippetOf("vendor=local:snippets/vendor_debian_13.yaml,user=local:snippets/u.yaml") != "vendor_debian_13.yaml" || vendorSnippetOf("user=local:snippets/u.yaml") != "" || vendorSnippetOf("vendor=local:snippets/../x.yaml") != "" {
		t.Error("cicustom parsing")
	}
}
