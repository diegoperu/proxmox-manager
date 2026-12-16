package ipmi

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const secret = "S3greto-di-prova!"

func target(ip string) Target {
	return Target{Address: netip.MustParseAddr(ip), User: "pmgr", Password: secret}
}

func reply(stdout, stderr string, exit int) Runner {
	return func(context.Context, []string, []string) (Result, error) {
		return Result{Stdout: []byte(stdout), Stderr: []byte(stderr), Exit: exit}, nil
	}
}

const statusOn = "System Power         : on\nMain Power Fault     : false\nPower Restore Policy : always-off\nChassis Intrusion    : inactive\nDrive Fault          : true\nCooling/Fan Fault    : false\n"

// ── commands ────────────────────────────────────────────────────────────────

func TestExactArgumentsAndEnvironment(t *testing.T) {
	var args, env []string
	c := NewToolWithRunner(func(_ context.Context, a, e []string) (Result, error) {
		args, env = a, e
		return Result{Stdout: []byte(statusOn + "Chassis Power Control: Up/On\nChassis Power Control: Down/Off\nProduct Serial : ABC123\n")}, nil
	})
	ctx, tg := context.Background(), target("192.0.2.10")
	base := "-I lanplus -C 17 -L OPERATOR -N 2 -R 2 -H 192.0.2.10 -U pmgr -E "
	for _, tc := range []struct {
		call func() error
		want string
	}{
		{func() error { _, err := c.Power(ctx, tg); return err }, "chassis status"},
		{func() error { _, err := c.Identity(ctx, tg); return err }, "fru print 0"},
		{func() error { _, err := c.Sensors(ctx, tg); return err }, "sdr elist"},
		{func() error { _, err := c.Events(ctx, tg); return err }, "sel elist last 20"},
		{func() error { return c.PowerOn(ctx, tg) }, "chassis power on"},
		{func() error { return c.PowerOff(ctx, tg) }, "chassis power off"},
	} {
		if err := tc.call(); err != nil {
			t.Fatalf("%s: %v", tc.want, err)
		}
		if got := strings.Join(args, " "); got != base+tc.want {
			t.Fatalf("args %q", got)
		}
		if strings.Contains(strings.Join(args, " "), secret) {
			t.Fatal("password in the arguments")
		}
		want := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "TZ=UTC", "IPMI_PASSWORD=" + secret}
		if !slices.Equal(env, want) {
			t.Fatal("unexpected environment")
		}
	}
}

func TestInvalidTargetNeverRuns(t *testing.T) {
	c := NewToolWithRunner(func(context.Context, []string, []string) (Result, error) {
		t.Error("the program was started")
		return Result{}, nil
	})
	good := target("192.0.2.10")
	for name, tc := range map[string]struct {
		edit func(*Target)
		want error
	}{
		"no address":    {func(x *Target) { x.Address = netip.Addr{} }, ErrBadAddress},
		"loopback":      {func(x *Target) { x.Address = netip.MustParseAddr("127.0.0.1") }, ErrBadAddress},
		"mapped":        {func(x *Target) { x.Address = netip.MustParseAddr("::ffff:127.0.0.1") }, ErrBadAddress},
		"user option":   {func(x *Target) { x.User = "-f" }, ErrBadUser},
		"user space":    {func(x *Target) { x.User = "a b" }, ErrBadUser},
		"user newline":  {func(x *Target) { x.User = "a\n" }, ErrBadUser},
		"long user":     {func(x *Target) { x.User = strings.Repeat("a", 17) }, ErrBadUser},
		"no password":   {func(x *Target) { x.Password = "" }, ErrBadPassword},
		"long password": {func(x *Target) { x.Password = strings.Repeat("a", 21) }, ErrBadPassword},
		"NUL password":  {func(x *Target) { x.Password = "a\x00b" }, ErrBadPassword},
		"accented":      {func(x *Target) { x.Password = "perché" }, ErrBadPassword},
	} {
		tg := good
		tc.edit(&tg)
		if err := c.PowerOff(context.Background(), tg); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPasswordNeverPrinted(t *testing.T) {
	tg := target("192.0.2.10")
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if strings.Contains(fmt.Sprintf(f, tg), secret) || strings.Contains(fmt.Sprintf(f, &tg), secret) {
			t.Errorf("%s prints the password", f)
		}
	}
	// An error of the runner may quote the environment: it must not reach the caller.
	c := NewToolWithRunner(func(context.Context, []string, []string) (Result, error) {
		return Result{}, errors.New("exec failed IPMI_PASSWORD=" + secret)
	})
	if _, err := c.Power(context.Background(), tg); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %v", err)
	}
}

