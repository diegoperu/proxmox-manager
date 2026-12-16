package config

import (
	"errors"
	"fmt"
	"regexp"

	"proxmox-manager/internal/ipmi"
)

// IPMICredential is one BMC account. PasswordEnc is sealed with a key derived from auth.key and bound to
// SecretID, so it can be neither read from a copy of this file nor moved to another entry (D189).
type IPMICredential struct {
	User        string `json:"user"`
	PasswordEnc string `json:"password_enc"`
	SecretID    string `json:"secret_id"`
}

// IPMINode is the BMC of one node. Serial is the serial number an administrator read on the node itself;
// while it is empty the BMC can only be read, never switched (D201).
type IPMINode struct {
	Address    string          `json:"address"`
	Serial     string          `json:"serial,omitempty"`
	Credential *IPMICredential `json:"credential,omitempty"` // exception to the cluster credential (D190)
}

// IPMISettings of one cluster.
type IPMISettings struct {
	Credential *IPMICredential     `json:"credential,omitempty"`
	Nodes      map[string]IPMINode `json:"nodes"`
}

// MaxIPMINodes per cluster.
const MaxIPMINodes = 64

var (
	ErrIPMIChanged = errors.New("il cluster è cambiato durante la verifica: ricarica e riprova")

	ipmiNodePattern   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	ipmiSecretPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	ipmiSealedPattern = regexp.MustCompile(`^[A-Za-z0-9+/]{38,64}={0,2}$`)
)

// CredentialFor returns the account used for a node, nil when there is none.
func (s *IPMISettings) CredentialFor(node string) *IPMICredential {
	if s == nil {
		return nil
	}
	if n, ok := s.Nodes[node]; ok && n.Credential != nil {
		return n.Credential
	}
	return s.Credential
}

func validIPMICredential(c *IPMICredential) error {
	if c == nil {
		return nil
	}
	if !ipmi.ValidUser(c.User) {
		return ipmi.ErrBadUser
	}
	if !ipmiSecretPattern.MatchString(c.SecretID) || !ipmiSealedPattern.MatchString(c.PasswordEnc) {
		return errors.New("password cifrata del BMC non valida")
	}
	return nil
}

// ValidIPMISettings checks stored settings; nil means "not configured".
func ValidIPMISettings(s *IPMISettings) error {
	if s == nil {
		return nil
	}
	if len(s.Nodes) > MaxIPMINodes {
		return fmt.Errorf("troppi nodi con IPMI (massimo %d)", MaxIPMINodes)
	}
	if err := validIPMICredential(s.Credential); err != nil {
		return err
	}
	addresses, serials := map[string]string{}, map[string]string{}
	for name, n := range s.Nodes {
		switch {
		case !ipmiNodePattern.MatchString(name):
			return errors.New("nome di nodo non valido nelle impostazioni IPMI")
		case !ipmi.ValidAddress(n.Address):
			return fmt.Errorf("%s: %w", name, ipmi.ErrBadAddress)
		case n.Serial != "" && ipmi.NormalizeSerial(n.Serial) != n.Serial:
			return fmt.Errorf("%s: numero di serie non valido", name)
		case s.CredentialFor(name) == nil:
			return fmt.Errorf("%s: manca l'utente del BMC", name)
		}
		if err := validIPMICredential(n.Credential); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if other, dup := addresses[n.Address]; dup {
			return fmt.Errorf("%s e %s hanno lo stesso indirizzo BMC", min(name, other), max(name, other))
		}
		if other, dup := serials[n.Serial]; dup && n.Serial != "" {
			return fmt.Errorf("%s e %s hanno lo stesso numero di serie", min(name, other), max(name, other))
		}
		addresses[n.Address], serials[n.Serial] = name, name
	}
	return nil
}

func copyIPMICredential(c *IPMICredential) *IPMICredential {
	if c == nil {
		return nil
	}
	v := *c
	return &v
}

func copyIPMI(s *IPMISettings) *IPMISettings {
	if s == nil {
		return nil
	}
	c := &IPMISettings{Credential: copyIPMICredential(s.Credential), Nodes: make(map[string]IPMINode, len(s.Nodes))}
	for k, n := range s.Nodes {
		n.Credential = copyIPMICredential(n.Credential)
		c.Nodes[k] = n
	}
	return c
}

// SetIPMISettings replaces the BMC settings of a cluster. url is the cluster the caller checked: the check of the
// BMCs takes seconds, and meanwhile the list of clusters may have changed under the same index.
func SetIPMISettings(idx int, url string, s *IPMISettings) error {
	s = copyIPMI(s)
	if err := ValidIPMISettings(s); err != nil {
		return err
	}
	if s != nil && len(s.Nodes) == 0 && s.Credential == nil {
		s = nil
	}
	mu.Lock()
	defer mu.Unlock()
	if idx < 0 || idx >= len(current.Clusters) || current.Clusters[idx].URL != url {
		return ErrIPMIChanged
	}
	old := current.Clusters[idx].IPMI
	current.Clusters[idx].IPMI = s
	if err := save(); err != nil {
		current.Clusters[idx].IPMI = old
		return err
	}
	return nil
}
