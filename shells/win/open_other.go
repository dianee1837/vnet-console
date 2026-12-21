//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

func openApp(url, profile string) error {
	if runtime.GOOS == "darwin" {
		// 本机开发调试用：优先 Edge，其次默认浏览器
		if err := exec.Command("open", "-na", "Microsoft Edge", "--args", "--app="+url,
			"--user-data-dir="+profile, "--no-first-run", "--window-size=1360,900").Start(); err == nil {
			return nil
		}
		return exec.Command("open", url).Start()
	}
	return exec.Command("xdg-open", url).Start()
}

func msgBox(msg string) { println(msg) }
