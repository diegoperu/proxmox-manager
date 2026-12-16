package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"proxmox-manager/internal/config"
)

func deleteRequest(h *Handler, kind, node, vmid, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("DELETE", "/api/nodes/x/"+kind+"/y", strings.NewReader(body))
	rc := chi.NewRouteContext()
	rc.URLParams.Add("node", node)
	rc.URLParams.Add("vmid", vmid)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rc))
	rec := httptest.NewRecorder()
	if kind == "lxc" {
		h.DeleteContainer(rec, r)
	} else {
		h.DeleteVM(rec, r)
	}
	return rec
}

// Invalid input never reaches Proxmox (Handler{} has no client).
func TestDeleteGuestValidatesBeforeAnyCall(t *testing.T) {
	for _, c := range []struct{ node, vmid, body string }{
		{"bad name", "174", `{"confirm":"a"}`},
		{"n1", "0", `{"confirm":"a"}`},
		{"n1", "abc", `{"confirm":"a"}`},
		{"n1", "174", ``},
		{"n1", "174", `{"confirm":"a","force":1}`},
		{"n1", "174", `{"confirm":"a"}{}`},
		{"n1", "174", `{"confirm":"` + strings.Repeat("a", 2000) + `"}`},
	} {
		if rec := deleteRequest(&Handler{}, "qemu", c.node, c.vmid, c.body); rec.Code != 400 {
			t.Errorf("%+v: %d %s", c, rec.Code, rec.Body)
		}
	}
}

func TestDeleteGuest(t *testing.T) {
	var cfg, status, exit string
	var deleteCode int
	var deleted []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "DELETE":
			deleted = append(deleted, r.URL.Path+"?"+r.URL.RawQuery)
			if deleteCode != 0 {
				w.WriteHeader(deleteCode)
				return
			}
			w.Write([]byte(`{"data":"UPID:n1:00000001:00000001:00000001:qmdestroy:174:root@pam:"}`))
		case strings.HasSuffix(r.URL.Path, "/config"):
			w.Write([]byte(`{"data":` + cfg + `}`))
		case strings.HasSuffix(r.URL.Path, "/status/current"):
			w.Write([]byte(`{"data":` + status + `}`))
		case strings.Contains(r.URL.Path, "/tasks/"):
			w.Write([]byte(`{"data":{"status":"stopped","exitstatus":"` + exit + `"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldDir, _ := os.Getwd()
	old := config.Get()
	os.Chdir(t.TempDir())
	t.Cleanup(func() { config.Update(old); os.Chdir(oldDir) })
	os.WriteFile("config.json", []byte(`{"clusters":[{"label":"c","url":"`+srv.URL+`","api_token":"pmgr@pve!manager=11111111-2222-3333-4444-555555555555"}]}`), 0o600)
	if err := config.Load(); err != nil {
		t.Fatal(err)
	}
	h := New()
	const stopped, vm = `{"status":"stopped"}`, `{"name":"web-1"}`
	for _, c := range []struct {
		title, kind, cfg, status, confirm, exit string
		deleteCode, code                        int
		reason                                  string
		sent                                    bool
	}{
		{"vm", "qemu", vm, stopped, "web-1", "OK", 0, 200, "", true},
		{"container", "lxc", `{"hostname":"web-1"}`, stopped, "web-1", "OK", 0, 200, "", true},
		{"no name: the VMID", "qemu", `{}`, stopped, "174", "OK", 0, 200, "", true},
		{"wrong name", "qemu", vm, stopped, "web-2", "OK", 0, 409, "name_mismatch", false},
		{"running", "qemu", vm, `{"status":"running"}`, "web-1", "OK", 0, 409, "not_stopped", false},
		{"unknown state", "qemu", vm, `{}`, "web-1", "OK", 0, 409, "not_stopped", false},
		{"template", "qemu", `{"name":"web-1","template":1}`, stopped, "web-1", "OK", 0, 409, "template", false},
		{"locked", "qemu", `{"name":"web-1","lock":"backup"}`, stopped, "web-1", "OK", 0, 409, "locked", false},
		{"protected", "lxc", `{"hostname":"web-1","protection":"1"}`, stopped, "web-1", "OK", 0, 409, "protected", false},
		{"unreadable", "qemu", `"x"`, stopped, "web-1", "OK", 0, 502, "not_confirmed", false},
		{"forbidden", "qemu", vm, stopped, "web-1", "OK", 403, 403, "forbidden", true},
		{"task failed", "qemu", vm, stopped, "web-1", "storage error", 0, 502, "task_failed", true},
	} {
		cfg, status, exit, deleteCode, deleted = c.cfg, c.status, c.exit, c.deleteCode, nil
		rec := deleteRequest(h, c.kind, "n1", "174", `{"confirm":"`+c.confirm+`"}`)
		if rec.Code != c.code || (c.reason != "" && reasonOf(rec) != c.reason) {
			t.Errorf("%s: %d %s", c.title, rec.Code, rec.Body)
		}
		want := ""
		if c.sent {
			want = "/api2/json/nodes/n1/" + c.kind + "/174?purge=1&destroy-unreferenced-disks=0"
		}
		if got := strings.Join(deleted, ","); got != want {
			t.Errorf("%s: sent %q", c.title, got)
		}
	}
}
