package handlers

// GET /api/overview (ROADMAP 30, D174-D177): the at-a-glance state of every configured cluster, for the home
// page the app opens on when more than one cluster exists. Read only, all roles. One object per cluster with the
// condition computed here (one rule, the same as the single-cluster overview), read in parallel with a time cap
// per cluster so a slow or dead cluster never holds the page, and cached for a short time.

import (
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"proxmox-manager/internal/api"
	"proxmox-manager/internal/config"
)

const (
	overviewCritPct  = 85.0 // node RAM or CPU at or above this = needs attention (same as the page's Dashboard.CRIT)
	overviewTTL      = 30 * time.Second
	overviewFailTTL  = 15 * time.Second
	overviewCap      = 8 * time.Second
	overviewPartCap  = 6 * time.Second
	overviewMaxNodes = 64
)

type overviewAPI interface {
	cephAPI
	gpuAPI
	GetClusterResources(resType string) (json.RawMessage, error)
	GetClusterTasks() (json.RawMessage, error)
}

var _ overviewAPI = (*api.Client)(nil)

var overviewClient = func(cl config.ClusterConfig) overviewAPI {
	return api.NewClientCA(cl.URL, cl.APIToken, cl.TLSCA)
}

type overviewHot struct {
	Node string  `json:"node"`
	What string  `json:"what"` // ram | cpu
	Pct  float64 `json:"pct"`
}

type overviewCluster struct {
	Index     int            `json:"index"`
	Label     string         `json:"label"`
	Reachable bool           `json:"reachable"`
	LastOK    int64          `json:"last_ok"` // unix time of the last good reading (0 = never)
	Level     string         `json:"level"`   // ok | warn | bad
	NodesOn   int            `json:"nodes_online"`
	NodesAll  int            `json:"nodes_total"`
	Down      []string       `json:"down"`
	Hot       []overviewHot  `json:"hot"`
	VMsOn     int            `json:"vms_running"`
	VMsAll    int            `json:"vms_total"`
	RAMPct    float64        `json:"ram_assigned_pct"` // RAM given to running guests / RAM of the online nodes
	Failed    int            `json:"failed_tasks"`     // failed tasks in the last 24 hours
	Ceph      *overviewCeph  `json:"ceph"`
	GPU       *overviewGPU   `json:"gpu"`
	Nodes     []overviewNode `json:"nodes"`   // every node with its state, for the segmented bar
	Partial   []string       `json:"partial"` // parts that could not be read this time: tasks, ceph, gpu
}

type overviewNode struct {
	Name  string `json:"name"`
	State string `json:"state"` // ok | hot (RAM or CPU at the critical level) | down
}

type overviewCeph struct {
	Level  string  `json:"level"` // ok | warn | bad
	Health string  `json:"health"`
	Pct    float64 `json:"capacity_pct"`
}

type overviewGPU struct {
	Total    int `json:"total"`
	Assigned int `json:"assigned"`
	Problems int `json:"problems"`
}

type overviewCacheEntry struct {
	key  string // cluster URL: a changed URL is another cluster
	data overviewCluster
	at   time.Time
	ok   bool
}

var (
	overviewMu    sync.Mutex
	overviewCache = map[int]overviewCacheEntry{}
)

// cephLevel: HEALTH_ERR or capacity >= 95% = bad; anything but HEALTH_OK, or capacity >= 85% = warn.
func cephLevel(o cephOverview) string {
	switch {
	case o.Health == "HEALTH_ERR" || o.Capacity.Percent >= 95:
		return "bad"
	case o.Health != "HEALTH_OK" || o.Capacity.Percent >= 85:
		return "warn"
	}
	return "ok"
}

// overviewCondition is the one rule of the condition: a node down or Ceph in error = bad; hot nodes, failed
// tasks, Ceph warnings or GPUs to fix = warn; otherwise ok.
func overviewCondition(c overviewCluster) string {
	if !c.Reachable || len(c.Down) > 0 || (c.Ceph != nil && c.Ceph.Level == "bad") {
		return "bad"
	}
	if len(c.Hot) > 0 || c.Failed > 0 || (c.Ceph != nil && c.Ceph.Level == "warn") || (c.GPU != nil && c.GPU.Problems > 0) {
		return "warn"
	}
	return "ok"
}

