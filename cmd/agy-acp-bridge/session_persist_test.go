package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACPSessionPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "sessions.json")
	t.Setenv("AGY_PROXY_SESSION_FILE", path)
	e := startACP(t)
	p := startSessionStore(path)
	t.Cleanup(p.stop)
	e.post("persist-key", body("["+um("unique-private-message-928374")+"]", ""))
	p.flush()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("ACP session state was not persisted:", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "unique-private-message-928374") {
		t.Fatal("message content was persisted")
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file permissions %o", fi.Mode().Perm())
	}
	dir, _ := os.Stat(filepath.Dir(path))
	if dir.Mode().Perm() != 0o700 {
		t.Fatalf("directory permissions %o", dir.Mode().Perm())
	}
}

func TestACPPersistLimits(t *testing.T) {
	t.Cleanup(func() {
		mu.Lock()
		sessions, sessionOrder, acpSess = map[string][]conv{}, nil, map[string]*asess{}
		mu.Unlock()
	})
	path := filepath.Join(t.TempDir(), "sessions.json")
	state := savedSessions{Version: 1, Sessions: map[string][]savedConv{}, ACP: map[string]savedACP{}}
	for i := 0; i < sessionsMax+2; i++ {
		key := fmt.Sprintf("key-%03d", i)
		state.Order = append(state.Order, key)
		for j := 0; j < convsPerSession+2; j++ {
			id := fmt.Sprintf("%s-%d", key, j)
			state.Sessions[key] = append(state.Sessions[key], savedConv{ID: id})
			state.ACP[id] = savedACP{Model: "model"}
		}
	}
	b, _ := json.Marshal(state)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	p := startSessionStore(path)
	t.Cleanup(p.stop)
	mu.Lock()
	defer mu.Unlock()
	if len(sessionOrder) != sessionsMax || sessionOrder[0] != "key-002" ||
		len(sessions["key-002"]) != convsPerSession || len(acpSess) != sessionsMax*convsPerSession {
		t.Fatalf("limits not respected: order=%d first=%s conversations=%d acp=%d", len(sessionOrder), sessionOrder[0], len(sessions["key-002"]), len(acpSess))
	}
}

func TestACPPersistGeminiSwitch(t *testing.T) {
	e := startACP(t)
	path := filepath.Join(t.TempDir(), "sessions.json")
	p := startSessionStore(path)
	u1, a1, u2 := um("MODE:echo <<one>>"), am("one"), um("MODE:echo <<two>>")
	e.post("k", switchBody("gemini-4-neon-medium", u1))
	p.stop()
	acpShutdown()
	mu.Lock()
	sessions, sessionOrder, acpSess, bridges = map[string][]conv{}, nil, map[string]*asess{}, map[string]*asess{}
	mu.Unlock()
	p = startSessionStore(path)
	t.Cleanup(p.stop)
	r := parseReply(t, e.post("k", switchBody("gemini-4-hydrogen-low", u1+","+a1+","+u2)))
	models := e.in("session/set_model")
	prompts := promptTexts(e)
	if r.text != "two" || len(e.in("session/new")) != 1 || len(e.in("session/resume")) != 1 ||
		len(models) != 2 || get(models[1], "modelId") != "gemini-4-hydrogen-low" ||
		strings.Contains(prompts[1], "one") {
		t.Fatalf("model switch after restart: reply=%+v models=%v prompts=%v", r, models, prompts)
	}
}

func TestACPPersistInvalidAndOff(t *testing.T) {
	t.Cleanup(func() {
		mu.Lock()
		sessions, sessionOrder, acpSess = map[string][]conv{}, nil, map[string]*asess{}
		mu.Unlock()
	})
	for _, input := range []string{"{broken", `{"version":99}`} {
		t.Run(input, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sessions.json")
			if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			sessions, sessionOrder, acpSess = map[string][]conv{"stale": {{id: "stale"}}}, []string{"stale"}, map[string]*asess{"stale": {id: "stale"}}
			mu.Unlock()
			p := startSessionStore(path)
			mu.Lock()
			n := len(sessions) + len(acpSess)
			mu.Unlock()
			if n != 0 {
				t.Fatal("invalid file restored sessions")
			}
			p.stop()
		})
	}
	t.Setenv("AGY_PROXY_SESSION_FILE", "off")
	if sessionFile() != "off" {
		t.Fatal("off not respected")
	}
	p := startSessionStore("off")
	p.flush()
	p.stop()
	mu.Lock()
	defer mu.Unlock()
	if activeSessionStore != nil {
		t.Fatal("off activated persistence")
	}
}

