package main

// A fake `agy acp` for the ACP tests: the test binary run again as `agy acp` (see TestMain),
// speaking the protocol shapes measured against agy 1.5.12. What a prompt does is chosen by
// markers in its text: MODE:<name> and the payload between << and >>.
//
//	echo <<text>>        the text as two message chunks
//	think <<text>>       a thought chunk, then the text
//	tool <<n|{json};;n|{json}>>  permission request + MCP call through the real relay, per tool, in parallel
//	  STAGGER:<gap>,<review>  the calls of the step as real agy makes them: announced <gap> ms apart, as
//	                          the model writes them, each reaching the MCP server <review> ms after that
//	  SEQ                     run the listed calls sequentially, one step after another
//	  GHOST                   one more call of the session's own server is announced and never made
//	builtin | global | readfile <<path>>  a permission request for run_command, mcp_opencode_read, read_file
//	texttoolauth         text, then a tool call, then a fragmented 403 warning after its result
//	silent               a declined built-in, then nothing (until told why)
//	slow, hang           chunks until cancelled; nothing until cancelled
//	die                  the process exits mid-turn
//	apierr               agy retrying a failed API call: an error line every 100 ms, six times, until cancelled
//	apiretry, apionce, apiauth, apiforbidden, warn  one error line then an answer; one 400 line and nothing else; a 401/403 line; text starting with ⚠ that is no error
//	NOUSAGE              no usage_update, no usage in the result
//	envtoken             the text is whether AGY_PROXY_TOKEN is in agy's environment
//	USED:<n>             the usage_update `used` of the turn (default 1000 x the session's prompt count)
//
// Environment: FAKE_MCP_DIR (where it makes a directory per MCP server name), FAKE_LOG (every message in, and events), FAKE_STATE (sessions survive a
// restart), FAKE_RESUME_FAIL=resume|all, FAKE_APPEND_MAX (refuse a longer systemPrompt.append).

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "mcp-stdio" {
		os.Exit(runRelay())
	}
	if len(os.Args) > 1 && os.Args[1] == "acp" && os.Getenv("FAKE_AGY") != "" {
		fakeAgy()
		os.Exit(0)
	}
	if os.Getenv("FAKE_PROXY_MAIN") != "" { // the test binary as the proxy itself
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fRelay struct {
	in   io.Writer
	mu   sync.Mutex
	next int
	pend map[int]chan any
	pid  int
}

func (r *fRelay) call(method string, params any) any {
	r.mu.Lock()
	r.next++
	id := r.next
	ch := make(chan any, 1)
	r.pend[id] = ch
	r.mu.Unlock()
	r.mu.Lock()
	io.WriteString(r.in, stringify(obj{{"jsonrpc", "2.0"}, {"id", id}, {"method", method}, {"params", params}})+"\n")
	r.mu.Unlock()
	select {
	case v := <-ch:
		return v
	case <-time.After(20 * time.Second):
		return nil
	}
}

type fSess struct {
	id, slot string
	prompts  int
	cancel   chan struct{}
	relay    *fRelay
}

type fakeAgyT struct {
	omu, lmu, mu sync.Mutex
	sess         map[string]*fSess
	perm         map[string]chan any
	pn           int
}

func (f *fakeAgyT) logLine(s string) {
	f.lmu.Lock()
	defer f.lmu.Unlock()
	if p := os.Getenv("FAKE_LOG"); p != "" {
		if fh, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintln(fh, s)
			fh.Close()
		}
	}
}

func (f *fakeAgyT) send(v obj) {
	f.omu.Lock()
	defer f.omu.Unlock()
	fmt.Fprintln(os.Stdout, stringify(v))
}

func (f *fakeAgyT) reply(id any, result any) {
	f.send(obj{{"jsonrpc", "2.0"}, {"id", id}, {"result", result}})
}

func (f *fakeAgyT) fail(id any, msg string) {
	f.send(obj{{"jsonrpc", "2.0"}, {"id", id}, {"error", obj{{"code", -32602}, {"message", msg}}}})
}

func (f *fakeAgyT) update(sid string, u obj) {
	f.send(obj{{"jsonrpc", "2.0"}, {"method", "session/update"}, {"params", obj{{"sessionId", sid}, {"update", u}}}})
}

