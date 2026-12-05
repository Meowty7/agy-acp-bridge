package main

// Turning OpenAI messages into the prompt text agy receives.

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const cavemanText = "Default style: compact, verb-first (\"Read file. No match. Edit section X.\"), no preambles " +
	"or status summaries; go straight to the next action, tool call, or finding. Keep code, file " +
	"paths and quoted data exact. This is only a default: whenever the user asks for a format, " +
	"length, language, report or explanation, the user wins — obey them exactly."

// caveman is the terse-output instruction; empty when AGY_PROXY_CAVEMAN=0.
var caveman = func() string {
	if os.Getenv("AGY_PROXY_CAVEMAN") == "0" {
		return ""
	}
	return cavemanText
}()

const toolPolicy = "These are your tools for this session, called through the \"opencode\" MCP server: " +
	"read, edit, write, glob, grep, shell, task/subagent, webfetch, websearch, and any MCP tools. Use them.\n" +
	"Do NOT use your own built-in tools: run_command, read_file, view_file, write_to_file, edit_file, " +
	"replace_file_content, sed_file, list_dir, grep_search, find_by_name, browser_*, invoke_subagent, " +
	"run_workflow, manage_task. If a built-in tool seems easier, that is not a reason to use it — " +
	"call the matching opencode tool instead (read_file -> read, run_command -> shell).\n" +
	"If an opencode tool is missing, unavailable, or refuses access, say exactly which tool and why " +
	"and report the blocker. Do not substitute a built-in tool to work around it, and do not claim " +
	"something was verified when a tool could not run."

// acpToolPolicy is the ACP backend's tool policy. The bridged tools appear to the model as
// mcp_ocb<N>_<tool>; N depends on the session's slot, so the text only names the prefix.
// A declined call reaches the model as "User declined the tool call", which it takes for
// the user's decision and stops on, hence the explanation.
const acpToolPolicy = "These are your tools for this session: the MCP tools whose names start with \"mcp_ocb\" " +
	"(for example mcp_ocb2_read): read, edit, write, glob, grep, shell, task/subagent, webfetch, websearch, " +
	"and any MCP tools. Use them for all real work.\n"

// acpBatchPolicy: every model step costs seconds before its first token, so fewer steps is
// faster. Calls made in one step reach OpenCode together and run side by side.
const acpBatchPolicy = "Each step is slow, so do more per step: make independent reads, searches and commands as parallel " +
	"tool calls in the same step, not one per step. Read a file once with a wide range, not in many small reads. " +
	"Change a file with one larger edit, not many small ones.\n"
const acpDenyPolicy = "Your own built-in tools (run_command, read_file, view_file, write_to_file, edit_file, " +
	"replace_file_content, sed_file, list_dir, grep_search, find_by_name, browser_*, invoke_subagent, " +
	"run_workflow, manage_task) are disabled in this session: a call to one is declined automatically " +
	"(\"User declined the tool call\"). That is a policy, not the user's decision and not an error to report: " +
	"do not retry it, make the same call with the matching mcp_ocb tool instead " +
	"(run_command -> shell, read_file -> read).\n"

// acpSlowPolicy: what a held call looks like to the model (see callHold in run.go).
const acpSlowPolicy = "A tool call that runs longer than about 150 seconds answers \"Still running\" with a call id. " +
	"The call is still going and its result is kept: call wait_result with that id to get it, and again while it " +
	"answers \"Still running\". Do not repeat the original call and do not start checking on it by other means.\n"
const acpAllowPolicy = "Prefer these over your own built-in tools: OpenCode shows them to the user and asks before they run.\n"
const acpPolicyEnd = "If an OpenCode tool is missing, unavailable, or refuses access, say exactly which tool and why " +
	"and report the blocker. Do not claim something was verified when a tool could not run."

// acpIntro is what the ACP backend adds to the system prompt: the terse style, and the
// tool policy when the request has tools.
func acpIntro(hasTools bool) string {
	var parts []string
	if caveman != "" {
		parts = append(parts, caveman)
	}
	if hasTools {
		pol := acpToolPolicy + acpDenyPolicy
		if acpBuiltins == "allow" {
			pol = acpToolPolicy + acpAllowPolicy
		}
		parts = append(parts, pol+acpBatchPolicy+acpSlowPolicy+acpPolicyEnd)
	}
	return strings.Join(parts, "\n\n")
}

