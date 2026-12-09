package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestACPConcurrentReopenUsesOneBinding(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "release")
	e := startACP(t, "FAKE_REOPEN_GATE", gate)
	h := "[" + um("first") + "," + am("ok") + ","
	e.post("k", body("["+um("first")+"]", toolsA))
	e.post("k", body(h+um("MODE:die")+"]", toolsA))
	e.post("warm", body("["+um("warmup")+"]", ""))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		req, _ := http.NewRequestWithContext(ctx, "POST", e.ts.URL+"/v1/chat/completions", strings.NewReader(body(h+um("MODE:echo <<A>>")+"]", toolsA)))
		req.Header.Set("X-Opencode-Session-Id", "k")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer tok")
		resp, err := e.ts.Client().Do(req)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	e.waitLog("EV resume held")
	results := make(chan string, 1)
	go func() { results <- e.post("k", body(h+um("MODE:echo <<B>>")+"]", toolsA)) }()
	time.Sleep(200 * time.Millisecond)
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case reply := <-results:
		if parseReply(t, reply).text != "B" {
			t.Fatalf("latest request response = %s", reply)
		}
	case <-time.After(9 * time.Second):
		t.Fatal("latest request did not finish")
	}
	cancel()
	<-firstDone
	if resumes := e.in("session/resume"); len(resumes) != 1 {
		t.Fatalf("reopened session %d times: %v", len(resumes), resumes)
	}
}
