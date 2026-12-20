package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBackend is a chatBackend whose replies are canned; block makes it wait
// for cancellation so a swap can be observed while it is mid-answer.
type fakeBackend struct {
	name     string
	reply    string
	thinking string // optional thinking text emitted before the reply
	block    bool
	started  chan struct{}
	once     sync.Once

	mu       sync.Mutex
	calls    int
	lastMsgs []chatMsg
}

func (f *fakeBackend) Name() string { return f.name }

func (f *fakeBackend) Stream(ctx context.Context, msgs []chatMsg) (<-chan chatEvent, error) {
	f.mu.Lock()
	f.calls++
	f.lastMsgs = append([]chatMsg(nil), msgs...)
	f.mu.Unlock()
	if f.started != nil {
		f.once.Do(func() { close(f.started) })
	}
	ch := make(chan chatEvent, 4)
	if f.block {
		go func() {
			<-ctx.Done()
			close(ch)
		}()
		return ch, nil
	}
	if f.thinking != "" {
		ch <- chatEvent{Thinking: f.thinking}
	}
	ch <- chatEvent{Text: f.reply}
	ch <- chatEvent{Done: true}
	close(ch)
	return ch, nil
}

func (f *fakeBackend) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func waitChat(t *testing.T, c *chatController, want chatStatus) chatSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := c.Snapshot()
		if s.Status == want {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("controller status = %v, want %v (answer %q)", s.Status, want, s.Answer)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestControllerSwapsBackendAtRuntime cancels an in-flight answer, routes the
// next prompt to the new backend and keeps the conversation history.
func TestControllerSwapsBackendAtRuntime(t *testing.T) {
	first := &fakeBackend{name: "A", block: true, started: make(chan struct{})}
	second := &fakeBackend{name: "B", reply: "<happy/>from B"}
	c := newChatController(first)

	c.Send("first question")
	select {
	case <-first.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first backend never started streaming")
	}
	if got := c.BackendName(); got != "A" {
		t.Fatalf("BackendName = %q, want A", got)
	}

	c.SetBackend(second)
	if got := c.BackendName(); got != "B" {
		t.Fatalf("BackendName after swap = %q, want B", got)
	}
	s := c.Snapshot()
	if s.Status != chatIdle || s.Answer != "" || s.Err != nil {
		t.Fatalf("after swap: status=%v answer=%q err=%v, want idle/empty/nil", s.Status, s.Answer, s.Err)
	}

	c.Send("second question")
	s = waitChat(t, c, chatDone)
	if s.Err != nil {
		t.Fatalf("second answer failed: %v", s.Err)
	}
	if s.Answer != "<happy/>from B" {
		t.Fatalf("answer = %q, want the new backend's reply", s.Answer)
	}
	if first.Calls() != 1 || second.Calls() != 1 {
		t.Fatalf("calls: first=%d second=%d, want 1 and 1", first.Calls(), second.Calls())
	}
	second.mu.Lock()
	sent := second.lastMsgs
	second.mu.Unlock()
	if len(sent) != 2 || sent[0].Text != "first question" || sent[1].Text != "second question" {
		t.Fatalf("second backend got messages %+v, want the kept history", sent)
	}
	hist := c.History()
	if len(hist) != 3 || hist[0].Role != "user" || hist[2].Role != "assistant" || hist[2].Text != "<happy/>from B" {
		t.Fatalf("history = %+v, want user, user, assistant(B)", hist)
	}

	// Swapping while idle must not reset the view.
	gen := c.Snapshot().Gen
	c.SetBackend(&fakeBackend{name: "C"})
	if s := c.Snapshot(); s.Gen != gen || s.Status != chatDone || s.Answer != "<happy/>from B" {
		t.Fatalf("idle swap disturbed the view: %+v (gen was %d)", s, gen)
	}
	if got := c.BackendName(); got != "C" {
		t.Fatalf("BackendName = %q, want C", got)
	}
}

func TestBuildLLMBackend(t *testing.T) {
	b, err := buildLLMBackend(" 127.0.0.1:8001 ", " deepseek-v4.1-flash ", " k ")
	if err != nil {
		t.Fatal(err)
	}
	if b.base != "http://127.0.0.1:8001/v1" {
		t.Errorf("base = %q, want http://127.0.0.1:8001/v1", b.base)
	}
	if b.model != "deepseek-v4.1-flash" || b.key != "k" {
		t.Errorf("model=%q key=%q, want trimmed values", b.model, b.key)
	}
	if b.Name() != "llm:deepseek-v4.1-flash" {
		t.Errorf("Name = %q", b.Name())
	}
	if _, err := buildLLMBackend("   ", "m", ""); err == nil || !strings.Contains(err.Error(), "Base URL") {
		t.Errorf("empty base error = %v", err)
	}
	if _, err := buildLLMBackend("http://x/v1", "  ", ""); err == nil || !strings.Contains(err.Error(), "Model") {
		t.Errorf("empty model error = %v", err)
	}
}

// TestDefaultProviderIsLocal8001 pins the out-of-the-box backend.
func TestDefaultProviderIsLocal8001(t *testing.T) {
	if defaultLLMBase != "http://127.0.0.1:8001/v1" {
		t.Fatalf("defaultLLMBase = %q", defaultLLMBase)
	}
	if normalizeLLMBase(defaultLLMBase) != defaultLLMBase {
		t.Fatalf("default base is not in normalized form")
	}
	b := newOpenAIBackend(defaultLLMBase, defaultLLMModel, "")
	if b.Name() != "llm:"+defaultLLMModel || b.base != defaultLLMBase || !strings.HasPrefix(b.base, "http://127.0.0.1:8001") {
		t.Fatalf("default backend = %+v", b)
	}
}

func TestFetchModels(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1/models":
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"deepseek-v4.1-flash"},{"id":"qwen3.8-flash"},{"id":"deepseek-v4.1-flash"},{"id":""}]}`))
		case "/v1/broken/models":
			http.Error(w, "boom", http.StatusInternalServerError)
		case "/v1/empty/models":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ids, err := fetchModels(context.Background(), srv.Client(), srv.URL+"/v1", "tok")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/models" || gotAuth != "Bearer tok" {
		t.Errorf("request path=%q auth=%q", gotPath, gotAuth)
	}
	if strings.Join(ids, ",") != "deepseek-v4.1-flash,qwen3.8-flash" {
		t.Errorf("ids = %v, want deduplicated server order", ids)
	}
	if _, err := fetchModels(context.Background(), srv.Client(), srv.URL+"/v1/broken", ""); err == nil {
		t.Error("want an error for HTTP 500")
	}
	if _, err := fetchModels(context.Background(), srv.Client(), srv.URL+"/v1/empty", ""); err == nil {
		t.Error("want an error for an empty model list")
	}
}

// TestFetchModelsLiveLocalProvider checks the real 8001 provider lists the default model.
func TestFetchModelsLiveLocalProvider(t *testing.T) {
	probe := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := probe.Get(defaultLLMBase + "/models")
	if err != nil {
		t.Skipf("local provider not reachable: %v", err)
	}
	resp.Body.Close()
	ids, err := fetchModels(context.Background(), &http.Client{Timeout: 5 * time.Second}, defaultLLMBase, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range ids {
		if id == defaultLLMModel {
			found = true
		}
	}
	t.Logf("local provider models: %v", ids)
	if !found {
		t.Errorf("default model %q not listed in %v", defaultLLMModel, ids)
	}
}

func TestStatusLineStaysOnOneRow(t *testing.T) {
	p := newLLMPanel("", "", "", true)
	if got := p.statusLine(); got != "Ready" {
		t.Errorf("empty status = %q, want Ready", got)
	}
	long := "Models failed: " + strings.Repeat("connectex: no connection ", 6)
	p.status = long
	if got := p.statusLine(); len([]rune(got)) != 52 || !strings.HasSuffix(got, "...") {
		t.Errorf("long status = %q (%d runes), want 52 runes ending in ...", got, len([]rune(got)))
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	dead := srv.URL + "/v1"
	srv.Close()
	_, err := fetchModels(context.Background(), &http.Client{Timeout: 2 * time.Second}, dead, "")
	if err == nil {
		t.Fatal("want a transport error for a closed server")
	}
	if msg := compactErr(err); strings.HasPrefix(msg, "Get ") || msg == "" {
		t.Errorf("compactErr = %q, want the net/http wrapper dropped", msg)
	}
}

func TestPickModelAndSyncSel(t *testing.T) {
	p := newLLMPanel("http://127.0.0.1:8001/v1", "deepseek-v4.1-flash", "", true)
	p.models = []string{"hy4-flash", "deepseek-v4.1-flash", "qwen3.8-flash"}
	p.syncSel()
	if p.sel != 1 {
		t.Fatalf("syncSel picked %d, want 1", p.sel)
	}
	p.pickModel(2)
	if p.sel != 2 || p.model != "qwen3.8-flash" {
		t.Fatalf("pickModel(2): sel=%d model=%q", p.sel, p.model)
	}
	p.pickModel(9) // out of range: ignored
	if p.sel != 2 || p.model != "qwen3.8-flash" {
		t.Fatalf("out-of-range pick changed sel=%d model=%q", p.sel, p.model)
	}
	// typing a model by hand keeps the dropdown on the matching preset, or leaves it alone
	p.model = "hy4-flash"
	p.syncSel()
	if p.sel != 0 {
		t.Fatalf("syncSel after typing = %d, want 0", p.sel)
	}
	p.model = "custom-model"
	p.syncSel()
	if p.sel != 0 {
		t.Fatalf("syncSel for unknown model changed sel to %d", p.sel)
	}
}

func TestPollModels(t *testing.T) {
	p := newLLMPanel("127.0.0.1:8001", "qwen3.8-flash", "", true)
	a := &ChatApp{ui: p}
	base := normalizeLLMBase(a.ui.base)
	a.ui.fetching = true
	a.ui.results <- modelsResult{base: base, models: []string{"deepseek-v4.1-flash", "qwen3.8-flash"}}
	a.pollModels()
	if a.ui.fetching || a.ui.modelsBase != base {
		t.Fatalf("fetching=%v modelsBase=%q", a.ui.fetching, a.ui.modelsBase)
	}
	if strings.Join(a.ui.models, ",") != "deepseek-v4.1-flash,qwen3.8-flash" || a.ui.sel != 1 {
		t.Fatalf("models=%v sel=%d, want list with qwen3.8-flash selected", a.ui.models, a.ui.sel)
	}
	if !strings.Contains(a.ui.status, "Connected") || !strings.Contains(a.ui.status, "2") {
		t.Fatalf("status = %q", a.ui.status)
	}

	// a result for a URL that is no longer in the draft is ignored
	a.ui.results <- modelsResult{base: "http://elsewhere/v1", models: []string{"x"}}
	a.pollModels()
	if strings.Join(a.ui.models, ",") != "deepseek-v4.1-flash,qwen3.8-flash" {
		t.Fatalf("stale result replaced the list: %v", a.ui.models)
	}

	// a failure for a different host drops the list that belonged to the old host
	a.ui.base = "http://127.0.0.1:9/v1"
	a.ui.results <- modelsResult{base: "http://127.0.0.1:9/v1", err: fmt.Errorf("connection refused")}
	a.pollModels()
	if len(a.ui.models) != 0 || !strings.Contains(a.ui.status, "connection refused") {
		t.Fatalf("models=%v status=%q, want cleared list and the error", a.ui.models, a.ui.status)
	}
}

// TestApplyLLMSwitchesEndpoint drives the panel's Apply path: the controller
// moves off the old backend onto an OpenAI-compatible server built from the
// draft, and the following prompt reaches that server with the drafted key.
func TestApplyLLMSwitchesEndpoint(t *testing.T) {
	var mu sync.Mutex
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"<happy/>hi\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" there\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	geo := loadGeo()
	old := &fakeBackend{name: "old"}
	a := &ChatApp{
		ctrl: newChatController(old),
		bot:  NewCharacter(geo, CharOpts{Shape: "blob", Color: "black", Mode: "hold", LoginWrap: true, Seed: 42}),
		ui:   newLLMPanel(" "+srv.URL+" ", " test-model ", " secret ", true),
	}
	a.ui.models = []string{"test-model", "other"}
	a.ui.modelsBase = normalizeLLMBase(a.ui.base)

	// drafting a broken endpoint reports why and leaves the backend alone
	a.ui.model = "   "
	a.applyLLM()
	if !strings.Contains(a.ui.status, "Apply failed") || a.ctrl.BackendName() != "old" {
		t.Fatalf("empty model: status=%q backend=%q", a.ui.status, a.ctrl.BackendName())
	}
	a.ui.model = " test-model "

	a.applyLLM()
	if got := a.ctrl.BackendName(); got != "llm:test-model" {
		t.Fatalf("backend = %q, want llm:test-model (status %q)", got, a.ui.status)
	}
	if a.ui.base != srv.URL+"/v1" || a.ui.model != "test-model" {
		t.Fatalf("draft normalized to base=%q model=%q", a.ui.base, a.ui.model)
	}
	if a.ui.sel != 0 || !strings.Contains(a.ui.status, "Switched to llm:test-model") {
		t.Fatalf("sel=%d status=%q", a.ui.sel, a.ui.status)
	}

	a.ctrl.Send("hello")
	s := waitChat(t, a.ctrl, chatDone)
	if s.Err != nil || s.Answer != "<happy/>hi there" {
		t.Fatalf("answer through new endpoint: %q err=%v", s.Answer, s.Err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer secret" {
		t.Errorf("request path=%q auth=%q", gotPath, gotAuth)
	}
	if gotBody["model"] != "test-model" || gotBody["stream"] != true {
		t.Errorf("request body model=%v stream=%v", gotBody["model"], gotBody["stream"])
	}
	if old.Calls() != 0 {
		t.Errorf("old backend was called %d times after the switch", old.Calls())
	}
}
