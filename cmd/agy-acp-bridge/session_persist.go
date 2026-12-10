package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type savedConv struct {
	ID     string   `json:"id"`
	Model  string   `json:"model"`
	Sys    string   `json:"sys"`
	Hashes []string `json:"hashes"`
}

type savedACP struct {
	ToolsKey string `json:"toolsKey"`
	Model    string `json:"model"`
}

type savedSessions struct {
	Version  int                    `json:"version"`
	Order    []string               `json:"order"`
	Sessions map[string][]savedConv `json:"sessions"`
	ACP      map[string]savedACP    `json:"acp"`
}

type sessionStore struct {
	path    string
	timer   *time.Timer // guarded by mu
	dirty   bool        // guarded by mu
	write   sync.Mutex
	after   func(time.Duration, func()) *time.Timer
	onWrite func()
}

var activeSessionStore *sessionStore // guarded by mu

func sessionFile() string {
	return envStr("AGY_PROXY_SESSION_FILE", filepath.Join(cacheHome(), "agy-proxy", "acp-sessions.json"))
}

func startSessionStore(path string) *sessionStore {
	p := &sessionStore{path: path, after: time.AfterFunc}
	if path != "off" {
		if err := p.load(); err != nil {
			logf("cannot load ACP sessions: %v", err)
			mu.Lock()
			sessions, sessionOrder, acpSess = map[string][]conv{}, nil, map[string]*asess{}
			clearSysCache()
			mu.Unlock()
		}
		mu.Lock()
		activeSessionStore = p
		mu.Unlock()
	}
	return p
}

func (p *sessionStore) load() error {
	data, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state savedSessions
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	if state.Version != 1 {
		return fmt.Errorf("unsupported version %d", state.Version)
	}
	restored := map[string][]conv{}
	order := []string{}
	acps := map[string]*asess{}
	seen := map[string]bool{}
	for _, key := range state.Order {
		if seen[key] {
			continue
		}
		seen[key] = true
		for _, c := range state.Sessions[key] {
			a, ok := state.ACP[c.ID]
			if !ok || c.ID == "" {
				continue
			}
			restored[key] = append(restored[key], conv{c.ID, c.Model, c.Sys, c.Hashes})
			acps[c.ID] = &asess{id: c.ID, toolsKey: a.ToolsKey, model: a.Model}
			if len(restored[key]) == convsPerSession {
				break
			}
		}
		if len(restored[key]) > 0 {
			order = append(order, key)
		}
	}
	if len(order) > sessionsMax {
		for _, key := range order[:len(order)-sessionsMax] {
			delete(restored, key)
		}
		order = order[len(order)-sessionsMax:]
	}
	mu.Lock()
	sessions, sessionOrder, acpSess = restored, order, acps
	clearSysCache()
	acpSweep()
	mu.Unlock()
	return nil
}

// scheduleSessionSave is called with mu held. A burst shares one timer.
func scheduleSessionSave() {
	p := activeSessionStore
	if p == nil || !acpMode {
		return
	}
	p.dirty = true
	if p.timer != nil {
		return
	}
	p.timer = p.after(10*time.Second, func() {
		mu.Lock()
		p.dirty = false
		mu.Unlock()
		p.flush()
		mu.Lock()
		p.timer = nil
		if activeSessionStore == p && p.dirty {
			scheduleSessionSave()
		}
		mu.Unlock()
	})
}

func (p *sessionStore) flush() {
	if p.path == "off" {
		return
	}
	p.write.Lock()
	defer p.write.Unlock()
	mu.Lock()
	state := savedSessions{Version: 1, Order: append([]string(nil), sessionOrder...), Sessions: map[string][]savedConv{}, ACP: map[string]savedACP{}}
	for key, list := range sessions {
		for _, c := range list {
			if a := acpSess[c.id]; a != nil {
				state.Sessions[key] = append(state.Sessions[key], savedConv{c.id, c.model, c.sys, append([]string(nil), c.hashes...)})
				state.ACP[c.id] = savedACP{a.toolsKey, a.model}
			}
		}
	}
	mu.Unlock()
	if err := writeSessionFile(p.path, state); err != nil {
		logf("cannot save ACP sessions: %v", err)
	}
	if p.onWrite != nil {
		p.onWrite()
	}
}

func writeSessionFile(path string, state savedSessions) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".acp-sessions-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (p *sessionStore) stop() {
	mu.Lock()
	if activeSessionStore == p {
		activeSessionStore = nil
	}
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	mu.Unlock()
	p.flush()
}
