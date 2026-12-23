// OpenAI-compatible HTTP bridge for the Antigravity CLI.
//
// Tool bridge: OpenCode's `tools` are exposed to agy through an MCP server at POST /mcp.
// When agy calls one, the call is held open, returned to OpenCode as OpenAI `tool_calls`,
// and answered when OpenCode's next request carries the tool result. Each /mcp connection
// is matched to the agy process that opened it (peer port -> pid via `ss`, then up the
// parent chain); if that lookup fails, the most recent tool-using run is used.
//
// The default ACP backend drives one long-lived `agy acp` process (acp.go). Each session
// gets its own MCP bridge (relay.go). The `print` backend uses the process lookup above.
//
// Access: POST requests need `Authorization: Bearer <token>` (AGY_PROXY_TOKEN, else the
// token file, created on first start), a JSON content type and no Origin header.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const defaultModel = "gemini-4-neon-medium"

var (
	listenPort = envNum("AGY_PROXY_PORT", 8788)
	listenHost = envStr("AGY_PROXY_HOST", "127.0.0.1")
	descMax    = envNum("AGY_PROXY_DESC_MAX", 600) // agy reads each tool's schema into context
	tokenFile  = envStr("AGY_PROXY_TOKEN_FILE",
		filepath.Join(envStr("XDG_CONFIG_HOME", filepath.Join(homeDir(), ".config")), "agy-proxy", "token"))
	tokenDigest [32]byte

	models = []string{
		"gemini-helium-high", "gemini-helium-xhigh", "gemini-helium-medium", "gemini-helium-low",
		"gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-low",
		"claude-opus-5-5-low", "claude-opus-5-5-medium", "claude-opus-5-5-high",
		"claude-sonnet-5-5-low", "claude-sonnet-5-5-medium", "claude-sonnet-5-5-high",
		// Additional CLI model identifiers.
		"gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-4-neon-low",
		"gemini-pro-orchestrator-neon",
		"gemini-4-carbon-medium", "gemini-4-carbon-high", "gemini-4-carbon-low",
		"gemini-pro-orchestrator", "gemini-pro-orchestrator-argon",
	}
	// Preserve these previously listed IDs so agy reports its own unknown-model error.
	unlistedModels = map[string]bool{
		"gemini-4-argon-medium": true, "gemini-4-argon-high": true, "gemini-4-argon-low": true,
		"gemini-pro-orchestrator-g1-pro": true,
		"gemini-3.8-flash-high":          true, "gemini-3.8-flash-medium": true, "gemini-3.8-flash-low": true,
		"gpt-oss-120b-medium": true,
	}
	effortRE = regexp.MustCompile(`-(low|medium|high|xhigh)$`)
	jsonCT   = regexp.MustCompile(`(?i)^application/json\b`)
	bearerRE = regexp.MustCompile(`(?i)^Bearer[\t-\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+([^\n\r\x{2028}\x{2029}]+)$`)
)

type ctxKey struct{}

// requestKind is OpenCode's opt-in label for a chat request. auto means the header was
// absent or unusable: the existing heuristics decide.
type requestKind string

const (
	kindAuto       requestKind = ""
	kindPrimary    requestKind = "primary"
	kindCompaction requestKind = "compaction"
	kindTitle      requestKind = "title"
	kindGenerate   requestKind = "generate"
)

func (k requestKind) temporary() bool { return k == kindTitle || k == kindGenerate }

// requestKindOf accepts exactly one known value.
func requestKindOf(h http.Header) requestKind {
	vals := h.Values("X-Agy-Request-Kind")
	if len(vals) != 1 {
		return kindAuto
	}
	switch k := requestKind(vals[0]); k {
	case kindPrimary, kindCompaction, kindTitle, kindGenerate:
		return k
	}
	return kindAuto
}

// structuredErrorsOn accepts exactly one `1`.
func structuredErrorsOn(h http.Header) bool {
	vals := h.Values("X-Agy-Structured-Errors")
	return len(vals) == 1 && vals[0] == "1"
}

func isModel(m string) bool {
	for _, x := range models {
		if x == m {
			return true
		}
	}
	return false
}

func loadToken() string {
	if t := os.Getenv("AGY_PROXY_TOKEN"); t != "" {
		return t
	}
	if b, err := os.ReadFile(tokenFile); err == nil {
		if t := jsTrim(utf8Lossy(b)); t != "" {
			return t
		}
	}
	raw := make([]byte, 32)
	rand.Read(raw)
	t := base64.RawURLEncoding.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(tokenFile), 0o700); err != nil {
		die(err)
	}
	if err := os.WriteFile(tokenFile, []byte(t), 0o600); err != nil {
		die(err)
	}
	logf("created token file %s", tokenFile)
	return t
}

