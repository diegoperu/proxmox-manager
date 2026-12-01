package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

type fakeOverview struct {
	res      string
	tasks    string
	resErr   error
	tasksErr error
}

func (f *fakeOverview) GetClusterResources(string) (json.RawMessage, error) {
	if f.resErr != nil {
		return nil, f.resErr
	}
	return json.RawMessage(f.res), nil
}
func (f *fakeOverview) GetClusterTasks() (json.RawMessage, error) {
	if f.tasksErr != nil {
		return nil, f.tasksErr
	}
	return json.RawMessage(f.tasks), nil
}
func (f *fakeOverview) GetNodeRRD(string, string) (json.RawMessage, error) {
	now := time.Now().Unix()
	return json.RawMessage(fmt.Sprintf(`[{"time":%d,"memused":50,"memtotal":100},{"time":%d,"memused":60,"memtotal":100}]`, now-3600, now-1800)), nil
}
func (f *fakeOverview) GetNodes() (json.RawMessage, error)           { return json.RawMessage(`[]`), nil }
func (f *fakeOverview) GetCephOSD(string) (json.RawMessage, error)   { return nil, errors.New("n/a") }
func (f *fakeOverview) GetCephPools(string) (json.RawMessage, error) { return nil, errors.New("n/a") }
func (f *fakeOverview) GetCephServices(string, string) (json.RawMessage, error) {
	return nil, errors.New("n/a")
}
func (f *fakeOverview) GetCephFlags() (json.RawMessage, error)       { return nil, errors.New("n/a") }
func (f *fakeOverview) GetCephCrush(string) (json.RawMessage, error) { return nil, errors.New("n/a") }
func (f *fakeOverview) GetNodePCI(string) (json.RawMessage, error)   { return json.RawMessage(`[]`), nil }
func (f *fakeOverview) GetPCIMappings() (json.RawMessage, error)     { return json.RawMessage(`[]`), nil }
func (f *fakeOverview) GetVMs(string) (json.RawMessage, error)       { return json.RawMessage(`[]`), nil }
func (f *fakeOverview) GetVMConfig(string, int) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (f *fakeOverview) GetCephStatus() (json.RawMessage, error) {
	return nil, errors.New("proxmox 500: binary not installed")
}

const ovGiB = int64(1) << 30

func ovResources(n1mem, n2status string) string {
	return fmt.Sprintf(`[{"type":"node","node":"n1","status":"online","maxmem":%d,"mem":%s,"cpu":0.1},
{"type":"node","node":"n2","status":"%s","maxmem":%d,"mem":0,"cpu":0},
{"type":"qemu","vmid":100,"node":"n1","status":"running","maxmem":%d,"template":0},
{"type":"qemu","vmid":101,"node":"n1","status":"stopped","maxmem":%d,"template":0},
{"type":"qemu","vmid":9000,"node":"n1","status":"stopped","maxmem":%d,"template":1}]`, 100*ovGiB, n1mem, n2status, 100*ovGiB, 25*ovGiB, 8*ovGiB, 8*ovGiB)
}

func TestOverviewCondition(t *testing.T) {
	now := time.Now()
	ok := &fakeOverview{res: ovResources("1073741824", "online"), tasks: `[]`}
	c := readOverview(ok, 0, "A", now)
	if !c.Reachable || c.Level != "ok" || c.NodesOn != 2 || c.VMsOn != 1 || c.VMsAll != 2 {
		t.Fatalf("healthy cluster: %+v", c)
	}
	if c.RAMPct != 12.5 { // 25 GiB assigned on 200 GiB
		t.Errorf("ram pct %v", c.RAMPct)
	}
	if len(c.Nodes) != 2 || c.Nodes[0].Name != "n1" || c.Nodes[0].State != "ok" || c.Nodes[1].State != "ok" {
		t.Errorf("nodes %+v", c.Nodes)
	}
	if c.Ceph != nil {
		t.Error("no Ceph must stay nil")
	}

	down := readOverview(&fakeOverview{res: ovResources("1", "offline"), tasks: `[]`}, 0, "A", now)
	if down.Level != "bad" || len(down.Down) != 1 || down.Down[0] != "n2" || down.NodesOn != 1 || down.Nodes[1].State != "down" {
		t.Errorf("node down: %+v", down)
	}

	hot := readOverview(&fakeOverview{res: ovResources(fmt.Sprint(90*ovGiB), "online"), tasks: `[]`}, 0, "A", now)
	if hot.Level != "warn" || len(hot.Hot) != 1 || hot.Hot[0].What != "ram" || hot.Nodes[0].State != "hot" {
		t.Errorf("hot node: %+v", hot)
	}

	old, recent := now.Unix()-30*3600, now.Unix()-3600
	tasks := fmt.Sprintf(`[{"starttime":%d,"endtime":%d,"status":"ERROR: x"},{"starttime":%d,"endtime":%d,"status":"ERROR: y"},
{"starttime":%d,"endtime":%d,"status":"OK"},{"starttime":%d,"endtime":%d,"status":"WARNINGS: 1"}]`, old, old+5, recent, recent+5, recent, recent+5, recent, recent+5)
	failed := readOverview(&fakeOverview{res: ovResources("1", "online"), tasks: tasks}, 0, "A", now)
	if failed.Failed != 1 || failed.Level != "warn" {
		t.Errorf("failed tasks: %+v", failed)
	}
	// tasks unreadable: reported as partial, not as a problem and not as unreachable
	noTasks := readOverview(&fakeOverview{res: ovResources("1", "online"), tasksErr: errors.New("x")}, 0, "A", now)
	if !noTasks.Reachable || noTasks.Level != "ok" || len(noTasks.Partial) != 1 || noTasks.Partial[0] != "tasks" {
		t.Errorf("partial: %+v", noTasks)
	}
	// resources unreadable: not reachable, attention
	dead := readOverview(&fakeOverview{resErr: errors.New("timeout")}, 0, "A", now)
	if dead.Reachable || dead.Level != "bad" {
		t.Errorf("unreachable: %+v", dead)
	}
}

func TestCephLevel(t *testing.T) {
	var o cephOverview
	for health, want := range map[string]string{"HEALTH_OK": "ok", "HEALTH_WARN": "warn", "HEALTH_ERR": "bad", "": "warn"} {
		o.Health = health
		if got := cephLevel(o); got != want {
			t.Errorf("%q: %s", health, got)
		}
	}
	o.Health, o.Capacity.Percent = "HEALTH_OK", 96
	if cephLevel(o) != "bad" {
		t.Error("96% full is bad")
	}
	o.Capacity.Percent = 86
	if cephLevel(o) != "warn" {
		t.Error("86% full is a warning")
	}
}
