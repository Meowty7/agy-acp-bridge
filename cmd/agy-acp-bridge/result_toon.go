package main

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"os"
	"slices"
	"strconv"
	"strings"

	toon "github.com/toon-format/toon-go"
)

// Format the live reply after taking it from the channel, outside the run mutex.
func (p *parked) formatResult(body obj, owner string) obj {
	if p.toonTextBytes > 0 {
		// resume pairs this metadata with a reply containing one text block.
		parts := get(get(body, "result"), "content").([]any)
		part := parts[0].(obj)
		text := get(part, "text").(string)
		original, suffix := text[:p.toonTextBytes], text[p.toonTextBytes:]
		if encoded := toonToolResult(p.tool, original, len(suffix)); encoded != original {
			logf("toon live json=%d toon=%d", len(original), len(encoded))
			part.set("text", encoded+suffix)
		}
	}
	return foldResultBody(body, owner)
}

func isTOONSourceText(content any) bool {
	if parts, ok := content.([]any); ok {
		if len(parts) != 1 || get(parts[0], "type") != "text" {
			return false
		}
		content = get(parts[0], "text")
	}
	_, ok := content.(string)
	return ok
}

func toonToolResult(tool, text string, suffixBytes int) string {
	switch tool {
	case "", "read", "write", "edit", "multiedit", "apply_patch", "bash", "shell":
		return text
	}
	allowed := os.Getenv("AGY_PROXY_TOON_TOOLS")
	if allowed == "" || !slices.ContainsFunc(strings.Split(allowed, ","), func(name string) bool {
		return strings.TrimSpace(name) == tool
	}) {
		return text
	}
	// Bound converter work even with result folding disabled.
	if len(text) > 32*1024 || (resultCap > 0 && len(text)+suffixBytes > resultCap) ||
		!strings.HasPrefix(strings.TrimSpace(text), "[") {
		return text
	}

	var rows []map[string]jsontext.Value
	if err := jsonv2.Unmarshal([]byte(text), &rows); err != nil || len(rows) < 2 || len(rows[0]) == 0 {
		return text
	}
	table := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(row) != len(rows[0]) {
			return text
		}
		fields := make(map[string]any, len(row))
		for key := range rows[0] {
			raw, ok := row[key]
			if !ok {
				return text
			}
			var value any
			if err := jsonv2.Unmarshal(raw, &value); err != nil {
				return text
			}
			switch v := value.(type) {
			case nil, bool, string:
			case float64:
				const maxExactInteger = 1<<53 - 1
				if v < -maxExactInteger || v > maxExactInteger || string(raw) == "-0" ||
					strconv.FormatFloat(v, 'f', -1, 64) != string(raw) {
					return text
				}
			default:
				return text
			}
			fields[key] = value
		}
		table = append(table, fields)
	}

	encoded, err := toon.MarshalString(table)
	if err != nil {
		return text
	}
	encoded = "TOON:\n" + encoded
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(text)); err != nil || len(encoded) >= compact.Len() {
		return text
	}
	return encoded
}
