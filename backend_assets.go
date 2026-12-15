package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	modelFilename       = "Hy-MT2-1.8B-Q4_K_M.gguf"
	modelBytes    int64 = 1133080448
	llamaZIP            = "llama-b10686-bin-win-cpu-x64.zip"
	ocrSource           = "https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/"
)

type assetFile struct {
	path    string
	size    int64
	digest  string
	mirrors []string
}

var modelAsset = assetFile{filepath.Join("models", modelFilename), modelBytes,
	"dc5f44fcf1fa496ee7ad725982c0c8c553a4de00259b53af84c4b89fb0c06699",
	[]string{"https://modelscope.cn/models/Tencent-Hunyuan/Hy-MT2-1.8B-GGUF/resolve/master/" + modelFilename,
		"https://hf-mirror.com/tencent/Hy-MT2-1.8B-GGUF/resolve/main/" + modelFilename}}
var runtimeAsset = assetFile{llamaZIP, 18130926, "a1317a1045969500cd04a8c16b5ed2959538cb15d4e249e1f90b530633a11007",
	[]string{"https://github.com/ggml-org/llama.cpp/releases/download/b10686/" + llamaZIP}}

func ocrAsset(remote, digest string) assetFile {
	return assetFile{filepath.Join("ocr", filepath.Base(remote)), 0, digest, []string{ocrSource + remote}}
}

var ocrAssets = []assetFile{
	ocrAsset("onnx/PP-OCRv6/det/PP-OCRv6_det_small.onnx", "090f04abcd9d9a7498bc4ebf677e4cb9bdce1fe4197ddb7e529f1ef44e1ff94f"),
	ocrAsset("onnx/PP-OCRv5/cls/ch_PP-LCNet_x0_25_textline_ori_cls_mobile.onnx", "54379ae5174d026780215fc748a7f31910dee36818e63d49e17dc598ecc82df7"),
	ocrAsset("onnx/PP-OCRv6/rec/PP-OCRv6_rec_small.onnx", "6f327246b50388f3c176ae304bd95767ea6dc0c9ae92153ef8cbe210b3c14884"),
	ocrAsset("paddle/PP-OCRv6/rec/PP-OCRv6_rec_small/ppocrv6_dict.txt", "b5f2bfe2bdd9448429e3e82b51c789775d9b42f2403d082b00662eb77e401c5d"),
	ocrAsset("onnx/PP-OCRv5/rec/eslav_PP-OCRv5_rec_mobile.onnx", "08705d6721849b1347d26187f15a5e362c431963a2a62bfff4feac578c489aab"),
	ocrAsset("paddle/PP-OCRv5/rec/eslav_PP-OCRv5_rec_mobile/ppocrv5_eslav_dict.txt", "3e95f1581557162870cacdba5af91a4c6be2890710d395b0c3c7578e7ee5e6eb"),
	ocrAsset("onnx/PP-OCRv5/rec/korean_PP-OCRv5_rec_mobile.onnx", "cd6e2ea50f6943ca7271eb8c56a877a5a90720b7047fe9c41a2e541a25773c9b"),
	ocrAsset("paddle/PP-OCRv5/rec/korean_PP-OCRv5_rec_mobile/ppocrv5_korean_dict.txt", "a88071c68c01707489baa79ebe0405b7beb5cca229f4fc94cc3ef992328802d7"),
}

func serverPath(dir string) string { return findLlama(filepath.Join(dir, "runtime")) }
func findLlama(root string) string {
	var server string
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && strings.EqualFold(d.Name(), "llama-server.exe") {
			server = path
			return fs.SkipAll
		}
		return nil
	})
	return server
}
func assetExists(path string, size int64) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0 && (size == 0 || size == info.Size())
}

func (b *Backend) Ready() bool {
	if !assetExists(filepath.Join(b.dir, modelAsset.path), modelBytes) || serverPath(b.dir) == "" {
		return false
	}
	for _, file := range ocrAssets {
		if !assetExists(filepath.Join(b.dir, file.path), 0) {
			return false
		}
	}
	return true
}

type assetProgress func(string, int64, int64)

var installGate = make(chan struct{}, 1)
var assetHTTP = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment,
	DialContext:         (&net.Dialer{Timeout: 20 * time.Second}).DialContext,
	TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: 45 * time.Second, IdleConnTimeout: 90 * time.Second}}

func (b *Backend) Download(ctx context.Context, progress func(string, int64, int64)) error {
	ctx, cancel := b.operation(ctx)
	defer cancel()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case installGate <- struct{}{}:
	}
	defer func() { <-installGate }()
	if serverPath(b.dir) == "" {
		archive := filepath.Join(b.dir, llamaZIP)
		if err := b.fetchAsset(ctx, runtimeAsset, progress); err != nil {
			return err
		}
		if err := extractRuntime(ctx, b.dir, archive); err != nil {
			return err
		}
		os.Remove(archive)
	}
	for _, file := range ocrAssets {
		if err := b.fetchAsset(ctx, file, progress); err != nil {
			return err
		}
	}
	if !assetExists(filepath.Join(b.dir, modelAsset.path), modelBytes) {
		return b.fetchAsset(ctx, modelAsset, progress)
	}
	return ctx.Err()
}

