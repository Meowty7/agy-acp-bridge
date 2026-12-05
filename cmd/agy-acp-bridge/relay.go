package main

// `agy-proxy mcp-stdio`: the MCP server an ACP session is given. agy starts one per
// session and speaks newline-delimited JSON-RPC to it; every message is posted to the
// running proxy, which knows the session from the id in this process's environment. The
// relay holds no state and ends with its stdin (agy going away).

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
)

func runRelay() int {
	url, id, token := os.Getenv("AGY_BRIDGE_URL"), os.Getenv("AGY_BRIDGE_ID"), os.Getenv("AGY_BRIDGE_TOKEN")
	if url == "" || id == "" {
		fmt.Fprintln(os.Stderr, "mcp-stdio: AGY_BRIDGE_URL and AGY_BRIDGE_ID are required")
		return 2
	}
	var wmu sync.Mutex
	out := func(line string) {
		wmu.Lock()
		defer wmu.Unlock()
		io.WriteString(os.Stdout, line+"\n")
	}
	var cmu sync.Mutex
	inflight := map[string]context.CancelFunc{} // request id -> cancel, for notifications/cancelled

	post := func(ctx context.Context, body []byte) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Agy-Bridge", id)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		return resp.StatusCode, b, err
	}

	handle := func(line []byte) {
		msg, err := parseJSON(line)
		if err != nil || msg == nil {
			return
		}
		rpcID := get(msg, "id")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		key := ""
		if rpcID != undefined {
			key = stringify(rpcID)
			cmu.Lock()
			inflight[key] = cancel
			cmu.Unlock()
			defer func() { cmu.Lock(); delete(inflight, key); cmu.Unlock() }()
		}
		if get(msg, "method") == "notifications/cancelled" {
			cmu.Lock()
			if c := inflight[stringify(get(get(msg, "params"), "requestId"))]; c != nil {
				c()
			}
			cmu.Unlock()
		}
		code, resp, err := post(ctx, line)
		if rpcID == undefined {
			return
		}
		if err != nil || code != 200 {
			why := fmt.Sprintf("HTTP %d", code)
			if err != nil {
				why = err.Error()
			}
			out(stringify(obj{{"jsonrpc", "2.0"}, {"id", rpcID}, {"error", obj{{"code", -32000}, {"message", "bridge to the proxy failed: " + why}}}}))
			return
		}
		out(string(bytes.TrimSpace(resp)))
	}

	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			go handle(line)
		}
		if err != nil {
			return 0
		}
	}
}
