package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.uber.org/zap"
)

// Chat plumbing for the lyric UI. A backend streams an assistant answer as
// text deltas; the demo backend answers locally, the ADK backend talks to an
// ADK api server (POST /run_sse, SSE events carrying content.parts[].text).

type chatMsg struct {
	Role string
	Text string
}

type chatEvent struct {
	Text string
	// Thinking carries the model's reasoning text (OpenAI-style
	// reasoning_content, ADK thought parts) and the Eino backend's tool-call
	// notes. It is shown rolling in the lyric column while there is no answer
	// text yet, and is never part of the answer or the chat history.
	Thinking string
	Done     bool
	Err      error
}

type chatBackend interface {
	Name() string
	Stream(ctx context.Context, msgs []chatMsg) (<-chan chatEvent, error)
}

// ---------- demo backend ----------

// demoBackend is driven by simulated time from ChatApp.Update (Tick) so the
// frames are deterministic: one clock paces both the stream and the lyrics.
type demoBackend struct {
	mu     sync.Mutex
	ch     chan chatEvent
	runes  []rune
	idx    int
	sim    float64 // simulated ms
	nextAt float64 // sim ms of the next event
	active bool

	// The demo "thinks" out loud first: its thinking text rolls through the
	// lyric column during demoThinkMs, then the answer starts.
	think     []rune
	thinkIdx  int
	thinkAt   float64 // sim ms of the next thinking chunk
	thinkStep float64 // sim ms between thinking chunks
}

func (b *demoBackend) Name() string { return "demo" }

func (b *demoBackend) reply(prompt string) string {
	zh := strings.ContainsAny(prompt, "的一是不了人我在有他这中大来上国个到说们为子和你地出道也时年")
	switch {
	case zh && strings.Contains(prompt, "你好"):
		return "<happy/>你好！我是" + appNameZH + "，一个住在屏幕里的小家伙。\n<excited/>你问我答，我会把回答像歌词一样一句一句唱出来，<curious/>高亮扫过的部分就是我已经说出口的话。\n<playful/>试试问我别的吧，比如今天适合做点什么？<bounce/>"
	case zh:
		return "<thinking/>好问题。我把它拆成三步来想：<working/>先看清问题在问什么，再找出最关键的那一点，<proud/>最后用最短的话把它说清楚。\n<happy/>这就是我的回答，剩下的交给时间慢慢滚动。<spin/>"
	default:
		return "<happy/>Hi! I'm " + appNameEN + ", a small animated face that lives on your screen.\n<excited/>I answer in real time, and the lyrics roll across the wall as I speak, <curious/>one highlighted word at a time.\n<playful/>Ask me anything and watch the lines blur away as the next one takes the spotlight.<burst/>"
	}
}

// demoThinkMs is the pause before the demo reply starts streaming; the demo
// thinking text streams during it.
const demoThinkMs = 1500

// demoThinkStepMs is the pacing of the demo thinking chunks.
const demoThinkStepMs = 24

// demoThinking is the reasoning text the offline demo backend streams before
// its answer, so the thinking lyrics can be seen without a model.
func demoThinking(prompt string) string {
	zh := strings.ContainsAny(prompt, "的一是不了人我在有他这中大来上国个到说们为子和你地出道也时年")
	switch {
	case zh && strings.Contains(prompt, "你好"):
		return "嗯，对方在跟我打招呼。\n先热情地回应一下，\n再介绍我是谁、\n说话会像歌词一样滚动。\n好，可以开口了。"
	case zh:
		return "让我先想一想这个问题。\n把它拆开来看，最关键的是哪一点？\n想清楚了，\n用最短的话把它说清楚就好。"
	default:
		return "Hmm, let me think about this.\nWhat is the question really asking?\nFind the one point that matters most,\nthen say it as simply as I can."
	}
}