func die(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}

// refusal says why a POST must be refused, or 0. Browsers always send Origin on a
// cross-site POST and cannot send application/json without a preflight, which this
// server never answers.
func refusal(h http.Header) (int, string) {
	if strings.Join(h.Values("Origin"), ", ") != "" {
		return 403, "requests from a browser origin are not allowed"
	}
	if !jsonCT.MatchString(h.Get("Content-Type")) {
		return 415, "content-type must be application/json"
	}
	given := ""
	if m := bearerRE.FindStringSubmatch(latin1(h.Get("Authorization"))); m != nil {
		given = m[1]
	}
	sum := sha256.Sum256([]byte(given))
	if subtle.ConstantTimeCompare(sum[:], tokenDigest[:]) != 1 {
		return 401, "missing or wrong bearer token"
	}
	return 0, ""
}

// latin1 reads a header value the way Node does: one character per byte.
func latin1(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		b.WriteRune(rune(s[i]))
	}
	return b.String()
}

// pathname is new URL(target, base).pathname: backslashes read as slashes, characters
// outside the URL path set escaped, escapes kept, dot segments removed.
func pathname(target string) string {
	if i := strings.IndexAny(target, "?#"); i >= 0 {
		target = target[:i]
	}
	if !strings.HasPrefix(target, "/") { // absolute-form: http://host/path
		u, err := url.Parse(target)
		if err != nil || u.Scheme == "" {
			return "/" + target
		}
		if target = u.EscapedPath(); target == "" {
			target = "/"
		}
	}
	var b strings.Builder
	for i := 0; i < len(target); i++ {
		switch c := target[i]; {
		case c == '\\':
			b.WriteByte('/')
		case c <= 0x20 || c >= 0x7f || strings.IndexByte("\"<>`{}", c) >= 0:
			fmt.Fprintf(&b, "%%%02X", c)
		default:
			b.WriteByte(c)
		}
	}
	p := b.String()
	if strings.HasPrefix(p, "//") { // network-path reference: //host/path
		if p = strings.TrimLeft(p, "/"); strings.Contains(p, "/") {
			p = p[strings.Index(p, "/"):]
		} else {
			p = "/"
		}
	}
	segs := strings.Split(p, "/")[1:]
	out := []string{}
	for i, s := range segs {
		last := i == len(segs)-1
		switch strings.ToLower(s) {
		case ".", "%2e":
			if last {
				out = append(out, "")
			}
		case "..", ".%2e", "%2e.", "%2e%2e":
			if len(out) > 0 {
				out = out[:len(out)-1]
			}
			if last {
				out = append(out, "")
			}
		default:
			out = append(out, s)
		}
	}
	return "/" + strings.Join(out, "/")
}

// guarded keeps a handler that blew up from taking the process down. The response is
// left open, as an unhandled rejection left it in Node.
func guarded(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if e := recover(); e != nil {
				fmt.Fprintln(os.Stderr, "unhandled", e)
				<-r.Context().Done()
			}
		}()
		h(w, r)
	}
}

func route(w http.ResponseWriter, r *http.Request) {
	path := pathname(r.RequestURI)
	if r.Method == "GET" && path == "/health" {
		health := obj{{"ok", true}}
		if challenge := r.Header.Get("X-Agy-Bridge-Challenge"); len(challenge) == 64 && acpMode && r.Header.Get("Origin") == "" {
			if _, err := hex.DecodeString(challenge); err == nil {
				mac := hmac.New(sha256.New, []byte(proxyToken))
				io.WriteString(mac, "agy-acp-bridge/health/v1:"+challenge)
				health = health.set("proof", hex.EncodeToString(mac.Sum(nil)))
				w.Header().Set("Cache-Control", "no-store")
			}
		}
		sendJSON(w, 200, health)
		return
	}
	if r.Method == "GET" && path == "/v1/models" {
		data := make([]any, len(models))
		for i, id := range models {
			data[i] = obj{{"id", id}, {"object", "model"}, {"created", 0}, {"owned_by", "google"}, {"name", id}}
		}
		sendJSON(w, 200, obj{{"object", "list"}, {"data", data}})
		return
	}
	if r.Method == "POST" {
		if code, why := refusal(r.Header); code != 0 {
			logf("refused POST %s: %s", path, why)
			sendJSON(w, code, obj{{"error", obj{{"message", why}}}})
			return
		}
		switch path {
		case "/v1/chat/completions":
			handleChat(w, r)
			return
		case "/mcp":
			handleMcp(w, r)
			return
		}
	}
	sendJSON(w, 404, obj{{"error", obj{{"message", "not found"}}}})
}

