// Package winshell hosts the engine in a Windows tray application built on
// Wails v3. The UI is the shared web UI; its only entry point is Shell.Call.
package winshell

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/vj1024/ssh-tunnel/engine"
	"github.com/vj1024/ssh-tunnel/internal/assets"
	"github.com/vj1024/ssh-tunnel/internal/netmon"
	"github.com/vj1024/ssh-tunnel/internal/platform"
)

// EventName is the Wails event that carries engine events to the UI, as a
// JSON string.
const EventName = "engine:event"

const (
	appName = "SSH Tunnel"
	// Registry value name under HKCU\...\Run. Wails only allows letters,
	// digits, dots, underscores and dashes in it.
	autostartID      = "com.vj1024.sshtunnel"
	singleInstanceID = "ssh-tunnel-5c1e7a94-3b2d-4f6a-9e80-1d2c3b4a5f60"
	menuRefreshDelay = 300 * time.Millisecond
)

// Options configures the tray application.
type Options struct {
	Version string
	// StartHidden starts in the tray instead of showing the window. Login
	// autostart uses it.
	StartHidden bool
}

// Shell is the service bound into the web view.
type Shell struct {
	eng  *engine.Engine
	opts Options

	app  *application.App
	win  *application.WebviewWindow
	tray *application.SystemTray

	mu          sync.Mutex
	quitting    bool
	closeToTray bool
	menuTimer   *time.Timer
	menuSig     string
}

// Call invokes an API method and returns the result as JSON.
func (s *Shell) Call(method, params string) (string, error) {
	res, err := platform.Call(context.Background(), s.eng, handler{s}, method, json.RawMessage(params))
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(res)
	return string(out), err
}

// Run starts the engine and blocks until the user quits the application.
func Run(eng *engine.Engine, ui fs.FS, opts Options) error {
	sh := &Shell{eng: eng, opts: opts, closeToTray: true}
	windowsOptions := application.WindowsOptions{}
	if port := os.Getenv("SSH_TUNNEL_DEBUG_PORT"); port != "" {
		// Lets scripts/webview-check.mjs inspect the real window over the
		// DevTools protocol. Never set in a normal install.
		windowsOptions.AdditionalBrowserArgs = []string{"--remote-debugging-port=" + port}
	}
	if id := os.Getenv("SSH_TUNNEL_INSTANCE_ID"); id != "" {
		// A test instance with its own lock needs its own WebView2 profile
		// too: processes that share one must use the same browser arguments.
		windowsOptions.WebviewUserDataPath = filepath.Join(os.TempDir(), "ssh-tunnel-webview-"+id)
	}
	app := application.New(application.Options{
		Name:        appName,
		Description: "把服务器上只监听本机的端口，通过加密的 SSH 连接映射到本地",
		Services:    []application.Service{application.NewService(sh)},
		Assets:      application.AssetOptions{Handler: http.FileServer(http.FS(ui))},
		Windows:     windowsOptions,
		// Launching again just brings the window back; a second instance
		// would fight over the same local ports.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               instanceID(),
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { sh.showWindow() },
		},
	})
	sh.app = app
	sh.win = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     appName,
		Width:     1000,
		Height:    720,
		MinWidth:  380,
		MinHeight: 480,
		Hidden:    opts.StartHidden,
		Windows:   application.WindowsWindow{Theme: application.SystemDefault, DisableMenu: true},
	})
	// A hook, not a listener: Wails closes the window from a listener itself,
	// and listeners run in parallel, so only cancelling from a hook (which
	// runs first and stops the listeners) keeps the window alive.
	sh.win.RegisterHook(events.Common.WindowClosing, sh.onClosing)

	sh.tray = app.SystemTray.New()
	sh.tray.SetIcon(assets.ICO)
	sh.tray.SetTooltip(appName)
	sh.tray.OnClick(func() { sh.showWindow() })

	ctx, cancel := context.WithCancel(context.Background())
	app.OnShutdown(func() {
		cancel()
		eng.Close()
	})
	// The engine only starts once the native side is up: events are pushed
	// to the window, which has to exist first.
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		unsubscribe := eng.Subscribe(sh.onEvent)
		app.OnShutdown(unsubscribe)
		netmon.Run(ctx, netmon.DefaultInterval, eng.NetworkChanged)
		eng.Start(ctx)
		sh.applySettings()
		sh.refreshMenu()
	})
	return app.Run()
}

