package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ebitengine/debugui"
	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"go.uber.org/zap"
)

// llmPanel is the debugui window that edits the OpenAI-compatible endpoint
// while the app runs. The text fields hold a draft; Apply builds a backend
// from the draft and hands it to the chat controller. The model list is
// fetched from {base}/models on a goroutine and picked up in updateUI.
type llmPanel struct {
	ui      debugui.DebugUI
	visible bool
	focused bool // a widget (typically a text field) owns the keyboard

	base, model, key string
	models           []string
	modelsBase       string // base URL the model list came from
	sel              int    // dropdown index into models
	resIdx           int    // dropdown index into renderResolutions
	status           string
	fetching         bool
	results          chan modelsResult

	// Eino agent: when checked, Apply (and the checkbox itself) switches to
	// the Eino ReAct backend with its built-in network tools.
	eino bool

	// Chat context section.
	editIdx int    // history index being edited, -1 when none
	editBuf string // TextField buffer while editing
}

type modelsResult struct {
	base   string
	models []string
	err    error
}

func newLLMPanel(base, model, key string, visible bool) llmPanel {
	return llmPanel{
		visible: visible,
		base:    base,
		model:   model,
		key:     key,
		results: make(chan modelsResult, 8),
		editIdx: -1,
	}
}

// llmPanelRect is the panel window's resting rectangle in debugui units (it
// is drawn at a.view.debugScale, so on a high render resolution it keeps
// roughly the same on-screen size). The top rows are the live FPS readout and
// the display controls (fullscreen, render resolution, animation speed); the
// LLM fields and the chat context section follow and scroll inside the window
// when they do not fit. 430x410 units stay inside every render preset even at
// debugScale 2 or 3.
var llmPanelRect = image.Rect(10, 10, 440, 420)

// updateUI runs one debugui frame. F1 (or backquote) toggles the panel; while
// a text field is focused the chat prompt box ignores typing.
func (a *ChatApp) updateUI() {
	p := &a.ui
	if inpututil.IsKeyJustPressed(ebiten.KeyF1) || inpututil.IsKeyJustPressed(ebiten.KeyBackquote) {
		p.visible = !p.visible
	}
	if !p.visible {
		p.focused = false
		return
	}
	a.pollModels()
	state, err := p.ui.Update(func(ctx *debugui.Context) error {
		ctx.SetScale(a.view.debugScale)
		ctx.Window("LLM Config (F1) - "+a.ctrl.BackendName(), llmPanelRect, func(layout debugui.ContainerLayout) {
			ctx.SetGridLayout([]int{82, -1}, nil)
			ctx.Text("FPS")
			ctx.Text(fmt.Sprintf("%.1f fps · %.1f tps", ebiten.ActualFPS(), ebiten.ActualTPS()))
			ctx.Text("Display")
			fsLabel := "Fullscreen (F11)"
			if ebiten.IsFullscreen() {
				fsLabel = "Windowed (F11)"
			}
			ctx.Button(fsLabel).On(func() { ebiten.SetFullscreen(!ebiten.IsFullscreen()) })
			ctx.Text("Render")
			resLabels := make([]string, len(renderResolutions))
			for i, r := range renderResolutions {
				resLabels[i] = r.label
			}
			ctx.Dropdown(&p.resIdx, resLabels)
			ctx.Text(fmt.Sprintf("Anim ×%.1f", a.animSpeed))
			ctx.SliderF(&a.animSpeed, 0.1, 4.0, 0.1, 1)
			ctx.Text("Base URL")
			ctx.TextField(&p.base).On(func() { a.reloadModels() })
			ctx.Text("Model")
			ctx.TextField(&p.model).On(func() { p.syncSel() })
			ctx.Text("API Key")
			ctx.TextField(&p.key)
			ctx.Text("Models")
			if len(p.models) > 0 {
				ctx.Dropdown(&p.sel, p.models).On(func() { p.pickModel(p.sel) })
			} else {
				ctx.Text(p.modelsNote())
			}
			ctx.SetGridLayout([]int{-1}, nil)
			ctx.Checkbox(&p.eino, "Eino agent (web tools)").On(func() { a.applyLLM() })
			ctx.SetGridLayout([]int{-1, -1}, nil)
			ctx.Button("Apply").On(func() { a.applyLLM() })
			ctx.Button("Fetch models").On(func() { a.fetchModels() })
			ctx.SetGridLayout([]int{-1}, nil)
			ctx.Text(p.statusLine())
			if audit := a.ctrl.ToolAudit(); audit != nil {
				a.toolAuditSection(ctx, audit)
			}
			a.contextSection(ctx)
		})
		return nil
	})
	if err != nil {
		logger.Error("debugui: update", zap.Error(err))
	}
	p.focused = state&debugui.InputCapturingStateFocus != 0
}

