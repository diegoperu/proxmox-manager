// Package secretbox encrypts small secrets at rest (TOTP secrets, BMC passwords) with AES-256-GCM and one key
// file, so a copy of the database or of config.json alone does not reveal them.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
)

const keyFileLen = 32

// Box seals and opens secrets with one key.
type Box struct{ aead cipher.AEAD }

// LoadOrCreateKey reads the key file or creates it (O_EXCL, 0600) when it does not exist.
// An existing file that is a link, has a wrong size or is readable by group or others is refused.
func LoadOrCreateKey(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, keyFileLen)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("impossibile creare la chiave dei segreti: %w", err)
		}
		_, werr := f.Write(key)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(path)
			return nil, werr
		}
		return key, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("la chiave dei segreti deve essere un file normale, non un link")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("la chiave dei segreti è leggibile da gruppo o altri: chmod 600")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	key, err := io.ReadAll(io.LimitReader(f, keyFileLen+1))
	if err != nil {
		return nil, err
	}
	if len(key) != keyFileLen {
		return nil, errors.New("la chiave dei segreti ha una lunghezza sbagliata")
	}
	return key, nil
}

// Derive returns an independent key for one purpose (HKDF-SHA256), so different features never share a key.
func Derive(key []byte, purpose string) ([]byte, error) {
	if len(key) != keyFileLen || purpose == "" {
		return nil, errors.New("derivazione della chiave non valida")
	}
	return hkdf.Key(sha256.New, key, nil, purpose, keyFileLen)
}

// New returns a box for a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != keyFileLen {
		return nil, errors.New("la chiave dei segreti ha una lunghezza sbagliata")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead}, nil
}

// Seal encrypts plain; aad binds the ciphertext to its owner, so two stored secrets cannot be swapped.
func (s *Box) Seal(plain []byte, aad string) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return s.aead.Seal(nonce, nonce, plain, []byte(aad)), nil
}

// Open decrypts a box made by Seal with the same key and aad.
func (s *Box) Open(box []byte, aad string) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(box) < n+s.aead.Overhead() {
		return nil, errors.New("segreto cifrato non valido")
	}
	return s.aead.Open(nil, box[:n], box[n:], []byte(aad))
}
