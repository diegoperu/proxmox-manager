package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"proxmox-manager/internal/api"
	"proxmox-manager/internal/auth"
	"proxmox-manager/internal/config"
	"proxmox-manager/internal/ipmi"
	"proxmox-manager/internal/secretbox"
)

// IPMISerialCommand prints on the node the serial number to compare with the one of its BMC (D201).
const IPMISerialCommand = "cat /sys/class/dmi/id/product_serial"

const (
	ipmiStatusTTL     = 15 * time.Second
	ipmiErrorTTL      = 5 * time.Second  // requests queued behind a failed reading share its result
	ipmiCommandWindow = 90 * time.Second // from the click to the command; the page waits 130 s
	ipmiStrongLength  = 16               // below this an offline attack on the IPMI 2.0 password hash is realistic (CVE-2013-4786)
)

var (
	errIPMIOff       = errors.New("IPMI non disponibile in questa installazione")
	errIPMINoNode    = errors.New("nessun BMC configurato per questo nodo")
	errIPMISecret    = errors.New("la password del BMC non è leggibile con la chiave attuale: reinseriscila nelle Impostazioni")
	errIPMIBody      = errors.New("richiesta non valida")
	errIPMIIdentity  = errors.New("il server che risponde a questo indirizzo non è quello confermato: numero di serie diverso. Nessun comando inviato; controlla l'indirizzo del BMC")
	errIPMIExpired   = errors.New("i controlli hanno richiesto troppo tempo: nessun comando inviato, riprova")
	errIPMIUnconfirm = errors.New("numero di serie non ancora confermato: questo BMC si può solo leggere")
)

// ipmiService holds everything the BMC endpoints need, separate from the Proxmox handlers.
type ipmiService struct {
	ctl      ipmi.Controller
	box      *secretbox.Box
	resolver ipmi.Resolver // nil = system resolver
	pollStep time.Duration
	pollMax  time.Duration

	mu    sync.Mutex
	reads map[string]*ipmiRead // by cluster index and node
	power map[int]*sync.Mutex  // one power action at a time per cluster
	edit  sync.Mutex           // one change of the settings at a time
	now   func() time.Time
}

type ipmiRead struct {
	mu   sync.Mutex
	at   time.Time
	key  string // what was read: a changed address or account invalidates the entry
	data *ipmiStatus
	err  error
}

// SetIPMI enables the BMC endpoints. box must use a key of its own (secretbox.Derive).
func (h *Handler) SetIPMI(ctl ipmi.Controller, box *secretbox.Box) {
	h.ipmi = &ipmiService{ctl: ctl, box: box, pollStep: time.Second, pollMax: 15 * time.Second,
		reads: map[string]*ipmiRead{}, power: map[int]*sync.Mutex{}, now: time.Now}
}

func itoa(n int) string { return strconv.Itoa(n) }

// writeReason answers with an error the page can recognise by code.
func writeReason(w http.ResponseWriter, code int, reason string, err error, extra map[string]any) {
	body := map[string]any{"error": err.Error(), "reason": reason}
	for k, v := range extra {
		body[k] = v
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("ipmi: write answer: %v", err)
	}
}

// strictBody decodes one JSON object with known fields only.
func strictBody(w http.ResponseWriter, r *http.Request, limit int64, dest any) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err == nil && utf8.Valid(data) {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if dec.Decode(dest) == nil && dec.Decode(new(any)) == io.EOF {
			return true
		}
	}
	writeError(w, errIPMIBody, http.StatusBadRequest)
	return false
}

// ── secrets ─────────────────────────────────────────────────────────────────

func (s *ipmiService) seal(user, password string) (*config.IPMICredential, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	c := &config.IPMICredential{User: user, SecretID: hex.EncodeToString(id)}
	box, err := s.box.Seal([]byte(password), ipmiAAD(c))
	if err != nil {
		return nil, err
	}
	c.PasswordEnc = base64.StdEncoding.EncodeToString(box)
	return c, nil
}

// ipmiAAD binds a sealed password to its entry and to its user.
func ipmiAAD(c *config.IPMICredential) string { return "ipmi|" + c.SecretID + "|" + c.User }