// fetchModels asks {base}/models for the provider's model ids.
func (a *ChatApp) fetchModels() {
	p := &a.ui
	base := normalizeLLMBase(p.base)
	if base == "" {
		p.status = "Base URL is empty"
		return
	}
	p.fetching = true
	p.status = "Fetching models..."
	ch := p.results
	key := strings.TrimSpace(p.key)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		ids, err := fetchModels(ctx, http.DefaultClient, base, key)
		select {
		case ch <- modelsResult{base: base, models: ids, err: err}:
		default: // a newer fetch is already queued
		}
	}()
}

// reloadModels refetches the list when the Base URL was committed to a new host.
func (a *ChatApp) reloadModels() {
	p := &a.ui
	base := normalizeLLMBase(p.base)
	if base != "" && base != p.modelsBase && !p.fetching {
		a.fetchModels()
	}
}

func (a *ChatApp) pollModels() {
	p := &a.ui
	for {
		select {
		case r := <-p.results:
			p.fetching = false
			if r.base != normalizeLLMBase(p.base) {
				continue // the URL was edited while the request ran
			}
			if r.err != nil {
				if p.modelsBase != r.base {
					p.models, p.modelsBase = nil, ""
				}
				p.status = "Models failed: " + compactErr(r.err)
				logger.Warn("panel: fetch models failed", zap.String("base", r.base), zap.Error(r.err))
				continue
			}
			p.models, p.modelsBase = r.models, r.base
			logger.Info("panel: models fetched", zap.String("base", r.base), zap.Int("count", len(r.models)))
			p.sel = 0
			p.syncSel()
			p.status = fmt.Sprintf("Connected - %d models", len(r.models))
		default:
			return
		}
	}
}

// pickModel copies the model chosen in the dropdown into the Model field.
func (p *llmPanel) pickModel(i int) {
	if i < 0 || i >= len(p.models) {
		return
	}
	p.sel = i
	p.model = p.models[i]
}

// syncSel points the dropdown at the model named in the Model field.
func (p *llmPanel) syncSel() {
	model := strings.TrimSpace(p.model)
	for i, id := range p.models {
		if id == model {
			p.sel = i
			return
		}
	}
}

// buildLLMBackend turns the panel's draft into a backend, or explains which
// field is missing.
func buildLLMBackend(base, model, key string) (*openAIBackend, error) {
	base = normalizeLLMBase(base)
	model = strings.TrimSpace(model)
	if base == "" {
		return nil, errors.New("Base URL is empty")
	}
	if model == "" {
		return nil, errors.New("Model is empty")
	}
	return newOpenAIBackend(base, model, strings.TrimSpace(key)), nil
}

// applyLLM switches the chat controller to the endpoint described by the
// draft: the plain OpenAI-compatible backend, or the Eino ReAct agent (with
// its built-in tools) when "Eino agent" is checked.
func (a *ChatApp) applyLLM() {
	p := &a.ui
	var b chatBackend
	var base string
	if p.eino {
		// Reuse the running backend's audit log so switching backends keeps
		// the call history visible.
		eb, err := buildEinoBackendWithAudit(p.base, p.model, p.key, a.ctrl.ToolAudit())
		if err != nil {
			p.status = "Apply failed: " + compactErr(err)
			return
		}
		b, base = eb, eb.base
		p.base, p.model = eb.base, eb.model
	} else {
		ob, err := buildLLMBackend(p.base, p.model, p.key)
		if err != nil {
			p.status = "Apply failed: " + err.Error()
			return
		}
		b, base = ob, ob.base
		p.base, p.model = ob.base, ob.model
	}
	a.ctrl.SetBackend(b)
	a.demo = nil
	a.bot.setState("idle", false)
	p.status = "Switched to " + b.Name()
	logger.Info("panel: apply", zap.String("backend", b.Name()), zap.String("base", base))
	if p.modelsBase != base {
		a.fetchModels()
	} else {
		p.syncSel()
	}
}

func (p *llmPanel) modelsNote() string {
	if p.fetching {
		return "fetching..."
	}
	return "press Fetch models"
}

// compactErr renders an error for the panel's single status line: net/http's
// "Get <url>:" wrapper is dropped since the URL is already in the form.
func compactErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return strings.Join(strings.Fields(err.Error()), " ")
}

// statusLine is the one-line status under the buttons; it is cut so the
// window keeps its compact height instead of wrapping onto a clipped row.
func (p *llmPanel) statusLine() string {
	s := p.status
	switch {
	case s != "":
	case p.fetching:
		s = "Fetching models..."
	default:
		s = "Ready"
	}
	if r := []rune(s); len(r) > 52 {
		return string(r[:49]) + "..."
	}
	return s
}