func handleChat(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	var payload any
	if err == nil {
		payload, err = parseJSON(body)
	}
	if err != nil {
		sendJSON(w, 400, obj{{"error", obj{{"message", "invalid JSON"}}}})
		return
	}
	if payload == nil {
		panic("TypeError: Cannot read properties of null (reading 'messages')")
	}
	messages, _ := get(payload, "messages").([]any)
	if len(messages) == 0 {
		sendJSON(w, 400, obj{{"error", obj{{"message", "messages required"}}}})
		return
	}

	modelKey := get(payload, "model")
	if !truthy(modelKey) {
		modelKey = defaultModel
	}
	model := defaultModel
	if s, ok := modelKey.(string); ok && (isModel(s) || unlistedModels[s]) {
		model = s
	}
	// OpenCode's reasoning_effort (variant picker) -> same model at that level, if agy offers it
	effort := get(payload, "reasoning_effort")
	if swapped := effortRE.ReplaceAllLiteralString(model, "-"+toStr(effort)); truthy(effort) && isModel(swapped) {
		model = swapped
	}
	stream := truthy(get(payload, "stream"))
	s := newSink(stream, "chatcmpl-"+uuid(), time.Now().Unix(), modelKey)
	if acpMode {
		s.kind = requestKindOf(r.Header)
		s.structured = structuredErrorsOn(r.Header)
	}
	dispatchChat(payload, messages, model, latin1(strings.Join(r.Header.Values("X-Opencode-Session-Id"), ", ")), stream, s)
	s.pump(w, r)
}

// dispatchChat hands the request to a live run waiting on its tool results, or starts one.
func dispatchChat(payload any, messages []any, model, key string, stream bool, s *sink) {
	mu.Lock()
	defer mu.Unlock()

	kind := s.kind

	// Resuming: trailing tool messages answer calls a live agy run is waiting on. OpenCode
	// can put notices of its own among them (its tool catalog changed, a background command
	// or a subagent finished) and synthetic media user messages carrying tool-result media:
	// those are not a new request, they go to the model with the results.
	var notes []string
	end := len(messages)
	if kind == kindCompaction || kind.temporary() {
		end = 0 // auxiliary history must neither answer nor abandon a parked call
	}
	start := end
	for i := end - 1; i >= 0; i-- {
		if get(messages[i], "role") == "tool" || isToolMediaMessage(messages[i]) {
			start = i
		} else if isNotice(messages[i]) {
			notes = append(notes, jsTrim(textOf(get(messages[i], "content"))))
			start = i
		} else {
			break
		}
	}
	for i, j := 0, len(notes)-1; i < j; i, j = i+1, j-1 {
		notes[i], notes[j] = notes[j], notes[i]
	}
	var tail []any
	for i := start; i < end; i++ {
		if get(messages[i], "role") == "tool" || isToolMediaMessage(messages[i]) {
			tail = append(tail, messages[i])
		}
	}
	for i := end - 1; i >= start; i-- {
		if get(messages[i], "role") == "tool" {
			if id, _ := get(messages[i], "tool_call_id").(string); runsByCall[id] != nil {
				run := runsByCall[id]
				run.opts.noTools = noToolsForKind(kind, payload, messages, len(run.tools) > 0)
				run.resume(tail, s, plain(messages), strings.Join(notes, "\n\n"))
				return
			}
		}
	}
	for _, m := range messages[:end] {
		if get(m, "role") == "tool" {
			id, _ := get(m, "tool_call_id").(string)
			if stale := runsByCall[id]; stale != nil && !stale.done {
				live := map[string]bool{}
				for call, r := range runsByCall {
					if r == stale {
						live[call] = true
					}
				}
				results, matched := 0, 0
				for _, msg := range messages {
					if get(msg, "role") == "tool" {
						results++
						call, _ := get(msg, "tool_call_id").(string)
						if live[call] {
							matched++
						}
					}
				}
				now := time.Now()
				age, wait := int64(0), int64(0)
				if !stale.started.IsZero() {
					age = now.Sub(stale.started).Milliseconds()
				}
				var oldest time.Time
				for _, p := range stale.awaiting {
					if live[p.id] && !p.since.IsZero() && (oldest.IsZero() || p.since.Before(oldest)) {
						oldest = p.since
					}
				}
				if !oldest.IsZero() {
					wait = now.Sub(oldest).Milliseconds()
				}
				waiting := 0
				if len(live) > 0 {
					waiting = 1
				}
				current := plain(messages)
				newMsgs, newUser := 0, 0
				if len(current) > len(stale.msgs) {
					newMsgs = len(current) - len(stale.msgs)
					for _, msg := range current[len(stale.msgs):] {
						if get(msg, "role") == "user" && !isToolMediaMessage(msg) {
							newUser++
						}
					}
				}
				logf("killing abandoned run %s: reason=%s live=%d results=%d matched=%d waiting=%d age_ms=%d wait_ms=%d new_msgs=%d new_user=%d same_key=%t",
					stale.name(), abandonReason(messages, stale.msgs, live), len(live), results, matched, waiting, age, wait, newMsgs, newUser, key == stale.opts.key)
				commitAbandonedACP(stale, key, current, live)
				stale.kill("")
			}
		}
	}

	var tools []any
	if tv := get(payload, "tools"); stream && truthy(tv) {
		arr, ok := tv.([]any)
		if !ok {
			panic("TypeError: (payload.tools || []).filter is not a function")
		}
		for _, t := range arr {
			if t == nil {
				panic("TypeError: Cannot read properties of null (reading 'type')")
			}
			if fn := get(t, "function"); get(t, "type") == "function" && truthy(get(fn, "name")) {
				tools = append(tools, fn)
			}
		}
	}
	noTools := noToolsForKind(kind, payload, messages, len(tools) > 0)
	summaryRequest := kind == kindCompaction || (kind == kindAuto && noToolsAsked(messages))
	if acpMode {
		if kind.temporary() {
			key = "" // no conversation to commit to or replace
		}
		acpDispatch(messages, tools, model, key, s, noTools, summaryRequest)
		return
	}
	msgs := plain(messages)
	fullPrompt := buildPrompt(messages, len(tools) > 0, true)
	var found *conv
	var delta []any
	if key != "" {
		found, delta = findConv(key, model, msgs)
	}
	if found != nil {
		logf("resume %s conv=%s send=%d/%d", key, jsSlice(found.id, 8), len(delta), len(msgs))
	}
	sysNow := sysText(messages)
	sys := sha(sysNow)
	o := startOpts{model: model, tools: tools, sink: s, key: key, msgs: msgs, fullPrompt: fullPrompt, sys: sys, sysBody: sysNow, prompt: fullPrompt, summaryRequest: summaryRequest}
	if found != nil {
		o.convID = found.id
		o.prompt = resumePrompt(found, sys, sysNow, delta)
	}
	o.forbidTools(noTools)
	startRun(o)
}

