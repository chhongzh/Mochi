package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildEinoBackendValidation(t *testing.T) {
	if _, err := buildEinoBackend("  ", "m", ""); err == nil || !strings.Contains(err.Error(), "Base URL") {
		t.Errorf("empty base: err = %v, want Base URL error", err)
	}
	if _, err := buildEinoBackend("127.0.0.1:8001", "  ", ""); err == nil || !strings.Contains(err.Error(), "Model") {
		t.Errorf("empty model: err = %v, want Model error", err)
	}
}

// TestBuildEinoBackendNetworkTools checks the registered tool set: Eino's
// ready-made network tools only. There must be no file or command tools, so
// the agent cannot read or write files or run code on this machine.
func TestBuildEinoBackendNetworkTools(t *testing.T) {
	b, err := buildEinoBackend(" 127.0.0.1:8001 ", " deepseek-v4.1-flash ", " k ")
	if err != nil {
		t.Fatal(err)
	}
	if b.base != "http://127.0.0.1:8001/v1" || b.model != "deepseek-v4.1-flash" || b.key != "k" {
		t.Errorf("fields = %q %q %q", b.base, b.model, b.key)
	}
	if got := b.Name(); got != "eino:deepseek-v4.1-flash" {
		t.Errorf("Name() = %q", got)
	}
	want := []string{"request_get", "requests_post", "requests_put", "requests_delete", "bing_search", "wikipedia_search", "sequentialthinking"}
	got := append([]string(nil), b.toolNames...)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("tools = %v, want exactly %v", got, want)
	}
	for _, banned := range []string{"python_execute", "str_replace_editor", "bash", "execute_command"} {
		if slices.Contains(got, banned) {
			t.Errorf("local tool %q must not be registered", banned)
		}
	}
}

func TestEinoSystemPrompt(t *testing.T) {
	if got := einoSystemPrompt(nil); got != chatSystemPrompt {
		t.Error("prompt without tools should be the plain chat prompt")
	}
	got := einoSystemPrompt([]string{"request_get", "bing_search"})
	if !strings.HasPrefix(got, chatSystemPrompt) {
		t.Error("tool prompt should keep the chat prompt and cue protocol")
	}
	for _, want := range []string{"request_get", "bing_search", "调用工具", "表情标签", "访问网页"} {
		if !strings.Contains(got, want) {
			t.Errorf("tool prompt does not mention %q", want)
		}
	}
	for _, banned := range []string{"本机文件", "运行代码", "读写"} {
		if strings.Contains(got, banned) {
			t.Errorf("tool prompt should not offer local file/code work (%q): %s", banned, got)
		}
	}
}

// fakeChatServer streams OpenAI chat/completions responses. The first request
// is answered with a tool call for request_get pointing at /data on the same
// server; the second (which must carry the tool result) with a text answer.
type fakeChatServer struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	requests []map[string]any
	dataHits int
}

func newFakeChatServer(t *testing.T) *fakeChatServer {
	t.Helper()
	f := &fakeChatServer{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("/data", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.dataHits++
		f.mu.Unlock()
		io.WriteString(w, "the secret number is 42")
	})
	mux.HandleFunc("/v1/chat/completions", f.serveChat)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeChatServer) chunk(delta map[string]any, finish any) map[string]any {
	return map[string]any{
		"id": "chatcmpl-1", "object": "chat.completion.chunk", "created": 1, "model": "fake",
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
	}
}

