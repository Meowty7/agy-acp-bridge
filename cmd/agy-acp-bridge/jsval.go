package main

// JSON values with the JavaScript semantics proxy.mjs relies on: key order is kept,
// a missing property is distinct from null, truthiness and String() follow JS, and
// lengths and slices count UTF-16 units. Only what the proxy needs is here.

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/user"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type undef struct{}

// undefined is what get returns for a missing property.
var undefined any = undef{}

type kv struct {
	k string
	v any
}

// obj is a JSON object in insertion order.
type obj []kv

func (o obj) set(k string, v any) obj {
	for i := range o {
		if o[i].k == k {
			o[i].v = v
			return o
		}
	}
	return append(o, kv{k, v})
}

// get is v?.k: undefined unless v is an object holding k.
func get(v any, k string) any {
	if o, ok := v.(obj); ok {
		for _, e := range o {
			if e.k == k {
				return e.v
			}
		}
	}
	return undefined
}

func nullish(v any) bool { return v == nil || v == undefined }

func truthy(v any) bool {
	switch x := v.(type) {
	case nil, undef:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f := numOf(x)
		return f != 0 && !math.IsNaN(f)
	case float64:
		return x != 0 && !math.IsNaN(x)
	}
	return true
}

func numOf(n json.Number) float64 {
	f, _ := strconv.ParseFloat(string(n), 64) // out-of-range gives ±Inf, as JSON.parse does
	return f
}

// parseJSON is JSON.parse on text decoded like Node does (invalid bytes become U+FFFD).
func parseJSON(data []byte) (any, error) {
	d := json.NewDecoder(strings.NewReader(utf8Lossy(data)))
	d.UseNumber()
	v, err := parseValue(d)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("unexpected data after JSON value")
	}
	return v, nil
}

func parseValue(d *json.Decoder) (any, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	dl, ok := t.(json.Delim)
	if !ok {
		return t, nil
	}
	if dl == '{' {
		o := obj{}
		for d.More() {
			kt, err := d.Token()
			if err != nil {
				return nil, err
			}
			v, err := parseValue(d)
			if err != nil {
				return nil, err
			}
			o = o.set(kt.(string), v)
		}
		_, err := d.Token()
		return o, err
	}
	a := []any{}
	for d.More() {
		v, err := parseValue(d)
		if err != nil {
			return nil, err
		}
		a = append(a, v)
	}
	_, err = d.Token()
	return a, err
}

// stringify is JSON.stringify: compact, keys in JS order, undefined members dropped.
func stringify(v any) string {
	var b strings.Builder
	writeJSON(&b, v)
	return b.String()
}

func writeJSON(b *strings.Builder, v any) {
	switch x := v.(type) {
	case nil, undef:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case string:
		writeString(b, x)
	case json.Number:
		writeNumber(b, numOf(x))
	case float64:
		writeNumber(b, x)
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, e)
		}
		b.WriteByte(']')
	case obj:
		b.WriteByte('{')
		first := true
		for _, e := range jsKeyOrder(x) {
			if e.v == undefined {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			writeString(b, e.k)
			b.WriteByte(':')
			writeJSON(b, e.v)
		}
		b.WriteByte('}')
	default:
		b.WriteString("null")
	}
}

func writeNumber(b *strings.Builder, f float64) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		b.WriteString("null")
		return
	}
	b.WriteString(jsNum(f))
}

func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte("0123456789abcdef"[r>>4])
			b.WriteByte("0123456789abcdef"[r&15])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}

// jsKeyOrder puts integer-like keys first in ascending order, as JS objects iterate.
func jsKeyOrder(o obj) obj {
	isIdx := func(k string) bool {
		n, err := strconv.ParseUint(k, 10, 64)
		return err == nil && n < 1<<32-1 && strconv.FormatUint(n, 10) == k
	}
	has := false
	for _, e := range o {
		if isIdx(e.k) {
			has = true
			break
		}
	}
	if !has {
		return o
	}
	out := append(obj(nil), o...)
	sort.SliceStable(out, func(i, j int) bool {
		ii, ij := isIdx(out[i].k), isIdx(out[j].k)
		if ii && ij {
			a, _ := strconv.ParseUint(out[i].k, 10, 64)
			b, _ := strconv.ParseUint(out[j].k, 10, 64)
			return a < b
		}
		return ii && !ij
	})
	return out
}

