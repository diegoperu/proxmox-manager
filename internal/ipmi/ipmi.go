// Package ipmi reads the physical state of a server and switches its power through its BMC (ROADMAP 33).
//
// Controller is the small contract the rest of the manager uses; Tool implements it with ipmitool. A Redfish
// implementation can be added later without touching the callers (D188).
package ipmi

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"time"
)

var (
	// ErrConnect: ipmitool prints the same text for a silent BMC, a wrong password and no free session.
	ErrConnect = errors.New("il BMC non risponde oppure utente o password sono errati")
	// ErrPrivilege: the user exists but is not allowed the Operator level.
	ErrPrivilege = errors.New("l'utente del BMC non ha il privilegio Operator")
	// ErrUnknownOutcome: a power command was started and its result is not known. Never repeat it blindly.
	ErrUnknownOutcome = errors.New("esito del comando sconosciuto: rileggi lo stato dell'alimentazione")
	ErrRefused        = errors.New("il BMC ha rifiutato il comando")
	ErrTimeout        = errors.New("il BMC non ha risposto in tempo")
	ErrOutput         = errors.New("risposta del BMC non riconosciuta")
	ErrNotInstalled   = errors.New("ipmitool non è installato sulla macchina del manager")
	ErrBadAddress     = errors.New("indirizzo del BMC non valido")
	ErrBadUser        = errors.New("utente del BMC non valido: 1-16 caratteri tra lettere, cifre, punto, trattino e trattino basso")
	ErrBadPassword    = errors.New("password del BMC non valida: 1-20 caratteri ASCII stampabili")
)

// Target is one BMC. Address is an IP already checked by ResolveAddress, never a name: the address that was
// validated is the one that is contacted.
type Target struct {
	Address  netip.Addr
	User     string
	Password string
}

// String hides the password from any accidental %v in a log.
func (t Target) String() string { return t.User + "@" + t.Address.String() }

// GoString hides the password from %#v.
func (t Target) GoString() string { return t.String() }

// PowerState of the chassis.
type PowerState struct {
	On              bool   `json:"on"`
	RestorePolicy   string `json:"restore_policy,omitempty"` // always-on | always-off | previous
	MainPowerFault  bool   `json:"main_power_fault"`
	CoolingFault    bool   `json:"cooling_fault"`
	DriveFault      bool   `json:"drive_fault"`
	ChassisIntruded bool   `json:"chassis_intrusion"`
}

// Identity ties a BMC to a physical server (D201).
type Identity struct {
	Manufacturer string `json:"manufacturer,omitempty"`
	Model        string `json:"model,omitempty"`
	Serial       string `json:"serial,omitempty"`
}

// Sensor is one reading. Value is nil when the BMC gives none (most sensors of a switched-off server).
type Sensor struct {
	Name   string   `json:"name"`
	Kind   string   `json:"kind"` // temperature | fan | power | supply | other
	Status string   `json:"status"`
	Value  *float64 `json:"value"`
	Unit   string   `json:"unit,omitempty"`
	Text   string   `json:"text,omitempty"`
}

// Event of the system event log.
type Event struct {
	Time     *time.Time `json:"time"` // nil: the BMC clock was not set
	Sensor   string     `json:"sensor"`
	Event    string     `json:"event"`
	Asserted bool       `json:"asserted"`
}

// Reader is the read-only half of a BMC.
type Reader interface {
	Power(ctx context.Context, t Target) (PowerState, error)
	Identity(ctx context.Context, t Target) (Identity, error)
	Sensors(ctx context.Context, t Target) ([]Sensor, error)
	Events(ctx context.Context, t Target) ([]Event, error)
}

// Switcher changes the power of a server. The caller checks identity and consent first.
type Switcher interface {
	PowerOn(ctx context.Context, t Target) error
	PowerOff(ctx context.Context, t Target) error
}

// Controller is a full BMC driver.
type Controller interface {
	Reader
	Switcher
}

var userPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,15}$`)

// ValidUser checks a BMC user name (IPMI allows 16 bytes).
func ValidUser(u string) bool { return userPattern.MatchString(u) }

// ValidPassword checks a BMC password (IPMI 2.0 allows 20 bytes).
func ValidPassword(p string) bool {
	if len(p) < 1 || len(p) > 20 {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < 0x20 || p[i] > 0x7e {
			return false
		}
	}
	return true
}

func (t Target) validate() error {
	switch {
	case !AllowedAddress(t.Address):
		return ErrBadAddress
	case !ValidUser(t.User):
		return ErrBadUser
	case !ValidPassword(t.Password):
		return ErrBadPassword
	}
	return nil
}
