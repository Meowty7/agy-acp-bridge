package main

import (
	"testing"
	"time"
)

func TestACPAuthorizationCancelPrecedesSessionReuse(t *testing.T) {
	e := startACP(t)
	u, a := um("MODE:echo <<init>>"), am("init")
	e.post("k", body("["+u+"]", ""))
	result := make(chan string, 1)
	go func() {
		result <- postH(e, "k", body("["+u+","+a+","+um("MODE:hang")+"]", ""), "X-Agy-Structured-Errors", "1")
	}()
	e.waitLog("MODE:hang")

	// Simulate a prompt reply racing the authorization failure while another
	// writer holds the pipe. A cancel targets the session, not a specific prompt.
	mu.Lock()
	sess := acpSess["fake-1"]
	c, busy := sess.child, sess.busy
	promptID := 0
	for id := range c.pend {
		if id > promptID {
			promptID = id
		}
	}
	c.wmu.Lock()
	unlocked := false
	defer func() {
		if !unlocked {
			c.wmu.Unlock()
		}
	}()
	c.onUpdate(obj{{"sessionId", sess.id}, {"update", obj{
		{"sessionUpdate", "agent_message_chunk"},
		{"content", obj{{"type", "text"}, {"text", "⚠ PERMISSION_DENIED (code 403): denied"}}},
	}}})
	ch := c.pend[promptID]
	delete(c.pend, promptID)
	ch <- rpcRes{result: obj{{"stopReason", "end_turn"}}}
	mu.Unlock()
	if r := parseReply(t, <-result); r.finish != "" {
		t.Fatalf("authorization failure finished successfully: %s", r.finish)
	}
	select {
	case <-busy:
		t.Fatal("session reusable before cancellation was written")
	case <-time.After(100 * time.Millisecond):
	}
	c.wmu.Unlock()
	unlocked = true
	select {
	case <-busy:
	case <-time.After(5 * time.Second):
		t.Fatal("session not reusable after cancellation was written")
	}
	e.waitLog("EV cancel fake-1")
	if n := e.count("EV cancel fake-1"); n != 1 {
		t.Fatalf("wanted one cancellation, got %d", n)
	}
}
