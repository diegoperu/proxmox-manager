package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"proxmox-manager/internal/auth"
	"proxmox-manager/internal/handlers"

	"github.com/go-chi/chi/v5"
)

// The page sends every protected action first without a code: that must not lock the account (D206).
// A wrong code still counts.
func TestMissingCodeIsNotAFailedAttempt(t *testing.T) {
	store, _ := newAuthStore(t)
	router := buildRouter(handlers.New(), &auth.Handlers{Store: store}, store, nil)
	adm := login(t, store, "capo", auth.RoleAdmin)
	const path, body = "/api/node-commands", `{"command":"reboot","nodes":[]}`
	for i := range 30 { // more than the limits per account and per address
		if rp := call(router, "POST", path, adm, true, "", body); rp.code != http.StatusForbidden || rp.body["reason"] != "step_up" {
			t.Fatalf("request %d: %+v", i, rp)
		}
	}
	if rp := call(router, "POST", path, adm, true, adm.code(), body); denied(rp) || rp.code == http.StatusTooManyRequests {
		t.Fatalf("blocked by requests without a code: %+v", rp)
	}
	const pw = "password di prova lunga"
	if _, _, err := store.Login("capo", pw, adm.code(), "10.0.0.7"); err != nil {
		t.Fatalf("login blocked: %v", err)
	}
	// Same steps with wrong codes: a correct login is refused.
	other := login(t, store, "altro", auth.RoleAdmin)
	for range 5 {
		call(router, "POST", path, other, true, "000000", body)
	}
	if _, _, err := store.Login("altro", pw, other.code(), "10.0.0.8"); err == nil {
		t.Fatal("wrong codes no longer lock the account")
	}
}

func TestAuditHasOneRowPerTarget(t *testing.T) {
	store, _ := newAuthStore(t)
	adm := login(t, store, "capo", auth.RoleAdmin)
	root := chi.NewRouter()
	root.Use(authorize(root, store, nil))
	root.Post("/api/node-commands", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cluster") == "2" {
			auth.NoteAudit(r.Context(), "node=n1 cmd=reboot", 200)
			auth.NoteAudit(r.Context(), "node=n2 cmd=reboot", 502)
		}
	})
	rows := func() string {
		list, err := store.ListAudit(auth.AuditFilter{Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, e := range list {
			if e.Action == "POST /api/node-commands" {
				out = append(out, fmt.Sprintf("%s %s %d", e.User, e.Target, e.Status))
			}
		}
		slices.Sort(out)
		return strings.Join(out, "; ")
	}
	call(root, "POST", "/api/node-commands?cluster=2", adm, true, adm.code(), "{}")
	if got := rows(); got != "capo cluster=2 node=n1 cmd=reboot 200; capo cluster=2 node=n2 cmd=reboot 502" {
		t.Fatal(got)
	}
	// Without notes: one row for the request, as for every other action.
	call(root, "POST", "/api/node-commands?cluster=3", adm, true, adm.code(), "{}")
	if got := rows(); !strings.HasSuffix(got, "; capo cluster=3 200") {
		t.Fatal(got)
	}
}
