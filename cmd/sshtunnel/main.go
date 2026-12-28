// Command sshtunnel runs the tunnel engine without a platform shell: it
// serves the web UI and the JSON API on a loopback port. Use it on servers
// and NAS boxes, or while developing the UI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/vj1024/ssh-tunnel"
	"github.com/vj1024/ssh-tunnel/engine"
	"github.com/vj1024/ssh-tunnel/internal/platform"
	"github.com/vj1024/ssh-tunnel/internal/securestore"
)

// Version is reported to the UI. scripts/build-windows.sh sets it from the
// VERSION file.
var Version = "dev"

func main() {
	var (
		addr string
		data string
		open bool
	)
	flag.StringVar(&addr, "addr", "127.0.0.1:7390", "HTTP listen `address`")
	flag.StringVar(&data, "data", "", "data `directory` (default: <user config dir>/ssh-tunnel)")
	flag.BoolVar(&open, "open", false, "open the UI in the default browser")
	flag.Parse()
	log.SetFlags(log.Ltime)

	if data == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		data = filepath.Join(dir, "ssh-tunnel")
	}
	eng, err := engine.New(securestore.File(filepath.Join(data, "config.json")), nil)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	eng.Start(ctx)
	defer eng.Close()

	// Without a window the log is only visible on stderr.
	eng.Subscribe(func(ev engine.Event) {
		if entry, ok := ev.Data.(engine.LogEntry); ok {
			log.Printf("[%s] %s", entry.Level, entry.Message)
		}
	})

	assets, err := sshtunnel.WebAssets()
	if err != nil {
		log.Fatal(err)
	}
	h := &handler{eng: eng, assets: assets}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	h.host, h.port = splitHostPort(ln.Addr().String())
	go srv.Serve(ln)
	url := "http://" + ln.Addr().String()
	fmt.Println("SSH Tunnel 正在运行:", url)
	if open {
		_ = platform.OpenURL(url)
	}

	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
}

func splitHostPort(addr string) (string, string) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, ""
	}
	return host, port
}

type handler struct {
	eng    *engine.Engine
	assets fs.FS
	host   string
	port   string
}

type callRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type callResponse struct {
	OK     bool             `json:"ok"`
	Result any              `json:"result,omitempty"`
	Error  *engine.APIError `json:"error,omitempty"`
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/call":
		h.call(w, r)
	case r.URL.Path == "/api/events":
		h.events(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		http.Error(w, "not found", http.StatusNotFound)
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		h.static(w, r)
	}
}

func (h *handler) call(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// A JSON content type forces a CORS preflight on cross-origin requests,
	// which we never approve, and the Host/Origin checks stop DNS rebinding.
	// Together they keep a random web page from driving the local API.
	if !h.trusted(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	var req callRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, callResponse{Error: &engine.APIError{Code: "bad_request", Message: "请求无法解析: " + err.Error()}})
		return
	}
	res, err := platform.Call(r.Context(), h.eng, headless{}, req.Method, req.Params)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, callResponse{Error: apiError(err)})
		return
	}
	writeJSON(w, http.StatusOK, callResponse{OK: true, Result: res})
}

func (h *handler) trusted(r *http.Request) bool {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != h.port {
		return false
	}
	// Bound to a specific address: only that address and loopback names are
	// accepted. Bound to a wildcard, the caller opted in to remote access.
	specific := h.host != "0.0.0.0" && h.host != "::" && h.host != ""
	if specific && host != h.host && !isLoopbackName(host) {
		return false
	}
	origin := r.Header.Get("Origin")
	return origin == "" || origin == "http://"+r.Host
}

func isLoopbackName(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func apiError(err error) *engine.APIError {
	var apiErr *engine.APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return &engine.APIError{Code: "internal", Message: err.Error()}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// events streams engine events over SSE.
func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	if !h.trusted(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	// The subscriber must never block the engine, so events hop through a
	// queue; if the client falls behind, state events are simply superseded.
	queue := make(chan engine.Event, 256)
	unsubscribe := h.eng.Subscribe(func(ev engine.Event) {
		select {
		case queue <- ev:
		default:
		}
	})
	defer unsubscribe()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-queue:
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// static serves the web UI, falling back to index.html for unknown paths.
func (h *handler) static(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" || name == "." {
		name = "index.html"
	}
	if f, err := h.assets.Open(name); err == nil {
		f.Close()
		if name == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.FileServerFS(h.assets).ServeHTTP(w, r)
		return
	}
	if path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}
	index, err := fs.ReadFile(h.assets, "index.html")
	if err != nil {
		http.Error(w, "UI not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(index)
}

// headless answers platform.* without a window system.
type headless struct{}

func (headless) Info(context.Context) platform.Info {
	return platform.Info{
		ID:       "headless",
		Name:     "SSH Tunnel (headless)",
		Version:  Version,
		Features: []string{platform.FeatureOpenURL},
		Settings: map[string]any{},
	}
}

func (headless) Call(_ context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "platform.openUrl":
		var p struct {
			URL string `json:"url"`
		}
		if err := platform.Decode(params, &p); err != nil || !platform.IsHTTPURL(p.URL) {
			return nil, &engine.APIError{Code: "invalid", Message: "只允许打开 http/https 链接"}
		}
		return nil, platform.OpenURL(p.URL)
	}
	return nil, &engine.APIError{Code: "unsupported", Message: "无界面模式不支持: " + method}
}