// ── results ─────────────────────────────────────────────────────────────────

func TestReadErrors(t *testing.T) {
	for _, tc := range []struct {
		out, stderr string
		exit        int
		want        error
	}{
		{"", "Error: Unable to establish IPMI v2 / RMCP+ session\n", 1, ErrConnect},
		{"", "Set Session Privilege Level to OPERATOR failed: Unknown (0x81)\nError: Unable to establish IPMI v2 / RMCP+ session\n", 1, ErrPrivilege},
		{"", "boh " + secret, 1, ErrOutput},
		{"", "", 0, ErrOutput},
		{"System Power : maybe\n", "", 0, ErrOutput},
	} {
		_, err := NewToolWithRunner(reply(tc.out, tc.stderr, tc.exit)).Power(context.Background(), target("192.0.2.10"))
		if !errors.Is(err, tc.want) {
			t.Errorf("%q: %v", tc.stderr, err)
		}
	}
}

func TestPowerCommandOutcome(t *testing.T) {
	fail := func(err error) Runner {
		return func(context.Context, []string, []string) (Result, error) { return Result{}, err }
	}
	for name, tc := range map[string]struct {
		run  Runner
		want error
	}{
		"done":             {reply("Chassis Power Control: Down/Off\n", "", 0), nil},
		"wrong answer":     {reply("Chassis Power Control: Up/On\n", "", 0), ErrUnknownOutcome},
		"silent success":   {reply("", "", 0), ErrUnknownOutcome},
		"no session":       {reply("", "Error: Unable to establish IPMI v2 / RMCP+ session\n", 1), ErrConnect},
		"refused":          {reply("", "Set Chassis Power Control to Down/Off failed: Insufficient privilege level\n", 1), ErrRefused},
		"lost session":     {reply("", "Unable to set Chassis Power Control to Down/Off\n", 1), ErrUnknownOutcome},
		"deadline":         {fail(context.DeadlineExceeded), ErrUnknownOutcome},
		"start error":      {fail(errors.New("boom")), ErrUnknownOutcome},
		"tool not present": {fail(ErrNotInstalled), ErrNotInstalled},
	} {
		n := 0
		c := NewToolWithRunner(func(ctx context.Context, a, e []string) (Result, error) { n++; return tc.run(ctx, a, e) })
		if err := c.PowerOff(context.Background(), target("192.0.2.10")); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if n != 1 {
			t.Errorf("%s: sent %d times", name, n)
		}
	}
}

// ── concurrency ─────────────────────────────────────────────────────────────

func TestOneCommandPerBMCAndGlobalLimit(t *testing.T) {
	var all, peak atomic.Int32
	var mu sync.Mutex
	per := map[string]int{}
	c := NewToolWithRunner(func(_ context.Context, a, _ []string) (Result, error) {
		host := a[slices.Index(a, "-H")+1]
		mu.Lock()
		per[host]++
		if per[host] > 1 {
			t.Error("two sessions on the same BMC")
		}
		mu.Unlock()
		n := all.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(3 * time.Millisecond)
		all.Add(-1)
		mu.Lock()
		per[host]--
		mu.Unlock()
		return Result{Stdout: []byte(statusOn)}, nil
	})
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			if _, err := c.Power(context.Background(), target(fmt.Sprintf("192.0.2.%d", 1+i%10))); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if p := peak.Load(); p > maxParallel || p < 2 {
		t.Fatalf("peak %d", p)
	}
}

func TestCancelledWhileWaitingIsNotSent(t *testing.T) {
	release, entered := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	c := NewToolWithRunner(func(context.Context, []string, []string) (Result, error) {
		if calls.Add(1) == 1 {
			close(entered)
		}
		<-release
		return Result{Stdout: []byte(statusOn)}, nil
	})
	done := make(chan struct{})
	go func() { defer close(done); c.Power(context.Background(), target("192.0.2.10")) }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	// Not sent at all: a plain timeout, not an unknown outcome.
	if err := c.PowerOff(ctx, target("192.0.2.10")); !errors.Is(err, ErrTimeout) {
		t.Errorf("got %v", err)
	}
	close(release)
	<-done
	if calls.Load() != 1 {
		t.Fatal("the cancelled command was sent")
	}
}

