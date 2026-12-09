package main

import (
	"strings"
	"testing"
	"time"
)

func TestACPTakeoverClosesPreviousStream(t *testing.T) {
	e := startACP(t)
	e.post("takeover", body("["+um("first")+"]", ""))
	prefix := "[" + um("first") + "," + am("ok") + ","
	old := make(chan string, 1)
	go func() { old <- e.post("takeover", body(prefix+um("MODE:hang")+"]", "")) }()
	e.waitLog("MODE:hang")

	select {
	case got := <-old:
		t.Fatalf("previous stream ended before takeover: %s", got)
	default:
	}
	latest := e.post("takeover", body(prefix+um("MODE:echo <<latest>>")+"]", ""))
	if reply := parseReply(t, latest); reply.text != "latest" || reply.finish != "stop" {
		t.Fatalf("latest response: %+v", reply)
	}
	select {
	case raw := <-old:
		reply := parseReply(t, raw)
		if !strings.Contains(reply.text, "replaced by a newer request") || reply.finish != "stop" ||
			!strings.HasSuffix(raw, "data: [DONE]\n\n") {
			t.Fatalf("previous response: %+v", reply)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("previous stream remained open after takeover")
	}
}