// toolAuditSection is the panel's Tool audit view: the tools the current
// backend registered and every call it made (newest first) with its
// arguments, result or error and duration. It is the on-screen counterpart of
// the "tool: call" / "tool: result" lines the Eino middleware writes to the
// zap log.
func (a *ChatApp) toolAuditSection(ctx *debugui.Context, audit *toolAudit) {
	entries := audit.snapshot()
	okN, failN, runN := audit.counts()
	label := fmt.Sprintf("Tool audit · %d calls", len(entries))
	if len(entries) > 0 {
		label += fmt.Sprintf(" · %d ok", okN)
		if failN > 0 {
			label += fmt.Sprintf(" · %d failed", failN)
		}
		if runN > 0 {
			label += fmt.Sprintf(" · %d running", runN)
		}
	}
	ctx.Header(label, true, func() {
		if names := a.ctrl.ToolInventory(); len(names) > 0 {
			ctx.TreeNode(fmt.Sprintf("Registered tools · %d", len(names)), func() {
				ctx.Text(strings.Join(names, ", "))
			})
		}
		// The clear row sits at the bottom so the newest call's arguments and
		// result stay visible without scrolling at the default panel size.
		if len(entries) == 0 {
			ctx.SetGridLayout([]int{-1}, nil)
			ctx.Text("(no tool calls yet)")
		}
		ctx.Loop(len(entries), func(i int) {
			e := entries[i]
			status, dur := "ok", ""
			switch {
			case e.Running:
				status = "running…"
			case e.Err != "":
				status = "failed"
			}
			if !e.Running {
				dur = " · " + formatToolDuration(e.Duration)
			}
			ctx.SetGridLayout([]int{-1}, nil)
			ctx.Text(fmt.Sprintf("#%d %s · %s%s · %s", e.ID, e.Name, status, dur, e.Time.Format("15:04:05")))
			if e.Args != "" {
				ctx.Text("args: " + contextPreview(e.Args, 200))
			}
			if e.Err != "" {
				ctx.Text("error: " + contextPreview(e.Err, 240))
			} else if e.Result != "" {
				ctx.Text("→ " + contextPreview(e.Result, 240))
			}
		})
		ctx.SetGridLayout([]int{-1, 96}, nil)
		ctx.Text(fmt.Sprintf("newest first · keeps %d", toolAuditCap))
		ctx.Button("Clear audit").On(func() { audit.clear() })
	})
}

// formatToolDuration renders a tool call's runtime for the audit list.
func formatToolDuration(d time.Duration) string {
	if d < time.Second {
		ms := d.Milliseconds()
		if ms < 1 {
			return "<1ms"
		}
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// contextSection is the panel's chat context view: the conversation history
// the next prompt is sent with. Each message can be edited (the edit applies
// to the next prompt) or deleted; the last message can be dropped and the
// whole history cleared. For the OpenAI-compatible backend the built-in
// system prompt is shown too, since it is part of every request.
func (a *ChatApp) contextSection(ctx *debugui.Context) {
	p := &a.ui
	hist := a.ctrl.History()
	if p.editIdx >= len(hist) {
		p.editIdx = -1
	}
	ctx.Header(fmt.Sprintf("Chat context · %d msgs · %d chars", len(hist), historyChars(hist)), true, func() {
		backend := a.ctrl.BackendName()
		if strings.HasPrefix(backend, "llm:") {
			ctx.TreeNode(fmt.Sprintf("system · built-in prompt · %d chars", utf8.RuneCountInString(chatSystemPrompt)), func() {
				ctx.Text(chatSystemPrompt)
			})
		}
		ctx.SetGridLayout([]int{-1, -1}, nil)
		ctx.Button("Delete last").On(func() {
			p.editIdx = -1
			a.ctrl.DeleteLastMessage()
		})
		ctx.Button("Clear all").On(func() {
			p.editIdx = -1
			a.ctrl.ClearHistory()
		})
		if len(hist) == 0 {
			ctx.SetGridLayout([]int{-1}, nil)
			ctx.Text("(no messages yet)")
		}
		ctx.Loop(len(hist), func(i int) {
			m := hist[i]
			if p.editIdx == i {
				ctx.SetGridLayout([]int{-1}, nil)
				ctx.Text(fmt.Sprintf("#%d %s · editing", i+1, m.Role))
				ctx.TextField(&p.editBuf)
				ctx.SetGridLayout([]int{-1, -1}, nil)
				ctx.Button("Save").On(func() {
					if a.ctrl.EditMessage(i, p.editBuf) {
						p.editIdx = -1
					}
				})
				ctx.Button("Cancel").On(func() { p.editIdx = -1 })
				return
			}
			ctx.SetGridLayout([]int{-1, 44, 54}, nil)
			ctx.Text(fmt.Sprintf("#%d %s · %d chars", i+1, m.Role, utf8.RuneCountInString(m.Text)))
			ctx.Button("Edit").On(func() {
				p.editIdx = i
				p.editBuf = m.Text
			})
			ctx.Button("Delete").On(func() {
				p.editIdx = -1
				a.ctrl.DeleteMessage(i)
			})
			ctx.SetGridLayout([]int{-1}, nil)
			ctx.Text(contextPreview(m.Text, 240))
		})
	})
}

// historyChars is the total rune count of the history, shown in the context
// header next to the message count.
func historyChars(hist []chatMsg) int {
	n := 0
	for _, m := range hist {
		n += utf8.RuneCountInString(m.Text)
	}
	return n
}

// contextPreview collapses whitespace and cuts a message to maxRunes runes
// for the inline preview under its header row.
func contextPreview(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}
