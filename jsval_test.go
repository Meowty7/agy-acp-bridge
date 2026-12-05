package main

import (
	"encoding/hex"
	"math"
	"testing"
)

func TestJSNum(t *testing.T) {
	for _, c := range loadExpected(t).JS.Nums {
		if got := jsNum(numFromString(c.In)); got != c.Want {
			t.Errorf("String(Number(%q)) = %q, want %q", c.In, got, c.Want)
		}
	}
}

func TestNumberFromString(t *testing.T) {
	for _, c := range loadExpected(t).JS.NumStrings {
		if got := jsNum(numFromString(c.In)); got != c.Want {
			t.Errorf("Number(%q) = %s, want %s", c.In, got, c.Want)
		}
	}
}

func TestStringify(t *testing.T) {
	for _, c := range loadExpected(t).JS.Stringify {
		if got := stringify(mustParse(t, c.In)); got != c.Want {
			t.Errorf("JSON.stringify(JSON.parse(%s))\n got %s\nwant %s", c.In, got, c.Want)
		}
	}
}

func TestToStr(t *testing.T) {
	for _, c := range loadExpected(t).JS.ToStr {
		if got := toStr(mustParse(t, c.In)); got != c.Want {
			t.Errorf("String(%s) = %q, want %q", c.In, got, c.Want)
		}
	}
}

func TestTruthy(t *testing.T) {
	for _, c := range loadExpected(t).JS.Truthy {
		if got := truthy(mustParse(t, c.In)); got != c.Want {
			t.Errorf("Boolean(%s) = %v, want %v", c.In, got, c.Want)
		}
	}
}

func TestSliceAndLength(t *testing.T) {
	js := loadExpected(t).JS
	for _, c := range js.Slice {
		if got := jsSlice(c.S, jsNumber(c.N)); got != c.Want {
			t.Errorf("%q.slice(0, %v) = %q, want %q", c.S, c.N, got, c.Want)
		}
	}
	for _, c := range js.Length {
		if got := jsLen(c.S); got != c.Want {
			t.Errorf("%q.length = %d, want %d", c.S, got, c.Want)
		}
	}
}

func TestInvalidUTF8IsReplacedLikeBuffer(t *testing.T) {
	for _, c := range loadExpected(t).JS.Lossy {
		b, _ := hex.DecodeString(c.Hex)
		if got := utf8Lossy(b); got != c.Want {
			t.Errorf("decode %s = %q, want %q", c.Hex, got, c.Want)
		}
	}
}

func TestLenientBase64(t *testing.T) {
	for _, c := range loadExpected(t).JS.Base64 {
		if got := hex.EncodeToString(base64Lenient(c.In)); got != c.Want {
			t.Errorf("Buffer.from(%q, 'base64') = %s, want %s", c.In, got, c.Want)
		}
	}
}

func TestTrim(t *testing.T) {
	for _, c := range loadExpected(t).JS.Trim {
		if got := jsTrim(c.S); got != c.Want {
			t.Errorf("%q.trim() = %q, want %q", c.S, got, c.Want)
		}
	}
}

func TestParseJSONRejectsWhatJSONParseRejects(t *testing.T) {
	for _, bad := range []string{"", " ", "{", "{nope", `{"a":1,}`, "[1,]", "{} x", "{}{}", "NaN", "01", `"a`, string(rune(0xFEFF)) + "{}", `{"a" 1}`, "'x'"} {
		if v, err := parseJSON([]byte(bad)); err == nil {
			t.Errorf("parseJSON(%q) = %v, want an error", bad, v)
		}
	}
	for _, good := range []string{" {} ", "null", "5", `"x"`, "[]", "{\"a\":1}\r\n", "-0", "1e400"} {
		if _, err := parseJSON([]byte(good)); err != nil {
			t.Errorf("parseJSON(%q): %v", good, err)
		}
	}
}

func TestMissingIsNotNull(t *testing.T) {
	o := mustParse(t, `{"a":null}`)
	if get(o, "a") != nil || get(o, "b") != undefined || get(5.0, "a") != undefined {
		t.Errorf("a=%v b=%v", get(o, "a"), get(o, "b"))
	}
	if !math.IsNaN(jsNumber(undefined)) || jsNumber(nil) != 0 {
		t.Error("Number(undefined) must be NaN and Number(null) 0")
	}
}
