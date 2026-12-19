package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"wt-overlay/internal/release"
)

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func updateDigest(p []byte) string { return fmt.Sprintf("%x", sha256.Sum256(p)) }

func TestSignedRelease(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const latest = "2.10.0"
	for _, which := range []string{"valid", "equal", "older", "preview", "foreign", "bad signature", "wrong tag", "bad zip", "bad exe", "duplicate", "missing", "oversize header", "cancel"} {
		t.Run(which, func(t *testing.T) {
			exe := []byte("MZ: synthetic program data")
			m := release.Manifest{Version: latest, ExeHash: updateDigest(exe)}
			var archive bytes.Buffer
			z := zip.NewWriter(&archive)
			add := func(name string, content []byte) {
				w, e := z.Create(name)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = w.Write(content); e != nil {
					t.Fatal(e)
				}
			}
			if which != "missing" {
				add(m.ExeName(), exe)
			}
			if which == "duplicate" {
				add(m.ExeName(), exe)
			}
			add("local/settings.json", []byte("must not be extracted"))
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			m.ArchiveHash = updateDigest(archive.Bytes())
			if which == "bad exe" {
				m.ExeHash = updateDigest(nil)
			}
			if which == "wrong tag" {
				m.Version = "3.0.0"
			}
			m.Signature = hex.EncodeToString(ed25519.Sign(priv, m.Payload()))
			if which == "bad signature" {
				m.ExeHash = updateDigest([]byte("modified"))
			}
			raw, _ := json.Marshal(m)
			if which == "bad zip" {
				archive.WriteByte(1)
			}
			calls := 0
			client := &http.Client{CheckRedirect: allowReleaseRedirect, Transport: updateTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.Header.Get("Authorization") != "" {
					t.Fatal("unexpected request")
				}
				var data []byte
				resp := &http.Response{StatusCode: 200, Header: make(http.Header), Request: r}
				switch r.URL.String() {
				case releaseRoot + "latest":
					loc := releaseRoot + "tag/v" + latest
					if which == "foreign" {
						loc = "https://example.invalid/tag/v2.10.0"
					}
					if which == "preview" {
						loc += "-beta"
					}
					if which == "cancel" {
						return nil, fmt.Errorf("offline")
					}
					resp.Header.Set("Location", loc)
					resp.StatusCode = 302
				case releaseRoot + "download/v2.10.0/Airlink-update-v2.10.0.json":
					data = raw
				case releaseRoot + "download/v2.10.0/Airlink-windows-x64-v2.10.0.zip":
					data = archive.Bytes()
					if which == "oversize header" {
						resp.ContentLength = maxPackage + 1
					}
				default:
					t.Fatalf("unexpected URL %s", r.URL)
				}
				resp.Body = io.NopCloser(bytes.NewReader(data))
				return resp, nil
			})}
			current := "2.9.10"
			if which == "equal" {
				current = latest
			}
			if which == "older" {
				current = "3.0.0"
			}
			u, err := fetchUpdate(t.Context(), client, current, hex.EncodeToString(pub))
			switch which {
			case "valid":
				if err != nil || u == nil || !bytes.Equal(exe, u.program) || calls != 3 {
					t.Fatal(err, calls)
				}
			case "equal", "older":
				if u != nil || err != nil || calls != 1 {
					t.Fatal(err, calls)
				}
			default:
				if u != nil || err == nil {
					t.Fatal("untrusted package accepted")
				}
				if (which == "bad signature" || which == "wrong tag") && calls > 2 {
					t.Fatal("downloaded ZIP without trusting manifest")
				}
			}
		})
	}
}

func TestUpdateGuards(t *testing.T) {
	for _, version := range []string{"v1.0.0", "2.00.0", "3.0.0/..", "2.0", "2.0.9-beta", "3.0.1?download", "3.0.1.exe"} {
		if _, err := release.Newer(version, release.Version); err == nil {
			t.Fatal(version)
		}
	}
	for _, target := range []string{"https://example.invalid/foo", "http://github.com/path", "https://github.com.fake/path", "https://github.com@localhost/file"} {
		u, _ := url.Parse(target)
		if allowReleaseRedirect(&http.Request{URL: u}, nil) == nil {
			t.Fatal("redirect", target)
		}
	}
	dir := t.TempDir()
	profile := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(profile, []byte("{\"ui\":{\"language\":\"en\"}}"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := loadSettings(profile)
	if err != nil || !s.UI.AutoUpdate {
		t.Fatal("default", err)
	}
	s.UI.AutoUpdate = false
	if err := saveSettings(profile, s); err != nil {
		t.Fatal(err)
	}
	s, err = loadSettings(profile)
	if err != nil || s.UI.AutoUpdate {
		t.Fatal("preference not saved")
	}
	b := NewBackend(s, dir)
	defer b.Close()
	a := desktop{backend: b}
	if !a.updateIdle() {
		t.Fatal("idle")
	}
	a.panel.visible = true
	if a.updateIdle() {
		t.Fatal("settings visible")
	}
	a.panel.visible = false
	a.input.window = 1
	if a.updateIdle() {
		t.Fatal("input visible")
	}
	a.input.window = 0
	a.hud.open = true
	if a.updateIdle() {
		t.Fatal("overlay visible")
	}
	a.hud.open = false
	b.snapshot.Pending = true
	if a.updateIdle() {
		t.Fatal("pending messages")
	}
}

func TestUpdateRollback(t *testing.T) {
	for _, mode := range []string{"success", "launch failure", "tampered staging", "already exists"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			current := filepath.Join(dir, "Airlink v2.0.7.exe")
			stage, err := os.MkdirTemp(dir, stagePrefix)
			if err != nil {
				t.Fatal(err)
			}
			old, next := []byte("old build"), []byte("next build")
			s := stagedUpdate{dir: stage, manifest: release.Manifest{Version: "2.0.8", ExeHash: updateDigest(next)}}
			dest := filepath.Join(dir, s.manifest.ExeName())
			put := func(p string, data []byte) {
				if err := os.WriteFile(p, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			check := func(p string, want []byte) {
				if data, e := os.ReadFile(p); e != nil || !bytes.Equal(data, want) {
					t.Fatal(p, e)
				}
			}
			put(current, old)
			put(s.candidate(), next)
			if mode == "tampered staging" {
				put(s.candidate(), []byte("changed"))
			}
			if mode == "already exists" {
				put(dest, []byte("user file"))
			}
			err = s.swap(current, func(path, folder, ver string) bool {
				if path != dest || folder != filepath.Base(stage) || ver != s.manifest.Version {
					t.Fatal("handoff")
				}
				if mode != "success" && mode != "launch failure" {
					t.Fatal("unexpected launch")
				}
				return mode == "success"
			})
			if mode == "success" {
				if err != nil {
					t.Fatal(err)
				}
				check(dest, next)
				check(s.previous(), old)
			} else {
				if err == nil {
					t.Fatal("must fail")
				}
				check(current, old)
				if mode == "already exists" {
					check(dest, []byte("user file"))
				}
			}
		})
	}
}

func TestReleaseMetadata(t *testing.T) {
	m := release.Manifest{Version: release.Version}
	data, err := os.ReadFile("winres/winres.json")
	if err != nil || !bytes.Contains(data, []byte(m.ExeName())) || m.ExeName() != appName+".exe" || !strings.Contains(dashboard, "<title>"+appName+"</title>") {
		t.Fatal("version resources out of sync", err)
	}
}
