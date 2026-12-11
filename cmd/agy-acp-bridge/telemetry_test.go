package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func hasTelemetryOffFlag(argsLine string) bool {
	for _, field := range strings.Fields(argsLine) {
		if field == "--disable-telemetry" {
			return true
		}
	}
	return false
}

func acpArgsLine(t *testing.T, e *acpEnv) string {
	t.Helper()
	for _, l := range e.lines() {
		if strings.HasPrefix(l, "EV args ") {
			return strings.TrimPrefix(l, "EV args ")
		}
	}
	t.Fatalf("missing EV args line in fake agy log:\n%s", strings.Join(e.lines(), "\n"))
	return ""
}

func TestACPTelemetryFlag(t *testing.T) {
	modes := []struct {
		name string
		lean string
	}{
		{"lean", "1"},
		{"standard", "0"},
	}
	cases := []struct {
		name    string
		val     string
		unset   bool
		wantOff bool
	}{
		{"unset", "", true, false},
		{"empty", "", false, false},
		{"on", "on", false, false},
		{"off", "off", false, true},
		{"invalid", "bogus", false, false},
	}

	for _, mode := range modes {
		for _, tc := range cases {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				if tc.unset {
					t.Setenv("AGY_PROXY_AGY_TELEMETRY", "")
					os.Unsetenv("AGY_PROXY_AGY_TELEMETRY")
				}
				env := []string{"AGY_PROXY_ACP_LEAN", mode.lean}
				if !tc.unset {
					env = append(env, "AGY_PROXY_AGY_TELEMETRY", tc.val)
				}
				e := startACP(t, env...)
				r := parseReply(t, e.post("k", body("["+um("MODE:echo <<ok>>")+"]", "")))
				if r.text != "ok" {
					t.Fatalf("unexpected reply: %+v", r)
				}
				argsLine := acpArgsLine(t, e)
				if got := hasTelemetryOffFlag(argsLine); got != tc.wantOff {
					t.Fatalf("mode=%s val=%q (unset=%v): --disable-telemetry=%v, want %v; args=%q",
						mode.name, tc.val, tc.unset, got, tc.wantOff, argsLine)
				}
				if mode.lean == "1" && e.count("EV lean agent") != 1 {
					t.Fatalf("expected lean agent for lean mode")
				}
			})
		}
	}
}

func TestPrintBackendTelemetryFlag(t *testing.T) {
	cases := []struct {
		name    string
		val     string
		unset   bool
		wantOff bool
	}{
		{"unset", "", true, false},
		{"empty", "", false, false},
		{"on", "on", false, false},
		{"off", "off", false, true},
		{"invalid", "bogus", false, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.unset {
				t.Setenv("AGY_PROXY_AGY_TELEMETRY", "")
				os.Unsetenv("AGY_PROXY_AGY_TELEMETRY")
			} else {
				t.Setenv("AGY_PROXY_AGY_TELEMETRY", tc.val)
			}
			log := useStubAgy(t, "")
			mu.Lock()
			sessions, sessionOrder = map[string][]conv{}, nil
			s := newSink(true, "id", 1, "m")
			startRun(startOpts{model: "m", prompt: "FULL", fullPrompt: "FULL", sink: s})
			mu.Unlock()
			waitFor(t, "print run to finish", func() bool { return s.ended })

			var argsLine string
			for _, l := range strings.Split(log(), "\n") {
				if strings.HasPrefix(l, "ARGS: ") {
					argsLine = strings.TrimPrefix(l, "ARGS: ")
					break
				}
			}
			if argsLine == "" {
				t.Fatalf("missing ARGS line in stub log:\n%s", log())
			}
			if got := hasTelemetryOffFlag(argsLine); got != tc.wantOff {
				t.Fatalf("val=%q (unset=%v): --disable-telemetry=%v, want %v; args=%q",
					tc.val, tc.unset, got, tc.wantOff, argsLine)
			}
		})
	}
}

