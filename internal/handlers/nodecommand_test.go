package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"proxmox-manager/internal/auth"
)

type fakeNodes struct {
	mu     sync.Mutex
	status string
	fail   map[string]error
	sent   []string
	down   bool // the entry node has gone: nothing else gets through
	entry  string
	gate   chan struct{}
}

func (f *fakeNodes) GetClusterStatus() (json.RawMessage, error) {
	if f.status == "" {
		return nil, errors.New("timeout")
	}
	return json.RawMessage(f.status), nil
}

func (f *fakeNodes) NodeCommand(node, cmd string) (json.RawMessage, error) {
	if f.gate != nil {
		<-f.gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil, errors.New("connection refused")
	}
	if err := f.fail[node]; err != nil {
		return nil, err
	}
	f.sent = append(f.sent, node+" "+cmd)
	if node == f.entry {
		f.down = true
	}
	return nil, nil
}

func threeNodesStatus() string {
	return `[{"type":"cluster","name":"c"},{"type":"node","name":"n1","online":1,"local":1},{"type":"node","name":"n2","online":1,"local":0},{"type":"node","name":"n3","online":1,"local":0},{"type":"node","name":"n4","online":0,"local":0}]`
}

func nodeCommand(f *fakeNodes, body string) (*httptest.ResponseRecorder, *auth.AuditNotes) {
	h := &Handler{nodeCommandAPI: f}
	ctx, notes := auth.WithAuditNotes(context.Background())
	w := httptest.NewRecorder()
	h.PostNodeCommands(w, httptest.NewRequestWithContext(ctx, "POST", "/api/node-commands", strings.NewReader(body)))
	return w, notes
}

func statuses(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct{ Results []nodeCommandResult }
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, r := range v.Results {
		out = append(out, r.Node+":"+r.Status)
	}
	return strings.Join(out, " ")
}

func TestNodeCommandsEntryNodeLast(t *testing.T) {
	f := &fakeNodes{status: threeNodesStatus(), entry: "n1"}
	w, notes := nodeCommand(f, `{"command":"shutdown","nodes":["n1","n2","n3","n4"]}`)
	if got := statuses(t, w); got != "n1:ok n2:ok n3:ok n4:offline" {
		t.Fatal(got)
	}
	if len(f.sent) != 3 || f.sent[2] != "n1 shutdown" {
		t.Errorf("order: %v", f.sent)
	}
	if list := notes.List(); len(list) != 4 || list[0] != (auth.AuditNote{Target: "node=n1 cmd=shutdown", Status: 200}) || list[3].Status != 409 {
		t.Errorf("%+v", list)
	}
}

func TestNodeCommandsHoldTheEntryNodeAfterAFailure(t *testing.T) {
	for _, tc := range []struct{ err, want string }{
		{"proxmox 403 on /nodes/n2/status: denied", "refused"},
		{"proxmox 500 on /nodes/n2/status: no", "refused"},
		{"proxmox 595 on /nodes/n2/status: no route", "unknown"},
		{"POST /nodes/n2/status: context deadline exceeded", "unknown"},
	} {
		f := &fakeNodes{status: threeNodesStatus(), entry: "n1", fail: map[string]error{"n2": errors.New(tc.err + " SECRET-DETAIL")}}
		w, _ := nodeCommand(f, `{"command":"reboot","nodes":["n1","n2","n3"]}`)
		if got := statuses(t, w); got != "n1:held n2:"+tc.want+" n3:ok" {
			t.Errorf("%s: %s", tc.err, got)
		}
		if slices.Contains(f.sent, "n1 reboot") || strings.Contains(w.Body.String(), "SECRET-DETAIL") {
			t.Errorf("%s: sent %v, %s", tc.err, f.sent, w.Body)
		}
	}
}

func TestNodeCommandsRefusedBeforeSending(t *testing.T) {
	for name, tc := range map[string]struct {
		status, body string
		code         int
	}{
		"command":       {threeNodesStatus(), `{"command":"wakeonlan","nodes":["n2"]}`, 400},
		"no nodes":      {threeNodesStatus(), `{"command":"reboot","nodes":[]}`, 400},
		"unknown field": {threeNodesStatus(), `{"command":"reboot","nodes":["n2"],"force":1}`, 400},
		"traversal":     {threeNodesStatus(), `{"command":"reboot","nodes":["n2","../n3"]}`, 400},
		"repeated":      {threeNodesStatus(), `{"command":"reboot","nodes":["n2","n2"]}`, 400},
		"not a member":  {threeNodesStatus(), `{"command":"reboot","nodes":["n2","n9"]}`, 409},
		"unreadable":    {"", `{"command":"reboot","nodes":["n2"]}`, 502},
		"entry unknown": {`[{"type":"node","name":"n2","online":1}]`, `{"command":"reboot","nodes":["n2"]}`, 502},
	} {
		f := &fakeNodes{status: tc.status}
		w, notes := nodeCommand(f, tc.body)
		if w.Code != tc.code || len(f.sent) != 0 || len(notes.List()) != 0 {
			t.Errorf("%s: %d %s sent %v", name, w.Code, w.Body, f.sent)
		}
	}
}

func TestNodeCommandsOneAtATime(t *testing.T) {
	f := &fakeNodes{status: threeNodesStatus(), entry: "n1", gate: make(chan struct{})}
	done := make(chan *httptest.ResponseRecorder)
	go func() { w, _ := nodeCommand(f, `{"command":"reboot","nodes":["n2"]}`); done <- w }()
	f.gate <- struct{}{} // the first one is sending
	// The busy flag is released only after the answer: take it by hand to make the check independent of timing.
	if w := <-done; w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	if !beginNodeCommand(0) {
		t.Fatal("flag not released")
	}
	defer endNodeCommand(0)
	if w, _ := nodeCommand(f, `{"command":"reboot","nodes":["n2"]}`); w.Code != http.StatusConflict || len(f.sent) != 1 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}
