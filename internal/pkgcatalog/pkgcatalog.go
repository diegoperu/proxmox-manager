// Package pkgcatalog is the closed list of packages a cloud-init profile may install (ROADMAP 29, D171).
// The catalog is data in the repository (catalog.json, signed with the release): a profile stores only package
// ids, and the real distribution package names are looked up here, so nothing typed in the page ever reaches a
// snippet that runs as root in a VM. Only packages from the distribution's own base repositories are listed:
// no external repositories in this version.
package pkgcatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"sync"
)

//go:embed catalog.json
var raw []byte

// Supported operating systems and the package family of each (the ids of tools/pmgr-scripts/os.d).
var Family = map[string]string{
	"debian-12": "apt", "debian-13": "apt", "ubuntu-22.04": "apt", "ubuntu-24.04": "apt", "ubuntu-26.04": "apt",
	"rocky-8": "dnf", "rocky-9": "dnf", "rocky-10": "dnf",
}

type Group struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type Services struct {
	Apt []string `json:"apt,omitempty"`
	Dnf []string `json:"dnf,omitempty"`
}

type Package struct {
	ID          string                         `json:"id"`
	Title       string                         `json:"title"`
	Description string                         `json:"description"`
	Group       string                         `json:"group"`
	Apt         []string                       `json:"apt,omitempty"`
	Dnf         []string                       `json:"dnf,omitempty"`
	Services    *Services                      `json:"services,omitempty"`
	NotOn       []string                       `json:"not_on,omitempty"`
	OS          map[string]map[string][]string `json:"os,omitempty"` // per-release override of a family's names
}

type Preset struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Group       string   `json:"group"`
	Packages    []string `json:"packages"`
}

type Catalog struct {
	Version  int       `json:"version"`
	Groups   []Group   `json:"groups"`
	Packages []Package `json:"packages"`
	Presets  []Preset  `json:"presets"`
}

var (
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+._-]{0,63}$`)
	textPattern = regexp.MustCompile(`^[^\x00-\x1f<>&"']{1,160}$`)
)

// Parse validates a catalog: every id and package name is whitelisted, every reference resolves, every package is
// installable on at least one family.
func Parse(data []byte) (*Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	groups := map[string]bool{}
	for _, g := range c.Groups {
		if !idPattern.MatchString(g.ID) || !textPattern.MatchString(g.Title) || groups[g.ID] {
			return nil, fmt.Errorf("gruppo non valido: %q", g.ID)
		}
		groups[g.ID] = true
	}
	ids := map[string]bool{}
	checkNames := func(id string, names []string) error {
		if len(names) > 16 {
			return fmt.Errorf("pacchetto %s: troppi nomi", id)
		}
		for _, n := range names {
			if !namePattern.MatchString(n) {
				return fmt.Errorf("pacchetto %s: nome non valido %q", id, n)
			}
		}
		return nil
	}
	for _, p := range c.Packages {
		if !idPattern.MatchString(p.ID) || ids[p.ID] || !textPattern.MatchString(p.Title) || !textPattern.MatchString(p.Description) || !groups[p.Group] {
			return nil, fmt.Errorf("pacchetto non valido: %q", p.ID)
		}
		ids[p.ID] = true
		if len(p.Apt)+len(p.Dnf) == 0 {
			return nil, fmt.Errorf("pacchetto %s: nessuna famiglia", p.ID)
		}
		for _, names := range [][]string{p.Apt, p.Dnf} {
			if err := checkNames(p.ID, names); err != nil {
				return nil, err
			}
		}
		if p.Services != nil {
			if err := checkNames(p.ID, append(append([]string{}, p.Services.Apt...), p.Services.Dnf...)); err != nil {
				return nil, err
			}
		}
		for _, o := range p.NotOn {
			if Family[o] == "" {
				return nil, fmt.Errorf("pacchetto %s: sistema sconosciuto %q", p.ID, o)
			}
		}
		for o, fams := range p.OS {
			if Family[o] == "" {
				return nil, fmt.Errorf("pacchetto %s: sistema sconosciuto %q", p.ID, o)
			}
			for f, names := range fams {
				if f != "apt" && f != "dnf" {
					return nil, fmt.Errorf("pacchetto %s: famiglia sconosciuta %q", p.ID, f)
				}
				if err := checkNames(p.ID, names); err != nil {
					return nil, err
				}
			}
		}
	}
	pre := map[string]bool{}
	for _, p := range c.Presets {
		if !idPattern.MatchString(p.ID) || pre[p.ID] || !textPattern.MatchString(p.Title) || !textPattern.MatchString(p.Description) || !groups[p.Group] || len(p.Packages) == 0 {
			return nil, fmt.Errorf("preset non valido: %q", p.ID)
		}
		pre[p.ID] = true
		for _, id := range p.Packages {
			if !ids[id] {
				return nil, fmt.Errorf("preset %s: pacchetto sconosciuto %q", p.ID, id)
			}
		}
	}
	return &c, nil
}

var (
	once    sync.Once
	loaded  *Catalog
	loadErr error
)

// Get returns the embedded catalog (validated once).
func Get() (*Catalog, error) {
	once.Do(func() { loaded, loadErr = Parse(raw) })
	return loaded, loadErr
}

// Available reports the real package names of p on an operating system, or nil if p cannot be installed there.
func (p Package) Available(osID string) []string {
	fam := Family[osID]
	if fam == "" {
		return nil
	}
	for _, o := range p.NotOn {
		if o == osID {
			return nil
		}
	}
	if o, ok := p.OS[osID][fam]; ok {
		return o
	}
	if fam == "apt" {
		return p.Apt
	}
	return p.Dnf
}

func (p Package) services(osID string) []string {
	if p.Services == nil {
		return nil
	}
	if Family[osID] == "apt" {
		return p.Services.Apt
	}
	return p.Services.Dnf
}

// Resolution is what a selection installs on one operating system.
type Resolution struct {
	Packages []string // distribution package names, sorted and without duplicates
	Services []string // services to enable at the end, sorted
	Skipped  []string // selected ids that cannot be installed on this system
}

// Resolve turns a list of package ids into names for an operating system. An unknown id or system is an error:
// the page only offers ids of the catalog, so anything else is a tampered request.
func (c *Catalog) Resolve(ids []string, osID string) (Resolution, error) {
	if Family[osID] == "" {
		return Resolution{}, fmt.Errorf("sistema operativo non supportato: %q", osID)
	}
	byID := map[string]Package{}
	for _, p := range c.Packages {
		byID[p.ID] = p
	}
	pkgs, svcs, seenID := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var res Resolution
	for _, id := range ids {
		p, ok := byID[id]
		if !ok {
			return Resolution{}, fmt.Errorf("pacchetto sconosciuto: %q", id)
		}
		if seenID[id] {
			continue
		}
		seenID[id] = true
		names := p.Available(osID)
		if len(names) == 0 {
			res.Skipped = append(res.Skipped, id)
			continue
		}
		for _, n := range names {
			pkgs[n] = true
		}
		for _, s := range p.services(osID) {
			svcs[s] = true
		}
	}
	for n := range pkgs {
		res.Packages = append(res.Packages, n)
	}
	for s := range svcs {
		res.Services = append(res.Services, s)
	}
	sort.Strings(res.Packages)
	sort.Strings(res.Services)
	sort.Strings(res.Skipped)
	return res, nil
}
