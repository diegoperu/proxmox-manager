// Package branding handles the custom logo of the login page: an uploaded image is checked, decoded and
// re-encoded as a PNG (so metadata and anything unexpected are dropped) and stored next to config.json.
// Only raster formats (PNG, JPEG) are accepted: SVG could carry script, and the file is served to people who
// are not logged in yet.
package branding

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	_ "image/jpeg" // registers the JPEG decoder
)

const (
	MaxUploadBytes = 1 << 20 // decoded size of the uploaded file
	MaxPixels      = 1600 * 1600
	MaxSide        = 4000 // checked before decoding, so a huge canvas is never allocated
	MinSide        = 16
	MaxOutputBytes = 2 << 20
	FileName       = "login-logo.png"
)

var (
	ErrNotAnImage = errors.New("il file non è un'immagine PNG o JPEG valida")
	ErrTooBig     = errors.New("immagine troppo grande: al massimo 1 MB e 1600 × 1600 pixel")
	ErrTooSmall   = errors.New("immagine troppo piccola: almeno 16 pixel per lato")
)

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte{0xff, 0xd8, 0xff}
)

// FromDataURL decodes "data:image/png;base64,..." (or image/jpeg), validates the image and returns a clean PNG.
func FromDataURL(s string) ([]byte, error) {
	const prefixPNG, prefixJPEG = "data:image/png;base64,", "data:image/jpeg;base64,"
	var payload string
	switch {
	case strings.HasPrefix(s, prefixPNG):
		payload = s[len(prefixPNG):]
	case strings.HasPrefix(s, prefixJPEG):
		payload = s[len(prefixJPEG):]
	default:
		return nil, ErrNotAnImage
	}
	if len(payload) > base64.StdEncoding.EncodedLen(MaxUploadBytes) {
		return nil, ErrTooBig
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil {
		return nil, ErrNotAnImage
	}
	return Clean(raw)
}

// Clean validates raw PNG/JPEG bytes and re-encodes them as an opaque-safe PNG.
func Clean(raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > MaxUploadBytes {
		return nil, ErrTooBig
	}
	if !bytes.HasPrefix(raw, pngMagic) && !bytes.HasPrefix(raw, jpegMagic) {
		return nil, ErrNotAnImage
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrNotAnImage
	}
	if cfg.Width < MinSide || cfg.Height < MinSide {
		return nil, ErrTooSmall
	}
	if cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width*cfg.Height > MaxPixels {
		return nil, ErrTooBig
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, ErrNotAnImage
	}
	// redraw on a fresh RGBA canvas: nothing but pixels survives (palette, gamma, text chunks, ICC, EXIF)
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, out); err != nil {
		return nil, ErrNotAnImage
	}
	if buf.Len() > MaxOutputBytes {
		return nil, ErrTooBig
	}
	return buf.Bytes(), nil
}

// Dir is the folder of the stored logo, next to the configuration file.
func Dir(configPath string) string { return filepath.Join(filepath.Dir(configPath), "branding") }

// Save writes the logo atomically (0600 file in a 0700 folder).
func Save(configPath string, pngBytes []byte) error {
	dir := Dir(configPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".logo-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write(pngBytes); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, FileName))
}

// Load reads the stored logo (os.ErrNotExist when there is none). The file is re-checked: a file replaced by hand
// with something else is never served.
func Load(configPath string) ([]byte, error) {
	p := filepath.Join(Dir(configPath), FileName)
	st, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxOutputBytes {
		return nil, errors.New("file del logo non valido")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, pngMagic) {
		return nil, errors.New("file del logo non valido")
	}
	return data, nil
}

// Remove deletes the stored logo (a missing file is not an error).
func Remove(configPath string) error {
	err := os.Remove(filepath.Join(Dir(configPath), FileName))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