func (s *ipmiService) open(c *config.IPMICredential) (string, error) {
	if c == nil {
		return "", errIPMISecret
	}
	raw, err := base64.StdEncoding.DecodeString(c.PasswordEnc)
	if err != nil {
		return "", errIPMISecret
	}
	plain, err := s.box.Open(raw, ipmiAAD(c))
	if err != nil {
		return "", errIPMISecret
	}
	return string(plain), nil
}

func (s *ipmiService) target(ctx context.Context, set *config.IPMISettings, node string) (ipmi.Target, error) {
	cred := set.CredentialFor(node)
	password, err := s.open(cred)
	if err != nil {
		return ipmi.Target{}, err
	}
	addr, err := ipmi.ResolveAddress(ctx, s.resolver, set.Nodes[node].Address)
	if err != nil {
		return ipmi.Target{}, err
	}
	return ipmi.Target{Address: addr, User: cred.User, Password: password}, nil
}

// ── settings ────────────────────────────────────────────────────────────────

type ipmiNodeView struct {
	Node        string `json:"node"`
	Address     string `json:"address"`
	Serial      string `json:"serial"`
	User        string `json:"user"` // "" = the account of the cluster
	PasswordSet bool   `json:"password_set"`
	Weak        bool   `json:"password_weak"`
}

type ipmiSettingsView struct {
	Installed     bool           `json:"installed"`
	User          string         `json:"user"`
	PasswordSet   bool           `json:"password_set"`
	Weak          bool           `json:"password_weak"`
	SerialCommand string         `json:"serial_command"`
	Nodes         []ipmiNodeView `json:"nodes"`
}

// passwordState tells whether a password is there and readable, and whether it is short. Never the password.
func (s *ipmiService) passwordState(c *config.IPMICredential) (set, weak bool) {
	p, err := s.open(c)
	return err == nil, err == nil && len(p) < ipmiStrongLength
}

func (s *ipmiService) view(set *config.IPMISettings) ipmiSettingsView {
	v := ipmiSettingsView{Installed: ipmiInstalled(), SerialCommand: IPMISerialCommand, Nodes: []ipmiNodeView{}}
	if set == nil {
		return v
	}
	if set.Credential != nil {
		v.User = set.Credential.User
		v.PasswordSet, v.Weak = s.passwordState(set.Credential)
	}
	for name, n := range set.Nodes {
		nv := ipmiNodeView{Node: name, Address: n.Address, Serial: n.Serial}
		if n.Credential != nil {
			nv.User = n.Credential.User
			nv.PasswordSet, nv.Weak = s.passwordState(n.Credential)
		}
		v.Nodes = append(v.Nodes, nv)
	}
	sort.Slice(v.Nodes, func(i, j int) bool { return naturalLess(v.Nodes[i].Node, v.Nodes[j].Node) })
	return v
}

var ipmiInstalled = ipmi.Installed // a variable only for the tests

func (h *Handler) ipmiCluster(w http.ResponseWriter, idx int) (*ipmiService, config.ClusterConfig, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if h.ipmi == nil {
		writeError(w, errIPMIOff, http.StatusServiceUnavailable)
		return nil, config.ClusterConfig{}, false
	}
	cfg := config.Get() // a deep copy
	if idx < 0 || idx >= len(cfg.Clusters) {
		writeError(w, config.ErrNetworkCluster, http.StatusNotFound)
		return nil, config.ClusterConfig{}, false
	}
	return h.ipmi, cfg.Clusters[idx], true
}

// GetIPMISettings returns the BMC settings of a cluster, without passwords (administrators).
func (h *Handler) GetIPMISettings(w http.ResponseWriter, r *http.Request) {
	idx, ok := networkSettingsIndex(w, r)
	if !ok {
		return
	}
	if s, cl, ok := h.ipmiCluster(w, idx); ok {
		writeJSON(w, s.view(cl.IPMI))
	}
}

type ipmiNodeInput struct {
	Node     string `json:"node"`
	Address  string `json:"address"`
	Serial   string `json:"serial"`
	User     string `json:"user"`
	Password string `json:"password"`
}

