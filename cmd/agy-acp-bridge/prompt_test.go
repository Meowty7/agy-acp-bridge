package main

import (
	"encoding/base64"
	"os"
	"regexp"
	"strings"
	"testing"
)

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
	m := regexp.MustCompile(`^\n\[Attached image: (\S+\.png) — open it with read_file\]\n$`).FindStringSubmatch(got)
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
