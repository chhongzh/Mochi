package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino-ext/components/tool/httprequest"
	"github.com/cloudwego/eino-ext/components/tool/sequentialthinking"
	"github.com/cloudwego/eino-ext/components/tool/wikipedia"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/flow/agent/react"
	"github.com/cloudwego/eino/schema"
	"go.uber.org/zap"
)

// einoBackend runs the chat through CloudWeGo Eino (github.com/cloudwego/eino):
// a ReAct agent over an OpenAI-compatible chat model using the network tools
// from einoTools. There are deliberately no file or command tools: the agent
// can reach the network on the user's behalf but cannot read or write files or
// run code on this machine. Everything runs in the Mochi process, and every
// tool call goes through toolAuditMiddleware.
type einoBackend struct {
	base, model, key string
	agent            *react.Agent
	toolNames        []string
	audit            *toolAudit

	// think is the running stream's thinking sink (see Stream); thinkGen
	// identifies which Stream installed it so a finishing stream never clears
	// a newer one's sink.
	thinkMu  sync.Mutex
	thinkGen int
	think    func(string)

	// fails counts consecutive tool failures within the current turn; a
	// success resets it. Stream resets it so every user turn starts clean.
	fails toolFailureGuard
}

// toolFailureGuard is a concurrency-safe consecutive-failure counter. Eino may
// run tool calls concurrently, so the middleware touches it from several
// goroutines.
type toolFailureGuard struct {
	mu     sync.Mutex
	streak int
}

func (g *toolFailureGuard) reset() {
	g.mu.Lock()
	g.streak = 0
	g.mu.Unlock()
}

// failed records a failure and returns the new consecutive-failure count.
func (g *toolFailureGuard) failed() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.streak++
	return g.streak
}

func (g *toolFailureGuard) succeeded() {
	g.mu.Lock()
	g.streak = 0
	g.mu.Unlock()
}

func (g *toolFailureGuard) current() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.streak
}

func (b *einoBackend) emitThinking(s string) {
	b.thinkMu.Lock()
	sink := b.think
	b.thinkMu.Unlock()
	if sink != nil && s != "" {
		sink(s)
	}
}

// reasoningTap wraps the chat model to tap its reasoning_content. The ReAct
// agent consumes the intermediate tool-calling steps internally and never
// forwards their reasoning to the output stream, so the wrapper copies every
// chunk's ReasoningContent to sink while passing the chunk through unchanged.
type reasoningTap struct {
	inner model.ToolCallingChatModel
	sink  func(string)
}

func (t *reasoningTap) Generate(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	return t.inner.Generate(ctx, in, opts...)
}

func (t *reasoningTap) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	sr, err := t.inner.Stream(ctx, in, opts...)
	if err != nil {
		return nil, err
	}
	return schema.StreamReaderWithConvert(sr, func(m *schema.Message) (*schema.Message, error) {
		if m != nil && m.ReasoningContent != "" {
			t.sink(m.ReasoningContent)
		}
		return m, nil
	}), nil
}

func (t *reasoningTap) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	inner, err := t.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &reasoningTap{inner: inner, sink: t.sink}, nil
}

func buildEinoBackend(base, model, key string) (*einoBackend, error) {
	return buildEinoBackendWithAudit(base, model, key, nil)
}

// buildEinoBackendWithAudit reuses an existing audit log (nil starts a new one)
// so switching settings keeps the tool call history visible.
func buildEinoBackendWithAudit(base, model, key string, audit *toolAudit) (*einoBackend, error) {
	base = normalizeLLMBase(base)
	model = strings.TrimSpace(model)
	if base == "" {
		return nil, errors.New("Base URL is empty")
	}
	if model == "" {
		return nil, errors.New("Model is empty")
	}
	if audit == nil {
		audit = newToolAudit()
	}
	ctx := context.Background()
	cm, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		APIKey:     strings.TrimSpace(key),
		BaseURL:    base,
		Model:      model,
		HTTPClient: newHTTPClient(0),
	})
	if err != nil {
		return nil, err
	}
	tools := einoTools(ctx)
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		if info, err := t.Info(ctx); err == nil && info != nil {
			names = append(names, info.Name)
		}
	}
	b := &einoBackend{
		base:      base,
		model:     model,
		key:       strings.TrimSpace(key),
		toolNames: names,
		audit:     audit,
	}
	ag, err := react.NewAgent(ctx, &react.AgentConfig{
		ToolCallingModel: &reasoningTap{inner: cm, sink: b.emitThinking},
		ToolsConfig: compose.ToolsNodeConfig{
			Tools: tools,
			// Tools hit the network and sequentialthinking keeps per-call
			// state; run them in order so parallel calls cannot interleave.
			ExecuteSequentially: true,
			ToolCallMiddlewares: []compose.ToolMiddleware{toolAuditMiddlewareWithGuard(audit, b.emitThinking, &b.fails)},
		},
		MaxStep: 24,
	})
	if err != nil {
		return nil, err
	}
	b.agent = ag
	logger.Info("eino: backend built",
		zap.String("base", base), zap.String("model", model),
		zap.Strings("tools", names))
	return b, nil
}

