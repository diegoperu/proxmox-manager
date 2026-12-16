package handlers

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

// impactAPI: the reads needed to tell what stops when a node loses power.
type impactAPI interface {
	clusterStatusAPI
	GetClusterResources(string) (json.RawMessage, error)
	GetHAResources() (json.RawMessage, error)
	GetCephStatus() (json.RawMessage, error)
	GetCephOSD(string) (json.RawMessage, error)
	GetCephPools(string) (json.RawMessage, error)
}

// Severe warnings must be acknowledged one by one before a forced power-off (D203).
const (
	warnQuorum     = "quorum_lost"
	warnCeph       = "ceph_at_risk"
	warnUnknown    = "impact_unknown"
	warnUnreadable = "cluster_unreadable" // power-on only (D205)
)

type ipmiWarning struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

type impactGuest struct {
	VMID int    `json:"vmid"`
	Name string `json:"name"`
	Type string `json:"type"`
	HA   bool   `json:"ha"`
}

type impactQuorum struct {
	Total  int `json:"total"`
	Online int `json:"online"`
	After  int `json:"after"`
	Needed int `json:"needed"`
}

type impactCeph struct {
	Configured bool     `json:"configured"`
	OSDs       []int    `json:"osds"` // OSDs of the node that are up now
	Monitor    bool     `json:"monitor"`
	Reasons    []string `json:"reasons"`
}

// ipmiImpact is what a forced power-off stops. A part that could not be read is listed in Unknown: it is never
// presented as "nothing to stop".
type ipmiImpact struct {
	Node     string        `json:"node"`
	Online   *bool         `json:"online"`
	Member   *bool         `json:"member"`
	Contact  bool          `json:"contact"` // the manager reaches the cluster through this node
	Guests   []impactGuest `json:"guests"`
	Quorum   *impactQuorum `json:"quorum"`
	Ceph     *impactCeph   `json:"ceph"`
	Unknown  []string      `json:"unknown"`
	Warnings []ipmiWarning `json:"warnings"`
}

func (i *ipmiImpact) unknown(part string) { i.Unknown = append(i.Unknown, part) }

// severe returns the codes the administrator has to acknowledge.
func (i *ipmiImpact) severe() []string {
	codes := make([]string, 0, len(i.Warnings))
	for _, w := range i.Warnings {
		codes = append(codes, w.Code)
	}
	return codes
}

func buildIPMIImpact(c impactAPI, clusterURL, node string) ipmiImpact {
	out := ipmiImpact{Node: node, Guests: []impactGuest{}, Unknown: []string{}, Warnings: []ipmiWarning{}}
	nodes, err := stepClusterNodes(c)
	if err != nil || len(nodes) == 0 {
		// Without the cluster nothing else can be read: do not wait for one timeout per question.
		out.unknown("cluster")
		out.warn()
		return out
	}
	member, total, online, after, source := false, len(nodes), 0, 0, ""
	for _, n := range nodes {
		if n.Online {
			online++
			if n.Name != node {
				after++
				if source == "" {
					source = n.Name
				}
			}
		}
		if n.Name == node {
			member = true
			on := n.Online
			out.Online = &on
			if u, err := url.Parse(clusterURL); err == nil && (u.Hostname() == n.Address || strings.EqualFold(u.Hostname(), node)) {
				out.Contact = true
			}
			if source == "" && n.Online {
				source = n.Name
			}
		}
	}
	out.Member = &member
	// One vote per node, the Proxmox default. A single node has no quorum to lose.
	if total > 1 && member {
		out.Quorum = &impactQuorum{Total: total, Online: online, After: after, Needed: total/2 + 1}
	}
	impactGuests(c, node, &out)
	impactStorage(c, node, source, &out)
	out.warn()
	return out
}

