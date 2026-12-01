package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"proxmox-manager/internal/config"
)

// fakeProv is an in-memory cluster for the creation procedure: two nodes of 100 GB / 16 threads, a shared
// "ceph" storage, a template 9000 on n1, two NVIDIA cards on n2 (g1 free, g2 used by VM 50 directly).
// Cluster resources are derived from the VMs, so the RAM check sees what the procedure creates.
type fakeProv struct {
	mu              sync.Mutex
	machines        map[string]string // node -> current-kernel.machine (default x86_64)
	resizeAsync     bool              // Proxmox 9: resize answers with a task that rewrites the config when it ends
	resizePending   map[int]bool      // resize task not yet finished
	vms             map[int]*fvm
	ver             map[int]int
	writes          []string // "op vmid key=value..." (no secret values: they are recorded as ***)
	cloudInit       url.Values
	execs           [][]string
	probeOutput     string
	agentUp         bool
	agentFrom       time.Time // agent answers only after this time
	probes          int
	userExit        int
	settlePending   int // number of settle probes that still answer "pending" (cloud-init running)
	settleProbes    int
	settleAt        []int             // exec count when a settle probe ran (to check order against the user step)
	networkAnswers  []json.RawMessage // successive agent replies; nil entries simulate an agent error
	networkReads    int
	networkSettled  []int // completed settle probes at each network read
	networkReadAt   []time.Time
	failClone       bool
	failStart       int // the next N start requests fail
	onClone         func()
	nextID          int
	extraStorage    bool                // a non shared "local" storage on n1
	noSnippetKind   bool                // a storage "nosnip" on n1 and n2 whose content types do NOT include snippets
	onlyN1Storage   bool                // a storage "onlyn1" (content snippets) on n1 only
	localFiles      bool                // a "local" storage on n1 and n2 that lists snippets and ISO (content "snippets,iso")
	files           map[string][]string // node -> volids present on its storages (snippets, ISO)
	filesErr        bool                // the storage listing cannot be read
	blank           []string            // devices the guest reports as blank (nil = ["vdb"])
	blankAfterStart []string            // what the guest reports once the VM has been started again (nil = unchanged)
	started         int                 // "start" requests seen
	setupExit       int
	findExit        int
	diskErr         string
}

type fvm struct {
	node, name, status string
	template           bool
	cfg                map[string]string
}

func newFakeProv() *fakeProv {
	return &fakeProv{
		vms: map[int]*fvm{
			9000: {node: "n1", name: "tpl", status: "stopped", template: true, cfg: map[string]string{"virtio0": "ceph:base-9000-disk-1,cache=writeback,size=32G", "efidisk0": "ceph:base-9000-disk-0,size=1M", "ide2": "ceph:vm-9000-cloudinit,media=cdrom", "memory": "1024", "cores": "1", "cpu": "host"}},
			50:   {node: "n2", name: "gpu-user", status: "running", cfg: map[string]string{"memory": "20480", "cores": "4", "hostpci0": "0000:02:00"}},
			51:   {node: "n1", name: "app", status: "running", cfg: map[string]string{"memory": "10240", "cores": "2", "tags": "gruppo-rossi"}},
		},
		ver: map[int]int{}, agentUp: true, nextID: 200,
	}
}

func (f *fakeProv) rec(s string) { f.writes = append(f.writes, s) }

func (f *fakeProv) digestOf(id int) string {
	return "d" + strconv.Itoa(id) + "v" + strconv.Itoa(f.ver[id])
}

func upidFor(node, typ string, id int) json.RawMessage {
	return json.RawMessage(`"UPID:` + node + `:0000ABCD:00123456:65F0A1B2:` + typ + `:` + strconv.Itoa(id) + `:root@pam!tok:"`)
}

