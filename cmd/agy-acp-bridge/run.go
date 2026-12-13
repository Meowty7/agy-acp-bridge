package main

// Runs: one agy process each, possibly spanning several HTTP requests. Node ran every
// callback to completion on one thread; here each callback (stdout chunk, timer, HTTP
// handler) takes mu for its whole duration, so run, call and session state need no
// other locking.

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

const callBatch = 150 * time.Millisecond

// Hold a batch while ACP tool calls announced in this step are still arriving.
var callBatchMax = time.Duration(envNum("AGY_PROXY_CALL_BATCH_MAX_MS", 3000)) * time.Millisecond

const callBatchPoll = 25 * time.Millisecond

// expected is a call of one of the session's own tools that agy has announced.
type expected struct {
	id string
	at time.Time
}

// announce notes that agy is about to make a call (mu held).
func (r *run) announce(id string) {
	if id == "" || r.seenCalls[id] {
		return
	}
	if r.seenCalls == nil {
		r.seenCalls = map[string]bool{}
	}
	r.seenCalls[id] = true
	r.expect = append(r.expect, expected{id, time.Now()})
}

// settle forgets an announced call that has ended or was declined (mu held).
func (r *run) settle(id string) {
	for i, e := range r.expect {
		if e.id == id {
			r.expect = append(r.expect[:i:i], r.expect[i+1:]...)
			return
		}
	}
}

// arrived is a call reaching /mcp (mu held). The request does not say which announcement
// it belongs to, so it takes the oldest: only the count matters.
func (r *run) arrived() {
	if len(r.expect) > 0 {
		r.expect = r.expect[1:]
	}
}

// moreComing: a call that was announced lately has not arrived yet.
func (r *run) moreComing() bool {
	for _, e := range r.expect {
		if time.Since(e.at) < callBatchMax {
			return true
		}
	}
	return false
}

var (
	readish    = map[string]bool{"read": true, "grep": true, "glob": true, "webfetch": true, "websearch": true}
	runTTL     = envNum("AGY_PROXY_RUN_TTL_MS", 30*60*1000) // idle time, not total
	readBudget = envNum("AGY_PROXY_READ_BUDGET", 10)

	mu         sync.Mutex
	runsByCall = map[string]*run{} // tool_call id -> run (waiting for OpenCode's result)
	runsByPid  = map[int]*run{}
	mcpRun     *run // fallback: most recent run that had tools
)

type parked struct {
	id    string
	tool  string
	rpcID any
	sent  bool      // OpenCode has seen this call
	reply chan obj  // JSON-RPC response; the HTTP goroutine folds and serializes it outside mu
	since time.Time // when agy made the call

	// Byte length before the suffix, set on eligible text before sending the reply.
	toonTextBytes int
}

// agy drops an MCP call after three minutes ("timed out after 3m0s"; no setting or progress
// notice moves that, see the README) and the result OpenCode produces later reaches
// nobody. So a call still open after callHold is answered with stillRunning, which names
// its id, and stays alive here; the model fetches the result with the wait_result tool,
// which this proxy answers itself and holds for callHold in turn.
const waitTool = "wait_result"

var callHold = time.Duration(envNum("AGY_PROXY_CALL_HOLD_MS", 150000)) * time.Millisecond

var waitToolSpec = obj{{"name", waitTool},
	{"description", "Waits for the result of an earlier tool call that answered \"Still running\". Pass the id from that answer."},
	{"inputSchema", obj{{"type", "object"}, {"properties", obj{{"id", obj{{"type", "string"}}}}}, {"required", []any{"id"}}}}}

// agy keeps the first 191,986 bytes of a user turn's text and drops the rest without an
// error: the model gets "<truncated N bytes>" where the newest history and the request
// were (agy 1.5.12, both backends, every model; text blocks of one turn count together and
// a resource block is not shown at all). A model switch or a restart sends the whole
// history as one prompt, so a longer prompt goes in several turns. The turns before the
// last only load context: they ask for "OK", their output is dropped, and a tool call made
// in them is refused.
var promptMax = int(envNum("AGY_PROXY_PROMPT_MAX", 180000))

const primingNote = "The context is still being loaded and tools are not available yet. This is not a user decision; tools will be available after loading. Reply with exactly: OK"

