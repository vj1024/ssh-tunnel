package engine

import (
	"bytes"
	"context"
	"encoding/json"
)

// Call invokes an API method. params is a JSON object or empty; the result
// is JSON serializable and failures are *APIError.
//
//	config.get        → Config
//	server.save       {server}                → Server   (create or update)
//	server.delete     {id}
//	server.retry      {id}                    probe a live session now, else reconnect without waiting
//	tunnel.setEnabled {id, enabled}
//	hostkey.confirm   {serverId, fingerprint}  pin the host key shown to the user
//	key.check         {privateKey, keyPassphrase?} → {type}  or key_needs_passphrase / invalid_key
//	settings.save     {settings}              → Settings
//	state.get         → State
//	logs.get          {afterSeq?, limit?}     → LogsPage
//	logs.clear
func (e *Engine) Call(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "config.get":
		return e.config(), nil
	case "server.save":
		var p struct {
			Server Server `json:"server"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		return e.saveServer(p.Server)
	case "server.delete":
		var p struct {
			ID string `json:"id"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		return nil, e.deleteServer(p.ID)
	case "server.retry":
		var p struct {
			ID string `json:"id"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		return nil, e.retryServer(p.ID)
	case "tunnel.setEnabled":
		var p struct {
			ID      string `json:"id"`
			Enabled bool   `json:"enabled"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		return nil, e.setTunnelEnabled(p.ID, p.Enabled)
	case "hostkey.confirm":
		var p struct {
			ServerID    string `json:"serverId"`
			Fingerprint string `json:"fingerprint"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		return nil, e.confirmHostKey(p.ServerID, p.Fingerprint)
	case "key.check":
		var p struct {
			PrivateKey    string `json:"privateKey"`
			KeyPassphrase string `json:"keyPassphrase"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		if keyType, kerr := CheckKey(p.PrivateKey, p.KeyPassphrase); kerr != nil {
			return nil, kerr
		} else {
			return map[string]any{"type": keyType}, nil
		}
	case "settings.save":
		var p struct {
			Settings Settings `json:"settings"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		return e.saveSettings(p.Settings)
	case "state.get":
		return e.State(), nil
	case "logs.get":
		var p struct {
			AfterSeq uint64 `json:"afterSeq"`
			Limit    int    `json:"limit"`
		}
		if err := decodeParams(params, &p); err != nil {
			return nil, invalidf("参数错误: %v", err)
		}
		if p.Limit <= 0 || p.Limit > logCapacity {
			p.Limit = 500
		}
		entries, last := e.logs.query(p.AfterSeq, p.Limit)
		if entries == nil {
			entries = []LogEntry{}
		}
		return LogsPage{Entries: entries, LastSeq: last}, nil
	case "logs.clear":
		e.logs.clear()
		return nil, nil
	}
	return nil, &APIError{Code: "unknown_method", Message: "未知的方法: " + method}
}

func decodeParams(raw json.RawMessage, v any) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func (e *Engine) saveServer(in Server) (Server, error) {
	var saved Server
	err := e.update(true, func(cfg *Config) error {
		s := in.Clone()
		if s.Tunnels == nil {
			s.Tunnels = []Tunnel{}
		}
		if old, _, ok := cfg.FindServer(s.ID); ok {
			if old.Host != s.Host || old.Port != s.Port {
				// A different endpoint is a different machine: it has to be confirmed again.
				s.HostKey, s.KeyType = "", ""
			} else if s.HostKey == "" {
				// Same endpoint and the client did not send the key: keep what
				// was confirmed instead of asking again.
				s.HostKey, s.KeyType = old.HostKey, old.KeyType
			}
		}
		one := Config{Servers: []Server{s}}
		one.Normalize()
		s = one.Servers[0]
		if _, i, ok := cfg.FindServer(s.ID); ok {
			cfg.Servers[i] = s
		} else {
			cfg.Servers = append(cfg.Servers, s)
		}
		if err := cfg.Validate(); err != nil {
			return err
		}
		saved = s
		return nil
	})
	if err != nil {
		return Server{}, err
	}
	return saved, nil
}

func (e *Engine) deleteServer(id string) error {
	return e.update(true, func(cfg *Config) error {
		_, i, ok := cfg.FindServer(id)
		if !ok {
			return notFoundf("服务器不存在")
		}
		cfg.Servers = append(cfg.Servers[:i], cfg.Servers[i+1:]...)
		return nil
	})
}

func (e *Engine) retryServer(id string) error {
	if _, ok := e.server(id); !ok {
		return notFoundf("服务器不存在")
	}
	e.runMu.Lock()
	c := e.conns[id]
	e.runMu.Unlock()
	if c != nil {
		c.retryNow()
	} else {
		e.reconcile()
	}
	return nil
}

func (e *Engine) setTunnelEnabled(id string, enabled bool) error {
	return e.update(true, func(cfg *Config) error {
		_, _, i, j, ok := cfg.FindTunnel(id)
		if !ok {
			return notFoundf("隧道不存在")
		}
		cfg.Servers[i].Tunnels[j].Enabled = enabled
		return cfg.Validate()
	})
}

// confirmHostKey pins the fingerprint after the user accepted it. The value
// must match what the server last presented, so the UI cannot pin anything
// it was not actually shown.
func (e *Engine) confirmHostKey(serverID, fingerprint string) error {
	if fingerprint == "" {
		return invalidf("指纹不能为空")
	}
	e.runMu.Lock()
	c := e.conns[serverID]
	e.runMu.Unlock()
	if c != nil {
		if shown, _ := c.presentedHostKey(); shown != "" && shown != fingerprint {
			return invalidf("服务器返回的指纹已变化，请刷新后重新确认")
		}
	}
	return e.update(true, func(cfg *Config) error {
		s, i, ok := cfg.FindServer(serverID)
		if !ok {
			return notFoundf("服务器不存在")
		}
		s.HostKey = fingerprint
		if c != nil {
			if _, keyType := c.presentedHostKey(); keyType != "" {
				s.KeyType = keyType
			}
		}
		cfg.Servers[i] = s
		return nil
	})
}

func (e *Engine) saveSettings(in Settings) (Settings, error) {
	var saved Settings
	err := e.update(false, func(cfg *Config) error {
		s := in
		if s.Lang == "" {
			s.Lang = "zh"
		}
		if s.Theme == "" {
			s.Theme = "system"
		}
		if s.Platform == nil {
			s.Platform = map[string]any{}
		}
		cfg.Settings = s
		saved = s
		return nil
	})
	if err != nil {
		return Settings{}, err
	}
	return saved, nil
}