func (f *fakeProv) GetClusterResources(t string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := func(n int64) int64 { return n * gibB }
	list := []map[string]interface{}{}
	if t == "" {
		list = append(list,
			map[string]interface{}{"type": "node", "node": "n1", "status": "online", "maxmem": g(100), "maxcpu": 16},
			map[string]interface{}{"type": "node", "node": "n2", "status": "online", "maxmem": g(100), "maxcpu": 16},
			map[string]interface{}{"type": "storage", "node": "n1", "storage": "ceph", "shared": 1, "status": "available", "content": "images", "maxdisk": g(1000), "disk": g(100)},
			map[string]interface{}{"type": "storage", "node": "n2", "storage": "ceph", "shared": 1, "status": "available", "content": "images", "maxdisk": g(1000), "disk": g(100)},
			// a small local storage on n2 (5 GB free) and an ISO-only one
			map[string]interface{}{"type": "storage", "node": "n2", "storage": "fast", "shared": 0, "status": "available", "content": "images", "maxdisk": g(20), "disk": g(15)},
			map[string]interface{}{"type": "storage", "node": "n1", "storage": "isos", "shared": 1, "status": "available", "content": "iso", "maxdisk": g(100), "disk": g(1)})
		if f.localFiles {
			for _, nd := range []string{"n1", "n2"} {
				list = append(list, map[string]interface{}{"type": "storage", "node": nd, "storage": "local", "shared": 0, "status": "available", "content": "snippets,iso", "maxdisk": g(100), "disk": g(10)})
			}
		}
		if f.noSnippetKind {
			for _, nd := range []string{"n1", "n2"} {
				list = append(list, map[string]interface{}{"type": "storage", "node": nd, "storage": "nosnip", "shared": 0, "status": "available", "content": "iso,backup", "maxdisk": g(100), "disk": g(10)})
			}
		}
		if f.onlyN1Storage {
			list = append(list, map[string]interface{}{"type": "storage", "node": "n1", "storage": "onlyn1", "shared": 0, "status": "available", "content": "snippets", "maxdisk": g(100), "disk": g(10)})
		}
		if f.extraStorage {
			list = append(list, map[string]interface{}{"type": "storage", "node": "n1", "storage": "local", "shared": 0, "status": "available", "content": "images"})
		}
	}
	for id, v := range f.vms {
		mem, _ := strconv.Atoi(v.cfg["memory"])
		cores, _ := strconv.Atoi(v.cfg["cores"])
		r := map[string]interface{}{"type": "qemu", "vmid": id, "node": v.node, "name": v.name, "status": v.status,
			"maxmem": int64(mem) << 20, "maxcpu": cores, "tags": v.cfg["tags"]}
		if v.template {
			r["template"] = 1
		}
		list = append(list, r)
	}
	b, _ := json.Marshal(list)
	return b, nil
}
func (f *fakeProv) GetNodeRRDcf(n, tf, cf string) (json.RawMessage, error) {
	return json.RawMessage(`[]`), nil
}
func (f *fakeProv) GetGuestRRDcf(n, k string, id int, tf, cf string) (json.RawMessage, error) {
	return json.RawMessage(`[]`), nil
}
func (f *fakeProv) GetContainerConfig(n string, id int) (json.RawMessage, error) {
	return nil, errors.New("no")
}
func (f *fakeProv) GetMigratePrecheck(n string, id int) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (f *fakeProv) GetHAResources() (json.RawMessage, error) { return json.RawMessage(`[]`), nil }
func (f *fakeProv) GetNodes() (json.RawMessage, error) {
	return json.RawMessage(`[{"node":"n1","status":"online"},{"node":"n2","status":"online"}]`), nil
}
func (f *fakeProv) GetCephOSD(n string) (json.RawMessage, error) {
	return nil, errors.New("proxmox 500: binary not installed")
}
func (f *fakeProv) GetNodeStatus(n string) (json.RawMessage, error) {
	machine := "x86_64"
	if v, ok := f.machines[n]; ok {
		machine = v
	}
	return json.RawMessage(`{"cpuinfo":{"model":"Intel Xeon"},"current-kernel":{"machine":"` + machine + `"}}`), nil
}
func (f *fakeProv) GetNodePCI(node string) (json.RawMessage, error) {
	if node != "n2" {
		return json.RawMessage(`[]`), nil
	}
	return json.RawMessage(`[{"id":"0000:01:00.0","class":"0x030200","vendor":"0x10de","vendor_name":"NVIDIA Corporation","device_name":"GA100 [A100 SXM4 40GB]"},
	 {"id":"0000:02:00.0","class":"0x030200","vendor":"0x10de","vendor_name":"NVIDIA Corporation","device_name":"GA100 [A100 SXM4 40GB]"}]`), nil
}
func (f *fakeProv) GetPCIMappings() (json.RawMessage, error) {
	return json.RawMessage(`[{"id":"g1","map":["node=n2,path=0000:01:00"]},{"id":"g2","map":["node=n2,path=0000:02:00"]},{"id":"far","map":["node=n1,path=0000:09:00"]}]`), nil
}
func (f *fakeProv) GetVMs(node string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	list := []map[string]interface{}{}
	for id, v := range f.vms {
		if v.node == node {
			list = append(list, map[string]interface{}{"vmid": id, "name": v.name, "status": v.status})
		}
	}
	b, _ := json.Marshal(list)
	return b, nil
}
func (f *fakeProv) cfgOf(node string, id int) (map[string]interface{}, error) {
	v := f.vms[id]
	if v == nil || v.node != node {
		return nil, fmt.Errorf("proxmox 500 on /nodes/%s/qemu/%d/config: Configuration file does not exist", node, id)
	}
	c := map[string]interface{}{"digest": f.digestOf(id), "name": v.name}
	for k, x := range v.cfg {
		c[k] = x
	}
	if v.template {
		c["template"] = 1
	}
	return c, nil
}
func (f *fakeProv) GetVMConfig(node string, id int) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := f.cfgOf(node, id)
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(c)
	if f.resizePending[id] { // the unfinished resize task ends right after this read: the digest we hand out goes stale
		delete(f.resizePending, id)
		f.ver[id]++
	}
	return b, nil
}
func (f *fakeProv) GetGuestConfig(node, kind string, id int) (json.RawMessage, error) {
	return f.GetVMConfig(node, id)
}
func (f *fakeProv) SetGuestConfig(node, kind string, id int, p url.Values) (json.RawMessage, error) {
	return f.VMSetConfig(node, id, p)
}
func (f *fakeProv) GetVMStatus(node string, id int) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.vms[id]
	if v == nil || v.node != node {
		return nil, errors.New("proxmox 500: VM does not exist")
	}
	return json.RawMessage(`{"status":"` + v.status + `"}`), nil
}
func (f *fakeProv) VMSetConfig(node string, id int, p url.Values) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.vms[id]
	if v == nil || v.node != node {
		return nil, errors.New("proxmox 500: does not exist")
	}
	if d := p.Get("digest"); d != "" && d != f.digestOf(id) {
		return nil, errors.New("proxmox 500: detected modified configuration - file changed by other user? Try again")
	}
	keys := []string{}
	for k, x := range p {
		if k == "digest" {
			continue
		}
		if k == "delete" {
			for _, d := range strings.Split(x[0], ",") {
				delete(v.cfg, d)
			}
			continue
		}
		v.cfg[k] = x[0]
		keys = append(keys, k+"="+x[0])
	}
	f.ver[id]++
	f.rec("config " + strconv.Itoa(id) + " " + strings.Join(sortedStrings(keys), " "))
	return json.RawMessage(`null`), nil
}
func sortedStrings(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}
func (f *fakeProv) GetNextVMID() (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return json.RawMessage(`"` + strconv.Itoa(f.nextID) + `"`), nil
}
func (f *fakeProv) VMClone(node string, id, newid int, p url.Values) (json.RawMessage, error) {
	if f.onClone != nil {
		f.onClone()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	src := f.vms[id]
	if src == nil || src.node != node {
		return nil, errors.New("proxmox 500: template not found")
	}
	if f.failClone {
		return nil, errors.New(`proxmox 500 on /x?token=SECRET: {"message":"clone failed: storage full"}`)
	}
	if f.vms[newid] != nil {
		return nil, errors.New("proxmox 500: VM exists")
	}
	target := node
	if t := p.Get("target"); t != "" {
		target = t
	}
	cfg := map[string]string{}
	for k, x := range src.cfg {
		cfg[k] = strings.ReplaceAll(x, "base-9000", "vm-"+strconv.Itoa(newid))
	}
	f.vms[newid] = &fvm{node: target, name: p.Get("name"), status: "stopped", cfg: cfg}
	f.nextID = newid + 1
	f.rec(fmt.Sprintf("clone %d->%d on %s full=%s", id, newid, target, p.Get("full")))
	return upidFor(node, "qmclone", id), nil
}
func (f *fakeProv) VMResizeDisk(node string, id int, disk, size string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rec(fmt.Sprintf("resize %d %s %s", id, disk, size))
	if f.resizeAsync {
		if f.resizePending == nil {
			f.resizePending = map[int]bool{}
		}
		f.resizePending[id] = true
		return upidFor(node, "resize", id), nil
	}
	return json.RawMessage(`null`), nil
}
func (f *fakeProv) VMSetCloudInit(node string, id int, p url.Values) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cloudInit = p
	keys := []string{}
	for k := range p {
		keys = append(keys, k)
	}
	f.rec("cloudinit " + strconv.Itoa(id) + " " + strings.Join(sortedStrings(keys), " "))
	return json.RawMessage(`null`), nil
}
func (f *fakeProv) VMAction(node string, id int, action string, p url.Values) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if action == "start" && f.failStart > 0 {
		f.failStart--
		return nil, errors.New(`proxmox 500: {"message":"start failed: no IOMMU"}`)
	}
	if v := f.vms[id]; v != nil && action == "start" {
		v.status = "running"
		f.started++
	}
	f.rec(fmt.Sprintf("%s %d", action, id))
	return upidFor(node, "qm"+action, id), nil
}
func (f *fakeProv) VMMigrate(node string, id int, target string, online bool) (json.RawMessage, error) {
	return nil, errors.New("not used")
}
func (f *fakeProv) GetStorageContent(node, storage, content string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.filesErr {
		return nil, errors.New("proxmox 500: storage not available")
	}
	list := []map[string]string{}
	for _, v := range f.files[node] {
		if strings.HasPrefix(v, storage+":"+content+"/") {
			list = append(list, map[string]string{"volid": v})
		}
	}
	b, _ := json.Marshal(list)
	return b, nil
}
func (f *fakeProv) WaitForTask(upid json.RawMessage, timeout time.Duration) error { return nil }
func (f *fakeProv) GetTaskStatus(node, upid string) (json.RawMessage, error) {
	if m := regexp.MustCompile(`:resize:(\d+):`).FindStringSubmatch(upid); m != nil {
		id, _ := strconv.Atoi(m[1])
		f.mu.Lock()
		if f.resizePending[id] {
			delete(f.resizePending, id)
			f.ver[id]++ // the task rewrote the config
		}
		f.mu.Unlock()
	}
	return json.RawMessage(`{"status":"stopped","exitstatus":"OK"}`), nil
}
func (f *fakeProv) AgentExec(node string, id int, args []string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.agentUp || time.Now().Before(f.agentFrom) {
		f.probes++
		return nil, errors.New("proxmox 500: QEMU guest agent is not running")
	}
	f.execs = append(f.execs, args)
	return json.RawMessage(`{"pid":` + strconv.Itoa(len(f.execs)) + `}`), nil
}
func (f *fakeProv) GetVMNetworkInterfaces(node string, id int) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networkReads++
	f.networkSettled = append(f.networkSettled, f.settleProbes)
	f.networkReadAt = append(f.networkReadAt, time.Now())
	if !f.agentUp || time.Now().Before(f.agentFrom) {
		return nil, errors.New("agent unavailable")
	}
	if len(f.networkAnswers) > 0 {
		i := f.networkReads - 1
		if i >= len(f.networkAnswers) {
			i = len(f.networkAnswers) - 1
		}
		if f.networkAnswers[i] == nil {
			return nil, errors.New("agent unavailable")
		}
		return f.networkAnswers[i], nil
	}
	return json.RawMessage(`{"result":[{"name":"lo","ip-addresses":[{"ip-address":"127.0.0.1"}]},{"name":"docker0","ip-addresses":[{"ip-address":"172.17.0.1"}]},{"name":"ens18","ip-addresses":[{"ip-address":"192.0.2.42"}]}]}`), nil
}
func (f *fakeProv) AgentExecStatus(node string, id, pid int) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	args := f.execs[pid-1]
	if strings.Contains(strings.Join(args, " "), "[ -x") {
		out := f.probeOutput
		if out == "" {
			out = "INLINE\n"
		}
		return json.Marshal(map[string]interface{}{"exited": 1, "exitcode": 0, "out-data": out})
	}
	if strings.Contains(strings.Join(args, " "), "boot-finished") {
		f.settleProbes++
		if f.settlePending > 0 {
			f.settlePending--
			return json.RawMessage(`{"exited":1,"exitcode":0,"out-data":"boot-A pending\n"}`), nil
		}
		return json.RawMessage(`{"exited":1,"exitcode":0,"out-data":"boot-B finished\n"}`), nil
	}
	// the guest scripts: the sub command is what follows "pmgr" (inline) or the helper path
	sub := ""
	for i, a := range args {
		if a == "pmgr" && i+1 < len(args) {
			sub = strings.Join(args[i+1:], " ")
		}
	}
	switch {
	case sub == "find-blank":
		if f.findExit != 0 {
			b, _ := json.Marshal(f.diskErr)
			return json.RawMessage(`{"exited":1,"exitcode":` + strconv.Itoa(f.findExit) + `,"err-data":` + string(b) + `}`), nil
		}
		devs := f.blank
		if f.blankAfterStart != nil && f.started > 0 {
			devs = f.blankAfterStart
		}
		if devs == nil {
			devs = []string{"vdb"}
		}
		out, _ := json.Marshal(strings.Join(devs, " ") + "\n")
		return json.RawMessage(`{"exited":1,"exitcode":0,"out-data":` + string(out) + `}`), nil
	case sub == "rescan":
		return json.RawMessage(`{"exited":1,"exitcode":0}`), nil
	case strings.HasPrefix(sub, "setup "):
		b, _ := json.Marshal(f.diskErr)
		return json.RawMessage(`{"exited":1,"exitcode":` + strconv.Itoa(f.setupExit) + `,"err-data":` + string(b) + `}`), nil
	}
	return json.RawMessage(`{"exited":1,"exitcode":` + strconv.Itoa(f.userExit) + `}`), nil
}