func (f *fakeChatServer) serveChat(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	json.Unmarshal(raw, &body)
	f.mu.Lock()
	round := len(f.requests)
	f.requests = append(f.requests, body)
	f.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	send := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	toolCalled := false
	for _, m := range body["messages"].([]any) {
		if mm, ok := m.(map[string]any); ok && mm["role"] == "tool" {
			toolCalled = true
		}
	}
	if round == 0 {
		if _, has := body["tools"]; !has {
			f.t.Errorf("first request has no tools: %v", body)
		}
		args, _ := json.Marshal(map[string]any{"url": f.srv.URL + "/data"})
		// The model reasons before it calls the tool (reasoning_content).
		send(f.chunk(map[string]any{"role": "assistant", "content": "", "reasoning_content": "I should fetch "}, nil))
		send(f.chunk(map[string]any{"reasoning_content": "the secret page."}, nil))
		send(f.chunk(map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": "call_get", "type": "function",
			"function": map[string]any{"name": "request_get", "arguments": ""},
		}}}, nil))
		send(f.chunk(map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "function": map[string]any{"arguments": string(args)},
		}}}, nil))
		send(f.chunk(map[string]any{}, "tool_calls"))
		fmt.Fprint(w, "data: [DONE]\n\n")
		return
	}
	if !toolCalled {
		f.t.Errorf("second request has no tool result message: %v", body["messages"])
	}
	send(f.chunk(map[string]any{"role": "assistant", "content": "", "reasoning_content": "The page says 42. "}, nil))
	send(f.chunk(map[string]any{"reasoning_content": "Answer in Chinese."}, nil))
	send(f.chunk(map[string]any{"content": "<happy/>答案是 "}, nil))
	send(f.chunk(map[string]any{"content": "42。"}, nil))
	send(f.chunk(map[string]any{}, "stop"))
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func TestEinoBackendReActToolLoop(t *testing.T) {
	f := newFakeChatServer(t)
	b, err := buildEinoBackend(f.srv.URL+"/v1", "fake-model", "")
	if err != nil {
		t.Fatal(err)
	}
	text, thinking, events := collectEinoStreamFull(t, b, "那个秘密数字是多少？")
	if text != "<happy/>答案是 42。" {
		t.Fatalf("text = %q, want %q", text, "<happy/>答案是 42。")
	}
	if n := countEvents(events, func(ev chatEvent) bool { return ev.Err != nil }); n != 0 {
		t.Fatalf("stream errors: %+v", events)
	}
	if !events[len(events)-1].Done {
		t.Fatalf("last event is not Done: %+v", events)
	}
	if f.dataHits != 1 {
		t.Errorf("request_get hit /data %d times, want 1", f.dataHits)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 2 {
		t.Fatalf("chat requests = %d, want 2 (tool call + final answer)", len(f.requests))
	}
	// The system message carries the persona, cue protocol and tool rules.
	first := f.requests[0]["messages"].([]any)[0].(map[string]any)
	if first["role"] != "system" || !strings.Contains(first["content"].(string), "request_get") || !strings.Contains(first["content"].(string), "表情标签") {
		t.Errorf("system message = %v", first)
	}
	foundTool := false
	for _, m := range f.requests[1]["messages"].([]any) {
		mm, _ := m.(map[string]any)
		if mm["role"] == "tool" && strings.Contains(fmt.Sprint(mm["content"]), "42") {
			foundTool = true
		}
	}
	if !foundTool {
		t.Errorf("tool result was not fed back to the model: %v", f.requests[1]["messages"])
	}

	// Thinking events: the reasoning of both model rounds plus the tool-call
	// narration, in order and separate from the answer.
	if !strings.Contains(thinking, "I should fetch the secret page.") {
		t.Errorf("thinking missing round-1 reasoning: %q", thinking)
	}
	if !strings.Contains(thinking, "正在调用 request_get · ") || !strings.Contains(thinking, "/data") {
		t.Errorf("thinking missing the tool call note: %q", thinking)
	}
	if !strings.Contains(thinking, "request_get 返回了结果 · the secret number is 42") {
		t.Errorf("thinking missing the tool result note: %q", thinking)
	}
	if !strings.Contains(thinking, "The page says 42. Answer in Chinese.") {
		t.Errorf("thinking missing round-2 reasoning: %q", thinking)
	}
	order := []string{"I should fetch", "正在调用 request_get", "request_get 返回了结果", "The page says 42.", "Answer in Chinese."}
	prev := -1
	for _, part := range order {
		i := strings.Index(thinking, part)
		if i <= prev {
			t.Errorf("thinking out of order at %q: %q", part, thinking)
		}
		prev = i
	}
	if strings.Contains(text, "I should fetch") || strings.Contains(text, "正在调用") {
		t.Errorf("thinking leaked into the answer text: %q", text)
	}
	if strings.Contains(thinking, "答案是") {
		t.Errorf("answer leaked into thinking: %q", thinking)
	}

	// The middleware recorded the call for the debug panel's Tool audit view.
	entries := b.ToolAudit().snapshot()
	if len(entries) != 1 {
		t.Fatalf("audit entries = %+v, want 1", entries)
	}
	e := entries[0]
	if e.Name != "request_get" || !strings.Contains(e.Args, "/data") || !strings.Contains(e.Result, "42") || e.Running || e.Err != "" || e.Duration < 0 {
		t.Errorf("audit entry = %+v", e)
	}
	if ok, failed, running := b.ToolAudit().counts(); ok != 1 || failed != 0 || running != 0 {
		t.Errorf("audit counts = %d/%d/%d, want 1/0/0", ok, failed, running)
	}
	if inv := b.ToolInventory(); !slices.Contains(inv, "request_get") || !slices.Contains(inv, "sequentialthinking") {
		t.Errorf("ToolInventory = %v", inv)
	}
	// Rebuilding the backend with the previous audit keeps the call history.
	b2, err := buildEinoBackendWithAudit(f.srv.URL+"/v1", "fake-model", "", b.ToolAudit())
	if err != nil {
		t.Fatal(err)
	}
	if b2.ToolAudit() != b.ToolAudit() || len(b2.ToolAudit().snapshot()) != 1 {
		t.Error("rebuilding with the previous audit did not preserve the entries")
	}
}

func countEvents(events []chatEvent, pred func(chatEvent) bool) int {
	n := 0
	for _, ev := range events {
		if pred(ev) {
			n++
		}
	}
	return n
}

// collectEinoStreamFull drains a backend stream and returns the answer text,
// the concatenated thinking text and every event.
func collectEinoStreamFull(t *testing.T, b chatBackend, prompt string) (text, thinking string, events []chatEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ch, err := b.Stream(ctx, []chatMsg{{Role: "user", Text: prompt}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var sb, th strings.Builder
	for ev := range ch {
		events = append(events, ev)
		sb.WriteString(ev.Text)
		th.WriteString(ev.Thinking)
	}
	return sb.String(), th.String(), events
}

// TestEinoBackendLiveLocalProvider runs the real ReAct agent against the
// local OpenAI-compatible provider and checks that the model calls the
// request_get tool, that the call and its result are narrated as thinking
// text, and that the answer carries the fetched page's title. Skipped when the
// provider or the internet is not reachable.
func TestEinoBackendLiveLocalProvider(t *testing.T) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(defaultLLMBase + "/models")
	if err != nil {
		t.Skip("local provider not reachable:", err)
	}
	resp.Body.Close()
	if r, err := client.Get("https://example.com/"); err != nil {
		t.Skip("internet not reachable for the request_get tool:", err)
	} else {
		r.Body.Close()
	}

	b, err := buildEinoBackend(defaultLLMBase, defaultLLMModel, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	ch, err := b.Stream(ctx, []chatMsg{{Role: "user", Text: "请用 request_get 工具访问 https://example.com/ ，然后告诉我页面标题是什么。"}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	var sb, th strings.Builder
	var streamErr error
	gotText := false
	for ev := range ch {
		if ev.Err != nil {
			streamErr = ev.Err
		}
		if ev.Thinking != "" {
			th.WriteString(ev.Thinking)
		}
		if ev.Text != "" {
			gotText = true
			sb.WriteString(ev.Text)
		}
	}
	answer := sb.String()
	thinking := th.String()
	t.Logf("thinking (%d chars): %q", len([]rune(thinking)), thinking)
	t.Logf("answer (%d chars, text events=%v): %s", len([]rune(answer)), gotText, answer)
	if streamErr != nil {
		t.Fatalf("stream error: %v", streamErr)
	}
	if !gotText {
		t.Fatal("no streamed text events")
	}
	if !strings.Contains(thinking, "正在调用 request_get") {
		t.Errorf("thinking missing the tool call note: %q", thinking)
	}
	if !strings.Contains(thinking, "request_get 返回了结果 · ") {
		t.Errorf("thinking missing the tool result note: %q", thinking)
	}
	if !strings.Contains(answer, "Example Domain") && !strings.Contains(strings.ToLower(answer), "example domain") {
		t.Errorf("answer does not mention the fetched title: %q", answer)
	}

	// Through the controller, as the UI consumes it: the tool notes end up in
	// Snapshot.Thinking, the answer stays separate and the history stores only
	// the answer.
	ctrl := newChatController(b)
	ctrl.Send("请再用 request_get 访问 https://example.com/ 一次，并告诉我页面里第一句话。")
	deadline := time.Now().Add(90 * time.Second)
	var final chatSnapshot
	for {
		sn := ctrl.Snapshot()
		if sn.Status == chatDone {
			final = sn
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("controller still busy after 90s: %+v", sn)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("controller thinking (%d chars): %q", len([]rune(final.Thinking)), final.Thinking)
	if !strings.Contains(final.Thinking, "正在调用 request_get") || !strings.Contains(final.Thinking, "request_get 返回了结果") {
		t.Errorf("controller thinking missing the tool notes: %q", final.Thinking)
	}
	if final.Answer == "" || strings.Contains(final.Answer, "正在调用") {
		t.Errorf("controller answer = %q", final.Answer)
	}
	if hist := ctrl.History(); len(hist) != 2 || hist[1].Text != final.Answer {
		t.Errorf("history = %+v, want the answer only", hist)
	}
}
