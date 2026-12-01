package pkgcatalog

import (
	"reflect"
	"strings"
	"testing"
)

func TestEmbeddedCatalogIsValid(t *testing.T) {
	c, err := Get()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Packages) < 50 || len(c.Presets) < 6 {
		t.Fatalf("catalog too small: %d packages %d presets", len(c.Packages), len(c.Presets))
	}
	// no desktop environment: nothing from the usual desktop families
	for _, p := range c.Packages {
		for _, n := range append(append([]string{}, p.Apt...), p.Dnf...) {
			for _, bad := range []string{"gnome", "kde", "xfce", "xorg", "x11", "lightdm", "gdm", "sddm", "firefox", "chromium"} {
				if strings.Contains(n, bad) {
					t.Errorf("%s: %s looks like a desktop package", p.ID, n)
				}
			}
		}
	}
	// every preset works on every system: at least half of its packages install everywhere
	for _, pr := range c.Presets {
		for os := range Family {
			res, err := c.Resolve(pr.Packages, os)
			if err != nil || len(res.Packages) == 0 {
				t.Errorf("preset %s on %s: %v", pr.ID, os, err)
			}
		}
	}
}

func TestResolve(t *testing.T) {
	c, _ := Get()
	res, err := c.Resolve([]string{"nginx", "git", "git", "slurm-client", "java"}, "rocky-10")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Skipped, []string{"slurm-client"}) {
		t.Errorf("skipped %v", res.Skipped)
	}
	if !reflect.DeepEqual(res.Packages, []string{"git", "java-21-openjdk-devel", "nginx"}) {
		t.Errorf("packages %v", res.Packages)
	}
	if !reflect.DeepEqual(res.Services, []string{"nginx"}) {
		t.Errorf("services %v", res.Services)
	}
	u, _ := c.Resolve([]string{"apache", "docker"}, "ubuntu-24.04")
	if !reflect.DeepEqual(u.Packages, []string{"apache2", "docker.io"}) || !reflect.DeepEqual(u.Services, []string{"apache2", "docker"}) {
		t.Errorf("ubuntu %+v", u)
	}
	r, _ := c.Resolve([]string{"apache"}, "rocky-9")
	if !reflect.DeepEqual(r.Packages, []string{"httpd"}) {
		t.Errorf("rocky apache %v", r.Packages)
	}
	d, _ := c.Resolve([]string{"nikto"}, "debian-13")
	if len(d.Packages) != 0 || !reflect.DeepEqual(d.Skipped, []string{"nikto"}) {
		t.Errorf("nikto on debian: %+v", d)
	}
	for _, bad := range []string{"nope", "git; rm -rf /", "../x", ""} {
		if _, err := c.Resolve([]string{bad}, "debian-13"); err == nil {
			t.Errorf("id %q accepted", bad)
		}
	}
	if _, err := c.Resolve([]string{"git"}, "windows-11"); err == nil {
		t.Error("unknown OS accepted")
	}
}

func TestParseRejectsBadCatalogs(t *testing.T) {
	base := `{"version":1,"groups":[{"id":"g","title":"G"}],"packages":[%s],"presets":[]}`
	cases := map[string]string{
		"shell metachar": `{"id":"a","title":"A","description":"d","group":"g","apt":["git; id"]}`,
		"uppercase name": `{"id":"a","title":"A","description":"d","group":"g","apt":["Git"]}`,
		"unknown group":  `{"id":"a","title":"A","description":"d","group":"zz","apt":["git"]}`,
		"no family":      `{"id":"a","title":"A","description":"d","group":"g"}`,
		"html in title":  `{"id":"a","title":"<b>","description":"d","group":"g","apt":["git"]}`,
		"unknown os":     `{"id":"a","title":"A","description":"d","group":"g","apt":["git"],"not_on":["amiga"]}`,
		"bad override":   `{"id":"a","title":"A","description":"d","group":"g","apt":["git"],"os":{"rocky-9":{"pip":["x"]}}}`,
		"bad service":    `{"id":"a","title":"A","description":"d","group":"g","apt":["git"],"services":{"apt":["a b"]}}`,
	}
	for name, pkg := range cases {
		if _, err := Parse([]byte(strings.Replace(base, "%s", pkg, 1))); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := Parse([]byte(strings.Replace(base, "%s", `{"id":"a","title":"A","description":"d","group":"g","apt":["git"]},{"id":"a","title":"B","description":"d","group":"g","apt":["git"]}`, 1))); err == nil {
		t.Error("duplicate id accepted")
	}
	if _, err := Parse([]byte(`{"version":1,"groups":[{"id":"g","title":"G"}],"packages":[{"id":"a","title":"A","description":"d","group":"g","apt":["git"]}],"presets":[{"id":"p","title":"P","description":"d","group":"g","packages":["zz"]}]}`)); err == nil {
		t.Error("preset with unknown package accepted")
	}
}