// ── helpers ──

func provFast(t *testing.T) {
	t.Helper()
	coldFast(t)
	old := provTiming
	provTiming.Clone, provTiming.Task, provTiming.Agent, provTiming.AgentPoll = time.Second, time.Second, 40*time.Millisecond, 5*time.Millisecond
	provTiming.DiskScanWait = time.Millisecond
	provTiming.DHCPRetry = time.Millisecond
	provTiming.Settle, provTiming.SettlePoll = 400*time.Millisecond, 3*time.Millisecond
	oldPoll := guestPollInterval
	guestPollInterval = 2 * time.Millisecond // each guest command polls for its result
	t.Cleanup(func() { guestPollInterval = oldPoll })
	t.Cleanup(func() { provTiming = old })
	provReserved.Lock()
	provReserved.m = map[string]string{}
	provReserved.Unlock()
}

func baseReq() provReq {
	return provReq{TemplateNode: "n1", TemplateVMID: 9000, TargetNode: "n2", Name: "new-vm", Cores: 4, Memory: 8192, DiskGB: 50,
		DiskDevice: "virtio0", IP: "10.75.4.20/24", Gateway: "10.75.4.254", DNS: "8.8.8.8 1.1.1.1", CIUser: "ubuntu",
		CIPassword: "S3cret!pw", SSHKeys: "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl me@host"}
}