func (f *fakeAgyT) sendCommands(sid string, names ...string) {
	cmds := make([]any, 0, len(names))
	for _, n := range names {
		if n != "" {
			cmds = append(cmds, obj{{"name", n}})
		}
	}
	f.update(sid, obj{{"sessionUpdate", "available_commands_update"}, {"availableCommands", cmds}})
}

func (f *fakeAgyT) sendDefaultCommands(sid string) {
	if os.Getenv("FAKE_NO_COMMANDS_UPDATE") == "1" {
		return
	}
	if os.Getenv("FAKE_OMIT_COMPACT") == "1" {
		f.sendCommands(sid, "plan", "learn")
		return
	}
	f.sendCommands(sid, "plan", "compact")
}

func (f *fakeAgyT) text(sid, t string) {
	f.update(sid, obj{{"sessionUpdate", "agent_message_chunk"}, {"content", obj{{"type", "text"}, {"text", t}}}})
}

// permission asks the proxy and reports whether it allowed.
func (f *fakeAgyT) permission(sid string, tc obj) bool {
	f.mu.Lock()
	f.pn++
	id := strconv.Itoa(f.pn)
	ch := make(chan any, 1)
	f.perm[id] = ch
	f.mu.Unlock()
	f.send(obj{{"jsonrpc", "2.0"}, {"id", id}, {"method", "session/request_permission"}, {"params", obj{{"sessionId", sid}, {"toolCall", tc},
		{"options", []any{obj{{"optionId", "allow"}, {"name", "Allow"}, {"kind", "allow_once"}}, obj{{"optionId", "deny"}, {"name", "Deny"}, {"kind", "reject_once"}}}}}}})
	res := <-ch
	ok := get(get(res, "outcome"), "optionId") == "allow"
	f.logLine(fmt.Sprintf("EV permission %s %v", toStr(get(tc, "name")), ok))
	return ok
}

