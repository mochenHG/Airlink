// Command signupdate signs an Airlink release on the maintainer's Windows PC.
// The signing seed stays outside the checkout, encrypted for the current user.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"wt-overlay/internal/release"
)

func protect(data []byte, encrypt bool) []byte {
	if len(data) == 0 {
		log.Fatal("empty key file")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	var err error
	if encrypt {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		log.Fatal(err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
}

func digest(path string) string {
	v, err := release.FileHash(path)
	if err != nil {
		log.Fatal(err)
	}
	return v
}

func main() {
	initKey := flag.Bool("init", false, "Create a new signing identity for a new distribution")
	keyPath := flag.String("key", "", "Absolute path to the external Windows-protected seed")
	dir := flag.String("dir", "", "Release directory")
	exe := flag.String("exe", "", "Packaged executable")
	flag.Parse()
	if !filepath.IsAbs(*keyPath) {
		log.Fatal("provide an absolute -key path outside the repository")
	}
	if *initKey {
		pub, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			log.Fatal(err)
		}
		protected := protect(private.Seed(), true)
		f, err := os.OpenFile(*keyPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			log.Fatal(err)
		}
		if _, err = f.Write(protected); err != nil {
			log.Fatal(err)
		}
		if err = f.Close(); err != nil {
			log.Fatal(err)
		}
		fmt.Println(hex.EncodeToString(pub))
		return
	}
	if *dir == "" || *exe == "" {
		log.Fatal("provide -dir and -exe")
	}
	blob, err := os.ReadFile(*keyPath)
	if err != nil {
		log.Fatal(err)
	}
	seed := protect(blob, false)
	if len(seed) != ed25519.SeedSize {
		log.Fatal("invalid signing seed")
	}
	m := release.Manifest{Version: release.Version, ExeHash: digest(*exe)}
	m.ArchiveHash = digest(filepath.Join(*dir, m.ArchiveName()))
	m.Signature = hex.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), m.Payload()))
	if err = m.Verify(release.PublicKey); err != nil {
		log.Fatal(err)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(*dir, m.ManifestName()), append(data, '\n'), 0644); err != nil {
		log.Fatal(err)
	}
}