// jsNum is Number.prototype.toString.
func jsNum(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	if a := math.Abs(f); a >= 1e21 || a < 1e-6 {
		mant, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
		return mant + "e" + exp[:1] + strings.TrimLeft(exp[1:], "0")
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// toStr is String(v).
func toStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case undef:
		return "undefined"
	case bool:
		return strconv.FormatBool(x)
	case string:
		return x
	case json.Number:
		return jsNum(numOf(x))
	case float64:
		return jsNum(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if !nullish(e) {
				parts[i] = toStr(e)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// jsNumber is Number(v).
func jsNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case undef:
		return math.NaN()
	case bool:
		if x {
			return 1
		}
		return 0
	case json.Number:
		return numOf(x)
	case float64:
		return x
	}
	return numFromString(toStr(v))
}

func numFromString(s string) float64 {
	s = jsTrim(s)
	switch {
	case s == "":
		return 0
	case s == "Infinity" || s == "+Infinity":
		return math.Inf(1)
	case s == "-Infinity":
		return math.Inf(-1)
	}
	if len(s) > 2 && s[0] == '0' {
		if base := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[s[1]]; base != 0 {
			n, err := strconv.ParseUint(s[2:], base, 64)
			if err != nil {
				return math.NaN()
			}
			return float64(n)
		}
	}
	if strings.Trim(s, "0123456789+-.eE") != "" {
		return math.NaN()
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return math.NaN()
	}
	return f
}

// envNum is Number(process.env[name] || def).
func envNum(name string, def float64) float64 {
	if v := os.Getenv(name); v != "" {
		return numFromString(v)
	}
	return def
}

func envStr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func isJSSpace(r rune) bool { return r == 0xFEFF || (r != 0x85 && unicode.IsSpace(r)) }

func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

// jsLen is s.length (UTF-16 units).
func jsLen(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}
	return n
}

// jsSlice is s.slice(0, end) counted in UTF-16 units; a cut through a surrogate pair
// leaves a lone surrogate, which reaches the wire as U+FFFD.
func jsSlice(s string, end float64) string {
	if math.IsNaN(end) {
		end = 0
	}
	end = math.Trunc(end)
	if end >= 0 && float64(len(s)) <= end {
		return s
	}
	u := utf16.Encode([]rune(s))
	n := float64(len(u))
	if end < 0 {
		end = math.Max(n+end, 0)
	}
	if end >= n {
		return s
	}
	return string(utf16.Decode(u[:int(end)]))
}

// utf8Lossy decodes like Buffer.toString('utf8'): each maximal invalid subpart is one U+FFFD.
func utf8Lossy(p []byte) string {
	if utf8.Valid(p) {
		return string(p)
	}
	var b strings.Builder
	for i := 0; i < len(p); {
		c := p[i]
		if c < 0x80 {
			b.WriteByte(c)
			i++
			continue
		}
		need, lo, hi := 0, byte(0x80), byte(0xBF)
		switch {
		case c >= 0xC2 && c <= 0xDF:
			need = 1
		case c == 0xE0:
			need, lo = 2, 0xA0
		case c == 0xED:
			need, hi = 2, 0x9F
		case c >= 0xE1 && c <= 0xEF:
			need = 2
		case c == 0xF0:
			need, lo = 3, 0x90
		case c == 0xF4:
			need, hi = 3, 0x8F
		case c >= 0xF1 && c <= 0xF3:
			need = 3
		default:
			b.WriteString("�")
			i++
			continue
		}
		j := i + 1
		for k := 0; k < need && j < len(p) && p[j] >= lo && p[j] <= hi; k++ {
			lo, hi = 0x80, 0xBF
			j++
		}
		if j-i == need+1 {
			b.Write(p[i:j])
		} else {
			b.WriteString("�")
		}
		i = j
	}
	return b.String()
}

// tmpdir and homeDir follow os.tmpdir() and os.homedir() in Node.
func tmpdir() string {
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		if v := os.Getenv(k); v != "" {
			if len(v) > 1 && strings.HasSuffix(v, "/") {
				v = v[:len(v)-1]
			}
			return v
		}
	}
	return "/tmp"
}

func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return ""
}
