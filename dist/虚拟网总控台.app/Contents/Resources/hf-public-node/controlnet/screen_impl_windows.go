//go:build windows

package main

// screen_impl_windows.go —— Windows：抓屏/注入都通过 PowerShell（System.Drawing + user32）。

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type winScreen struct {
	lw, lh int
}

func newPlatformScreen() (screenImpl, error) {
	return &winScreen{}, nil
}

const psCapture = `
Add-Type -AssemblyName System.Windows.Forms,System.Drawing
$b=[System.Windows.Forms.Screen]::PrimaryScreen.Bounds
$bmp=New-Object System.Drawing.Bitmap($b.Width,$b.Height)
$g=[System.Drawing.Graphics]::FromImage($bmp)
$g.CopyFromScreen(0,0,0,0,$bmp.Size)
$codec=[System.Drawing.Imaging.ImageCodecInfo]::GetImageEncoders()|Where-Object{$_.MimeType -eq 'image/jpeg'}
$ep=New-Object System.Drawing.Imaging.EncoderParameters(1)
$ep.Param[0]=New-Object System.Drawing.Imaging.EncoderParameter([System.Drawing.Imaging.Encoder]::Quality,80L)
$bmp.Save('%s',$codec,$ep)
`

func (w *winScreen) Capture() (image.Image, int, int, error) {
	tmp := filepath.Join(os.TempDir(), "cn_screen_cap.jpg")
	script := fmt.Sprintf(psCapture, strings.ReplaceAll(tmp, `\`, `\\`))
	out, err := exec.Command("powershell", "-NoProfile", "-Command", script).CombinedOutput()
	if err != nil {
		return nil, 0, 0, fmt.Errorf("powershell 抓屏失败: %v (%s)", err, strings.TrimSpace(string(out)))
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
	w.lw, w.lh = b.Dx(), b.Dy()
	_ = os.Remove(tmp)
	return img, w.lw, w.lh, nil
}

func (w *winScreen) Inject(ev map[string]interface{}) error {
	if w.lw <= 0 || w.lh <= 0 {
		return fmt.Errorf("尚未抓屏，坐标未知")
	}
	getF := func(k string) float64 {
		v, _ := ev[k].(float64)
		return v
	}
	x := int(getF("x") * float64(w.lw))
	y := int(getF("y") * float64(w.lh))
	typ, _ := ev["type"].(string)

	psHead := `
Add-Type -MemberDefinition '[DllImport("user32.dll")] public static extern bool SetCursorPos(int x,int y);[DllImport("user32.dll")] public static extern void mouse_event(uint f,uint dx,uint dy,uint d,uint e);' -Name U32 -Namespace Win
`
	switch typ {
	case "move":
		s := psHead + fmt.Sprintf("[Win.U32]::SetCursorPos(%d,%d)", x, y)
		_, err := exec.Command("powershell", "-NoProfile", "-Command", s).CombinedOutput()
		return err
	case "down", "up", "click":
		btn := getString(ev, "button", "left")
		downF, upF := uint32(2), uint32(4)
		if btn == "right" {
			downF, upF = 8, 16
		} else if btn == "middle" {
			downF, upF = 32, 64
		}
		s := psHead + fmt.Sprintf("[Win.U32]::SetCursorPos(%d,%d);", x, y)
		if typ == "click" {
			s += fmt.Sprintf("[Win.U32]::mouse_event(%d,0,0,0,0);[Win.U32]::mouse_event(%d,0,0,0,0)", downF, upF)
		} else if typ == "down" {
			s += fmt.Sprintf("[Win.U32]::mouse_event(%d,0,0,0,0)", downF)
		} else {
			s += fmt.Sprintf("[Win.U32]::mouse_event(%d,0,0,0,0)", upF)
		}
		_, err := exec.Command("powershell", "-NoProfile", "-Command", s).CombinedOutput()
		return err
	case "wheel":
		dy := int(getF("dy"))
		s := psHead + fmt.Sprintf("[Win.U32]::mouse_event(2048,0,0,%d,0)", uint32(dy*120))
		_, err := exec.Command("powershell", "-NoProfile", "-Command", s).CombinedOutput()
		return err
	case "key":
		key, _ := ev["key"].(string)
		down, _ := ev["down"].(bool)
		if !down {
			return nil // SendKeys 无法分开按下/抬起
		}
		escaped := strings.NewReplacer("{", "{{}", "}", "{}}", "+", "{+}", "^", "{^}", "%", "{%}", "~", "{~}", "(", "{(}", ")", "{)}").Replace(key)
		s := `Add-Type -AssemblyName System.Windows.Forms;[System.Windows.Forms.SendKeys]::SendWait("` + escaped + `")`
		if len(key) > 1 {
			nameMap := map[string]string{
				"enter": "~", "return": "~", "tab": "{TAB}", "space": " ", "escape": "{ESC}", "esc": "{ESC}",
				"backspace": "{BACKSPACE}", "delete": "{DEL}", "up": "{UP}", "down": "{DOWN}",
				"left": "{LEFT}", "right": "{RIGHT}", "home": "{HOME}", "end": "{END}",
				"pageup": "{PGUP}", "pagedown": "{PGDN}",
			}
			if v, ok := nameMap[strings.ToLower(key)]; ok {
				s = `Add-Type -AssemblyName System.Windows.Forms;[System.Windows.Forms.SendKeys]::SendWait("` + v + `")`
			} else {
				return fmt.Errorf("不支持的按键: %s", key)
			}
		}
		_, err := exec.Command("powershell", "-NoProfile", "-Command", s).CombinedOutput()
		return err
	default:
		return fmt.Errorf("未知事件类型: %s", typ)
	}
}

var _ = strconv.Itoa
