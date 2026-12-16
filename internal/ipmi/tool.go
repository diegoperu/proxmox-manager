package ipmi

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os/exec"
	"sync"
	"time"
)

const (
	maxOutput   = 64 << 10
	maxParallel = 4
	readTimeout = 15 * time.Second
	listTimeout = 20 * time.Second // the sensor list alone takes 3-4 s on an iDRAC 8
)

// Result of one ipmitool run.
type Result struct {
	Stdout, Stderr []byte
	Exit           int
}

// Runner starts ipmitool with args (never through a shell) and env as its whole environment.
type Runner func(ctx context.Context, args, env []string) (Result, error)

// Tool drives BMCs with the ipmitool program. It is safe for concurrent use.
type Tool struct {
	run   Runner
	slots chan struct{} // all BMCs together
	mu    sync.Mutex
	busy  map[netip.Addr]chan struct{} // one session at a time per BMC: they have very few
}

var _ Controller = (*Tool)(nil)

// NewTool uses the real ipmitool.
func NewTool() *Tool { return NewToolWithRunner(execIPMITool) }

// NewToolWithRunner is for tests.
func NewToolWithRunner(run Runner) *Tool {
	return &Tool{run: run, slots: make(chan struct{}, maxParallel), busy: map[netip.Addr]chan struct{}{}}
}

// Installed tells whether ipmitool can be started on this machine.
func Installed() bool {
	_, err := exec.LookPath("ipmitool")
	return err == nil
}

// The whole set of commands this package can send. Nothing from a request ever becomes an argument.
var (
	cmdStatus  = []string{"chassis", "status"}
	cmdFRU     = []string{"fru", "print", "0"}
	cmdSensors = []string{"sdr", "elist"}
	cmdEvents  = []string{"sel", "elist", "last", "20"}
	cmdOn      = []string{"chassis", "power", "on"}
	cmdOff     = []string{"chassis", "power", "off"}
)

func (c *Tool) bmcSlot(a netip.Addr) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.busy[a]
	if s == nil {
		s = make(chan struct{}, 1)
		c.busy[a] = s
	}
	return s
}

// exec waits for its turn and runs one command. started is false when the command was certainly not sent.
func (c *Tool) exec(ctx context.Context, t Target, timeout time.Duration, command []string) (res Result, started bool, err error) {
	if err := t.validate(); err != nil {
		return Result{}, false, err
	}
	for _, slot := range []chan struct{}{c.bmcSlot(t.Address), c.slots} {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		case <-ctx.Done():
			return Result{}, false, ErrTimeout
		}
	}
	if ctx.Err() != nil {
		return Result{}, false, ErrTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// -L OPERATOR: without it ipmitool asks for ADMINISTRATOR and an Operator user is refused.
	// -C 17: HMAC-SHA256 and AES; never the weak suites or IPMI 1.5. -E: password from the environment.
	args := append([]string{"-I", "lanplus", "-C", "17", "-L", "OPERATOR", "-N", "2", "-R", "2",
		"-H", t.Address.String(), "-U", t.User, "-E"}, command...)
	env := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "TZ=UTC", "IPMI_PASSWORD=" + t.Password}
	res, err = c.run(ctx, args, env)
	switch {
	case errors.Is(err, ErrNotInstalled):
		return Result{}, false, err
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return Result{}, true, ErrTimeout
	case err != nil:
		return Result{}, true, ErrOutput // the cause may quote the command environment: not propagated
	}
	return res, true, nil
}

// sessionError recognises the failures that happen before any command reaches the BMC.
func sessionError(stderr []byte) error {
	switch {
	case bytes.Contains(stderr, []byte("Set Session Privilege Level to")):
		return ErrPrivilege
	case bytes.Contains(stderr, []byte("Unable to establish")):
		return ErrConnect
	}
	return nil
}

func (c *Tool) read(ctx context.Context, t Target, timeout time.Duration, command []string) ([]byte, error) {
	res, _, err := c.exec(ctx, t, timeout, command)
	if err != nil {
		return nil, err
	}
	if res.Exit != 0 {
		if err := sessionError(res.Stderr); err != nil {
			return nil, err
		}
		return nil, ErrOutput
	}
	return res.Stdout, nil
}

// Power reads the chassis state.
func (c *Tool) Power(ctx context.Context, t Target) (PowerState, error) {
	out, err := c.read(ctx, t, readTimeout, cmdStatus)
	if err != nil {
		return PowerState{}, err
	}
	return parseStatus(out)
}

// Identity reads manufacturer, model and serial number of the server.
func (c *Tool) Identity(ctx context.Context, t Target) (Identity, error) {
	out, err := c.read(ctx, t, readTimeout, cmdFRU)
	if err != nil {
		return Identity{}, err
	}
	return parseFRU(out)
}

// Sensors reads temperatures, fans, power and power supplies, plus any other sensor out of its thresholds.
func (c *Tool) Sensors(ctx context.Context, t Target) ([]Sensor, error) {
	out, err := c.read(ctx, t, listTimeout, cmdSensors)
	if err != nil {
		return nil, err
	}
	return parseSensors(out), nil
}

// Events reads the last 20 events, most recent first.
func (c *Tool) Events(ctx context.Context, t Target) ([]Event, error) {
	out, err := c.read(ctx, t, listTimeout, cmdEvents)
	if err != nil {
		return nil, err
	}
	return parseEvents(out), nil
}

// PowerOn switches the server on.
func (c *Tool) PowerOn(ctx context.Context, t Target) error {
	return c.switchPower(ctx, t, cmdOn, "Chassis Power Control: Up/On")
}

// PowerOff cuts the power at once: no shutdown of the operating system.
func (c *Tool) PowerOff(ctx context.Context, t Target) error {
	return c.switchPower(ctx, t, cmdOff, "Chassis Power Control: Down/Off")
}

// switchPower sends the command once. Any doubt about the result is ErrUnknownOutcome, never a success.
func (c *Tool) switchPower(ctx context.Context, t Target, command []string, done string) error {
	res, started, err := c.exec(ctx, t, readTimeout, command)
	switch {
	case err != nil && started:
		return ErrUnknownOutcome
	case err != nil:
		return err
	case res.Exit == 0 && bytes.Contains(res.Stdout, []byte(done)):
		return nil
	case res.Exit == 0:
		return ErrUnknownOutcome
	}
	if err := sessionError(res.Stderr); err != nil {
		return err
	}
	if bytes.Contains(res.Stderr, []byte("Set Chassis Power Control to")) && bytes.Contains(res.Stderr, []byte("failed: ")) {
		return ErrRefused
	}
	return ErrUnknownOutcome
}

// capped keeps at most max bytes and drains the rest, so the program can neither fill memory nor block.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func execIPMITool(ctx context.Context, args, env []string) (Result, error) {
	path, err := exec.LookPath("ipmitool")
	if err != nil {
		return Result{}, ErrNotInstalled
	}
	return execProgram(ctx, path, args, env)
}

func execProgram(ctx context.Context, path string, args, env []string) (Result, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	cmd.Dir = "/"
	out, errOut := &capped{max: maxOutput}, &capped{max: 8 << 10}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	var exitErr *exec.ExitError
	if runErr != nil && !errors.As(runErr, &exitErr) {
		return Result{}, runErr
	}
	return Result{Stdout: out.buf.Bytes(), Stderr: errOut.buf.Bytes(), Exit: cmd.ProcessState.ExitCode()}, nil
}