// ── real process ────────────────────────────────────────────────────────────

func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExecProgram(t *testing.T) {
	t.Setenv("PMGR_LEAK", "x")
	ctx := context.Background()
	res, err := execProgram(ctx, script(t, `printf '%s|' "$@"; echo "leak=$PMGR_LEAK pw=$IPMI_PASSWORD"; echo err >&2; exit 3`),
		[]string{"a b", "$(id)"}, []string{"PATH=/usr/bin:/bin", "IPMI_PASSWORD=x y"})
	if err != nil || res.Exit != 3 || string(res.Stdout) != "a b|$(id)|leak= pw=x y\n" || string(res.Stderr) != "err\n" {
		t.Fatalf("%v %d %q %q", err, res.Exit, res.Stdout, res.Stderr)
	}
	res, err = execProgram(ctx, script(t, `head -c 1000000 /dev/zero`), nil, []string{"PATH=/usr/bin:/bin"})
	if err != nil || len(res.Stdout) != maxOutput {
		t.Fatalf("cap: %v %d", err, len(res.Stdout))
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err = execProgram(short, script(t, `sleep 30`), nil, []string{"PATH=/usr/bin:/bin"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the program outlived its deadline")
	}
}

// ── parsers (formats captured from iDRAC 8) ─────────────────────────────────

func TestParseStatus(t *testing.T) {
	s, err := parseStatus([]byte(statusOn))
	if err != nil || !s.On || s.RestorePolicy != "always-off" || !s.DriveFault || s.MainPowerFault || s.ChassisIntruded {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseStatus([]byte("System Power         : off\nPower Restore Policy : <b>\n"))
	if err != nil || s.On || s.RestorePolicy != "" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestParseFRUAndSerial(t *testing.T) {
	id, err := parseFRU([]byte(" Board Serial          : CNXXXX\n Product Manufacturer  : DELL\n Product Name          : PowerEdge R630\n Product Serial        : abc12d3\n"))
	if err != nil || id != (Identity{"DELL", "PowerEdge R630", "ABC12D3"}) {
		t.Fatalf("%+v %v", id, err)
	}
	if _, err := parseFRU([]byte("niente\n")); !errors.Is(err, ErrOutput) {
		t.Fatal(err)
	}
	if NormalizeSerial(" abc12d3\n") != "ABC12D3" {
		t.Fatal("pasted serial")
	}
	for _, bad := range []string{"", "ab", "0000000", "To be filled by O.E.M.", "Default string", "0123456789", "None", "a b c", "x;reboot", strings.Repeat("a", 65)} {
		if got := NormalizeSerial(bad); got != "" {
			t.Errorf("%q accepted as %q", bad, got)
		}
	}
}

func TestParseSensors(t *testing.T) {
	out := `SEL              | 72h | ns  |  7.1 | No Reading
Fan1A            | 30h | ok  |  7.1 | 2880 RPM
Fan2A            | 32h | ns  |  7.1 | No Reading
Inlet Temp       | 04h | nc  |  7.1 | 42 degrees C
Pwr Consumption  | 77h | ok  |  7.1 | 126 Watts
PS Redundancy    | 74h | ok  |  7.1 | Fully Redundant
Status           | 62h | ok  | 10.1 | Presence detected
Status           | 63h | cr  | 10.2 | Presence detected, Power Supply AC lost
VCORE PG         | 23h | ok  |  3.1 | State Deasserted
Intrusion        | 73h | cr  |  7.1 | General Chassis intrusion
bad line
X                | 01h | zz  |  7.1 | 1 RPM
Hot              | 01h | ok  |  7.1 | 99999999999 degrees C
`
	got := map[string]Sensor{}
	for _, s := range parseSensors([]byte(out)) {
		got[s.Name] = s
	}
	if len(got) != 8 {
		t.Fatalf("%d sensors: %+v", len(got), got)
	}
	if s := got["Fan1A"]; s.Kind != "fan" || s.Value == nil || *s.Value != 2880 {
		t.Errorf("%+v", s)
	}
	if s := got["Fan2A"]; s.Kind != "fan" || s.Value != nil || s.Status != "none" {
		t.Errorf("a missing reading must not be a number: %+v", s)
	}
	if s := got["Inlet Temp"]; s.Status != "warning" || s.Kind != "temperature" {
		t.Errorf("%+v", s)
	}
	if s := got["Status 2"]; s.Kind != "supply" || s.Status != "critical" || !strings.Contains(s.Text, "AC lost") {
		t.Errorf("%+v", s)
	}
	if s := got["Intrusion"]; s.Kind != "other" || s.Status != "critical" {
		t.Errorf("%+v", s)
	}
	if n := len(parseSensors([]byte(strings.Repeat("Fan | 30h | ok | 7.1 | 10 RPM\n", 1000)))); n != maxSensors {
		t.Errorf("limit: %d", n)
	}
}

func TestParseEvents(t *testing.T) {
	out := `   1 | 12/29/25 | 11:57:33 UTC | Temperature Inlet Temp | Upper Non-critical going high | Asserted | Reading 42 > Threshold 42 degrees C
   2 | Pre-Init  |0000000012| Physical Security Intrusion | General Chassis intrusion () | Deasserted
   3 | 99/99/99 | 11:57:33 UTC | x | y | Asserted
rumore
`
	ev := parseEvents([]byte(out))
	if len(ev) != 2 {
		t.Fatalf("%+v", ev)
	}
	if ev[0].Time != nil || ev[0].Asserted || ev[0].Sensor != "Physical Security Intrusion" {
		t.Errorf("%+v", ev[0])
	}
	if ev[1].Time == nil || ev[1].Time.Format(time.RFC3339) != "2025-12-29T11:57:33Z" || !ev[1].Asserted || !strings.Contains(ev[1].Event, "Reading 42") {
		t.Errorf("%+v", ev[1])
	}
	if parseEvents(nil) == nil || parseSensors(nil) == nil {
		t.Error("lists must never be null")
	}
}

func FuzzParsers(f *testing.F) {
	f.Add([]byte("Fan | 30h | ok | 10.1 | 10 RPM\n1 | 12/29/25 | 11:57:33 UTC | a | b | Asserted | c\nSystem Power : on"))
	f.Add([]byte("|||||\x1b[31m\xff:"))
	f.Fuzz(func(t *testing.T, b []byte) {
		parseStatus(b)
		parseFRU(b)
		for _, s := range parseSensors(b) {
			if strings.ContainsFunc(s.Name+s.Text, func(r rune) bool { return r < 0x20 || r > 0x7e }) {
				t.Fatal("unclean text")
			}
		}
		if len(parseEvents(b)) > maxEvents {
			t.Fatal("too many events")
		}
	})
}

// ── addresses ───────────────────────────────────────────────────────────────

type resolver map[string][]string

func (r resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	var l []netip.Addr
	for _, s := range r[host] {
		l = append(l, netip.MustParseAddr(s))
	}
	if l == nil {
		return nil, errors.New("no such host")
	}
	return l, nil
}

func TestAddresses(t *testing.T) {
	for _, ok := range []string{"192.0.2.1", "10.1.2.3", "2001:db8::1", "bmc-1.example.test", "bmc1", "3com.example"} {
		if !ValidAddress(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "127.0.0.1", "127.1", "2130706433", "0x7f000001", "0.0.0.0", "0.1.2.3", "169.254.169.254", "255.255.255.255",
		"224.0.0.1", "::1", "::", "fe80::1", "fe80::1%eth0", "::ffff:127.0.0.1", "ff02::1", "-H", "a b", "a;b", "http://x", "x:623", "a..b", "host.", "192.0.2.1\n"} {
		if ValidAddress(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
	r := resolver{"good": {"192.0.2.7"}, "local": {"127.0.0.1"}, "mixed": {"192.0.2.7", "169.254.169.254"}}
	ctx := context.Background()
	if a, err := ResolveAddress(ctx, r, "good"); err != nil || a.String() != "192.0.2.7" {
		t.Error(a, err)
	}
	for _, h := range []string{"local", "mixed"} {
		if _, err := ResolveAddress(ctx, r, h); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%s: %v", h, err)
		}
	}
	if _, err := ResolveAddress(ctx, r, "missing"); !errors.Is(err, ErrConnect) {
		t.Error(err)
	}
}
