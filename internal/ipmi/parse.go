package ipmi

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxSensors = 128
	maxEvents  = 20
	maxText    = 80
)

// clean keeps printable ASCII and cuts long text: a BMC is an external device, not trusted.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if len(s) > maxText {
		s = strings.TrimSpace(s[:maxText])
	}
	return s
}

// fields reads "Key : value" lines. The first value of a key wins.
func fields(out []byte) map[string]string {
	m := map[string]string{}
	for line := range strings.Lines(string(out)) {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if k = clean(k); k != "" && m[k] == "" {
			m[k] = clean(v)
		}
	}
	return m
}

func parseStatus(out []byte) (PowerState, error) {
	f := fields(out)
	var s PowerState
	switch f["System Power"] {
	case "on":
		s.On = true
	case "off":
	default:
		return PowerState{}, ErrOutput // never guess: "off" would be a dangerous default
	}
	if p := f["Power Restore Policy"]; p == "always-on" || p == "always-off" || p == "previous" {
		s.RestorePolicy = p
	}
	s.MainPowerFault = f["Main Power Fault"] == "true"
	s.CoolingFault = f["Cooling/Fan Fault"] == "true"
	s.DriveFault = f["Drive Fault"] == "true"
	s.ChassisIntruded = f["Chassis Intrusion"] == "active"
	return s, nil
}

var serialPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9./_-]{2,63}$`)

// placeholders some vendors leave in the serial field: they identify no server.
var placeholders = []string{"to be filled by o.e.m.", "default string", "system serial number", "not specified",
	"none", "unknown", "n/a", "0123456789", "1234567890", "123456789"}

// NormalizeSerial returns the canonical form of a serial number, or "" when the text does not identify a server.
// It accepts what an administrator pastes from /sys/class/dmi/id/product_serial.
func NormalizeSerial(s string) string {
	s = strings.TrimSpace(s)
	if !serialPattern.MatchString(s) || slices.Contains(placeholders, strings.ToLower(s)) {
		return ""
	}
	if strings.Trim(s, s[:1]) == "" { // 0000000, XXXXXXX
		return ""
	}
	return strings.ToUpper(s)
}

func parseFRU(out []byte) (Identity, error) {
	f := fields(out)
	id := Identity{Manufacturer: f["Product Manufacturer"], Model: f["Product Name"], Serial: NormalizeSerial(f["Product Serial"])}
	if id == (Identity{}) {
		return Identity{}, ErrOutput
	}
	return id, nil
}

var (
	valuePattern  = regexp.MustCompile(`^(-?[0-9]{1,7}(?:\.[0-9]{1,4})?) (degrees C|RPM|Watts|Amps|Volts|percent)$`)
	entityPattern = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}$`)
	sensorStates  = map[string]string{"ok": "ok", "ns": "none", "nc": "warning", "cr": "critical", "nr": "critical"}
	unitKinds     = map[string]string{"degrees C": "temperature", "RPM": "fan", "Watts": "power"}
)

// parseSensors reads "name | id | status | entity | reading" and keeps what a person needs to judge the server.
func parseSensors(out []byte) []Sensor {
	list := []Sensor{}
	for line := range strings.Lines(string(out)) {
		p := strings.Split(line, "|")
		if len(p) != 5 {
			continue
		}
		name, entity, reading := clean(p[0]), clean(p[3]), clean(p[4])
		status, known := sensorStates[clean(p[2])]
		if name == "" || !known || !entityPattern.MatchString(entity) {
			continue
		}
		s := Sensor{Name: name, Status: status, Kind: "other"}
		if m := valuePattern.FindStringSubmatch(reading); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil && !math.IsInf(v, 0) {
				s.Value, s.Unit = &v, m[2]
			}
		} else if status != "none" {
			s.Text = reading
		}
		lower := strings.ToLower(name)
		switch {
		case unitKinds[s.Unit] != "":
			s.Kind = unitKinds[s.Unit]
		case strings.HasPrefix(lower, "fan"):
			s.Kind = "fan"
		case strings.HasPrefix(entity, "10.") && lower == "status", strings.HasPrefix(lower, "ps redundancy"):
			s.Kind = "supply"
			s.Name += supplyNumber(lower, entity)
		}
		if s.Kind == "other" && status != "warning" && status != "critical" {
			continue
		}
		if len(list) == maxSensors {
			break
		}
		list = append(list, s)
	}
	return list
}

// supplyNumber tells apart the power supplies, which many BMCs all call "Status": entity 10.2 is the second one.
func supplyNumber(name, entity string) string {
	if name != "status" {
		return ""
	}
	return " " + strings.TrimPrefix(entity, "10.")
}

// parseEvents reads "id | date | time UTC | sensor | event | Asserted [| detail]"; newest first.
func parseEvents(out []byte) []Event {
	list := []Event{}
	for line := range strings.Lines(string(out)) {
		p := strings.Split(line, "|")
		if len(p) < 5 {
			continue
		}
		for i := range p {
			p[i] = clean(p[i])
		}
		var e Event
		rest := p[3:]
		if at, err := time.Parse("01/02/06 15:04:05 MST", p[1]+" "+p[2]); err == nil {
			at = at.UTC()
			e.Time = &at
		} else if !strings.HasPrefix(p[1], "Pre-Init") { // "id | Pre-Init | 0000000012 | ...": clock not set yet
			continue
		}
		e.Sensor, e.Event = rest[0], rest[1]
		if len(rest) > 2 {
			e.Asserted = rest[2] == "Asserted"
		}
		if len(rest) > 3 && rest[3] != "" {
			e.Event = clean(e.Event + " (" + rest[3] + ")")
		}
		list = append(list, e)
	}
	if len(list) > maxEvents {
		list = list[len(list)-maxEvents:]
	}
	slices.Reverse(list)
	return list
}