type ipmiSettingsInput struct {
	User              string          `json:"user"`
	Password          string          `json:"password"`
	Nodes             []ipmiNodeInput `json:"nodes"`
	AcceptUnreachable []string        `json:"accept_unreachable"`
}

// credential builds the account to store: an empty password keeps the saved one, but only for the same user.
func (s *ipmiService) credential(old *config.IPMICredential, user, password string) (*config.IPMICredential, error) {
	switch {
	case user == "" && password == "":
		return nil, nil
	case !ipmi.ValidUser(user):
		return nil, ipmi.ErrBadUser
	case password != "" && !ipmi.ValidPassword(password):
		return nil, ipmi.ErrBadPassword
	case password != "":
		return s.seal(user, password)
	case old == nil || old.User != user:
		return nil, errors.New("password del BMC richiesta per l'utente " + user)
	}
	if _, err := s.open(old); err != nil {
		return nil, err
	}
	return old, nil
}

// build merges the request with the saved settings and lists the nodes whose BMC must be checked again.
func (s *ipmiService) build(old *config.IPMISettings, in ipmiSettingsInput) (*config.IPMISettings, []string, error) {
	if old == nil {
		old = &config.IPMISettings{}
	}
	if len(in.Nodes) > config.MaxIPMINodes || len(in.AcceptUnreachable) > config.MaxIPMINodes {
		return nil, nil, errors.New("troppi nodi nella richiesta")
	}
	set := &config.IPMISettings{Nodes: map[string]config.IPMINode{}}
	var err error
	if set.Credential, err = s.credential(old.Credential, in.User, in.Password); err != nil {
		return nil, nil, err
	}
	for _, n := range in.Nodes {
		if _, dup := set.Nodes[n.Node]; dup {
			return nil, nil, errors.New("nodo ripetuto nella richiesta")
		}
		serial := ipmi.NormalizeSerial(n.Serial)
		if n.Serial != "" && serial == "" {
			return nil, nil, errors.New("numero di serie non valido: incolla l'output del comando eseguito sul nodo")
		}
		cred, err := s.credential(old.Nodes[n.Node].Credential, n.User, n.Password)
		if err != nil {
			return nil, nil, err
		}
		set.Nodes[n.Node] = config.IPMINode{Address: n.Address, Serial: serial, Credential: cred}
	}
	if err := config.ValidIPMISettings(set); err != nil {
		return nil, nil, err
	}
	var check []string
	for name, n := range set.Nodes {
		was, known := old.Nodes[name]
		a, b := old.CredentialFor(name), set.CredentialFor(name)
		if !known || was.Address != n.Address || was.Serial != n.Serial || a == nil || a.SecretID != b.SecretID {
			check = append(check, name)
		}
	}
	sort.Slice(check, func(i, j int) bool { return naturalLess(check[i], check[j]) })
	return set, check, nil
}

type ipmiProbe struct {
	Node    string `json:"node"`
	Status  string `json:"status"` // ok | unreachable | serial_mismatch | error
	Message string `json:"message"`
	Model   string `json:"model,omitempty"`
	addr    netip.Addr
}

// probe reads one BMC. The serial number it reports is never returned to the page: the administrator must read it
// on the node, otherwise the comparison would prove nothing.
func (s *ipmiService) probe(ctx context.Context, set *config.IPMISettings, node string) ipmiProbe {
	p := ipmiProbe{Node: node, Status: "error"}
	t, err := s.target(ctx, set, node)
	p.addr = t.Address
	var id ipmi.Identity
	if err == nil {
		id, err = s.ctl.Identity(ctx, t)
	}
	switch {
	case errors.Is(err, ipmi.ErrConnect), errors.Is(err, ipmi.ErrTimeout):
		p.Status, p.Message = "unreachable", err.Error()
		return p
	case err != nil:
		p.Message = err.Error()
		return p
	}
	p.Model = id.Model
	want := set.Nodes[node].Serial
	switch {
	case want == "":
		p.Status, p.Message = "ok", "risponde; numero di serie non ancora confermato"
	case id.Serial == "":
		p.Status, p.Message = "serial_mismatch", "questo BMC non comunica un numero di serie: lascia vuoto il campo, resterà in sola lettura"
	case id.Serial != want:
		p.Status, p.Message = "serial_mismatch", "il numero di serie non corrisponde: questo BMC appartiene a un altro server"
	default:
		p.Status, p.Message = "ok", "risponde; numero di serie confermato"
	}
	return p
}

