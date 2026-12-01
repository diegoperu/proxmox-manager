package handlers

// Profile snippets in the synchronisation plan (ROADMAP 29, D186): for every saved profile and every operating
// system release the cluster has a template for, the expected content of the nodes includes the profile snippet,
// so the existing plan, TOTP step-up, verification and cleanup report cover them like any other snippet.

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"proxmox-manager/internal/config"
	"proxmox-manager/internal/pkgcatalog"
	"proxmox-manager/internal/snippetsync"
)

type templateAPI interface {
	GetClusterResources(resType string) (json.RawMessage, error)
	GetVMConfig(node string, vmid int) (json.RawMessage, error)
}

// osSnippetsOf reads the operating system -> base snippet map from the os.d files inside a bundle.
func osSnippetsOf(b *snippetsync.Bundle) map[string]string {
	out := map[string]string{}
	for _, f := range b.Files {
		if f.Dir != "pmgr-scripts" || !strings.HasPrefix(f.Path, "os.d/") || !strings.HasSuffix(f.Path, ".conf") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(f.Path, "os.d/"), ".conf")
		if pkgcatalog.Family[id] == "" {
			continue
		}
		for _, line := range strings.Split(string(f.Content()), "\n") {
			if v, ok := strings.CutPrefix(line, "SNIPPET="); ok {
				out[id] = strings.TrimSpace(v)
			}
		}
	}
	return out
}

var cicustomVendor = regexp.MustCompile(`(?:^|,)vendor=[A-Za-z0-9_.-]+:snippets/([A-Za-z0-9_.-]+\.yaml)(?:,|$)`)

// vendorSnippetOf returns the base snippet file named by a cicustom value ("" if none).
func vendorSnippetOf(cicustom string) string {
	m := cicustomVendor.FindStringSubmatch(cicustom)
	if m == nil {
		return ""
	}
	return m[1]
}

// templateReleases returns the operating system ids of the cluster's templates (from their cicustom vendor snippet).
func templateReleases(c templateAPI, osSnips map[string]string) (map[string]bool, error) {
	raw, err := c.GetClusterResources("vm")
	if err != nil {
		return nil, err
	}
	var list []map[string]interface{}
	if json.Unmarshal(raw, &list) != nil {
		return nil, errors.New("risorse del cluster non valide")
	}
	out := map[string]bool{}
	for _, r := range list {
		if resStr(r, "type") != "qemu" || !isTemplateRes(r) {
			continue
		}
		node, id := resStr(r, "node"), int(intField(r, "vmid"))
		if !nodeNamePattern.MatchString(node) || id <= 0 {
			continue
		}
		cfgRaw, err := c.GetVMConfig(node, id)
		if err != nil {
			continue
		}
		var cfg map[string]interface{}
		if json.Unmarshal(cfgRaw, &cfg) != nil {
			continue
		}
		s, _ := cfg["cicustom"].(string)
		if os := snippetsync.OSOfSnippet(osSnips, vendorSnippetOf(s)); os != "" {
			out[os] = true
		}
	}
	return out, nil
}

// withProfileSnippets adds the snippets of the saved profiles to the bundle. A cluster whose templates cannot be
// read gets none (the plan then simply has no profile files, it never guesses).
func withProfileSnippets(c interface{}, b *snippetsync.Bundle) (*snippetsync.Bundle, error) {
	profiles := config.SoftTemplates()
	ta, ok := c.(templateAPI)
	if len(profiles) == 0 || !ok {
		return b, nil
	}
	cat, err := pkgcatalog.Get()
	if err != nil {
		return nil, err
	}
	osSnips := osSnippetsOf(b)
	rel, err := templateReleases(ta, osSnips)
	if err != nil || len(rel) == 0 {
		return b, nil
	}
	var ids []string
	for id := range rel {
		ids = append(ids, id)
	}
	specs := make([]snippetsync.ProfileSpec, 0, len(profiles))
	for _, p := range profiles {
		specs = append(specs, snippetsync.ProfileSpec{Key: p.ID, Packages: p.Packages})
	}
	files, err := snippetsync.ProfileFiles(b, cat, osSnips, ids, specs)
	if err != nil {
		return nil, err
	}
	return b.With(files), nil
}
