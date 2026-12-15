package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type llamaProcess struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	job  windows.Handle
	done chan struct{}
}

func (b *Backend) localURL(path string) string {
	return "http://127.0.0.1:" + strconv.Itoa(b.settings.Local.Port) + path
}

func (b *Backend) healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.localURL("/health"), nil)
	if err != nil {
		return false
	}
	resp, err := b.localHTTP.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(string(body)), "ok") {
		return true
	}
	var health struct{ Status string }
	return json.Unmarshal(body, &health) == nil && strings.EqualFold(health.Status, "ok")
}

func (b *Backend) startServer(exe, model, logPath string) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	owned := false
	defer func() {
		if !owned {
			windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		return err
	}

	opts := b.settings.Local
	port := strconv.Itoa(opts.Port)
	args := []string{"--model", model, "--host", "127.0.0.1", "--port", port,
		"--ctx-size", strconv.Itoa(opts.ContextSize), "--log-file", logPath, "--no-webui"}
	if opts.Threads > 0 {
		args = append(args, "--threads", strconv.Itoa(opts.Threads))
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	for _, value := range os.Environ() {
		name, _, _ := strings.Cut(value, "=")
		name = strings.ToUpper(name)
		if strings.HasPrefix(name, "LLAMA_ARG_") || name == "LLAMA_API_KEY" || name == "LLAMA_SERVER_CHILD_MODE" || name == "LLAMA_SERVER_ROUTER_PORT" {
			continue
		}
		cmd.Env = append(cmd.Env, value)
	}
	// b10686 accepts a clean shutdown command on stdin in child mode.
	cmd.Env = append(cmd.Env, "LLAMA_SERVER_ROUTER_PORT="+port)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		return err
	}
	handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, handle)
		windows.CloseHandle(handle)
	}
	if err != nil {
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
		return err
	}
	owned = true
	child := &llamaProcess{cmd: cmd, in: in, job: job, done: make(chan struct{})}
	b.child = child
	go func() { cmd.Wait(); close(child.done) }()
	return nil
}

func (b *Backend) stopServer() {
	child := b.child
	if child == nil {
		return
	}
	b.child = nil
	select {
	case <-child.done:
	default:
		io.WriteString(child.in, "cmd_router_to_child:exit\n")
		select {
		case <-child.done:
		case <-time.After(1500 * time.Millisecond):
		}
	}
	child.in.Close()
	windows.CloseHandle(child.job)
	select {
	case <-child.done:
	case <-time.After(time.Second):
	}
}

func (b *Backend) ensureServer(ctx context.Context) error {
	if b.healthy(ctx) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if b.child != nil {
		select {
		case <-b.child.done:
			b.stopServer()
		default:
		}
	}
	logPath := filepath.Join(b.dir, "runtime", "llama-server.log")
	if b.child == nil {
		exe := serverPath(b.dir)
		model := filepath.Join(b.dir, "models", modelFilename)
		if exe == "" || !assetExists(model, modelBytes) {
			return errors.New(b.localize("请在设置中下载本地翻译资源。", "Download local translation files in Settings."))
		}
		if err := b.startServer(exe, model, logPath); err != nil {
			return fmt.Errorf("llama-server: %w (%s)", err, logPath)
		}
	}
	timeout, cancel := context.WithTimeout(ctx, 240*time.Second)
	defer cancel()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-timeout.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.stopServer()
			return fmt.Errorf("%s: %s", b.localize("等待本地模型超时，日志", "Model startup timed out. Log"), logPath)
		case <-b.child.done:
			code := b.child.cmd.ProcessState.ExitCode()
			b.stopServer()
			return fmt.Errorf("llama-server: %d (%s)", code, logPath)
		case <-ticker.C:
			if b.healthy(timeout) {
				return nil
			}
		}
	}
}

var errBadLocalResult = errors.New("unreliable local translation")

func (b *Backend) localTranslate(ctx context.Context, text, target string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p := b.settings.Prompt
	if p.GlossaryDisabled {
		p.Glossary = nil
	}
	if target == "en" {
		if result, ok := englishGreeting(text); ok {
			for _, g := range p.matchedTerms(text, target, false) {
				if strings.EqualFold(g.Term, strings.TrimRight(text, "!?！。？.")) {
					return g.Meaning, nil
				}
			}
			return result, nil
		}
	}
	if target == "zh" {
		if result, ok := shortChat(text, p); ok {
			return result, nil
		}
		text = expandChat(text, p)
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case b.inference <- struct{}{}:
	}
	defer func() { <-b.inference }()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := b.ensureServer(ctx); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()
	payload := localPayload(text, target, p)
	output, err := b.completeLocal(ctx, payload)
	if err != nil || !badLocalOutput(text, output) {
		return output, err
	}
	// Retry once with only the native translation instruction. Do not let a
	// broken reply poison the chat cache or be typed as an outgoing message.
	plain := localPayload(text, target, PromptOptions{})
	plain["temperature"] = 0.1
	output, err = b.completeLocal(ctx, plain)
	if err != nil {
		return "", err
	}
	if badLocalOutput(text, output) {
		return "", errBadLocalResult
	}
	return output, nil
}

func (b *Backend) completeLocal(ctx context.Context, payload map[string]any) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.localURL("/completion"), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.localHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("llama-server: %s (%s)", resp.Status, filepath.Join(b.dir, "runtime", "llama-server.log"))
	}
	var result struct {
		Content      string
		StopType     string `json:"stop_type"`
		StoppedLimit bool   `json:"stopped_limit"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&result); err != nil {
		return "", err
	}
	if result.StoppedLimit || result.StopType == "limit" {
		return "", nil
	}
	return strings.TrimSpace(result.Content), nil
}