// PutIPMISettings replaces the BMC settings after reading every new or changed BMC (D194, D204).
func (h *Handler) PutIPMISettings(w http.ResponseWriter, r *http.Request) {
	idx, ok := networkSettingsIndex(w, r)
	if !ok {
		return
	}
	s, _, ok := h.ipmiCluster(w, idx)
	if !ok {
		return
	}
	var in ipmiSettingsInput
	if !strictBody(w, r, 64<<10, &in) {
		return
	}
	if !s.edit.TryLock() {
		writeReason(w, http.StatusConflict, "busy", errors.New("un'altra modifica delle impostazioni IPMI è in corso"), nil)
		return
	}
	defer s.edit.Unlock()
	_, cl, ok := h.ipmiCluster(w, idx) // read again under the lock
	if !ok {
		return
	}
	set, check, err := s.build(cl.IPMI, in)
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return
	}
	if len(check) > 0 && !ipmiInstalled() {
		writeReason(w, http.StatusConflict, "not_installed", ipmi.ErrNotInstalled, nil)
		return
	}
	probes := make([]ipmiProbe, len(check))
	var wg sync.WaitGroup
	for i, node := range check { // the controller limits the parallel sessions
		wg.Go(func() { probes[i] = s.probe(r.Context(), set, node) })
	}
	wg.Wait()
	if r.Context().Err() != nil { // interrupted checks look like silent BMCs: save nothing
		writeReason(w, http.StatusConflict, "expired", errors.New("verifica interrotta: nulla è stato salvato"), nil)
		return
	}
	refused, seen := false, map[netip.Addr]string{}
	for i, p := range probes {
		if other, dup := seen[p.addr]; dup && p.addr.IsValid() {
			probes[i].Status, probes[i].Message = "error", "stesso BMC di "+other
		}
		seen[p.addr] = p.Node
		switch probes[i].Status {
		case "ok":
		case "unreachable":
			refused = refused || !slices.Contains(in.AcceptUnreachable, p.Node)
		default:
			refused = true
		}
	}
	if refused {
		writeReason(w, http.StatusConflict, "probe_failed", errors.New("alcuni BMC non superano la verifica: nulla è stato salvato"), map[string]any{"probes": probes})
		return
	}
	if err := config.SetIPMISettings(idx, cl.URL, set); err != nil {
		if errors.Is(err, config.ErrIPMIChanged) {
			writeReason(w, http.StatusConflict, "changed", err, nil)
			return
		}
		log.Printf("ipmi: save settings cluster %d: %v", idx, err)
		writeError(w, errors.New("impossibile salvare le impostazioni IPMI"), http.StatusInternalServerError)
		return
	}
	log.Printf("ipmi: settings of cluster %d (%s) saved: %d nodes, %d checked", idx, cl.Label, len(set.Nodes), len(check))
	writeJSON(w, map[string]any{"settings": s.view(set), "probes": probes})
}

// ── reading ─────────────────────────────────────────────────────────────────

// GetIPMINodes lists the nodes that have a BMC, from the configuration only: it works with the cluster off.
func (h *Handler) GetIPMINodes(w http.ResponseWriter, r *http.Request) {
	s, cl, ok := h.ipmiCluster(w, clusterIdx(r))
	if !ok {
		return
	}
	type row struct {
		Node      string `json:"node"`
		Confirmed bool   `json:"confirmed"`
	}
	rows := []row{}
	for _, n := range s.view(cl.IPMI).Nodes {
		rows = append(rows, row{n.Node, n.Serial != ""})
	}
	writeJSON(w, map[string]any{"installed": ipmiInstalled(), "nodes": rows})
}

type ipmiStatus struct {
	Node      string          `json:"node"`
	At        time.Time       `json:"at"`
	Power     ipmi.PowerState `json:"power"`
	Model     string          `json:"model"`
	Confirmed bool            `json:"confirmed"`
	Identity  string          `json:"identity"` // ok | unconfirmed | mismatch | unknown
	Sensors   []ipmi.Sensor   `json:"sensors"`
	Events    []ipmi.Event    `json:"events"`
	Partial   []string        `json:"partial"`
}

