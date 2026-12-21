package main

// ============================================================
// screen.go —— 屏幕控制（类向日葵）：agent 抓屏推 JPEG 帧给主人，
// 主人回发鼠标/键盘事件注入。走现有 P2P DataChannel / 中继通道。
// 平台实现见 screen_impl_darwin.go / _linux.go / _windows.go
// ============================================================

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
	"time"
)

// 平台能力接口：抓一帧全分辨率画面 + 注入输入事件
type screenImpl interface {
	Capture() (img image.Image, logicalW, logicalH int, err error)
	Inject(ev map[string]interface{}) error
}

var (
	implOnce sync.Once
	sharedImpl screenImpl
	implErr  error
)

func getScreenImpl() (screenImpl, error) {
	implOnce.Do(func() { sharedImpl, implErr = newPlatformScreen() })
	return sharedImpl, implErr
}

type screenMgr struct {
	node   *PeerNode
	mu     sync.Mutex
	viewer string
	stop   chan struct{}
	running bool
}

func newScreenMgr(node *PeerNode) *screenMgr { return &screenMgr{node: node} }

// Start 开始向 viewer 推屏幕帧
func (m *screenMgr) Start(viewer string, fps, quality int, scale float64) error {
	if _, err := getScreenImpl(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return fmt.Errorf("已在推流中，请先停止")
	}
	if fps <= 0 {
		fps = 3
	}
	if fps > 10 {
		fps = 10
	}
	if quality <= 0 {
		quality = 60
	}
	if quality > 95 {
		quality = 95
	}
	if scale <= 0 || scale > 1 {
		scale = 0.5
	}
	m.running = true
	m.viewer = viewer
	m.stop = make(chan struct{})
	st := m.stop
	m.mu.Unlock()

	go func() {
		iv := time.Second / time.Duration(fps)
		for {
			select {
			case <-st:
				return
			default:
			}
			t0 := time.Now()
			frame, err := m.grab(quality, scale)
			if err == nil {
				pl, _ := json.Marshal(frame)
				if err := sendRPC(m.node, viewer, RPCMsg{T: "push", M: "screen.frame", P: pl}); err != nil {
					// 链路断开，自动停止
					m.Stop()
					return
				}
			} else {
				// 抓屏失败（多为权限问题）：通知一次后继续重试
				pl, _ := json.Marshal(map[string]interface{}{"error": err.Error()})
				_ = sendRPC(m.node, viewer, RPCMsg{T: "push", M: "screen.error", P: pl})
			}
			if el := time.Since(t0); el < iv {
				time.Sleep(iv - el)
			}
		}
	}()
	return nil
}

func (m *screenMgr) Stop() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		m.running = false
		if m.stop != nil {
			close(m.stop)
		}
		m.viewer = ""
	}
}

func (m *screenMgr) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

type screenFrame struct {
	JPEG string `json:"jpeg"` // base64
	W    int    `json:"w"`
	H    int    `json:"h"`
	SW   int    `json:"sw"` // 逻辑分辨率（注入坐标用）
	SH   int    `json:"sh"`
	MS   int64  `json:"ms"` // 抓帧耗时
}

func (m *screenMgr) grab(quality int, scale float64) (*screenFrame, error) {
	impl, err := getScreenImpl()
	if err != nil {
		return nil, err
	}
	img, lw, lh, err := impl.Capture()
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	if scale < 0.99 {
		img = downscaleImage(img, scale)
		b = img.Bounds()
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return &screenFrame{
		JPEG: base64.StdEncoding.EncodeToString(buf.Bytes()),
		W:    b.Dx(), H: b.Dy(), SW: lw, SH: lh,
		MS: 0,
	}, nil
}

// Shot 单帧截图（供 MCP net_screenshot 使用）
func (m *screenMgr) Shot(quality int, scale float64) (*screenFrame, error) {
	if quality <= 0 {
		quality = 70
	}
	if quality > 95 {
		quality = 95
	}
	if scale <= 0 || scale > 1 {
		scale = 0.6
	}
	return m.grab(quality, scale)
}

func (m *screenMgr) Input(raw json.RawMessage) error {
	impl, err := getScreenImpl()
	if err != nil {
		return err
	}
	var ev map[string]interface{}
	if json.Unmarshal(raw, &ev) != nil {
		return fmt.Errorf("bad input params")
	}
	return impl.Inject(ev)
}

func getString(m map[string]interface{}, k, def string) string {
	if v, ok := m[k].(string); ok && v != "" {
		return v
	}
	return def
}

func getB(m map[string]interface{}, k string) bool {
	if m == nil {
		return false
	}
	v, _ := m[k].(bool)
	return v
}

// downscaleImage 简单盒式降采样（质量可接受且无额外依赖）
func downscaleImage(src image.Image, scale float64) image.Image {
	b := src.Bounds()
	dw := int(float64(b.Dx()) * scale)
	dh := int(float64(b.Dy()) * scale)
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	sx := float64(b.Dx()) / float64(dw)
	sy := float64(b.Dy()) / float64(dh)
	for y := 0; y < dh; y++ {
		y0 := b.Min.Y + int(float64(y)*sy)
		y1 := b.Min.Y + int(float64(y+1)*sy)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dw; x++ {
			x0 := b.Min.X + int(float64(x)*sx)
			x1 := b.Min.X + int(float64(x+1)*sx)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, n uint32
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					c := src.At(xx, yy)
					rr, gg, bb, _ := c.RGBA()
					r += rr >> 8
					g += gg >> 8
					bl += bb >> 8
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r / n), G: uint8(g / n), B: uint8(bl / n), A: 255})
		}
	}
	return dst
}
