// Package platform answers the platform.* API methods. Every shell (Windows
// tray app, Android app, headless server) implements them differently; the
// UI only sees one uniform API.
package platform

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/vj1024/ssh-tunnel/engine"
)

// Feature names a shell may advertise in Info.Features.
const (
	FeatureTray      = "tray"      // can hide the window into a tray icon
	FeatureAutostart = "autostart" // can launch at login / boot
	FeatureOpenURL   = "openUrl"   // platform.openUrl is available
	FeatureWakeLock  = "wakeLock"  // "stable mode" that holds a wake lock (Android)
	FeatureBattery   = "battery"   // battery optimisation guidance (Android)
	// FeatureImportKey: platform.importPrivateKey opens a native file picker.
	// Without it the UI falls back to a plain file input.
	FeatureImportKey = "importKey"
	// FeatureRestart: platform.restart and platform.quit are available.
	FeatureRestart = "restart"
)

// Info describes the shell the UI is running in.
type Info struct {
	ID       string         `json:"id"` // "windows", "android" or "headless"
	Name     string         `json:"name"`
	Version  string         `json:"version"`
	Features []string       `json:"features"`
	Settings map[string]any `json:"settings"` // shell specific settings
}

// Handler is implemented by each shell. method always starts with "platform.".
type Handler interface {
	Info(ctx context.Context) Info
	Call(ctx context.Context, method string, params json.RawMessage) (any, error)
}

// Call routes platform.* to the shell and everything else to the engine.
func Call(ctx context.Context, eng *engine.Engine, h Handler, method string, params json.RawMessage) (any, error) {
	if !strings.HasPrefix(method, "platform.") {
		return eng.Call(ctx, method, params)
	}
	if h == nil {
		return nil, &engine.APIError{Code: "unsupported", Message: "当前运行环境不支持: " + method}
	}
	if method == "platform.get" {
		return h.Info(ctx), nil
	}
	return h.Call(ctx, method, params)
}

// Decode parses handler params. Empty and null leave v untouched.
func Decode(raw json.RawMessage, v any) error {
	if len(strings.TrimSpace(string(raw))) == 0 || string(raw) == "null" {
		return nil
	}
	return json.Unmarshal(raw, v)
}