// commitAbandonedACP commits messages[:k] before killing an abandoned ACP turn so the
// next request resumes the same session instead of replaying earlier tool results or
// opening a new session. Caller must hold mu.
func commitAbandonedACP(stale *run, key string, current []any, live map[string]bool) {
	if !acpMode || !stale.acp || stale.asess == nil || stale.asess.id == "" {
		return
	}
	sess := stale.asess
	if acpSess[sess.id] != sess || sess.child == nil || sess.child.dead {
		return
	}
	o := stale.opts
	if o.summaryRequest || stale.priming > 0 || key == "" || key != o.key {
		return
	}
	k := liveCallAssistantIndex(current, live)
	if k <= 0 || k < len(o.msgs) || len(stale.msgs) > k {
		return
	}
	if !hashesPrefix(current[:k], o.msgs) || !hashesPrefix(current[:k], stale.msgs) {
		return
	}
	commitConv(o.key, sess.id, o.model, current[:k], o.sys)
	rememberSys(o.sys, o.sysBody)
	logf("abandoned run %s: committed %d/%d messages already in agy", stale.name(), k, len(current))
}

func liveCallAssistantIndex(msgs []any, live map[string]bool) int {
	if len(live) == 0 {
		return -1
	}
	for i, m := range msgs {
		switch get(m, "role") {
		case "assistant":
			if calls, ok := get(m, "tool_calls").([]any); ok {
				for _, tc := range calls {
					if id, _ := get(tc, "id").(string); live[id] {
						return i
					}
				}
			}
		case "tool":
			if id, _ := get(m, "tool_call_id").(string); live[id] {
				return -1
			}
		}
	}
	return -1
}

func hashesPrefix(msgs, prefix []any) bool {
	if len(msgs) < len(prefix) {
		return false
	}
	for i, p := range prefix {
		if hashMsg(msgs[i]) != hashMsg(p) {
			return false
		}
	}
	return true
}

const (
	toolMediaHeader      = "Attached media from tool result:"
	toolMediaPlaceholder = "Media attached in the following user message."
	toolMediaReplaced    = "Media attached below."
)

func isMediaPart(p any) bool {
	switch get(p, "type") {
	case "image_url", "file", "input_audio":
		return true
	default:
		return false
	}
}

