package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"
)

func TestAdvertisedModelCatalog(t *testing.T) {
	want := []string{
		"gemini-helium-high", "gemini-helium-xhigh", "gemini-helium-medium", "gemini-helium-low",
		"gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-low",
		"claude-opus-5-5-low", "claude-opus-5-5-medium", "claude-opus-5-5-high",
		"claude-sonnet-5-5-low", "claude-sonnet-5-5-medium", "claude-sonnet-5-5-high",
		"gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-4-neon-low",
		"gemini-pro-orchestrator-neon",
		"gemini-4-carbon-medium", "gemini-4-carbon-high", "gemini-4-carbon-low",
		"gemini-pro-orchestrator", "gemini-pro-orchestrator-argon",
	}
	ts := testServer(t)
	code, body, _ := do(t, ts, "GET", "/v1/models", "")
	if code != 200 {
		t.Fatalf("status %d: %s", code, body)
	}
	data, ok := get(mustParse(t, body), "data").([]any)
	if !ok {
		t.Fatalf("missing model data: %s", body)
	}
	var got []string
	for _, entry := range data {
		id, _ := get(entry, "id").(string)
		got = append(got, id)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("advertised IDs = %v; want %v", got, want)
	}
}

func TestModelResolutionCatalog(t *testing.T) {
	for _, tc := range []struct{ name, model, effort, want string }{
		{"unsupported-gpt", "gpt-oss-120b-medium", "", "gpt-oss-120b-medium"},
		{"unsupported-argon", "gemini-4-argon-low", "", "gemini-4-argon-low"},
		{"unknown", "no-such-model", "", defaultModel},
		{"accepted-effort", "gemini-4-neon-medium", "low", "gemini-4-neon-low"},
		{"unsupported-effort", "gemini-4-argon-low", "high", "gemini-4-argon-low"},
		{"default-effort", "", "low", "gemini-4-neon-low"},
		{"unknown-effort", "no-such-model", "low", "gemini-4-neon-low"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startACP(t)
			e.post("", `{"model":`+stringify(tc.model)+`,"reasoning_effort":`+stringify(tc.effort)+`,"messages":[`+um("hello")+`]}`)
			set := e.in("session/set_model")
			if len(set) != 1 {
				t.Fatalf("set_model calls = %v", set)
			}
			if got := get(set[0], "modelId"); got != tc.want {
				t.Errorf("model passed to agy = %v; want %s", got, tc.want)
			}
		})
	}
}

func TestOpenCodeConfigByteSnapshot(t *testing.T) {
	var out bytes.Buffer
	if err := printOpenCodeConfig([]string{"--port", "9999", "--token-file", "local token", "--set-default"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(out.Bytes())); got != "dc4a71dbd021d6561931f2e4815c0f795545c4a54549ef24dd3f71d141f7d40e" {
		t.Errorf("opencode-config SHA-256 = %s; snapshot differs", got)
	}
}
