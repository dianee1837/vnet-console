//go:build darwin && !cgo

package main

// screen_impl_darwin_nocgo.go —— 无 CGO 构建（如 Intel 交叉编译）：
// 抓屏仍用 screencapture；输入注入退化为 osascript（需要辅助功能权限，功能有限）。

import (
	"bytes"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type darwinScreenNoCgo struct {
	lw, lh int
}

func newPlatformScreen() (screenImpl, error) {
	return &darwinScreenNoCgo{}, nil
}

func (d *darwinScreenNoCgo) Capture() (image.Image, int, int, error) {
	tmp := filepath.Join(os.TempDir(), "cn_screen_cap.jpg")
	out, err := exec.Command("screencapture", "-x", "-C", "-t", "jpg", tmp).CombinedOutput()
	if err != nil {
		return nil, 0, 0, fmt.Errorf("screencapture 失败: %v (%s)", err, strings.TrimSpace(string(out)))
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
	d.lw, d.lh = b.Dx()/2, b.Dy()/2 // 视网膜近似逻辑分辨率
	_ = os.Remove(tmp)
	return img, d.lw, d.lh, nil
}

func (d *darwinScreenNoCgo) Inject(ev map[string]interface{}) error {
	if d.lw <= 0 || d.lh <= 0 {
		return fmt.Errorf("尚未抓屏，坐标未知")
	}
	typ, _ := ev["type"].(string)
	getF := func(k string) float64 {
		v, _ := ev[k].(float64)
		return v
	}
	x := int(getF("x") * float64(d.lw))
	y := int(getF("y") * float64(d.lh))
	var script string
	switch typ {
	case "click":
		btn := getString(ev, "button", "left")
		if btn == "right" {
			script = fmt.Sprintf(`tell application "System Events" to click at {%d, %d} using {right click}`, x, y)
		} else {
			script = fmt.Sprintf(`tell application "System Events" to click at {%d, %d}`, x, y)
		}
	case "key":
		key, _ := ev["key"].(string)
		special := map[string]string{
			"enter": "return", "return": "return", "tab": "tab", "space": "space",
			"escape": "escape", "esc": "escape", "delete": "delete", "backspace": "delete",
			"up": "up arrow", "down": "down arrow", "left": "left arrow", "right": "right arrow",
			"home": "home", "end": "end", "pageup": "page up", "pagedown": "page down",
		}
		down, _ := ev["down"].(bool)
		if !down {
			return nil // osascript key down/up 无法分开，按下时才发
		}
		if name, ok := special[strings.ToLower(key)]; ok {
			script = fmt.Sprintf(`tell application "System Events" to key code %s`, keyCodeName(name))
		} else if len(key) == 1 {
			script = fmt.Sprintf(`tell application "System Events" to keystroke %q`, key)
		} else {
			return fmt.Errorf("不支持的按键: %s", key)
		}
	default:
		return fmt.Errorf("此构建仅支持 click/key 注入（收到 %s）", typ)
	}
	if script == "" {
		return nil
	}
	out, err := exec.Command("osascript", "-e", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("osascript 失败: %v (%s)（需要辅助功能权限）", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func keyCodeName(name string) string {
	m := map[string]string{
		"return": "36", "tab": "48", "space": "49", "delete": "51", "escape": "53",
		"up arrow": "126", "down arrow": "125", "left arrow": "123", "right arrow": "124",
		"home": "115", "end": "119", "page up": "116", "page down": "121",
	}
	return m[name]
}
