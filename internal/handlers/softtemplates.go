package handlers

// "Template avanzati" (ROADMAP 29, D169-D186): saved lists of catalog packages the manager turns into a cloud-init
// snippet. Only ids of the closed package catalog are accepted and stored; the real package names are looked up in
// the signed catalog, so nothing typed here reaches a snippet that runs as root in a VM.
//
// GET  /api/package-catalog      the catalog (all roles)
// GET  /api/soft-templates       the saved profiles (all roles)
// POST /api/soft-templates       create (administrator)
// PUT  /api/soft-templates/{id}  edit (administrator + TOTP)
// DELETE /api/soft-templates/{id} delete (administrator + TOTP); the snippets already on the nodes stay (D184)

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"

	"github.com/go-chi/chi/v5"
	"proxmox-manager/internal/config"
	"proxmox-manager/internal/pkgcatalog"
)

type catalogPackageView struct {
	pkgcatalog.Package
	AvailableOn []string `json:"available_on"` // operating systems where it installs
}

type catalogView struct {
	Groups   []pkgcatalog.Group   `json:"groups"`
	Packages []catalogPackageView `json:"packages"`
	Presets  []pkgcatalog.Preset  `json:"presets"`
	Systems  []string             `json:"systems"`
}

func catalogForPage(c *pkgcatalog.Catalog) catalogView {
	systems := make([]string, 0, len(pkgcatalog.Family))
	for id := range pkgcatalog.Family {
		systems = append(systems, id)
	}
	sort.Strings(systems)
	v := catalogView{Groups: c.Groups, Presets: c.Presets, Systems: systems, Packages: make([]catalogPackageView, 0, len(c.Packages))}
	for _, p := range c.Packages {
		on := []string{}
		for _, id := range systems {
			if len(p.Available(id)) > 0 {
				on = append(on, id)
			}
		}
		v.Packages = append(v.Packages, catalogPackageView{Package: p, AvailableOn: on})
	}
	return v
}

func (h *Handler) GetPackageCatalog(w http.ResponseWriter, r *http.Request) {
	c, err := pkgcatalog.Get()
	if err != nil {
		log.Printf("package catalog: %v", err)
		writeError(w, errors.New("catalogo dei pacchetti non disponibile"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, catalogForPage(c))
}

func (h *Handler) GetSoftTemplates(w http.ResponseWriter, r *http.Request) {
	list := config.SoftTemplates()
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]interface{}{"templates": list, "max": config.SoftTemplatesMax, "max_packages": config.SoftTemplatePkgs})
}

// decodeSoftTemplate reads and checks a body: strict fields, size, package ids that exist in the catalog.
func decodeSoftTemplate(w http.ResponseWriter, r *http.Request) (config.SoftTemplate, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var body struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Packages    []string `json:"packages"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.More() {
		writeError(w, errors.New("richiesta non valida"), http.StatusBadRequest)
		return config.SoftTemplate{}, false
	}
	s := config.SoftTemplate{Name: body.Name, Description: body.Description, Packages: body.Packages}
	if err := config.ValidSoftTemplate(&s); err != nil {
		writeError(w, err, http.StatusBadRequest)
		return s, false
	}
	cat, err := pkgcatalog.Get()
	if err != nil {
		writeError(w, errors.New("catalogo dei pacchetti non disponibile"), http.StatusInternalServerError)
		return s, false
	}
	known := map[string]bool{}
	for _, p := range cat.Packages {
		known[p.ID] = true
	}
	for _, id := range s.Packages {
		if !known[id] {
			writeError(w, errors.New("pacchetto non presente nel catalogo"), http.StatusBadRequest)
			return s, false
		}
	}
	return s, true
}

func softTemplateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, config.ErrSoftTemplateNotFound):
		writeError(w, err, http.StatusNotFound)
	case errors.Is(err, config.ErrSoftTemplateName), errors.Is(err, config.ErrSoftTemplateLimit):
		writeError(w, err, http.StatusConflict)
	default:
		log.Printf("soft template: %v", err)
		writeError(w, errors.New("impossibile salvare il template avanzato"), http.StatusInternalServerError)
	}
}

func (h *Handler) PostSoftTemplate(w http.ResponseWriter, r *http.Request) {
	s, ok := decodeSoftTemplate(w, r)
	if !ok {
		return
	}
	saved, err := config.AddSoftTemplate(s)
	if err != nil {
		softTemplateError(w, err)
		return
	}
	writeJSON(w, saved)
}

func (h *Handler) PutSoftTemplate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !config.IsSoftTemplateID(id) {
		writeError(w, errors.New("identificativo non valido"), http.StatusBadRequest)
		return
	}
	s, ok := decodeSoftTemplate(w, r)
	if !ok {
		return
	}
	saved, err := config.UpdateSoftTemplate(id, s)
	if err != nil {
		softTemplateError(w, err)
		return
	}
	writeJSON(w, saved)
}

func (h *Handler) DeleteSoftTemplate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !config.IsSoftTemplateID(id) {
		writeError(w, errors.New("identificativo non valido"), http.StatusBadRequest)
		return
	}
	if err := config.DeleteSoftTemplate(id); err != nil {
		softTemplateError(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "ok"})
}
