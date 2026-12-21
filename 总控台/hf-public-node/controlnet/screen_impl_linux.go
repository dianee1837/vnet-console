//go:build linux

package main

// screen_impl_linux.go —— Linux：抓屏 scrot/import/grim，输入 xdotool（X11）。

import (
	"bytes"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type linuxScreen struct {
	lw, lh int
}

func newPlatformScreen() (screenImpl, error) {
	return &linuxScreen{}, nil
}

func (l *linuxScreen) Capture() (image.Image, int, int, error) {
	tmp := filepath.Join(os.TempDir(), "cn_screen_cap.png")
	var err error
	for _, tool := range [][]string{
		{"scrot", "-o", tmp},
		{"import", "-window", "root", tmp},
		{"grim", tmp},
	} {
		if _, err = exec.Command(tool[0], tool[1:]...).CombinedOutput(); err == nil {
			break
		}
	}
	if err != nil {
		return nil, 0, 0, fmt.Errorf("抓屏失败，请安装 scrot（X11）或 grim（Wayland）: %v", err)
	}
	f, err := os.ReadFile(tmp)
	if err != nil {
		return nil, 0, 0, err
	}
	img, _, err := image.Decode(bytes.NewReader(f))
	if err != nil {
		return nil, 0, 0, err
	}
	b := img.Bounds()
	l.lw, l.lh = b.Dx(), b.Dy()
	_ = os.Remove(tmp)
	return img, l.lw, l.lh, nil
}

func (l *linuxScreen) Inject(ev map[string]interface{}) error {
	if l.lw <= 0 || l.lh <= 0 {
		return fmt.Errorf("尚未抓屏，坐标未知")
	}
	getF := func(k string) float64 {
		v, _ := ev[k].(float64)
		return v
	}
	x := int(getF("x") * float64(l.lw))
	y := int(getF("y") * float64(l.lh))
	typ, _ := ev["type"].(string)
	run := func(args ...string) error {
		out, err := exec.Command("xdotool", args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("xdotool %v 失败: %v (%s)", args, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch typ {
	case "move":
		return run("mousemove", strconv.Itoa(x), strconv.Itoa(y))
	case "down", "up", "click":
		btn := getString(ev, "button", "left")
		n := "1"
		if btn == "right" {
			n = "3"
		} else if btn == "middle" {
			n = "2"
		}
		if err := run("mousemove", strconv.Itoa(x), strconv.Itoa(y)); err != nil {
			return err
		}
		if typ == "click" {
			return run("click", n)
		}
		if typ == "down" {
			return run("mousedown", n)
		}
		return run("mouseup", n)
	case "wheel":
		dy := getF("dy")
		n := "4"
		if dy < 0 {
			n = "5"
		}
		return run("click", "--repeat", strconv.Itoa(int(abs(dy))), n)
	case "key":
		key, _ := ev["key"].(string)
		down, _ := ev["down"].(bool)
		var name string
		if len(key) == 1 {
			name = key
		} else {
			name = strings.ToLower(key)
		}
		if down {
			return run("keydown", name)
		}
		return run("keyup", name)
	default:
		return fmt.Errorf("未知事件类型: %s", typ)
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