// splitPrompt cuts text into parts of at most max bytes, at a paragraph break where there
// is one in the second half of the part, else at a line break, else between characters.
func splitPrompt(text string, max int) []string {
	if max <= 0 || len(text) <= max {
		return []string{text}
	}
	var parts []string
	for len(text) > max {
		cut := strings.LastIndex(text[:max], "\n\n")
		if cut < max/2 {
			cut = strings.LastIndex(text[:max], "\n")
		}
		if cut < max/2 {
			for cut = max; cut > 0 && !utf8.RuneStart(text[cut]); cut-- {
			}
		}
		parts = append(parts, text[:cut])
		text = strings.TrimLeft(text[cut:], "\n")
	}
	if text != "" {
		parts = append(parts, text)
	}
	return parts
}

// promptTurns is the text of each turn the prompt takes: one, or the framed parts.
func promptTurns(text string) []string {
	parts := splitPrompt(text, promptMax)
	n := len(parts)
	if n < 2 {
		return []string{text}
	}
	for i, p := range parts[:n-1] {
		parts[i] = fmt.Sprintf("[Context part %d of %d. The record of this conversation is too long for one message and arrives in %d parts. "+
			"This part is context only: do not act on it and call no tools. Reply with exactly OK; the next part follows.]\n\n%s\n\n"+
			"[End of context part %d of %d. Reply with exactly: OK]", i+1, n, n, p, i+1, n)
	}
	parts[n-1] = fmt.Sprintf("[Context part %d of %d, the last one. It continues the parts above without a gap. "+
		"The record is complete now: carry on from its end.]\n\n%s", n, n, parts[n-1])
	return parts
}

// canWait: wait_result is this proxy's, unless OpenCode has a tool of that name.
func canWait(tools []any) bool {
	for _, t := range tools {
		if get(t, "name") == waitTool {
			return false
		}
	}
	return len(tools) > 0
}

func stillRunning(p *parked) any {
	return obj{{"content", []any{obj{{"type", "text"}, {"text", fmt.Sprintf("Still running after %d s. The result is not lost: call %s with {\"id\":\"%s\"} "+
		"to wait for it, and again if it is still running then. Do not make the original call again.", int(time.Since(p.since).Seconds()), waitTool, p.id)}}}}}
}

// hold keeps a call agy is about to give up on (mu held): wait_result finds it by its id.
func (r *run) hold(p *parked) {
	if r.heldCalls == nil {
		r.heldCalls = map[string]*parked{}
	}
	r.heldCalls[p.id] = p
}

type queuedCall struct {
	id   string
	name any
	args string
}

type startOpts struct {
	model, prompt, fullPrompt, sys, sysBody, key string
	prevSys, deltaPrompt                         string // ACP: deferred resumePrompt prefix inputs
	tools                                        []any
	sink                                         *sink
	convID                                       string
	msgs                                         []any
	sysText                                      string // ACP: the system prompt and policy, sent as systemPrompt.append
	refreshTools                                 bool
	noTools                                      bool // the request forbids tool calls: none goes to OpenCode
	summaryRequest                               bool // OpenCode summary request: answered in session, not committed
	kind                                         requestKind
	structured                                   bool       // X-Agy-Structured-Errors: sanitized terminal failures
	imgs                                         []acpImage // ACP: images the prompts refer to
}

type run struct {
	opts       startOpts
	started    time.Time
	cmd        *exec.Cmd
	pid        int
	tools      []any
	sink       *sink // response currently fed; nil between responses
	convID     string
	msgs       []any
	emitted    bool
	done       bool
	doneCh     chan struct{}      // closed once under mu when done transitions to true
	snap       map[string]*string // file contents before agy's edit steps; nil = unreadable
	reads      []string
	awaiting   []*parked
	queued     []queuedCall
	pending    []byte // stdout bytes after the last newline
	timer      *time.Timer
	timerGen   int
	batchTimer *time.Timer
	batchGen   int
	lastUsage  any
	readStreak int

	// ACP backend only (see acp.go): a run is one turn on an ACP session, no process.
	acp                                        bool
	asess                                      *asess
	usageFn                                    func() any    // usage of the response being ended; called once per response
	promptSent                                 bool          // session/prompt has been written, so session/cancel can follow it
	cancelWrite                                chan struct{} // closed when the pending session/cancel write completes; guarded by mu
	ctxUsed                                    float64       // latest usage_update: tokens in context, and the window size
	ctxSize                                    float64
	agyPrompts                                 int
	agyInput, agyCached, agyOutput, agyThought float64
	outBytes                                   int // bytes of message and reasoning text sent in this response
	sawText                                    bool
	held                                       string // message text not yet released: it may be agy reporting an API error
	textOpen                                   bool   // the text is real: no more holding back
	declined                                   []string
	shown                                      map[string]bool
	expect                                     []expected      // own calls agy announced that have not reached /mcp yet
	seenCalls                                  map[string]bool // every ACP tool call id announced in this turn
	batchStart                                 time.Time       // when the first call of the open batch arrived

	failures   int // API error lines seen in this turn (recovered or terminal)
	errCounted int // error lines already counted in the current held buffer

	priming int // turns that only load context still to go (see promptMax): nothing they produce counts

	heldCalls map[string]*parked // calls answered with stillRunning: their results wait for wait_result
}