// markNode sets the state of a node already listed (a hot node is never marked over a down one).
func (c *overviewCluster) markNode(name, state string) {
	for i := range c.Nodes {
		if c.Nodes[i].Name == name && c.Nodes[i].State != "down" {
			c.Nodes[i].State = state
		}
	}
}

func resStr(r map[string]interface{}, k string) string { s, _ := r[k].(string); return s }

// readOverview reads one cluster. Parts that fail are listed in Partial; the cluster is unreachable only when
// the resources (the base of everything) cannot be read.
func readOverview(c overviewAPI, idx int, label string, now time.Time) overviewCluster {
	out := overviewCluster{Index: idx, Label: label, Level: "bad", Down: []string{}, Hot: []overviewHot{}, Nodes: []overviewNode{}, Partial: []string{}}
	raw, err := c.GetClusterResources("")
	if err != nil {
		return out
	}
	var list []map[string]interface{}
	if json.Unmarshal(raw, &list) != nil {
		return out
	}
	out.Reachable = true
	var memAssigned, memTotal int64
	for _, r := range list {
		switch resStr(r, "type") {
		case "node":
			name := resStr(r, "node")
			if !nodeNamePattern.MatchString(name) {
				continue
			}
			out.NodesAll++
			if len(out.Nodes) < overviewMaxNodes {
				out.Nodes = append(out.Nodes, overviewNode{Name: name, State: "ok"})
			}
			if resStr(r, "status") != "online" {
				out.Down = append(out.Down, name)
				out.markNode(name, "down")
				continue
			}
			out.NodesOn++
			maxmem := intField(r, "maxmem")
			memTotal += maxmem
			if maxmem > 0 {
				if p := float64(intField(r, "mem")) * 100 / float64(maxmem); p >= overviewCritPct {
					out.Hot = append(out.Hot, overviewHot{Node: name, What: "ram", Pct: round1v(p)})
				}
			}
			if cpu, _ := r["cpu"].(float64); cpu*100 >= overviewCritPct {
				out.Hot = append(out.Hot, overviewHot{Node: name, What: "cpu", Pct: round1v(cpu * 100)})
			}
		case "qemu", "lxc":
			if isTemplateRes(r) {
				continue
			}
			out.VMsAll++
			if resStr(r, "status") == "running" {
				out.VMsOn++
				memAssigned += intField(r, "maxmem")
			}
		}
	}
	sort.Strings(out.Down)
	for _, h := range out.Hot {
		out.markNode(h.Node, "hot")
	}
	sort.Slice(out.Nodes, func(i, j int) bool { return naturalLess(out.Nodes[i].Name, out.Nodes[j].Name) })
	sort.Slice(out.Hot, func(i, j int) bool {
		if out.Hot[i].Node != out.Hot[j].Node {
			return naturalLess(out.Hot[i].Node, out.Hot[j].Node)
		}
		return out.Hot[i].What < out.Hot[j].What
	})
	if memTotal > 0 {
		out.RAMPct = round1v(float64(memAssigned) * 100 / float64(memTotal))
	}

	// tasks, Ceph, GPUs and the 24 h curve in parallel, each with its own cap
	var mu sync.Mutex
	partial := func(name string) { mu.Lock(); out.Partial = append(out.Partial, name); mu.Unlock() }
	var wg sync.WaitGroup
	part := func(name string, fn func() bool) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			done := make(chan bool, 1)
			go func() {
				defer func() {
					if v := recover(); v != nil {
						log.Printf("overview %s (cluster %d): %v", name, idx, v)
						done <- false
					}
				}()
				done <- fn()
			}()
			select {
			case ok := <-done:
				if !ok {
					partial(name)
				}
			case <-time.After(overviewPartCap):
				partial(name)
			}
		}()
	}
	part("tasks", func() bool {
		raw, err := c.GetClusterTasks()
		if err != nil {
			return false
		}
		var tasks []struct {
			Start  int64  `json:"starttime"`
			End    int64  `json:"endtime"`
			Status string `json:"status"`
		}
		if json.Unmarshal(raw, &tasks) != nil {
			return false
		}
		cutoff := now.Unix() - 24*3600
		n := 0
		for _, t := range tasks {
			if t.Start >= cutoff && t.End > 0 && t.Status != "" && t.Status != "OK" && !hasPrefix(t.Status, "WARNINGS") {
				n++
			}
		}
		mu.Lock()
		out.Failed = n
		mu.Unlock()
		return true
	})
	part("ceph", func() bool {
		v, err := cephCached("summary|"+strconv.Itoa(idx), cephSummaryTTL, func() (interface{}, error) { return fetchCephOverview(c, time.Now()) })
		if err != nil {
			return false
		}
		if o, ok := v.(cephOverview); ok && o.Available {
			mu.Lock()
			out.Ceph = &overviewCeph{Level: cephLevel(o), Health: o.Health, Pct: round1v(o.Capacity.Percent)}
			mu.Unlock()
		}
		return true
	})
	part("gpu", func() bool {
		v, err := cephCached("gpus|"+strconv.Itoa(idx), gpuCacheTTL, func() (interface{}, error) { return fetchGPUInventory(c, time.Now()) })
		if err != nil {
			return false
		}
		inv, ok := v.(GPUInventory)
		if !ok {
			return false
		}
		g := overviewGPU{Problems: len(inv.Problems)}
		for _, n := range inv.Nodes {
			for _, card := range n.Cards {
				g.Total++
				if card.Status != "free" {
					g.Assigned++
				}
			}
		}
		if g.Total > 0 {
			mu.Lock()
			out.GPU = &g
			mu.Unlock()
		}
		return true
	})
	wg.Wait()
	sort.Strings(out.Partial)
	out.Level = overviewCondition(out)
	return out
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

