package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"wt-overlay/internal/release"
)

const (
	releaseRoot = "https://github.com/mochenHG/Airlink/releases/"
	maxPackage  = 48 << 20
	maxProgram  = 96 << 20
)

func allowReleaseRedirect(req *http.Request, via []*http.Request) error {
	if len(via) < 6 && req.URL.Scheme == "https" && req.URL.User == nil && req.URL.Port() == "" {
		switch strings.ToLower(req.URL.Hostname()) {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("untrusted release redirect")
}

var updateClient = &http.Client{CheckRedirect: allowReleaseRedirect, Timeout: 3 * time.Minute}

func fetchRelease(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Airlink/"+release.Version)
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("release asset too large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("release download exceeded limit")
	}
	return data, nil
}

func digestMatches(data []byte, want string) bool {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == want
}

type verifiedUpdate struct {
	manifest release.Manifest
	program  []byte
}

// Read GitHub's Latest redirect without downloading a web page or using a
// personal access token. Only a canonical stable tag can select the manifest.
func latestVersion(ctx context.Context, client *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseRoot+"latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Airlink/"+release.Version)
	req.Header.Set("Cache-Control", "no-cache")
	probe := *client
	probe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := probe.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	target, err := resp.Location()
	if err != nil || resp.StatusCode < 300 || resp.StatusCode >= 400 || !strings.HasPrefix(target.String(), releaseRoot+"tag/v") {
		return "", errors.New("invalid latest release redirect")
	}
	return strings.TrimPrefix(target.String(), releaseRoot+"tag/v"), nil
}

// The manifest cannot choose a host, archive path or destination filename.
// Never unpack arbitrary members from an update into the program directory.
func fetchUpdate(ctx context.Context, client *http.Client, current, key string) (*verifiedUpdate, error) {
	check, cancel := context.WithTimeout(ctx, 25*time.Second)
	version, err := latestVersion(check, client)
	cancel()
	if err != nil {
		return nil, err
	}
	newer, err := release.Newer(version, current)
	if err != nil || !newer {
		return nil, err
	}
	root := releaseRoot + "download/v" + version + "/"
	raw, err := fetchRelease(ctx, client, root+(release.Manifest{Version: version}).ManifestName(), 8192)
	if err != nil {
		return nil, err
	}
	var m release.Manifest
	if err = json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if err = m.Verify(key); err != nil {
		return nil, err
	}
	if m.Version != version {
		return nil, errors.New("manifest version does not match tag")
	}
	data, err := fetchRelease(ctx, client, root+m.ArchiveName(), maxPackage)
	if err != nil {
		return nil, err
	}
	if !digestMatches(data, m.ArchiveHash) {
		return nil, errors.New("archive checksum mismatch")
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var member *zip.File
	for _, f := range archive.File {
		if f.Name == m.ExeName() {
			if member != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > maxProgram {
				return nil, errors.New("invalid update executable")
			}
			member = f
		}
	}
	if member == nil {
		return nil, errors.New("missing update executable")
	}
	r, err := member.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	program, err := io.ReadAll(io.LimitReader(r, maxProgram+1))
	if err != nil {
		return nil, err
	}
	if len(program) > maxProgram || !bytes.HasPrefix(program, []byte("MZ")) || !digestMatches(program, m.ExeHash) {
		return nil, errors.New("program checksum mismatch")
	}
	return &verifiedUpdate{m, program}, nil
}
