package ipmi

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestPreviewMock(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 non disponibile")
	}
	source, err := os.ReadFile("../../devtools/mockpve/ipmi-mock/ipmitool")
	if err != nil {
		t.Fatal(err)
	}
	// A copy, as in the preview: the script keeps its state next to itself.
	script := filepath.Join(t.TempDir(), "ipmitool")
	if err := os.WriteFile(script, source, 0o700); err != nil {
		t.Fatal(err)
	}
	tool := NewToolWithRunner(func(ctx context.Context, args, env []string) (Result, error) {
		cmd := exec.CommandContext(ctx, python, append([]string{script}, args...)...)
		cmd.Dir = "/" // as execProgram does
		cmd.Env = env
		out, err := cmd.Output()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return Result{Stdout: out, Stderr: ee.Stderr, Exit: ee.ExitCode()}, nil
		}
		return Result{Stdout: out}, err
	})
	ctx := context.Background()
	target := Target{Address: netip.MustParseAddr("192.0.2.12"), User: "preview", Password: "synthetic-only"}
	p, err := tool.Power(ctx, target)
	if err != nil || p.On || p.RestorePolicy != "always-off" {
		t.Fatalf("initial power: %+v %v", p, err)
	}
	id, err := tool.Identity(ctx, target)
	if err != nil || id.Model != "Mock BMC" || id.Serial == "" {
		t.Fatalf("identity: %+v %v", id, err)
	}
	again, err := tool.Identity(ctx, target)
	if err != nil || again.Serial != id.Serial {
		t.Fatal("serial not deterministic")
	}
	sensors, err := tool.Sensors(ctx, target)
	if err != nil || len(sensors) != 4 || sensors[1].Value != nil {
		t.Fatalf("sensors: %+v %v", sensors, err)
	}
	events, err := tool.Events(ctx, target)
	if err != nil || len(events) != 1 || events[0].Time == nil {
		t.Fatalf("events: %+v %v", events, err)
	}
	for _, on := range []bool{true, false, true} {
		if on {
			err = tool.PowerOn(ctx, target)
		} else {
			err = tool.PowerOff(ctx, target)
		}
		if err != nil {
			t.Fatal(err)
		}
		p, err = tool.Power(ctx, target)
		if err != nil || p.On != on {
			t.Fatalf("power transition %v: %+v %v", on, p, err)
		}
	}
	target.Address = netip.MustParseAddr("192.0.2.99")
	if _, err = tool.Power(ctx, target); !errors.Is(err, ErrConnect) {
		t.Fatalf("unreachable: %v", err)
	}
	target.Address = netip.MustParseAddr("192.0.2.11")
	p, err = tool.Power(ctx, target)
	if err != nil || !p.On {
		t.Fatalf("default on: %+v %v", p, err)
	}
}