// isToolMediaMessage recognizes OpenCode's synthetic user message carrying tool-result
// media: role "user", >1 content parts, first part text == "Attached media from tool result:",
// and all remaining parts are media.
func isToolMediaMessage(m any) bool {
	if get(m, "role") != "user" {
		return false
	}
	parts, ok := get(m, "content").([]any)
	if !ok || len(parts) <= 1 {
		return false
	}
	if get(parts[0], "type") != "text" {
		return false
	}
	t, ok := get(parts[0], "text").(string)
	if !ok || t != toolMediaHeader {
		return false
	}
	for _, p := range parts[1:] {
		if !isMediaPart(p) {
			return false
		}
	}
	return true
}

// isNotice: a user message that is one of OpenCode's own notices, not something the user
// said: a single <system-update>, <shell …>, <subagent …> or a recognized
// <background-result …> element. Taken for a new request, each one threw away the turn waiting on its tool
// results and replayed the whole history into a new session.
func isNotice(m any) bool {
	if get(m, "role") != "user" || isToolMediaMessage(m) {
		return false
	}
	t := jsTrim(textOf(get(m, "content")))
	if backgroundNoticeRE.MatchString(t) {
		end := "</background-result>"
		return strings.HasSuffix(t, end) && strings.Index(t, end) == len(t)-len(end)
	}
	tag := noticeRE.FindStringSubmatch(t)
	return tag != nil && strings.HasSuffix(t, "</"+tag[1]+">")
}

var noticeRE = regexp.MustCompile(`^<(system-update|shell|subagent)[\s>]`)
var backgroundNoticeRE = regexp.MustCompile(`^<background-result\s+kind="(?:shell|subagent)"[\s>]`)

func noToolsForRequest(payload any, messages []any, hasTools bool) bool {
	choice := get(payload, "tool_choice")
	if choice == "none" {
		return true
	}
	if choice == "required" {
		return false
	}
	name, ok := get(get(choice, "function"), "name").(string)
	if get(choice, "type") == "function" && ok && jsTrim(name) != "" {
		return false
	}
	return hasTools && noToolsAsked(messages)
}

// noToolsForKind applies an explicit request kind before the legacy heuristics: an explicit
// primary never counts as a summary, with or without tools already in flight; compaction is
// always tool-free; title and generate follow tool_choice alone.
func noToolsForKind(kind requestKind, payload any, messages []any, hasTools bool) bool {
	switch kind {
	case kindPrimary, kindTitle, kindGenerate:
		return get(payload, "tool_choice") == "none"
	case kindCompaction:
		return true
	}
	return noToolsForRequest(payload, messages, hasTools)
}

// noToolsAsked recognizes the observed OpenCode compaction prompt and retry.
func noToolsAsked(messages []any) bool {
	if len(messages) == 0 {
		return false
	}
	last := messages[len(messages)-1]
	if get(last, "role") != "user" || isToolMediaMessage(last) {
		return false
	}
	text := textOf(get(last, "content"))
	if text == "The previous response did not fill in the required summary template. Do not call tools. Return the summary as text using the exact section headings from the template." {
		if len(messages) < 2 {
			return false
		}
		previous := messages[len(messages)-2]
		return get(previous, "role") == "user" && !isToolMediaMessage(previous) && isCompactionPrompt(textOf(get(previous, "content")))
	}
	return isCompactionPrompt(text)
}

func isCompactionPrompt(text string) bool {
	parts := strings.Split(text, "\n\n")
	if len(parts) < 4 || (parts[0] != "You MUST summarize the conversation above into a structured summary that will be given to another agent to resume the work." &&
		parts[0] != "Update the existing checkpoint in the conversation above into one consolidated summary.") {
		return false
	}
	lastParagraph := parts[len(parts)-1]
	return parts[len(parts)-2] == "Do not continue the task or call tools." &&
		(lastParagraph == "Return only the structured summary in the requested format." ||
			lastParagraph == "Return only the structured summary in the requested format. Do not include a preamble, explanation, or other commentary.") &&
		hasSummaryTemplate(strings.Join(parts[1:len(parts)-2], "\n\n"))
}

func hasSummaryTemplate(text string) bool {
	start := strings.Index(text, "<template>")
	if start < 0 {
		return false
	}
	body := text[start+len("<template>"):]
	end := strings.Index(body, "</template>")
	return end >= 0 && jsTrim(body[:end]) != ""
}

const noToolsNote = "Tool calls are disabled for this reply and will fail. Answer with text only."

const resumeLatestNotice = "The latest user message replaces any earlier plan, style or format in this conversation. Follow it.\n\n"

