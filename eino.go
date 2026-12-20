package main

import (
	"context"
	"errors"
	"io"
	"net/http"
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
// a ReAct agent over an OpenAI-compatible chat model, using Eino's ready-made
// network tools — httprequest (request_get / requests_post / requests_put /
// requests_delete), wikipedia_search — plus bing_search (search.go; the
// eino-ext DuckDuckGo endpoint is unreachable here and its Bing/Google
// components need API keys) and sequentialthinking. There are deliberately no
// file or command tools: the
// agent can reach the network on the user's behalf but cannot read or write
// files or run code on this machine. Unlike the ADK backend, everything runs
// in the Mochi process: the agent loop, tool execution and streaming. Every
// tool call goes through toolAuditMiddleware, which records it in the audit
// log the debug panel shows and writes it to the zap log.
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
}

// emitThinking forwards a thinking chunk (the model's reasoning text or a tool
// call note from toolAuditMiddleware) to the running stream's sink.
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
	if t.sink == nil {
		return sr, nil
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

// buildEinoBackend validates the endpoint fields and builds an Eino backend
// with a fresh tool audit log.
func buildEinoBackend(base, model, key string) (*einoBackend, error) {
	return buildEinoBackendWithAudit(base, model, key, nil)
}

// buildEinoBackendWithAudit is buildEinoBackend reusing an existing audit log
// (nil starts a new one), so switching settings in the panel keeps the tool
// call history visible.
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
		HTTPClient: &http.Client{},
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
			ToolCallMiddlewares: []compose.ToolMiddleware{toolAuditMiddleware(audit, b.emitThinking)},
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

// ToolAudit returns the backend's tool call log (debug panel, Tool audit).
func (b *einoBackend) ToolAudit() *toolAudit { return b.audit }

// ToolInventory returns the names of the registered tools.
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

// toolResultNote is the thinking line shown when a tool returns.
func toolResultNote(name, result string, err error) string {
	if err != nil {
		return name + " 出错了 · " + contextPreview(err.Error(), 100) + "\n"
	}
	if r := contextPreview(result, 100); r != "" {
		return name + " 返回了结果 · " + r + "\n"
	}
	return name + " 执行完毕\n"
}

// toolAuditMiddleware wraps every invokable tool call: it records the call in
// the audit log (shown in the debug panel), logs the call and its result
// through zap so the user can see what the model ran on their machine, and
// narrates the call through think so it rolls in the lyric column while it
// runs. think may be nil.
func toolAuditMiddleware(a *toolAudit, think func(string)) compose.ToolMiddleware {
	if a == nil {
		return compose.ToolMiddleware{}
	}
	return compose.ToolMiddleware{
		Invokable: func(next compose.InvokableToolEndpoint) compose.InvokableToolEndpoint {
			return func(ctx context.Context, input *compose.ToolInput) (*compose.ToolOutput, error) {
				name, args, callID := "", "", ""
				if input != nil {
					name, args, callID = input.Name, input.Arguments, input.CallID
				}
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
				} else {
					logger.Info("tool: result", fields...)
				}
				return out, err
			}
		},
	}
}

// einoTools assembles the network tools: the httprequest toolkit
// (GET/POST/PUT/DELETE), Bing web search, Wikipedia search and
// sequentialthinking. Nothing here touches the local filesystem or runs
// commands. A tool that cannot be built is skipped with a log line so the
// agent still works with the rest.
func einoTools(ctx context.Context) []tool.BaseTool {
	var tools []tool.BaseTool
	if kit, err := httprequest.NewToolKit(ctx, &httprequest.Config{}); err != nil {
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

// einoSystemPrompt is the chat persona and cue protocol plus the tool rules:
// tool calls are made silently and the final answer keeps the expression tags.
func einoSystemPrompt(toolNames []string) string {
	if len(toolNames) == 0 {
		return chatSystemPrompt
	}
	return chatSystemPrompt + "\n你可以调用这些工具：" + strings.Join(toolNames, "、") +
		"。需要查资料、访问网页或发起网络请求时，先调用合适的工具，再根据工具返回的结果回答；工具报错就如实告诉用户。" +
		"调用工具的那一步不要输出正文或表情标签，只有最终回答才按上面的规则写。\n"
}

func (b *einoBackend) Stream(ctx context.Context, msgs []chatMsg) (<-chan chatEvent, error) {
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
