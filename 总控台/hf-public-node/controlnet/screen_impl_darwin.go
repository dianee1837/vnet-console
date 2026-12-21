//go:build darwin && cgo

package main

// screen_impl_darwin.go —— macOS：抓屏用 screencapture（需"屏幕录制"权限），
// 鼠标键盘用 CGEvent（需"辅助功能"权限）。

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation -framework ApplicationServices
#import <CoreGraphics/CoreGraphics.h>
#import <CoreFoundation/CoreFoundation.h>
#import <ApplicationServices/ApplicationServices.h>

static CGRect snDisplayBounds(void) {
    return CGDisplayBounds(CGMainDisplayID());
}

static void snPostMouse(CGEventType type, CGPoint pt, CGMouseButton btn, int64_t clicks) {
    CGEventRef e = CGEventCreateMouseEvent(NULL, type, pt, btn);
    if (!e) return;
    if (clicks > 0) { CGEventSetIntegerValueField(e, kCGMouseEventClickState, clicks); }
    CGEventPost(kCGSessionEventTap, e);
    CFRelease(e);
}

static void snPostScroll(CGPoint pt, int32_t lines) {
    CGEventRef e = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, lines);
    if (!e) return;
    CGEventPost(kCGSessionEventTap, e);
    CFRelease(e);
}

static void snPostKey(int64_t vk, bool down, int64_t flags) {
    CGEventRef e = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)vk, down);
    if (!e) return;
    if (flags != 0) { CGEventSetFlags(e, (CGEventFlags)flags); }
    CGEventPost(kCGSessionEventTap, e);
    CFRelease(e);
}

static bool snHasAccessibility(void) {
    return AXIsProcessTrusted();
}
*/
import "C"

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

const (
	kCGEventMouseMoved        = C.kCGEventMouseMoved
	kCGEventLeftMouseDown     = C.kCGEventLeftMouseDown
	kCGEventLeftMouseUp       = C.kCGEventLeftMouseUp
	kCGEventRightMouseDown    = C.kCGEventRightMouseDown
	kCGEventRightMouseUp      = C.kCGEventRightMouseUp
	kCGEventOtherMouseDown    = C.kCGEventOtherMouseDown
	kCGEventOtherMouseUp      = C.kCGEventOtherMouseUp
	kCGMouseButtonLeft        = C.kCGMouseButtonLeft
	kCGMouseButtonRight       = C.kCGMouseButtonRight
	kCGMouseButtonCenter      = C.kCGMouseButtonCenter

	flagShift = C.kCGEventFlagMaskShift
	flagCtrl  = C.kCGEventFlagMaskControl
	flagAlt   = C.kCGEventFlagMaskAlternate
	flagCmd   = C.kCGEventFlagMaskCommand
)

type darwinScreen struct {
	lw, lh int // 最后一次抓到的逻辑分辨率
}

func newPlatformScreen() (screenImpl, error) {
	if !bool(C.snHasAccessibility()) {
		return nil, fmt.Errorf("需要辅助功能权限：系统设置 → 隐私与安全性 → 辅助功能，允许本程序后重试")
	}
	return &darwinScreen{}, nil
}

func (d *darwinScreen) Capture() (image.Image, int, int, error) {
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
	// 逻辑分辨率
	cb := C.snDisplayBounds()
	d.lw, d.lh = int(cb.size.width), int(cb.size.height)
	if d.lw <= 0 || d.lh <= 0 {
		b := img.Bounds()
		d.lw, d.lh = b.Dx()/2, b.Dy()/2 // 视网膜近似
	}
	_ = os.Remove(tmp)
	return img, d.lw, d.lh, nil
}

func (d *darwinScreen) pt(xn, yn float64) C.CGPoint {
	return C.CGPointMake(C.CGFloat(C.double(xn)*C.double(d.lw)), C.CGFloat(C.double(yn)*C.double(d.lh)))
}

