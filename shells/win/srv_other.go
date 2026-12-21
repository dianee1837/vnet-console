//go:build !windows

package main

import "net/http"

// 非 Windows 平台（本机调试用）不提供内置服务器管理
func registerShellAPI(mux *http.ServeMux) {}

func onExit() {}