func (b *demoBackend) Stream(_ context.Context, msgs []chatMsg) (<-chan chatEvent, error) {
	prompt := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			prompt = msgs[i].Text
			break
		}
	}
	b.mu.Lock()
	if b.ch != nil {
		close(b.ch)
	}
	ch := make(chan chatEvent, 1024)
	b.ch = ch
	b.runes = []rune(b.reply(prompt))
	b.idx = 0
	b.nextAt = b.sim + demoThinkMs
	b.think = []rune(demoThinking(prompt))
	b.thinkIdx = 0
	b.thinkAt = b.sim + 80
	b.thinkStep = demoThinkStepMs
	b.active = true
	b.mu.Unlock()
	return ch, nil
}

// Tick advances the demo stream by dtMs of simulated time.
func (b *demoBackend) Tick(dtMs float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.active || b.ch == nil {
		return
	}
	b.sim += dtMs
	for b.thinkIdx < len(b.think) && b.sim >= b.thinkAt {
		n := 2
		if b.think[b.thinkIdx] == '\n' {
			n = 1
		}
		if b.thinkIdx+n > len(b.think) {
			n = len(b.think) - b.thinkIdx
		}
		b.ch <- chatEvent{Thinking: string(b.think[b.thinkIdx : b.thinkIdx+n])}
		b.thinkIdx += n
		b.thinkAt += b.thinkStep
	}
	for b.active && b.sim >= b.nextAt {
		if b.idx >= len(b.runes) {
			b.ch <- chatEvent{Done: true}
			b.active = false
			return
		}
		n := 2
		if b.runes[b.idx] == '\n' {
			n = 1
		}
		if b.idx+n > len(b.runes) {
			n = len(b.runes) - b.idx
		}
		b.ch <- chatEvent{Text: string(b.runes[b.idx : b.idx+n])}
		last := b.runes[b.idx+n-1]
		b.idx += n
		b.nextAt += 26
		if last == '\n' {
			b.nextAt += 214 // 240ms total after a paragraph break
		}
	}
}

// ---------- ADK backend ----------

type adkBackend struct {
	base    string
	app     string
	user    string
	session string
	client  *http.Client

	mu      sync.Mutex
	ensured bool
}

func newADKBackend(base, app, user, session string) *adkBackend {
	return &adkBackend{
		base:    strings.TrimRight(base, "/"),
		app:     app,
		user:    user,
		session: session,
		client:  &http.Client{Timeout: 0},
	}
}

func (b *adkBackend) Name() string { return "adk:" + b.base }

func (b *adkBackend) ensureSession(ctx context.Context) {
	b.mu.Lock()
	if b.ensured {
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	url := fmt.Sprintf("%s/apps/%s/users/%s/sessions/%s", b.base, b.app, b.user, b.session)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	b.mu.Lock()
	b.ensured = true
	b.mu.Unlock()
}

type adkPart struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought"` // Gemini-style thinking part
}

type adkContent struct {
	Role  string    `json:"role"`
	Parts []adkPart `json:"parts"`
}

type adkEvent struct {
	Author       string      `json:"author"`
	Content      *adkContent `json:"content"`
	Partial      *bool       `json:"partial"`
	TurnComplete *bool       `json:"turnComplete"`
	ErrorCode    string      `json:"errorCode"`
	ErrorMessage string      `json:"errorMessage"`
}

