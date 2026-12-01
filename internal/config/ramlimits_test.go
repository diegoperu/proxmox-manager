package config

import "testing"

const gib = int64(1) << 30

func TestRAMReserveDefaultsKeepTheOldBehaviour(t *testing.T) {
	var r *RAMLimits
	if got := r.Reserve("n1", 256*gib, 3); got != 20*gib {
		t.Fatalf("8 + 3*4 GiB expected, got %d", got/gib)
	}
}

func TestRAMReserveModes(t *testing.T) {
	pct := &RAMLimits{Mode: RAMModePercent, Percent: 12.5, MinGB: 2, MaxGB: 8, PerOSDGB: 4, Nodes: map[string]float64{"special": 1}}
	cases := []struct {
		node string
		mem  int64
		osds int
		want int64
	}{
		{"arm", 16 * gib, 0, 2 * gib},       // 12.5% = 2 GiB
		{"tiny", 4 * gib, 0, 2 * gib},       // minimum
		{"mid", 32 * gib, 0, 4 * gib},       // 12.5%
		{"big", 1024 * gib, 0, 8 * gib},     // maximum
		{"big", 1024 * gib, 2, 16 * gib},    // + 2 OSD
		{"special", 1024 * gib, 5, 1 * gib}, // node exception replaces everything
	}
	for _, c := range cases {
		if got := pct.Reserve(c.node, c.mem, c.osds); got != c.want {
			t.Errorf("%s: want %d GiB, got %d", c.node, c.want/gib, got/gib)
		}
	}
}

func TestValidRAMLimits(t *testing.T) {
	bad := []RAMLimits{
		{Mode: "weird"},
		{Mode: RAMModeFixed, HostGB: -1, Percent: 10},
		{Mode: RAMModeFixed, HostGB: 600, Percent: 10},
		{Mode: RAMModePercent, Percent: 0.1},
		{Mode: RAMModePercent, Percent: 60},
		{Mode: RAMModePercent, Percent: 10, MinGB: 8, MaxGB: 2},
		{Mode: RAMModeFixed, HostGB: 8, Percent: 10, PerOSDGB: 100},
		{Mode: RAMModeFixed, HostGB: 8, Percent: 10, Nodes: map[string]float64{"bad name!": 1}},
		{Mode: RAMModeFixed, HostGB: 8, Percent: 10, Nodes: map[string]float64{"n1": 9999}},
	}
	for i, r := range bad {
		r := r
		if err := ValidRAMLimits(&r); err == nil {
			t.Errorf("bad %d accepted", i)
		}
	}
	ok := DefaultRAMLimits()
	if err := ValidRAMLimits(&ok); err != nil {
		t.Fatal(err)
	}
	if err := ValidRAMLimits(nil); err != nil {
		t.Fatal(err)
	}
}
