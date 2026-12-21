//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

func browserCandidates() []string {
	var out []string
	add := func(base, rest string) {
		if base != "" {
			out = append(out, filepath.Join(base, rest))
		}
	}
	pf := os.Getenv("ProgramFiles")
	pf86 := os.Getenv("ProgramFiles(x86)")
	lad := os.Getenv("LOCALAPPDATA")
	add(pf86, `Microsoft\Edge\Application\msedge.exe`)
	add(pf, `Microsoft\Edge\Application\msedge.exe`)
	add(lad, `Microsoft\Edge\Application\msedge.exe`)
	add(pf, `Google\Chrome\Application\chrome.exe`)
	add(pf86, `Google\Chrome\Application\chrome.exe`)
	add(lad, `Google\Chrome\Application\chrome.exe`)
	add(pf, `BraveSoftware\Brave-Browser\Application\brave.exe`)
	return out
}

func findBrowser() string {
	for _, p := range browserCandidates() {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func openApp(url, profile string) error {
	if b := findBrowser(); b != "" {
		cmd := exec.Command(b,
			"--app="+url,
			"--window-size=1360,900",
			"--user-data-dir="+profile,
			"--no-first-run",
			"--no-default-browser-check",
			"--disable-features=Translate,MediaRouter",
			"--disable-session-crashed-bubble",
		)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd.Start()
	}
	// 没装 Edge/Chrome：交给系统默认浏览器
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

var (
	user32       = syscall.NewLazyDLL("user32.dll")
	procMsgBoxW  = user32.NewProc("MessageBoxW")
)

func msgBox(msg string) {
	t, _ := syscall.UTF16PtrFromString("虚拟网总控台")
	m, _ := syscall.UTF16PtrFromString(msg)
	procMsgBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}