// ipmiNode validates the node of the URL and finds its BMC.
func (h *Handler) ipmiNode(w http.ResponseWriter, r *http.Request) (s *ipmiService, idx int, cl config.ClusterConfig, node string, ok bool) {
	idx, node = clusterIdx(r), chiParam(r, "node")
	if !nodeNamePattern.MatchString(node) {
		writeError(w, errBadTarget, http.StatusBadRequest)
		return
	}
	if s, cl, ok = h.ipmiCluster(w, idx); !ok {
		return
	}
	if cl.IPMI == nil || cl.IPMI.Nodes[node].Address == "" {
		writeReason(w, http.StatusNotFound, "not_configured", errIPMINoNode, nil)
		ok = false
	}
	return
}

// ipmiFailure maps a driver error to a status and a code. Driver errors are fixed texts: safe to show.
func ipmiFailure(w http.ResponseWriter, err error) {
	code, reason := ipmiReason(err)
	writeReason(w, code, reason, err, nil)
}

// ipmiReason gives the status and the code of a driver error.
func ipmiReason(err error) (code int, reason string) {
	code, reason = http.StatusBadGateway, "bmc_error"
	switch {
	case errors.Is(err, ipmi.ErrNotInstalled):
		code, reason = http.StatusServiceUnavailable, "not_installed"
	case errors.Is(err, errIPMISecret):
		code, reason = http.StatusConflict, "password_unreadable"
	case errors.Is(err, ipmi.ErrConnect), errors.Is(err, ipmi.ErrTimeout):
		reason = "unreachable"
	case errors.Is(err, ipmi.ErrUnknownOutcome):
		code, reason = http.StatusGatewayTimeout, "unknown_outcome"
	}
	return code, reason
}

func ipmiReadKey(set *config.IPMISettings, node string) string {
	n, id := set.Nodes[node], ""
	if c := set.CredentialFor(node); c != nil {
		id = c.SecretID
	}
	return n.Address + "|" + n.Serial + "|" + id
}

func (s *ipmiService) entry(idx int, node string) *ipmiRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := itoa(idx) + "/" + node
	e := s.reads[k]
	if e == nil {
		if len(s.reads) >= 1024 { // nodes removed from the settings over time
			clear(s.reads)
		}
		e = &ipmiRead{}
		s.reads[k] = e
	}
	return e
}

func (s *ipmiService) forget(idx int, node string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.reads, itoa(idx)+"/"+node)
}

// GetIPMIStatus reads power, sensors and events of one BMC. One reading at a time per node, kept 15 s.
func (h *Handler) GetIPMIStatus(w http.ResponseWriter, r *http.Request) {
	s, idx, cl, node, ok := h.ipmiNode(w, r)
	if !ok {
		return
	}
	e, key := s.entry(idx, node), ipmiReadKey(cl.IPMI, node)
	e.mu.Lock()
	defer e.mu.Unlock()
	if r.Context().Err() != nil {
		return // left while waiting for its turn
	}
	if age := s.now().Sub(e.at); e.key == key && e.data != nil && age < ipmiStatusTTL {
		writeJSON(w, e.data)
		return
	} else if e.key == key && e.err != nil && age < ipmiErrorTTL {
		ipmiFailure(w, e.err)
		return
	}
	st, err := s.read(r.Context(), cl.IPMI, node)
	if err != nil {
		if r.Context().Err() == nil { // an abandoned request says nothing about the BMC
			e.data, e.err, e.key, e.at = nil, err, key, s.now()
		}
		ipmiFailure(w, err)
		return
	}
	e.data, e.err, e.key, e.at = st, nil, key, s.now()
	writeJSON(w, st)
}

