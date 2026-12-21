package main

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"testing"
	"time"
)

func TestScreenGrab(t *testing.T) {
	done := make(chan error, 1)
	var size int
	go func() {
		m := &screenMgr{}
		f, err := m.grab(60, 0.5)
		if err != nil {
			done <- err
			return
		}
		raw, _ := f.decoded()
		size = raw
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("grab 失败: %v", err)
		}
		t.Logf("grab OK jpeg=%d bytes(解码验证 %d)", size, size)
	case <-time.After(15 * time.Second):
		t.Fatal("grab 卡住超过 15 秒")
	}
}

// decoded 只是用于测试统计原始大小
func (f *screenFrame) decoded() (int, error) {
	raw, err := base64Decode(f.JPEG)
	if err != nil {
		return 0, err
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	b := img.Bounds()
	_ = b
	return len(raw), nil
}

func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}
