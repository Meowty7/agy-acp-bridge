package main

import (
	"encoding/base64"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestResponseStyleFromEnvironment(t *testing.T) {
	if want, child := os.LookupEnv("TEST_WANT_RESPONSE_STYLE"); child {
		for _, prompt := range []string{acpIntro(true), buildPrompt(nil, true, true)} {
			if !strings.Contains(strings.ToLower(prompt), "opencode") {
				t.Fatalf("style setting removed tool guidance: %q", prompt)
			}
			if want == "" {
				if strings.Contains(prompt, cavemanText) || strings.Contains(prompt, "Use numbered paragraphs.") {
					t.Fatalf("style should be disabled: %q", prompt)
				}
			} else if !strings.Contains(prompt, want) {
				t.Fatalf("prompt missing configured style %q: %q", want, prompt)
			}
		}
		return
	}

	for _, tc := range []struct{ name, custom, disabled, want string }{
		{"custom", "  Use numbered paragraphs.  ", "", "Use numbered paragraphs."},
		{"blank uses default", " \t ", "", cavemanText},
		{"opt-out overrides custom", "Use numbered paragraphs.", "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestResponseStyleFromEnvironment$")
			cmd.Env = append(os.Environ(), "TEST_WANT_RESPONSE_STYLE="+tc.want,
				"AGY_PROXY_STYLE="+tc.custom, "AGY_PROXY_CAVEMAN="+tc.disabled)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

func TestBuildPrompt(t *testing.T) {
	exp := loadExpected(t)
	savedImg, savedCaveman := imgDir, caveman
	defer func() { imgDir, caveman = savedImg, savedCaveman }()
	imgDir = t.TempDir()
	for _, tc := range []struct {
		name    string
		caveman string
		cases   []promptCase
	}{{"caveman on", cavemanText, exp.Prompts}, {"AGY_PROXY_CAVEMAN=0", "", exp.PromptsNoCaveman}} {
		caveman = tc.caveman
		for _, c := range tc.cases {
			t.Run(tc.name+"/"+c.Name, func(t *testing.T) {
				msgs := mustParse(t, c.Msgs).([]any)
				got := buildPrompt(msgs, c.HasTools, c.Intro)
				if want := strings.ReplaceAll(c.Want, "{IMG}", imgDir); got != want {
					t.Errorf("\n got %q\nwant %q", got, want)
				}
			})
		}
	}
}

func TestImageIsSavedWhereThePromptSays(t *testing.T) {
	saved := imgDir
	defer func() { imgDir = saved }()
	imgDir = t.TempDir()
	const b64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="
	got := partText(mustParse(t, `{"type":"image_url","image_url":{"url":"data:image/png;base64,`+b64+`"}}`))
	m := regexp.MustCompile(`^\n\[Attached image: (.+\.png)\]\n$`).FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("unexpected text %q", got)
	}
	want, _ := base64.StdEncoding.DecodeString(b64)
	if data, err := os.ReadFile(m[1]); err != nil || string(data) != string(want) {
		t.Errorf("saved file: %v, %d bytes, want %d", err, len(data), len(want))
	}
}

func TestSystemMessagesAreSeparatedFromTheRest(t *testing.T) {
	for _, c := range loadExpected(t).SysTexts {
		msgs := mustParse(t, c.Msgs).([]any)
		if got := sysText(msgs); got != c.Sys {
			t.Errorf("sysText(%s) = %q, want %q", c.Msgs, got, c.Sys)
		}
		if got := len(plain(msgs)); got != c.Plain {
			t.Errorf("len(plain(%s)) = %d, want %d", c.Msgs, got, c.Plain)
		}
	}
}