func fakeAgy() {
	f := &fakeAgyT{sess: map[string]*fSess{}, perm: map[string]chan any{}}
	f.logLine(fmt.Sprintf("EV start %d", os.Getpid()))
	f.logLine("EV args " + strings.Join(os.Args[1:], " "))
	for i, arg := range os.Args[:len(os.Args)-1] {
		if arg == "--agent" {
			agent, _ := os.ReadFile(filepath.Join(".agents", "agents", os.Args[i+1]+".md"))
			if strings.Contains(string(agent), "tools: []") && !strings.Contains(string(agent), "mcpServers:") {
				f.logLine("EV lean agent")
			}
		}
	}
	if q := os.Getenv("FAKE_CMD_QUEUE"); q != "" {
		go func() {
			for {
				b, err := os.ReadFile(q)
				if err == nil && len(b) > 0 {
					os.Remove(q)
					for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
						sid, rest, ok := strings.Cut(strings.TrimSpace(line), ":")
						if !ok {
							continue
						}
						var names []string
						if rest != "" {
							names = strings.Split(rest, ",")
						}
						f.sendCommands(sid, names...)
						f.logLine("EV cmd_update " + sid + " " + rest)
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	rd := bufio.NewReaderSize(os.Stdin, 1<<20)
	for {
		line, err := rd.ReadBytes('\n')
		if len(line) > 1 {
			f.logLine("IN " + strings.TrimSpace(string(line)))
			if m, _ := parseJSON(line); m != nil {
				go f.handle(m)
			}
		}
		if err != nil {
			return
		}
	}
}

func (f *fakeAgyT) open(id string, p any) *fSess {
	s := &fSess{id: id, cancel: make(chan struct{})}
	if srvs, _ := get(p, "mcpServers").([]any); len(srvs) > 0 {
		e := srvs[0]
		s.slot = toStr(get(e, "name"))
		if d := os.Getenv("FAKE_MCP_DIR"); d != "" { // agy keeps the tool schemas of each server here
			os.MkdirAll(filepath.Join(d, s.slot), 0o755)
		}
		args := []string{}
		for _, a := range get(e, "args").([]any) {
			args = append(args, toStr(a))
		}
		cmd := exec.Command(toStr(get(e, "command")), args...)
		cmd.Env = os.Environ()
		for _, kv := range get(e, "env").([]any) {
			cmd.Env = append(cmd.Env, toStr(get(kv, "name"))+"="+toStr(get(kv, "value")))
		}
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		cmd.Start()
		r := &fRelay{in: in, pend: map[int]chan any{}, pid: cmd.Process.Pid}
		s.relay = r
		f.logLine(fmt.Sprintf("EV relay %d %s", r.pid, s.slot))
		go func() {
			rd := bufio.NewReaderSize(out, 1<<20)
			for {
				line, err := rd.ReadBytes('\n')
				if m, _ := parseJSON(line); m != nil {
					r.mu.Lock()
					ch := r.pend[int(num0(get(m, "id")))]
					r.mu.Unlock()
					if ch != nil {
						ch <- m
					}
				}
				if err != nil {
					return
				}
			}
		}()
		go func() { // what agy does when it opens an MCP server
			r.call("server/discover", obj{})
			r.call("initialize", obj{{"protocolVersion", "2025-11-25"}})
			r.mu.Lock()
			io.WriteString(r.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")
			r.mu.Unlock()
			var names []string
			if l, _ := get(get(r.call("tools/list", obj{}), "result"), "tools").([]any); l != nil {
				for _, t := range l {
					names = append(names, toStr(get(t, "name")))
				}
			}
			f.logLine("EV tools " + s.slot + " " + strings.Join(names, ","))
		}()
	}
	f.mu.Lock()
	f.sess[id] = s
	f.mu.Unlock()
	return s
}

func opened(id string) obj {
	return obj{{"sessionId", id}, {"models", obj{{"availableModels", []any{obj{{"modelId", "gemini-3.8-flash-low"}}}}, {"currentModelId", "gemini-4-neon-high"}}}, {"modes", obj{}}}
}

func (f *fakeAgyT) handle(m any) {
	method, id, p := toStr(get(m, "method")), get(m, "id"), get(m, "params")
	if get(m, "method") == undefined { // an answer to a permission request
		f.mu.Lock()
		ch := f.perm[toStr(id)]
		f.mu.Unlock()
		if ch != nil {
			ch <- get(m, "result")
		}
		return
	}
	state := os.Getenv("FAKE_STATE")
	switch method {
	case "initialize":
		f.reply(id, obj{{"protocolVersion", 1}, {"agentCapabilities", obj{{"loadSession", true}}}})
	case "session/new":
		app, _ := get(get(get(get(p, "_meta"), "antigravity"), "systemPrompt"), "append").(string)
		if max, err := strconv.Atoi(os.Getenv("FAKE_APPEND_MAX")); err == nil && len(app) > max {
			f.fail(id, "append too large")
			return
		}
		f.mu.Lock()
		ents, _ := os.ReadDir(state)
		sid := fmt.Sprintf("fake-%d", len(ents)+1)
		os.WriteFile(state+"/"+sid, nil, 0o644)
		f.mu.Unlock()
		f.open(sid, p)
		f.reply(id, opened(sid))
		f.sendDefaultCommands(sid)
	case "session/resume", "session/load":
		sid := toStr(get(p, "sessionId"))
		fail := os.Getenv("FAKE_RESUME_FAIL")
		if _, err := os.Stat(state + "/" + sid); err != nil || fail == "all" || fail == "resume" && method == "session/resume" {
			f.fail(id, "session not found")
			return
		}
		if gate := os.Getenv("FAKE_REOPEN_GATE"); gate != "" && method == "session/resume" {
			f.logLine("EV resume held")
			for i := 0; i < 2000; i++ {
				if _, err := os.Stat(gate); err == nil {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		f.open(sid, p)
		f.reply(id, opened(sid))
		f.sendDefaultCommands(sid)
	case "session/set_model":
		if os.Getenv("FAKE_SET_MODEL_FAIL") == "1" || os.Getenv("FAKE_SET_MODEL_FAIL_FOR") == toStr(get(p, "modelId")) && os.Getenv("FAKE_SET_MODEL_FAIL_FOR") != "" {
			f.fail(id, "fake set_model failure")
			return
		}
		f.reply(id, obj{})
	case "session/close":
		f.reply(id, obj{}) // the real one leaves the session's MCP server running too
	case "session/cancel":
		f.mu.Lock()
		s := f.sess[toStr(get(p, "sessionId"))]
		f.mu.Unlock()
		if s != nil {
			f.logLine("EV cancel " + s.id)
			f.mu.Lock()
			select {
			case <-s.cancel:
			default:
				close(s.cancel)
			}
			f.mu.Unlock()
		}
	case "session/prompt":
		f.mu.Lock()
		s := f.sess[toStr(get(p, "sessionId"))]
		f.mu.Unlock()
		if s == nil {
			f.fail(id, "no such session")
			return
		}
		var text strings.Builder
		for _, b := range get(p, "prompt").([]any) {
			text.WriteString(toStr(get(b, "text")))
		}
		f.prompt(id, s, text.String())
	}
}

var (
	staggerRE = regexp.MustCompile(`STAGGER:(\d+),(\d+)`)
	stillRE   = regexp.MustCompile(`^Still running .*"id":"(call_\w+)"`)
	modeRE    = regexp.MustCompile(`MODE:(\w+)`)
	payloadRE = regexp.MustCompile(`(?s)<<(.*?)>>`)
	usedRE    = regexp.MustCompile(`USED:(\d+)`)
	cmdsRE    = regexp.MustCompile(`CMDS:([a-zA-Z0-9_,]*)`)
)

func (f *fakeAgyT) prompt(id any, s *fSess, text string) {
	if text == "/compact" {
		f.mu.Lock()
		s.cancel = make(chan struct{})
		cancel := s.cancel
		f.mu.Unlock()
		f.logLine("EV compact " + s.id)
		if ms, err := strconv.Atoi(os.Getenv("FAKE_COMPACT_DELAY_MS")); err == nil && ms > 0 {
			select {
			case <-cancel:
				f.reply(id, obj{{"stopReason", "cancelled"}})
				return
			case <-time.After(time.Duration(ms) * time.Millisecond):
			}
		}
		if os.Getenv("FAKE_COMPACT_FAIL") == "1" {
			f.fail(id, "fake compact error")
			return
		}
		if v := os.Getenv("FAKE_COMPACT_USED"); v != "" {
			if u, err := strconv.Atoi(v); err == nil {
				f.update(s.id, obj{{"sessionUpdate", "usage_update"}, {"used", u}, {"size", 1048576}})
			}
		}
		f.reply(id, obj{{"stopReason", "end_turn"}, {"usage", obj{{"inputTokens", 80}, {"outputTokens", 0}, {"cachedReadTokens", 30}, {"totalTokens", 110}}}})
		return
	}
	f.mu.Lock()
	s.prompts++
	n := s.prompts
	s.cancel = make(chan struct{})
	cancel := s.cancel
	f.mu.Unlock()
	mode, payload := "", ""
	if m := modeRE.FindStringSubmatch(text); m != nil {
		mode = m[1]
	}
	if m := payloadRE.FindStringSubmatch(text); m != nil {
		payload = m[1]
	}
	used := 1000 * n
	if m := usedRE.FindStringSubmatch(text); m != nil {
		used, _ = strconv.Atoi(m[1])
	}
	noUsage := strings.Contains(text, "NOUSAGE")
	if !noUsage {
		f.update(s.id, obj{{"sessionUpdate", "usage_update"}, {"used", 0}, {"size", 1048576}})
		f.update(s.id, obj{{"sessionUpdate", "usage_update"}, {"used", used}, {"size", 1048576}})
	}
	stop := "end_turn"
	call := func(kind, name, in string) bool {
		tc := obj{{"sessionUpdate", "tool_call"}, {"toolCallId", "call_" + name}, {"name", name}, {"status", "pending"}, {"kind", kind}, {"title", "Run " + name}, {"rawInput", mustParseAny(in)}}
		f.update(s.id, tc)
		ok := f.permission(s.id, tc)
		st := "failed"
		if ok {
			st = "completed"
		}
		f.update(s.id, obj{{"sessionUpdate", "tool_call_update"}, {"toolCallId", "call_" + name}, {"name", name}, {"status", st}, {"kind", kind}, {"rawInput", mustParseAny(in)}, {"rawOutput", obj{{"output", "out-of-" + name}}}})
		return ok
	}
	switch mode {
	case "echo", "think":
		if mode == "think" {
			f.update(s.id, obj{{"sessionUpdate", "agent_thought_chunk"}, {"content", obj{{"type", "text"}, {"text", "hmm "}}}})
		}
		h := len(payload) / 2
		f.text(s.id, payload[:h])
		f.text(s.id, payload[h:])
	case "tool":
		calls := strings.Split(payload, ";;")
		res := make([]string, len(calls))
		var wg sync.WaitGroup
		if strings.Contains(text, "CHATTER") { // the model stays busy while its call waits
			quiet := make(chan struct{})
			defer close(quiet)
			go func() {
				for {
					select {
					case <-quiet:
						return
					case <-cancel:
						return
					case <-time.After(100 * time.Millisecond):
						f.update(s.id, obj{{"sessionUpdate", "agent_thought_chunk"}, {"content", obj{{"type", "text"}, {"text", "still trying "}}}})
					}
				}
			}()
		}
		seq := strings.Contains(text, "SEQ")
		gap, review := 0, 0
		if m := staggerRE.FindStringSubmatch(text); m != nil {
			gap, _ = strconv.Atoi(m[1])
			review, _ = strconv.Atoi(m[2])
		}
		if strings.Contains(text, "GHOST") {
			f.update(s.id, obj{{"sessionUpdate", "tool_call"}, {"toolCallId", "call_ghost"}, {"name", "mcp_" + s.slot + "_ghost"}, {"status", "pending"}, {"kind", "other"}})
		}
		runCall := func(i int, name, args, tcID string, tc obj) {
			defer func() {
				f.update(s.id, obj{{"sessionUpdate", "tool_call_update"}, {"toolCallId", tcID}, {"status", "completed"}})
			}()
			time.Sleep(time.Duration(review) * time.Millisecond)
			if !f.permission(s.id, tc) {
				res[i] = "rejected"
				return
			}
			f.logLine("EV calling " + name)
			r := s.relay.call("tools/call", obj{{"name", name}, {"arguments", mustParseAny(args)}})
			if r == nil {
				res[i] = "no-answer"
				return
			}
			if e := get(r, "error"); truthy(e) {
				res[i] = "error:" + toStr(get(e, "message"))
				return
			}
			if get(get(r, "result"), "isError") == true {
				f.logLine("EV tool error " + name)
			}
			var content []any
			if c, _ := get(get(r, "result"), "content").([]any); len(c) > 0 {
				content = c
				res[i] = toStr(get(c[0], "text"))
			}
			// what a model does with "still running": it waits for the result
			for m := stillRE.FindStringSubmatch(res[i]); m != nil; m = stillRE.FindStringSubmatch(res[i]) {
				wtc := obj{{"sessionUpdate", "tool_call"}, {"toolCallId", "call_wait"}, {"name", "mcp_" + s.slot + "_wait_result"}, {"status", "pending"}, {"kind", "other"}}
				if !f.permission(s.id, wtc) {
					res[i] = "wait rejected"
					break
				}
				f.logLine("EV waiting for " + m[1])
				r := s.relay.call("tools/call", obj{{"name", "wait_result"}, {"arguments", obj{{"id", m[1]}}}})
				res[i] = "no-answer"
				content = nil
				if c, _ := get(get(r, "result"), "content").([]any); len(c) > 0 {
					content = c
					res[i] = toStr(get(c[0], "text"))
				}
			}
			f.logLine("EV result " + name + " " + res[i])
			if len(content) > 0 {
				f.logLine("EV mcp_content " + name + " " + stringify(content))
			}
		}
		for i, c := range calls {
			if seq {
				select {
				case <-cancel:
					stop = "cancelled"
				default:
				}
				if stop == "cancelled" {
					break
				}
			}
			name, args, _ := strings.Cut(c, "|")
			full := "mcp_" + s.slot + "_" + name
			tcID := "call_" + name
			if gap > 0 || seq {
				tcID += strconv.Itoa(i)
			}
			if gap > 0 && i > 0 {
				time.Sleep(time.Duration(gap) * time.Millisecond)
			}
			tc := obj{{"sessionUpdate", "tool_call"}, {"toolCallId", tcID}, {"name", full}, {"status", "pending"}, {"kind", "other"}, {"rawInput", mustParseAny(args)}}
			if os.Getenv("FAKE_LAZY_TOOLS") == "1" {
				tc.set("name", "call_mcp_tool")
				server := s.slot
				if strings.Contains(text, "OLD_SLOT:ocb0") {
					server = "ocb0"
				}
				tc.set("rawInput", obj{{"ServerName", server}, {"ToolName", name}, {"Arguments", mustParseAny(args)}})
			}
			f.update(s.id, tc)
			if seq {
				runCall(i, name, args, tcID, tc)
			} else {
				wg.Add(1)
				go func(i int, name, args, tcID string, tc obj) {
					defer wg.Done()
					runCall(i, name, args, tcID, tc)
				}(i, name, args, tcID, tc)
			}
		}
		wg.Wait()
		if os.Getenv("FAKE_CANCEL_DELAY_MS") != "" {
			for _, r := range res {
				if strings.Contains(r, "cancelled: the turn was stopped") {
					select {
					case <-cancel:
					case <-time.After(200 * time.Millisecond):
					}
					break
				}
			}
		}
		select {
		case <-cancel:
			stop = "cancelled"
		default:
			f.text(s.id, "["+strings.Join(res, "|")+"]")
			if strings.Contains(text, "SLOWAFTER") {
				for i := 0; i < 100; i++ {
					select {
					case <-cancel:
						stop = "cancelled"
					case <-time.After(50 * time.Millisecond):
						f.text(s.id, "t ")
						continue
					}
					break
				}
			}
		}
	case "builtin":
		if call("execute", "run_command", `{"CommandLine":"echo hi"}`) {
			f.text(s.id, "builtin:allowed")
		} else {
			f.text(s.id, "builtin:declined")
		}
	case "global":
		if call("other", "mcp_opencode_read", `{"path":"/etc/hostname"}`) {
			f.text(s.id, "global:allowed")
		} else {
			f.text(s.id, "global:declined")
		}
	case "readfile":
		if call("read", "read_file", `{"Path":"`+payload+`"}`) {
			f.text(s.id, "read:allowed")
		} else {
			f.text(s.id, "read:declined")
		}
	case "silent":
		if payload == "global" {
			call("other", "mcp_opencode_read", `{"path":"/etc/hostname"}`)
		} else {
			call("execute", "run_command", `{"CommandLine":"ls"}`)
		}
	case "slow", "hang":
		for i := 0; i < 200 && stop != "cancelled"; i++ {
			if mode == "slow" {
				f.text(s.id, fmt.Sprintf("t%d ", i))
			}
			select {
			case <-cancel:
				stop = "cancelled"
			case <-time.After(50 * time.Millisecond):
			}
		}
	case "apierr":
		for i := 1; i <= 6 && stop != "cancelled"; i++ {
			f.logLine(fmt.Sprintf("EV apierr %d", i))
			f.text(s.id, fmt.Sprintf("\n⚠ API error (attempt %d): RESOURCE_EXHAUSTED (code 429): Resource has been exhausted (e.g. check quota).\n", i))
			select {
			case <-cancel:
				stop = "cancelled"
			case <-time.After(100 * time.Millisecond):
			}
		}
	case "apiretry":
		f.text(s.id, "\n⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): Resource has been exhausted (e.g. check quota).\n")
		time.Sleep(50 * time.Millisecond)
		f.text(s.id, "answer")
	case "apionce":
		f.text(s.id, "\n⚠ INVALID_ARGUMENT (code 400): bad schema")
	case "quota":
		f.text(s.id, "\n⚠ Individual quota")
		f.text(s.id, " reached. SECRET_PLAN_DETAIL. Resets in 3h42m48s.\n")
	case "latequota":
		f.text(s.id, "partial answer")
		f.text(s.id, "\n⚠ Individual quota reached. SECRET_PLAN_DETAIL. Resets in 3h42m48s.\n")
	case "apiauth":
		f.text(s.id, "\n⚠ UNAUTHENTICATED (code 401): SECRET_401_DETAIL")
	case "apiforbidden":
		f.text(s.id, "\n⚠ PERMISSION_DENIED (code 403): SECRET_403_DETAIL")
	case "lateauth":
		f.text(s.id, "partial answer")
		f.text(s.id, "⚠ UNAUTHENTICATED (code ")
		f.text(s.id, "401): PRIVATE_LATE")
	case "inlineauth":
		f.text(s.id, "partial answer\n⚠ PERMISSION_DENIED (code 403): PRIVATE_LATE")
	case "apiauthfrag":
		// Fragmented warning, the diagnostic follows the complete line.
		f.text(s.id, "\n⚠ API err")
		f.text(s.id, "or (attempt 1): PERMISSION_DENIED (code 403): ")
		f.text(s.id, strings.Repeat("S", 400))
	case "apiauthsplit":
		// The warning line completes together with a partial next line.
		f.text(s.id, "\n⚠ API err")
		f.text(s.id, "or (attempt 1): PERMISSION_DENIED (code 403): SECRET_403_DETAIL\nPARTIAL_403_DIAG")
	case "apiretryfrag":
		f.text(s.id, "\n⚠ API err")
		f.text(s.id, "or (attempt 1): RESOURCE_EXHAUSTED (code 429): ")
		f.text(s.id, strings.Repeat("D", 400))
		time.Sleep(20 * time.Millisecond)
		f.text(s.id, "\nanswer")
	case "apirpcfail":
		// A recognized API warning, then an RPC error with arbitrary text.
		f.text(s.id, "\n⚠ API error (attempt 1): RESOURCE_EXHAUSTED (code 429): SECRET_API_DETAIL\n")
		f.fail(id, "SECRET_RPC_DETAIL permission denied")
		return
	case "rpcfail":
		f.fail(id, "SECRET_RPC_DETAIL permission denied")
		return
	case "rpcfailforge":
		f.fail(id, "SECRET_RPC_DETAIL API error 403 FORGED: secret")
		return
	case "texttoolauth", "warntoolauth":
		if mode == "warntoolauth" {
			f.text(s.id, "⚠ careful")
		} else {
			f.text(s.id, "before-tool")
		}
		name, tcID := "mcp_"+s.slot+"_alpha", "call_alpha"
		tc := obj{{"sessionUpdate", "tool_call"}, {"toolCallId", tcID}, {"name", name}, {"status", "pending"}, {"kind", "other"}, {"rawInput", mustParseAny(`{"x":1}`)}}
		f.update(s.id, tc)
		if f.permission(s.id, tc) {
			f.logLine("EV calling " + name)
			s.relay.call("tools/call", obj{{"name", name}, {"arguments", mustParseAny(`{"x":1}`)}})
		}
		f.update(s.id, obj{{"sessionUpdate", "tool_call_update"}, {"toolCallId", tcID}, {"status", "completed"}})
		f.text(s.id, "\n⚠ API err")
		f.text(s.id, "or (attempt 1): PERMISSION_DENIED (code 403): ")
		f.text(s.id, "SECRET_AFTER_TOOL")
	case "warn":
		f.text(s.id, "⚠")
		f.text(s.id, " careful: x\nmore")
	case "envtoken":
		f.text(s.id, "token in env: "+strconv.FormatBool(os.Getenv("AGY_PROXY_TOKEN") != ""))
	case "die":
		f.text(s.id, "dying")
		time.Sleep(50 * time.Millisecond)
		os.Exit(3)
	case "tokenlimit":
		f.text(s.id, "partial output")
		stop = "max_tokens"
	default:
		if strings.Contains(text, "declined automatically") {
			f.text(s.id, "switched")
		} else {
			f.text(s.id, "ok")
		}
	}
	if stop == "cancelled" {
		if ms, err := strconv.Atoi(os.Getenv("FAKE_CANCEL_DELAY_MS")); err == nil && ms > 0 {
			f.logLine("EV cancel_delay " + s.id)
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	}
	if m := cmdsRE.FindStringSubmatch(text); m != nil {
		var names []string
		if m[1] != "" {
			names = strings.Split(m[1], ",")
		}
		f.sendCommands(s.id, names...)
	}
	if noUsage {
		f.reply(id, obj{{"stopReason", stop}})
		return
	}
	if os.Getenv("FAKE_PROMPT_USAGE") == "1" {
		f.reply(id, obj{{"stopReason", stop}, {"usage", obj{{"inputTokens", 100 * n}, {"outputTokens", 10 * n}, {"cachedReadTokens", 50 * n}, {"cachedWriteTokens", 7 * n}, {"thoughtTokens", 3 * n}, {"totalTokens", 160 * n}}}})
		return
	}
	f.reply(id, obj{{"stopReason", stop}, {"usage", obj{{"inputTokens", 100 * n}, {"outputTokens", 10}, {"cachedReadTokens", 50}, {"cachedWriteTokens", 0}, {"thoughtTokens", 0}, {"totalTokens", 160 * n}}}})
}

func mustParseAny(s string) any {
	v, err := parseJSON([]byte(s))
	if err != nil || v == nil {
		return obj{}
	}
	return v
}