func (d *darwinScreen) Inject(ev map[string]interface{}) error {
	if d.lw <= 0 || d.lh <= 0 {
		return fmt.Errorf("尚未抓屏，坐标未知")
	}
	typ, _ := ev["type"].(string)
	getF := func(k string) float64 {
		v, _ := ev[k].(float64)
		return v
	}
	switch typ {
	case "move":
		C.snPostMouse(kCGEventMouseMoved, d.pt(getF("x"), getF("y")), 0, 0)
	case "down", "up":
		dn := typ == "down"
		btn := getString(ev, "button", "left")
		var mtype C.CGEventType
		var mbtn C.CGMouseButton
		var clicks int64 = 1
		if getF("clicks") > 1 {
			clicks = int64(getF("clicks"))
		}
		switch btn {
		case "right":
			if dn {
				mtype = kCGEventRightMouseDown
			} else {
				mtype = kCGEventRightMouseUp
			}
			mbtn = kCGMouseButtonRight
		case "middle":
			if dn {
				mtype = kCGEventOtherMouseDown
			} else {
				mtype = kCGEventOtherMouseUp
			}
			mbtn = kCGMouseButtonCenter
		default:
			if dn {
				mtype = kCGEventLeftMouseDown
			} else {
				mtype = kCGEventLeftMouseUp
			}
			mbtn = kCGMouseButtonLeft
		}
		// 先把光标移过去再点
		C.snPostMouse(kCGEventMouseMoved, d.pt(getF("x"), getF("y")), 0, 0)
		C.snPostMouse(mtype, d.pt(getF("x"), getF("y")), mbtn, C.int64_t(clicks))
	case "click":
		d.Inject(map[string]interface{}{"type": "down", "x": getF("x"), "y": getF("y"), "button": getString(ev, "button", "left"), "clicks": getF("clicks")})
		d.Inject(map[string]interface{}{"type": "up", "x": getF("x"), "y": getF("y"), "button": getString(ev, "button", "left"), "clicks": getF("clicks")})
	case "dblclick":
		for i := 0; i < 2; i++ {
			d.Inject(map[string]interface{}{"type": "click", "x": getF("x"), "y": getF("y"), "button": getString(ev, "button", "left"), "clicks": float64(i + 1)})
		}
	case "wheel":
		dy := getF("dy")
		C.snPostScroll(d.pt(getF("x"), getF("y")), C.int32_t(C.int(dy)))
	case "key":
		key, _ := ev["key"].(string)
		down, _ := ev["down"].(bool)
		vk, ok := keycodeFor(key)
		if !ok {
			return fmt.Errorf("不支持的按键: %s", key)
		}
		var flags C.int64_t = 0
		mods, _ := ev["mods"].(map[string]interface{})
		if getB(mods, "shift") {
			flags |= flagShift
		}
		if getB(mods, "ctrl") {
			flags |= flagCtrl
		}
		if getB(mods, "alt") {
			flags |= flagAlt
		}
		if getB(mods, "cmd") {
			flags |= flagCmd
		}
		C.snPostKey(C.int64_t(vk), C.bool(down), flags)
	default:
		return fmt.Errorf("未知事件类型: %s", typ)
	}
	return nil
}

// keycodeFor macOS 虚拟键码
func keycodeFor(key string) (uint16, bool) {
	m := map[string]uint16{
		"a": 0x00, "s": 0x01, "d": 0x02, "f": 0x03, "h": 0x04, "g": 0x05, "z": 0x06, "x": 0x07,
		"c": 0x08, "v": 0x09, "b": 0x0B, "q": 0x0C, "w": 0x0D, "e": 0x0E, "r": 0x0F, "y": 0x10,
		"t": 0x11, "u": 0x20, "i": 0x22, "o": 0x1F, "p": 0x23, "l": 0x25, "j": 0x26, "k": 0x28,
		"n": 0x2D, "m": 0x2E,
		"1": 0x12, "2": 0x13, "3": 0x14, "4": 0x15, "5": 0x17, "6": 0x16, "7": 0x1A, "8": 0x1C,
		"9": 0x19, "0": 0x1D,
		"-": 0x1B, "=": 0x18, "[": 0x21, "]": 0x1E, "\\": 0x2A, ";": 0x29, "'": 0x27, ",": 0x2B,
		".": 0x2F, "/": 0x2C, "`": 0x32,
		"enter": 0x24, "return": 0x24, "tab": 0x30, "space": 0x31, "backspace": 0x33,
		"delete": 0x33, "escape": 0x35, "esc": 0x35, "capslock": 0x39,
		"up": 0x7E, "down": 0x7D, "left": 0x7B, "right": 0x7C,
		"home": 0x73, "end": 0x77, "pageup": 0x74, "pagedown": 0x79,
		"f1": 0x7A, "f2": 0x78, "f3": 0x63, "f4": 0x76, "f5": 0x60, "f6": 0x61,
		"f7": 0x62, "f8": 0x64, "f9": 0x65, "f10": 0x6D, "f11": 0x67, "f12": 0x6F,
	}
	vk, ok := m[strings.ToLower(key)]
	return uint16(vk), ok
}
