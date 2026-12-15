package main

import (
	"fmt"
	"github.com/lxn/win"
	"image"
	"image/color"
	"image/draw"
	"log"
	"strconv"
	"strings"
	"time"
)

func demoImmediate(a *desktop, args []string) bool {
	a.exitCode = 1
	for i, k := range args {
		if !strings.HasPrefix(k, "--demo-") || i+1 >= len(args) {
			continue
		}
		path := args[i+1]
		var err error
		switch page := strings.TrimPrefix(k, "--demo-"); page {
		case "compose", "overlay":
			w, h := 460, 180
			if i+3 < len(args) {
				if v, _ := strconv.Atoi(args[i+2]); v >= 64 && v <= 4096 {
					w = v
				}
				if v, _ := strconv.Atoi(args[i+3]); v >= 40 && v <= 2160 {
					h = v
				}
			}
			t := a.s.tr
			rows := []ChatLine{
				{ID: 1, Mode: "Team", Sender: "PlayerA", Text: t("等我一下。", "Wait for me."), Original: t("Wait for me.", "等我一下。")},
				{ID: 2, Mode: "All", Sender: "PlayerB", Text: t("祝大家好运！", "Good luck!"), Original: t("Good luck!", "祝大家好运！")},
				{ID: 3, Mode: "All", Enemy: true, Sender: "PlayerC", Text: t("你们也是！", "You too!"), Original: t("You too!", "你们也是！")},
				{ID: 4, Mode: "Team", Sender: "PlayerA", Text: t("注意地图！[D4]", "Attention to the map! [D4]"), Radio: true},
			}
			status := a.s.f8Model()
			if a.s.Behavior.ShowLatency {
				status = "145 ms · " + status
			}
			b := renderChat(a.s, w, h, 2160, 1, rows, "", status, false, a.artwork.overlay)
			if b == nil {
				return true
			}
			defer b.free()
			im := b.rgba(false)
			out := image.NewRGBA(im.Bounds())
			draw.Draw(out, out.Bounds(), &image.Uniform{C: color.RGBA{23, 32, 46, 255}}, image.Point{}, draw.Src)
			draw.Draw(out, out.Bounds(), im, image.Point{}, draw.Over)
			err = writePNG(path, out)
		case "input":
			err = a.input.demo(a, path)
		case "startup", "settings", "glossary":
			a.panel.demoFile = path
			for j, v := range args {
				if v == "--section" && j+1 < len(args) {
					a.panel.demoSection, _ = strconv.Atoi(args[j+1])
				}
			}
			time.AfterFunc(22*time.Second, func() { a.post(func() { log.Print("WebView demo timeout"); win.PostQuitMessage(1) }) })
			a.openPanel(page)
			return false
		default:
			return true
		}
		a.demoResult(err)
		return true
	}
	return true
}

func (a *desktop) demoResult(err error) {
	if err != nil {
		log.Print(err)
		return
	}
	a.exitCode = 0
}

func (a *desktop) captureDashboard() {
	if a.panel.demoSection > 0 {
		a.panel.view.Eval(fmt.Sprintf("requestAnimationFrame(()=>window.wtSection(%d))", a.panel.demoSection))
	}
	time.AfterFunc(850*time.Millisecond, func() {
		a.post(func() {
			captureWeb(a.panel.sender, a.panel.demoFile, func(err error) {
				a.post(func() {
					a.demoResult(err)
					win.PostQuitMessage(int32(a.exitCode))
				})
			})
		})
	})
}
