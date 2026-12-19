package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
	"wt-overlay/internal/release"
)

type updateState struct {
	cancel     context.CancelFunc
	pending    *stagedUpdate
	installing bool
	status     string
}

func (a *desktop) scheduleUpdate(delay time.Duration) {
	if !a.demo && a.root != 0 && a.s.UI.AutoUpdate {
		win.SetTimer(a.root, timerUpdate, uint32(delay.Milliseconds()), 0)
	}
}

func (a *desktop) stopUpdates() {
	if a.root != 0 {
		win.KillTimer(a.root, timerUpdate)
	}
	u := &a.updates
	if u.cancel != nil {
		u.cancel()
		u.cancel = nil
	}
	if u.pending != nil && !u.installing {
		u.pending.discard()
		u.pending = nil
	}
	u.status = ""
}

func (a *desktop) updateStatus() {
	u := &a.updates
	a.panel.send(packet{"type": "update", "status": u.status, "version": release.Version, "busy": u.cancel != nil || u.pending != nil})
}

func (a *desktop) updateIdle() bool {
	return !a.panel.visible && !a.panel.loading && a.trayStyle == nil && a.picker.window == 0 &&
		a.input.window == 0 && !a.hud.open && !a.hud.closing && a.download == nil && !a.backend.Snapshot().Pending
}

// Only the main thread decides that the UI is idle and initiates shutdown.
func (a *desktop) checkUpdate() {
	u := &a.updates
	if a.demo || !a.s.UI.AutoUpdate || u.cancel != nil || u.installing {
		return
	}
	win.KillTimer(a.root, timerUpdate)
	if u.pending != nil {
		if !a.updateIdle() {
			a.scheduleUpdate(3 * time.Second)
			return
		}
		u.installing = true
		win.PostQuitMessage(0)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel = cancel
	u.status = a.s.tr("正在检查更新…", "Checking for updates…")
	a.updateStatus()
	go func() {
		update, err := fetchUpdate(ctx, updateClient, release.Version, release.PublicKey)
		var staged *stagedUpdate
		if err == nil && update != nil && ctx.Err() == nil {
			staged, err = stageUpdate(update)
		}
		// If the UI shuts down before dispatch, discard only our private staging files.
		delivered := make(chan struct{})
		a.post(func() {
			if ctx.Err() != nil {
				return
			}
			close(delivered)
			u.cancel = nil
			t := a.s.tr
			switch {
			case err != nil:
				log.Printf("Update check or verification failed (%T)", err)
				u.status = t("暂时无法更新，稍后自动重试", "Update unavailable. Will retry later.")
				a.scheduleUpdate(time.Hour)
			case staged == nil:
				u.status = t("已是最新版本", "Up to date")
				a.scheduleUpdate(6 * time.Hour)
			default:
				u.pending = staged
				u.status = fmt.Sprintf(t("v%s 已就绪，关闭界面后自动重启空频", "v%s ready. Close the panel to restart Airlink."), staged.manifest.Version)
				a.scheduleUpdate(time.Second)
			}
			a.updateStatus()
		})
		select {
		case <-delivered:
			cancel()
		case <-ctx.Done():
			if staged != nil {
				staged.discard()
			}
		}
	}()
}

const stagePrefix = ".airlink-update-"

type stagedUpdate struct {
	dir      string
	manifest release.Manifest
}

func (s *stagedUpdate) candidate() string { return filepath.Join(s.dir, "new.exe") }
func (s *stagedUpdate) previous() string  { return filepath.Join(s.dir, "previous.exe") }
func (s *stagedUpdate) discard() {
	os.Remove(s.candidate())
	os.Remove(s.dir) // Never remove a nonempty directory or a recovery copy.
}

func stageUpdate(update *verifiedUpdate) (*stagedUpdate, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(exe), stagePrefix)
	if err != nil {
		return nil, err
	}
	s := &stagedUpdate{dir, update.manifest}
	if err = os.WriteFile(s.candidate(), update.program, 0700); err != nil {
		s.discard()
		return nil, err
	}
	return s, nil
}

// Move within the program's volume. Never replace an unexpected file.
func moveProgram(from, to string) error {
	return windows.MoveFile(u16(from), u16(to))
}

func (s *stagedUpdate) swap(exe string, launch func(string, string, string) bool) error {
	defer s.discard()
	next := filepath.Join(filepath.Dir(exe), s.manifest.ExeName())
	if digest, err := release.FileHash(s.candidate()); err != nil || digest != s.manifest.ExeHash {
		return fmt.Errorf("staged executable failed verification")
	}
	if err := moveProgram(exe, s.previous()); err != nil {
		return err
	}
	err := moveProgram(s.candidate(), next)
	if err == nil {
		if launch(next, filepath.Base(s.dir), s.manifest.Version) {
			return nil
		}
		err = fmt.Errorf("updated process did not start")
		_ = moveProgram(next, s.candidate())
	}
	if restoreErr := moveProgram(s.previous(), exe); restoreErr != nil {
		return restoreErr
	}
	return err
}

// The new app acknowledges only after it has loaded settings, acquired the
// singleton and started the tray. The old process remains available for rollback.
func launchUpdate(exe, dir, version string) bool {
	child := exec.Command(exe, "--tray", "--updated", dir)
	out, err := child.StdoutPipe()
	if err != nil {
		return false
	}
	defer out.Close()
	if child.Start() != nil {
		return false
	}
	ready := make(chan bool, 1)
	go func() {
		line, e := bufio.NewReader(out).ReadString('\n')
		ready <- e == nil && strings.TrimSpace(line) == "Airlink "+version
	}()
	select {
	case ok := <-ready:
		if ok {
			child.Process.Release()
			return true
		}
	case <-time.After(20 * time.Second):
	}
	child.Process.Kill()
	child.Wait()
	return false
}

func (a *desktop) acknowledgeUpdate(args []string) {
	if len(args) != 3 || args[0] != "--tray" || args[1] != "--updated" {
		return
	}
	name := args[2]
	if !strings.HasPrefix(name, stagePrefix) {
		return
	}
	if _, err := strconv.ParseUint(strings.TrimPrefix(name, stagePrefix), 10, 32); err != nil {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Join(filepath.Dir(exe), name)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if _, err = fmt.Fprintln(os.Stdout, "Airlink "+release.Version); err != nil {
		return
	}
	go func() {
		old := filepath.Join(dir, "previous.exe")
		for i := 0; i < 60; i++ {
			time.Sleep(500 * time.Millisecond)
			if err := os.Remove(old); err == nil || os.IsNotExist(err) {
				os.Remove(dir)
				return
			}
		}
	}()
}

func (s *stagedUpdate) install() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if err = s.swap(exe, launchUpdate); err != nil {
		log.Printf("Could not install update: %v", err)
		// Avoid a restart loop in an unwritable directory.
		if _, e := os.Stat(exe); e == nil {
			cmd := exec.Command(exe, "--tray", "--skip-update")
			if cmd.Start() == nil {
				cmd.Process.Release()
			}
		}
	}
}
