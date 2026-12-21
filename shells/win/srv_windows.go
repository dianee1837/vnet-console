//go:build windows

package main

import (
	crand "crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed payload/controlnet.exe
//go:embed payload/vnet-relay.exe
var payloadFS embed.FS

type srvState struct {
	mu      sync.Mutex
	token   string
	started bool
	signal  *exec.Cmd
	relay   *exec.Cmd
	agent   *exec.Cmd
	agentOn bool
	binDir  string
}

var srv srvState

func exeDir() string {
	if d := os.Getenv("LOCALAPPDATA"); d != "" {
		return filepath.Join(d, "VnetConsole")
	}
	d, _ := os.UserConfigDir()
	return filepath.Join(d, "VnetConsole")
}

func (s *srvState) ensureBin() (string, error) {
	if s.binDir != "" {
		return s.binDir, nil
	}
	dir := filepath.Join(exeDir(), "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	pairs := map[string]string{
		"controlnet.exe": "payload/controlnet.exe",
		"vnet-relay.exe": "payload/vnet-relay.exe",
	}
	for name, src := range pairs {
		dst := filepath.Join(dir, name)
		want, err := payloadFS.ReadFile(src)
		if err != nil {
			return "", err
		}
		if st, err := os.Stat(dst); err == nil && st.Size() == int64(len(want)) {
			continue
		}
		if err := os.WriteFile(dst, want, 0o755); err != nil {
			return "", err
		}
	}
	s.binDir = dir
	return dir, nil
}

func (s *srvState) loadToken() string {
	if s.token != "" {
		return s.token
	}
	p := filepath.Join(exeDir(), "token.txt")
	if b, err := os.ReadFile(p); err == nil {
		t := strings.TrimSpace(string(b))
		if len(t) >= 8 {
			s.token = t
			return t
		}
	}
	buf := make([]byte, 12)
	if _, err := crand.Read(buf); err != nil {
		return ""
	}
	t := hex.EncodeToString(buf)
	os.MkdirAll(exeDir(), 0o755)
	os.WriteFile(p, []byte(t), 0o600)
	s.token = t
	return t
}

func lanIP() string {
	ifs, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}
	best := ""
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if ip[0] == 192 && ip[1] == 168 {
				return ip.String()
			}
			if best == "" && (ip[0] == 10 || (ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31)) {
				best = ip.String()
			}
		}
	}
	if best != "" {
		return best
	}
	return "127.0.0.1"
}

func portBusy(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func (s *srvState) start() (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadToken()
	dir, err := s.ensureBin()
	if err != nil {
		return nil, err
	}
	sigBusy := portBusy(7860)
	relBusy := portBusy(7861)
	if !sigBusy {
		c := exec.Command(filepath.Join(dir, "controlnet.exe"), "signal", "-addr", ":7860", "-token", s.token, "-relay")
		hide(c)
		if err := c.Start(); err != nil {
			return nil, fmt.Errorf("信令服务器启动失败：%w", err)
		}
		s.signal = c
	}
	if !relBusy {
		c := exec.Command(filepath.Join(dir, "vnet-relay.exe"), "-addr", ":7861", "-token", s.token)
		hide(c)
		if err := c.Start(); err != nil {
			return nil, fmt.Errorf("vnet 中继启动失败：%w", err)
		}
		s.relay = c
	}
	s.started = true
	ip := lanIP()
	return map[string]any{
		"ok":     true,
		"token":  s.token,
		"lan":    ip,
		"signal": fmt.Sprintf("ws://%s:7860/ws", ip),
		"vnet":   fmt.Sprintf("ws://%s:7861/ws", ip),
		"local":  "ws://127.0.0.1:7860/ws",
		"bin":    filepath.Join(dir, "controlnet.exe"),
		"exists": sigBusy || relBusy,
	}, nil
}

func (s *srvState) startAgent(signal, token, name string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if signal == "" || token == "" {
		return nil, errors.New("先填信令地址和 token")
	}
	dir, err := s.ensureBin()
	if err != nil {
		return nil, err
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	if s.agent != nil {
		s.agent.Process.Kill()
		s.agent = nil
	}
	c := exec.Command(filepath.Join(dir, "controlnet.exe"), "agent",
		"-signal", signal, "-token", token, "-name", name)
	hide(c)
	if err := c.Start(); err != nil {
		return nil, fmt.Errorf("agent 启动失败：%w", err)
	}
	s.agent = c
	s.agentOn = true
	return map[string]any{"ok": true, "name": name, "signal": signal}, nil
}

func (s *srvState) stopAgent() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agent != nil {
		s.agent.Process.Kill()
		s.agent = nil
	}
	s.agentOn = false
	return map[string]any{"ok": true}
}

func (s *srvState) stop() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range []*exec.Cmd{s.signal, s.relay, s.agent} {
		if c != nil && c.Process != nil {
			c.Process.Kill()
		}
	}
	s.signal, s.relay, s.agent = nil, nil, nil
	s.started, s.agentOn = false, false
	return map[string]any{"ok": true}
}

func (s *srvState) status() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{
		"ok":     true,
		"token":  s.token,
		"server": portBusy(7860),
		"relay":  portBusy(7861),
		"agent":  s.agentOn,
		"lan":    lanIP(),
	}
}

func registerShellAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/srv/start", func(w http.ResponseWriter, r *http.Request) {
		res, err := srv.start()
		writeJSON(w, res, err)
	})
	mux.HandleFunc("/api/srv/stop", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, srv.stop(), nil)
	})
	mux.HandleFunc("/api/srv/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, srv.status(), nil)
	})
	mux.HandleFunc("/api/agent/start", func(w http.ResponseWriter, r *http.Request) {
		res, err := srv.startAgent(r.FormValue("signal"), r.FormValue("token"), r.FormValue("name"))
		writeJSON(w, res, err)
	})
	mux.HandleFunc("/api/agent/stop", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, srv.stopAgent(), nil)
	})
}

// 关闭界面时一并停掉由界面拉起的子进程，避免后台残留
func onExit() {
	srv.stop()
}