func (s *ipmiService) read(ctx context.Context, set *config.IPMISettings, node string) (*ipmiStatus, error) {
	t, err := s.target(ctx, set, node)
	if err != nil {
		return nil, err
	}
	want := set.Nodes[node].Serial
	st := &ipmiStatus{Node: node, At: s.now().UTC(), Confirmed: want != "", Identity: "unknown", Sensors: []ipmi.Sensor{}, Events: []ipmi.Event{}, Partial: []string{}}
	if st.Power, err = s.ctl.Power(ctx, t); err != nil {
		return nil, err
	}
	if id, err := s.ctl.Identity(ctx, t); err != nil {
		st.Partial = append(st.Partial, "identity")
	} else {
		st.Model = id.Model
		switch {
		case want == "":
			st.Identity = "unconfirmed"
		case id.Serial == want:
			st.Identity = "ok"
		default:
			st.Identity = "mismatch"
		}
	}
	if list, err := s.ctl.Sensors(ctx, t); err != nil {
		st.Partial = append(st.Partial, "sensors")
	} else {
		st.Sensors = list
	}
	if list, err := s.ctl.Events(ctx, t); err != nil {
		st.Partial = append(st.Partial, "events")
	} else {
		st.Events = list
	}
	return st, nil
}

// GetIPMIImpact tells what stops if the node loses power now (administrators).
func (h *Handler) GetIPMIImpact(w http.ResponseWriter, r *http.Request) {
	_, _, cl, node, ok := h.ipmiNode(w, r)
	if !ok {
		return
	}
	c, err := h.impactClient(cl)
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, buildIPMIImpact(c, cl.URL, node))
}

// impactClient is the Proxmox client, replaced in the tests. It is built from the same copy of the settings as the
// BMC: looking the index up again could reach another cluster if the list changed meanwhile.
func (h *Handler) impactClient(cl config.ClusterConfig) (impactAPI, error) {
	if h.impactAPI != nil {
		return h.impactAPI, nil
	}
	if cl.URL == "" {
		return nil, errors.New("cluster non configurato")
	}
	return api.NewClientCA(cl.URL, cl.APIToken, cl.TLSCA), nil
}

// ── power ───────────────────────────────────────────────────────────────────

func (s *ipmiService) powerLock(idx int) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.power[idx] == nil {
		s.power[idx] = &sync.Mutex{}
	}
	return s.power[idx]
}

// missingAcks returns the codes in need that are not in given.
func missingAcks(need, given []string) []string {
	missing := []string{}
	for _, c := range need {
		if !slices.Contains(given, c) {
			missing = append(missing, c)
		}
	}
	return missing
}

// PostIPMIOff cuts the power of a node at once (D192, D203). The server repeats every check of the page.
func (h *Handler) PostIPMIOff(w http.ResponseWriter, r *http.Request) {
	s, idx, cl, node, ok := h.ipmiNode(w, r)
	if !ok {
		return
	}
	var in struct {
		Confirm string   `json:"confirm"`
		Ack     []string `json:"ack"`
	}
	if !strictBody(w, r, 1<<10, &in) {
		return
	}
	if in.Confirm != node {
		writeReason(w, http.StatusBadRequest, "confirm", errors.New("scrivi il nome del nodo per confermare"), nil)
		return
	}
	h.switchNode(w, r, s, idx, cl, node, false, func(c impactAPI) bool {
		impact := buildIPMIImpact(c, cl.URL, node)
		if missing := missingAcks(impact.severe(), in.Ack); len(missing) > 0 {
			writeReason(w, http.StatusConflict, "impact_changed", errors.New("ci sono conseguenze gravi da confermare: nessun comando inviato"), map[string]any{"missing": missing, "impact": impact})
			return false
		}
		return true
	})
}

var (
	errIPMINotMember = errors.New("il nodo non fa più parte del cluster: riaccenderlo sulla stessa rete può danneggiare il cluster")
	errIPMINoCluster = errors.New("il cluster non risponde: non si può sapere se i nodi ne fanno ancora parte. Un nodo rimosso dal cluster non va riacceso sulla stessa rete")
)

// powerOnMembers returns the members of the cluster, nil when it does not answer and the administrator has accepted
// that (D205). ok is false when the answer has already been written.
func powerOnMembers(w http.ResponseWriter, c impactAPI, ack []string) (members map[string]bool, ok bool) {
	nodes, err := stepClusterNodes(c)
	if err != nil || len(nodes) == 0 {
		if missing := missingAcks([]string{warnUnreadable}, ack); len(missing) > 0 {
			writeReason(w, http.StatusConflict, "ack_required", errIPMINoCluster, map[string]any{"missing": missing})
			return nil, false
		}
		return nil, true
	}
	members = map[string]bool{}
	for _, n := range nodes {
		members[n.Name] = true
	}
	return members, true
}