func mustPlanProv(t *testing.T, r provReq) provPlan {
	t.Helper()
	p, err := validateProvReq(r)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func waitProv(t *testing.T, j *provJob) provView {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for time.Now().Before(end) {
		if v := j.view(); v.Phase == provPhDone {
			return v
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("procedure never ended: %+v", j.view())
	return provView{}
}

func noOpts(string) string { return "" }

func (f *fakeProv) log() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.writes, "\n")
}

// ── tests ──

func TestProvisionHappyPathWithGPUAndExtraUser(t *testing.T) {
	provFast(t)
	var buf lockedBuf
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	f := newFakeProv()
	r := baseReq()
	r.GPUMapping = "g1"
	r.Group = "rossi"
	r.ExtraUser = &provUser{Username: "mario", SSHKey: ""}
	j, err := startProv(f, 3, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := waitProv(t, j)
	if v.Result != provOK || !v.VMCreated || v.VMID != 200 || v.Node != "n2" || len(v.Warnings) != 0 {
		t.Fatalf("%+v", v)
	}
	vm := f.vms[200]
	if vm.node != "n2" || vm.status != "running" || vm.cfg["memory"] != "8192" || vm.cfg["cores"] != "4" ||
		vm.cfg["hostpci0"] != "mapping=g1" || vm.cfg["tags"] != "gruppo-rossi" {
		t.Fatalf("vm %+v", vm)
	}
	w := f.log()
	for _, want := range []string{"clone 9000->200 on n2 full=1", "resize 200 virtio0 +18G", "cloudinit 200 cipassword ciuser ipconfig0 nameserver sshkeys", "start 200"} {
		if !strings.Contains(w, want) {
			t.Errorf("missing %q in\n%s", want, w)
		}
	}
	if f.cloudInit.Get("ipconfig0") != "ip=10.75.4.20/24,gw=10.75.4.254" || f.cloudInit.Get("nameserver") != "8.8.8.8 1.1.1.1" ||
		strings.Contains(f.cloudInit.Get("sshkeys"), "+") || strings.Contains(f.cloudInit.Get("sshkeys"), " ") {
		t.Fatalf("cloud-init %v", f.cloudInit)
	}
	// the additional user went to the guest as an ARGUMENT of the script, never inside its text
	last := f.execs[len(f.execs)-1]
	if last[len(last)-2] != "mario" || strings.Contains(last[2], "mario") {
		t.Fatalf("exec %q", last)
	}
	// order: GPU before the start, the user after the agent
	if strings.Index(w, "config 200 hostpci0") > strings.Index(w, "start 200") {
		t.Fatalf("GPU after start:\n%s", w)
	}
	if len(reservedCards(3)) != 0 {
		t.Fatal("card still reserved after the end")
	}
	// no secret in the server log
	for _, secret := range []string{"S3cret!pw", "AAAAC3NzaC1lZDI1NTE5", "token=SECRET"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("secret %q in the log:\n%s", secret, buf.String())
		}
	}
}

func TestProvisionRefusalsWriteNothing(t *testing.T) {
	provFast(t)
	cases := map[string]struct {
		mut    func(*provReq)
		reason string
	}{
		"node over the RAM limit":  {func(r *provReq) { r.Memory = 80 * 1024 }, "node_not_eligible"},
		"card in use":              {func(r *provReq) { r.GPUMapping = "g2" }, "card_unavailable"},
		"mapping of another node":  {func(r *provReq) { r.GPUMapping = "far" }, "card_unavailable"},
		"template without disk":    {func(r *provReq) { r.DiskDevice = "scsi0" }, "template_disk"},
		"smaller disk":             {func(r *provReq) { r.DiskGB = 10 }, "disk_smaller"},
		"new group not confirmed":  {func(r *provReq) { r.Group = "nuovo" }, "new_group"},
		"VMID already used":        {func(r *provReq) { r.NewVMID = 9000 }, "vmid_taken"},
		"template that is missing": {func(r *provReq) { r.TemplateVMID = 9999 }, "template"},
	}
	for name, c := range cases {
		f := newFakeProv()
		r := baseReq()
		c.mut(&r)
		_, err := startProv(f, 4, "C", mustPlanProv(t, r), noOpts, time.Now())
		var ref *provRefusal
		if !errors.As(err, &ref) || ref.Reason != c.reason {
			t.Errorf("%s: %v", name, err)
		}
		if w := f.log(); w != "" {
			t.Errorf("%s: something was written:\n%s", name, w)
		}
	}
	// the busy card says why
	f := newFakeProv()
	r := baseReq()
	r.GPUMapping = "g2"
	_, err := startProv(f, 4, "C", mustPlanProv(t, r), noOpts, time.Now())
	var ref *provRefusal
	if !errors.As(err, &ref) || len(ref.Reasons) == 0 || ref.Reasons[0] != adviceCardBusy {
		t.Fatalf("%+v", err)
	}
}

func TestProvisionCardReservedByAnotherCreation(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	if !reserveCard(cardKey(5, "n2", "0000:01:00"), "other-job") {
		t.Fatal("reserve")
	}
	defer releaseCard(cardKey(5, "n2", "0000:01:00"), "other-job")
	r := baseReq()
	r.GPUMapping = "g1"
	_, err := startProv(f, 5, "C", mustPlanProv(t, r), noOpts, time.Now())
	var ref *provRefusal
	if !errors.As(err, &ref) || f.log() != "" {
		t.Fatalf("%v\n%s", err, f.log())
	}
	// the advice shows it as reserved, not selectable
	adv, err := buildAdvice(f, mustInv(t, f), "C", adviceQuery{MemMB: 1024, Cores: 1, GPU: true}, reservedCards(5), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range adv.Cards {
		if c.Addr == "0000:01:00" && (!c.Reserved || c.Selectable || c.Reasons[0] != adviceCardReserved) {
			t.Fatalf("%+v", c)
		}
	}
}

func mustInv(t *testing.T, f *fakeProv) *GPUInventory {
	t.Helper()
	inv, err := fetchGPUInventory(f, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return &inv
}

func TestProvisionFailuresLeaveTheVMStoppedAndNeverDelete(t *testing.T) {
	provFast(t)
	// GPU taken between the check and the write: no start, VM stopped, failed at gpu
	f := newFakeProv()
	f.onClone = func() {
		f.mu.Lock()
		f.vms[50].cfg["hostpci1"] = "mapping=g1"
		f.mu.Unlock()
	}
	r := baseReq()
	r.GPUMapping = "g1"
	j, err := startProv(f, 6, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := waitProv(t, j)
	if v.Result != provFailed || v.FailedAt != provPhGPU || !v.VMCreated || f.vms[200].status != "stopped" || strings.Contains(f.log(), "start 200") {
		t.Fatalf("%+v\n%s", v, f.log())
	}
	if f.vms[200] == nil {
		t.Fatal("VM deleted")
	}
	// start refused: failed at start, VM exists and is stopped
	f = newFakeProv()
	f.failStart = 1
	j, _ = startProv(f, 6, "C", mustPlanProv(t, baseReq()), noOpts, time.Now())
	v = waitProv(t, j)
	if v.Result != provFailed || v.FailedAt != provPhStart || f.vms[200].status != "stopped" {
		t.Fatalf("%+v", v)
	}
	if last := v.Steps[len(v.Steps)-1]; last.Note != "start failed: no IOMMU" {
		t.Fatalf("note %+v", last)
	}
	// clone refused: failed at clone, no VM, Proxmox URL/token not in the note
	f = newFakeProv()
	f.failClone = true
	j, _ = startProv(f, 6, "C", mustPlanProv(t, baseReq()), noOpts, time.Now())
	v = waitProv(t, j)
	if v.Result != provFailed || v.FailedAt != provPhClone || v.VMCreated || strings.Contains(fmt.Sprint(v.Steps), "SECRET") {
		t.Fatalf("%+v", v)
	}
}

func TestProvisionAgentWaitsTwiceThenWarns(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.agentUp = false
	r := baseReq()
	r.ExtraUser = &provUser{Username: "mario"}
	start := time.Now()
	j, _ := startProv(f, 7, "C", mustPlanProv(t, r), noOpts, time.Now())
	v := waitProv(t, j)
	if v.Result != provWarnings || len(v.Warnings) != 1 || v.Warnings[0] != "agent_timeout" || f.vms[200].status != "running" {
		t.Fatalf("%+v", v)
	}
	if time.Since(start) < 2*provTiming.Agent {
		t.Fatal("did not wait twice")
	}
	// agent that comes up during the second wait: the user is created
	f = newFakeProv()
	f.agentFrom = time.Now().Add(provTiming.Agent + 15*time.Millisecond)
	j, _ = startProv(f, 7, "C", mustPlanProv(t, r), noOpts, time.Now())
	if v := waitProv(t, j); v.Result != provOK {
		t.Fatalf("second wait: %+v", v)
	}
	// existing user: warning, no change
	f = newFakeProv()
	f.userExit = 3
	j, _ = startProv(f, 7, "C", mustPlanProv(t, r), noOpts, time.Now())
	if v := waitProv(t, j); v.Result != provWarnings || v.Warnings[0] != "user_exists" {
		t.Fatalf("%+v", v)
	}
}

func TestProvisionWithoutStart(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	r := baseReq()
	no := false
	r.Start = &no
	j, _ := startProv(f, 8, "C", mustPlanProv(t, r), noOpts, time.Now())
	if v := waitProv(t, j); v.Result != provOK || f.vms[200].status != "stopped" || strings.Contains(f.log(), "start") {
		t.Fatalf("%+v %s", v, f.log())
	}
}

// Two creations at the same time on a node with room for only one: exactly one passes the RAM check.
func TestProvisionConcurrentCreationsDoNotOverbook(t *testing.T) {
	provFast(t)
	for round := 0; round < 10; round++ {
		f := newFakeProv()
		r := baseReq()
		r.Memory = 40 * 1024 // n2: 20 GB used, 92 assignable (reserve 8): one fits (60), two do not (100)
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok, refused := 0, 0
		var jobs []*provJob
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				j, err := startProv(f, 9, "C", mustPlanProv(t, r), noOpts, time.Now())
				mu.Lock()
				defer mu.Unlock()
				var ref *provRefusal
				switch {
				case err == nil:
					ok++
					jobs = append(jobs, j)
				case errors.As(err, &ref) && (ref.Reason == "node_not_eligible" || ref.Reason == "busy"):
					refused++
				default:
					t.Errorf("round %d: %v", round, err)
				}
			}()
		}
		wg.Wait()
		for _, j := range jobs {
			waitProv(t, j)
		}
		if ok != 1 || refused != 1 {
			t.Fatalf("round %d: ok=%d refused=%d", round, ok, refused)
		}
		// once the first one has set its RAM, a new request is refused for RAM, not for being busy
		_, err := startProv(f, 9, "C", mustPlanProv(t, r), noOpts, time.Now())
		var ref *provRefusal
		if !errors.As(err, &ref) || ref.Reason != "node_not_eligible" {
			t.Fatalf("round %d: after the first: %v", round, err)
		}
	}
}

func TestValidateProvReq(t *testing.T) {
	if _, err := validateProvReq(baseReq()); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*provReq){
		"bad target":      func(r *provReq) { r.TargetNode = "n2;x" },
		"bad template":    func(r *provReq) { r.TemplateVMID = 0 },
		"small vmid":      func(r *provReq) { r.NewVMID = 5 },
		"bad name":        func(r *provReq) { r.Name = "-bad" },
		"long name":       func(r *provReq) { r.Name = strings.Repeat("a", 64) },
		"name with space": func(r *provReq) { r.Name = "a b" },
		"no cores":        func(r *provReq) { r.Cores = 0 },
		"little ram":      func(r *provReq) { r.Memory = 64 },
		"negative disk":   func(r *provReq) { r.DiskGB = -1 },
		"bad device":      func(r *provReq) { r.DiskDevice = "nvme0" },
		"bad ip":          func(r *provReq) { r.IP = "10.0.0.300" },
		"ipv6":            func(r *provReq) { r.IP = "fd00::1/64" },
		"ip injection":    func(r *provReq) { r.IP = "10.0.0.1/24,gw=1.1.1.1" },
		"bad gateway":     func(r *provReq) { r.Gateway = "x" },
		"gateway alone":   func(r *provReq) { r.IP = "" },
		"bad domain":      func(r *provReq) { r.SearchDomain = "bad_domain" },
		"bad dns":         func(r *provReq) { r.DNS = "8.8.8.8 evil" },
		"four dns":        func(r *provReq) { r.DNS = "1.1.1.1 2.2.2.2 3.3.3.3 4.4.4.4" },
		"bad key":         func(r *provReq) { r.SSHKeys = "ssh-ed25519 AAAA'; rm -rf /" },
		"bad ciuser":      func(r *provReq) { r.CIUser = "Root!" },
		"control in pw":   func(r *provReq) { r.CIPassword = "a\nb" },
		"long pw":         func(r *provReq) { r.CIPassword = strings.Repeat("a", 129) },
		"bad group":       func(r *provReq) { r.Group = "Bad Group" },
		"bad mapping":     func(r *provReq) { r.GPUMapping = "g1;x" },
		"bad extra user":  func(r *provReq) { r.ExtraUser = &provUser{Username: "Bad"} },
		"same user":       func(r *provReq) { r.ExtraUser = &provUser{Username: "ubuntu"} },
		"extra user key":  func(r *provReq) { r.ExtraUser = &provUser{Username: "mario", SSHKey: "nope"} },
		"user, no start":  func(r *provReq) { no := false; r.Start = &no; r.ExtraUser = &provUser{Username: "mario"} },
		"nine keys":       func(r *provReq) { r.SSHKeys = strings.Repeat(baseReq().SSHKeys+"\n", 9) },
	} {
		r := baseReq()
		mut(&r)
		if _, err := validateProvReq(r); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// normalisation: bare IP gets /24, DNS separators, CRLF keys
	r := baseReq()
	r.IP, r.DNS = "10.75.4.21", "8.8.8.8,1.1.1.1"
	r.SSHKeys = baseReq().SSHKeys + "\r\n\r\n" + baseReq().SSHKeys + "\r" + baseReq().SSHKeys // CRLF and CR-only
	p, err := validateProvReq(r)
	if err != nil || p.ipcfg != "ip=10.75.4.21/24,gw=10.75.4.254" || p.dns != "8.8.8.8 1.1.1.1" || strings.Count(p.sshKeys, "\n") != 2 || p.DiskDevice != "virtio0" || !p.start {
		t.Fatalf("%v %+v", err, p)
	}
}

func TestDiskSizeGB(t *testing.T) {
	for line, want := range map[string]int{
		"ceph:vm-1-disk-0,size=32G": 32, "ceph:x,size=1T,cache=none": 1024, "local:x,size=512M": 1, "x,size=10.5G": 11, "x,size=2048K": 1,
	} {
		if got, ok := diskSizeGB(line); !ok || got != want {
			t.Errorf("%q: %d %v", line, got, ok)
		}
	}
	if _, ok := diskSizeGB("ceph:x,cache=none"); ok {
		t.Error("no size accepted")
	}
}

func TestProvisionHTTP(t *testing.T) {
	h := &Handler{}
	for _, body := range []string{``, `{}`, `{"name":"x","bogus":1}`, `not json`, `{"template_node":"n1"}{"a":1}`, strings.Repeat("a", 70<<10)} {
		rec := httptest.NewRecorder()
		h.PostProvisionJob(rec, httptest.NewRequest("POST", "/api/provision/job", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%.40q: %d", body, rec.Code)
		}
	}
	provFast(t)
	f := newFakeProv()
	j, err := startProv(f, 2, "C", mustPlanProv(t, baseReq()), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	waitProv(t, j)
	get := func(u string) int {
		rec := httptest.NewRecorder()
		h.GetProvisionJob(rec, httptest.NewRequest("GET", u, nil))
		return rec.Code
	}
	if c := get("/api/provision/job?cluster=2&id=" + j.ID); c != 200 {
		t.Fatalf("own job %d", c)
	}
	for _, u := range []string{"/api/provision/job?cluster=3&id=" + j.ID, "/api/provision/job?cluster=2&id=x", "/api/provision/job?cluster=2"} {
		if c := get(u); c != http.StatusNotFound {
			t.Errorf("%s: %d", u, c)
		}
	}
}

// lockedBuf: the log written by the procedure's goroutine while the test reads it.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestProvisionReviewRefusals(t *testing.T) {
	provFast(t)
	cases := map[string]struct {
		mut    func(*fakeProv, *provReq)
		reason string
	}{
		// a normal VM is not cloned (its data would end up in a VM with new users and keys)
		"not a template": {func(f *fakeProv, r *provReq) {
			r.TemplateNode, r.TemplateVMID = "n1", 51
			f.vms[51].cfg["virtio0"] = "ceph:vm-51-disk-0,size=10G"
		}, "not_template"},
		// the cloud-init drive is not a disk to resize
		"cdrom as disk": {func(f *fakeProv, r *provReq) { r.DiskDevice = "ide2" }, "template_disk"},
		// an EFI disk on a storage the target cannot reach
		"local EFI disk": {func(f *fakeProv, r *provReq) { f.vms[9000].cfg["efidisk0"] = "local:base-9000-disk-0,size=1M" }, "node_not_eligible"},
	}
	for name, c := range cases {
		f := newFakeProv()
		r := baseReq()
		c.mut(f, &r)
		_, err := startProv(f, 11, "C", mustPlanProv(t, r), noOpts, time.Now())
		var ref *provRefusal
		if !errors.As(err, &ref) || ref.Reason != c.reason {
			t.Errorf("%s: %v", name, err)
		}
		if w := f.log(); w != "" {
			t.Errorf("%s: written:\n%s", name, w)
		}
	}
	// the local EFI disk is fine when the target IS the template's node
	f := newFakeProv()
	f.vms[9000].cfg["efidisk0"] = "local:base-9000-disk-0,size=1M"
	f.mu.Lock()
	f.extraStorage = true
	f.mu.Unlock()
	r := baseReq()
	r.TargetNode = "n1"
	j, err := startProv(f, 11, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v := waitProv(t, j); v.Result != provOK {
		t.Fatalf("%+v", v)
	}
}

func TestProvisionCloneRefusedIsNeverOurs(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.failClone = true // refused before starting, e.g. the VMID was just taken
	f.vms[200] = &fvm{node: "n2", name: "someone-else", status: "running", cfg: map[string]string{"memory": "1024", "cores": "1"}}
	j, err := startProv(f, 12, "C", mustPlanProv(t, baseReq()), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v := waitProv(t, j); v.Result != provFailed || v.VMCreated {
		t.Fatalf("someone else's VM reported as ours: %+v", v)
	}
}

func TestValidateProvIPv4Mapped(t *testing.T) {
	for _, ip := range []string{"::ffff:10.0.0.1/120", "10.0.0.1/0", "10.0.0.1/33"} {
		r := baseReq()
		r.IP = ip
		if _, err := validateProvReq(r); err == nil {
			t.Errorf("%s accepted", ip)
		}
	}
}

func TestParseTemplateInfo(t *testing.T) {
	cfg := map[string]interface{}{
		"virtio0": "ceph:base-1-disk-1,size=32G", "efidisk0": "ceph:base-1-disk-0,size=1M", "ide2": "ceph:vm-1-cloudinit,media=cdrom",
		"ide0": "local:iso/win.iso,media=cdrom,size=4G", "tpmstate0": "fast:vm-1-tpm,size=4M", "net0": "virtio=AA,bridge=vmbr0",
		"scsi1": "none,media=cdrom", "unused0": "other:vm-1-disk-9", "name": "x",
		"cicustom": "vendor=local:snippets/vendor_ubuntu.yaml,user=snip:snippets/u.yaml",
	}
	info := parseTemplateInfo(cfg, "virtio0", 50)
	if strings.Join(info.Storages, ",") != "ceph,fast" || info.MainStorage != "ceph" || info.CurDiskGB != 32 {
		t.Fatalf("%+v", info)
	}
	// the main disk is counted at the requested size (50 GB), the cloud-init drive at 4 MB, ISO and snippets not at all
	want := int64(50)<<30 + 1<<20 + cloudInitDriveBytes
	if info.Need["ceph"] != want || info.Need["fast"] != 4<<20 || info.Need["local"] != 0 {
		t.Fatalf("need %v want ceph=%d", info.Need, want)
	}
	files := []string{}
	for _, f := range info.Files {
		files = append(files, f.volid())
	}
	if strings.Join(files, ",") != "local:iso/win.iso,local:snippets/vendor_ubuntu.yaml,snip:snippets/u.yaml" {
		t.Fatalf("files %v", files)
	}
	// a smaller request than the template does not shrink the need
	if parseTemplateInfo(cfg, "virtio0", 10).Need["ceph"] != int64(32)<<30+1<<20+cloudInitDriveBytes {
		t.Fatal("the need shrank below the template's disk")
	}
	// hostile config values never make a file reference
	bad := parseTemplateInfo(map[string]interface{}{"cicustom": "vendor=local:snippets/../../etc/passwd,user=x:snippets/a\nb,evil=local:snippets/x", "ide2": "local:iso/a/b.iso"}, "virtio0", 0)
	if len(bad.Files) != 0 {
		t.Fatalf("hostile references accepted: %+v", bad.Files)
	}
}

// ── extra disk (D64-D67) ──

func withDisk(r provReq, gb int) provReq {
	r.ExtraDisk = &provDisk{SizeGB: gb}
	return r
}

func TestProvisionExtraDiskAttachedFormattedAndMounted(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	r := withDisk(baseReq(), 100)
	r.ExtraDisk.MountPoint = "/dati"
	j, err := startProv(f, 20, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := waitProv(t, j)
	if v.Result != provOK || len(v.Warnings) != 0 {
		t.Fatalf("%+v", v)
	}
	// attached with the main disk's bus (virtio) in the first free slot, on the template's storage, before the start
	if got := f.vms[200].cfg["virtio1"]; got != "ceph:100" {
		t.Fatalf("virtio1 = %q (%v)", got, f.vms[200].cfg)
	}
	w := f.log()
	if strings.Index(w, "config 200 virtio1=ceph:100") < 0 || strings.Index(w, "config 200 virtio1") > strings.Index(w, "start 200") {
		t.Fatalf("disk not attached before the start:\n%s", w)
	}
	// formatted and mounted: the device and the mount point go as ARGUMENTS of the script, 1777 by default
	var setup []string
	for _, e := range f.execs {
		for i, a := range e {
			if a == "setup" {
				setup = e[i:]
			}
		}
	}
	if len(setup) != 4 || setup[1] != "/dev/vdb" || setup[2] != "/dati" || setup[3] != "1777" {
		t.Fatalf("setup args %q", setup)
	}
	steps := ""
	for _, s := range v.Steps {
		steps += s.Phase + ","
	}
	if !strings.Contains(steps, "disk2,") || !strings.HasSuffix(steps, "agent,mount,") {
		t.Fatalf("steps %s", steps)
	}
}

func TestProvisionExtraDiskFollowsTheMainDiskBusAndDefaults(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.vms[9000].cfg["scsi0"] = f.vms[9000].cfg["virtio0"]
	delete(f.vms[9000].cfg, "virtio0")
	r := withDisk(baseReq(), 10)
	r.DiskDevice = "scsi0"
	no := false
	r.ExtraDisk.Sticky = &no
	p := mustPlanProv(t, r)
	if p.disk2Bus != "scsi" || p.disk2.MountPoint != "/data" || p.disk2Sticky {
		t.Fatalf("%+v", p)
	}
	j, err := startProv(f, 20, "C", p, noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v := waitProv(t, j); v.Result != provOK {
		t.Fatalf("%+v", v)
	}
	if f.vms[200].cfg["scsi1"] != "ceph:10" {
		t.Fatalf("%v", f.vms[200].cfg)
	}
	found := false
	for _, e := range f.execs {
		found = found || strings.Join(e, " ") == strings.Join(e, " ") && len(e) > 2 && e[len(e)-1] == "0777"
	}
	if !found {
		t.Fatalf("0777 not passed: %q", f.execs)
	}
}

func TestProvisionExtraDiskWithoutStartOnlyAttaches(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	r := withDisk(baseReq(), 10)
	no := false
	r.Start = &no
	j, _ := startProv(f, 20, "C", mustPlanProv(t, r), noOpts, time.Now())
	v := waitProv(t, j)
	if v.Result != provWarnings || len(v.Warnings) != 1 || v.Warnings[0] != "mount_skipped" || f.vms[200].cfg["virtio1"] == "" || len(f.execs) != 0 {
		t.Fatalf("%+v %v %q", v, f.vms[200].cfg, f.execs)
	}
}

func TestProvisionExtraDiskMountProblemsAreWarningsAndNeverTouchTheWrongDisk(t *testing.T) {
	provFast(t)
	setupRan := func(f *fakeProv) bool {
		for _, e := range f.execs {
			for _, a := range e {
				if a == "setup" {
					return true
				}
			}
		}
		return false
	}
	for name, mod := range map[string]func(*fakeProv){
		"no blank disk in the guest": func(f *fakeProv) { f.blank = []string{} },
		"two blank disks":            func(f *fakeProv) { f.blank = []string{"vdb", "vdc"} },
		"format fails":               func(f *fakeProv) { f.setupExit = 1 },
	} {
		f := newFakeProv()
		mod(f)
		r := withDisk(baseReq(), 10)
		r.ExtraUser = &provUser{Username: "mario"}
		j, _ := startProv(f, 20, "C", mustPlanProv(t, r), noOpts, time.Now())
		v := waitProv(t, j)
		// the VM is created and running, the user was created, the failure is a warning
		if v.Result != provWarnings || len(v.Warnings) != 1 || v.Warnings[0] != "mount_failed" || f.vms[200].status != "running" {
			t.Errorf("%s: %+v", name, v)
		}
		userDone := false
		for _, s := range v.Steps {
			userDone = userDone || (s.Phase == provPhUser && s.OK)
		}
		if !userDone {
			t.Errorf("%s: the user was skipped because of the disk", name)
		}
		if name != "format fails" && setupRan(f) {
			t.Errorf("%s: formatted something", name)
		}
		for _, a := range f.writes {
			if strings.HasPrefix(a, "stop") || strings.HasPrefix(a, "shutdown") {
				t.Errorf("%s: the VM was stopped to make the disk appear: %s", name, a)
			}
		}
	}
}

func TestProvisionExtraDiskAgentNeverAnswersWarnsOnce(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.agentUp = false
	j, _ := startProv(f, 20, "C", mustPlanProv(t, withDisk(baseReq(), 10)), noOpts, time.Now())
	v := waitProv(t, j)
	if v.Result != provWarnings || len(v.Warnings) != 1 || v.Warnings[0] != "agent_timeout" || f.vms[200].cfg["virtio1"] == "" {
		t.Fatalf("%+v", v)
	}
	if note := v.Steps[len(v.Steps)-1].Note; !strings.Contains(note, "montaggio del disco") || !strings.Contains(note, "20 minuti") {
		t.Fatalf("note %q", note)
	}
}

func TestProvisionExtraDiskStorageAndSpaceRefusals(t *testing.T) {
	provFast(t)
	cases := map[string]struct {
		mut    func(*provReq)
		reason string
	}{
		"not enough space on the chosen storage": {func(r *provReq) { r.ExtraDisk.Storage, r.ExtraDisk.SizeGB = "fast", 10 }, adviceDisk2NoSpace},
		"storage that does not exist":            {func(r *provReq) { r.ExtraDisk.Storage = "nope" }, adviceDisk2Unavailable},
		"storage without VM disks":               {func(r *provReq) { r.ExtraDisk.Storage = "isos" }, adviceDisk2Unavailable}, // isos is on n1 only, not on n2
	}
	for name, c := range cases {
		f := newFakeProv()
		r := withDisk(baseReq(), 10)
		c.mut(&r)
		_, err := startProv(f, 21, "C", mustPlanProv(t, r), noOpts, time.Now())
		var ref *provRefusal
		if !errors.As(err, &ref) || ref.Reason != "node_not_eligible" || !containsStr(ref.Reasons, c.reason) {
			t.Errorf("%s: %v %+v", name, err, ref)
		}
		if w := f.log(); w != "" {
			t.Errorf("%s: written:\n%s", name, w)
		}
	}
	// a small local storage is fine for a disk that fits (5 GB free, 4 asked)
	f := newFakeProv()
	r := withDisk(baseReq(), 4)
	r.ExtraDisk.Storage = "fast"
	j, err := startProv(f, 21, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v := waitProv(t, j); v.Result != provOK || f.vms[200].cfg["virtio1"] != "fast:4" {
		t.Fatalf("%+v %v", v, f.vms[200].cfg)
	}
}

func TestValidateProvExtraDisk(t *testing.T) {
	for name, d := range map[string]*provDisk{
		"zero":        {SizeGB: 0},
		"too big":     {SizeGB: 16385},
		"bad storage": {SizeGB: 5, Storage: "a;b"},
		"system dir":  {SizeGB: 5, MountPoint: "/etc"},
		"under var":   {SizeGB: 5, MountPoint: "/var/lib"},
		"relative":    {SizeGB: 5, MountPoint: "data"},
		"traversal":   {SizeGB: 5, MountPoint: "/data/../etc"},
		"shell chars": {SizeGB: 5, MountPoint: "/data;rm"},
	} {
		r := baseReq()
		r.ExtraDisk = d
		if _, err := validateProvReq(r); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	r := baseReq()
	r.DiskDevice = "ide0" // an ide main disk: the extra one still gets a bus with slots
	r.ExtraDisk = &provDisk{SizeGB: 5}
	if p, err := validateProvReq(r); err != nil || p.disk2Bus != "virtio" {
		t.Fatalf("%v %+v", err, p)
	}
	r = baseReq()
	r.DiskDevice = ""
	if p, err := validateProvReq(r); err != nil || p.DiskDevice != "virtio0" {
		t.Fatalf("default disk device: %v %+v", err, p)
	}
}

// The user step must not start while cloud-init is still running (the agent is restarted and the
// guest reboots in that window: a command started there is killed half way).
func TestProvisionWaitsForCloudInit(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.settlePending = 6
	r := baseReq()
	r.ExtraUser = &provUser{Username: "mario"}
	j, _ := startProv(f, 7, "C", mustPlanProv(t, r), noOpts, time.Now())
	if v := waitProv(t, j); v.Result != provOK {
		t.Fatalf("%+v", v)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.settleProbes < 6+settleStable {
		t.Fatalf("settle probes = %d, want at least %d", f.settleProbes, 6+settleStable)
	}
	// the adduser exec (the last one) comes after every settle probe
	lastProbe, userExec := -1, -1
	for i, a := range f.execs {
		joined := strings.Join(a, " ")
		if strings.Contains(joined, "boot-finished") {
			lastProbe = i
		}
		if strings.Contains(joined, "mario") {
			userExec = i
		}
	}
	if userExec < 0 || lastProbe < 0 || userExec < lastProbe {
		t.Fatalf("user step ran before cloud-init finished (probe %d, user %d)", lastProbe, userExec)
	}
}

// cloud-init that never finishes: nothing is run in the guest and the reason is a warning.
func TestProvisionCloudInitTimeoutTouchesNothing(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.settlePending = 1 << 30
	r := baseReq()
	r.ExtraUser = &provUser{Username: "mario"}
	j, _ := startProv(f, 7, "C", mustPlanProv(t, r), noOpts, time.Now())
	v := waitProv(t, j)
	if v.Result != provWarnings || len(v.Warnings) != 1 || v.Warnings[0] != "cloud_init_timeout" {
		t.Fatalf("%+v", v)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.execs {
		if strings.Contains(strings.Join(a, " "), "mario") {
			t.Fatalf("a command with the user ran in the guest: %v", a)
		}
	}
	if f.vms[200].status != "running" {
		t.Fatal("the VM must stay as it is")
	}
}

func TestParseSettle(t *testing.T) {
	for out, want := range map[string]struct {
		boot string
		ok   bool
	}{
		"abc-123 finished\n":                  {"abc-123", true},
		"abc-123 pending\n":                   {"abc-123", false},
		"noboot finished\n":                   {"noboot", true},
		"":                                    {"", false},
		"a b c":                               {"", false},
		"x finished\nextra line":              {"", false},
		strings.Repeat("a", 65) + " finished": {"", false},
	} {
		boot, ok := parseSettle(out)
		if boot != want.boot || ok != want.ok {
			t.Errorf("%q -> (%q,%v), want (%q,%v)", out, boot, ok, want.boot, want.ok)
		}
	}
}

// A reboot between two probes (different boot id) restarts the count: "finished" must be seen
// twice on the same boot.
func TestSettleNeedsSameBootTwice(t *testing.T) {
	old := guestPollInterval
	guestPollInterval = time.Millisecond
	defer func() { guestPollInterval = old }()
	seq := []string{"A finished\n", "B finished\n", "B finished\n"}
	c := &seqExec{outs: seq}
	if !waitGuestSettled(c, "n", 1, time.Second, time.Millisecond) {
		t.Fatal("must settle")
	}
	if c.n != 3 {
		t.Fatalf("polls = %d, want 3 (boot changed after the first)", c.n)
	}
	// agent errors while the guest reboots only mean "not yet"
	c = &seqExec{outs: []string{"!", "!", "A finished\n", "A finished\n"}}
	if !waitGuestSettled(c, "n", 1, time.Second, time.Millisecond) {
		t.Fatal("must settle after agent errors")
	}
}

type seqExec struct {
	outs []string
	n    int
}

func (s *seqExec) AgentExec(node string, id int, args []string) (json.RawMessage, error) {
	if s.n < len(s.outs) && s.outs[s.n] == "!" {
		s.n++
		return nil, errors.New("proxmox 500: QEMU guest agent is not running")
	}
	return json.RawMessage(`{"pid":1}`), nil
}

func (s *seqExec) AgentExecStatus(node string, id, pid int) (json.RawMessage, error) {
	out := "A finished\n"
	if s.n < len(s.outs) {
		out = s.outs[s.n]
	}
	s.n++
	b, _ := json.Marshal(out)
	return json.RawMessage(`{"exited":1,"exitcode":0,"out-data":` + string(b) + `}`), nil
}

func TestProvisionWaitsForTheResizeTaskBeforeTheExtraDisk(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.resizeAsync = true
	r := withDisk(baseReq(), 100)
	j, err := startProv(f, 20, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := waitProv(t, j)
	if v.Result != provOK || len(v.Warnings) != 0 {
		t.Fatalf("a resize that ends after the config read must not break the extra disk: %+v", v)
	}
	if got := f.vms[200].cfg["virtio1"]; got != "ceph:100" {
		t.Fatalf("virtio1 = %q", got)
	}
}

func TestProvisionSearchDomain(t *testing.T) {
	provFast(t)
	for _, domain := range []string{"", "Example.COM"} {
		f := newFakeProv()
		r := baseReq()
		r.SearchDomain = domain
		j, err := startProv(f, 3, "C", mustPlanProv(t, r), noOpts, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if v := waitProv(t, j); v.Result != provOK {
			t.Fatalf("%+v", v)
		}
		value, present := f.cloudInit["searchdomain"]
		if domain == "" && present || domain != "" && (!present || len(value) != 1 || value[0] != "example.com") {
			t.Fatalf("searchdomain: %v", f.cloudInit)
		}
	}
	r := baseReq()
	r.SearchDomain = "invalid_domain"
	body, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	(&Handler{}).PostProvisionJob(rec, httptest.NewRequest("POST", "/api/provision/job", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "dominio di ricerca") {
		t.Fatalf("invalid domain: %d %s", rec.Code, rec.Body)
	}
}

func TestProvisionSELinuxMissingHelpers(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	f.probeOutput = "INLINE\nsystem_u:system_r:virt_qemu_ga_t:s0\x00\n"
	r := withDisk(baseReq(), 10)
	r.ExtraUser = &provUser{Username: "mario"}
	j, err := startProv(f, 20, "C", mustPlanProv(t, r), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := waitProv(t, j)
	if v.Result != provWarnings || fmt.Sprint(v.Warnings) != "[user_failed mount_failed]" {
		t.Fatalf("%+v", v)
	}
	for _, phase := range []string{provPhUser, provPhMount} {
		found := false
		for _, step := range v.Steps {
			if step.Phase == phase && strings.Contains(fmt.Sprint(step), "l'helper") {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing helper note for %s: %+v", phase, v.Steps)
		}
	}
	for _, args := range f.execs {
		if !strings.Contains(args[2], `[ -x "$1" ]`) {
			t.Fatalf("unexpected inline script: %v", args)
		}
	}
}

// D168: a template on an ARM node is never cloned to an x86 node (nor to a node whose architecture is unknown);
// the refusal comes before any write. Same architecture: created as usual.
func TestProvisionNeverAcrossArchitectures(t *testing.T) {
	provFast(t)
	for name, machine := range map[string]string{"x86 target": "x86_64", "unknown target": ""} {
		f := newFakeProv()
		f.machines = map[string]string{"n1": "aarch64", "n2": machine}
		_, err := startProv(f, 31, "C", mustPlanProv(t, baseReq()), noOpts, time.Now())
		var ref *provRefusal
		if !errors.As(err, &ref) || ref.Reason != "node_not_eligible" || !containsStr(ref.Reasons, "arch_mismatch") {
			t.Errorf("%s: %v %+v", name, err, ref)
		}
		if w := f.log(); w != "" {
			t.Errorf("%s: written:\n%s", name, w)
		}
	}
	f := newFakeProv()
	f.machines = map[string]string{"n1": "aarch64", "n2": "aarch64"}
	j, err := startProv(f, 31, "C", mustPlanProv(t, baseReq()), noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v := waitProv(t, j); v.Result != provOK {
		t.Fatalf("%+v", v)
	}
}

func TestProvisionDHCP(t *testing.T) {
	if provTiming.DHCPRetry != 10*time.Second {
		t.Fatalf("DHCP retry must wait 10 seconds, got %v", provTiming.DHCPRetry)
	}
	provFast(t)
	for _, tc := range []struct {
		name    string
		answers []json.RawMessage
		wantIP  string
		reads   int
	}{
		{name: "primary IPv4", wantIP: "192.0.2.42", reads: 1},
		{name: "retry after error", answers: []json.RawMessage{nil, json.RawMessage(`{"result":[{"name":"eth0","ip-addresses":[{"ip-address":"198.51.100.7"}]}]}`)}, wantIP: "198.51.100.7", reads: 2},
		{name: "retry after empty", answers: []json.RawMessage{json.RawMessage(`{"result":[]}`), json.RawMessage(`{"result":[{"name":"eth0","ip-addresses":[{"ip-address":"203.0.113.8"}]}]}`)}, wantIP: "203.0.113.8", reads: 2},
		{name: "agent error", answers: []json.RawMessage{nil}, reads: 2},
		{name: "invalid data", answers: []json.RawMessage{json.RawMessage(`{"result":"<script>"}`)}, reads: 2},
		{name: "no primary IPv4", answers: []json.RawMessage{json.RawMessage(`{"result":[{"name":"lo","ip-addresses":[{"ip-address":"127.0.0.1"}]},{"name":"docker0","ip-addresses":[{"ip-address":"172.17.0.1"}]},{"name":"eth0","ip-addresses":[{"ip-address":"169.254.1.2"},{"ip-address":"2001:db8::1"},{"ip-address":"<script>"}]}]}`)}, reads: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeProv()
			f.networkAnswers = tc.answers
			f.settlePending = 2
			r := baseReq()
			r.DHCP, r.IP, r.Gateway, r.DNS = true, "", "", ""
			p := mustPlanProv(t, r)
			if p.ipcfg != "ip=dhcp" {
				t.Fatalf("plan: %+v", p)
			}
			j, err := startProv(f, 0, "C", p, noOpts, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			v := waitProv(t, j)
			if v.IP != tc.wantIP || f.cloudInit.Get("ipconfig0") != "ip=dhcp" || f.cloudInit.Has("nameserver") {
				t.Fatalf("DHCP result: %+v, cloud-init: %v", v, f.cloudInit)
			}
			if f.networkReads != tc.reads {
				t.Fatalf("network reads %d, want %d", f.networkReads, tc.reads)
			}
			if tc.reads == 2 && f.networkReadAt[1].Sub(f.networkReadAt[0]) < provTiming.DHCPRetry {
				t.Fatal("DHCP retry ran before the configured delay")
			}
			for _, probes := range f.networkSettled {
				if probes < 2+settleStable {
					t.Fatalf("network read before cloud-init settled: %v", f.networkSettled)
				}
			}
			if tc.wantIP == "" {
				if v.Result != provWarnings || len(v.Warnings) != 1 || v.Warnings[0] != "dhcp_ip_unknown" {
					t.Fatalf("expected a warning, not failure: %+v", v)
				}
			} else {
				if v.Result != provOK || len(v.Warnings) != 0 {
					t.Fatalf("unexpected warning: %+v", v)
				}
				found := false
				for _, s := range v.Steps {
					if s.Phase == provPhAgent && s.OK && s.Note == "IP assegnato dal DHCP: "+tc.wantIP {
						found = true
					}
				}
				if !found {
					t.Fatalf("missing DHCP agent note: %+v", v.Steps)
				}
			}
			w := httptest.NewRecorder()
			(&Handler{}).GetProvisionJob(w, httptest.NewRequest("GET", "/api/provision/job?id="+j.ID, nil))
			var view map[string]interface{}
			if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
				t.Fatal(err)
			}
			if tc.wantIP != "" && view["ip"] != tc.wantIP || tc.wantIP == "" && view["ip"] != nil {
				t.Fatalf("view.ip: %v", view["ip"])
			}
		})
	}
}

func TestProvisionDHCPAgentUnavailable(t *testing.T) {
	provFast(t)
	for _, scenario := range []string{"agent timeout", "cloud-init timeout", "stopped"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFakeProv()
			r := baseReq()
			r.DHCP, r.IP, r.Gateway = true, "", ""
			switch scenario {
			case "agent timeout":
				f.agentUp = false
			case "cloud-init timeout":
				f.settlePending = 100000
			case "stopped":
				no := false
				r.Start = &no
			}
			j, err := startProv(f, 0, "C", mustPlanProv(t, r), noOpts, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			v := waitProv(t, j)
			if v.Result != provWarnings || v.IP != "" || !containsStr(v.Warnings, "dhcp_ip_unknown") || f.networkReads != 0 {
				t.Fatalf("unexpected unavailable IP result: %+v", v)
			}
		})
	}
}

func TestProvisionStaticIPView(t *testing.T) {
	provFast(t)
	for _, address := range []string{"10.75.4.20/24", "10.75.4.20"} {
		f := newFakeProv()
		r := baseReq()
		r.IP = address
		j, err := startProv(f, 0, "C", mustPlanProv(t, r), noOpts, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		v := waitProv(t, j)
		if v.Result != provOK || v.IP != "10.75.4.20" || f.networkReads != 0 || len(f.execs) != 0 {
			t.Fatalf("static behavior changed: %+v", v)
		}
	}
}

func TestProvisionDHCPValidation(t *testing.T) {
	for _, values := range [][2]string{{"10.75.4.20/24", ""}, {"", "10.75.4.1"}, {"invalid", "invalid"}} {
		r := baseReq()
		r.DHCP, r.IP, r.Gateway = true, values[0], values[1]
		if _, err := validateProvReq(r); err == nil || err.Error() != "con il DHCP non si indicano IP e gateway" {
			t.Fatalf("DHCP conflict: %v", err)
		}
	}
}

func TestProvisionClusterIPModes(t *testing.T) {
	reportSettingsTestRouter(t)
	provFast(t)
	for _, tc := range []struct {
		name, mode, ip, gateway string
		dhcp, noSettings        bool
		wantError, wantConfig   string
	}{
		{name: "legacy refuses DHCP", noSettings: true, dhcp: true, wantError: "il cluster usa indirizzi statici: DHCP non abilitato in Impostazioni, Infrastruttura"},
		{name: "default refuses DHCP", dhcp: true, wantError: "il cluster usa indirizzi statici: DHCP non abilitato in Impostazioni, Infrastruttura"},
		{name: "static refuses DHCP", mode: "static", dhcp: true, wantError: "il cluster usa indirizzi statici: DHCP non abilitato in Impostazioni, Infrastruttura"},
		{name: "DHCP conflicts with IP", mode: "both", dhcp: true, ip: "192.0.2.20/24", wantError: "con il DHCP non si indicano IP e gateway"},
		{name: "DHCP conflicts with gateway", mode: "both", dhcp: true, gateway: "192.0.2.1", wantError: "con il DHCP non si indicano IP e gateway"},
		{name: "DHCP cluster refuses IP", mode: "dhcp", ip: "192.0.2.20/24", wantError: "il cluster usa il DHCP: non indicare un IP"},
		{name: "DHCP cluster refuses invalid IP", mode: "dhcp", ip: "<script>", wantError: "il cluster usa il DHCP: non indicare un IP"},
		{name: "DHCP cluster forces flag", mode: "dhcp", wantConfig: "ip=dhcp"},
		{name: "DHCP cluster explicit flag", mode: "dhcp", dhcp: true, wantConfig: "ip=dhcp"},
		{name: "DHCP cluster gateway refused", mode: "dhcp", gateway: "192.0.2.1", wantError: "con il DHCP non si indicano IP e gateway"},
		{name: "both accepts DHCP", mode: "both", dhcp: true, wantConfig: "ip=dhcp"},
		{name: "both accepts static", mode: "both", ip: "192.0.2.20/24", gateway: "192.0.2.1", wantConfig: "ip=192.0.2.20/24,gw=192.0.2.1"},
		{name: "both empty leaves template", mode: "both"},
		{name: "static unchanged", mode: "static", ip: "192.0.2.20/24", gateway: "192.0.2.1", wantConfig: "ip=192.0.2.20/24,gw=192.0.2.1"},
		{name: "static empty unchanged", mode: "static"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeProv()
			cfg := config.Get()
			cfg.Clusters[0].URL = "https://pve.example"
			cfg.Clusters[0].Network = nil
			if !tc.noSettings {
				cfg.Clusters[0].Network = &config.NetworkSettings{IPMode: tc.mode}
			}
			if err := config.Update(cfg); err != nil {
				t.Fatal(err)
			}
			r := baseReq()
			r.IP, r.Gateway, r.DHCP = tc.ip, tc.gateway, tc.dhcp
			no := false
			r.Start = &no
			body, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantError != "" {
				w := httptest.NewRecorder()
				(&Handler{}).PostProvisionJob(w, httptest.NewRequest("POST", "/api/provision/job", bytes.NewReader(body)))
				var reply map[string]string
				if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
					t.Fatal(err)
				}
				if w.Code != 400 || reply["error"] != tc.wantError || f.log() != "" {
					t.Fatalf("refusal %d %s, writes %s", w.Code, w.Body, f.log())
				}
				return
			}
			plan, err := validateProvClusterReq(r, config.Get().Clusters[0].Network)
			if err != nil {
				t.Fatal(err)
			}
			j, err := startProv(f, 0, "C", plan, noOpts, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			v := waitProv(t, j)
			if v.Result == provFailed || f.cloudInit.Get("ipconfig0") != tc.wantConfig {
				t.Fatalf("cloud-init %v, result %+v", f.cloudInit, v)
			}
		})
	}
}

// ROADMAP 29: the cicustom prepared for a profile is written with the cloud-init values, before the start, and the
// job step says what the profile installs.
func TestProvisionWritesTheProfileCicustom(t *testing.T) {
	provFast(t)
	f := newFakeProv()
	p := mustPlanProv(t, baseReq())
	p.cicustom = "vendor=local:snippets/vendor_debian_13_xabcdef012345.yaml"
	p.profileNote = "pacchetti scelti: 2 pacchetti al primo avvio"
	j, err := startProv(f, 3, "C", p, noOpts, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	v := waitProv(t, j)
	if v.Result != provOK || f.cloudInit.Get("cicustom") != p.cicustom {
		t.Fatalf("%+v cicustom %q", v, f.cloudInit.Get("cicustom"))
	}
	w := f.log()
	if ci, st := strings.Index(w, "cloudinit 200"), strings.Index(w, "start 200"); ci < 0 || st < 0 || ci > st {
		t.Fatalf("cicustom must be written before the start:\n%s", w)
	}
	found := false
	for _, s := range v.Steps {
		found = found || (s.Phase == provPhCloudInit && strings.Contains(s.Note, "2 pacchetti"))
	}
	if !found {
		t.Errorf("profile note missing: %+v", v.Steps)
	}
}
