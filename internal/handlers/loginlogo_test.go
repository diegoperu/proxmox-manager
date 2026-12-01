package handlers

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"proxmox-manager/internal/config"
)

func logoPNG(w, h int) string {
	var b bytes.Buffer
	png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h)))
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

func logoRouter(t *testing.T) chi.Router {
	t.Helper()
	reportSettingsTestRouter(t)
	h := &Handler{}
	r := chi.NewRouter()
	r.Get("/api/auth/logo", h.GetLoginLogo)
	r.Put("/api/branding/login-logo", h.PutLoginLogo)
	return r
}

func TestLoginLogoLifecycle(t *testing.T) {
	r := logoRouter(t)
	if w := reportRequest(r, "GET", "/api/auth/logo", ""); w.Code != 404 {
		t.Fatalf("no logo yet: %d", w.Code)
	}
	if w := reportRequest(r, "PUT", "/api/branding/login-logo", `{"mode":"beside"}`); w.Code != 400 {
		t.Fatalf("mode without image and without logo: %d", w.Code)
	}
	body, _ := json.Marshal(map[string]string{"mode": "replace", "image": logoPNG(120, 60)})
	w := reportRequest(r, "PUT", "/api/branding/login-logo", string(body))
	var v loginLogoView
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || !v.HasLogo || v.Mode != "replace" || v.Version <= 0 {
		t.Fatalf("upload %d %s", w.Code, w.Body)
	}
	w = reportRequest(r, "GET", "/api/auth/logo", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(w.Header().Get("Content-Security-Policy"), "default-src 'none'") || !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("serve: %d %v", w.Code, w.Header())
	}
	// conditional request
	req := httptest.NewRequest("GET", "/api/auth/logo", nil)
	req.Header.Set("If-None-Match", w.Header().Get("ETag"))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Errorf("etag: %d", rec.Code)
	}
	// change only the mode: same image, same version
	w = reportRequest(r, "PUT", "/api/branding/login-logo", `{"mode":"beside"}`)
	var v2 loginLogoView
	json.Unmarshal(w.Body.Bytes(), &v2)
	if w.Code != 200 || v2.Mode != "beside" || v2.Version != v.Version {
		t.Fatalf("mode change %d %+v", w.Code, v2)
	}
	if l := config.GetLoginLogo(); l == nil || l.Mode != "beside" {
		t.Errorf("not stored: %+v", l)
	}
	// remove
	w = reportRequest(r, "PUT", "/api/branding/login-logo", `{"remove":true}`)
	if w.Code != 200 || config.GetLoginLogo() != nil {
		t.Fatalf("remove %d", w.Code)
	}
	if w = reportRequest(r, "GET", "/api/auth/logo", ""); w.Code != 404 {
		t.Errorf("after remove: %d", w.Code)
	}
}

func TestLoginLogoRejectsBadInput(t *testing.T) {
	r := logoRouter(t)
	svg := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg onload="alert(1)"/>`))
	for name, body := range map[string]string{
		"svg":       `{"mode":"beside","image":"` + svg + `"}`,
		"bad mode":  `{"mode":"floating","image":"` + logoPNG(64, 64) + `"}`,
		"too small": `{"mode":"beside","image":"` + logoPNG(4, 4) + `"}`,
		"huge":      `{"mode":"beside","image":"` + logoPNG(1700, 1700) + `"}`,
		"unknown":   `{"mode":"beside","image":"` + logoPNG(64, 64) + `","x":1}`,
		"both":      `{"remove":true,"image":"` + logoPNG(64, 64) + `"}`,
		"junk":      `not json`,
		"two":       `{"mode":"beside"} {}`,
	} {
		if w := reportRequest(r, "PUT", "/api/branding/login-logo", body); w.Code != 400 {
			t.Errorf("%s accepted: %d", name, w.Code)
		}
	}
	if config.GetLoginLogo() != nil {
		t.Error("something was stored")
	}
	if _, err := os.Stat("branding"); err == nil {
		if entries, _ := os.ReadDir("branding"); len(entries) > 0 {
			t.Errorf("files written for rejected uploads: %v", entries)
		}
	}
}