func TestTelemetryStartupLogs(t *testing.T) {
	startProxy := func(t *testing.T, extraEnv ...string) (string, func() string) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := fmt.Sprintf("%d", ln.Addr().(*net.TCPAddr).Port)
		ln.Close()

		dir := t.TempDir()
		f, err := os.CreateTemp(dir, "proxy-out")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0])
		cmd.Stdout, cmd.Stderr = f, f
		env := append([]string{}, os.Environ()...)
		env = append(env,
			"FAKE_PROXY_MAIN=1",
			"AGY_PROXY_HOST=127.0.0.1",
			"AGY_PROXY_PORT="+port,
			"AGY_PROXY_TOKEN=tok",
			"AGY_PROXY_ACP_CWD="+filepath.Join(dir, "cwd"),
			"AGY_PROXY_SESSION_FILE=off",
		)
		env = append(env, extraEnv...)
		cmd.Env = env
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})

		out := func() string { b, _ := os.ReadFile(f.Name()); return string(b) }
		var base string
		for i := 0; i < 100 && base == ""; i++ {
			time.Sleep(20 * time.Millisecond)
			if m := regexp.MustCompile(`listening on (http://\S+)`).FindStringSubmatch(out()); m != nil {
				base = m[1]
			}
		}
		if base == "" {
			t.Fatalf("proxy did not start:\n%s", out())
		}
		return base, out
	}

	t.Run("invalid logs one startup warning without value content and keeps default", func(t *testing.T) {
		e := startACP(t, "AGY_PROXY_ACP_LEAN", "") // puts fake agy on PATH and sets FAKE_LOG
		base, out := startProxy(t, "AGY_PROXY_BACKEND=acp", "AGY_PROXY_AGY_TELEMETRY=secret-bogus-val")
		req, _ := http.NewRequest("POST", base+"/v1/chat/completions", strings.NewReader(body("["+um("MODE:echo <<ok>>")+"]", "")))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if r := parseReply(t, string(b)); r.text != "ok" {
			t.Fatalf("unexpected reply: %q", b)
		}

		logs := out()
		warnCount := 0
		for _, line := range strings.Split(logs, "\n") {
			if strings.Contains(line, "AGY_PROXY_AGY_TELEMETRY") {
				warnCount++
			}
		}
		if warnCount != 1 {
			t.Fatalf("expected 1 startup warning for invalid AGY_PROXY_AGY_TELEMETRY, got %d:\n%s", warnCount, logs)
		}
		if strings.Contains(logs, "secret-bogus-val") {
			t.Fatalf("startup warning must not include invalid env value content:\n%s", logs)
		}
		if strings.Contains(logs, "agy telemetry disabled") {
			t.Fatalf("unexpected disabled log for invalid value:\n%s", logs)
		}
		if hasTelemetryOffFlag(acpArgsLine(t, e)) {
			t.Fatalf("invalid value must keep default (no --disable-telemetry)")
		}
	})

	for _, backend := range []string{"acp", "print"} {
		t.Run("off logs once at startup for "+backend, func(t *testing.T) {
			_, out := startProxy(t, "AGY_PROXY_BACKEND="+backend, "AGY_PROXY_AGY_TELEMETRY=off")
			logs := out()
			if n := strings.Count(logs, "agy telemetry disabled (--disable-telemetry)"); n != 1 {
				t.Fatalf("expected 1 disabled log line for %s, got %d:\n%s", backend, n, logs)
			}
		})
	}

	for _, tc := range []struct {
		name string
		env  []string
	}{
		{"on", []string{"AGY_PROXY_BACKEND=acp", "AGY_PROXY_AGY_TELEMETRY=on"}},
		{"empty", []string{"AGY_PROXY_BACKEND=acp", "AGY_PROXY_AGY_TELEMETRY="}},
	} {
		t.Run(tc.name+" logs neither warning nor disabled", func(t *testing.T) {
			_, out := startProxy(t, tc.env...)
			logs := out()
			if strings.Contains(logs, "AGY_PROXY_AGY_TELEMETRY") || strings.Contains(logs, "telemetry disabled") {
				t.Fatalf("unexpected telemetry log for %s:\n%s", tc.name, logs)
			}
		})
	}
}