// resumeSysUpdate builds the system prompt update prefix when resuming convID, comparing
// against the system hash that ACP session actually received when known, else convSys.
// Caller must hold mu.
func resumeSysUpdate(convID, convSys, sys, sysNow string) string {
	prevSys := convSys
	if sess := acpSess[convID]; sess != nil && sess.sys != "" {
		prevSys = sess.sys
	}
	if prevSys == sys || sysNow == "" {
		return ""
	}
	prev, ok := lookupSys(prevSys)
	if !ok {
		logf("system changed: sent full chars=%d reason=unknown_previous", len(sysNow))
		return "System (updated instructions, replace the earlier ones): " + sysNow + "\n\n"
	}
	diffMsg, changedLines, _ := formatSystemDiff(prev, sysNow)
	if len(diffMsg)*2 > len(sysNow) {
		logf("system changed: sent full chars=%d reason=large_change", len(sysNow))
		return "System (updated instructions, replace the earlier ones): " + sysNow + "\n\n"
	}
	logf("system changed: sent diff lines=%d chars=%d of %d", changedLines, len(diffMsg), len(sysNow))
	return diffMsg + "\n\n"
}

func hasUserMessage(msgs []any) bool {
	for _, m := range msgs {
		if get(m, "role") == "user" && !isToolMediaMessage(m) && !isNotice(m) {
			return true
		}
	}
	return false
}

func resumeLatestPrefix(delta []any) string {
	if hasUserMessage(delta) {
		return resumeLatestNotice
	}
	return ""
}

// resumePrompt is what a resumed conversation is sent: only the new messages.
// Any instruction the user gives is the newest turn; say so, or a resumed conversation
// keeps following whatever it settled into and the new instruction gets ignored.
// Re-send the system prompt only when it changes,
// but always say that the newest instruction wins when a user message is present.
func resumePrompt(found *conv, sys, sysNow string, delta []any) string {
	return resumeSysUpdate(found.id, found.sys, sys, sysNow) + resumeLatestPrefix(delta) + buildPrompt(delta, false, false)
}

// handleMcp is a minimal MCP streamable-HTTP server (JSON responses only).
func handleMcp(w http.ResponseWriter, r *http.Request) {
	var run *run
	var acpTools []any // ACP: the session's tools, served even while no turn is running
	if acpMode {
		mu.Lock()
		sess := bridges[r.Header.Get("X-Agy-Bridge")]
		if sess != nil {
			run, acpTools = sess.turn, sess.tools
		}
		mu.Unlock()
		if sess == nil {
			sendJSON(w, 404, obj{{"error", obj{{"message", "unknown bridge session"}}}})
			return
		}
	} else {
		run = runForSocket(r.Context().Value(ctxKey{}).(*connState), listenPort)
	}
	body, err := io.ReadAll(r.Body)
	var msg any
	if err == nil {
		msg, err = parseJSON(body)
	}
	if err != nil {
		sendJSON(w, 400, obj{{"error", "bad json"}})
		return
	}
	if msg == nil {
		panic("TypeError: Cannot read properties of null (reading 'id')")
	}
	id := get(msg, "id")
	reply := func(result any) {
		sendJSON(w, 200, obj{{"jsonrpc", "2.0"}, {"id", id}, {"result", result}})
	}
	if id == undefined { // notification; Node answers with an empty chunked body, not Content-Length: 0
		w.Header().Set("Transfer-Encoding", "chunked")
		w.WriteHeader(202)
		return
	}
	params := get(msg, "params")
	switch get(msg, "method") {
	case "initialize":
		pv := get(params, "protocolVersion")
		if !truthy(pv) {
			pv = "2025-03-26"
		}
		reply(obj{{"protocolVersion", pv}, {"capabilities", obj{{"tools", obj{}}}}, {"serverInfo", obj{{"name", "opencode"}, {"version", "1.0.0"}}}})
	case "ping":
		reply(obj{})
	case "tools/list":
		tools := acpTools
		if !acpMode && run != nil {
			tools = run.tools
		}
		out := make([]any, len(tools))
		for i, t := range tools {
			desc, _ := get(t, "description").(string)
			if get(t, "name") != "execute" { // execute's description carries the Code Mode tool catalog: keep it whole
				desc = jsSlice(desc, descMax)
			}
			out[i] = obj{{"name", get(t, "name")}, {"description", desc}, {"inputSchema", mcpInputSchema(t)}}
		}
		if canWait(tools) {
			out = append(out, waitToolSpec)
		}
		reply(obj{{"tools", out}})
	case "tools/call":
		callTool(w, r, run, params, id, reply)
	default:
		sendJSON(w, 200, obj{{"jsonrpc", "2.0"}, {"id", id}, {"error", obj{{"code", -32601}, {"message", "method not found"}}}})
	}
}

func mcpInputSchema(tool any) any {
	if schema := get(tool, "parameters"); truthy(schema) {
		return schema
	}
	return obj{{"type", "object"}, {"properties", obj{}}}
}

