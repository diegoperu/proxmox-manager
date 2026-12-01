package config

import "errors"

// Login logo (custom branding of the login page): how it is shown. The image lives in internal/branding.
const (
	LogoBeside  = "beside"  // next to the ProxmoxManager name
	LogoReplace = "replace" // instead of the name
)

type LoginLogo struct {
	Mode    string `json:"mode"`
	Version int64  `json:"version"` // changes at every upload: cache busting for the image URL
}

var ErrLogoMode = errors.New("modalità del logo non valida (accanto al nome o al posto del nome)")

// ValidLogoMode reports whether m is one of the two ways of showing the logo.
func ValidLogoMode(m string) bool { return m == LogoBeside || m == LogoReplace }

// GetLoginLogo returns a copy of the setting (nil = no custom logo).
func GetLoginLogo() *LoginLogo {
	mu.RLock()
	defer mu.RUnlock()
	if current.LoginLogo == nil {
		return nil
	}
	v := *current.LoginLogo
	return &v
}

// SetLoginLogo stores the setting (nil clears it); on a write error the previous value is restored.
func SetLoginLogo(l *LoginLogo) error {
	if l != nil && (!ValidLogoMode(l.Mode) || l.Version <= 0) {
		return ErrLogoMode
	}
	mu.Lock()
	defer mu.Unlock()
	prev := current.LoginLogo
	if l == nil {
		current.LoginLogo = nil
	} else {
		v := *l
		current.LoginLogo = &v
	}
	if err := save(); err != nil {
		current.LoginLogo = prev
		return err
	}
	return nil
}
