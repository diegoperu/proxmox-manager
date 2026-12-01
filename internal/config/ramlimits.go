package config

import (
	"errors"
	"fmt"
	"math"
	"regexp"
)

// RAM limits per cluster (ROADMAP 32, D178-D181): how much RAM of every node is kept for the host and Ceph, so
// the rest is what guests may be assigned. One rule, used by the new-VM advice, the check before a start and the
// balance. nil means the built-in values (fixed, 8 GiB + 4 GiB per OSD), identical to the behaviour before.

const (
	RAMModeFixed   = "fixed"
	RAMModePercent = "percent"

	defaultHostGB  = 8.0
	defaultPerOSD  = 4.0
	ramGiB         = int64(1) << 30
	ramMaxGB       = 512.0
	ramMaxPerOSDGB = 64.0
	ramMaxNodes    = 64
)

// RAMLimits is stored in a cluster's network settings (JSON key "ram").
type RAMLimits struct {
	// Mode: "fixed" (HostGB) or "percent" (Percent of the node RAM, kept between MinGB and MaxGB).
	Mode     string  `json:"mode"`
	HostGB   float64 `json:"host_gb"`
	Percent  float64 `json:"percent"`
	MinGB    float64 `json:"min_gb"`
	MaxGB    float64 `json:"max_gb"`
	PerOSDGB float64 `json:"per_osd_gb"`
	// Nodes: total reserve in GB for a node, replacing the rule above (heterogeneous clusters).
	Nodes map[string]float64 `json:"nodes"`
}

// DefaultRAMLimits are the values used when nothing is configured.
func DefaultRAMLimits() RAMLimits {
	return RAMLimits{Mode: RAMModeFixed, HostGB: defaultHostGB, Percent: 12.5, MinGB: 2, MaxGB: 8, PerOSDGB: defaultPerOSD, Nodes: map[string]float64{}}
}

// Reserve is the RAM kept for the host (and the OSDs) on a node with mem bytes and osds Ceph OSDs, in bytes.
// A nil receiver uses the defaults. The result is never negative.
func (r *RAMLimits) Reserve(node string, mem int64, osds int) int64 {
	d := DefaultRAMLimits()
	if r == nil {
		r = &d
	}
	if gb, ok := r.Nodes[node]; ok {
		return gbBytes(gb)
	}
	var host float64
	if r.Mode == RAMModePercent {
		host = float64(mem) / float64(ramGiB) * r.Percent / 100
		host = math.Max(host, r.MinGB)
		if r.MaxGB > 0 {
			host = math.Min(host, r.MaxGB)
		}
	} else {
		host = r.HostGB
	}
	if osds < 0 {
		osds = 0
	}
	return gbBytes(host + r.PerOSDGB*float64(osds))
}

func gbBytes(gb float64) int64 {
	if gb < 0 || math.IsNaN(gb) {
		return 0
	}
	return int64(math.Round(gb * float64(ramGiB)))
}

var ramNodePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,61}[A-Za-z0-9])?$`)

func okGB(v, hi float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= hi }

// ValidRAMLimits validates and normalizes the limits (nil stays nil).
func ValidRAMLimits(r *RAMLimits) error {
	if r == nil {
		return nil
	}
	if r.Mode == "" {
		r.Mode = RAMModeFixed
	}
	if r.Mode != RAMModeFixed && r.Mode != RAMModePercent {
		return errors.New("limiti RAM: modalita' non valida (fixed o percent)")
	}
	if !okGB(r.HostGB, ramMaxGB) {
		return errors.New("limiti RAM: riserva fissa fuori dai limiti (0-512 GB)")
	}
	if math.IsNaN(r.Percent) || r.Percent < 0.5 || r.Percent > 50 {
		return errors.New("limiti RAM: percentuale fuori dai limiti (0,5-50%)")
	}
	if !okGB(r.MinGB, ramMaxGB) || !okGB(r.MaxGB, ramMaxGB) {
		return errors.New("limiti RAM: minimo e massimo fuori dai limiti (0-512 GB)")
	}
	if r.Mode == RAMModePercent && r.MaxGB < r.MinGB {
		return errors.New("limiti RAM: il massimo e' sotto il minimo")
	}
	if !okGB(r.PerOSDGB, ramMaxPerOSDGB) {
		return errors.New("limiti RAM: riserva per OSD fuori dai limiti (0-64 GB)")
	}
	if len(r.Nodes) > ramMaxNodes {
		return fmt.Errorf("limiti RAM: al massimo %d eccezioni per nodo", ramMaxNodes)
	}
	for n, v := range r.Nodes {
		if !ramNodePattern.MatchString(n) {
			return errors.New("limiti RAM: nome di nodo non valido")
		}
		if !okGB(v, ramMaxGB) {
			return fmt.Errorf("limiti RAM: riserva del nodo %s fuori dai limiti (0-512 GB)", n)
		}
	}
	if r.Nodes == nil {
		r.Nodes = map[string]float64{}
	}
	return nil
}

func copyRAM(r *RAMLimits) *RAMLimits {
	if r == nil {
		return nil
	}
	c := *r
	c.Nodes = make(map[string]float64, len(r.Nodes))
	for k, v := range r.Nodes {
		c.Nodes[k] = v
	}
	return &c
}