func TestACPPersistDebounce(t *testing.T) {
	e := startACP(t)
	path := filepath.Join(t.TempDir(), "sessions.json")
	p := startSessionStore(path)
	t.Cleanup(p.stop)
	var fire func()
	writes := 0
	p.after = func(_ time.Duration, f func()) *time.Timer {
		fire = f
		return time.NewTimer(time.Hour)
	}
	p.onWrite = func() { writes++ }
	e.post("k", body("["+um("first")+"]", ""))
	mu.Lock()
	first := p.timer
	if first == nil {
		mu.Unlock()
		t.Fatal("no save scheduled")
	}
	for i := 0; i < 50; i++ {
		scheduleSessionSave()
	}
	if p.timer != first {
		mu.Unlock()
		t.Fatal("burst created multiple timers")
	}
	first.Stop()
	mu.Unlock()
	if fire == nil {
		t.Fatal("no timer callback")
	}
	fire()
	if writes != 1 {
		t.Fatalf("burst caused %d writes, want 1", writes)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestACPPersistRestart(t *testing.T) {
	for _, fail := range []string{"", "all"} {
		t.Run("failure="+fail, func(t *testing.T) {
			e := startACP(t, "FAKE_RESUME_FAIL", fail)
			path := filepath.Join(t.TempDir(), "sessions.json")
			p := startSessionStore(path)
			u1, a1, u2 := um("first-private"), am("ok"), um("MODE:echo <<second>>")
			e.post("k", body("["+u1+"]", toolsA))
			p.stop()
			acpShutdown()
			mu.Lock()
			sessions, sessionOrder, acpSess, bridges = map[string][]conv{}, nil, map[string]*asess{}, map[string]*asess{}
			mu.Unlock()
			p = startSessionStore(path)
			t.Cleanup(p.stop)
			mu.Lock()
			acpSweep()
			restored := acpSess["fake-1"]
			list := sessions["k"]
			order := append([]string(nil), sessionOrder...)
			mu.Unlock()
			if restored == nil || restored.child != nil || restored.users != 0 {
				t.Fatal("referenced session was not restored in unopened state")
			}
			if restored.toolsKey != sha("alpha") || restored.model == "" ||
				len(order) != 1 || order[0] != "k" || len(list) != 1 || list[0].id != "fake-1" ||
				len(list[0].hashes) != 1 || list[0].sys == "" {
				t.Fatalf("incomplete round trip: session=%+v conversations=%+v order=%v", restored, list, order)
			}
			e.post("k", body("["+u1+","+a1+","+u2+"]", toolsA))
			resumes := e.in("session/resume")
			if len(resumes) != 1 || get(resumes[0], "sessionId") != "fake-1" {
				t.Fatalf("resume calls: %v", resumes)
			}
			servers, _ := get(resumes[0], "mcpServers").([]any)
			if len(servers) != 1 || get(servers[0], "name") != "ocb0" {
				t.Fatalf("restored session did not acquire a slot: %v", servers)
			}
			prompts := promptTexts(e)
			last := prompts[len(prompts)-1]
			if fail == "" {
				if len(e.in("session/new")) != 1 || strings.Contains(last, "first-private") || !strings.Contains(last, "second") {
					t.Fatalf("expected delta only: %q", last)
				}
			} else if len(e.in("session/new")) != 2 || len(e.in("session/load")) != 1 || !strings.Contains(last, "first-private") {
				t.Fatalf("expected full history after failed reopen: %q", last)
			}
			if fail == "all" {
				p.flush()
				b, err := os.ReadFile(path)
				if err != nil || strings.Contains(string(b), `"fake-1"`) {
					t.Fatalf("failed session still persisted: %s, %v", b, err)
				}
			}
		})
	}
}
