package main

// Session memory: per x-opencode-session-id, which agy conversation holds which messages,
// so a later request that extends them sends only the new ones. Guarded by mu.

const sessionsMax, convsPerSession, sysCacheMax = 64, 6, 32

type conv struct {
	id, model, sys string
	hashes         []string
}

var (
	sessions     = map[string][]conv{} // session key -> conversations, newest first
	sessionOrder []string              // keys, least recently committed first
	sysTexts     = map[string]string{} // sys hash -> trimmed sysText; guarded by mu
	sysOrder     []string              // sys hashes, least recently used first; guarded by mu
)

func hashMsg(m any) string {
	calls := []any{}
	if arr, ok := get(m, "tool_calls").([]any); ok {
		for _, t := range arr {
			fn := get(t, "function")
			call := []any{get(fn, "name"), get(fn, "arguments")}
			if acpMode && len(arr) > 1 {
				call = append(call, get(t, "id"))
			}
			calls = append(calls, call)
		}
	}
	id := get(m, "tool_call_id")
	if !truthy(id) {
		id = ""
	}
	content := get(m, "content")
	if parts, ok := content.([]any); acpMode && ok {
		for _, p := range parts {
			if get(p, "type") == "image_url" {
				// Prompt marker numbers depend on render order. Match the original parts
				// so committing and looking up an image turn use the same fingerprint.
				return sha(stringify([]any{get(m, "role"), parts, calls, id}))
			}
		}
	}
	return sha(stringify([]any{get(m, "role"), textOf(content), calls, id}))
}

// findConv returns the stored conversation holding the longest strict prefix of msgs
// and the messages it has not seen yet; nil when nothing new would be sent.
func findConv(key, model string, msgs []any) (*conv, []any) {
	return findConvIf(key, model, msgs, nil)
}

// findConvIf is findConv limited to conversations `ok` accepts.
func findConvIf(key, model string, msgs []any, ok func(*conv) bool) (*conv, []any) {
	hs := make([]string, len(msgs))
	for i, m := range msgs {
		hs[i] = hashMsg(m)
	}
	return findConvHashed(key, model, msgs, hs, ok)
}

func findConvHashed(key, model string, msgs []any, hs []string, ok func(*conv) bool) (*conv, []any) {
	return findConvAccepted(key, msgs, hs, func(c *conv) bool {
		return c.model == model && (ok == nil || ok(c))
	})
}

func findConvAccepted(key string, msgs []any, hs []string, accept func(*conv) bool) (*conv, []any) {
	var best *conv
	list := sessions[key]
	for i := range list {
		c := &list[i]
		if len(c.hashes) >= len(hs) || (best != nil && len(c.hashes) <= len(best.hashes)) || !accept(c) {
			continue
		}
		match := true
		for j, h := range c.hashes {
			if h != hs[j] {
				match = false
				break
			}
		}
		if match {
			best = c
		}
	}
	if best == nil {
		return nil, nil
	}
	n := len(best.hashes)
	if get(msgs[n], "role") == "assistant" { // agy already holds its own reply
		n++
	}
	delta := msgs[n:]
	if len(delta) == 0 {
		return nil, nil
	}
	return best, delta
}

func commitConv(key, convID, model string, msgs []any, sys string) {
	list := []conv{}
	for _, c := range sessions[key] {
		if c.id == convID {
			if len(c.hashes) > len(msgs) {
				return
			}
			continue
		}
		list = append(list, c)
	}
	hashes := make([]string, len(msgs))
	for i, m := range msgs {
		hashes[i] = hashMsg(m)
	}
	list = append([]conv{{convID, model, sys, hashes}}, list...)
	if len(list) > convsPerSession {
		list = list[:convsPerSession]
	}
	forgetKey(key)
	sessions[key] = list
	sessionOrder = append(sessionOrder, key)
	for len(sessions) > sessionsMax {
		delete(sessions, sessionOrder[0])
		sessionOrder = sessionOrder[1:]
	}
	scheduleSessionSave()
}

func dropConv(key, convID string) {
	list := []conv{}
	for _, c := range sessions[key] {
		if c.id != convID {
			list = append(list, c)
		}
	}
	if len(list) > 0 {
		sessions[key] = list
	} else {
		forgetKey(key)
	}
	scheduleSessionSave()
}

func forgetKey(key string) {
	delete(sessions, key)
	for i, k := range sessionOrder {
		if k == key {
			sessionOrder = append(sessionOrder[:i], sessionOrder[i+1:]...)
			break
		}
	}
	scheduleSessionSave()
}

func touchSysOrder(hash string) {
	for i, h := range sysOrder {
		if h == hash {
			sysOrder = append(sysOrder[:i], sysOrder[i+1:]...)
			break
		}
	}
	sysOrder = append(sysOrder, hash)
}

func rememberSys(hash, text string) {
	if hash == "" || sha(text) != hash {
		return
	}
	sysTexts[hash] = text
	touchSysOrder(hash)
	for len(sysOrder) > sysCacheMax {
		evict := sysOrder[0]
		sysOrder = sysOrder[1:]
		delete(sysTexts, evict)
	}
}

func lookupSys(hash string) (string, bool) {
	text, ok := sysTexts[hash]
	if !ok {
		return "", false
	}
	touchSysOrder(hash)
	return text, true
}

func clearSysCache() {
	sysTexts = map[string]string{}
	sysOrder = nil
}