func impactGuests(c impactAPI, node string, out *ipmiImpact) {
	raw, err := c.GetClusterResources("vm")
	rows, ok := readNodeList[removalGuest](raw, err)
	if !ok {
		out.unknown("guests")
		return
	}
	raw, err = c.GetHAResources()
	resources, ok := readNodeList[struct {
		SID string `json:"sid"`
	}](raw, err)
	if !ok {
		out.unknown("ha")
	}
	managed := map[string]bool{}
	for _, r := range resources {
		managed[r.SID] = true
	}
	for _, g := range rows {
		if g.Node != node || g.Status == "stopped" || (g.Type != "qemu" && g.Type != "lxc") {
			continue
		}
		sid := "vm:"
		if g.Type == "lxc" {
			sid = "ct:"
		}
		out.Guests = append(out.Guests, impactGuest{VMID: g.VMID, Name: g.Name, Type: g.Type, HA: managed[sid+itoa(g.VMID)]})
	}
	sort.Slice(out.Guests, func(i, j int) bool { return out.Guests[i].VMID < out.Guests[j].VMID })
}

func impactStorage(c impactAPI, node, source string, out *ipmiImpact) {
	raw, err := c.GetCephStatus()
	if classifyCephError(err) == cephNotConfigured {
		out.Ceph = &impactCeph{OSDs: []int{}, Reasons: []string{}}
		return
	}
	var st struct {
		Quorum []string `json:"quorum_names"`
		Monmap struct {
			Mons []struct {
				Name string `json:"name"`
			} `json:"mons"`
		} `json:"monmap"`
		PGMap struct {
			Total  int `json:"num_pgs"`
			States []struct {
				Name  string `json:"state_name"`
				Count int    `json:"count"`
			} `json:"pgs_by_state"`
		} `json:"pgmap"`
	}
	if !readinessRead(raw, err, &st) || len(st.Monmap.Mons) == 0 || source == "" {
		out.unknown("ceph")
		return
	}
	raw, err = c.GetCephOSD(source)
	osds, ok := removalOSDs(raw, err)
	if !ok {
		out.unknown("ceph")
		return
	}
	ceph := &impactCeph{Configured: true, OSDs: []int{}, Reasons: []string{}}
	out.Ceph = ceph
	risk := func(text string) { ceph.Reasons = append(ceph.Reasons, text) }

	left := 0
	for _, q := range st.Quorum {
		if q == node {
			ceph.Monitor = true
		} else {
			left++
		}
	}
	if ceph.Monitor && left < len(st.Monmap.Mons)/2+1 {
		risk("i monitor rimasti non bastano per il quorum di Ceph")
	}
	downElsewhere := 0
	for _, o := range osds {
		switch {
		case o.Host == node && o.Status == "up":
			ceph.OSDs = append(ceph.OSDs, o.ID)
		case o.Host != node && o.Status != "up":
			downElsewhere++
		}
	}
	sort.Ints(ceph.OSDs)
	if len(ceph.OSDs) == 0 {
		return // no data copy disappears with this node
	}
	if downElsewhere > 0 {
		risk("altri OSD sono già fermi su altri nodi")
	}
	clean := 0
	for _, s := range st.PGMap.States {
		if s.Name == "active+clean" || strings.HasPrefix(s.Name, "active+clean+") {
			clean += s.Count
		}
	}
	if clean < st.PGMap.Total {
		risk("alcuni dati non hanno ancora tutte le copie (PG non puliti)")
	}
	raw, err = c.GetCephPools(source)
	pools, ok := readNodeList[struct {
		Name    string `json:"pool_name"`
		Size    int    `json:"size"`
		MinSize int    `json:"min_size"`
	}](raw, err)
	if !ok {
		out.unknown("ceph")
		return
	}
	for _, p := range pools {
		if p.Size-1 < p.MinSize || p.Size < 2 {
			risk("con una copia in meno il pool " + p.Name + " si ferma")
		}
	}
}

func (i *ipmiImpact) warn() {
	if len(i.Unknown) > 0 {
		i.Warnings = append(i.Warnings, ipmiWarning{warnUnknown, "Non è stato possibile leggere tutto ciò che si ferma."})
	}
	if q := i.Quorum; q != nil && q.After < q.Needed {
		i.Warnings = append(i.Warnings, ipmiWarning{warnQuorum, "Il cluster perde il quorum: le VM accese continuano, ma non si possono avviare, spostare o modificare."})
	}
	if i.Ceph != nil && len(i.Ceph.Reasons) > 0 {
		i.Warnings = append(i.Warnings, ipmiWarning{warnCeph, "Lo storage Ceph potrebbe fermarsi, e con lui le VM di tutto il cluster: " + strings.Join(i.Ceph.Reasons, "; ") + "."})
	}
}
