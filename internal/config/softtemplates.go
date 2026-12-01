package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"time"
)

// Soft templates (ROADMAP 29, D182-D186): named lists of catalog package ids the manager turns into a cloud-init
// vendor snippet. They are not Proxmox templates. Only ids are stored, never package names or any free text that
// could reach a snippet; the ids are checked against the catalog by the caller.

const (
	SoftTemplatesMax  = 32
	SoftTemplatePkgs  = 80
	softTemplateDescN = 160
)

type SoftTemplate struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Packages    []string `json:"packages"`
	Updated     int64    `json:"updated"`
}

var (
	softIDPattern   = regexp.MustCompile(`^p[0-9a-f]{8}$`)
	softNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,47}$`)
	softPkgPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	softDescPattern = regexp.MustCompile(`^[^\x00-\x1f<>&"']*$`)
)

var (
	ErrSoftTemplateNotFound = errors.New("template avanzato non trovato")
	ErrSoftTemplateName     = errors.New("esiste gia' un template avanzato con questo nome")
	ErrSoftTemplateLimit    = errors.New("troppi template avanzati")
)

func copySoft(list []SoftTemplate) []SoftTemplate {
	out := make([]SoftTemplate, len(list))
	for i, s := range list {
		out[i] = s
		out[i].Packages = append([]string{}, s.Packages...)
	}
	return out
}

// ValidSoftTemplate checks the shape (not the catalog): name, description and package id syntax, count, duplicates.
func ValidSoftTemplate(s *SoftTemplate) error {
	if !softNamePattern.MatchString(s.Name) {
		return errors.New("nome non valido (1-48 caratteri: lettere, cifre, spazio, punto, trattino)")
	}
	if len(s.Description) > softTemplateDescN || !softDescPattern.MatchString(s.Description) {
		return errors.New("descrizione non valida (al massimo 160 caratteri, senza < > & o apici)")
	}
	if len(s.Packages) == 0 || len(s.Packages) > SoftTemplatePkgs {
		return errors.New("scegli da 1 a 80 pacchetti")
	}
	seen := map[string]bool{}
	for _, p := range s.Packages {
		if !softPkgPattern.MatchString(p) || seen[p] {
			return errors.New("elenco dei pacchetti non valido")
		}
		seen[p] = true
	}
	return nil
}

// SoftTemplates returns a copy of the saved profiles.
func SoftTemplates() []SoftTemplate {
	mu.RLock()
	defer mu.RUnlock()
	return copySoft(current.SoftTemplates)
}

// GetSoftTemplate returns one profile by id.
func GetSoftTemplate(id string) (SoftTemplate, bool) {
	for _, s := range SoftTemplates() {
		if s.ID == id {
			return s, true
		}
	}
	return SoftTemplate{}, false
}

// IsSoftTemplateID tells whether s looks like an id the manager generated.
func IsSoftTemplateID(s string) bool { return softIDPattern.MatchString(s) }

func newSoftID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "p" + hex.EncodeToString(b[:]), nil
}

func nameTaken(list []SoftTemplate, name, exceptID string) bool {
	for _, s := range list {
		if s.ID != exceptID && s.Name == name {
			return true
		}
	}
	return false
}

// AddSoftTemplate saves a new profile and returns it with its generated id.
func AddSoftTemplate(s SoftTemplate) (SoftTemplate, error) {
	if err := ValidSoftTemplate(&s); err != nil {
		return SoftTemplate{}, err
	}
	id, err := newSoftID()
	if err != nil {
		return SoftTemplate{}, err
	}
	s.ID, s.Updated = id, time.Now().Unix()
	s.Packages = append([]string{}, s.Packages...)
	mu.Lock()
	defer mu.Unlock()
	if len(current.SoftTemplates) >= SoftTemplatesMax {
		return SoftTemplate{}, ErrSoftTemplateLimit
	}
	if nameTaken(current.SoftTemplates, s.Name, "") {
		return SoftTemplate{}, ErrSoftTemplateName
	}
	prev := current.SoftTemplates
	current.SoftTemplates = append(copySoft(prev), s)
	if err := save(); err != nil {
		current.SoftTemplates = prev
		return SoftTemplate{}, err
	}
	return s, nil
}

// UpdateSoftTemplate replaces name, description and packages of a profile (the id never changes).
func UpdateSoftTemplate(id string, s SoftTemplate) (SoftTemplate, error) {
	if err := ValidSoftTemplate(&s); err != nil {
		return SoftTemplate{}, err
	}
	mu.Lock()
	defer mu.Unlock()
	for i := range current.SoftTemplates {
		if current.SoftTemplates[i].ID != id {
			continue
		}
		if nameTaken(current.SoftTemplates, s.Name, id) {
			return SoftTemplate{}, ErrSoftTemplateName
		}
		prev := current.SoftTemplates
		next := copySoft(prev)
		next[i] = SoftTemplate{ID: id, Name: s.Name, Description: s.Description, Packages: append([]string{}, s.Packages...), Updated: time.Now().Unix()}
		current.SoftTemplates = next
		if err := save(); err != nil {
			current.SoftTemplates = prev
			return SoftTemplate{}, err
		}
		return next[i], nil
	}
	return SoftTemplate{}, ErrSoftTemplateNotFound
}

// DeleteSoftTemplate removes a profile; the snippets already on the nodes are never touched (D184).
func DeleteSoftTemplate(id string) error {
	mu.Lock()
	defer mu.Unlock()
	for i := range current.SoftTemplates {
		if current.SoftTemplates[i].ID != id {
			continue
		}
		prev := current.SoftTemplates
		next := append(copySoft(prev[:i]), copySoft(prev[i+1:])...)
		current.SoftTemplates = next
		if err := save(); err != nil {
			current.SoftTemplates = prev
			return err
		}
		return nil
	}
	return ErrSoftTemplateNotFound
}
