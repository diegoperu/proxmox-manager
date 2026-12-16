package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"

	"proxmox-manager/internal/auth"
	"proxmox-manager/internal/config"
)

// nodeCommandAPI is what a command to one or more nodes needs.
type nodeCommandAPI interface {
	clusterStatusAPI
	NodeCommand(node, cmd string) (json.RawMessage, error)
}

const maxNodeCommands = 64

// nodeCommandResult: Status is ok | refused | unknown | offline | held.
type nodeCommandResult struct {
	Node    string `json:"node"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func (r nodeCommandResult) httpStatus() int {
	switch r.Status {
	case "ok":
		return http.StatusOK
	case "offline", "held":
		return http.StatusConflict
	}
	return http.StatusBadGateway
}

var (
	nodeCommandMu   sync.Mutex
	nodeCommandBusy = map[int]bool{} // one command at a time per cluster
)

func beginNodeCommand(idx int) bool {
	nodeCommandMu.Lock()
	defer nodeCommandMu.Unlock()
	if nodeCommandBusy[idx] {
		return false
	}
	nodeCommandBusy[idx] = true
	return true
}

func endNodeCommand(idx int) {
	nodeCommandMu.Lock()
	defer nodeCommandMu.Unlock()
	delete(nodeCommandBusy, idx)
}

// PostNodeCommands restarts or shuts down one or more nodes with a single confirmation (D207).
// The node that answers the manager gets the command last: once it goes down, no other node can be reached.
func (h *Handler) PostNodeCommands(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		Command string   `json:"command"`
		Nodes   []string `json:"nodes"`
	}
	if !strictBody(w, r, 8<<10, &in) {
		return
	}
	if !nodeCommands[in.Command] {
		writeError(w, errBadAction, http.StatusBadRequest)
		return
	}
	if len(in.Nodes) == 0 || len(in.Nodes) > maxNodeCommands {
		writeError(w, fmt.Errorf("servono da 1 a %d nodi", maxNodeCommands), http.StatusBadRequest)
		return
	}
	seen := map[string]bool{}
	for _, n := range in.Nodes {
		if !nodeNamePattern.MatchString(n) || seen[n] {
			writeError(w, errBadTarget, http.StatusBadRequest)
			return
		}
		seen[n] = true
	}
	idx := clusterIdx(r)
	c, err := h.nodeCommandClient(idx)
	if err != nil {
		writeError(w, errors.New("cluster non configurato"), http.StatusBadRequest)
		return
	}
	if !beginNodeCommand(idx) {
		writeReason(w, http.StatusConflict, "busy", errors.New("un altro comando ai nodi è in corso in questo cluster"), nil)
		return
	}
	defer endNodeCommand(idx)
	entry, online, err := nodeCommandMembers(c)
	if err != nil {
		writeReason(w, http.StatusBadGateway, "cluster_unreadable", errors.New("stato del cluster non leggibile: nessun comando inviato"), nil)
		return
	}
	for _, n := range in.Nodes {
		if _, member := online[n]; !member {
			writeReason(w, http.StatusConflict, "not_member", errors.New(n+" non fa parte del cluster: nessun comando inviato"), nil)
			return
		}
	}
	if r.Context().Err() != nil {
		return // nobody is waiting any more: start nothing
	}
	results := runNodeCommands(c, in.Command, in.Nodes, entry, online)
	for _, res := range results {
		auth.NoteAudit(r.Context(), "node="+res.Node+" cmd="+in.Command, res.httpStatus())
	}
	writeJSON(w, map[string]any{"results": results})
}

func (h *Handler) nodeCommandClient(idx int) (nodeCommandAPI, error) {
	if h.nodeCommandAPI != nil {
		return h.nodeCommandAPI, nil
	}
	if _, err := config.GetCluster(idx); err != nil {
		return nil, err
	}
	return h.getClientFor(idx)
}

// nodeCommandMembers returns the node that is answering ("local" in /cluster/status) and the state of every node.
func nodeCommandMembers(c nodeCommandAPI) (entry string, online map[string]bool, err error) {
	nodes, err := stepClusterNodes(c)
	if err != nil || len(nodes) == 0 {
		return "", nil, errors.New("stato del cluster non leggibile")
	}
	online = map[string]bool{}
	for _, n := range nodes {
		online[n.Name] = n.Online
		if n.Local {
			entry = n.Name
		}
	}
	if entry == "" { // without it the order cannot be decided
		return "", nil, errors.New("nodo di ingresso non noto")
	}
	return entry, online, nil
}

// runNodeCommands sends the command to all the other nodes together, then to the entry node. If another node did
// not accept it, the entry node is left running: without it the command could not be sent again.
func runNodeCommands(c nodeCommandAPI, cmd string, nodes []string, entry string, online map[string]bool) []nodeCommandResult {
	results := make([]nodeCommandResult, len(nodes))
	last, failed := -1, false
	var wg sync.WaitGroup
	for i, n := range nodes {
		switch {
		case !online[n]:
			results[i] = nodeCommandResult{n, "offline", "il nodo non è in linea: comando non inviato"}
		case n == entry:
			last = i
		default:
			wg.Go(func() { results[i] = sendNodeCommand(c, n, cmd) })
		}
	}
	wg.Wait()
	for i, r := range results {
		if i != last && r.Status != "ok" && r.Status != "offline" {
			failed = true
		}
	}
	switch {
	case last < 0:
	case failed:
		results[last] = nodeCommandResult{entry, "held", "comando non inviato: un altro nodo non lo ha accettato e il manager raggiunge il cluster da questo. Controlla e riprova"}
	default:
		results[last] = sendNodeCommand(c, entry, cmd)
	}
	return results
}

func sendNodeCommand(c nodeCommandAPI, node, cmd string) nodeCommandResult {
	log.Printf("node command: %s on %s", cmd, node)
	_, err := c.NodeCommand(node, cmd)
	switch {
	case err == nil:
		return nodeCommandResult{node, "ok", "comando accettato"}
	case isForbidden(err):
		log.Printf("node command: %s on %s: %v", cmd, node, err)
		return nodeCommandResult{node, "refused", "permessi Proxmox insufficienti (serve Sys.PowerMgmt)"}
	case strings.HasPrefix(err.Error(), "proxmox 4"), strings.HasPrefix(err.Error(), "proxmox 500"), strings.HasPrefix(err.Error(), "proxmox 501"):
		log.Printf("node command: %s on %s: %v", cmd, node, err)
		return nodeCommandResult{node, "refused", "Proxmox ha rifiutato il comando"}
	}
	// No answer, or the answer of the proxy in front of a node (595, 596): the command may have arrived.
	log.Printf("node command: %s on %s: %v", cmd, node, err)
	return nodeCommandResult{node, "unknown", "nessuna risposta: il comando potrebbe essere arrivato, controlla il nodo prima di riprovare"}
}
