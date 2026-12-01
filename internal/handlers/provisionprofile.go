package handlers

// Packages at creation (ROADMAP 29, D182-D186). Before anything is written in Proxmox the server:
//
//  1. reads the template's cicustom: its vendor snippet must be a base snippet of the tooling on the `local` storage
//     (the folder the node gate writes), otherwise the packages cannot be added;
//  2. builds the profile snippet from the embedded tooling and the closed catalog (no text from the request);
//  3. lists the target node over the manager's SSH access (confirmed host key only) and compares the file:
//     - a saved profile must already be there with the same content (D183): if not, 409 and nothing happens;
//     - a one-off selection (D182) is delivered to the target node only, through the same gate as the
//       synchronisation (rsync into snippets/, never --delete), and verified by reading the node again;
//  4. passes the new cicustom (the template's, with the profile snippet as vendor) to the creation.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"

	"proxmox-manager/internal/config"
	"proxmox-manager/internal/pkgcatalog"
	"proxmox-manager/internal/snippetsync"
)

var packageIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// validPackageIDs: empty is fine (no packages); otherwise 1-80 distinct ids with the catalog syntax.
func validPackageIDs(ids []string) bool {
	if len(ids) > config.SoftTemplatePkgs {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if !packageIDPattern.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

type profileAPI interface {
	GetVMConfig(node string, vmid int) (json.RawMessage, error)
	GetClusterStatus() (json.RawMessage, error)
}

func profileRefusal(reason, msg string) error { return &provRefusal{Reason: reason, Msg: msg} }

// withVendor replaces the vendor item of a cicustom value, keeping the others (user, network, meta).
func withVendor(cicustom, vendor string) string {
	items := []string{}
	for _, it := range strings.Split(cicustom, ",") {
		it = strings.TrimSpace(it)
		if it == "" || strings.HasPrefix(it, "vendor=") {
			continue
		}
		items = append(items, it)
	}
	return strings.Join(append(items, "vendor="+vendor), ",")
}

func (h *Handler) prepareProfile(ctx context.Context, c profileAPI, idx int, cl config.ClusterConfig, p *provPlan) error {
	if p.Profile == "" && len(p.Packages) == 0 {
		return nil
	}
	if h.ssh == nil || h.snippets == nil {
		return profileRefusal("profile_unavailable", "l'accesso SSH del manager ai nodi non e' configurato: i pacchetti non si possono aggiungere")
	}
	var ids []string
	var key, what string
	if p.Profile != "" {
		s, ok := config.GetSoftTemplate(p.Profile)
		if !ok {
			return profileRefusal("profile_unknown", "template avanzato non trovato")
		}
		ids, key, what = s.Packages, s.ID, "template avanzato "+s.Name
	} else {
		ids, key, what = p.Packages, snippetsync.SelectionKey(p.Packages), "pacchetti scelti"
	}
	cat, err := pkgcatalog.Get()
	if err != nil {
		return err
	}

	// 1. the template's vendor snippet
	raw, err := c.GetVMConfig(p.TemplateNode, p.TemplateVMID)
	if err != nil {
		return profileRefusal("template", "template non leggibile")
	}
	var tcfg map[string]interface{}
	if json.Unmarshal(raw, &tcfg) != nil {
		return profileRefusal("template", "template non leggibile")
	}
	cicustom, _ := tcfg["cicustom"].(string)
	var vendorStorage, baseName string
	for _, it := range strings.Split(cicustom, ",") {
		if m := cicustomItem.FindStringSubmatch(strings.TrimSpace(it)); m != nil && m[1] == "vendor" {
			vendorStorage, baseName = m[2], m[3]
		}
	}
	bundle, err := h.snippets.Build(ctx, profileOf(cl))
	if err != nil {
		log.Printf("provision profile (cluster %d): %v", idx, err)
		return profileRefusal("profile_unavailable", "snippet non generabili")
	}
	osID := snippetsync.OSOfSnippet(osSnippetsOf(bundle), baseName)
	base, haveBase := bundle.Find("snippets/" + baseName)
	if osID == "" || !haveBase || vendorStorage != "local" {
		return profileRefusal("profile_template", "il template non usa uno snippet degli strumenti del manager sullo storage local: i pacchetti non si possono aggiungere")
	}

	// 2. the profile snippet
	file, res, err := snippetsync.ProfileFile(base, cat, ids, osID, key)
	if err != nil {
		return profileRefusal("profile_invalid", "pacchetti non validi")
	}
	if len(res.Packages) == 0 {
		return profileRefusal("profile_empty", "nessuno dei pacchetti scelti e' disponibile su "+osID)
	}

	// 3. the target node
	nodes, err := clusterNodes(c)
	if err != nil {
		return profileRefusal("profile_node", "nodi del cluster non leggibili")
	}
	var target *syncNode
	for i := range nodes {
		if nodes[i].Name == p.TargetNode {
			target = &nodes[i]
		}
	}
	if target == nil {
		return profileRefusal("profile_node", "nodo di destinazione sconosciuto")
	}
	have := func() (string, error) {
		l := checkSyncNodeListing(ctx, h.ssh, *target)
		if l.state != "ok" {
			return "", errors.New(l.message)
		}
		for _, e := range l.listing.Entries {
			if e.Path == file.Key() {
				return e.Hash, nil
			}
		}
		return "", nil
	}
	got, err := have()
	if err != nil {
		return profileRefusal("profile_node", "accesso del manager al nodo "+p.TargetNode+" non disponibile: "+err.Error())
	}
	if got != file.Hash {
		if p.Profile != "" { // D183: never a different content than the one the page shows
			return profileRefusal("profile_not_synced", "lo snippet del template avanzato non e' aggiornato sul nodo "+p.TargetNode+": sincronizza gli snippet dalla pagina Preparazione nodi")
		}
		lock := syncOpLock(idx)
		if !lock.TryLock() {
			return profileRefusal("busy", "una sincronizzazione e' in corso su questo cluster: riprova tra poco")
		}
		err := h.deliverOne(ctx, target.Address, file)
		lock.Unlock()
		if err != nil {
			log.Printf("provision profile (cluster %d): delivery of %s to %s: %v", idx, file.Path, p.TargetNode, err)
			return profileRefusal("profile_delivery", "consegna dei pacchetti scelti al nodo "+p.TargetNode+" non riuscita")
		}
		if got, err = have(); err != nil || got != file.Hash {
			return profileRefusal("profile_delivery", "lo snippet consegnato al nodo "+p.TargetNode+" non risulta identico")
		}
		log.Printf("provision profile (cluster %d): one-off snippet %s delivered to %s", idx, file.Path, p.TargetNode)
	}

	// 4. what the creation writes
	p.cicustom = withVendor(cicustom, "local:snippets/"+file.Path)
	note := fmt.Sprintf("%s: %d pacchetti al primo avvio", what, len(res.Packages))
	if len(res.Skipped) > 0 {
		note += " (non disponibili su " + osID + ": " + strings.Join(res.Skipped, ", ") + ")"
	}
	p.profileNote = note
	return nil
}

// deliverOne writes one snippet to a node through the gate (same path as the synchronisation).
func (h *Handler) deliverOne(ctx context.Context, address string, f snippetsync.File) error {
	b := &snippetsync.Bundle{Files: []snippetsync.File{f}}
	stage, err := snippetsync.Stage(b, "snippets", []string{f.Key()})
	if err != nil {
		return err
	}
	if stage == "" {
		return errors.New("niente da consegnare")
	}
	defer os.RemoveAll(stage)
	return h.ssh.Push(ctx, address, stage, "snippets")
}