func (e *adkEvent) text() string {
	if e.Content == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range e.Content.Parts {
		if !p.Thought {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// thought returns the event's thinking parts (shown as thinking lyrics).
func (e *adkEvent) thought() string {
	if e.Content == nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range e.Content.Parts {
		if p.Thought {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func (b *adkBackend) Stream(ctx context.Context, msgs []chatMsg) (<-chan chatEvent, error) {
	last := ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			last = msgs[i].Text
			break
		}
	}
	b.ensureSession(ctx)
	payload := map[string]any{
		"app_name":    b.app,
		"user_id":     b.user,
		"session_id":  b.session,
		"new_message": map[string]any{"role": "user", "parts": []map[string]any{{"text": last}}},
		"streaming":   true,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+"/run_sse", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		return nil, fmt.Errorf("adk %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	ch := make(chan chatEvent, 64)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		emitEv := func(ev chatEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		process := func(ev *adkEvent, acc, accT *string) (done bool) {
			if ev.ErrorCode != "" || ev.ErrorMessage != "" {
				select {
				case ch <- chatEvent{Err: fmt.Errorf("%s: %s", ev.ErrorCode, ev.ErrorMessage)}:
				case <-ctx.Done():
				}
				return true
			}
			if ev.Author == "user" || (ev.Content != nil && ev.Content.Role == "user") {
				return false
			}
			partial := ev.Partial != nil && *ev.Partial
			// feed emits the new part of an accumulated text: ADK streaming
			// events carry the accumulated text of the turn so far.
			feed := func(t string, acc *string, thinking bool) bool {
				if t == "" {
					return true
				}
				delta := ""
				switch {
				case strings.HasPrefix(t, *acc):
					delta = t[len(*acc):]
				case partial:
					delta = t
				default:
					// final event with a fresh text: emit what is not shown yet
					delta = t
				}
				*acc = t
				if delta == "" {
					return true
				}
				if thinking {
					return emitEv(chatEvent{Thinking: delta})
				}
				return emitEv(chatEvent{Text: delta})
			}
			if !feed(ev.thought(), accT, true) {
				return true
			}
			if !feed(ev.text(), acc, false) {
				return true
			}
			if ev.TurnComplete != nil && *ev.TurnComplete {
				select {
				case ch <- chatEvent{Done: true}:
				case <-ctx.Done():
				}
				return true
			}
			return false
		}
		ct := resp.Header.Get("Content-Type")
		if strings.Contains(ct, "text/event-stream") {
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			acc, accT := "", ""
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if data == "" || data == "[DONE]" {
					continue
				}
				var ev adkEvent
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					continue
				}
				if process(&ev, &acc, &accT) {
					return
				}
			}
			if ctx.Err() == nil {
				select {
				case ch <- chatEvent{Done: true}:
				case <-ctx.Done():
				}
			}
			return
		}
		// non-streaming JSON fallback
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		acc, accT := "", ""
		var evs []adkEvent
		if err := json.Unmarshal(raw, &evs); err == nil {
			for i := range evs {
				if process(&evs[i], &acc, &accT) {
					return
				}
			}
		} else {
			var ev adkEvent
			if err := json.Unmarshal(raw, &ev); err == nil {
				if process(&ev, &acc, &accT) {
					return
				}
			} else {
				select {
				case ch <- chatEvent{Err: fmt.Errorf("adk: unexpected response: %.200s", string(raw))}:
				case <-ctx.Done():
				}
				return
			}
		}
		select {
		case ch <- chatEvent{Done: true}:
		case <-ctx.Done():
		}
	}()
	return ch, nil
}

// ---------- OpenAI-compatible backend ----------

// chatSystemPrompt holds the content rules (short plain prose in the user's
// language, since the lyric player has no Markdown styling) and the expression
// protocol of cues.go: the model picks the character's state with inline tags
// in its answer.
var chatSystemPrompt = func() string {
	var sb strings.Builder
	sb.WriteString("你是" + appNameZH + "（" + appNameEN + "），一个住在聊天窗口里的小家伙。用用户提问的语言自然回答，一般 3 到 5 句话。只输出纯文本，不要使用 Markdown 标记、列表符号、代码块或表情符号。\n")
	sb.WriteString("你的眼睛和表情全靠你自己控制：在正文里写自闭合标签 <emo name=\"状态\"/> 或简写 <状态/>，客户端朗读到标签后面的文字时就会把表情切换成这个状态。\n")
	sb.WriteString("可用状态：")
	for i, s := range cueStates {
		if i > 0 {
			sb.WriteString("，")
		}
		sb.WriteString(s + " " + cueGloss[s])
	}
	sb.WriteString("。\n")
	sb.WriteString("动作标签：<spin/> 转一圈，<bounce/> 跳一下，<burst/> 撒一把彩带。\n")
	sb.WriteString("规则：\n")
	sb.WriteString("1. 每一句话的开头都必须放一个状态标签，一句都不能省；不要整段回答只用一个表情。相邻两句话的状态必须不同，要跟着那句话的内容和情绪换：讲事实用 working 或 thinking，提问用 curious，开心用 happy 或 laughing，得意用 proud，害羞用 shy，惊讶用 surprised，俏皮用 playful，安慰用 listening，激动用 excited 或 celebrate，难过用 sad，等等。\n")
	sb.WriteString("2. 同一句话里情绪明显转折时，在转折处（逗号或连词前）再插一个状态标签。\n")
	sb.WriteString("3. 回答里用一到两个动作标签，放在最合适的那句话前面或整段结尾。\n")
	sb.WriteString("4. 标签只用上面两种写法，标签之外不要写尖括号。\n")
	sb.WriteString("示例：<curious/>你想知道今天适合做什么？<thinking/>我先看看天气和你的空闲时间。<happy/>晴天就出门走走，阴天窝着读点书也不错。<playful/>要不要我帮你排个小计划？<bounce/>")
	return sb.String()
}()

type openAIBackend struct {
	base   string // e.g. http://127.0.0.1:8001/v1
	model  string
	key    string
	client *http.Client
}

// defaultLLMBase and defaultLLMModel point at the local OpenAI-compatible
// provider the chat UI talks to unless a flag or the runtime panel overrides it.
const (
	defaultLLMBase  = "http://127.0.0.1:8001/v1"
	defaultLLMModel = "deepseek-v4.1-flash"
)

// normalizeLLMBase trims the URL and fills in the conventional "/v1" path when
// only a host was typed, e.g. "127.0.0.1:8001" becomes "http://127.0.0.1:8001/v1".
func normalizeLLMBase(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return strings.TrimRight(s, "/")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	u.RawQuery, u.Fragment = "", ""
	return u.String()
}

// fetchModels lists the model ids served at {base}/models (OpenAI list format).
func fetchModels(ctx context.Context, client *http.Client, base, key string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("models %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("models: unexpected response: %.120s", string(raw))
	}
	seen := map[string]bool{}
	var ids []string
	for _, m := range list.Data {
		id := strings.TrimSpace(m.ID)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, errors.New("models: provider listed no models")
	}
	return ids, nil
}

func newOpenAIBackend(base, model, key string) *openAIBackend {
	return &openAIBackend{
		base:   normalizeLLMBase(base),
		model:  model,
		key:    key,
		client: &http.Client{},
	}
}

func (b *openAIBackend) Name() string { return "llm:" + b.model }

type openAIEvent struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (b *openAIBackend) Stream(ctx context.Context, msgs []chatMsg) (<-chan chatEvent, error) {
	chat := make([]map[string]string, 0, len(msgs)+1)
	chat = append(chat, map[string]string{"role": "system", "content": chatSystemPrompt})
	for _, m := range msgs {
		chat = append(chat, map[string]string{"role": m.Role, "content": m.Text})
	}
	payload, _ := json.Marshal(map[string]any{"model": b.model, "stream": true, "messages": chat})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if b.key != "" {
		req.Header.Set("Authorization", "Bearer "+b.key)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		return nil, fmt.Errorf("llm %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	ch := make(chan chatEvent, 256)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		emit := func(ev chatEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			// SSE: each data line is a chat.completion.chunk; delta.content is
			// the new text and delta.reasoning_content is the model's thinking,
			// which rolls in the lyric column until the answer starts. Role-only
			// chunks carry nothing to show and are skipped.
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if data == "" || data == "[DONE]" {
					if data == "[DONE]" {
						break
					}
					continue
				}
				var ev openAIEvent
				if json.Unmarshal([]byte(data), &ev) != nil {
					continue
				}
				if ev.Error != nil {
					emit(chatEvent{Err: fmt.Errorf("llm: %s", ev.Error.Message)})
					return
				}
				for _, c := range ev.Choices {
					if c.Delta.ReasoningContent != "" && !emit(chatEvent{Thinking: c.Delta.ReasoningContent}) {
						return
					}
					if c.Delta.Content != "" && !emit(chatEvent{Text: c.Delta.Content}) {
						return
					}
				}
			}
			if ctx.Err() == nil {
				emit(chatEvent{Done: true})
			}
			return
		}
		// non-streaming fallback
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
		var full struct {
			Choices []struct {
				Message struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
				} `json:"message"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &full); err != nil {
			emit(chatEvent{Err: fmt.Errorf("llm: unexpected response: %.200s", string(raw))})
			return
		}
		if full.Error != nil {
			emit(chatEvent{Err: fmt.Errorf("llm: %s", full.Error.Message)})
			return
		}
		for _, c := range full.Choices {
			if c.Message.ReasoningContent != "" && !emit(chatEvent{Thinking: c.Message.ReasoningContent}) {
				return
			}
			if c.Message.Content != "" && !emit(chatEvent{Text: c.Message.Content}) {
				return
			}
		}
		emit(chatEvent{Done: true})
	}()
	return ch, nil
}

// ---------- controller ----------

type chatStatus int

const (
	chatIdle chatStatus = iota
	chatWaiting
	chatStreaming
	chatDone
)

type chatSnapshot struct {
	Status   chatStatus
	Answer   string
	Thinking string // reasoning / tool-call narration of the current turn
	Err      error
	Gen      int // increments on every Send; lets the UI reset its view
	DoneTime time.Time
}

type chatController struct {
	backend chatBackend

	mu       sync.Mutex
	hist     []chatMsg
	status   chatStatus
	answer   strings.Builder
	thinking strings.Builder
	err      error
	gen      int
	doneAt   time.Time
	cancel   context.CancelFunc
}

func newChatController(b chatBackend) *chatController {
	return &chatController{backend: b}
}

func (c *chatController) BackendName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.backend.Name()
}

// ToolAudit returns the tool-call audit log of the current backend, or nil
// when the backend has no tools (plain chat, demo, ADK). The debug panel's
// Tool audit section reads it.
func (c *chatController) ToolAudit() *toolAudit {
	c.mu.Lock()
	b := c.backend
	c.mu.Unlock()
	if t, ok := b.(interface{ ToolAudit() *toolAudit }); ok {
		return t.ToolAudit()
	}
	return nil
}

// ToolInventory returns the tool names the current backend registered, or nil
// when it has no tools.
func (c *chatController) ToolInventory() []string {
	c.mu.Lock()
	b := c.backend
	c.mu.Unlock()
	if t, ok := b.(interface{ ToolInventory() []string }); ok {
		return t.ToolInventory()
	}
	return nil
}

// SetBackend swaps the backend for every following Send. An answer still in
// flight is cancelled and dropped; the conversation history is kept so the
// next model continues from the same context.
func (c *chatController) SetBackend(b chatBackend) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	c.backend = b
	logger.Info("chat: backend switched", zap.String("backend", b.Name()))
	if c.status != chatWaiting && c.status != chatStreaming {
		return // nothing in flight: the view and history stay as they are
	}
	c.gen++
	c.status = chatIdle
	c.answer.Reset()
	c.thinking.Reset()
	c.err = nil
}

// History returns a copy of the conversation sent to backends so far.
func (c *chatController) History() []chatMsg {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]chatMsg(nil), c.hist...)
}

// EditMessage replaces the text of history[i], keeping its role. The change
// applies to the next prompt. It returns false for a bad index or blank text.
func (c *chatController) EditMessage(i int, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if i < 0 || i >= len(c.hist) {
		return false
	}
	c.hist[i].Text = text
	logger.Info("context: message edited", zap.Int("index", i), zap.Int("runes", utf8.RuneCountInString(text)))
	return true
}

// DeleteMessage removes history[i]; the next prompt sees the rest.
func (c *chatController) DeleteMessage(i int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i < 0 || i >= len(c.hist) {
		return false
	}
	c.hist = append(c.hist[:i], c.hist[i+1:]...)
	logger.Info("context: message deleted", zap.Int("index", i), zap.Int("left", len(c.hist)))
	return true
}

// DeleteLastMessage removes the newest history message, if any.
func (c *chatController) DeleteLastMessage() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.hist) == 0 {
		return false
	}
	c.hist = c.hist[:len(c.hist)-1]
	logger.Info("context: last message deleted", zap.Int("left", len(c.hist)))
	return true
}

// ClearHistory empties the conversation history. An answer still in flight
// is cancelled and dropped, as with SetBackend.
func (c *chatController) ClearHistory() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	c.hist = nil
	cancelled := c.status == chatWaiting || c.status == chatStreaming
	if cancelled {
		c.gen++
		c.status = chatIdle
		c.answer.Reset()
		c.thinking.Reset()
		c.err = nil
	}
	logger.Info("context: history cleared", zap.Bool("cancelled_stream", cancelled))
}

func (c *chatController) Send(prompt string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.hist = append(c.hist, chatMsg{Role: "user", Text: prompt})
	c.status = chatWaiting
	c.answer.Reset()
	c.thinking.Reset()
	c.err = nil
	c.gen++
	gen := c.gen
	backend := c.backend
	hist := append([]chatMsg(nil), c.hist...)
	backendName := backend.Name()
	c.mu.Unlock()

	logger.Info("chat: send",
		zap.String("backend", backendName), zap.Int("history", len(hist)),
		zap.String("prompt", contextPreview(prompt, 400)))
	start := time.Now()

	go func() {
		ch, err := backend.Stream(ctx, hist)
		if err != nil {
			logger.Error("chat: stream failed", zap.String("backend", backendName), zap.Duration("took", time.Since(start)), zap.Error(err))
			c.mu.Lock()
			if c.gen == gen {
				c.err = err
				c.status = chatDone
				c.doneAt = time.Now()
			}
			c.mu.Unlock()
			return
		}
		gotText := false
		for ev := range ch {
			c.mu.Lock()
			if c.gen != gen {
				c.mu.Unlock()
				return
			}
			if ev.Err != nil {
				c.err = ev.Err
			}
			if ev.Thinking != "" {
				// Leading line breaks of the first thinking chunk (the Eino
				// tool notes start with one) would open an empty lyric line.
				if c.thinking.Len() == 0 {
					ev.Thinking = strings.TrimLeft(ev.Thinking, "\r\n")
				}
				c.thinking.WriteString(ev.Thinking)
			}
			if ev.Text != "" {
				c.answer.WriteString(ev.Text)
				if !gotText {
					gotText = true
				}
				c.status = chatStreaming
			}
			if ev.Done || ev.Err != nil {
				answer := c.answer.String()
				c.hist = append(c.hist, chatMsg{Role: "assistant", Text: answer})
				c.status = chatDone
				c.doneAt = time.Now()
				c.mu.Unlock()
				logChatDone(backendName, start, answer, ev.Err)
				return
			}
			c.mu.Unlock()
		}
		c.mu.Lock()
		if c.gen == gen && c.status != chatDone {
			if gotText {
				c.hist = append(c.hist, chatMsg{Role: "assistant", Text: c.answer.String()})
			} else if c.err == nil {
				c.err = errors.New("empty reply")
			}
			c.status = chatDone
			c.doneAt = time.Now()
			c.mu.Unlock()
			logChatDone(backendName, start, c.answer.String(), c.err)
			return
		}
		c.mu.Unlock()
	}()
}

// logChatDone writes the end of a chat turn to the zap log.
func logChatDone(backend string, start time.Time, answer string, err error) {
	fields := []zap.Field{
		zap.String("backend", backend),
		zap.Duration("took", time.Since(start)),
		zap.Int("runes", utf8.RuneCountInString(answer)),
		zap.String("answer", contextPreview(answer, 400)),
	}
	if err != nil {
		logger.Warn("chat: done with error", append(fields, zap.Error(err))...)
	} else {
		logger.Info("chat: done", fields...)
	}
}

func (c *chatController) Snapshot() chatSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return chatSnapshot{
		Status:   c.status,
		Answer:   c.answer.String(),
		Thinking: c.thinking.String(),
		Err:      c.err,
		Gen:      c.gen,
		DoneTime: c.doneAt,
	}
}