// PostIPMIOn switches a node on. A node removed from the cluster must stay off (D205).
func (h *Handler) PostIPMIOn(w http.ResponseWriter, r *http.Request) {
	s, idx, cl, node, ok := h.ipmiNode(w, r)
	if !ok {
		return
	}
	var in struct {
		Ack []string `json:"ack"`
	}
	if !strictBody(w, r, 1<<10, &in) {
		return
	}
	h.switchNode(w, r, s, idx, cl, node, true, func(c impactAPI) bool {
		members, ok := powerOnMembers(w, c, in.Ack)
		if ok && members != nil && !members[node] {
			writeReason(w, http.StatusConflict, "not_member", errIPMINotMember, nil)
			return false
		}
		return ok
	})
}

// PostIPMIOnAll switches several nodes on with one confirmation. Every node passes the same checks as alone.
func (h *Handler) PostIPMIOnAll(w http.ResponseWriter, r *http.Request) {
	start, idx := time.Now(), clusterIdx(r)
	s, cl, ok := h.ipmiCluster(w, idx)
	if !ok {
		return
	}
	var in struct {
		Nodes []string `json:"nodes"`
		Ack   []string `json:"ack"`
	}
	if !strictBody(w, r, 8<<10, &in) {
		return
	}
	if len(in.Nodes) == 0 || len(in.Nodes) > config.MaxIPMINodes {
		writeError(w, errIPMIBody, http.StatusBadRequest)
		return
	}
	seen := map[string]bool{}
	for _, n := range in.Nodes {
		if !nodeNamePattern.MatchString(n) || seen[n] {
			writeError(w, errBadTarget, http.StatusBadRequest)
			return
		}
		seen[n] = true
		if cl.IPMI == nil || cl.IPMI.Nodes[n].Address == "" {
			writeReason(w, http.StatusNotFound, "not_configured", errIPMINoNode, nil)
			return
		}
	}
	client, done, ok := h.beginPower(w, s, idx, cl)
	if !ok {
		return
	}
	defer done()
	members, ok := powerOnMembers(w, client, in.Ack)
	if !ok {
		return
	}
	type row struct {
		Node    string `json:"node"`
		Status  string `json:"status"` // on | accepted | a reason code
		Message string `json:"message"`
	}
	rows, codes := make([]row, len(in.Nodes)), make([]int, len(in.Nodes))
	var wg sync.WaitGroup
	for i, n := range in.Nodes { // the controller limits the parallel sessions
		wg.Go(func() {
			if members != nil && !members[n] {
				rows[i], codes[i] = row{n, "not_member", errIPMINotMember.Error()}, http.StatusConflict
				return
			}
			res := s.powerNode(r.Context(), start, idx, cl, n, true)
			switch {
			case res.err != nil:
				rows[i], codes[i] = row{n, res.reason, res.err.Error()}, res.code
			case res.reached:
				rows[i], codes[i] = row{n, "on", "acceso"}, http.StatusOK
			default:
				rows[i], codes[i] = row{n, "accepted", "comando accettato, stato non ancora cambiato"}, http.StatusOK
			}
		})
	}
	wg.Wait()
	for i, n := range in.Nodes {
		auth.NoteAudit(r.Context(), "node="+n, codes[i])
	}
	writeJSON(w, map[string]any{"results": rows})
}

// beginPower takes the power lock of the cluster and returns its Proxmox client.
func (h *Handler) beginPower(w http.ResponseWriter, s *ipmiService, idx int, cl config.ClusterConfig) (impactAPI, func(), bool) {
	client, err := h.impactClient(cl)
	if err != nil {
		writeError(w, err, http.StatusBadRequest)
		return nil, nil, false
	}
	lock := s.powerLock(idx)
	if !lock.TryLock() {
		writeReason(w, http.StatusConflict, "busy", errors.New("un altro comando di alimentazione è in corso in questo cluster"), nil)
		return nil, nil, false
	}
	return client, lock.Unlock, true
}