// instanceID identifies the installation to the single-instance lock.
// SSH_TUNNEL_INSTANCE_ID gives a test run a lock of its own, so that it can
// run next to a copy the user has open without disturbing it.
func instanceID() string {
	if id := os.Getenv("SSH_TUNNEL_INSTANCE_ID"); id != "" {
		return id
	}
	return singleInstanceID
}

// handler answers the platform.* methods for the Windows shell.
type handler struct{ sh *Shell }

func (h handler) Info(context.Context) platform.Info {
	return platform.Info{
		ID:       "windows",
		Name:     appName,
		Version:  h.sh.opts.Version,
		Features: []string{platform.FeatureTray, platform.FeatureAutostart, platform.FeatureOpenURL, platform.FeatureImportKey},
		Settings: h.sh.platformSettings(),
	}
}

func (h handler) Call(_ context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "platform.openUrl":
		var p struct {
			URL string `json:"url"`
		}
		if err := platform.Decode(params, &p); err != nil || !platform.IsHTTPURL(p.URL) {
			return nil, &engine.APIError{Code: "invalid", Message: "只允许打开 http/https 链接"}
		}
		return nil, h.sh.app.Browser.OpenURL(p.URL)
	case "platform.importPrivateKey":
		return h.sh.importPrivateKey()
	case "platform.quit":
		h.sh.quit()
		return nil, nil
	}
	return nil, &engine.APIError{Code: "unsupported", Message: "当前运行环境不支持: " + method}
}

// importPrivateKey lets the user pick a private key file and returns its
// text. The dialog opens in the user's .ssh directory when there is one, and
// in the home directory otherwise; a cancelled dialog yields nil.
func (s *Shell) importPrivateKey() (any, error) {
	home, _ := os.UserHomeDir()
	path, err := s.app.Dialog.OpenFileWithOptions(&application.OpenFileDialogOptions{
		CanChooseFiles:  true,
		ShowHiddenFiles: true,
		Title:           "选择私钥文件",
		Directory:       platform.KeyDirectory(home),
	}).AttachToWindow(s.win).PromptForSingleSelection()
	if err != nil {
		return nil, &engine.APIError{Code: "io", Message: "无法打开文件对话框：" + err.Error()}
	}
	if path == "" {
		return nil, nil
	}
	return platform.ReadKeyFile(path)
}

// platformSettings returns the shell settings stored in the configuration
// with defaults filled in for the ones never touched. Closing the window
// hides to the tray by default: tunnels are meant to keep running in the
// background, and the tray menu has the way out.
func (s *Shell) platformSettings() map[string]any {
	p := map[string]any{"autostart": false, "closeToTray": true}
	cfg, err := s.eng.Call(context.Background(), "config.get", nil)
	if err != nil {
		return p
	}
	for k, v := range cfg.(engine.Config).Settings.Platform {
		p[k] = v
	}
	return p
}

// onEvent forwards every engine event to the window; the UI reloads the
// configuration itself when it sees a config event.
func (s *Shell) onEvent(ev engine.Event) {
	if data, err := json.Marshal(ev); err == nil {
		s.app.Event.Emit(EventName, string(data))
	}
	if ev.Type == engine.EventConfig {
		s.applySettings()
	}
	s.scheduleMenu()
}

func (s *Shell) showWindow() {
	application.InvokeAsync(func() {
		if s.win.IsMinimised() {
			s.win.Restore()
		}
		s.win.Show()
		s.win.Focus()
	})
}

func (s *Shell) quit() {
	s.mu.Lock()
	s.quitting = true
	s.mu.Unlock()
	application.InvokeAsync(s.app.Quit)
}

// onClosing hides the window instead of closing it, unless the user is
// quitting or turned the behaviour off.
func (s *Shell) onClosing(e *application.WindowEvent) {
	s.mu.Lock()
	hide := !s.quitting && s.closeToTray
	s.mu.Unlock()
	if !hide {
		return
	}
	e.Cancel()
	s.win.Hide()
}

// applySettings reads the shell settings the UI stored in the configuration.
func (s *Shell) applySettings() {
	p := s.platformSettings()
	if v, ok := p["closeToTray"].(bool); ok {
		s.mu.Lock()
		s.closeToTray = v
		s.mu.Unlock()
	}
	if v, ok := p["autostart"]; ok {
		if err := s.syncAutostart(v == true); err != nil {
			s.eng.Log(engine.LevelError, "设置开机自启失败："+err.Error())
		}
	}
}