func callTool(w http.ResponseWriter, r *http.Request, run *run, params, rpcID any, reply func(any)) {
	mu.Lock()
	if run == nil || run.done || len(run.tools) == 0 {
		mu.Unlock()
		reply(obj{{"isError", true}, {"content", []any{obj{{"type", "text"}, {"text", "no OpenCode tools in this run"}}}}})
		return
	}
	name, args := get(params, "name"), get(params, "arguments")
	owner := ""
	if run.acp && run.asess != nil {
		owner = run.asess.id
	}
	if run.priming > 0 {
		if run.acp && run.asess != nil {
			logf("acp %s: call during context loading answered with the loading note", jsSlice(run.asess.id, 8))
		}
		mu.Unlock()
		reply(obj{{"isError", true}, {"content", []any{obj{{"type", "text"}, {"text", primingNote}}}}})
		return
	}
	run.arrived()
	args = stripAgyArgs(run.tools, name, args)
	if run.opts.noTools {
		logf("run %s: %s call refused, the request forbids tools", run.name(), toStr(name))
		mu.Unlock()
		reply(obj{{"isError", true}, {"content", []any{obj{{"type", "text"}, {"text", noToolsNote}}}}})
		return
	}
	if name == "read" {
		if owner != "" && isResultRead(args) {
			run.alive()
			mu.Unlock()
			text := cachedResultRead(args, owner)
			reply(obj{{"content", []any{obj{{"type", "text"}, {"text", text}}}}})
			return
		}
		if text, ok, isErr := spillRead(args, owner); ok {
			run.alive() // a local read is activity the idle timer must see
			if run.acp {
				logf("acp %s: saved-output read answered locally", jsSlice(run.asess.id, 8))
			}
			mu.Unlock()
			reply(obj{{"content", []any{obj{{"type", "text"}, {"text", text}}}}, {"isError", isErr}})
			return
		}
	}
	waits := canWait(run.tools)
	if waits && name == waitTool {
		p := run.heldCalls[toStr(get(args, "id"))]
		mu.Unlock()
		waitResult(r, run, p, owner, reply)
		return
	}
	p := &parked{id: "call_" + strings.ReplaceAll(uuid(), "-", "")[:24], rpcID: rpcID, reply: make(chan obj, 1), since: time.Now()}
	run.bridgeCall(name, args, p)
	mu.Unlock()
	var hold <-chan time.Time
	if waits {
		t := time.NewTimer(callHold)
		defer t.Stop()
		hold = t.C
	}
	select {
	case body := <-p.reply:
		sendJSON(w, 200, p.formatResult(body, owner))
	case <-hold:
		mu.Lock()
		select {
		case body := <-p.reply: // the result came at the same moment
			mu.Unlock()
			sendJSON(w, 200, p.formatResult(body, owner))
			return
		default:
		}
		run.hold(p)
		logf("run %s: %s still open after %d s, held for %s", run.name(), toStr(name), int(callHold.Seconds()), waitTool)
		mu.Unlock()
		reply(stillRunning(p))
	case <-r.Context().Done():
		// agy stopped waiting: its MCP calls time out after three minutes
		mu.Lock()
		run.dropCall(p, toStr(name))
		mu.Unlock()
	}
}

// Remove CLI-added metadata unless the client tool declares the parameter itself.
var agyOwnArgs = []string{"toolSummary", "toolAction", "waitForPreviousTools"}

func stripAgyArgs(tools []any, name, args any) any {
	o, ok := args.(obj)
	if !ok {
		return args
	}
	var props any
	for _, t := range tools {
		if get(t, "name") == name {
			props = get(get(t, "parameters"), "properties")
			break
		}
	}
	out := o
	for _, k := range agyOwnArgs {
		if get(out, k) == undefined || get(props, k) != undefined {
			continue
		}
		kept := make(obj, 0, len(out))
		for _, e := range out {
			if e.k != k {
				kept = append(kept, e)
			}
		}
		out = kept
	}
	return out
}

// waitResult answers a wait_result call: the held call's result as soon as it is there,
// or stillRunning again after callHold.
func waitResult(r *http.Request, run *run, p *parked, owner string, reply func(any)) {
	if p == nil {
		reply(obj{{"isError", true}, {"content", []any{obj{{"type", "text"}, {"text", "no call with this id is waiting: its result was delivered already, or the id is wrong"}}}}})
		return
	}
	t := time.NewTimer(callHold)
	defer t.Stop()
	select {
	case body := <-p.reply:
		mu.Lock()
		delete(run.heldCalls, p.id)
		mu.Unlock()
		reply(get(p.formatResult(body, owner), "result")) // answer under this request's id
	case <-t.C:
		reply(stillRunning(p))
	case <-r.Context().Done():
	}
}