var (
	logMu  sync.Mutex
	logOut io.Writer = os.Stdout
)

// logf is console.log: one line on stdout.
func logf(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintf(logOut, format+"\n", a...)
}

func recoverLog() {
	if e := recover(); e != nil {
		fmt.Fprintln(os.Stderr, "uncaught", e)
	}
}

func uuid() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func spawnErr(err error) string {
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return "spawn agy ENOENT"
	case errors.Is(err, fs.ErrPermission):
		return "spawn agy EACCES"
	}
	return "spawn agy " + err.Error()
}

func startRun(o startOpts) *run {
	args := []string{"--model", o.model}
	if o.convID != "" {
		args = append(args, "--conversation", o.convID)
	}
	args = append(args, "--print=", "--input-format", "stream-json", "--output-format", "stream-json", "--dangerously-skip-permissions")
	if agyTelemetryDisabled() {
		args = append(args, "--disable-telemetry")
	}
	cmd := exec.Command("agy", args...)
	cmd.Dir = "/tmp"
	cmd.Env = os.Environ() // explicit, so Go does not add PWD
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	startErr := cmd.Start()

	r := &run{opts: o, started: time.Now(), cmd: cmd, tools: o.tools, sink: o.sink, convID: o.convID, msgs: o.msgs, snap: map[string]*string{}}
	turns := promptTurns(o.prompt)
	if r.priming = len(turns) - 1; r.priming > 0 {
		logf("prompt of %d KB goes in %d turns", len(o.prompt)/1000, len(turns))
	}
	if startErr == nil {
		r.pid = cmd.Process.Pid
		runsByPid[r.pid] = r
	}
	r.touch()
	o.sink.run = r
	if len(o.tools) > 0 {
		mcpRun = r
	}
	if startErr != nil {
		go func() {
			mu.Lock()
			defer mu.Unlock()
			defer recoverLog()
			r.finish(spawnErr(startErr), nil)
		}()
		return r
	}

	var wg sync.WaitGroup
	var stderrBuf []byte
	wg.Add(2)
	go func() {
		defer wg.Done()
		chunk := make([]byte, 32<<10)
		for {
			n, err := stdout.Read(chunk)
			if n > 0 {
				r.onStdout(chunk[:n])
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
			n, err := stderr.Read(chunk)
			if n > 0 && jsLen(string(stderrBuf)) < 4000 {
				stderrBuf = append(stderrBuf, chunk[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		cmd.Wait()
		code := "null" // killed by a signal
		if ps := cmd.ProcessState; ps != nil && ps.Exited() {
			code = strconv.Itoa(ps.ExitCode())
		}
		mu.Lock()
		defer mu.Unlock()
		defer recoverLog()
		delete(runsByPid, r.pid)
		if !r.done {
			r.finish(fmt.Sprintf("agy exited %s with no result: %s", code, jsSlice(utf8Lossy(stderrBuf), 500)), nil)
		}
	}()
	go func() {
		for _, t := range turns { // agy answers each user event in turn, with a result each
			io.WriteString(stdin, stringify(obj{{"event", "user"}, {"message", obj{{"content", t}}}})+"\n")
		}
		stdin.Close()
	}()
	return r
}

func (r *run) killProc() {
	if r.cmd != nil && r.cmd.Process != nil {
		r.cmd.Process.Signal(syscall.SIGTERM)
	}
}

// markDone marks the run finished (mu held), closing doneCh and removing it from acpKeyRuns once.
func (r *run) markDone() {
	if r.done {
		return
	}
	r.done = true
	if r.doneCh != nil {
		close(r.doneCh)
	}
	if r.acp && r.opts.key != "" {
		removeACPKeyRun(r.opts.key, r)
	}
}

// kill stops the run. `why` is told to the client still waiting on it; without it the
// response is left alone.
func (r *run) kill(why string) {
	if r.done {
		return
	}
	r.markDone()
	r.clearTimer()
	r.clearBatch()
	r.killProc()
	for _, p := range r.awaiting {
		delete(runsByCall, p.id)
	}
	if mcpRun == r {
		mcpRun = nil
	}
	if r.acp {
		r.releaseParked()
		r.cancelPrompt()
		r.logAgyUsage()
		if !r.promptSent { // a prompt still in flight logs metrics once it returns
			r.logTurnMetrics()
		}
	}
	s := r.sink
	r.sink = nil
	if why != "" {
		logf("run %s stopped: %s", r.name(), why)
		if s != nil {
			s.end(why, r.usageNow())
		}
	}
}

// name is what logs call the run: the agy pid, or the ACP session.
func (r *run) name() string {
	switch {
	case r.asess != nil:
		return "acp " + jsSlice(r.asess.id, 8)
	case r.acp:
		return "acp (session not open yet)"
	}
	return strconv.Itoa(r.pid)
}

// usageNow is the usage the response being ended reports.
func (r *run) usageNow() any {
	if r.usageFn != nil {
		r.lastUsage = r.usageFn()
	}
	return r.lastUsage
}

// onClose is a hang-up on the response the run is currently feeding (sink.gone checks
// that), whether it is the first one or a resumed one.
func (r *run) onClose() {
	if !r.done {
		r.kill("")
	}
}

func (r *run) clearTimer() {
	r.timerGen++
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// touch restarts the idle timer; anything agy or OpenCode does calls it, so only a run
// that has gone quiet is stopped.
func (r *run) touch() {
	r.clearTimer()
	gen := r.timerGen
	ms := runTTL
	if !(ms >= 1 && ms <= 2147483647) {
		ms = 1 // what setTimeout does with an unusable delay
	}
	r.timer = time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), func() {
		mu.Lock()
		defer mu.Unlock()
		defer recoverLog()
		if r.timerGen == gen {
			r.kill(fmt.Sprintf("no activity for %s min, run stopped", jsNum(math.Floor(runTTL/60000+0.5))))
		}
	})
}

// alive restarts the idle timer for agy's own activity, but only while a response is being
// fed. Between responses the turn waits for OpenCode. If OpenCode never comes back (it
// dropped the calls, or the user cancelled), agy's calls time out one after the other and
// the model keeps trying something else: that must not keep the turn going for ever.
func (r *run) alive() {
	if r.sink != nil {
		r.touch()
	}
}

// forbidTools marks the request as one that must be answered in text (see noToolsAsked).
func (o *startOpts) forbidTools(yes bool) {
	if !yes {
		return
	}
	o.noTools = true
	note := "\n\nSystem: " + noToolsNote
	o.prompt += note
	o.fullPrompt += note
	if o.kind == kindCompaction {
		// acpTurn rebuilds a resumed prompt from deltaPrompt: the note must survive there too.
		o.deltaPrompt += note
	}
}

// dropCall forgets a call agy gave up on (mu held). One OpenCode has not seen yet must
// not reach it later: agy no longer waits for the result, and the model has usually
// repeated the call. One OpenCode is already working on stays, so that its result still
// finds this run.
func (r *run) dropCall(p *parked, name string) {
	if r.done || p.sent {
		return
	}
	for i, q := range r.awaiting {
		if q == p {
			r.awaiting = append(r.awaiting[:i:i], r.awaiting[i+1:]...)
			break
		}
	}
	for i, q := range r.queued {
		if q.id == p.id {
			r.queued = append(r.queued[:i:i], r.queued[i+1:]...)
			break
		}
	}
	delete(runsByCall, p.id)
	logf("run %s: agy gave up on %s before OpenCode saw it, call dropped", r.name(), name)
}

func (r *run) clearBatch() {
	r.batchGen++
	if r.batchTimer != nil {
		r.batchTimer.Stop()
		r.batchTimer = nil
	}
}

func (r *run) emitText(v any) {
	r.emitted = true
	if r.sink != nil {
		r.sink.text(v)
	}
}

func (r *run) emitThink(s string) {
	r.emitted = true
	if r.sink != nil {
		r.sink.think(s)
	}
}

// flushReads collapses consecutive reads into one summary line.
func (r *run) flushReads() {
	rd := r.reads
	r.reads = nil
	if len(rd) == 0 {
		return
	}
	s := "\n▸ read " + strconv.Itoa(len(rd)) + ": " + strings.Join(rd[:min(4, len(rd))], ", ")
	if len(rd) > 4 {
		s += " +" + strconv.Itoa(len(rd)-4)
	}
	r.emitThink(s + "\n")
}

func (r *run) finish(err string, usage any) {
	if r.done && err == "" {
		return
	}
	r.flushReads()
	r.markDone()
	r.clearTimer()
	o := r.opts
	if err != "" && o.convID != "" && !r.emitted && r.sink != nil {
		// resumed conversation failed before saying anything: forget it and replay in full
		dropConv(o.key, o.convID)
		if mcpRun == r {
			mcpRun = nil
		}
		s := r.sink
		r.sink = nil
		r.killProc()
		logf("resume failed (%s); replaying in full", upstreamErrLog)
		o.convID, o.prompt, o.sink = "", o.fullPrompt, s
		startRun(o)
		return
	}
	if err == "" && o.key != "" && r.convID != "" {
		if o.summaryRequest {
			logf("summary request answered on conv %s, not committed", jsSlice(r.convID, 8))
		} else {
			commitConv(o.key, r.convID, o.model, r.msgs, o.sys)
			rememberSys(o.sys, o.sysBody)
		}
	}
	for _, p := range r.awaiting {
		delete(runsByCall, p.id)
	}
	if mcpRun == r {
		mcpRun = nil
	}
	s := r.sink
	r.sink = nil
	if truthy(usage) {
		logf("usage %s in=%s out=%s cached=%s total=%s", o.model,
			toStr(get(usage, "input_tokens")), toStr(get(usage, "output_tokens")),
			toStr(get(usage, "cache_read_tokens")), toStr(get(usage, "total_tokens")))
	}
	if s != nil {
		if truthy(r.lastUsage) {
			usage = r.lastUsage
		}
		s.end(err, usage)
	}
}

func (r *run) onStdout(d []byte) {
	mu.Lock()
	defer mu.Unlock()
	defer recoverLog()
	if !r.done {
		r.alive()
	}
	r.pending = append(r.pending, d...)
	for {
		i := bytes.IndexByte(r.pending, '\n')
		if i < 0 {
			return
		}
		line := r.pending[:i]
		r.pending = r.pending[i+1:]
		r.handleLine(line)
	}
}

var thinkRE = regexp.MustCompile(`(?i)think|reason`)

func (r *run) handleLine(line []byte) {
	j, err := parseJSON(line)
	if err != nil {
		return
	}
	if c, ok := get(j, "conversation_id").(string); ok && get(j, "event") == "init" && c != "" {
		r.convID = c
	}
	if r.priming > 0 { // a turn that only loads context: its result ends it, the rest is dropped
		if res := get(j, "result"); get(j, "event") == "result" {
			if get(res, "status") == "ERROR" {
				err := "agy error"
				if e := get(res, "error"); truthy(e) {
					err = toStr(e)
				}
				r.finish(err, nil)
				return
			}
			r.priming--
		}
		return
	}
	u := get(j, "step_update")
	if truthy(u) {
		if us := get(u, "usage"); truthy(us) {
			r.lastUsage = us
		}
		stype, delta := get(u, "step_type"), get(u, "text_delta")
		st := ""
		if truthy(stype) {
			st = toStr(stype)
		}
		switch {
		case stype == "agent_response" && truthy(delta):
			r.flushReads()
			r.emitText(delta)
		case thinkRE.MatchString(st) && truthy(delta):
			r.flushReads()
			r.emitThink(toStr(delta))
		case stype == "tool" && get(u, "tool_name") != "call_mcp_tool" && !isBridgePlumbing(u):
			r.toolStep(u) // call_mcp_tool is the bridge: OpenCode renders those as real tool calls
		}
	} else if get(j, "event") == "result" {
		res := get(j, "result")
		if !truthy(res) {
			res = obj{}
		}
		err := ""
		if get(res, "status") == "ERROR" {
			err = "agy error"
			if e := get(res, "error"); truthy(e) {
				err = toStr(e)
			}
		}
		r.finish(err, get(res, "usage"))
	}
}

var (
	bridgeRE  = regexp.MustCompile(`/antigravity-cli/(mcp|brain)/`)
	stampsRE  = regexp.MustCompile("(?m)(^|[\r  ])(?:Created|Completed) At:[^\n\r  ]*\n")
	editTools = map[string]bool{"edit_file": true, "write_to_file": true, "replace_file_content": true, "multi_replace_file_content": true, "sed_file": true}
	readTools = map[string]bool{"read_file": true, "view_file": true, "list_dir": true, "grep_search": true, "find_by_name": true}
)

// agy reading its own bridge schema files / scratch output is plumbing, not work worth showing.
func isBridgePlumbing(u any) bool {
	p := get(get(u, "tool_info"), "parameters")
	if !truthy(p) {
		p = ""
	}
	return bridgeRE.MatchString(stringify(p))
}

func pathOf(p any) string {
	for _, k := range []string{"Path", "TargetFile", "AbsolutePath", "FilePath"} {
		if s, ok := get(p, k).(string); ok {
			return s
		}
	}
	return ""
}

func readSafe(p string) *string {
	b, err := os.ReadFile(p)
	if err != nil || len(b) > 2e6 {
		return nil
	}
	s := utf8Lossy(b)
	return &s
}

func head80(s string) string {
	lines := strings.Split(s, "\n")
	return strings.Join(lines[:min(80, len(lines))], "\n")
}

func basename(p string) string {
	p = strings.TrimRight(p, "/")
	return p[strings.LastIndex(p, "/")+1:]
}

func dirname(p string) string {
	p = strings.TrimRight(p, "/")
	switch i := strings.LastIndex(p, "/"); {
	case i < 0:
		return "."
	case i == 0:
		return "/"
	default:
		return p[:i]
	}
}

// agy reports edit steps with only the file Path (no diff), so we diff the file ourselves.
func fileDiff(path string, before *string) string {
	tmp := filepath.Join(tmpdir(), "agydiff-"+uuid())
	defer os.Remove(tmp)
	b := ""
	if before != nil {
		b = *before
	}
	os.WriteFile(tmp, []byte(b), 0o666)
	out, _ := exec.Command("diff", "-u", "--label", "before", "--label", "after", tmp, path).Output()
	return head80(utf8Lossy(out))
}

func gitDiff(path string) string {
	c := exec.Command("git", "diff", "-U2", "--no-color", "--", path)
	c.Dir = dirname(path)
	out, _ := c.Output()
	return head80(utf8Lossy(out))
}

func (r *run) toolStep(u any) {
	ti := get(u, "tool_info")
	if !truthy(ti) {
		ti = obj{}
	}
	params := get(ti, "parameters")
	fp := pathOf(params)
	name, state := get(u, "tool_name"), get(u, "state")
	nameS, _ := name.(string)
	isEdit := editTools[nameS]
	if _, seen := r.snap[fp]; fp != "" && state == "ACTIVE" && (!isEdit || !seen) {
		r.snap[fp] = readSafe(fp)
	}
	if readTools[nameS] {
		if state == "ACTIVE" {
			if fp != "" {
				r.reads = append(r.reads, basename(fp))
			} else {
				q := get(params, "Query")
				if !truthy(q) {
					q = get(params, "Pattern")
				}
				if !truthy(q) {
					q = name
				}
				r.reads = append(r.reads, jsSlice(toStr(q), 30))
			}
		}
		return
	}
	r.flushReads()
	switch {
	case fp != "" && isEdit && state == "DONE":
		after, before := readSafe(fp), r.snap[fp]
		d := ""
		if after != nil && (before == nil || *before != *after) {
			d = fileDiff(fp, before)
		}
		// before-state missed (agy edited before we could snapshot): fall back to the git diff
		if d == "" && after != nil {
			d = gitDiff(fp)
		}
		r.snap[fp] = after
		d = jsTrim(d)
		if d == "" {
			d = "(edited; before-state not captured)"
		}
		r.emitThink("```diff\n" + d + "\n```\n")
	case state == "ACTIVE":
		if !truthy(params) {
			params = obj{}
		}
		r.emitThink("\n▸ " + toStr(name) + " " + jsSlice(stringify(params), 400) + "\n")
	case state == "DONE" && truthy(get(ti, "output")):
		out := stampsRE.ReplaceAllString(toStr(get(ti, "output")), "$1")
		r.emitThink(jsSlice(jsTrim(out), 600) + "\n")
	}
}

// bridgeCall parks the MCP request and queues the call for OpenCode.
func (r *run) bridgeCall(name, args any, p *parked) {
	p.tool, _ = name.(string)
	r.awaiting = append(r.awaiting, p)
	if readish[p.tool] {
		r.readStreak++
	} else {
		r.readStreak = 0
	}
	runsByCall[p.id] = r
	a := "{}"
	if truthy(args) {
		a = stringify(args)
	}
	r.queued = append(r.queued, queuedCall{p.id, name, a})
	r.alive()
	if r.batchTimer == nil {
		r.batchStart = time.Now()
		r.armBatch(callBatch)
	}
}

// armBatch sets the timer that ends the batch (mu held): when it fires the queued calls go
// to OpenCode, unless a call agy announced is still on its way (see callBatchMax).
func (r *run) armBatch(d time.Duration) {
	gen := r.batchGen
	r.batchTimer = time.AfterFunc(d, func() {
		mu.Lock()
		defer mu.Unlock()
		defer recoverLog()
		if r.batchGen != gen {
			return
		}
		if !r.done && r.sink != nil && r.moreComing() && time.Since(r.batchStart) < callBatchMax {
			r.armBatch(callBatchPoll)
			return
		}
		if waited := time.Since(r.batchStart); waited > 2*callBatch && r.sink != nil && !r.done {
			logf("run %s: %d call(s) in one response, batch held %d ms for announced calls", r.name(), len(r.queued), waited.Milliseconds())
		}
		r.flushCalls()
	})
}

// flushCalls sends the queued calls to OpenCode. With no response open (an earlier batch
// already ended it) they stay queued, and resume sends them on the next one.
func (r *run) flushCalls() {
	r.clearBatch()
	if r.done || r.sink == nil || len(r.queued) == 0 {
		return
	}
	calls := r.queued
	r.queued = nil
	for _, c := range calls {
		for _, p := range r.awaiting {
			if p.id == c.id {
				p.sent = true
			}
		}
	}
	if r.acp && r.opts.structured && r.held != "" {
		// The call is a successful response: flush ordinary warning text but
		// discard any preceding retry diagnostics before detaching the sink.
		r.acpSettle()
		r.held, r.errCounted = "", 0
	}
	r.flushReads()
	r.emitted = true
	s := r.sink
	r.sink = nil // detach: this HTTP response ends with the tool_calls
	s.tools(calls, r.usageNow())
	// title and generate are one-shot: a forced output tool's arguments are the response,
	// so there is no continuation that could ever deliver a result to these calls.
	if r.opts.kind.temporary() {
		r.kill("")
	}
}

func mcpToolMediaBlocks(parts []any) (blocks []any, omittedNote string) {
	nonImage, nonDataImage := false, false
	for _, mp := range parts {
		if get(mp, "type") == "image_url" {
			if img, ok := parseDataImage(imageURL(mp)); ok {
				blocks = append(blocks, obj{{"type", "image"}, {"data", img.data}, {"mimeType", img.mime}})
			} else {
				nonDataImage = true
			}
		} else {
			nonImage = true
		}
	}
	if nonImage {
		omittedNote += "\n\n[Non-image attachment omitted]"
	}
	if nonDataImage {
		omittedNote += "\n\n[Image attachment omitted]"
	}
	return blocks, omittedNote
}

// resume hands a live run the next response and answers the calls OpenCode has results for.
// notes (OpenCode's system updates that came with them) go to the model after the last result.
func (r *run) resume(toolMsgs []any, s *sink, msgs []any, notes ...string) {
	if r.acp {
		// The next HTTP response can opt in independently of the first.
		r.opts.structured = s.structured
		if s.kind != kindAuto {
			r.opts.kind = s.kind
		}
		if s.structured {
			r.textOpen = false
		}
	}
	r.sink, s.run = s, r
	r.msgs = msgs
	r.touch()
	// Progress budget: too many reads without progress -> say it in the result the model reads next.
	nudge := ""
	if float64(r.readStreak) >= readBudget {
		nudge = fmt.Sprintf("\n\n[Progress check: %d read/search calls, no edit or shell command yet in this task. Stop exploring: make the change or run the check now, or answer with what you have.]", r.readStreak)
		r.readStreak = 0
		logf("read budget nudge sent")
	}
	last := -1 // the answer that carries the notes
	sentByID := map[string]bool{}
	for i, p := range r.awaiting {
		if p.sent {
			last = i
			sentByID[p.id] = true
		}
	}
	toolByID := map[string]any{}
	mediaByID := map[string][]any{}
	lastToolID := ""
	for _, t := range toolMsgs {
		if isToolMediaMessage(t) {
			if lastToolID != "" {
				if parts, ok := get(t, "content").([]any); ok && len(parts) > 1 {
					mediaByID[lastToolID] = append(mediaByID[lastToolID], parts[1:]...)
				}
			}
			continue
		}
		if id, _ := get(t, "tool_call_id").(string); sentByID[id] {
			if _, exists := toolByID[id]; !exists {
				toolByID[id] = t
			}
			lastToolID = id
		}
	}
	deliveredMedia := 0
	var keep []*parked
	for i, p := range r.awaiting {
		if !p.sent { // OpenCode has not seen this call yet
			if r.opts.noTools {
				delete(runsByCall, p.id)
				p.reply <- obj{{"jsonrpc", "2.0"}, {"id", p.rpcID}, {"result", obj{{"isError", true}, {"content", []any{obj{{"type", "text"}, {"text", noToolsNote}}}}}}}
				continue
			}
			keep = append(keep, p)
			continue
		}
		text := "no result"
		suffix := nudge
		if i == last && len(notes) > 0 && notes[0] != "" {
			suffix = "\n\n" + notes[0] + suffix
		}
		if t := toolByID[p.id]; t != nil {
			content := get(t, "content")
			text = textOf(content)
			if text == toolMediaPlaceholder {
				text = toolMediaReplaced
			} else if r.acp && isTOONSourceText(content) {
				p.toonTextBytes = len(text)
			}
		}
		imgBlocks, omittedNote := mcpToolMediaBlocks(mediaByID[p.id])
		deliveredMedia += len(imgBlocks)
		replyContent := []any{obj{{"type", "text"}, {"text", text + omittedNote + suffix}}}
		replyContent = append(replyContent, imgBlocks...)
		delete(runsByCall, p.id)
		p.reply <- obj{{"jsonrpc", "2.0"}, {"id", p.rpcID}, {"result", obj{{"content", replyContent}}}}
	}
	if deliveredMedia > 0 {
		logf("tool media delivered n=%d", deliveredMedia)
	}
	r.awaiting = keep
	if r.opts.noTools {
		r.queued = nil
		r.clearBatch()
	}
	if len(r.queued) > 0 {
		r.flushCalls()
	}
}

// connState is what is remembered about one /mcp connection.
type connState struct {
	port int
	run  *run
}

func ppidOf(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	parts := strings.Split(string(b), ") ")
	if len(parts) < 2 {
		return 0
	}
	f := strings.Split(parts[1], " ")
	if len(f) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(f[1])
	return n
}

var pidRE = regexp.MustCompile(`pid=(\d+)`)

// runForSocket finds the agy process that opened this connection: peer port -> pid via
// ss, then up the parent chain. Falls back to the most recent tool-using run.
func runForSocket(cs *connState, serverPort float64) *run {
	mu.Lock()
	cached := cs.run
	mu.Unlock()
	if cached != nil {
		return cached
	}
	out, _ := exec.Command("ss", "-tnpH", "state", "established",
		fmt.Sprintf("( sport = :%d and dport = :%s )", cs.port, jsNum(serverPort))).Output()
	var chains [][]int
	for _, m := range pidRE.FindAllStringSubmatch(string(out), -1) {
		pid, _ := strconv.Atoi(m[1])
		var chain []int
		for hops := 0; pid > 1 && hops < 8; hops++ {
			chain = append(chain, pid)
			pid = ppidOf(pid)
		}
		chains = append(chains, chain)
	}
	mu.Lock()
	defer mu.Unlock()
	debug := os.Getenv("AGY_PROXY_DEBUG") != ""
	for _, chain := range chains {
		for _, pid := range chain {
			if r := runsByPid[pid]; r != nil {
				if debug {
					logf("mcp socket :%d -> agy pid %d", cs.port, r.pid)
				}
				cs.run = r
				return r
			}
		}
	}
	if debug {
		logf("mcp socket :%d -> no pid match, fallback", cs.port)
	}
	return mcpRun
}
