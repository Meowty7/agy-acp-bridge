package main

import (
	"reflect"
)

func abandonReason(msgs, recorded []any, live map[string]bool) string {
	p := plain(msgs)
	if len(p) <= len(recorded) {
		match := true
		for i := range p {
			if !reflect.DeepEqual(p[i], recorded[i]) {
				match = false
				break
			}
		}
		if match {
			return "duplicate_request"
		}
	} else if reflect.DeepEqual(p[:len(recorded)], recorded) {
		onlyAssistant := true
		for _, m := range p[len(recorded):] {
			if get(m, "role") != "assistant" {
				onlyAssistant = false
				break
			}
		}
		if onlyAssistant {
			return "duplicate_request"
		}
	}
	last := -1
	for i, m := range msgs {
		id, _ := get(m, "tool_call_id").(string)
		if get(m, "role") == "tool" && live[id] {
			last = i
		}
	}
	for _, m := range msgs[last+1:] {
		if isNotice(m) || isToolMediaMessage(m) {
			continue
		}
		switch get(m, "role") {
		case "tool":
			continue
		case "user":
			text := jsTrim(textOf(get(m, "content")))
			if len(text) > 1 && text[0] == '<' && (text[1] >= 'a' && text[1] <= 'z' || text[1] >= 'A' && text[1] <= 'Z' || text[1] == '_' || text[1] == ':') {
				return "followed_by_notice unrecognized"
			}
			return "followed_by_user"
		case "assistant":
			return "followed_by_assistant"
		case "system", "developer":
			return "followed_by_system"
		default:
			return "other"
		}
	}
	if last >= 0 && last+1 < len(msgs) {
		for _, m := range msgs[last+1:] {
			if get(m, "role") == "tool" {
				return "followed_by_tool_other"
			}
		}
	}
	return "other"
}

func noResumeReason(key, model string, msgs []any, hashes []string, list []conv, rejected func(*conv) string) (string, int, int) {
	if key == "" {
		return "no_key", 0, 0
	}
	if len(list) == 0 {
		return "key_unknown", 0, 0
	}
	modelFound, allShorter, edited, tools, lost, nothingNew := false, true, false, false, false, false
	longest := 0
	for i := range list {
		c := &list[i]
		if c.model != model {
			continue
		}
		modelFound = true
		n := 0
		for n < len(hashes) && n < len(c.hashes) && hashes[n] == c.hashes[n] {
			n++
		}
		if n > longest {
			longest = n
		}
		if len(hashes) >= len(c.hashes) {
			allShorter = false
		}
		if n == len(c.hashes) {
			if len(msgs) == n || (len(msgs) == n+1 && get(msgs[n], "role") == "assistant") {
				nothingNew = true
			}
			if len(c.hashes) < len(hashes) && rejected != nil {
				switch rejected(c) {
				case "session_lost":
					lost = true
				case "tools_changed":
					tools = true
				}
			}
		}
		if n < len(c.hashes) && n < len(hashes) {
			edited = true
		}
	}
	switch {
	case nothingNew:
		return "nothing_new", len(list), longest
	case !modelFound:
		return "model_changed", len(list), longest
	case lost:
		return "session_lost", len(list), longest
	case tools:
		return "tools_changed", len(list), longest
	case allShorter:
		return "history_shorter", len(list), longest
	case edited:
		return "history_edited", len(list), longest
	default:
		return "other", len(list), longest
	}
}