var imgDir = filepath.Join(tmpdir(), "agy-proxy-img")

// acpImage is a data: URL image the ACP backend sends as an image block. While
// acpImages is set (the ACP backend sets it around buildPrompt, with mu held), partText
// leaves a marker in the text instead of saving a file; acpBlocks puts the images back.
type acpImage struct{ mime, data string }

var acpImages *[]acpImage

var imgMarkRE = regexp.MustCompile("\x00IMG(\\d+)\x00")

func acpBlocks(text string, imgs []acpImage) []any {
	var out []any
	at := 0
	add := func(t string) {
		if t != "" {
			out = append(out, obj{{"type", "text"}, {"text", t}})
		}
	}
	for _, m := range imgMarkRE.FindAllStringSubmatchIndex(text, -1) {
		n, _ := strconv.Atoi(text[m[2]:m[3]])
		if n >= len(imgs) {
			continue
		}
		add(text[at:m[0]])
		out = append(out, obj{{"type", "image"}, {"mimeType", imgs[n].mime}, {"data", imgs[n].data}})
		at = m[1]
	}
	add(text[at:])
	if out == nil {
		out = []any{obj{{"type", "text"}, {"text", ""}}}
	}
	return out
}

var dataImageRE = regexp.MustCompile(`(?s)^data:image/([\w+.-]+);base64,(.*)$`)

// acpHistoryImages returns a prompt-only view. A completed assistant reply followed
// by another user request separates turns; tool calls and notices don't.
func acpHistoryImages(messages []any, oldPlainCount int) []any {
	remaining, err := strconv.ParseInt(os.Getenv("AGY_PROXY_ACP_HISTORY_IMAGE_THRESHOLD_BYTES"), 10, 64)
	if err != nil || remaining <= 0 {
		return messages
	}
	lastReply, cutoff := -1, -1
	for i, m := range messages {
		switch get(m, "role") {
		case "assistant":
			calls, _ := get(m, "tool_calls").([]any)
			reply, _ := get(m, "content").(string)
			if len(calls) == 0 && jsTrim(reply) != "" {
				lastReply = i
			}
		case "user":
			if lastReply > cutoff && historyUserRequest(m) {
				cutoff = lastReply
			}
		}
	}
	if cutoff < 0 || oldPlainCount == 0 {
		return messages
	}
	out := append([]any(nil), messages...)
	for i, m := range messages {
		if i >= cutoff || oldPlainCount == 0 {
			break
		}
		if truthy(m) && !isSystem(m) {
			oldPlainCount--
		}
		if get(m, "role") != "user" {
			continue
		}
		parts, _ := get(m, "content").([]any)
		var replaced []any
		for j, p := range parts {
			if get(p, "type") != "image_url" {
				continue
			}
			image := dataImageRE.FindStringSubmatch(toStr(imageURL(p)))
			if image == nil {
				continue
			}
			if remaining > 0 {
				remaining -= int64(len(image[2]))
			}
			if replaced == nil {
				replaced = append([]any(nil), parts...)
			}
			replaced[j] = "\n[Earlier user image omitted]\n"
		}
		if replaced != nil {
			out[i] = append(obj(nil), m.(obj)...).set("content", replaced)
		}
	}
	if remaining > 0 {
		return messages
	}
	return out
}

// Recognize notices without asking textOf to register or write their images.
func historyUserRequest(m any) bool {
	content := get(m, "content")
	text, _ := content.(string)
	if parts, ok := content.([]any); ok {
		var b strings.Builder
		for _, p := range parts {
			if get(p, "type") == "image_url" {
				b.WriteString("[image]")
			} else {
				b.WriteString(partText(p))
			}
		}
		text = b.String()
	}
	return jsTrim(text) != "" && !isNotice(obj{{"role", "user"}, {"content", text}})
}

// imagePath saves a data: URL image under imgDir and returns the file's path.
func imagePath(url any) (string, bool) {
	s := ""
	if truthy(url) {
		s = toStr(url)
	}
	m := dataImageRE.FindStringSubmatch(s)
	if m == nil {
		return "", false
	}
	buf := base64Lenient(m[2])
	sum := sha1.Sum(buf)
	ext := strings.Replace(m[1], "jpeg", "jpg", 1)
	if i := strings.Index(ext, "+"); i >= 0 {
		ext = ext[:i]
	}
	p := filepath.Join(imgDir, hex.EncodeToString(sum[:])[:16]+"."+ext)
	if _, err := os.Stat(p); err != nil {
		os.WriteFile(p, buf, 0o666)
	}
	return p, true
}

