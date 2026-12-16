package secretbox

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestKeyFileAndSealer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "k")
	key, err := LoadOrCreateKey(path)
	if err != nil || len(key) != 32 {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	again, err := LoadOrCreateKey(path)
	if err != nil || string(again) != string(key) {
		t.Fatal("key not stable across loads")
	}
	s, _ := New(key)
	box, _ := s.Seal([]byte("secret"), "mario")
	if plain, err := s.Open(box, "mario"); err != nil || string(plain) != "secret" {
		t.Fatal("round trip")
	}
	if _, err := s.Open(box, "luigi"); err == nil {
		t.Fatal("ciphertext of another user accepted")
	}
	box[len(box)-1] ^= 1
	if _, err := s.Open(box, "mario"); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	os.Chmod(path, 0o640)
	if _, err := LoadOrCreateKey(path); err == nil {
		t.Fatal("group-readable key accepted")
	}
	os.Chmod(path, 0o600)
	link := filepath.Join(dir, "l")
	os.Symlink(path, link)
	if _, err := LoadOrCreateKey(link); err == nil {
		t.Fatal("symlinked key accepted")
	}
	short := filepath.Join(dir, "s")
	os.WriteFile(short, []byte("short"), 0o600)
	if _, err := LoadOrCreateKey(short); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestDerive(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	a, err := Derive(key, "a")
	if err != nil || len(a) != 32 {
		t.Fatal(err)
	}
	again, _ := Derive(key, "a")
	b, _ := Derive(key, "b")
	if !bytes.Equal(a, again) || bytes.Equal(a, b) || bytes.Equal(a, key) {
		t.Fatal("derived keys must be stable, distinct per purpose and different from the master key")
	}
	boxA, _ := New(a)
	boxB, _ := New(b)
	sealed, _ := boxA.Seal([]byte("x"), "id")
	if _, err := boxB.Open(sealed, "id"); err == nil {
		t.Fatal("a key of another purpose opened the box")
	}
	if _, err := Derive(key[:16], "a"); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := Derive(key, ""); err == nil {
		t.Fatal("empty purpose accepted")
	}
	if _, err := New(key[:16]); err == nil {
		t.Fatal("AES-128 key accepted")
	}
}
