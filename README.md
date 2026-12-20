# Mochi

Mochi (麻薯) is a small animated chat companion in Go on
[Ebiten v2.10.7](https://github.com/hajimehoshi/ebiten). The character motion is
ported from the [blessonism/grok-icon-study](https://github.com/blessonism/grok-icon-study)
study replica of the Grok Bot.app login character; the app itself is named
Mochi, not Grok Bot. The bot head sits on the left and the answer streams in on
the right through a Go port of the
[Apple Music like Lyrics](https://github.com/amll-dev/applemusic-like-lyrics)
lyric player (Kage shaders for the blur and the karaoke wipe).

The product name lives in one place, `brand.go` (`appNameEN`,
`appNameZH` and the derived `askPlaceholder`): window titles, the prompt
placeholder, the model-facing persona and the demo replies all read it.

## Run

```powershell
go build -o _out/mochi.exe .
./_out/mochi.exe                    # chat UI, local provider through the Eino ReAct agent with web tools (default)
./_out/mochi.exe -eino=false        # chat UI, plain streaming chat without tools
./_out/mochi.exe -llm ""            # chat UI, offline demo replies
./_out/mochi.exe -demo              # classic single-bot state demo
```

Chat flags:

| flag | default | meaning |
| --- | --- | --- |
| `-llm URL` | `http://127.0.0.1:8001/v1` | OpenAI-compatible base URL (`/chat/completions`, `stream: true`); empty selects the offline demo replies. A bare host such as `127.0.0.1:8001` gets `http://` and `/v1` filled in |
| `-model` | `deepseek-v4.1-flash` | model id sent to `-llm` |
| `-llmKey` | empty | optional bearer token for `-llm` |
| `-eino` | true | chat mode: answer through the Eino ReAct agent with its built-in network tools (`request_get`/`requests_post`/`requests_put`/`requests_delete`, `bing_search`, `wikipedia_search`, `sequentialthinking`) on the `-llm`/`-model`/`-llmKey` endpoint (see Backends); `-eino=false` selects the plain chat backend without tools |
| `-ui` | true | show the LLM config panel at start (F1 toggles it at runtime) |
| `-adk URL` | empty | ADK api server base URL, e.g. `http://127.0.0.1:8000`; when set it overrides `-llm` |
| `-adkApp` / `-adkUser` / `-adkSession` | `mochi` / `local` / `chat` | ADK app, user and session ids |
| `-ask TEXT -askAt N` | empty / 20 | send `TEXT` automatically at frame `N` |
| `-shot PATH -shotAt N` | empty / 150 | write a PNG of frame `N` and exit (fixed 1/60s steps, reproducible) |
| `-res SPEC` | `auto` | chat mode render resolution: `auto` renders at the window's physical pixels (the monitor's native resolution in fullscreen), or `WxH` such as `1920x1080` renders at that fixed size and lets the window or monitor scale it. Also switchable at runtime in the debug panel |
| `-log PATH` | empty | zap log file: empty writes `<user cache dir>/mochi/logs/mochi.log` (`%LOCALAPPDATA%\mochi\logs\mochi.log`), rotated to `.1` at start-up past 5 MB; `-` or `stderr` logs to stderr only (see Logging) |

With no flags the chat talks to the local OpenAI-compatible provider at
`http://127.0.0.1:8001/v1` through the Eino agent (web tools enabled by
default). Precedence is `-adk`, then `-llm`, then demo (`-llm ""`); with
`-llm` set, `-eino=false` picks the plain chat backend instead of the agent. The chat window is freely resizable (and maximizable); the
1120×600 design stays centred and letterboxed in whatever window size you
give it, and `Auto` render resolution follows the window's physical pixels.
The chat window opens at 1920×1080 pixels by default (`chatWindowW` ×
`chatWindowH` in `chatui.go`; `applyDefaultWindowSize` divides by the
monitor's device scale factor on the first `Layout`, so it is 1920×1080
physical pixels on a 200% display and 1920×1080 DIP at 100%). Close a window
with Esc, toggle fullscreen with F11. Type a prompt
(any IME works, see below) and press Enter to ask; Left/Right/Home/End move the
caret and Delete removes forward. F1 (or backquote) shows or hides the config
and debug panel.

```powershell
./_out/mochi.exe
./_out/mochi.exe -llm http://127.0.0.1:8001/v1 -model deepseek-v4.1-flash
```

## Layout

The Go module lives at the repository root as a single `main` package, with
tests beside the sources.

- `character.go`, `eyes.go`, `pose.go`, `fx.go`, `render.go`, `tables.go`, `mathx.go`:
  the character state machine, overlay effects and renderer, ported 1:1 from the
  reference study. `parity_test.go` and the snapshot harness (`-frames`, `-snap`)
  compare every field against the JavaScript reference.
- `amll.go`, `amll_spring.go`: the lyric player port. Per-line analytic springs
  (mass / damping / stiffness as in AMLL: posY 0.9 mass with the interval
  policy, scale k=100 c=25 m=2), stagger delays, the 0.35 align position,
  highlight timeline (a sung line stays highlighted until the next line
  starts), 0.2 / 0.4 / 0.85 alpha model with plus-lighter layers, blur by line
  distance (times 0.8 for a viewport <= 1024px), the per-word karaoke mask of
  `WebMaskAnimator` (every word has its own 1em-padded mask whose position
  sweeps its own box: word 0 moves w+1.5 fades, middle words w, the last word
  w+0.5 fades, fade width 0.5·height, word spaces do not move the front),
  per-word float rise and the per-character emphasize glow.
- `lyric_shaders.go`: Kage shaders. `blur` (17-tap separable Gaussian, sigma =
  CSS blur radius, `BlendCopy`), `wipe` (karaoke mask, 1.0 bright to 0.4 dark
  linearly across an `Edge`-wide fade; drawn with `DrawTrianglesShader` as one
  quad per word, Custom0 carrying that word's fade centre so each word's
  mask-position is clamped like the CSS mask; composited with `BlendLighter`).
- `amll_spring.go`: the analytic spring (closed-form damped oscillator as in
  AMLL `utils/spring.ts` / pushkine) with queued delayed targets. A new target
  always captures the current position and velocity before the target moves,
  so a resting or queued spring starts from where it is.
- `eino.go`: the Eino backend. Builds a CloudWeGo Eino ReAct agent
  (`flow/agent/react`) over the `eino-ext` OpenAI chat model component wrapped
  in `reasoningTap` (copies `reasoning_content` to the thinking sink), registers
  the network tools (eino-ext httprequest, wikipedia, sequentialthinking and
  `bing_search` from `search.go` — no file or command tools), narrates tool
  calls as thinking lines, and streams the final answer as text deltas.
- `search.go`: `bing_search`, the web search tool. Eino's DuckDuckGo endpoint
  is unreachable from this network, and the eino-ext `bingsearch` /
  `googlesearch` components both require paid API keys (Google is also
  unreachable here; Baidu answers plain requests with a captcha). The tool
  fetches Bing's HTML results page (`https://www.bing.com/search`, no key),
  walks it with `x/net/html`, unwraps `bing.com/ck/a` click trackers, and
  returns numbered title / URL / snippet lines.
- `toolaudit.go`: in-memory record of the agent's tool calls (`begin` /
  `finish` / newest-first `snapshot` / `counts` / `clear`, capped at the newest
  64 calls) behind the debug panel's Tool audit section. The Eino middleware in
  `eino.go` feeds it.
- `logging.go`: the process-wide zap logger (`zap.NewNop()` until
  `initLogging`), console encoder with ISO8601 time and capital level, file
  sink with start-up rotation.
- `chat.go`: backend interface, the tick-driven demo backend, the
  OpenAI-compatible backend (`POST {base}/chat/completions` with `stream: true`;
  SSE `choices[].delta.content` deltas, `[DONE]` or stream end), the ADK backend
  (`POST /apps/{app}/users/{user}/sessions/{session}` then `POST /run_sse`,
  parsing SSE `data:` events with `content.parts[].text`, `partial`,
  `turnComplete`, `errorCode`), and the chat controller.
- `cues.go`: expression protocol. Parses the model's inline cue tags out of
  the streamed answer (`splitCues`, prefix-stable while streaming;
  `splitCuesFinal` releases held text at the end) and lists every state and
  action the model may use.
- `chat_test.go`, `cues_test.go`: live tests against the local
  OpenAI-compatible provider (skipped when it is not listening): plain
  streaming, and the model driving the face with cues.
- `chatui.go`: 1120×600 design layout. Bot head at (205, 300), lyric column at
  (390, 62) sized 700×424, prompt box at (430, 516). Clicking the character
  pokes it (see below); the cursor shows a hand over the character and a text
  caret over the prompt box. Real time drives the springs (and is multiplied
  by the panel's animation-speed setting); the IME composer and the prompt
  editor are pumped here.
- `view.go`: render-resolution selection and the design-space transform. The
  game always lays out in a 1120×600 design space; `view` maps it into the
  offscreen render buffer (`scale = min(rw/1120, rh/600)`, centred with
  letterbox offsets), and cursor/IME coordinates are mapped back with
  `toDesign`. `renderResolutions` lists the dropdown presets; `parseResolution`
  reads `-res`.
- `prompt.go`: the prompt editor and its AMLL-styled rendering: text buffer and
  caret, the `exp/textinput` IME composer callbacks, unit layout, horizontal
  scroll, the rounded box, preedit and caret drawing and the emphasize glow.
- `interact.go`: click interaction. `botHitRadius` is the clickable circle
  around a character drawn `elemPx` wide; `pokes` runs the reaction sequence.
- `brand.go`: product name constants (`Mochi` / `麻薯`).
- `llmui.go`: the [ebitengine/debugui](https://github.com/ebitengine/debugui)
  panel: FPS/TPS readout, fullscreen toggle, render-resolution dropdown,
  animation-speed slider, and the LLM endpoint editor (Base URL, Model, API
  Key, model dropdown, Apply, Fetch models, status line) with the `/models`
  listing.
- `main.go`: flags, parity mode and the chat entry point.

### Pacing and wrapping (chat clock)

AMLL reads word timings from a song; a chat stream has none, so the player
schedules them itself.

- Units: Latin words stay whole, each CJK rune is its own unit. Closing
  punctuation attaches to the unit on its left and opening punctuation to the
  unit on its right, so a wrapped line never starts with `。，！？）` or ends
  with `（“《`.
- 1x schedule (reading speed, about 3.1 Latin words/s or 5.5 CJK runes/s):
  Latin word 130ms + 32ms/char, CJK rune 160ms, attached CJK punctuation 70ms,
  gaps 30ms / 20ms, clause pause 150ms, sentence pause 300ms, paragraph break
  450ms and a forced new line. A line that wrapped short is held (its last
  word extended) to at least 1200ms so a trailing word does not flash by.
- Clock: never runs past the streamed text. While the unswept backlog is under
  400ms it runs at 1x (a slow model leaves the highlight resting on its newest
  word); above that it speeds up linearly to 1.8x at a 2400ms backlog, so a
  fast model does not leave the highlight far behind the text on screen.
- Word float/glow animations are driven by the same media clock as the karaoke
  front, so they pause with it. Their clocks clamp at the animation end like
  WAAPI `fill`; when a line leaves the highlight they play in reverse at their
  original rate (AMLL `LyricLineEl.disable`), so a settled line stops
  animating one float duration later.
- Lines of an answer fly in from below on the first layout (AMLL's initial
  fly-in). Lines created later while the answer is already on screen take
  their layout slot at once and fade in with the wrapper's 0.4s opacity
  transition. Scrolling between lines uses the posY spring with the stagger
  delay; a repeated layout pass with an unchanged target keeps the running
  delay.
- Sampling: the chat app runs with `ebiten.SetTPS(ebiten.SyncWithFPS)`, one
  Update per drawn frame, and takes `dt` from the real clock, so springs,
  the 0.45s gradient crossfade, the wrapper opacity, the 0.4s blur and scale
  advance on every repaint at the display's refresh rate (like the browser
  rAF loop AMLL runs in). Screenshot runs (`-shot`) also sync so no frame is
  skipped between an Update and its Draw, but step a fixed 1/60 s per frame so
  frame numbers stay put.
- The line image text origin and the mask share one coordinate system: line
  x=0 lands at viewport x=textX, so the fade centres sit exactly on the glyphs.
- Text wider than the whole column (a URL, a long token without spaces) is cut
  into rune pieces that each fit a line.

## Backends

- **OpenAI-compatible (default, `-llm`)**: talks to the local provider at
  `http://127.0.0.1:8001/v1` with `deepseek-v4.1-flash` unless flags say
  otherwise. Reasoning-only chunks
  (`delta.reasoning_content`) are skipped, so the bot stays in its thinking
  state until the first visible `delta.content` lands; the answer then arrives
  as deltas and is swept at the clock's boosted rate. A system prompt asks for
  short plain-text replies because the lyric player has no Markdown styling.
- **ADK (`-adk`)**: the chat UI speaks the ADK `api_server` REST surface
  directly, with no Agents CLI or extra skills installed. Start an ADK agent
  server (for example `adk api_server` from a Go or Python ADK project that
  defines the app named by `-adkApp`), then:

  ```powershell
  ./_out/mochi.exe -adk http://127.0.0.1:8000 -adkApp mochi -adkUser local -adkSession chat
  ```

  The `adk.dev/setup.md` bootstrap (`uvx google-agents-cli setup`) is
  deliberately not used. The ADK backend has not been exercised against a live
  server yet. ADK agents declare and run their tools inside the agent server
  (the `api_server` request has no field for tool declarations, and only
  server-side long-running tools can pause for a client answer), so tools are
  provided by the in-process Eino backend below.
- **Eino agent (default; `-eino=false` turns it off, `eino.go`)**: runs the chat through
  [CloudWeGo Eino](https://github.com/cloudwego/eino)'s ReAct agent
  (`react.NewAgent`) over the `eino-ext` OpenAI-compatible chat model
  (`components/model/openai`) and Eino's ready-made tools from `eino-ext`,
  wired in unchanged:
  - `httprequest.NewToolKit` → `request_get`, `requests_post`, `requests_put`,
    `requests_delete`;
  - `bing_search` (`search.go`) → web search through Bing's HTML results page.
    It replaces the eino-ext DuckDuckGo tool, whose endpoint does not respond
    on this network; the eino-ext Bing and Google tools were not usable
    either because both need an API key (and Google is unreachable here,
    Baidu serves a captcha). Bing needs no key and answered from this machine;
  - `wikipedia.NewTool` → `wikipedia_search`;
  - `sequentialthinking.NewTool` → `sequentialthinking`.
  - **Network tools only.** The agent can reach the web on the user's behalf
    but has no file or command tools: Eino's commandline tools
    (`str_replace_editor`, `python_execute`) and the local operator that ran
    them are deliberately not registered, so the model cannot read or write
    files or execute code on this machine. `TestBuildEinoBackendNetworkTools`
    pins the tool list to exactly those seven names.
  - The system prompt is the chat persona and cue protocol plus a line naming
    the registered tools and asking the model to call them silently for web
    pages, lookups and requests, and to put expression tags only in the final
    answer. Tool calls run sequentially (`ExecuteSequentially`) because they
    hit the network and sequentialthinking keeps per-call state.
  - The backend is built by `buildEinoBackend(base, model, key)` (or
    `buildEinoBackendWithAudit(..., audit)` to reuse an audit log) and named
    `eino:<model>`. Its chat model is wrapped in `reasoningTap`, and the tool
    middleware narrates each call into the thinking sink, so the reasoning and
    the tool calls roll through the lyric column while the agent works (see
    Thinking lyrics). The ADK `api_server` executes its tools inside the agent
    server and has no channel for client-side tools, which is why the tools
    live in this in-process backend.
- **Demo (`-llm ""`)**: tick-driven local backend; paces chunks from the same simulated
  clock as the player, so screenshot runs are deterministic. Its replies carry
  a state tag on every sentence, an extra mid-sentence switch and an action
  tag, so the demo exercises the same expression path as the model.

### Runtime LLM config (debugui)

The panel sits at the top left of the chat window and is drawn with
`ebitengine/debugui` v0.3.1. There is no status line under the prompt box; the
panel is the only chrome besides the bot, the lyric column and the prompt. It is a debug window: drag it by the title bar,
collapse it with the arrow, resize from the bottom-right corner. F1 or
backquote hides and shows it; `-ui=false` starts with it hidden.

- Fields: **Base URL**, **Model**, **API Key**, and a **Models** dropdown filled
  from `GET {base}/models` (deduplicated ids in server order). The list is
  fetched at start-up for the active endpoint, when Apply switches to a new
  host, when Base URL is committed with Enter/blur, or on **Fetch models**.
  A failed request shows a one-line message in the status row; while the
  request is in flight the status reads `Fetching models...`.
- Picking a model in the dropdown copies it into the Model field. Typing a
  model name by hand moves the dropdown to the matching preset when there is
  one.
- **Apply** normalizes the URL (bare host becomes `http://host/v1`), requires a
  non-empty Base URL and Model, and swaps the controller's backend
  (`chatController.SetBackend`). Nothing restarts: the title and the next
  prompt use the new endpoint, and errors show in the panel's status row. History
  is kept, so the new model continues the same conversation. An answer still
  in flight is cancelled and the lyric view resets to idle.
- **Eino agent (web tools)** checkbox: starts ticked (the agent is the default
  backend); when ticked, Apply builds the Eino ReAct backend (`eino:<model>`)
  for the same Base URL / Model / API Key instead of the plain chat backend.
  Toggling it applies immediately. The agent has network tools only (no file
  or command tools). With it ticked a
- **Tool audit** section (Eino agent only, between the status row and the
  chat context): what the agent is allowed to call and what it actually called.
  The header counts calls and outcomes (`Tool audit · 3 calls · 2 ok · 1
  failed`), a collapsible **Registered tools** node lists the tool names
  registered with the current agent, and **Clear audit** empties the list.
  Every call is one entry, newest first: `#id name · ok|failed|running… ·
  duration · HH:MM:SS`, then `args: ...`, then `→ result` or `error: ...`
  (whitespace collapsed; previews cut at 200 / 240 runes). A call shows as
  `running…` while it executes, so a slow `request_get` is visible in flight.
  Re-applying or toggling the Eino checkbox reuses the same audit, so the
  history survives a backend rebuild; the plain, ADK and demo backends have no
  audit section. The same events go to the zap
  log as `tool: call` / `tool: result` / `tool: failed`.
- **Chat context** section (below the Tool audit section): shows the conversation
  history that the next prompt is sent with — a header with message and rune
  counts, **Delete last** and **Clear all** buttons, and one row per message
  (`#n role · chars`, **Edit** and **Delete** buttons) with an inline preview
  of the text (whitespace collapsed, 240 runes). **Edit** turns the row into a
  single-line text field with **Save** / **Cancel**; the edited text (trimmed,
  role unchanged) is what the next prompt sends. **Delete** removes one
  message, **Delete last** the newest, **Clear all** empties the history and,
  if an answer is streaming, cancels it like a backend swap. The built-in
  system prompt is shown as a collapsible `system · built-in prompt` node for
  the plain `llm:` backend, since it is part of every request; the ADK and
  Eino backends keep their instructions on their own side. The window is
  430×410 debugui units (fits every render preset at its debug scale) and
  scrolls with the mouse wheel or the scrollbar when the content is taller.
- While a text field is focused the prompt box ignores typing, Backspace and
  Enter, so editing a field never leaks into the chat prompt. The IME session
  is confirmed and released while the panel owns the keyboard, and the prompt
  editor does not consume keys.

### Debug panel: display and animation controls

The same panel (scaled with `ctx.SetScale` so it stays readable at high render
resolutions) has four rows above the LLM fields:

- **FPS**: live `ebiten.ActualFPS()` and `ebiten.ActualTPS()` readouts.
- **Display**: a button toggling `ebiten.SetFullscreen`; F11 does the same from
  anywhere.
- **Render**: the render-resolution dropdown (`Auto (window)`, 1120×600,
  1280×720, 1600×900, 1920×1080, 2560×1440, 3840×2160, plus a custom `-res
  WxH`). Changing it takes effect on the next `Layout`: Ebiten allocates the
  offscreen buffer at the chosen size and scales that frame to the window or
  monitor, so a 4K display can render at 1080p. `Auto` renders at the window's
  physical pixels (outside size × device scale factor; on a 200% DPI 1120×600
  window that is 2240×1200, and in fullscreen it is the monitor's native
  resolution). The lyric player, prompt font and prompt glow buffers are
  rebuilt at the new scale (`ChatApp.applyViewScale`) and the current lyric
  state is replayed, so switching does not restart the answer.
- **Anim ×N**: a 0.1–4.0 slider (step 0.1) multiplying the animation clock for
  the character, the lyric player and the prompt's entry/glow animations;
  input handling and prompt scroll stay on real time. 1.0 is normal speed.

## Click interaction

Clicking the character (left mouse button, inside `botHitRadius(chatBotPx)`)
pokes it: it hops, throws a confetti burst and switches to the next reaction
face (`surprised`, `happy`, `playful`, `shy`, `laughing`, `proud`, `excited`).
Repeated clicks cycle the list and extend the reaction; after 1.6 s without a
click the face it interrupted comes back. If the answer has already finished,
the restored face holds for 1.5 s before settling to idle. A model cue or a new
prompt cancels the reaction so the new face is not overwritten. Clicks on the
visible LLM config panel never count as pokes (the panel sits above the bot's
upper edge). The same reaction is wired into the `-demo` single-bot window.

## Prompt box and IME

Text entry goes through Ebiten's experimental `exp/textinput` package, which is
the cross-platform input-method layer for Ebiten: IMM32 on Windows, NSTextInputClient
on macOS, XIM on Linux/X11, soft keyboards on iOS/Android and browser IMEs on
the web. Ebiten disables the Windows IME context by default; `textinput.Composer`
re-enables it while the prompt is active, which is what makes CJK composition
work in the window.

- `promptEditor` owns a `textinput.Composer`. `OnNewSession` reports the caret
  rectangle (in logical/render pixels, so the candidate window follows the caret
  at any render resolution) and the text before/after the caret; `OnComposition`
  stores the preedit and its selected clause; `OnCommit` inserts the committed
  text at the caret (or replaces the surrounding region when the IME asks).
  `Update` is pumped every frame; when it reports the tick as handled
  (composition in progress, or the key confirmed a composition) the prompt skips
  Enter/Backspace/Delete/Esc handling so keys never leak into the chat. While
  the debug panel has a focused field, `Confirm()` releases the session.
- Editing without an active composition: Left/Right move the caret by rune,
  Home/End jump to the ends, Backspace/Delete remove by rune, Enter (or Numpad
  Enter) sends when there is text. Every caller-driven edit confirms the
  composer first so the IME's captured surrounding text never goes stale.
- Rendering reuses AMLL's typography and motion language rather than the
  timeline player (which is driven by karaoke timings): the same font, the same
  `scanUnits` tokenizer (Latin words whole, CJK runes one by one, punctuation
  attached), the same float-up entry and `easeOut`, and the emphasize glow
  (`shouldEmphasize`: CJK units and 2–7 letter Latin words) drawn with the same
  separable blur shader as the lyric player and composited with plus-lighter. A unit keeps its
  appearance time across frames while its text and offset are unchanged.
- The preedit is drawn inline at the caret in a blue tint with an underline
  over the IME-selected clause (or the whole preedit when the IME marks none);
  the caret is solid while composing and sits at the selection start. Committed
  units after the caret shift right by the preedit width, and a caret inside a
  Latin word splits it around the preedit.
- When the prompt grows past the box it scrolls horizontally, following the
  caret (and the preedit) with an exponential ease so the caret stays inside
  with a small right margin. The box itself is a rounded rect drawn with
  `vector`, dimmed while the debug panel owns the keyboard.

## Renderer clipping (layer bounds)

The reference SVG is `overflow: visible`: the hop, confetti bursts, orbit
ribbons, the `!` bang glyph and the pencil capsule all leave the 259-unit
viewBox. The renderer rasterizes its layers in character space, and originally
sized them to exactly the viewBox, so anything past it was cut off at a square
edge. `Renderer.layerBounds` now starts from the viewBox and grows per frame to
cover the transformed body, every active overlay slot, glyph ink and every
particle (confetti radius, ribbon trail width, orbit history), snapped outward
to a 32-unit grid and capped at 640 units from the viewBox so the layer size is
stable and bounded. The layer supersampling also follows the render density
(`ss` = 2..4 px per character unit from the on-screen px/unit), so 1080p/4K
renders stay sharp instead of upscaling a 2× layer.

## Expression control (model-directed)

The chat model controls the bot's face, not the client. The system prompt
(`chatSystemPrompt` in `chat.go`) gives it the content rules and the protocol:

- Content: answer in the user's language, 3 to 5 sentences, plain text only
  (no Markdown, lists, code blocks or emoji), because the lyric player has no
  Markdown styling.
- Frequent switching: every sentence must open with a state tag, adjacent
  sentences must use different states, a tag is also allowed at a clear
  emotional turn inside a sentence, and the answer carries one or two action
  tags. The prompt explicitly forbids using a single expression for the whole
  answer. Measured against the local provider with this prompt,
  `deepseek-v4.1-flash`, `qwen3.8-flash` and `hy4-flash` all produce 4 to 7
  cues per answer (3 to 6 distinct states plus an action).
- State tags: `<emo name="happy"/>` or the shorthand `<happy/>` before the
  words to be spoken with that face. Every character state is available (39
  names: `idle`, `thinking`, `searching`, `working`, `excited`, `surprised`,
  `suspicious`, `angry`, `drowsy`, `happy`, `curious`, `confused`, `bored`,
  `proud`, `shy`, `sad`, `laughing`, `scared`, `playful`, `celebrate`,
  `sleeping`, `waking`, `listening`, `orbit`, `radar`, `progress`, `spawning`,
  `humming`, `loading`, `dictating`, `writing`, `sending`, `receiving`,
  `uploading`, `notifying`, `alerting`, `dragging`, `bouncing`,
  `powering-down`), each with a short gloss in the prompt.
- Action tags: `<spin/>` (one turn), `<bounce/>` (a hop), `<burst/>` (confetti
  burst).

How it runs:

- `splitCues` removes the tags from the raw answer and records each cue at its
  byte offset in the visible text the lyric player receives. It accepts
  `<emo name="x"/>`, single quotes, unquoted names, optional `/`, open/close
  pairs, and the shorthand `<x/>`; unknown `<emo>` names and self-closing
  `<unknown/>` tags are stripped without effect; a plain `<` stays text. A
  trailing fragment that may still become a tag is held back until more
  arrives (released by `splitCuesFinal` at the end), so the visible text only
  ever grows. A space the model puts after a tag is dropped between CJK runes
  and when it would double a space.
- Cues fire on the karaoke clock, not on arrival: the lyric player attaches
  each cue to the start of the first word after the tag, so a tag before a
  sentence switches the face when the sweep reaches that sentence. A cue after
  the last word fires when the sweep ends. This matters because the local
  model delivers a whole answer in a 0.2 s burst while the sweep takes
  several seconds.
- Firing calls `ChatApp.applyCue`: state tags call `setState`, action tags
  call `SpinOnce` / `BounceOnce` / `BurstOnce`.
- Fallback: while the model is still reasoning (no visible text) the bot is in
  `thinking`; if a reply carries no cues at all (a backend that does not follow
  the protocol), the client falls back to `working` during the stream and
  `happy` / `confused` at the end. When cues are present the client never
  overrides them; three seconds after the sweep rests, the bot settles to
  `idle`.

Research notes (measured against `http://127.0.0.1:8001/v1`):

- `deepseek-v4.1-flash`, `qwen3.8-flash` and `hy4-flash` all followed the tag
  protocol in Chinese and English, emitted tags mid-chunk (`<celebrate` then
  `/>`), and `deepseek-v4.1-flash` often uses the shorthand `<happy/>`; the
  parser accepts both. `qwen3.8-flash` adds a space after each tag; `hy4-flash`
  separates sentences with newlines, which become lyric paragraphs.
- Tool calling works on the endpoint (`delta.tool_calls` streams in
  fragments), but a tool-call turn ends the stream with `finish_reason:
  tool_calls` and no text; directing several expressions during one answer
  would need extra round trips. Inline tags keep one stream for both text and
  expression.
- The model first streams `reasoning_content` (about 2 to 4 s) and then the
  answer content in a fast burst of small deltas. The reasoning is not
  discarded: it rolls in the lyric column as thinking lyrics until the answer
  starts (see Thinking lyrics).

## Thinking lyrics

While a turn has no answer text yet, the lyric column rolls the model's
thinking instead of leaving the stage empty — the same AMLL player, karaoke
sweep, blur and float as the answer:

- **Model reasoning**: the plain `llm:` backend reads `delta.reasoning_content`
  (also in the non-streaming fallback); the ADK backend reads `thought` parts;
  the Eino backend wraps its chat model in `reasoningTap` (`eino.go`), which
  copies every chunk's `ReasoningContent` to the stream sink. The ReAct agent
  consumes tool-calling rounds internally and never forwards their reasoning
  to its output stream, so the tap is what makes round-1 reasoning visible.
- **Tool calls**: `toolAuditMiddleware` narrates each call to the same sink —
  `正在调用 request_get · {"url": "https://example.com/"}` while the tool
  runs, then `request_get 返回了结果 · <preview>` or
  `request_get 出错了 · <error>`, each on its own lyric line between the
  reasoning of the two model rounds (previews collapse whitespace and are cut
  at 80 runes for args, 100 for result and error). The middleware emits the
  note before it runs the tool, so the line is on stage while the request is
  in flight.
- The demo backend streams its own thinking text during the 1.5 s pause before
  its answer, so the effect can be seen offline (`-llm ""`).
- The bot keeps its `thinking` face while waiting. Cue tags in thinking text
  are stripped and ignored.
- The first answer chunk replaces the thinking lyrics: `SetText` resets the
  player because the answer is not a prefix of the thinking, and the answer
  rolls in from the top. If the newest thinking chunk arrived less than 1.0 s
  of animation time earlier, the thinking stays on stage for that beat
  (`thinkMinShow` in `chatui.go`) so a tool-call note that lands right before
  the answer is readable instead of flashing by; the answer then takes over.
- Thinking lyrics keep up with the output and breathe: `AmLyricPlayer.SetChase`
  makes the karaoke clock follow the stream instead of the reading schedule —
  it runs at `(backlog + 40 ms) / 40 ms` times real time (capped at 240× and
  never below `thinkClockSpeed`, 2.5×), so a new line of reasoning or a
  tool-call note is highlighted and scrolled to within about 0.15 s, and the
  clock snaps onto the end of the text once it is within a few milliseconds.
  A fast step can jump over whole lines; each line is marked reached when the
  clock passes its start, and when nothing is left playing the newest reached
  line stays lit and becomes the scroll focus, so the column keeps following
  the stream instead of going dark between lines. `SetOpacity` pulses the
  whole column between `thinkOpacityMin` (0.45) and 1 over `thinkPulsePeriod`
  (1.4 s of animation time, so the Anim slider scales it) — dim, bright, dim —
  which reads as "still thinking". The answer is shown at reading pace (speed
  1, chase off) and full opacity.
- Thinking is display-only: `chatEvent.Thinking` accumulates into
  `chatSnapshot.Thinking`, never into the answer or the chat history, and
  `chat: done` logs the answer only.
- `einoBackend.Stream` runs `agent.Stream` on its own goroutine: the agent's
  `Stream` can block until the final answer's first output, and the thinking
  and tool events must reach the controller while the agent is still working.

## Logging (zap)

The app logs through `go.uber.org/zap` (`logging.go`). `main` calls
`initLogging(*logFile)` before anything else; tests and helpers start with
`zap.NewNop()`.

- Sink: `<user cache dir>/mochi/logs/mochi.log`, on Windows
  `%LOCALAPPDATA%\mochi\logs\mochi.log`. `-log PATH` writes elsewhere;
  `-log -` or `-log stderr` writes to stderr only. If the file cannot be opened
  the app falls back to stderr and logs the reason.
- Format: console encoder, ISO8601 timestamp, capital level, short caller
  (`chat.go:123`), message and fields, one line per event.
- Rotation: at start-up a log of 5 MB or more is renamed to `mochi.log.1`
  (replacing an older `.1`) and a fresh file is opened; within a run the file
  is appended to.
- Events at INFO/WARN: `mochi: start` (log path, pid), `chat: window` (backend,
  resolution, panel visibility), `chat: send` (backend, history size, prompt
  preview), `chat: done` / `chat: done with error` (duration, rune count,
  answer preview, error), `chat: stream failed`, `chat: backend switched`,
  `context: message edited` / `context: history cleared`, `panel: apply`
  (backend, base), `panel: models fetched` / `panel: models fetch failed`,
  `eino: backend built` (base, model, tool names), `eino: <tool> unavailable`
  when a tool cannot be built, `tool: call` (tool, call id, args preview) and
  `tool: result` / `tool: failed` (tool, call id, duration, ok, result
  preview, error), `chat: exit`. Startup failures go through `logger.Fatal`.
  Text previews collapse whitespace and are cut at 400 runes (240 for context
  previews); the API key is never logged.

```powershell
./_out/mochi.exe -eino -log _out/mochi.log
Get-Content _out/mochi.log -Tail 20
```

## Testing

`go test ./...` runs the unit and parity tests at the repository root. Tests
that call the local OpenAI-compatible provider (`http://127.0.0.1:8001/v1`) or
Bing skip themselves when the service is unreachable.

Headless captures and the character parity harness:

```powershell
go run . -llm "" -shot _out/shot.png -shotAt 150   # deterministic chat frame
go run . -frames 300 -snap _out/go_snap.json -png _out/go_png
```

`harness/parity.mjs` drives the JavaScript reference in headless Chrome on the
same virtual clock and RNG stream, and `harness/compare.mjs` diffs the two
snapshot files. `harness/serve.mjs` serves the replica page and parity page
locally. The harness scripts expect the read-only reference clones under
`_ref/`, and `harness/extract-geo.mjs` regenerates `assets/geo.json` from
`_ref/grok-icon-study` (run from the repository root).

## Attribution and licenses

- Character motion: [blessonism/grok-icon-study](https://github.com/blessonism/grok-icon-study),
  used as the reference for the port.
- Lyric player: logic ported from
  [amll-dev/applemusic-like-lyrics](https://github.com/amll-dev/applemusic-like-lyrics)
  (`packages/core/src/lyric-player`, `packages/core/src/utils/spring.ts`). AMLL
  is AGPL-3.0-only; its spring solver derives from MIT-licensed
  [pushkine](https://github.com/pushkine). No AMLL source files are vendored
  here; `_ref/` holds read-only reference clones.
- Ebiten and [ebitengine/debugui](https://github.com/ebitengine/debugui) are
  Apache-2.0 (debugui's layout derives from MIT-licensed Microui). The lyric
  text face is loaded at runtime from the OS
  (`msyh.ttc`, `segoeui.ttf`, PingFang, Noto Sans CJK, DejaVu Sans), falling
  back to the Go regular font.
