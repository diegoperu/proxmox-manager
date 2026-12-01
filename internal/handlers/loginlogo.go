package handlers

// Custom logo of the login page. GET /api/auth/logo is public (the login page needs it before anyone is signed in)
// and serves only the stored, re-encoded PNG; PUT /api/branding/login-logo (administrators) uploads, changes the
// way it is shown, or removes it.

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"proxmox-manager/internal/branding"
	"proxmox-manager/internal/config"
)

const loginLogoBodyMax = 1<<20*4/3 + 4096 // base64 of the largest accepted file, plus the JSON around it

func (h *Handler) GetLoginLogo(w http.ResponseWriter, r *http.Request) {
	l := config.GetLoginLogo()
	if l == nil {
		http.NotFound(w, r)
		return
	}
	data, err := branding.Load(config.Path())
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("login logo: %v", err)
		}
		http.NotFound(w, r)
		return
	}
	etag := `"` + strconv.FormatInt(l.Version, 10) + `"`
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(data)
}

type loginLogoView struct {
	Mode    string `json:"mode"`
	Version int64  `json:"version"`
	HasLogo bool   `json:"has_logo"`
}

func loginLogoState() loginLogoView {
	if l := config.GetLoginLogo(); l != nil {
		return loginLogoView{Mode: l.Mode, Version: l.Version, HasLogo: true}
	}
	return loginLogoView{Mode: config.LogoBeside}
}

func (h *Handler) PutLoginLogo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, loginLogoBodyMax)
	var body struct {
		Mode   string `json:"mode"`
		Image  string `json:"image"`
		Remove bool   `json:"remove"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.More() {
		writeError(w, errors.New("richiesta non valida"), http.StatusBadRequest)
		return
	}
	if body.Remove {
		if body.Image != "" {
			writeError(w, errors.New("richiesta non valida"), http.StatusBadRequest)
			return
		}
		if err := config.SetLoginLogo(nil); err != nil {
			log.Printf("login logo: %v", err)
			writeError(w, errors.New("impossibile salvare l'impostazione"), http.StatusInternalServerError)
			return
		}
		if err := branding.Remove(config.Path()); err != nil {
			log.Printf("login logo: remove file: %v", err)
		}
		writeJSON(w, loginLogoState())
		return
	}
	cur := config.GetLoginLogo()
	mode := body.Mode
	if mode == "" && cur != nil {
		mode = cur.Mode
	}
	if !config.ValidLogoMode(mode) {
		writeError(w, config.ErrLogoMode, http.StatusBadRequest)
		return
	}
	version := int64(0)
	if cur != nil {
		version = cur.Version
	}
	if body.Image != "" {
		clean, err := branding.FromDataURL(body.Image)
		if err != nil {
			writeError(w, err, http.StatusBadRequest)
			return
		}
		if err := branding.Save(config.Path(), clean); err != nil {
			log.Printf("login logo: save: %v", err)
			writeError(w, errors.New("impossibile salvare il logo"), http.StatusInternalServerError)
			return
		}
		version = time.Now().UnixNano()
	} else if cur == nil {
		writeError(w, errors.New("scegli prima un'immagine"), http.StatusBadRequest)
		return
	}
	if err := config.SetLoginLogo(&config.LoginLogo{Mode: mode, Version: version}); err != nil {
		log.Printf("login logo: %v", err)
		writeError(w, errors.New("impossibile salvare l'impostazione"), http.StatusInternalServerError)
		return
	}
	writeJSON(w, loginLogoState())
}
