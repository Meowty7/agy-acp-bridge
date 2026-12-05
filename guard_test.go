package main

import (
	"crypto/sha256"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func withToken(t *testing.T, token string) {
	t.Helper()
	saved := tokenDigest
	t.Cleanup(func() { tokenDigest = saved })
	tokenDigest = sha256.Sum256([]byte(token))
}

// Header sets and the decision proxy.mjs's refusal() makes for each (token "tok").
func TestRefusal(t *testing.T) {
	withToken(t, "tok")
	for _, c := range loadExpected(t).Refusals {
		h := http.Header{}
		for _, e := range mustParse(t, c.Headers).(obj) {
			h.Add(e.k, e.v.(string))
		}
		code, msg := refusal(h)
		if c.Want == nil {
			if code != 0 {
				t.Errorf("%s: refused with %d %q, want accepted", c.Headers, code, msg)
			}
			continue
		}
		if wc, wm := int(c.Want[0].(float64)), c.Want[1].(string); code != wc || msg != wm {
			t.Errorf("%s: got %d %q, want %d %q", c.Headers, code, msg, wc, wm)
		}
	}
}

// Node joins repeated Origin headers with ", " (so two empty ones are a non-empty origin)
// and keeps only the first Authorization and Content-Type.
func TestRefusalWithRepeatedHeaders(t *testing.T) {
	withToken(t, "tok")
	mk := func(kv ...string) http.Header {
		h := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			h.Add(kv[i], kv[i+1])
		}
		return h
	}
	for _, c := range []struct {
		name string
		h    http.Header
		want int
	}{
		{"two empty origins", mk("Origin", "", "Origin", "", "Content-Type", "application/json", "Authorization", "Bearer tok"), 403},
		{"one empty origin", mk("Origin", "", "Content-Type", "application/json", "Authorization", "Bearer tok"), 0},
		{"bad token first", mk("Content-Type", "application/json", "Authorization", "Bearer bad", "Authorization", "Bearer tok"), 401},
		{"good token first", mk("Content-Type", "application/json", "Authorization", "Bearer tok", "Authorization", "Bearer bad"), 0},
		{"text type first", mk("Content-Type", "text/plain", "Content-Type", "application/json", "Authorization", "Bearer tok"), 415},
	} {
		if code, _ := refusal(c.h); code != c.want {
			t.Errorf("%s: %d, want %d", c.name, code, c.want)
		}
	}
}

// Header bytes are read as latin1, as Node does: a UTF-8 non-breaking space is two characters
// and no separator, a lone 0xA0 byte is one and is.
func TestRefusalReadsHeaderBytesAsLatin1(t *testing.T) {
	withToken(t, "tok")
	h := func(auth string) http.Header {
		return http.Header{"Content-Type": {"application/json"}, "Authorization": {auth}}
	}
	if code, _ := refusal(h("Bearer tok")); code != 401 { // C2 A0 on the wire
		t.Errorf("utf-8 nbsp: %d, want 401", code)
	}
	if code, _ := refusal(h("Bearer\xa0tok")); code != 0 {
		t.Errorf("latin1 nbsp: %d, want accepted", code)
	}
}

func TestPathname(t *testing.T) {
	for _, c := range loadExpected(t).Pathnames {
		if got := pathname(c.Target); got != c.Want {
			t.Errorf("new URL(%q, base).pathname = %q, want %q", c.Target, got, c.Want)
		}
	}
}

func TestLoadToken(t *testing.T) {
	saved := tokenFile
	defer func() { tokenFile = saved }()
	t.Setenv("AGY_PROXY_TOKEN", "from-env")
	if got := loadToken(); got != "from-env" {
		t.Errorf("env token: %q", got)
	}
	t.Setenv("AGY_PROXY_TOKEN", "")
	tokenFile = filepath.Join(t.TempDir(), "sub", "token")
	created := loadToken() // no file: made, mode 600, in a mode 700 directory
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`).MatchString(created) {
		t.Errorf("generated token %q", created)
	}
	if st, err := os.Stat(tokenFile); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("token file: %v %v", st, err)
	}
	if st, _ := os.Stat(filepath.Dir(tokenFile)); st.Mode().Perm() != 0o700 {
		t.Errorf("token dir mode %v", st.Mode().Perm())
	}
	if got := loadToken(); got != created {
		t.Errorf("second start: %q, want the stored token %q", got, created)
	}
	os.WriteFile(tokenFile, []byte("  padded\n"), 0o600) // trimmed
	if got := loadToken(); got != "padded" {
		t.Errorf("trimmed token: %q", got)
	}
	os.WriteFile(tokenFile, []byte(" \n"), 0o600) // blank file: a new token replaces it
	if got := loadToken(); got == "" || got == created {
		t.Errorf("blank file: %q", got)
	}
}