// syncAutostart makes the registry match want.
func (s *Shell) syncAutostart(want bool) error {
	enabled, err := s.app.Autostart.IsEnabled()
	if err != nil {
		return err
	}
	switch {
	case want && !enabled:
		return s.app.Autostart.EnableWithOptions(application.AutostartOptions{
			Identifier: autostartID,
			Arguments:  []string{"--hidden"},
		})
	case !want && enabled:
		return s.app.Autostart.Disable()
	}
	return nil
}

// scheduleMenu rebuilds the tray menu and tooltip once the current burst of
// events has settled.
func (s *Shell) scheduleMenu() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.menuTimer == nil {
		s.menuTimer = time.AfterFunc(menuRefreshDelay, s.refreshMenu)
	}
}

func (s *Shell) refreshMenu() {
	s.mu.Lock()
	s.menuTimer = nil
	s.mu.Unlock()

	cfg, err := s.eng.Call(context.Background(), "config.get", nil)
	if err != nil {
		return
	}
	config := cfg.(engine.Config)
	st := s.eng.State()
	sig, summary := menuSignature(config, st), summarize(config, st)
	application.InvokeAsync(func() {
		s.mu.Lock()
		changed := sig != s.menuSig
		s.menuSig = sig
		s.mu.Unlock()
		s.tray.SetTooltip(summary)
		// Replacing the menu while it is open closes it, so only do it when
		// something the menu shows actually changed.
		if changed {
			s.tray.SetMenu(s.buildMenu(config, st))
		}
	})
}

func (s *Shell) buildMenu(cfg engine.Config, st engine.State) *application.Menu {
	menu := application.NewMenu()
	menu.Add("显示主窗口").OnClick(func(*application.Context) { s.showWindow() })
	if len(cfg.Servers) > 0 {
		menu.AddSeparator()
		for _, srv := range cfg.Servers {
			status, _ := statusOf(st, srv.ID)
			menu.AddSectionHeader(fmt.Sprintf("%s（%s）", srv.Name, stateLabel(status)))
			for _, tun := range srv.Tunnels {
				item := menu.AddCheckbox(tun.DisplayName(), tun.Enabled)
				id, enabled := tun.ID, tun.Enabled
				item.OnClick(func(*application.Context) {
					_, _ = s.eng.Call(context.Background(), "tunnel.setEnabled", mustJSON(map[string]any{"id": id, "enabled": !enabled}))
				})
			}
		}
		menu.AddSeparator()
		menu.Add("全部停止").OnClick(func(*application.Context) { s.stopAll(cfg) })
	}
	menu.AddSeparator()
	menu.Add("退出").OnClick(func(*application.Context) { s.quit() })
	return menu
}

func (s *Shell) stopAll(cfg engine.Config) {
	for _, srv := range cfg.Servers {
		for _, tun := range srv.Tunnels {
			if tun.Enabled {
				_, _ = s.eng.Call(context.Background(), "tunnel.setEnabled", mustJSON(map[string]any{"id": tun.ID, "enabled": false}))
			}
		}
	}
}

// menuSignature covers everything the menu shows. Latency and traffic are
// left out on purpose: they change constantly and must not rebuild the menu.
func menuSignature(cfg engine.Config, st engine.State) string {
	var b strings.Builder
	for _, srv := range cfg.Servers {
		status, _ := statusOf(st, srv.ID)
		fmt.Fprintf(&b, "%s %s;", srv.Name, status.State)
		for _, tun := range srv.Tunnels {
			fmt.Fprintf(&b, "%s=%v,", tun.DisplayName(), tun.Enabled)
		}
	}
	return b.String()
}

func summarize(cfg engine.Config, st engine.State) string {
	if len(cfg.Servers) == 0 {
		return appName
	}
	online := 0
	for _, srv := range cfg.Servers {
		if status, ok := statusOf(st, srv.ID); ok && status.State == engine.StateConnected {
			online++
		}
	}
	return fmt.Sprintf("%s · %d/%d 在线", appName, online, len(cfg.Servers))
}

func statusOf(st engine.State, id string) (engine.ServerStatus, bool) {
	for _, s := range st.Servers {
		if s.ID == id {
			return s, true
		}
	}
	return engine.ServerStatus{}, false
}

func stateLabel(status engine.ServerStatus) string {
	switch status.State {
	case engine.StateConnected:
		return "在线"
	case engine.StateConnecting:
		return "连接中"
	case engine.StateReconnecting:
		return "重连中"
	case engine.StateError:
		return "需要处理"
	default:
		return "未启用"
	}
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}
