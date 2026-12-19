// Package release defines the signed Windows x64 release format.
package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const (
	Version   = "2.0.10"
	PublicKey = "0acb0a1c289c423b7e2a96e41bef1750b2b9a624abf30478d7d2837f0a16c5cb"
	Product   = "空频 Airlink"
)

type Manifest struct {
	Version     string `json:"version"`
	ArchiveHash string `json:"sha256"`
	ExeHash     string `json:"exeSha256"`
	Signature   string `json:"signature"`
}

func (m Manifest) ArchiveName() string  { return "Airlink-windows-x64-v" + m.Version + ".zip" }
func (m Manifest) ManifestName() string { return "Airlink-update-v" + m.Version + ".json" }
func (m Manifest) ExeName() string      { return Product + " v" + m.Version + ".exe" }

func (m Manifest) Payload() []byte {
	return []byte(fmt.Sprintf("mochenHG/Airlink/windows-x64\n%s\n%s\n%s\n", m.Version, m.ArchiveHash, m.ExeHash))
}

func (m Manifest) Verify(key string) error {
	pub, err := hex.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid update verification key")
	}
	for _, digest := range []string{m.ArchiveHash, m.ExeHash} {
		if raw, e := hex.DecodeString(digest); e != nil || len(raw) != sha256.Size {
			return errors.New("invalid release digest")
		}
	}
	sig, err := hex.DecodeString(m.Signature)
	if err != nil || !ed25519.Verify(pub, m.Payload(), sig) {
		return errors.New("invalid release signature")
	}
	return nil
}

func FileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Accept only stable, canonical three-component version numbers. Never use
// an arbitrary server-controlled path, URL or filename.
func Newer(version, current string) (bool, error) {
	next, previous := strings.Split(version, "."), strings.Split(current, ".")
	bad := errors.New("invalid release version")
	if len(next) != 3 || len(previous) != 3 {
		return false, bad
	}
	cmp := 0
	for i := range next {
		a, e := strconv.ParseUint(next[i], 10, 31)
		b, f := strconv.ParseUint(previous[i], 10, 31)
		if e != nil || f != nil || strconv.FormatUint(a, 10) != next[i] || strconv.FormatUint(b, 10) != previous[i] {
			return false, bad
		}
		if cmp == 0 {
			cmp = int(a) - int(b)
		}
	}
	return cmp > 0, nil
}