func extractRuntime(ctx context.Context, dir, archive string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	temp, err := os.MkdirTemp(dir, "llama-stage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	for _, entry := range z.File {
		if err = ctx.Err(); err != nil {
			return err
		}
		name := filepath.FromSlash(entry.Name)
		if !filepath.IsLocal(name) || entry.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("invalid archive path %q", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		path := filepath.Join(temp, name)
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		in, err := entry.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		in.Close()
		closeErr := out.Close()
		if err = errors.Join(copyErr, closeErr); err != nil {
			return err
		}
	}
	if findLlama(temp) == "" {
		return errors.New("missing llama-server.exe")
	}
	dest := filepath.Join(dir, "runtime", "b10686")
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	// Preserve incomplete older directories when recovering an interrupted installation.
	if _, err = os.Stat(dest); err == nil {
		dest += "-" + filepath.Base(temp)
	}
	return os.Rename(temp, dest)
}

func validAsset(ctx context.Context, path, digest string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 256<<10)
	for ctx.Err() == nil {
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			return hex.EncodeToString(h.Sum(nil)) == digest
		}
		if err != nil {
			return false
		}
	}
	return false
}

func (b *Backend) fetchAsset(ctx context.Context, file assetFile, progress assetProgress) error {
	path := filepath.Join(b.dir, file.path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if assetExists(path, file.size) && validAsset(ctx, path, file.digest) {
		return nil
	}
	part := path + ".part"
	var last error
	for _, url := range file.mirrors {
		if err := ctx.Err(); err != nil {
			return err
		}
		var offset int64
		if info, err := os.Stat(part); err == nil {
			offset = info.Size()
		}
		if file.size > 0 && offset > file.size {
			offset = 0
		}
		if offset == 0 || offset != file.size {
			last = transferAsset(ctx, url, part, offset, file.size, progress)
			if last != nil {
				continue
			}
		}
		valid := validAsset(ctx, part, file.digest)
		if err := ctx.Err(); err != nil {
			return err
		}
		if !valid {
			os.Remove(part)
			last = errors.New(b.localize("文件校验失败，请重试", "Checksum mismatch. Please retry."))
			continue
		}
		return os.Rename(part, path)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%s: %w", file.path, last)
}

func transferAsset(ctx context.Context, url, part string, offset, total int64, progress assetProgress) error {
	for {
		start := offset
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept-Encoding", "identity")
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}
		resp, err := assetHTTP.Do(req)
		if err != nil {
			return err
		}
		var end int64
		switch resp.StatusCode {
		case http.StatusRequestedRangeNotSatisfiable:
			resp.Body.Close()
			if offset > 0 && resp.Header.Get("Content-Range") == fmt.Sprintf("bytes */%d", offset) && (total == 0 || total == offset) {
				return nil
			}
			if offset > 0 {
				offset = 0
				continue
			}
			return errors.New(resp.Status)
		case http.StatusPartialContent:
			var from, to, size int64
			_, err = fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes %d-%d/%d", &from, &to, &size)
			if err != nil || from != offset || to < from || to >= size || total > 0 && total != size {
				resp.Body.Close()
				return errors.New("invalid Content-Range")
			}
			total, end = size, to+1
		case http.StatusOK:
			if total > 0 && resp.ContentLength >= 0 && total != resp.ContentLength {
				resp.Body.Close()
				return errors.New("unexpected Content-Length")
			}
			if total == 0 {
				total = max(0, resp.ContentLength)
			}
			offset, end = 0, total
		default:
			resp.Body.Close()
			return errors.New(resp.Status)
		}
		offset, err = appendAsset(ctx, resp.Body, part, offset, end, total, progress)
		resp.Body.Close()
		if err != nil {
			return err
		}
		if total == 0 || offset == total {
			return nil
		}
		if offset <= start {
			return io.ErrNoProgress
		}
	}
}

func appendAsset(ctx context.Context, src io.ReadCloser, part string, offset, end, total int64, progress assetProgress) (int64, error) {
	mode := os.O_WRONLY | os.O_CREATE
	if offset == 0 {
		mode |= os.O_TRUNC
	} else {
		mode |= os.O_APPEND
	}
	f, err := os.OpenFile(part, mode, 0600)
	if err != nil {
		return offset, err
	}
	defer f.Close()
	name := strings.TrimSuffix(filepath.Base(part), ".part")
	if progress != nil {
		progress(name, offset, total)
	}
	var last time.Time
	idle := time.AfterFunc(45*time.Second, func() { src.Close() })
	defer idle.Stop()
	buf := make([]byte, 128<<10)
	for {
		if ctx.Err() != nil {
			return offset, ctx.Err()
		}
		n, readErr := src.Read(buf)
		idle.Reset(45 * time.Second)
		if n > 0 {
			if end > 0 && offset+int64(n) > end {
				return offset, errors.New("download exceeds expected size")
			}
			written, err := f.Write(buf[:n])
			if err != nil {
				return offset, err
			}
			offset += int64(written)
			if progress != nil && time.Since(last) >= 150*time.Millisecond {
				progress(name, offset, total)
				last = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return offset, readErr
		}
	}
	if end > 0 && offset != end {
		return offset, io.ErrUnexpectedEOF
	}
	if progress != nil {
		progress(name, offset, max(total, offset))
	}
	return offset, f.Sync()
}
