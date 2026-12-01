package branding

import (
	"bytes"
	"encoding/base64"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngOf(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		img.Set(x, 0, color.NRGBA{200, 10, 10, 255})
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}

func dataURL(mime string, raw []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
}

func TestCleanAcceptsPNGAndJPEGAndReturnsAPNG(t *testing.T) {
	out, err := FromDataURL(dataURL("image/png", pngOf(64, 32)))
	if err != nil || !bytes.HasPrefix(out, pngMagic) {
		t.Fatalf("png: %v", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != 64 || cfg.Height != 32 {
		t.Fatalf("dims %v %v", cfg, err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	var jb bytes.Buffer
	jpeg.Encode(&jb, img, nil)
	out, err = FromDataURL(dataURL("image/jpeg", jb.Bytes()))
	if err != nil || !bytes.HasPrefix(out, pngMagic) {
		t.Fatalf("jpeg: %v", err)
	}
}

func TestCleanDropsMetadata(t *testing.T) {
	raw := pngOf(32, 32)
	// insert a valid tEXt chunk ("k" = "secret") before IEND, with its CRC
	chunk := func(kind string, data []byte) []byte {
		b := make([]byte, 0, len(data)+12)
		b = append(b, byte(len(data)>>24), byte(len(data)>>16), byte(len(data)>>8), byte(len(data)))
		body := append([]byte(kind), data...)
		b = append(b, body...)
		sum := crc32.ChecksumIEEE(body)
		return append(b, byte(sum>>24), byte(sum>>16), byte(sum>>8), byte(sum))
	}
	i := bytes.LastIndex(raw, []byte("IEND")) - 4
	withText := append(append(append([]byte{}, raw[:i]...), chunk("tEXt", []byte("k\x00secret"))...), raw[i:]...)
	if !bytes.Contains(withText, []byte("secret")) {
		t.Fatal("test setup")
	}
	out, err := Clean(withText)
	if err != nil {
		t.Fatalf("a PNG with a text chunk must still be accepted: %v", err)
	}
	if bytes.Contains(out, []byte("secret")) || bytes.Contains(out, []byte("tEXt")) {
		t.Fatal("metadata survived")
	}
}

func TestRejects(t *testing.T) {
	cases := map[string]string{
		"svg":                             dataURL("image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)),
		"gif mime":                        dataURL("image/gif", pngOf(32, 32)),
		"html as png":                     dataURL("image/png", []byte("<html><script>alert(1)</script></html>")),
		"text":                            "not a data url",
		"bad base64":                      "data:image/png;base64,@@@@",
		"empty":                           "data:image/png;base64,",
		"too small":                       dataURL("image/png", pngOf(8, 8)),
		"too many px":                     dataURL("image/png", pngOf(1700, 1700)),
		"jpeg magic on png mime but junk": dataURL("image/png", append([]byte{0xff, 0xd8, 0xff}, bytes.Repeat([]byte{1}, 100)...)),
		"truncated png":                   dataURL("image/png", pngOf(64, 64)[:60]),
	}
	for name, in := range cases {
		if _, err := FromDataURL(in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := FromDataURL("data:image/png;base64," + strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxUploadBytes)+4)); err != ErrTooBig {
		t.Errorf("oversized upload: %v", err)
	}
	if _, err := Clean(bytes.Repeat([]byte{0}, MaxUploadBytes+1)); err != ErrTooBig {
		t.Errorf("oversized raw: %v", err)
	}
}

func TestSaveLoadRemove(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	if _, err := Load(cfg); !os.IsNotExist(err) {
		t.Fatalf("missing: %v", err)
	}
	clean, _ := Clean(pngOf(32, 32))
	if err := Save(cfg, clean); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(filepath.Join(Dir(cfg), FileName))
	d, _ := os.Stat(Dir(cfg))
	if st.Mode().Perm() != 0o600 || d.Mode().Perm() != 0o700 {
		t.Errorf("modes %v %v", st.Mode().Perm(), d.Mode().Perm())
	}
	got, err := Load(cfg)
	if err != nil || !bytes.Equal(got, clean) {
		t.Fatalf("load: %v", err)
	}
	// a file replaced by hand with something that is not a PNG is never served
	os.WriteFile(filepath.Join(Dir(cfg), FileName), []byte("<svg onload=alert(1)>"), 0o600)
	if _, err := Load(cfg); err == nil {
		t.Error("non-PNG file served")
	}
	// a symlink in its place is not followed
	os.Remove(filepath.Join(Dir(cfg), FileName))
	os.Symlink("/etc/passwd", filepath.Join(Dir(cfg), FileName))
	if _, err := Load(cfg); err == nil {
		t.Error("symlink followed")
	}
	os.Remove(filepath.Join(Dir(cfg), FileName))
	if err := Remove(cfg); err != nil {
		t.Errorf("remove twice: %v", err)
	}
}
