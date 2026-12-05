package main

// Synthetic protocol inputs and expected results shared by the offline tests.

import (
	"encoding/json"
	"os"
	"testing"
)

type promptCase struct {
	Name     string
	Msgs     string
	HasTools bool
	Intro    bool
	Want     string
}

type expectedData struct {
	Prompts          []promptCase
	PromptsNoCaveman []promptCase
	SysTexts         []struct {
		Msgs  string
		Sys   string
		Plain int
	}
	Usages   []struct{ In, Want string }
	Sessions []struct {
		Name    string
		Ops     string
		Results []string
		Keys    int
		First   []string
		Last    []string
	}
	Refusals []struct {
		Headers string
		Want    []any
	}
	Spill struct {
		Files    []struct{ Path, Text, Hex string }
		Symlinks []struct{ Path, Target string }
		Cases    []struct {
			Name string
			Args string
			Want *string
		}
	}
	Sinks []struct {
		Kind string
		Ops  string
		Code int
		Body string
	}
	ModelsBody string
	Pathnames  []struct{ Target, Want string }
	JS         struct {
		Nums       []struct{ In, Want string }
		NumStrings []struct{ In, Want string }
		Stringify  []struct{ In, Want string }
		ToStr      []struct{ In, Want string }
		Truthy     []struct {
			In   string
			Want bool
		}
		Slice []struct {
			S    string
			N    any
			Want string
		}
		Length []struct {
			S    string
			Want int
		}
		Lossy  []struct{ Hex, Want string }
		Base64 []struct{ In, Want string }
		Trim   []struct{ S, Want string }
	}
}

var expectedOnce *expectedData

func loadExpected(t *testing.T) *expectedData {
	t.Helper()
	if expectedOnce == nil {
		b, err := os.ReadFile("testdata/expected.json")
		if err != nil {
			t.Fatal(err)
		}
		expectedOnce = new(expectedData)
		if err := json.Unmarshal(b, expectedOnce); err != nil {
			t.Fatal(err)
		}
	}
	return expectedOnce
}

// mustParse is JSON.parse for test inputs.
func mustParse(t *testing.T, text string) any {
	t.Helper()
	v, err := parseJSON([]byte(text))
	if err != nil {
		t.Fatalf("parseJSON(%q): %v", text, err)
	}
	return v
}
