package handlers

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"proxmox-manager/internal/api"
)

// deleteTaskWait bounds how long the request follows the destroy task: removing large disks can take longer, and
// Proxmox carries on alone.
const deleteTaskWait = 90 * time.Second

func (h *Handler) DeleteVM(w http.ResponseWriter, r *http.Request) { h.deleteGuest(w, r, "qemu") }

func (h *Handler) DeleteContainer(w http.ResponseWriter, r *http.Request) { h.deleteGuest(w, r, "lxc") }

// deleteGuest destroys one VM or container. It never stops anything: the guest must already be stopped, not a
// template, not locked, not protected, and the caller must send its exact name as confirmation. Role and TOTP are
// checked by the route table.
func (h *Handler) deleteGuest(w http.ResponseWriter, r *http.Request, kind string) {
	node := chi.URLParam(r, "node")
	vmid, ok := validVMID(chi.URLParam(r, "vmid"))
	if !ok || !nodeNamePattern.MatchString(node) {
		writeError(w, errBadTarget, http.StatusBadRequest)
		return
	}
	var in struct {
		Confirm string `json:"confirm"`
	}
	if !strictBody(w, r, 1<<10, &in) {
		return
	}
	client, err := h.getClientFor(clusterIdx(r))
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return
	}
	g, err := readGuest(client, node, kind, vmid)
	if err != nil {
		deleteFailure(w, kind, node, vmid, err)
		return
	}
	switch {
	case g.template:
		writeReason(w, http.StatusConflict, "template", errors.New("i template non si cancellano da qui"), nil)
	case g.status != "stopped":
		writeReason(w, http.StatusConflict, "not_stopped", errors.New("va spenta prima di cancellarla"), nil)
	case g.lock != "":
		writeReason(w, http.StatusConflict, "locked", errors.New("un'altra operazione è in corso su questo guest (backup, migrazione, snapshot)"), nil)
	case g.protected:
		writeReason(w, http.StatusConflict, "protected", errors.New("protezione attiva in Proxmox: toglierla prima di cancellare"), nil)
	case in.Confirm != g.name:
		writeReason(w, http.StatusConflict, "name_mismatch", errors.New("il nome digitato non coincide con quello del guest: ricarica l'elenco"), nil)
	default:
		log.Printf("delete %s=%d name=%q node=%s cluster=%d", kind, vmid, g.name, node, clusterIdx(r))
		var upid json.RawMessage
		if kind == "lxc" {
			upid, err = client.DeleteContainer(node, vmid)
		} else {
			upid, err = client.DeleteVM(node, vmid)
		}
		if err != nil {
			deleteFailure(w, kind, node, vmid, err)
			return
		}
		err = client.WaitForTask(upid, deleteTaskWait)
		if errors.Is(err, api.ErrTaskFailed) {
			log.Printf("delete %s=%d node=%s: %v", kind, vmid, node, err)
			writeReason(w, http.StatusBadGateway, "task_failed", errors.New("Proxmox non ha completato la cancellazione: controlla l'attività del cluster"), map[string]any{"upid": upid})
			return
		}
		writeJSON(w, map[string]any{"upid": upid, "done": err == nil})
	}
}

type guestState struct {
	name, status, lock  string
	template, protected bool
}

// readGuest reads the state right before deleting: nothing cached decides a destruction.
func readGuest(c *api.Client, node, kind string, vmid int) (guestState, error) {
	var g guestState
	raw, err := c.GetGuestConfig(node, kind, vmid)
	if err != nil {
		return g, err
	}
	var cfg struct {
		Name       string `json:"name"`
		Hostname   string `json:"hostname"`
		Lock       string `json:"lock"`
		Template   any    `json:"template"`
		Protection any    `json:"protection"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return g, err
	}
	raw, err = c.GetGuestStatus(node, kind, vmid)
	if err != nil {
		return g, err
	}
	var st struct {
		Status string `json:"status"`
		Lock   string `json:"lock"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return g, err
	}
	g.name, g.status, g.lock = cfg.Name, st.Status, cfg.Lock+st.Lock
	if kind == "lxc" {
		g.name = cfg.Hostname
	}
	if strings.TrimSpace(g.name) == "" {
		g.name = strconv.Itoa(vmid)
	}
	g.template, g.protected = flagSet(cfg.Template), flagSet(cfg.Protection)
	return g, nil
}

// flagSet reads a Proxmox boolean, sent as 1 or "1".
func flagSet(v any) bool { return v == float64(1) || v == "1" || v == true }

func deleteFailure(w http.ResponseWriter, kind, node string, vmid int, err error) {
	log.Printf("delete %s=%d node=%s: %v", kind, vmid, node, err)
	if isForbidden(err) {
		writeReason(w, http.StatusForbidden, "forbidden", errors.New("permessi Proxmox insufficienti per cancellare (serve VM.Allocate)"), nil)
		return
	}
	writeReason(w, http.StatusBadGateway, "not_confirmed", errors.New("Proxmox non ha confermato la cancellazione: controlla l'elenco prima di riprovare"), nil)
}
