package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"proxmox-manager/internal/config"
	"proxmox-manager/internal/ipmi"
	"proxmox-manager/internal/secretbox"

	"github.com/go-chi/chi/v5"
)

const (
	bmcPass  = "Casuale-e-lunga-1234"
	bmcPass2 = "Altra-lunga-567890!"
)

// fakeBMC: servers by address, with the commands received.
type fakeBMC struct {
	mu        sync.Mutex
	servers   map[string]*fakeServer
	commands  []string
	block     chan struct{} // when set, Identity waits here
	entered   chan struct{}
	onCommand func(context.Context)
}

type fakeServer struct {
	serial   string
	on, dead bool
	password string
	cmdErr   error
	stuck    bool // accepts the command, the state does not change
	reads    int
}

func (f *fakeBMC) get(ctx context.Context, t ipmi.Target) (*fakeServer, error) {
	if ctx.Err() != nil {
		return nil, ipmi.ErrTimeout
	}
	s := f.servers[t.Address.String()]
	if s == nil || s.dead || (s.password != "" && s.password != t.Password) {
		return nil, ipmi.ErrConnect
	}
	return s, nil
}
func (f *fakeBMC) Power(ctx context.Context, t ipmi.Target) (ipmi.PowerState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.get(ctx, t)
	if err != nil {
		return ipmi.PowerState{}, err
	}
	s.reads++
	return ipmi.PowerState{On: s.on}, nil
}
func (f *fakeBMC) Identity(ctx context.Context, t ipmi.Target) (ipmi.Identity, error) {
	if f.block != nil {
		f.entered <- struct{}{}
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.get(ctx, t)
	if err != nil {
		return ipmi.Identity{}, err
	}
	return ipmi.Identity{Model: "R630", Serial: s.serial}, nil
}
func (f *fakeBMC) Sensors(context.Context, ipmi.Target) ([]ipmi.Sensor, error) {
	return nil, ipmi.ErrTimeout
}
func (f *fakeBMC) Events(context.Context, ipmi.Target) ([]ipmi.Event, error) {
	return []ipmi.Event{}, nil
}
func (f *fakeBMC) command(ctx context.Context, t ipmi.Target, on bool) error {
	if f.onCommand != nil {
		f.onCommand(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	word := "off "
	if on {
		word = "on "
	}
	f.commands = append(f.commands, word+t.Address.String())
	s, err := f.get(ctx, t)
	if err != nil {
		return err
	}
	if s.cmdErr != nil {
		return s.cmdErr
	}
	if !s.stuck {
		s.on = on
	}
	return nil
}
func (f *fakeBMC) PowerOn(c context.Context, t ipmi.Target) error  { return f.command(c, t, true) }
func (f *fakeBMC) PowerOff(c context.Context, t ipmi.Target) error { return f.command(c, t, false) }

// fakeCluster answers with fixed JSON; a missing key is an error.
type fakeCluster map[string]string

func (f fakeCluster) get(k string) (json.RawMessage, error) {
	v, ok := f[k]
	if !ok {
		return nil, errors.New("proxmox non raggiungibile")
	}
	if strings.HasPrefix(v, "ERR ") {
		return nil, errors.New(v[4:])
	}
	return json.RawMessage(v), nil
}
func (f fakeCluster) GetClusterStatus() (json.RawMessage, error)          { return f.get("status") }
func (f fakeCluster) GetClusterResources(string) (json.RawMessage, error) { return f.get("vms") }
func (f fakeCluster) GetHAResources() (json.RawMessage, error)            { return f.get("ha") }
func (f fakeCluster) GetCephStatus() (json.RawMessage, error)             { return f.get("ceph") }
func (f fakeCluster) GetCephOSD(string) (json.RawMessage, error)          { return f.get("osd") }
func (f fakeCluster) GetCephPools(string) (json.RawMessage, error)        { return f.get("pools") }

func healthyCluster() fakeCluster {
	return fakeCluster{
		"status": `[{"type":"cluster","name":"c"},{"type":"node","name":"n1","ip":"192.0.2.1","online":1},{"type":"node","name":"n2","ip":"192.0.2.2","online":1},{"type":"node","name":"n3","ip":"192.0.2.3","online":1}]`,
		"vms":    `[{"vmid":101,"name":"web","type":"qemu","status":"running","node":"n2"},{"vmid":102,"name":"ct","type":"lxc","status":"running","node":"n2"},{"vmid":103,"name":"off","type":"qemu","status":"stopped","node":"n2"},{"type":"storage","node":"n2","status":"available"},{"vmid":104,"name":"altrove","type":"qemu","status":"running","node":"n1"}]`,
		"ha":     `[{"sid":"vm:101"}]`,
		"ceph":   `{"quorum_names":["n1","n2","n3"],"monmap":{"mons":[{"name":"n1"},{"name":"n2"},{"name":"n3"}]},"pgmap":{"num_pgs":33,"pgs_by_state":[{"state_name":"active+clean","count":30},{"state_name":"active+clean+scrubbing+deep","count":3}]}}`,
		"osd":    `{"root":{"children":[{"type":"root","name":"default","children":[{"type":"host","name":"n1","children":[{"type":"osd","id":"0","status":"up","in":1}]},{"type":"host","name":"n2","children":[{"type":"osd","id":"1","status":"up","in":1}]},{"type":"host","name":"n3","children":[{"type":"osd","id":"2","status":"up","in":1}]}]}]}}`,
		"pools":  `[{"pool_name":"rbd","size":3,"min_size":2}]`,
	}
}

type ipmiBench struct {
	h      *Handler
	router http.Handler
	bmc    *fakeBMC
	logs   *bytes.Buffer
}

func newIPMIBench(t *testing.T) *ipmiBench {
	t.Helper()
	reportSettingsTestRouter(t) // temporary config.json, restored at the end
	cfg := config.Get()
	cfg.Clusters = []config.ClusterConfig{{Label: "Uno", URL: "https://192.0.2.1:8006", APIToken: "tok-uno", Default: true}, {Label: "Due", URL: "https://198.51.100.1:8006", APIToken: "tok-due"}}
	if err := config.Update(cfg); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	b := &ipmiBench{h: &Handler{}, logs: &bytes.Buffer{}, bmc: &fakeBMC{servers: map[string]*fakeServer{
		"203.0.113.1": {serial: "AAA111", on: true}, "203.0.113.2": {serial: "BBB222", on: true}, "203.0.113.3": {serial: "CCC333", on: true},
	}}}
	b.h.SetIPMI(b.bmc, box)
	b.h.ipmi.pollStep, b.h.ipmi.pollMax = time.Millisecond, 20*time.Millisecond
	b.h.impactAPI = healthyCluster()
	oldInstalled := ipmiInstalled
	ipmiInstalled = func() bool { return true }
	log.SetOutput(b.logs)
	t.Cleanup(func() { ipmiInstalled = oldInstalled; log.SetOutput(os.Stderr) })
	r := chi.NewRouter()
	r.Get("/config", b.h.GetConfig)
	r.Get("/clusters", b.h.GetClusters)
	r.Put("/clusters/{idx}", b.h.UpdateCluster)
	r.Get("/clusters/{idx}/ipmi", b.h.GetIPMISettings)
	r.Put("/clusters/{idx}/ipmi", b.h.PutIPMISettings)
	r.Get("/ipmi", b.h.GetIPMINodes)
	r.Get("/nodes/{node}/ipmi", b.h.GetIPMIStatus)
	r.Get("/nodes/{node}/ipmi/impact", b.h.GetIPMIImpact)
	r.Post("/nodes/{node}/ipmi/on", b.h.PostIPMIOn)
	r.Post("/nodes/{node}/ipmi/off", b.h.PostIPMIOff)
	r.Post("/ipmi/on", b.h.PostIPMIOnAll)
	b.router = r
	return b
}

func (b *ipmiBench) do(method, path, body string) *httptest.ResponseRecorder {
	return reportRequest(b.router, method, path, body)
}

const threeNodes = `{"user":"pmgr","password":"` + bmcPass + `","nodes":[{"node":"n1","address":"203.0.113.1","serial":"aaa111\n"},{"node":"n2","address":"203.0.113.2","serial":"BBB222"},{"node":"n3","address":"203.0.113.3"}]}`

func (b *ipmiBench) configure(t *testing.T) {
	t.Helper()
	if w := b.do("PUT", "/clusters/0/ipmi", threeNodes); w.Code != 200 {
		t.Fatalf("configure: %d %s", w.Code, w.Body)
	}
}

func reasonOf(w *httptest.ResponseRecorder) string {
	var v struct{ Reason string }
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	return v.Reason
}

// ── settings ────────────────────────────────────────────────────────────────

func TestIPMISettingsNeverLeakThePassword(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	file, err := os.ReadFile("config.json")
	if err != nil {
		t.Fatal(err)
	}
	cred := config.Get().Clusters[0].IPMI.Credential
	if bytes.Contains(file, []byte(bmcPass)) || !bytes.Contains(file, []byte(cred.PasswordEnc)) {
		t.Fatal("the password must be in the file, encrypted only")
	}
	for _, path := range []string{"/config", "/clusters", "/clusters/0/ipmi", "/ipmi", "/nodes/n1/ipmi", "/nodes/n1/ipmi/impact"} {
		w := b.do("GET", path, "")
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		for _, s := range []string{bmcPass, cred.PasswordEnc, cred.SecretID} {
			if strings.Contains(w.Body.String(), s) {
				t.Errorf("%s leaks a secret", path)
			}
		}
		if path != "/clusters/0/ipmi" && strings.Contains(w.Body.String(), "203.0.113.") {
			t.Errorf("%s shows a BMC address", path)
		}
	}
	if strings.Contains(b.logs.String(), bmcPass) {
		t.Error("password in the log")
	}
	var v ipmiSettingsView
	json.Unmarshal(b.do("GET", "/clusters/0/ipmi", "").Body.Bytes(), &v)
	if !v.PasswordSet || v.Weak || v.User != "pmgr" || len(v.Nodes) != 3 || v.Nodes[0].Serial != "AAA111" || v.Nodes[2].Serial != "" {
		t.Errorf("%+v", v)
	}
}

func TestIPMISealedPasswordCannotBeMoved(t *testing.T) {
	b := newIPMIBench(t)
	s := b.h.ipmi
	a, _ := s.seal("pmgr", bmcPass)
	c, _ := s.seal("pmgr", bmcPass2)
	if p, err := s.open(a); err != nil || p != bmcPass {
		t.Fatal(err)
	}
	moved := *a
	moved.SecretID = c.SecretID
	renamed := *a
	renamed.User = "root"
	for _, x := range []*config.IPMICredential{&moved, &renamed, {User: "pmgr", SecretID: a.SecretID, PasswordEnc: "%%%"}, nil} {
		if _, err := s.open(x); !errors.Is(err, errIPMISecret) {
			t.Errorf("%+v opened", x)
		}
	}
	// Another auth.key: the settings stay readable, the password has to be typed again.
	b.configure(t)
	box, _ := secretbox.New(bytes.Repeat([]byte{8}, 32))
	b.h.SetIPMI(b.bmc, box)
	var v ipmiSettingsView
	json.Unmarshal(b.do("GET", "/clusters/0/ipmi", "").Body.Bytes(), &v)
	if v.PasswordSet || len(v.Nodes) != 3 {
		t.Errorf("%+v", v)
	}
	if w := b.do("GET", "/nodes/n1/ipmi", ""); reasonOf(w) != "password_unreadable" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := b.do("PUT", "/clusters/0/ipmi", strings.Replace(threeNodes, bmcPass, "", 1)); w.Code != 400 {
		t.Errorf("unreadable password kept: %d", w.Code)
	}
}

func TestIPMISettingsProbe(t *testing.T) {
	b := newIPMIBench(t)
	put := func(body string) *httptest.ResponseRecorder { return b.do("PUT", "/clusters/0/ipmi", body) }
	one := func(node, addr, serial, rest string) string {
		return `{"user":"pmgr","password":"` + bmcPass + `","nodes":[{"node":"` + node + `","address":"` + addr + `","serial":"` + serial + `"}]` + rest + `}`
	}
	// Two rows swapped: refused, and the real serial number is not suggested.
	w := put(one("n1", "203.0.113.2", "AAA111", ""))
	if w.Code != 409 || reasonOf(w) != "probe_failed" || !strings.Contains(w.Body.String(), "serial_mismatch") || strings.Contains(w.Body.String(), "BBB222") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// A wrong server is never accepted, not even with the exception for silent BMCs.
	if w = put(one("n1", "203.0.113.2", "AAA111", `,"accept_unreachable":["n1"]`)); w.Code != 409 {
		t.Fatalf("mismatch accepted: %d", w.Code)
	}
	b.bmc.servers["203.0.113.1"].dead = true
	if w = put(one("n1", "203.0.113.1", "AAA111", "")); w.Code != 409 || !strings.Contains(w.Body.String(), "unreachable") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if config.Get().Clusters[0].IPMI != nil {
		t.Fatal("something was saved after a refusal")
	}
	if w = put(one("n1", "203.0.113.1", "AAA111", `,"accept_unreachable":["n1"]`)); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// Unchanged entries are not read again: a dead BMC does not block the others.
	body := `{"user":"pmgr","nodes":[{"node":"n1","address":"203.0.113.1","serial":"AAA111"},{"node":"n2","address":"203.0.113.2","serial":"BBB222"}]}`
	if w = put(body); w.Code != 200 || strings.Contains(w.Body.String(), `"node":"n1","status"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// The same BMC behind a name and an address.
	b.h.ipmi.resolver = nameResolver{"bmc.example.test": "203.0.113.3", "local.example.test": "127.0.0.1"}
	if w = put(`{"user":"pmgr","nodes":[{"node":"n3","address":"bmc.example.test"},{"node":"n4","address":"203.0.113.3"}]}`); w.Code != 409 || !strings.Contains(w.Body.String(), "stesso BMC") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w = put(`{"user":"pmgr","nodes":[{"node":"n3","address":"local.example.test"}],"accept_unreachable":["n3"]}`); w.Code != 409 {
		t.Fatalf("a name that resolves to loopback was accepted: %d", w.Code)
	}
	if w = put(`{"nodes":[]}`); w.Code != 200 || config.Get().Clusters[0].IPMI != nil {
		t.Fatalf("clear: %d %s", w.Code, w.Body)
	}
}

func TestIPMISettingsRejectBadInput(t *testing.T) {
	b := newIPMIBench(t)
	node := func(s string) string { return `{"user":"pmgr","password":"` + bmcPass + `","nodes":[` + s + `]}` }
	for name, body := range map[string]string{
		"not json": `x`, "unknown field": `{"nodes":[],"token":"x"}`, "two objects": `{"nodes":[]}{}`,
		"no account":  `{"nodes":[{"node":"n1","address":"203.0.113.1"}]}`,
		"no password": `{"user":"pmgr","nodes":[]}`, "password alone": `{"password":"x","nodes":[]}`,
		"user option": `{"user":"-f","password":"x","nodes":[]}`, "long password": `{"user":"a","password":"123456789012345678901","nodes":[]}`,
		"loopback": node(`{"node":"n1","address":"127.0.0.1"}`), "metadata": node(`{"node":"n1","address":"169.254.169.254"}`),
		"url": node(`{"node":"n1","address":"http://x"}`), "empty address": node(`{"node":"n1","address":""}`),
		"bad node": node(`{"node":"../n1","address":"203.0.113.1"}`), "bad serial": node(`{"node":"n1","address":"203.0.113.1","serial":"Default string"}`),
		"repeated node":    node(`{"node":"n1","address":"203.0.113.1"},{"node":"n1","address":"203.0.113.2"}`),
		"repeated address": node(`{"node":"n1","address":"203.0.113.1"},{"node":"n2","address":"203.0.113.1"}`),
		"repeated serial":  node(`{"node":"n1","address":"203.0.113.1","serial":"AAA111"},{"node":"n2","address":"203.0.113.2","serial":"AAA111"}`),
		"too big":          `{"user":"` + strings.Repeat("a", 70<<10) + `"}`,
	} {
		w := b.do("PUT", "/clusters/0/ipmi", body)
		if w.Code != 400 || strings.Contains(w.Body.String(), bmcPass) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := b.do("PUT", "/clusters/9/ipmi", `{"nodes":[]}`); w.Code != 404 {
		t.Errorf("missing cluster: %d", w.Code)
	}
	if config.Get().Clusters[0].IPMI != nil {
		t.Error("saved")
	}
}

func TestIPMISavedPasswordOnlyForTheSameUser(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	if w := b.do("PUT", "/clusters/0/ipmi", `{"user":"altro","nodes":[]}`); w.Code != 400 {
		t.Errorf("password reused for another user: %d", w.Code)
	}
	// An exception for one node has its own password.
	b.bmc.servers["203.0.113.3"].password = bmcPass2
	w := b.do("PUT", "/clusters/0/ipmi", `{"user":"pmgr","nodes":[{"node":"n3","address":"203.0.113.3","serial":"CCC333","user":"solo3","password":"`+bmcPass2+`"}]}`)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w = b.do("GET", "/nodes/n3/ipmi", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"identity":"ok"`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestIPMISurvivesClusterEditAndDetectsReplacement(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	if w := b.do("PUT", "/clusters/0", `{"label":"Nuovo nome"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if c := config.Get().Clusters[0]; c.IPMI == nil || len(c.IPMI.Nodes) != 3 {
		t.Fatal("settings lost by a cluster edit")
	}
	if w := b.do("PUT", "/clusters/0", `{"label":"x","ipmi":{"nodes":{}}}`); w.Code != 400 {
		t.Errorf("the cluster edit accepts BMC settings: %d", w.Code)
	}
	if err := config.SetIPMISettings(0, "https://other:8006", nil); !errors.Is(err, config.ErrIPMIChanged) {
		t.Errorf("%v", err)
	}
	config.Get().Clusters[0].IPMI.Nodes["n1"] = config.IPMINode{}
	if config.Get().Clusters[0].IPMI.Nodes["n1"].Serial != "AAA111" {
		t.Error("Get returns the live map")
	}
}

type nameResolver map[string]string

func (r nameResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	a, err := netip.ParseAddr(r[host])
	return []netip.Addr{a}, err
}

// ── power ───────────────────────────────────────────────────────────────────

func TestIPMINothingIsSentWhenACheckFails(t *testing.T) {
	offN1, offN2 := `{"confirm":"n1"}`, `{"confirm":"n2"}`
	for name, tc := range map[string]struct {
		path, body string
		edit       func(*ipmiBench)
		code       int
		reason     string
	}{
		"no confirmation":     {"/nodes/n2/ipmi/off", `{}`, nil, 400, "confirm"},
		"wrong confirmation":  {"/nodes/n2/ipmi/off", offN1, nil, 400, "confirm"},
		"unknown field":       {"/nodes/n2/ipmi/off", `{"confirm":"n2","address":"203.0.113.1"}`, nil, 400, ""},
		"empty body":          {"/nodes/n2/ipmi/off", ``, nil, 400, ""},
		"serial unconfirmed":  {"/nodes/n3/ipmi/off", `{"confirm":"n3"}`, nil, 409, "not_confirmed"},
		"node without BMC":    {"/nodes/n9/ipmi/off", `{"confirm":"n9"}`, nil, 404, "not_configured"},
		"node of another one": {"/nodes/n2/ipmi/off?cluster=1", offN2, nil, 404, "not_configured"},
		"address moved":       {"/nodes/n2/ipmi/off", offN2, func(b *ipmiBench) { b.bmc.servers["203.0.113.2"].serial = "ZZZ999" }, 409, "identity_changed"},
		"no serial now":       {"/nodes/n2/ipmi/off", offN2, func(b *ipmiBench) { b.bmc.servers["203.0.113.2"].serial = "" }, 409, "identity_changed"},
		"BMC silent":          {"/nodes/n2/ipmi/off", offN2, func(b *ipmiBench) { b.bmc.servers["203.0.113.2"].dead = true }, 502, "unreachable"},
		"already off":         {"/nodes/n2/ipmi/off", offN2, func(b *ipmiBench) { b.bmc.servers["203.0.113.2"].on = false }, 409, "already_off"},
		"already on":          {"/nodes/n2/ipmi/on", `{}`, nil, 409, "already_on"},
		"cluster silent, off": {"/nodes/n2/ipmi/off", offN2, func(b *ipmiBench) { b.h.impactAPI = fakeCluster{} }, 409, "impact_changed"},
		"cluster silent, on": {"/nodes/n2/ipmi/on", `{}`, func(b *ipmiBench) {
			b.h.impactAPI = fakeCluster{}
			b.bmc.servers["203.0.113.2"].on = false
		}, 409, "ack_required"},
		"node removed from the cluster": {"/nodes/n2/ipmi/on", `{"ack":["cluster_unreadable"]}`, func(b *ipmiBench) {
			b.h.impactAPI = fakeCluster{"status": `[{"type":"node","name":"n1","ip":"192.0.2.1","online":1}]`}
			b.bmc.servers["203.0.113.2"].on = false
		}, 409, "not_member"},
		"quorum lost, not acknowledged": {"/nodes/n2/ipmi/off", `{"confirm":"n2","ack":["ceph_at_risk"]}`, func(b *ipmiBench) {
			c := healthyCluster()
			c["status"] = strings.Replace(c["status"], `"ip":"192.0.2.3","online":1`, `"ip":"192.0.2.3","online":0`, 1)
			b.h.impactAPI = c
		}, 409, "impact_changed"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newIPMIBench(t)
			b.configure(t)
			if tc.edit != nil {
				tc.edit(b)
			}
			w := b.do("POST", tc.path, tc.body)
			if w.Code != tc.code || reasonOf(w) != tc.reason {
				t.Errorf("%d %s", w.Code, w.Body)
			}
			if len(b.bmc.commands) != 0 {
				t.Errorf("a command was sent: %v", b.bmc.commands)
			}
			if strings.Contains(w.Body.String(), "ZZZ999") {
				t.Error("the answer reveals the serial number")
			}
		})
	}
}

func TestIPMIPowerOffAndOn(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	b.do("GET", "/nodes/n2/ipmi", "") // cached: must be forgotten after the command
	w := b.do("POST", "/nodes/n2/ipmi/off", `{"confirm":"n2"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"reached":true`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !strings.Contains(b.logs.String(), "power off (forced): node n2") {
		t.Error("the command is not in the log")
	}
	if w = b.do("GET", "/nodes/n2/ipmi", ""); !strings.Contains(w.Body.String(), `"on":false`) {
		t.Errorf("stale state: %s", w.Body)
	}
	if w = b.do("POST", "/nodes/n2/ipmi/on", `{}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// Whole cluster off: switching on is possible with the acknowledgement.
	b.h.impactAPI = fakeCluster{}
	b.bmc.servers["203.0.113.1"].on = false
	if w = b.do("POST", "/nodes/n1/ipmi/on", `{"ack":["cluster_unreadable"]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// And a forced power-off stays possible in an emergency (D203).
	if w = b.do("POST", "/nodes/n1/ipmi/off", `{"confirm":"n1","ack":["impact_unknown"]}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := strings.Join(b.bmc.commands, ","); got != "off 203.0.113.2,on 203.0.113.2,on 203.0.113.1,off 203.0.113.1" {
		t.Errorf("commands %s", got)
	}
}

func TestIPMIUnknownOutcomeIsNotRepeated(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	b.bmc.servers["203.0.113.2"].cmdErr = ipmi.ErrUnknownOutcome
	if w := b.do("POST", "/nodes/n2/ipmi/off", `{"confirm":"n2"}`); w.Code != 504 || reasonOf(w) != "unknown_outcome" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	b.bmc.servers["203.0.113.1"].stuck = true
	if w := b.do("POST", "/nodes/n1/ipmi/off", `{"confirm":"n1"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"reached":false`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if len(b.bmc.commands) != 2 {
		t.Errorf("%v", b.bmc.commands)
	}
}

func TestIPMIOnePowerCommandPerCluster(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	b.bmc.block, b.bmc.entered = make(chan struct{}), make(chan struct{}, 4)
	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- b.do("POST", "/nodes/n1/ipmi/off", `{"confirm":"n1"}`) }()
	<-b.bmc.entered
	if w := b.do("POST", "/nodes/n2/ipmi/off", `{"confirm":"n2"}`); w.Code != 409 || reasonOf(w) != "busy" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	close(b.bmc.block)
	if w := <-first; w.Code != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if len(b.bmc.commands) != 1 {
		t.Errorf("%v", b.bmc.commands)
	}
}

func TestIPMIAbandonedRequestSendsNothing(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	gone := func(method, path, body string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w := httptest.NewRecorder()
		b.router.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body)))
		return w
	}
	if w := gone("POST", "/nodes/n2/ipmi/off", `{"confirm":"n2"}`); w.Code == 200 || len(b.bmc.commands) != 0 {
		t.Errorf("%d %s %v", w.Code, w.Body, b.bmc.commands)
	}
	before := config.Get().Clusters[0].IPMI.Nodes["n1"].Address
	w := gone("PUT", "/clusters/0/ipmi", `{"user":"pmgr","nodes":[{"node":"n1","address":"203.0.113.9"}],"accept_unreachable":["n1"]}`)
	if w.Code == 200 || config.Get().Clusters[0].IPMI.Nodes["n1"].Address != before {
		t.Errorf("interrupted check saved: %d", w.Code)
	}
	gone("GET", "/nodes/n1/ipmi", "")
	if w := b.do("GET", "/nodes/n1/ipmi", ""); w.Code != 200 {
		t.Errorf("the abandoned reading is remembered: %d", w.Code)
	}
}

func TestIPMICommandIsNotCutOnceSent(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var during error
	b.bmc.onCommand = func(c context.Context) { cancel(); during = c.Err() }
	w := httptest.NewRecorder()
	b.router.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "POST", "/nodes/n2/ipmi/off", strings.NewReader(`{"confirm":"n2"}`)))
	if w.Code != 200 || during != nil || len(b.bmc.commands) != 1 {
		t.Errorf("%d %s %v", w.Code, w.Body, during)
	}
}

func TestIPMIFailedReadingIsShared(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	now := time.Now()
	b.h.ipmi.now = func() time.Time { return now }
	srv := b.bmc.servers["203.0.113.1"]
	srv.dead = true
	if w := b.do("GET", "/nodes/n1/ipmi", ""); w.Code != 502 {
		t.Fatal(w.Code)
	}
	srv.dead = false
	if w := b.do("GET", "/nodes/n1/ipmi", ""); w.Code != 502 {
		t.Errorf("a queued request reads again: %d", w.Code)
	}
	now = now.Add(ipmiErrorTTL)
	if w := b.do("GET", "/nodes/n1/ipmi", ""); w.Code != 200 {
		t.Errorf("error kept too long: %d", w.Code)
	}
}

// ── reading ─────────────────────────────────────────────────────────────────

func TestIPMIStatusCacheAndPartial(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	now := time.Now()
	b.h.ipmi.now = func() time.Time { return now }
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { b.do("GET", "/nodes/n1/ipmi", "") })
	}
	wg.Wait()
	if n := b.bmc.servers["203.0.113.1"].reads; n != 1 {
		t.Errorf("%d readings for 8 requests", n)
	}
	now = now.Add(ipmiStatusTTL)
	w := b.do("GET", "/nodes/n1/ipmi", "")
	if n := b.bmc.servers["203.0.113.1"].reads; n != 2 {
		t.Errorf("not refreshed: %d", n)
	}
	var st ipmiStatus
	if json.Unmarshal(w.Body.Bytes(), &st) != nil || !st.Power.On || st.Identity != "ok" || len(st.Partial) != 1 || st.Partial[0] != "sensors" || st.Sensors == nil {
		t.Errorf("%s", w.Body)
	}
	b.bmc.servers["203.0.113.2"].serial = "ZZZ999"
	if w = b.do("GET", "/nodes/n2/ipmi", ""); !strings.Contains(w.Body.String(), `"identity":"mismatch"`) {
		t.Errorf("%s", w.Body)
	}
	if w = b.do("GET", "/nodes/n3/ipmi", ""); !strings.Contains(w.Body.String(), `"identity":"unconfirmed"`) {
		t.Errorf("%s", w.Body)
	}
	if w = b.do("GET", "/nodes/n2%2F..%2Fx/ipmi", ""); w.Code == 200 {
		t.Error("strange node name accepted")
	}
}

func TestIPMINodesWorkWithTheClusterOff(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	b.h.impactAPI = fakeCluster{}
	if w := b.do("GET", "/ipmi", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `{"node":"n3","confirmed":false}`) {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := b.do("GET", "/nodes/n1/ipmi", ""); w.Code != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	b.h.ipmi = nil
	if w := b.do("GET", "/ipmi", ""); w.Code != 503 {
		t.Errorf("not available: %d", w.Code)
	}
}

// ── impact ──────────────────────────────────────────────────────────────────

func TestIPMIImpact(t *testing.T) {
	codes := func(i ipmiImpact) string { return strings.Join(i.severe(), ",") }
	i := buildIPMIImpact(healthyCluster(), "https://192.0.2.2:8006", "n2")
	if codes(i) != "" || len(i.Guests) != 2 || !i.Guests[0].HA || i.Guests[1].HA || !i.Contact || i.Quorum.After != 2 || len(i.Ceph.OSDs) != 1 || !i.Ceph.Monitor {
		t.Fatalf("%+v %+v", i, i.Ceph)
	}
	with := func(key, old, new string) fakeCluster {
		c := healthyCluster()
		if !strings.Contains(c[key], old) {
			t.Fatalf("fixture: %q", old)
		}
		c[key] = strings.Replace(c[key], old, new, 1)
		return c
	}
	without := func(key string) fakeCluster { c := healthyCluster(); delete(c, key); return c }
	for name, tc := range map[string]struct {
		c    fakeCluster
		want string
	}{
		"another node down":  {with("status", `"ip":"192.0.2.3","online":1`, `"ip":"192.0.2.3","online":0`), warnQuorum},
		"monitor missing":    {with("ceph", `"quorum_names":["n1","n2","n3"]`, `"quorum_names":["n1","n2"]`), warnCeph},
		"dirty PGs":          {with("ceph", `"state_name":"active+clean","count":30`, `"state_name":"active+undersized+degraded","count":30`), warnCeph},
		"PG count missing":   {with("ceph", `"count":30`, `"count":29`), warnCeph},
		"OSD down elsewhere": {with("osd", `"id":"2","status":"up"`, `"id":"2","status":"down"`), warnCeph},
		"pool with two":      {with("pools", `"size":3`, `"size":2`), warnCeph},
		"VMs unreadable":     {without("vms"), warnUnknown},
		"HA unreadable":      {without("ha"), warnUnknown},
		"ceph unreadable":    {without("ceph"), warnUnknown},
		"OSDs unreadable":    {without("osd"), warnUnknown},
		"pools unreadable":   {without("pools"), warnUnknown},
		"cluster unreadable": {fakeCluster{}, warnUnknown},
		"malformed VM list":  {with("vms", `[{`, `{"x":[{`), warnUnknown},
		"ceph not configured": {func() fakeCluster {
			c := healthyCluster()
			c["ceph"] = "ERR proxmox 500: binary not installed"
			return c
		}(), ""},
	} {
		if got := codes(buildIPMIImpact(tc.c, "", "n2")); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	single := healthyCluster()
	single["status"] = `[{"type":"node","name":"n2","ip":"192.0.2.2","online":1}]`
	single["ceph"] = "ERR proxmox 500: binary not installed"
	if i := buildIPMIImpact(single, "", "n2"); i.Quorum != nil || codes(i) != "" {
		t.Errorf("single node: %+v", i)
	}
}

// ── several nodes ───────────────────────────────────────────────────────────

func onAllStatuses(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var v struct {
		Results []struct{ Node, Status string }
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	out := []string{}
	for _, r := range v.Results {
		out = append(out, r.Node+":"+r.Status)
	}
	return strings.Join(out, " ")
}

func TestIPMIOnAll(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	srv := b.bmc.servers
	srv["203.0.113.1"].on, srv["203.0.113.3"].on = false, false
	// n1 off, n2 already on, n3 without a confirmed serial number.
	if got := onAllStatuses(t, b.do("POST", "/ipmi/on", `{"nodes":["n1","n2","n3"]}`)); got != "n1:on n2:already_on n3:not_confirmed" {
		t.Error(got)
	}
	if got := strings.Join(b.bmc.commands, ","); got != "on 203.0.113.1" {
		t.Errorf("commands: %s", got)
	}
	// Whole cluster off: one acknowledgement; a wrong server and a silent BMC do not stop the others.
	b.bmc.commands = nil
	b.h.impactAPI = fakeCluster{}
	srv["203.0.113.1"].on, srv["203.0.113.2"].on, srv["203.0.113.2"].serial = false, false, "ZZZ999"
	if w := b.do("POST", "/ipmi/on", `{"nodes":["n1","n2"]}`); w.Code != 409 || reasonOf(w) != "ack_required" || len(b.bmc.commands) != 0 {
		t.Errorf("%d %s %v", w.Code, w.Body, b.bmc.commands)
	}
	if got := onAllStatuses(t, b.do("POST", "/ipmi/on", `{"nodes":["n1","n2"],"ack":["cluster_unreadable"]}`)); got != "n1:on n2:identity_changed" {
		t.Error(got)
	}
	if got := strings.Join(b.bmc.commands, ","); got != "on 203.0.113.1" {
		t.Errorf("commands: %s", got)
	}
	// A node removed from the cluster stays off.
	b.bmc.commands = nil
	srv["203.0.113.1"].on, srv["203.0.113.2"].serial = false, "BBB222"
	b.h.impactAPI = fakeCluster{"status": `[{"type":"node","name":"n1","ip":"192.0.2.1","online":1}]`}
	if got := onAllStatuses(t, b.do("POST", "/ipmi/on", `{"nodes":["n1","n2"]}`)); got != "n1:on n2:not_member" || len(b.bmc.commands) != 1 {
		t.Error(got, b.bmc.commands)
	}
}

func TestIPMIOnAllRefusesBadRequests(t *testing.T) {
	b := newIPMIBench(t)
	b.configure(t)
	for body, code := range map[string]int{`{}`: 400, `{"nodes":[]}`: 400, `{"nodes":["n1","n1"]}`: 400, `{"nodes":["../n1"]}`: 400,
		`{"nodes":["n1"],"off":true}`: 400, `{"nodes":["n1","n9"]}`: 404} {
		if w := b.do("POST", "/ipmi/on", body); w.Code != code {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	lock := b.h.ipmi.powerLock(0)
	lock.Lock()
	defer lock.Unlock()
	if w := b.do("POST", "/ipmi/on", `{"nodes":["n1"]}`); reasonOf(w) != "busy" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if len(b.bmc.commands) != 0 {
		t.Error(b.bmc.commands)
	}
}