type overviewAnswer struct {
	Level    string            `json:"level"` // worst of the clusters: ok | warn | bad
	Clusters []overviewCluster `json:"clusters"`
}

// GetOverview: GET /api/overview. A cluster that does not answer in time is "not reachable" with the time of its
// last good reading; the page is never blocked by one slow cluster.
func (h *Handler) GetOverview(w http.ResponseWriter, r *http.Request) {
	cfg := config.Get()
	out := make([]overviewCluster, len(cfg.Clusters))
	var wg sync.WaitGroup
	now := time.Now()
	for i, cl := range cfg.Clusters {
		overviewMu.Lock()
		e, ok := overviewCache[i]
		overviewMu.Unlock()
		if ok && e.key == cl.URL {
			ttl := overviewTTL
			if !e.ok {
				ttl = overviewFailTTL
			}
			if now.Sub(e.at) < ttl {
				out[i] = e.data
				continue
			}
		}
		wg.Add(1)
		go func(i int, cl config.ClusterConfig, prev overviewCacheEntry, hadPrev bool) {
			defer wg.Done()
			done := make(chan overviewCluster, 1)
			go func() {
				defer func() {
					if v := recover(); v != nil {
						log.Printf("overview: cluster %d: %v", i, v)
						done <- overviewCluster{Index: i, Label: cl.Label, Level: "bad", Down: []string{}, Hot: []overviewHot{}, Nodes: []overviewNode{}, Partial: []string{}}
					}
				}()
				done <- readOverview(overviewClient(cl), i, cl.Label, time.Now())
			}()
			var res overviewCluster
			select {
			case res = <-done:
			case <-time.After(overviewCap):
				res = overviewCluster{Index: i, Label: cl.Label, Level: "bad", Down: []string{}, Hot: []overviewHot{}, Nodes: []overviewNode{}, Partial: []string{}}
			}
			t := time.Now()
			if res.Reachable {
				res.LastOK = t.Unix()
			} else if hadPrev && prev.key == cl.URL {
				res.LastOK = prev.data.LastOK
			}
			overviewMu.Lock()
			overviewCache[i] = overviewCacheEntry{key: cl.URL, data: res, at: t, ok: res.Reachable}
			overviewMu.Unlock()
			out[i] = res
		}(i, cl, e, ok)
	}
	wg.Wait()
	ans := overviewAnswer{Level: "ok", Clusters: out}
	for i := range out {
		out[i].Index = i
		out[i].Label = cfg.Clusters[i].Label
		switch out[i].Level {
		case "bad":
			ans.Level = "bad"
		case "warn":
			if ans.Level == "ok" {
				ans.Level = "warn"
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, ans)
}
