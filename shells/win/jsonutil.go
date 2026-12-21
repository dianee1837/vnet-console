package main

import (
	"encoding/json"
	"net/http"
)

// writeJSON 跨平台响应助手（Windows/Mac 外壳共用）
func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(v)
}
