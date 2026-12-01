package snippetsync

// Profile snippets (ROADMAP 29): the standard snippet of an operating system plus a block that installs the
// packages of a profile. Everything in the block comes from the closed package catalog (names validated by
// pkgcatalog), so no text typed in a page ever reaches a snippet that runs as root in a VM.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"proxmox-manager/internal/pkgcatalog"
)

const rebootLine = "    - reboot"

// OSSnippets maps an operating system id (ubuntu-24.04) to the name of its base snippet (vendor_ubuntu_24.04.yaml),
// read from the embedded os.d files.
func OSSnippets(src fs.FS) (map[string]string, error) {
	entries, err := fs.ReadDir(src, "os.d")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".conf") {
			continue
		}
		id := strings.TrimSuffix(name, ".conf")
		if pkgcatalog.Family[id] == "" {
			continue
		}
		data, err := fs.ReadFile(src, "os.d/"+name)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "SNIPPET="); ok {
				out[id] = strings.TrimSpace(v)
			}
		}
	}
	return out, nil
}

// OSOfSnippet is the reverse of OSSnippets for a snippet file name ("" when it is not a base snippet).
func OSOfSnippet(m map[string]string, file string) string {
	for id, f := range m {
		if f == file {
			return id
		}
	}
	return ""
}

// ProfileSnippetName derives the file name of a profile snippet: vendor_ubuntu_24.04.yaml + p1a2b3c4d ->
// vendor_ubuntu_24.04_p1a2b3c4d.yaml. key is "p<8 hex>" for a saved profile or "x<12 hex>" for a one-off selection.
func ProfileSnippetName(base, key string) (string, error) {
	if !snippetName.MatchString(base) || !strings.HasSuffix(base, ".yaml") {
		return "", errors.New("snippet di base non valido")
	}
	if len(key) < 5 || len(key) > 13 || (key[0] != 'p' && key[0] != 'x') || strings.Trim(key[1:], "0123456789abcdef") != "" {
		return "", errors.New("chiave del profilo non valida")
	}
	return strings.TrimSuffix(base, ".yaml") + "_" + key + ".yaml", nil
}

// SelectionKey is the stable key of a one-off selection: the hash of its sorted ids.
func SelectionKey(ids []string) string {
	c := append([]string(nil), ids...)
	sort.Strings(c)
	sum := sha256.Sum256([]byte(strings.Join(c, ",")))
	return "x" + hex.EncodeToString(sum[:])[:12]
}

// profileBlock is the text inserted before the final reboot. ASCII only, one runcmd item per step.
func profileBlock(res pkgcatalog.Resolution, osID, key string) (string, error) {
	fam := pkgcatalog.Family[osID]
	if fam == "" {
		return "", errors.New("sistema non supportato")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "    # pmgr:profile-begin %s\n", key)
	if len(res.Packages) > 0 {
		b.WriteString("    - |\n")
		if fam == "apt" {
			b.WriteString("      export DEBIAN_FRONTEND=noninteractive\n")
			b.WriteString("      apt-get update -qq || true\n")
			fmt.Fprintf(&b, "      for p in %s; do apt-get install -y \"$p\" || echo \"pmgr-profilo: $p non installato\"; done\n", strings.Join(res.Packages, " "))
		} else {
			fmt.Fprintf(&b, "      for p in %s; do dnf install -y \"$p\" || echo \"pmgr-profilo: $p non installato\"; done\n", strings.Join(res.Packages, " "))
		}
	}
	for _, s := range res.Services {
		fmt.Fprintf(&b, "    - systemctl enable --now %s || true\n", s)
	}
	b.WriteString("    # pmgr:profile-end\n")
	for _, c := range []byte(b.String()) {
		if c != '\n' && (c < 0x20 || c > 0x7e) {
			return "", errors.New("il blocco del profilo contiene caratteri non ASCII")
		}
	}
	return b.String(), nil
}

// ProfileFile builds the snippet of one profile on one operating system from the rendered base snippet.
func ProfileFile(base File, c *pkgcatalog.Catalog, ids []string, osID, key string) (File, pkgcatalog.Resolution, error) {
	res, err := c.Resolve(ids, osID)
	if err != nil {
		return File{}, res, err
	}
	name, err := ProfileSnippetName(base.Path, key)
	if err != nil {
		return File{}, res, err
	}
	block, err := profileBlock(res, osID, key)
	if err != nil {
		return File{}, res, err
	}
	text := string(base.data)
	trim := strings.TrimRight(text, "\n")
	i := strings.LastIndex(trim, "\n"+rebootLine)
	if i < 0 || trim[i+1:] != rebootLine {
		return File{}, res, errors.New("lo snippet di base non finisce con il reboot: non so dove inserire i pacchetti")
	}
	out := trim[:i+1] + block + rebootLine + "\n"
	if len(out) > maxFileSize {
		return File{}, res, errors.New("snippet troppo grande")
	}
	return newFile("snippets", name, []byte(out), false), res, nil
}

// ProfileSpec is one profile to generate files for.
type ProfileSpec struct {
	Key      string
	Packages []string
}

// With returns a copy of the bundle with extra files added (the cached bundle is shared, never modified).
func (b *Bundle) With(extra []File) *Bundle {
	files := append(append([]File{}, b.Files...), extra...)
	sort.Slice(files, func(i, j int) bool { return files[i].Key() < files[j].Key() })
	return &Bundle{Profile: b.Profile, Files: files, Digest: digest(files)}
}

// Find returns a file of the bundle by its key.
func (b *Bundle) Find(key string) (File, bool) {
	for _, f := range b.Files {
		if f.Key() == key {
			return f, true
		}
	}
	return File{}, false
}

// Content is the data of a file built by this package.
func (f File) Content() []byte { return f.data }

// ProfileFiles generates the snippets of the given profiles for the given operating systems.
func ProfileFiles(b *Bundle, c *pkgcatalog.Catalog, osSnips map[string]string, osIDs []string, profiles []ProfileSpec) ([]File, error) {
	var out []File
	for _, osID := range osIDs {
		baseName, ok := osSnips[osID]
		if !ok {
			continue
		}
		base, ok := b.Find("snippets/" + baseName)
		if !ok {
			continue
		}
		for _, p := range profiles {
			f, _, err := ProfileFile(base, c, p.Packages, osID, p.Key)
			if err != nil {
				return nil, err
			}
			out = append(out, f)
		}
	}
	return out, nil
}