// base64Lenient decodes like Buffer.from(s, 'base64'): both alphabets, other characters
// skipped, decoding stops at '='.
func base64Lenient(s string) []byte {
	var out []byte
	var acc uint32
	bits := 0
	for i := 0; i < len(s) && s[i] != '='; i++ {
		c := s[i]
		var v uint32
		switch {
		case c >= 'A' && c <= 'Z':
			v = uint32(c - 'A')
		case c >= 'a' && c <= 'z':
			v = uint32(c-'a') + 26
		case c >= '0' && c <= '9':
			v = uint32(c-'0') + 52
		case c == '+' || c == '-':
			v = 62
		case c == '/' || c == '_':
			v = 63
		default:
			continue
		}
		acc = acc<<6 | v
		bits += 6
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(acc>>bits))
			acc &= 1<<bits - 1
		}
	}
	return out
}

func imageURL(p any) any {
	iu := get(p, "image_url")
	if u := get(iu, "url"); !nullish(u) {
		return u
	}
	return iu
}

func partText(p any) string {
	if s, ok := p.(string); ok {
		return s
	}
	if get(p, "type") == "image_url" {
		u := imageURL(p)
		if acpImages != nil {
			if m := dataImageRE.FindStringSubmatch(toStr(u)); truthy(u) && m != nil {
				*acpImages = append(*acpImages, acpImage{"image/" + m[1], base64.StdEncoding.EncodeToString(base64Lenient(m[2]))})
				return "\n\x00IMG" + strconv.Itoa(len(*acpImages)-1) + "\x00\n"
			}
		}
		if path, ok := imagePath(u); ok {
			return "\n[Attached image: " + path + " — open it with read_file]\n"
		}
		s := ""
		if u := get(get(p, "image_url"), "url"); !nullish(u) {
			s = toStr(u)
		}
		return "\n[Image: " + jsSlice(s, 200) + "]\n"
	}
	if t := get(p, "text"); truthy(t) {
		return toStr(t)
	}
	return ""
}

func textOf(c any) string {
	if s, ok := c.(string); ok {
		return s
	}
	if parts, ok := c.([]any); ok {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(partText(p))
		}
		return b.String()
	}
	return ""
}

func isSystem(m any) bool {
	r := get(m, "role")
	return r == "system" || r == "developer"
}

// plain drops empty entries and system/developer messages.
func plain(msgs []any) []any {
	out := []any{}
	for _, m := range msgs {
		if truthy(m) && !isSystem(m) {
			out = append(out, m)
		}
	}
	return out
}

func sysText(msgs []any) string {
	var parts []string
	for _, m := range msgs {
		if truthy(m) && isSystem(m) {
			parts = append(parts, textOf(get(m, "content")))
		}
	}
	return strings.Join(parts, "\n\n")
}

func sha(t string) string {
	sum := sha1.Sum([]byte(t))
	return hex.EncodeToString(sum[:])
}

func buildPrompt(messages []any, hasTools, intro bool) string {
	var parts []string
	if caveman != "" && intro {
		parts = append(parts, "System: "+caveman)
	}
	if hasTools && intro {
		parts = append(parts, "System: "+toolPolicy)
	}
	for _, m := range messages {
		if !truthy(m) {
			continue
		}
		content := textOf(get(m, "content"))
		switch get(m, "role") {
		case "system", "developer":
			if content != "" {
				parts = append(parts, "System: "+content)
			}
		case "user":
			if content != "" {
				parts = append(parts, "User: "+content)
			}
		case "assistant":
			if content != "" {
				parts = append(parts, "Assistant: "+content)
			}
			calls, _ := get(m, "tool_calls").([]any)
			for _, tc := range calls {
				fn := get(tc, "function")
				args := get(fn, "arguments")
				a := "{}"
				if truthy(args) {
					a = toStr(args)
				}
				parts = append(parts, "Assistant called tool "+toStr(get(fn, "name"))+" with "+a)
			}
		case "tool":
			parts = append(parts, "Tool result: "+content)
		}
	}
	return strings.Join(parts, "\n\n")
}
