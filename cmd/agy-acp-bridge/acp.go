package main

// The ACP backend (AGY_PROXY_BACKEND=acp): one long-lived `agy acp` process, shared by
// every conversation, spoken to in newline-delimited JSON-RPC on stdio.
//
// A run is one turn: one session/prompt on one ACP session, which may span several HTTP
// responses (each ending in tool_calls) exactly like a print-mode run; parking, batching,
// the read-budget nudge, spill reads and the idle timer are the run code in run.go.
// Like there, every callback takes mu, and nothing holds mu across a wait for agy.
//
// Tool identity: each session that has tools gets its own MCP server entry, the proxy
// binary in `mcp-stdio` mode (relay.go), carrying a random bridge id; /mcp maps that id
// straight to the session (bridges). Nothing is guessed from sockets or pids.
//
// Server names: agy puts the tool schemas of every MCP server in
// ~/.gemini/antigravity-cli/mcp/<name>/ and never removes them, a second live session
// using a name gets a hash-suffixed name (and directory), and session/close does not stop
// the session's MCP process. So names come from a fixed pool, ocb0..ocb<N-1>, one per
// tool-bearing session opened in a child; when the pool is used up the child is replaced
// as soon as no request is using it, and the pool starts again (sessions are reopened with
// session/resume). That bounds both the directories and the relay processes; the directories
// this process made are removed at shutdown.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	acpMode     = false
	acpBuiltins = envStr("AGY_PROXY_ACP_BUILTINS", "deny")
	acpCwd      = envStr("AGY_PROXY_ACP_CWD", filepath.Join(cacheHome(), "agy-proxy", "acp-cwd"))
	acpSlots    = func() int {
		if n := envNum("AGY_PROXY_ACP_SLOTS", 16); n >= 1 && n < 1000 {
			return int(n)
		}
		return 16
	}()
	agyMcpDir  = filepath.Join(homeDir(), ".gemini", "antigravity-cli", "mcp")
	bridgeURL  string // where relays reach this proxy; set once the listener is up
	proxyToken string // the bearer token relays send

	acpc       *acpChild // the current agy acp process, nil until first use; guarded by mu
	acpGate    sync.Mutex
	mcpSeen    = map[string]bool{}   // server names handed out in this process
	mcpMade    = map[string]bool{}   // those whose directory under agyMcpDir did not exist then: agy made it for us
	acpSess    = map[string]*asess{} // ACP session id -> session
	bridges    = map[string]*asess{} // bridge id -> session
	acpKeyRuns = map[string][]*run{} // session key -> live (!done) ACP runs, oldest first

	acpBusyTimeout    = 15 * time.Second
	acpCompactTimeout = 5 * time.Minute
	compactAtRE       = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)([kKmM]?)$`)
)

// parseCompactAt parses AGY_PROXY_COMPACT_AT (integer tokens, optional K or M suffix).
// Empty or 0 disables compaction; ok is false for malformed values.
func parseCompactAt(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, true
	}
	m := compactAtRE.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	numStr, suf := m[1], strings.ToUpper(m[2])
	if suf == "" {
		if strings.Contains(numStr, ".") {
			return 0, false
		}
		n, err := strconv.ParseInt(numStr, 10, 64)
		if err != nil || n > int64(math.MaxInt) {
			return 0, false
		}
		return int(n), true
	}
	f, err := strconv.ParseFloat(numStr, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	mult := 1000.0
	if suf == "M" {
		mult = 1000000.0
	}
	val := math.Round(f * mult)
	if math.IsNaN(val) || math.IsInf(val, 0) || val > float64(math.MaxInt) || (f > 0 && val < 1) {
		return 0, false
	}
	return int(val), true
}

func acpCompactAt() int {
	n, _ := parseCompactAt(os.Getenv("AGY_PROXY_COMPACT_AT"))
	return n
}

func cacheHome() string {
	return envStr("XDG_CACHE_HOME", filepath.Join(homeDir(), ".cache"))
}

type rpcRes struct {
	result any
	err    string
}

type acpChild struct {
	cmd        *exec.Cmd
	pid        int
	kill       func()
	in         io.WriteCloser
	wmu        sync.Mutex
	nextID     int
	pend       map[int]chan rpcRes
	slots      int // names handed out so far
	leases     int // requests using this child
	dead       bool
	exited     chan struct{}
	stderr     []byte
	compactCmd map[string]bool // latest available_commands_update per sessionId; guarded by mu
}

// asess is an ACP session as the proxy knows it. It outlives the child it was opened in.
type asess struct {
	openMu                   sync.Mutex // serializes reopening this session, without blocking other sessions
	id                       string
	child                    *acpChild // the process it is open in
	slot                     string    // its MCP server name there; "" without tools
	bridge                   string    // unguessable; how /mcp finds this session
	tools                    []any
	toolsKey                 string
	model                    string        // last confirmed model, guarded by mu
	sys                      string        // hash of the latest system prompt agy received on this session; guarded by mu
	turn                     *run          // the turn in progress
	busy                     chan struct{} // closed when the outstanding session/prompt has returned
	compacting               bool          // background /compact prompt in progress; guarded by mu
	compactPending           bool          // next clean turn measures postCompact; guarded by mu
	compactOffered           bool          // agy offered /compact via available_commands_update; guarded by mu
	compactUnavailableLogged bool          // logged unavailability once for this session; guarded by mu
	postCompact              float64       // ctxUsed measured on first clean turn after compaction; guarded by mu
	users                    int           // requests holding the session
	lastUsed                 float64       // context size at the end of its previous response
}

func toolsKey(tools []any) string {
	if acpLean() {
		// Descriptions can carry the Code Mode catalog even when schemas are unchanged.
		return sha(stringify(tools))
	}
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = toStr(get(t, "name"))
	}
	return sha(strings.Join(names, "\x00"))
}

func randomID() string {
	return strings.ReplaceAll(uuid(), "-", "") + strings.ReplaceAll(uuid(), "-", "")[:16]
}

// ---- the child process ----

func acpSpawn() (*acpChild, error) {
	if err := os.MkdirAll(acpCwd, 0o700); err != nil {
		return nil, err
	}
	cmd := exec.Command("agy", "acp")
	cmd.Dir = acpCwd
	workspace := ""
	if acpLean() {
		var err error
		workspace, err = leanWorkspace()
		if err != nil {
			return nil, fmt.Errorf("prepare lean ACP agent: %w", err)
		}
		cmd.Dir = workspace
		cmd.Args = append(cmd.Args, "--agent", leanAgentName, "--include-default-customizations=false")
	}
	if agyTelemetryDisabled() {
		cmd.Args = append(cmd.Args, "--disable-telemetry")
	}
	for _, e := range os.Environ() { // the bearer token is for relays, which are given it explicitly
		if !strings.HasPrefix(e, "AGY_PROXY_TOKEN=") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	setChildProcAttr(cmd)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	errp, _ := cmd.StderrPipe()
	kill, err := startChild(cmd)
	if err != nil {
		if workspace != "" {
			os.RemoveAll(workspace)
		}
		return nil, errors.New(spawnErr(err))
	}
	c := &acpChild{cmd: cmd, pid: cmd.Process.Pid, kill: kill, in: in, pend: map[int]chan rpcRes{}, exited: make(chan struct{}), compactCmd: map[string]bool{}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		rd := bufio.NewReaderSize(out, 1<<20)
		for {
			line, err := rd.ReadBytes('\n')
			if len(line) > 0 {
				mu.Lock()
				c.onLine(line)
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		chunk := make([]byte, 32<<10)
		for {
			n, err := errp.Read(chunk)
			if n > 0 {
				mu.Lock()
				if len(c.stderr) < 4000 {
					c.stderr = append(c.stderr, chunk[:n]...)
				}
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		cmd.Wait()
		c.kill() // whatever of its group is left
		if workspace != "" {
			os.RemoveAll(workspace)
		}
		mu.Lock()
		c.dead = true
		why := fmt.Sprintf("agy acp exited: %s", jsSlice(jsTrim(utf8Lossy(c.stderr)), 300))
		for id, ch := range c.pend {
			ch <- rpcRes{err: why}
			delete(c.pend, id)
		}
		mu.Unlock()
		close(c.exited)
		logf("agy acp %d exited", c.pid)
	}()
	_, err = c.callT("initialize", obj{{"protocolVersion", 1},
		{"clientCapabilities", obj{{"fs", obj{{"readTextFile", false}, {"writeTextFile", false}}}, {"terminal", false}}}}, time.Minute)
	if err != nil {
		c.stop()
		return nil, fmt.Errorf("agy acp: %w", err)
	}
	logf("agy acp %d started", c.pid)
	return c, nil
}

// stop ends the process and everything in its group, and waits for it.
func (c *acpChild) stop() {
	c.in.Close()
	termChildGroup(c.pid)
	select {
	case <-c.exited:
	case <-time.After(3 * time.Second):
		c.kill()
		select {
		case <-c.exited:
		case <-time.After(3 * time.Second):
		}
	}
	c.kill()
}

// noteSlot remembers, the first time this process hands out a server name, whether agy's
// directory for it is new (mu held): only those are removed again at shutdown.
func noteSlot(name string) {
	if mcpSeen[name] {
		return
	}
	mcpSeen[name] = true
	if _, err := os.Stat(filepath.Join(agyMcpDir, name)); os.IsNotExist(err) {
		mcpMade[name] = true
	}
}

// acpShutdown stops the child; nothing of ours is left running, and the tool schema
// directories agy made for our server names are removed (never another server's).
func acpShutdown() {
	acpGate.Lock()
	defer acpGate.Unlock()
	mu.Lock()
	c := acpc
	acpc = nil
	made := mcpMade
	mcpMade, mcpSeen = map[string]bool{}, map[string]bool{}
	mu.Unlock()
	if c != nil {
		c.stop()
	}
	for name := range made {
		if slotNameRE.MatchString(name) {
			os.RemoveAll(filepath.Join(agyMcpDir, name))
		}
	}
}

var slotNameRE = regexp.MustCompile(`^ocb\d+$`)

func (c *acpChild) write(msg obj) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := io.WriteString(c.in, stringify(msg)+"\n")
	return err
}

// start sends a request; the answer arrives on the channel (an exit of the process
// answers every outstanding request with an error).
func (c *acpChild) start(method string, params any) (chan rpcRes, error) {
	ch := make(chan rpcRes, 1)
	mu.Lock()
	if c.dead {
		mu.Unlock()
		return nil, errors.New("agy acp is not running")
	}
	c.nextID++
	id := c.nextID
	c.pend[id] = ch
	mu.Unlock()
	if err := c.write(obj{{"jsonrpc", "2.0"}, {"id", id}, {"method", method}, {"params", params}}); err != nil {
		mu.Lock()
		delete(c.pend, id)
		mu.Unlock()
		return nil, err
	}
	return ch, nil
}

func (c *acpChild) notify(method string, params any) {
	c.write(obj{{"jsonrpc", "2.0"}, {"method", method}, {"params", params}})
}

// callT is start and wait, for the calls that are not a prompt.
func (c *acpChild) callT(method string, params any, d time.Duration) (any, error) {
	ch, err := c.start(method, params)
	if err != nil {
		return nil, err
	}
	select {
	case r := <-ch:
		if r.err != "" {
			return nil, errors.New(r.err)
		}
		return r.result, nil
	case <-time.After(d):
		return nil, fmt.Errorf("agy acp did not answer %s in %s", method, d)
	}
}

// onLine handles one line from agy (mu held).
func (c *acpChild) onLine(line []byte) {
	defer recoverLog()
	m, err := parseJSON(line)
	if err != nil || m == nil {
		return
	}
	method, _ := get(m, "method").(string)
	id := get(m, "id")
	switch {
	case method == "" && id != undefined: // an answer to one of our requests
		n := int(num0(id))
		ch := c.pend[n]
		if ch == nil {
			return
		}
		delete(c.pend, n)
		if e := get(m, "error"); truthy(e) {
			msg := toStr(get(e, "message"))
			if d := get(e, "data"); truthy(d) {
				msg += ": " + jsSlice(stringify(d), 300)
			}
			ch <- rpcRes{err: msg}
		} else {
			ch <- rpcRes{result: get(m, "result")}
		}
	case method == "session/update":
		c.onUpdate(get(m, "params"))
	case method == "session/request_permission" && id != undefined:
		reply := obj{{"jsonrpc", "2.0"}, {"id", id}, {"result", c.permission(get(m, "params"))}}
		go c.write(reply)
	case id != undefined:
		go c.write(obj{{"jsonrpc", "2.0"}, {"id", id}, {"error", obj{{"code", -32601}, {"message", "method not found"}}}})
	}
}

// ---- permission policy ----

// permission answers session/request_permission. Allowed: calls of the session's own MCP
// server, and (AGY_PROXY_ACP_BUILTINS=allow) built-in tools. Everything else is rejected:
// the global `opencode` server's tools and any other MCP server, always; built-ins unless
// allowed. Only agy's reads of this session's own tool schemas and saved tool output are
// let through, because the model needs them to use the bridged tools at all.
func (c *acpChild) permission(p any) any {
	sess := acpSess[toStr(get(p, "sessionId"))]
	tc := get(p, "toolCall")
	priming := sess != nil && sess.turn != nil && sess.turn.priming > 0
	allow := sess != nil && sess.child == c && !sess.compacting && ((!priming && acpAllowed(sess, tc)) || (priming && ownMCPCall(sess, tc)))
	if !allow && !priming && sess != nil && sess.turn != nil {
		sess.turn.declined = append(sess.turn.declined, toStr(get(tc, "name")))
		logf("acp %s declined %s", jsSlice(sess.id, 8), toStr(get(tc, "name")))
	}
	if sess != nil && sess.child == c && sess.turn != nil && !sess.turn.done {
		// Loading calls receive a local response and must not hold a later batch.
		if id, _ := get(tc, "toolCallId").(string); !allow {
			sess.turn.settle(id)
		} else if !priming && ownMCPCall(sess, tc) {
			sess.turn.announce(id)
		}
	}
	want := "reject_once"
	if allow {
		want = "allow_once"
	}
	if opts, _ := get(p, "options").([]any); opts != nil {
		for _, o := range opts {
			if get(o, "kind") == want {
				return obj{{"outcome", obj{{"outcome", "selected"}, {"optionId", get(o, "optionId")}}}}
			}
		}
	}
	return obj{{"outcome", obj{{"outcome", "cancelled"}}}}
}

// ownTool: the call is to this session's own MCP server, which agy names mcp_<server>_<tool>.
func ownTool(sess *asess, name string) bool {
	return sess.slot != "" && strings.HasPrefix(name, "mcp_"+sess.slot+"_")
}

func ownMCPCall(sess *asess, call any) bool {
	name := toStr(get(call, "name"))
	if ownTool(sess, name) {
		return true
	}
	if !acpLean() || name != "call_mcp_tool" || sess.slot == "" {
		return false
	}
	input := get(call, "rawInput")
	if get(input, "ServerName") != sess.slot {
		return false
	}
	tool, _ := get(input, "ToolName").(string)
	if tool == "" {
		return false
	}
	for _, offered := range sess.tools {
		if get(offered, "name") == tool {
			return true
		}
	}
	return tool == waitTool && canWait(sess.tools)
}

func acpAllowed(sess *asess, tc any) bool {
	name := toStr(get(tc, "name"))
	switch {
	case ownMCPCall(sess, tc):
		return true
	case strings.HasPrefix(name, "mcp_"), acpLean() && name == "call_mcp_tool":
		return false
	case acpBuiltins == "allow":
		return true
	}
	return ownRead(sess, tc)
}

// ownRead: a read of this session's tool schema directory or of its saved tool output.
func ownRead(sess *asess, tc any) bool {
	raw := pathOf(get(tc, "rawInput"))
	if get(tc, "kind") != "read" || raw == "" {
		return false
	}
	p := raw
	if strings.HasPrefix(raw, "file://") {
		var err error
		if p, err = fileURLToPath(raw); err != nil {
			return false
		}
	}
	p = filepath.Clean(p)
	if ownResultPath(p, sess.id) {
		return true
	}
	under := func(dir string) (string, bool) {
		rel, err := filepath.Rel(dir, p)
		return filepath.ToSlash(rel), err == nil && rel != "." && !strings.HasPrefix(rel, "..")
	}
	if sess.slot != "" {
		if _, ok := under(filepath.Join(agyMcpDir, sess.slot)); ok {
			return true
		}
	}
	rel, ok := under(brainDir)
	return ok && strings.HasPrefix(rel, sess.id+"/") && spillPath.MatchString(rel)
}

// ---- updates from agy during a turn (mu held) ----

func hasCompactCommand(u any) bool {
	cmds, _ := get(u, "availableCommands").([]any)
	for _, cmd := range cmds {
		if toStr(get(cmd, "name")) == "compact" {
			return true
		}
	}
	return false
}

func (c *acpChild) onUpdate(params any) {
	sid := toStr(get(params, "sessionId"))
	u := get(params, "update")
	sess := acpSess[sid]
	if get(u, "sessionUpdate") == "available_commands_update" {
		offered := hasCompactCommand(u)
		if c.compactCmd == nil {
			c.compactCmd = map[string]bool{}
		}
		c.compactCmd[sid] = offered
		if sess != nil && sess.child == c {
			sess.compactOffered = offered
		}
		return
	}
	if sess == nil || sess.child != c {
		return
	}
	if sess.turn == nil || sess.turn.done {
		return
	}
	r := sess.turn
	r.alive()
	text := func() string { s, _ := get(get(u, "content"), "text").(string); return s }
	if r.priming > 0 { // a turn that only loads context: its text is kept just to spot an API error
		switch get(u, "sessionUpdate") {
		case "agent_message_chunk":
			r.held += text()
			if n, last, ok := apiErrors(r.held); ok && n >= acpErrAttempts {
				msg := apiErrText(last, n)
				logf("acp %s %s, giving up after %d attempts: turn cancelled", jsSlice(r.asess.id, 8), msg, n)
				r.cancelPrompt()
				r.acpFinish(msg+fmt.Sprintf("; cancelled after %d attempts", n), nil)
			}
		case "usage_update":
			r.ctxUsed, r.ctxSize = num0(get(u, "used")), num0(get(u, "size"))
		}
		return
	}
	switch get(u, "sessionUpdate") {
	case "agent_message_chunk":
		r.acpText(text())
	case "agent_thought_chunk":
		if t := text(); t != "" {
			r.outBytes += len(t)
			r.emitThink(t)
		}
	case "usage_update":
		r.ctxUsed, r.ctxSize = num0(get(u, "used")), num0(get(u, "size"))
	case "tool_call", "tool_call_update":
		r.noteCall(sess, u)
		r.toolUpdate(sess, u)
	}
}

// noteCall keeps track of the calls of the session's own tools that agy has announced and
// not ended (mu held): the open batch waits for those (see callBatchMax in run.go).
func (r *run) noteCall(sess *asess, u any) {
	id, _ := get(u, "toolCallId").(string)
	switch {
	case get(u, "status") == "completed" || get(u, "status") == "failed":
		r.settle(id)
	case ownMCPCall(sess, u):
		r.announce(id)
	}
}

// ---- agy's API errors arrive as message text ----

// acpErrAttempts is how many `⚠ API error (attempt N)` lines a turn may show before the
// proxy cancels it. agy retries a 429 six times over about two and a half minutes; two
// transient failures are tolerated, the third ends the turn.
const acpErrAttempts = 3

var apiErrRE = regexp.MustCompile(`^\s*⚠ (?:API error \(attempt (\d+)\): )?([A-Z][A-Z_]+) \(code (\d+)\)(?:: (.*))?$`)

// apiErrors reads held text as agy's error lines: how many there are, the last one's parts,
// and whether the text is nothing but such lines (the last line may still be being written).
func apiErrors(held string) (n int, last []string, ok bool) {
	lines := strings.Split(held, "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if m := apiErrRE.FindStringSubmatch(l); m != nil {
			n, last = n+1, m
			continue
		}
		p := strings.TrimLeft(l, " \t\r")
		if i == len(lines)-1 && (strings.HasPrefix("⚠ API error (attempt", p) || strings.HasPrefix(p, "⚠ ") && len(p) < 300) {
			continue
		}
		return n, last, false
	}
	return n, last, true
}

func apiErrText(last []string, n int) string {
	s := fmt.Sprintf("API error %s %s: %s", last[3], last[2], strings.TrimSpace(last[4]))
	if last[1] != "" {
		s += fmt.Sprintf(" (attempt %s)", last[1])
	}
	return s
}

func (r *run) acpEmit(t string) {
	if t != "" {
		r.sawText = true
		r.outBytes += len(t)
		r.emitText(t)
	}
}

// acpText takes message text (mu held). Until the text is known to be something else, it
// is held back, so a turn that is only agy retrying a failed API call shows the client
// nothing, and is cancelled after acpErrAttempts of them.
func (r *run) acpText(t string) {
	if r.textOpen {
		r.acpEmit(t)
		return
	}
	r.held += t
	n, last, ok := apiErrors(r.held)
	switch {
	case !ok:
		r.acpRelease()
	case n >= acpErrAttempts:
		msg := apiErrText(last, n)
		logf("acp %s %s, giving up after %d attempts: turn cancelled", jsSlice(r.asess.id, 8), msg, n)
		r.cancelPrompt()
		r.acpFinish(msg+fmt.Sprintf("; cancelled after %d attempts", n), nil)
	}
}

// acpRelease lets the held text through, minus error lines it starts with (agy retried
// and then answered).
func (r *run) acpRelease() {
	held, rest, dropped := r.held, r.held, 0
	r.held, r.textOpen = "", true
	for {
		t := strings.TrimLeft(rest, " \t\r\n")
		i := strings.Index(t, "\n")
		if i < 0 || !apiErrRE.MatchString(t[:i]) {
			break
		}
		rest, dropped = t[i+1:], dropped+1
	}
	if dropped == 0 {
		rest = held
	} else {
		logf("acp %s: %d API error attempt(s), then an answer", jsSlice(r.asess.id, 8), dropped)
	}
	r.acpEmit(rest)
}

// acpSettle is called when the prompt has returned: text still held is either an error
// (returned as its message) or text to release.
func (r *run) acpSettle() string {
	if r.textOpen || strings.TrimSpace(r.held) == "" {
		r.held = ""
		return ""
	}
	if n, last, ok := apiErrors(r.held); ok && n > 0 {
		msg := apiErrText(last, n)
		logf("acp %s %s", jsSlice(r.asess.id, 8), msg)
		return msg
	}
	r.acpRelease()
	return ""
}

// toolUpdate shows agy's own tool activity as reasoning text when built-ins are allowed.
// The session's bridged tools are not shown (OpenCode renders them as the real tool calls
// they become); declined calls are only logged.
func (r *run) toolUpdate(sess *asess, u any) {
	name, id := toStr(get(u, "name")), toStr(get(u, "toolCallId"))
	if acpBuiltins != "allow" || strings.HasPrefix(name, "mcp_") {
		return
	}
	if r.shown == nil {
		r.shown = map[string]bool{}
	}
	if !r.shown[id] {
		r.shown[id] = true
		in := get(u, "rawInput")
		if !truthy(in) {
			in = obj{}
		}
		r.emitThink("\n▸ " + name + " " + jsSlice(stringify(in), 400) + "\n")
	}
	if out, _ := get(get(u, "rawOutput"), "output").(string); get(u, "status") == "completed" && !r.shown[id+"/out"] && jsTrim(out) != "" {
		r.shown[id+"/out"] = true
		r.emitThink(jsSlice(jsTrim(stampsRE.ReplaceAllString(out, "$1")), 600) + "\n")
	}
}

// ---- usage ----

// acpUsage estimates the context occupancy of the response that is ending; actual consumption
// reported by agy is logged separately as `agy usage`. It reports context occupancy, not
// turn totals: `used` is the latest usage_update, the tokens in the context now, also for a
// response that ends in tool_calls (session/prompt has not returned then). It is split so
// that prompt_tokens + completion_tokens == used:
//
//	completion = what this response generated, estimated at 4 bytes a token (message
//	             and reasoning text; call arguments are not counted), at most used
//	cached     = the part of the rest that was already in the context at the end of the
//	             session's previous response (agy has processed it before)
//	prompt     = used - completion (cached included)
//
// Called once per response end; it also starts the next response's count.
func (r *run) acpUsage() any {
	used := r.ctxUsed
	out := int(math.Min(used, math.Ceil(float64(r.outBytes)/4)))
	r.outBytes = 0
	if used <= 0 {
		return nil
	}
	prev := 0.0
	if r.asess != nil {
		prev, r.asess.lastUsed = r.asess.lastUsed, used
	}
	cached := math.Min(used-float64(out), prev)
	return obj{{"input_tokens", used - float64(out) - cached}, {"output_tokens", float64(out)}, {"cache_read_tokens", cached}}
}

// ---- running a turn ----

// releaseParked answers every tool call of the turn that is waiting for OpenCode, so the
// relays return and agy is not left hanging on them.
func (r *run) releaseParked() {
	for _, p := range r.awaiting {
		delete(runsByCall, p.id)
		select {
		case p.reply <- obj{{"jsonrpc", "2.0"}, {"id", p.rpcID}, {"result", obj{{"isError", true},
			{"content", []any{obj{{"type", "text"}, {"text", "cancelled: the turn was stopped"}}}}}}}:
		default:
		}
	}
	r.awaiting = nil
}

// cancelPrompt asks agy to stop the turn (mu held). A prompt that was not written yet is
// cancelled by the turn itself once it has been.
func (r *run) cancelPrompt() {
	if r.asess != nil && r.promptSent && r.asess.child != nil {
		c, id := r.asess.child, r.asess.id
		go c.notify("session/cancel", obj{{"sessionId", id}})
	}
}

func removeACPKeyRun(key string, r *run) {
	list := acpKeyRuns[key]
	for i, x := range list {
		if x == r {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(acpKeyRuns, key)
	} else {
		acpKeyRuns[key] = list
	}
}

func pendingNormalRun(key string, self *run, sess *asess) *run {
	for _, r := range acpKeyRuns[key] {
		if r != self && !r.done && !r.opts.summaryRequest && r != sess.turn && (r.opts.convID == sess.id || r.asess == sess) {
			return r
		}
	}
	return nil
}

func startACPTurn(o startOpts) *run { // mu held
	r := &run{opts: o, started: time.Now(), tools: o.tools, sink: o.sink, convID: o.convID, msgs: o.msgs, snap: map[string]*string{}, acp: true, doneCh: make(chan struct{})}
	r.usageFn = r.acpUsage
	r.touch()
	o.sink.run = r
	if o.key != "" {
		acpKeyRuns[o.key] = append(acpKeyRuns[o.key], r)
	}
	go r.acpTurn()
	return r
}

func (r *run) acpFail(err string) {
	mu.Lock()
	defer mu.Unlock()
	r.acpFinish(err, nil)
}

func (r *run) acpTurn() {
	defer func() {
		if e := recover(); e != nil {
			fmt.Fprintln(os.Stderr, "uncaught", e)
			r.acpFail(fmt.Sprint(e))
		}
	}()
	o := &r.opts
	mu.Lock()
	opening := acpSess[o.convID]
	mu.Unlock()
	if opening != nil {
		opening.openMu.Lock()
	}
	locked := opening != nil
	defer func() {
		if locked {
			opening.openMu.Unlock()
		}
	}()
	mu.Lock()
	if r.done {
		mu.Unlock()
		return
	}
	if o.convID != "" && (opening == nil || acpSess[o.convID] != opening) {
		o.convID, o.prompt, r.convID = "", o.fullPrompt, ""
	}
	mu.Unlock()
	if opening != nil {
		for {
			mu.Lock()
			if r.done {
				mu.Unlock()
				return
			}
			b, compacting := opening.busy, opening.compacting
			if b == nil || (!o.refreshTools && !compacting) {
				mu.Unlock()
				break
			}
			if !r.awaitBusy(opening, b, compacting, false) {
				return
			}
		}
	}
	c, slot, err := acpLease(o.convID, len(o.tools) > 0, o.refreshTools)
	if err != nil {
		r.acpFail(err.Error())
		return
	}
	defer func() {
		if c != nil {
			mu.Lock()
			c.leases--
			mu.Unlock()
		}
	}()
	sess, err := acpOpen(r, c, slot)
	if errors.Is(err, errToolsRefresh) {
		mu.Lock()
		c.leases--
		mu.Unlock()
		c = nil
		c, slot, err = acpLease("", len(o.tools) > 0, true)
		if err == nil {
			o.refreshTools = false
			sess, err = acpOpen(r, c, slot)
		}
	}
	if locked && (!acpLean() || !o.refreshTools) {
		opening.openMu.Unlock()
		locked = false
	}
	if sess != nil {
		defer func() { mu.Lock(); sess.users--; acpSweep(); mu.Unlock() }()
	}
	if err != nil {
		r.acpFail(err.Error())
		return
	}

	// one prompt at a time per session: a turn that was stopped may still be returning
	var busy chan struct{}
	sysEnd := 0
	for busy == nil {
		mu.Lock()
		switch {
		case r.done:
			mu.Unlock()
			return
		case o.summaryRequest && o.key != "" && pendingNormalRun(o.key, r, sess) != nil:
			if !r.awaitRun(pendingNormalRun(o.key, r, sess)) {
				return
			}
		case sess.busy == nil:
			busy = make(chan struct{})
			sess.busy, sess.turn, sess.tools, r.asess = busy, r, o.tools, sess
			if o.convID != "" {
				sysUpdate := resumeSysUpdate(o.convID, o.prevSys, o.sys, o.sysBody)
				sysEnd = len(sysUpdate)
				o.prompt = sysUpdate + o.deltaPrompt
			} else if o.sysBody != "" {
				if idx := strings.Index(o.prompt, o.sysBody); idx >= 0 {
					sysEnd = idx + len(o.sysBody)
				} else {
					sysEnd = len(o.prompt)
				}
			}
			r.touch()
			mu.Unlock()
		default:
			if !r.awaitBusy(sess, sess.busy, sess.compacting, true) {
				return
			}
		}
	}
	if locked {
		opening.openMu.Unlock()
		locked = false
	}
	busyTransferred := false
	defer func() {
		if busyTransferred {
			return
		}
		mu.Lock()
		close(busy)
		sess.busy = nil
		if sess.turn == r {
			sess.turn = nil
		}
		mu.Unlock()
	}()

	parts := splitPrompt(o.prompt, promptMax)
	partEnds := make([]int, len(parts))
	rem := o.prompt
	for i, p := range parts {
		rem = strings.TrimLeft(rem[len(p):], "\n")
		partEnds[i] = len(o.prompt) - len(rem)
	}
	sysRecorded := false

	// send runs one prompt to its end; false when the turn ended meanwhile.
	send := func(text string, coveredEnd int) (rpcRes, bool) {
		mu.Lock()
		if r.done {
			mu.Unlock()
			return rpcRes{}, false
		}
		r.promptSent = false
		mu.Unlock()
		ch, err := c.start("session/prompt", obj{{"sessionId", sess.id}, {"prompt", acpBlocks(text, o.imgs)}})
		mu.Lock()
		r.promptSent = true
		if err == nil && !o.summaryRequest && !sysRecorded && coveredEnd >= sysEnd {
			sysRecorded = true
			sess.sys = o.sys
			rememberSys(o.sys, o.sysBody)
		}
		stopped := r.done
		mu.Unlock()
		if err != nil {
			r.acpFail(err.Error())
			return rpcRes{}, false
		}
		if stopped { // stopped while the prompt was being written
			c.notify("session/cancel", obj{{"sessionId", sess.id}})
		}
		res := <-ch
		mu.Lock()
		if u := get(res.result, "usage"); !nullish(u) && !r.done {
			r.agyPrompts++
			r.agyInput += num0(get(u, "inputTokens"))
			r.agyCached += num0(get(u, "cachedReadTokens"))
			r.agyOutput += num0(get(u, "outputTokens"))
			r.agyThought += num0(get(u, "thoughtTokens"))
		}
		mu.Unlock()
		return res, true
	}

	// a prompt longer than agy keeps goes in several turns; all but the last only load context
	turns := promptTurns(o.prompt)
	if n := len(turns); n > 1 {
		logf("acp %s: prompt of %d KB goes in %d turns", jsSlice(sess.id, 8), len(o.prompt)/1000, n)
		mu.Lock()
		r.priming = n - 1
		mu.Unlock()
		for i, t := range turns[:n-1] {
			res, ok := send(t, partEnds[i])
			if !ok {
				return
			}
			mu.Lock()
			if r.done {
				mu.Unlock()
				return
			}
			held, msg, stop := r.held, res.err, toStr(get(res.result, "stopReason"))
			r.held = ""
			if k, last, ok := apiErrors(held); msg == "" && ok && k > 0 {
				msg = apiErrText(last, k)
			}
			if msg == "" && stop != "end_turn" && stop != "max_tokens" {
				msg = "agy stopped the turn: " + stop
			}
			if msg != "" {
				logf("acp %s: loading the context failed: %s", jsSlice(sess.id, 8), jsSlice(msg, 160))
				r.acpFinish(msg, nil)
				mu.Unlock()
				return
			}
			r.priming--
			mu.Unlock()
		}
	}

	text := turns[len(turns)-1]
	lastEnd := partEnds[len(partEnds)-1]
	for round := 0; ; round++ {
		res, ok := send(text, lastEnd)
		if !ok {
			return
		}
		mu.Lock()
		stop := toStr(get(res.result, "stopReason"))
		if !r.done {
			if msg := r.acpSettle(); msg != "" && res.err == "" {
				r.acpFinish(msg, res.result)
				mu.Unlock()
				return
			}
		}
		if res.err == "" && !r.done && round == 0 && stop == "end_turn" && !r.sawText && len(r.declined) > 0 {
			// The model stopped after a declined call without saying anything (it reads
			// "User declined" as the user's answer); tell it once why, in the session.
			text = "System: these calls were declined automatically by the bridge: " + strings.Join(r.declined, ", ") +
				". This was not the user's decision. Use a suitable advertised tool if available, or reply in text."
			if r.opts.noTools {
				text = "System: your call to " + strings.Join(r.declined, ", ") + " was declined automatically. " + noToolsNote
			}
			logf("acp %s: corrective prompt after declined %s", jsSlice(sess.id, 8), strings.Join(r.declined, ", "))
			mu.Unlock()
			continue
		}
		switch {
		case res.err != "":
			r.acpFinish(res.err, nil)
		case stop == "end_turn" || stop == "max_tokens":
			wasDone := r.done
			r.acpFinish("", res.result)
			if !wasDone {
				if sess.compactPending && r.ctxUsed > 0 {
					sess.postCompact = r.ctxUsed
					sess.compactPending = false
					logf("acp %s after compaction ctx=%s", jsSlice(sess.id, 8), jsNum(r.ctxUsed))
				}
				if !o.noTools && !o.summaryRequest && sess.child == c && !c.dead && strings.HasPrefix(sess.model, "gemini-4-") {
					if threshold := acpCompactAt(); shouldCompact(sess, r.ctxUsed, threshold) {
						if sess.compactOffered {
							busyTransferred = true
							sess.turn = nil
							sess.compacting = true
							sess.users++
							c.leases++
							go acpCompact(c, sess, busy, r.ctxUsed, threshold)
						} else if !sess.compactUnavailableLogged {
							sess.compactUnavailableLogged = true
							logf("acp %s compaction unavailable: agy does not offer /compact for this agent", jsSlice(sess.id, 8))
						}
					}
				}
			}
		default:
			r.acpFinish("agy stopped the turn: "+stop, res.result)
		}
		mu.Unlock()
		return
	}
}

// awaitBusy waits for sess.busy to clear (killing an earlier turn unless compacting or a summary request).
// Caller must hold mu; awaitBusy always unlocks mu before waiting.
func (r *run) awaitBusy(sess *asess, b chan struct{}, compacting, logStop bool) bool {
	if r.done {
		mu.Unlock()
		return false
	}
	if !compacting && !r.opts.summaryRequest {
		// an earlier turn still holds the session (parked on tool results OpenCode never
		// sent, or returning after a cancel): stop it, like an abandoned print-mode run
		if t := sess.turn; t != nil && t != r && !t.done {
			if logStop {
				logf("stopping the turn still running on acp %s", jsSlice(sess.id, 8))
			}
			t.kill("replaced by a newer request")
		}
	}
	wait := acpBusyTimeout
	if compacting || r.opts.summaryRequest || sess.turn == nil || sess.turn.done {
		wait = acpCompactTimeout
	}
	doneCh := r.doneCh
	mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-b:
		return true
	case <-doneCh:
		return false
	case <-timer.C:
		r.acpFail("the session is still busy with an earlier turn")
		return false
	}
}

// awaitRun waits for an earlier pending run to finish (mu held; always unlocks mu before waiting).
func (r *run) awaitRun(other *run) bool {
	otherDone, selfDone := other.doneCh, r.doneCh
	mu.Unlock()
	if otherDone == nil {
		return true
	}
	timer := time.NewTimer(acpCompactTimeout)
	defer timer.Stop()
	select {
	case <-otherDone:
		return true
	case <-selfDone:
		return false
	case <-timer.C:
		r.acpFail("the session is still busy with an earlier turn")
		return false
	}
}

func shouldCompact(sess *asess, ctxUsed float64, threshold int) bool {
	if threshold <= 0 || ctxUsed < float64(threshold) {
		return false
	}
	return sess.postCompact <= 0 || ctxUsed >= sess.postCompact+float64(threshold)/2
}

// acpCompact sends /compact between turns in the background while keeping sess.busy held.
func acpCompact(c *acpChild, sess *asess, busy chan struct{}, ctxUsed float64, threshold int) {
	defer func() {
		if e := recover(); e != nil {
			fmt.Fprintln(os.Stderr, "uncaught", e)
		}
		mu.Lock()
		sess.compacting = false
		if sess.busy == busy {
			sess.busy = nil
		}
		close(busy)
		sess.users--
		c.leases--
		acpSweep()
		mu.Unlock()
	}()
	id8 := jsSlice(sess.id, 8)
	logf("acp %s compacting ctx=%s threshold=%d", id8, jsNum(ctxUsed), threshold)
	started := time.Now()
	ch, err := c.start("session/prompt", obj{{"sessionId", sess.id}, {"prompt", acpBlocks("/compact", nil)}})
	if err != nil {
		logf("acp %s compaction failed: %s", id8, jsSlice(err.Error(), 120))
		return
	}
	timer := time.NewTimer(acpCompactTimeout)
	defer timer.Stop()
	var res rpcRes
	select {
	case res = <-ch:
	case <-timer.C:
		c.notify("session/cancel", obj{{"sessionId", sess.id}})
		logf("acp %s compaction failed: timed out after %s", id8, acpCompactTimeout)
		return
	}
	if res.err != "" {
		logf("acp %s compaction failed: %s", id8, jsSlice(res.err, 120))
		return
	}
	stop := toStr(get(res.result, "stopReason"))
	if stop != "end_turn" && stop != "max_tokens" {
		logf("acp %s compaction failed: stopReason=%s", id8, stop)
		return
	}
	// The usage_update sent during /compact counts the compaction call itself, so the
	// size left afterwards is unknown until the next response.
	mu.Lock()
	sess.lastUsed = 0
	sess.compactPending = true
	mu.Unlock()
	u := get(res.result, "usage")
	n := func(k string) string { return jsNum(num0(get(u, k))) }
	logf("acp %s compacted in=%s cached=%s out=%s ms=%d",
		id8, n("inputTokens"), n("cachedReadTokens"), n("outputTokens"), time.Since(started).Milliseconds())
}

// acpFinish ends the turn (mu held). A turn that was already stopped has told its client.
func (r *run) acpFinish(err string, res any) {
	if r.done {
		return
	}
	r.markDone()
	r.clearTimer()
	r.clearBatch()
	r.releaseParked()
	o := r.opts
	if err == "" && o.key != "" && r.asess != nil {
		if o.summaryRequest {
			logf("summary request answered on conv %s, not committed", jsSlice(r.asess.id, 8))
		} else {
			commitConv(o.key, r.asess.id, o.model, r.msgs, o.sys)
			rememberSys(o.sys, o.sysBody)
		}
	}
	usage := r.usageNow()
	r.logAgyUsage()
	if r.asess != nil { // numbers, 0 where agy reported none
		u := get(res, "usage")
		n := func(k string) string { return jsNum(num0(get(u, k))) }
		logf("usage %s in=%s out=%s cached=%s total=%s ctx=%s/%s", o.model,
			n("inputTokens"), n("outputTokens"), n("cachedReadTokens"), n("totalTokens"), jsNum(r.ctxUsed), jsNum(r.ctxSize))
	}
	s := r.sink
	r.sink = nil
	if s != nil {
		reason := "stop"
		if err == "" && get(res, "stopReason") == "max_tokens" {
			reason = "length"
		}
		s.endReason(err, usage, reason)
	}
	acpSweep()
}

// logAgyUsage reports completed prompt results; mu must be held.
func (r *run) logAgyUsage() {
	if r.agyPrompts > 0 {
		logf("agy usage %s prompts=%d in=%s cached=%s out=%s thought=%s", r.opts.model, r.agyPrompts,
			jsNum(r.agyInput), jsNum(r.agyCached), jsNum(r.agyOutput), jsNum(r.agyThought))
	}
}

// acpSweep forgets sessions no conversation refers to any more (mu held): they can
// never be matched again.
func acpSweep() {
	ref := map[string]bool{}
	for _, l := range sessions {
		for _, cv := range l {
			ref[cv.id] = true
		}
	}
	for id, s := range acpSess {
		if ref[id] || s.users > 0 {
			continue
		}
		delete(acpSess, id)
		delete(bridges, s.bridge)
		if c := s.child; c != nil && !c.dead {
			go c.callT("session/close", obj{{"sessionId", id}}, 10*time.Second)
		}
	}
}

// ---- getting a child and a session ----

// acpLease returns the live child, starting or replacing it when needed, counted as in
// use. When the request needs a new server name it also hands one out; a session that is
// open in the child already needs none.
func acpLease(reuse string, needSlot, forceSlot bool) (*acpChild, string, error) {
	for {
		mu.Lock()
		c := acpc
		if c != nil && c.dead {
			c = nil
		}
		if c != nil {
			if s := acpSess[reuse]; !forceSlot && (reuse != "" && s != nil && s.child == c || !needSlot) {
				c.leases++
				mu.Unlock()
				return c, "", nil
			}
			if c.slots < acpSlots {
				slot := fmt.Sprintf("ocb%d", c.slots)
				noteSlot(slot)
				c.slots++
				c.leases++
				mu.Unlock()
				return c, slot, nil
			}
			if c.leases > 0 { // names used up: replace the child once nobody is using it
				mu.Unlock()
				time.Sleep(50 * time.Millisecond)
				continue
			}
		}
		mu.Unlock()
		if err := acpRefresh(c); err != nil {
			return nil, "", err
		}
	}
}

// acpRefresh replaces `old` (nil or dead or used up) by a new child, once.
func acpRefresh(old *acpChild) error {
	acpGate.Lock()
	defer acpGate.Unlock()
	mu.Lock()
	cur := acpc
	if cur != nil && !cur.dead && (cur != old || cur.leases > 0) { // replaced already, or in use
		mu.Unlock()
		return nil
	}
	acpc = nil
	mu.Unlock()
	if cur != nil && !cur.dead {
		logf("agy acp %d replaced", cur.pid)
		cur.stop() // its MCP servers are gone before the next child reuses their names
	}
	nc, err := acpSpawn()
	if err != nil {
		return err
	}
	mu.Lock()
	acpc = nc
	mu.Unlock()
	return nil
}

func exePath() string {
	exe, _ := os.Executable()
	return strings.TrimSuffix(exe, " (deleted)")
}

// servers is the session's MCP server entry: this binary as a relay to the proxy.
func (s *asess) servers() []any {
	if s.slot == "" {
		return []any{}
	}
	env := func(k, v string) any { return obj{{"name", k}, {"value", v}} }
	return []any{obj{{"name", s.slot}, {"command", exePath()}, {"args", []any{"mcp-stdio"}},
		{"env", []any{env("AGY_BRIDGE_URL", bridgeURL), env("AGY_BRIDGE_ID", s.bridge), env("AGY_BRIDGE_TOKEN", proxyToken)}}}}
}

func acpSystemAppend(params obj, text string) obj {
	if text == "" {
		return params
	}
	return append(append(obj{}, params...), kv{"_meta", obj{{"antigravity", obj{{"systemPrompt", obj{{"append", text}}}}}}})
}

var errToolsRefresh = errors.New("tools refresh failed")

// acpOpen returns the session this turn runs on, open in c: the one the matched
// conversation holds (reopened with session/resume, then session/load, when its process
// is gone), else a new one primed with the full history.
func acpOpen(r *run, c *acpChild, slot string) (*asess, error) {
	o := &r.opts
	systemPrompt := o.sysText
	if acpLean() && slot != "" {
		systemPrompt += "\nUse only the MCP server named " + stringify(slot) + " for this session."
	}
	mu.Lock()
	if r.done {
		mu.Unlock()
		return nil, errors.New("replaced by a newer request")
	}
	sess := acpSess[o.convID]
	if o.convID != "" && sess != nil && sess.child == c && !o.refreshTools {
		sess.users++
		current := sess.model
		mu.Unlock()
		if current == o.model {
			return sess, nil
		}
		err := acpModel(c, sess, nil, o.model)
		mu.Lock()
		if err == nil {
			sess.model = o.model
			scheduleSessionSave()
			mu.Unlock()
			return sess, nil
		}
		sess.users--
		if r.done {
			acpSweep()
			mu.Unlock()
			return nil, err
		}
		sess.model = ""
		logf("new session for %s: reason=model_switch_failed", jsSlice(o.key, 8))
		o.convID, o.prompt = "", o.fullPrompt
		r.convID = ""
		mu.Unlock()
		sess = nil
		mu.Lock()
	}
	if sess != nil { // known, but its process is gone: the same session under a new bridge
		delete(bridges, sess.bridge)
		sess.slot, sess.bridge, sess.child = slot, randomID(), nil
		sess.users++
		bridges[sess.bridge] = sess
		sess.tools = o.tools
		mu.Unlock()
		params := obj{{"sessionId", sess.id}, {"cwd", acpCwd}, {"mcpServers", sess.servers()}}
		if acpLean() {
			params = acpSystemAppend(params, systemPrompt)
		}
		var res any
		var err error
		for _, m := range []string{"session/resume", "session/load"} {
			if res, err = c.callT(m, params, time.Minute); err == nil {
				logf("acp %s reopened with %s", jsSlice(sess.id, 8), m)
				break
			}
			logf("acp %s: %s failed: %s", jsSlice(sess.id, 8), m, jsSlice(err.Error(), 120))
		}
		if err == nil {
			if err = acpModel(c, sess, res, o.model); err != nil && !o.refreshTools {
				mu.Lock()
				if r.done {
					mu.Unlock()
					return sess, err
				}
				delete(acpSess, sess.id)
				delete(bridges, sess.bridge)
				dropConv(o.key, sess.id)
				mu.Unlock()
				go c.callT("session/close", obj{{"sessionId", sess.id}}, 10*time.Second)
				return sess, err
			}
			if err == nil {
				mu.Lock()
				sess.child, sess.model, sess.toolsKey = c, o.model, toolsKey(o.tools)
				sess.postCompact, sess.compactPending = 0, false
				sess.compactOffered = c.compactCmd[sess.id]
				scheduleSessionSave()
				mu.Unlock()
				return sess, nil
			}
		}
		// cannot be reopened: forget it and start over with the whole history
		mu.Lock()
		sess.users--
		if r.done {
			acpSweep()
			mu.Unlock()
			return nil, err
		}
		delete(acpSess, sess.id)
		delete(bridges, sess.bridge)
		dropConv(o.key, sess.id)
		reason := "session_reopen_failed"
		if o.refreshTools {
			reason = "tools_refresh_failed"
		}
		logf("new session for %s: reason=%s", jsSlice(o.key, 8), reason)
		o.convID, o.prompt = "", o.fullPrompt
		r.convID = ""
		mu.Unlock()
		if o.refreshTools {
			return nil, errToolsRefresh
		}
	} else {
		mu.Unlock()
	}

	mu.Lock()
	if r.done {
		mu.Unlock()
		return nil, errors.New("replaced by a newer request")
	}
	sess = &asess{child: nil, slot: slot, bridge: randomID(), tools: o.tools, toolsKey: toolsKey(o.tools), users: 1}
	bridges[sess.bridge] = sess
	mu.Unlock()
	params := obj{{"cwd", acpCwd}, {"mcpServers", sess.servers()}}
	res, err := c.callT("session/new", acpSystemAppend(params, systemPrompt), time.Minute)
	if err != nil && systemPrompt != "" {
		// the policy text did not go in through append: say it in the prompt instead
		logf("acp session/new with systemPrompt.append failed (%s); sending it in the prompt", jsSlice(err.Error(), 120))
		if res, err = c.callT("session/new", params, time.Minute); err == nil {
			o.fullPrompt = "System: " + systemPrompt + "\n\n" + o.fullPrompt
			o.prompt = o.fullPrompt
		}
	}
	if err != nil {
		mu.Lock()
		delete(bridges, sess.bridge)
		mu.Unlock()
		return nil, err
	}
	mu.Lock()
	sess.id, sess.child = toStr(get(res, "sessionId")), c
	sess.compactOffered = c.compactCmd[sess.id]
	acpSess[sess.id] = sess
	mu.Unlock()
	logf("acp %s new session slot=%s model=%s", jsSlice(sess.id, 8), slot, o.model)
	err = acpModel(c, sess, res, o.model)
	if err == nil {
		mu.Lock()
		sess.model = o.model
		mu.Unlock()
	}
	return sess, err
}

// acpModel selects the model unless the session already has it.
func acpModel(c *acpChild, sess *asess, opened any, model string) error {
	if toStr(get(get(opened, "models"), "currentModelId")) == model {
		return nil
	}
	_, err := c.callT("session/set_model", obj{{"sessionId", sess.id}, {"modelId", model}}, time.Minute)
	return err
}

// acpDispatch starts the turn for a new request (mu held), the ACP counterpart of the end
// of dispatchChat. The system prompt goes to agy once, in the session's first prompt.
func acpDispatch(messages []any, tools []any, model, key string, s *sink, noTools, summaryRequest bool) {
	if !summaryRequest && key != "" {
		for _, prev := range append([]*run(nil), acpKeyRuns[key]...) {
			if !prev.opts.summaryRequest {
				prev.kill("replaced by a newer request")
			}
		}
	}
	messages = trimSystem(messages) // before sysText: matching and change detection see the trimmed text
	msgs := plain(messages)
	var imgs []acpImage
	acpImages = &imgs
	defer func() { acpImages = nil }()
	sysNow := sysText(messages)
	sys := sha(sysNow)
	// Send client instructions in the prompt; reserve append for the bridge policy.
	var found *conv
	refreshTools := false
	var delta []any
	var hs []string
	var tk string
	if key != "" {
		tk = toolsKey(tools)
	}
	ok := func(c *conv) bool { a := acpSess[c.id]; return a != nil && a.toolsKey == tk }
	rejected := func(c *conv) string {
		if acpSess[c.id] == nil {
			return "session_lost"
		}
		if !ok(c) {
			return "tools_changed"
		}
		return ""
	}
	if key != "" {
		hs = make([]string, len(msgs))
		for i, m := range msgs {
			hs[i] = hashMsg(m)
		}
		found, delta = findConvHashed(key, model, msgs, hs, ok)
		if found == nil && strings.HasPrefix(model, "gemini-4-") {
			found, delta = findConvAccepted(key, msgs, hs, func(c *conv) bool {
				return c.model != model && strings.HasPrefix(c.model, "gemini-4-") && ok(c)
			})
		}
		if found == nil && acpLean() {
			found, delta = findConvAccepted(key, msgs, hs, func(c *conv) bool {
				a := acpSess[c.id]
				return a != nil && a.toolsKey != tk && (c.model == model || strings.HasPrefix(c.model, "gemini-4-") && strings.HasPrefix(model, "gemini-4-"))
			})
			refreshTools = found != nil
		}
	}
	if found == nil {
		reason, stored, prefix := noResumeReason(key, model, msgs, hs, sessions[key], rejected)
		logf("new session for %s: reason=%s stored=%d prefix_matched=%d", jsSlice(key, 8), reason, stored, prefix)
	}
	fullMessages := acpHistoryImages(messages, len(msgs)-len(delta))
	full := buildPrompt(fullMessages, false, false)
	o := startOpts{refreshTools: refreshTools, model: model, tools: tools, sink: s, key: key, msgs: msgs, sys: sys, sysBody: sysNow, fullPrompt: full, prompt: full, sysText: acpIntro(len(tools) > 0), summaryRequest: summaryRequest}
	if acpLean() && len(tools) > 0 {
		o.sysText += "\n\n" + leanToolGuide(tools)
	}
	if found != nil {
		if refreshTools && found.model != model {
			logf("resume %s conv=%s send=%d/%d tools refreshed model %s -> %s", key, jsSlice(found.id, 8), len(delta), len(msgs), found.model, model)
		} else if refreshTools {
			logf("resume %s conv=%s send=%d/%d tools refreshed", key, jsSlice(found.id, 8), len(delta), len(msgs))
		} else if found.model != model {
			logf("resume %s conv=%s send=%d/%d model %s -> %s", key, jsSlice(found.id, 8), len(delta), len(msgs), found.model, model)
		} else {
			logf("resume %s conv=%s send=%d/%d", key, jsSlice(found.id, 8), len(delta), len(msgs))
		}
		o.convID = found.id
		o.prevSys = found.sys
		o.deltaPrompt = resumeLatestPrefix(delta) + buildPrompt(delta, false, false)
	}
	o.imgs = imgs
	o.forbidTools(noTools)
	startACPTurn(o)
}