// parseAgyTelemetry parses AGY_PROXY_AGY_TELEMETRY.
// Empty or "on" keeps telemetry enabled; "off" disables it; ok is false for other values.
func parseAgyTelemetry(raw string) (off, ok bool) {
	switch raw {
	case "", "on":
		return false, true
	case "off":
		return true, true
	default:
		return false, false
	}
}

func agyTelemetryDisabled() bool {
	off, _ := parseAgyTelemetry(os.Getenv("AGY_PROXY_AGY_TELEMETRY"))
	return off
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp-stdio" {
		os.Exit(runRelay())
	}
	if len(os.Args) > 1 && os.Args[1] == "opencode-config" {
		if err := printOpenCodeConfig(os.Args[2:], os.Stdout); err != nil {
			die(err)
		}
		return
	}
	switch b := envStr("AGY_PROXY_BACKEND", "acp"); b {
	case "print":
	case "acp":
		acpMode = true
	default:
		die(fmt.Errorf("AGY_PROXY_BACKEND must be print or acp, not %q", b))
	}
	if b := acpBuiltins; b != "allow" && b != "deny" {
		die(fmt.Errorf("AGY_PROXY_ACP_BUILTINS must be allow or deny, not %q", b))
	}
	if acpMode && acpLean() && acpBuiltins != "deny" {
		die(errors.New("AGY_PROXY_ACP_LEAN=1 requires AGY_PROXY_ACP_BUILTINS=deny"))
	}
	watchStdin := acpMode && len(os.Args) == 2 && os.Args[1] == "--watch-stdin"
	if watchStdin {
		logOut = os.Stderr
	}
	proxyToken = loadToken()
	tokenDigest = sha256.Sum256([]byte(proxyToken))
	if err := os.MkdirAll(imgDir, 0o777); err != nil {
		die(err)
	}
	if listenPort < 0 || listenPort > 65535 || listenPort != float64(int(listenPort)) {
		die(fmt.Errorf("AGY_PROXY_PORT %s should be >= 0 and < 65536", jsNum(listenPort)))
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(int(listenPort))))
	if errors.Is(err, syscall.EADDRINUSE) { // the line Node's uncaughtException handler logs
		fmt.Fprintf(os.Stderr, "uncaught Error: listen EADDRINUSE: address already in use %s:%s\n", listenHost, jsNum(listenPort))
		os.Exit(1)
	}
	if err != nil {
		die(err)
	}
	logf("agy-proxy listening on http://%s:%s", listenHost, jsNum(listenPort))
	if raw := os.Getenv("AGY_PROXY_COMPACT_AT"); raw != "" {
		if _, ok := parseCompactAt(raw); !ok {
			logf("ignoring invalid AGY_PROXY_COMPACT_AT=%q", raw)
		}
	}
	if raw := os.Getenv("AGY_PROXY_AGY_TELEMETRY"); raw != "" {
		if off, ok := parseAgyTelemetry(raw); !ok {
			logf("ignoring invalid AGY_PROXY_AGY_TELEMETRY, using default on")
		} else if off {
			logf("agy telemetry disabled (--disable-telemetry)")
		}
	}
	if acpMode {
		sessionStore := startSessionStore(sessionFile())
		host, port, _ := net.SplitHostPort(ln.Addr().String())
		if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
			host = "127.0.0.1"
		}
		bridgeURL = "http://" + net.JoinHostPort(host, port) + "/mcp"
		logf("backend acp, cwd %s, built-ins %s", acpCwd, acpBuiltins)
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		if watchStdin {
			// The host reads stderr; if it dies, a log line must not kill the bridge with
			// SIGPIPE before stdin EOF has stopped agy.
			signal.Ignore(syscall.SIGPIPE)
			fmt.Fprintln(os.Stdout, port)
			go func() {
				_, _ = io.Copy(io.Discard, os.Stdin)
				sig <- syscall.SIGTERM
			}()
		}
		go func() { // stop agy and its relays before leaving
			<-sig
			sessionStore.stop()
			acpShutdown()
			os.Exit(0)
		}()
	}
	die(newServer().Serve(ln))
}

func newServer() *http.Server {
	return &http.Server{
		Handler: guarded(route),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			cs := &connState{}
			if a, ok := c.RemoteAddr().(*net.TCPAddr); ok {
				cs.port = a.Port
			}
			return context.WithValue(ctx, ctxKey{}, cs)
		},
		ReadHeaderTimeout: 60 * time.Second,
		IdleTimeout:       5 * time.Second,
	}
}