func (b *einoBackend) Name() string { return "eino:" + b.model }

func (b *einoBackend) ToolAudit() *toolAudit { return b.audit }

func (b *einoBackend) ToolInventory() []string { return append([]string(nil), b.toolNames...) }

// toolCallNote is the thinking line the lyric column shows while a tool runs,
// e.g. `正在调用 request_get · {"url": "https://example.com"}`. It starts
// and ends with a line break so it sits on its own lyric line between the
// reasoning text of the previous and next model round (the controller drops
// the leading break when the note is the first thinking text).
func toolCallNote(name, args string) string {
	note := "正在调用 " + name
	if a := contextPreview(args, 80); a != "" && a != "{}" && a != "null" {
		note += " · " + a
	}
	return "\n" + note + "\n"
}

func toolResultNote(name, result string, err error) string {
	if err != nil {
		return name + " 出错了 · " + contextPreview(err.Error(), 100) + "\n"
	}
	if r := contextPreview(result, 100); r != "" {
		return name + " 返回了结果 · " + r + "\n"
	}
	return name + " 执行完毕\n"
}

// toolFailThreshold is how many consecutive tool failures (no success in
// between) the middleware tolerates before it tells the model to stop calling
// tools. When a tool returns an error Eino aborts the whole ReAct stream, so
// the middleware converts failures into observations and keeps the loop alive.
const toolFailThreshold = 2

// toolFailureResult is the observation the model sees instead of a tool error.
// It names the failed tool, previews the error, and says what to do next.
func toolFailureResult(name string, err error, streak int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "工具 %s 调用失败：%s。", name, contextPreview(err.Error(), 160))
	if streak >= toolFailThreshold {
		sb.WriteString("工具已经连续失败，请停止调用任何工具，直接根据已有知识回答用户；" +
			"回答的第一句先简短告诉用户工具暂时不可用。")
	} else {
		sb.WriteString("可以换一个工具或调整参数再试；如果仍然不行，就根据已有知识直接回答用户。")
	}
	return sb.String()
}

// toolAuditMiddleware records each tool call in the audit log, logs it through
// zap so the user can see what ran, and narrates it through think. think may be
// nil. Failures are fed back to the agent as normal tool output so Eino keeps
// the ReAct loop running instead of aborting the stream.
func toolAuditMiddleware(a *toolAudit, think func(string)) compose.ToolMiddleware {
	return toolAuditMiddlewareWithGuard(a, think, &toolFailureGuard{})
}

func toolAuditMiddlewareWithGuard(a *toolAudit, think func(string), guard *toolFailureGuard) compose.ToolMiddleware {
	return compose.ToolMiddleware{
		Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
			return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
				name, args, callID := input.Name, input.Arguments, input.CallID
				id := a.begin(name, args)
				logger.Info("tool: call",
					zap.String("tool", name), zap.String("call", callID),
					zap.String("args", contextPreview(args, 400)))
				if think != nil {
					think(toolCallNote(name, args))
				}
				start := time.Now()
				out, err := next(ctx, input)
				result := ""
				if out != nil {
					result = out.Result
				}
				a.finish(id, result, err)
				if think != nil {
					think(toolResultNote(name, result, err))
				}
				fields := []zap.Field{
					zap.String("tool", name), zap.String("call", callID),
					zap.Duration("took", time.Since(start)), zap.Bool("ok", err == nil),
					zap.String("result", contextPreview(result, 400)),
				}
				if err != nil {
					logger.Warn("tool: failed", append(fields, zap.Error(err))...)
					streak := guard.failed()
					if streak >= toolFailThreshold && think != nil {
						think("\n工具连续失败，改为直接回答\n")
					}
					return &compose.ToolOutput{Result: toolFailureResult(name, err, streak)}, nil
				}
				guard.succeeded()
				logger.Info("tool: result", fields...)
				return out, nil
			}
		},
	}
}