// switchNode answers a request about one node: allowed runs the checks on the cluster, then the node is switched.
func (h *Handler) switchNode(w http.ResponseWriter, r *http.Request, s *ipmiService, idx int, cl config.ClusterConfig, node string, on bool, allowed func(impactAPI) bool) {
	start := time.Now()
	if cl.IPMI.Nodes[node].Serial == "" {
		writeReason(w, http.StatusConflict, "not_confirmed", errIPMIUnconfirm, nil)
		return
	}
	client, done, ok := h.beginPower(w, s, idx, cl)
	if !ok {
		return
	}
	defer done()
	if !allowed(client) {
		return
	}
	res := s.powerNode(r.Context(), start, idx, cl, node, on)
	if res.err != nil {
		writeReason(w, res.code, res.reason, res.err, nil)
		return
	}
	writeJSON(w, map[string]any{"node": node, "on": on, "reached": res.reached})
}

// powerResult: err is nil when the BMC accepted the command, and reached tells whether the new state was seen.
type powerResult struct {
	reached bool
	code    int
	reason  string
	err     error
}

func powerFailure(err error) powerResult {
	code, reason := ipmiReason(err)
	return powerResult{code: code, reason: reason, err: err}
}

// powerNode is the only place that sends a power command. The BMC is identified and commanded through the very same
// address, and nothing is ever retried. The caller holds the power lock of the cluster.
func (s *ipmiService) powerNode(parent context.Context, start time.Time, idx int, cl config.ClusterConfig, node string, on bool) powerResult {
	refuse := func(reason string, err error) powerResult {
		return powerResult{code: http.StatusConflict, reason: reason, err: err}
	}
	serial := cl.IPMI.Nodes[node].Serial
	if serial == "" {
		return refuse("not_confirmed", errIPMIUnconfirm)
	}
	// Until the command, the request must still have someone waiting for it: a slow cluster or BMC must never turn a
	// click abandoned minutes ago into a power cut.
	ctx, cancel := context.WithDeadline(parent, start.Add(ipmiCommandWindow))
	defer cancel()
	t, err := s.target(ctx, cl.IPMI, node)
	if err != nil {
		return powerFailure(err)
	}
	id, err := s.ctl.Identity(ctx, t)
	if err != nil {
		return powerFailure(err)
	}
	if id.Serial != serial {
		log.Printf("ipmi: REFUSED power command for %s (cluster %d): the BMC answers with another serial number", node, idx)
		return refuse("identity_changed", errIPMIIdentity)
	}
	now, err := s.ctl.Power(ctx, t)
	if err != nil {
		return powerFailure(err)
	}
	switch {
	case now.On && on:
		return refuse("already_on", errors.New("il nodo è già acceso"))
	case !now.On && !on:
		return refuse("already_off", errors.New("il nodo è già spento"))
	}
	command, word := s.ctl.PowerOff, "off (forced)"
	if on {
		command, word = s.ctl.PowerOn, "on"
	}
	if ctx.Err() != nil {
		return refuse("expired", errIPMIExpired)
	}
	log.Printf("ipmi: power %s: node %s, cluster %d (%s)", word, node, idx, cl.Label)
	// From here a closed browser must not interrupt the command halfway.
	ctx, cancelCommand := context.WithTimeout(context.WithoutCancel(parent), time.Minute)
	defer cancelCommand()
	defer s.forget(idx, node)
	err = command(ctx, t)
	s.forget(idx, node)
	if err != nil {
		log.Printf("ipmi: power %s: node %s: %v", word, node, err)
		return powerFailure(err)
	}
	return powerResult{reached: s.waitPower(ctx, t, on)}
}

// waitPower re-reads the state until it is the wanted one. false = accepted, but not seen yet.
func (s *ipmiService) waitPower(ctx context.Context, t ipmi.Target, on bool) bool {
	ctx, cancel := context.WithTimeout(ctx, s.pollMax)
	defer cancel()
	for {
		if p, err := s.ctl.Power(ctx, t); err == nil && p.On == on {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(s.pollStep):
		}
	}
}
