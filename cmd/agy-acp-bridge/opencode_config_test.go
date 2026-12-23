package main

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestOpenCodeConfig(t *testing.T) {
	t.Setenv("AGY_PROXY_TOKEN", "not-for-output")
	var out bytes.Buffer
	if err := printOpenCodeConfig(nil, &out); err != nil {
		t.Fatal(err)
	}
	var config struct {
		Model     string `json:"model"`
		Providers map[string]struct {
			Settings map[string]string `json:"settings"`
			Models   map[string]struct {
				ModelID      string `json:"modelID"`
				Capabilities struct {
					Reasoning struct {
						Effort []string `json:"effort"`
					} `json:"reasoning"`
				} `json:"capabilities"`
			} `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(out.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	provider := config.Providers["antigravity"]
	if config.Model != "" || strings.Contains(out.String(), "not-for-output") ||
		provider.Settings["baseURL"] != "http://127.0.0.1:8789/v1" ||
		provider.Settings["apiKey"] != "{file:"+tokenFile+"}" {
		t.Fatal("default output must target the local ACP service without selecting a model or exposing the token")
	}
	want := map[string][]string{
		"gemini-4-neon":     {"low", "medium", "high", "xhigh"},
		"gemini-4-carbon":   {"low", "medium", "high"},
		"gemini-4-hydrogen": {"low", "medium", "high", "xhigh"},
		"gemini-helium":     {"low", "medium", "high", "xhigh"},
		"claude-opus-5-5":   {"low", "medium", "high"},
		"claude-sonnet-5-5": {"low", "medium", "high"},
	}
	if len(provider.Models) != 9 {
		t.Fatalf("got %d catalog entries, want 9", len(provider.Models))
	}
	for family, levels := range want {
		model := provider.Models[family]
		if model.ModelID != family+"-medium" || !reflect.DeepEqual(model.Capabilities.Reasoning.Effort, levels) {
			t.Errorf("%s: unexpected model or effort list: %+v", family, model)
		}
		for _, level := range levels {
			if !isModel(family + "-" + level) {
				t.Errorf("proxy does not accept %s-%s", family, level)
			}
		}
	}
}

func TestOpenCodeConfigOptions(t *testing.T) {
	var out bytes.Buffer
	args := []string{"--port", "9999", "--token-file", "local token", "--set-default"}
	if err := printOpenCodeConfig(args, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"antigravity/gemini-4-neon"`, `http://127.0.0.1:9999/v1`, `"{file:local token}"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, args := range [][]string{{"--port", "0"}, {"--port", "65536"}, {"--token-file", ""}, {"extra"}} {
		out.Reset()
		if err := printOpenCodeConfig(args, &out); err == nil || out.Len() != 0 {
			t.Errorf("expected %v to be rejected without writing a snippet", args)
		}
	}
}