func einoTools(ctx context.Context) []tool.BaseTool {
	var tools []tool.BaseTool
	if kit, err := httprequest.NewToolKit(ctx, &httprequest.Config{HttpClient: newHTTPClient(30 * time.Second)}); err != nil {
		logger.Warn("eino: httprequest tools unavailable", zap.Error(err))
	} else {
		tools = append(tools, kit...)
	}
	if t, err := bingSearchTool(bingSearchConfig{}); err != nil {
		logger.Warn("eino: bing_search tool unavailable", zap.Error(err))
	} else {
		tools = append(tools, t)
	}
	if t, err := wikipedia.NewTool(ctx, &wikipedia.Config{UserAgent: appNameEN + "/1.0 (local chat companion)"}); err != nil {
		logger.Warn("eino: wikipedia tool unavailable", zap.Error(err))
	} else {
		tools = append(tools, t)
	}
	if t, err := sequentialthinking.NewTool(); err != nil {
		logger.Warn("eino: sequentialthinking tool unavailable", zap.Error(err))
	} else {
		tools = append(tools, t)
	}
	return tools
}

func einoSystemPrompt(toolNames []string) string {
	if len(toolNames) == 0 {
		return chatSystemPrompt
	}
	return chatSystemPrompt + "\n你可以调用这些工具：" + strings.Join(toolNames, "、") +
		"。需要查资料、访问网页或发起网络请求时，先调用合适的工具，再根据工具返回的结果回答；工具报错就如实告诉用户。" +
		"调用工具的那一步不要输出正文或表情标签，只有最终回答才按上面的规则写。\n"
}

func (b *einoBackend) Stream(ctx context.Context, msgs []chatMsg) (<-chan chatEvent, error) {
	// A new user turn starts with a clean failure streak.
	b.fails.reset()
	in := make([]*schema.Message, 0, len(msgs)+1)
	in = append(in, schema.SystemMessage(einoSystemPrompt(b.toolNames)))
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			in = append(in, schema.AssistantMessage(m.Text, nil))
		case "system":
			in = append(in, schema.SystemMessage(m.Text))
		default:
			in = append(in, schema.UserMessage(m.Text))
		}
	}
	ch := make(chan chatEvent, 64)
	emit := func(ev chatEvent) bool {
		select {
		case ch <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	// Install the thinking sink before the agent starts: reasoning and tool
	// notes arrive on the agent's goroutines while the stream is being read.
	b.thinkMu.Lock()
	b.thinkGen++
	gen := b.thinkGen
	b.think = func(s string) {
		if ctx.Err() == nil {
			emit(chatEvent{Thinking: s})
		}
	}
	b.thinkMu.Unlock()
	clearSink := func() {
		b.thinkMu.Lock()
		if b.thinkGen == gen {
			b.think = nil
		}
		b.thinkMu.Unlock()
	}
	// agent.Stream can block until the graph produces its first output (the
	// final answer), so it runs on the goroutine: thinking and tool events
	// emitted by the model tap and the tool middleware must reach the reader
	// while the agent is still working.
	go func() {
		defer close(ch)
		defer clearSink()
		sr, err := b.agent.Stream(ctx, in)
		if err != nil {
			if ctx.Err() == nil {
				emit(chatEvent{Err: err})
			}
			return
		}
		defer sr.Close()
		for {
			msg, err := sr.Recv()
			if err == io.EOF {
				break
			}
			if err != nil {
				if ctx.Err() == nil {
					emit(chatEvent{Err: err})
				}
				return
			}
			if msg == nil || msg.Content == "" {
				continue
			}
			if !emit(chatEvent{Text: msg.Content}) {
				return
			}
		}
		if ctx.Err() == nil {
			emit(chatEvent{Done: true})
		}
	}()
	return ch, nil
}
