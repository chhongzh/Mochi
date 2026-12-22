# Mochi

Mochi (麻薯) is a desktop chat companion written in Go on
[Ebiten](https://github.com/hajimehoshi/ebiten). A small animated bot sits on
the left; streamed answers roll in on the right through a Go port of
[Apple Music-like Lyrics](https://github.com/amll-dev/applemusic-like-lyrics),
with karaoke-style highlighting, blur and spring scrolling.

The character motion is ported from
[blessonism/grok-icon-study](https://github.com/blessonism/grok-icon-study).

## Run

```bash
go run .
```

There is no default endpoint and no default model. Click **API 设置** below the
prompt box, fill in a Base URL and a Model, then press **Apply**. The panel also
holds the render resolution, fullscreen toggle, animation speed, model list,
Eino agent switch, tool audit and chat context editor.

**Apply** saves the endpoint to `<user config dir>/mochi/settings.json` (file
mode 0600) and the next run reconnects to it. Flags override the saved values.

Until an endpoint is configured, sending a message returns a short guide reply
that points at the settings button instead of making a network request.

```bash
go run . -llm http://127.0.0.1:8001/v1 -model deepseek-v4.1-flash
go run . -llm https://api.example.com/v1 -model some-model -llmKey sk-...
go run . -offline          # canned demo replies, no model
go run . -ask "你好"        # send a prompt automatically
```

## Flags

| flag | meaning |
| --- | --- |
| `-llm URL` | OpenAI-compatible base URL. Empty leaves the app unconfigured |
| `-model ID` | Model id, required with `-llm` |
| `-llmKey KEY` | Optional bearer token |
| `-eino` | Route through the Eino ReAct agent with web tools (default true) |
| `-offline` | Use the built-in demo replies |
| `-adk URL` | ADK api server base URL; overrides `-llm` |
| `-adkApp` / `-adkUser` / `-adkSession` | ADK ids, default `mochi` / `local` / `chat` |
| `-ui` | Start with the settings panel open |
| `-res SPEC` | `auto` or `WxH`, such as `1920x1080` |
| `-log PATH` | Log file; empty logs to stderr |
| `-ask TEXT -askAt N` | Send a prompt at frame N |
| `-shot PATH -shotAt N` | Save a PNG of frame N and exit |

## Backends

- **OpenAI-compatible** (`-llm`): `POST {base}/chat/completions` with
  `stream: true`. `delta.reasoning_content` is shown in the lyric column while
  the model thinks; `delta.content` becomes the answer.
- **Eino agent** (`-eino`, default): a CloudWeGo Eino ReAct agent over the same
  endpoint. Registered tools are `request_get`, `requests_post`,
  `requests_put`, `requests_delete`, `bing_search`, `wikipedia_search` and
  `sequentialthinking`. There are no file or command tools.

  `bing_search` prefers Brave's web results, falls back to Bing's RSS and HTML
  pages, and switches to the Brave Search API when `BRAVE_API_KEY` is set. A
  failing tool is returned to the model as an observation so the agent can try
  another source; after two consecutive failures it is told to answer directly
  and to mention that the tools are unavailable.
- **ADK** (`-adk`): speaks the ADK `api_server` REST surface directly.
- **Offline** (`-offline`): deterministic demo replies for screenshots and UI
  work.
- **Unconfigured**: the guide reply described above.

## Expression cues

The system prompt asks the model to start each sentence with a state tag such
as `<happy/>` or `<thinking/>`, and to add `<spin/>`, `<bounce/>` or
`<burst/>` for actions. The client parses the tags out of the stream and
switches the bot's face when the karaoke sweep reaches that sentence, so the
character reacts while the answer is being read rather than when the bytes
arrive. If a reply has no tags, the bot falls back to `working` during the
stream and `happy` or `confused` at the end.

## Layout

- `character.go`, `eyes.go`, `pose.go`, `fx.go`, `render.go`, `tables.go`,
  `mathx.go`, `tricks.go`: character state, overlays and renderer.
- `amll.go`, `amll_spring.go`, `lyric_shaders.go`: lyric player, springs and
  Kage shaders.
- `chat.go`, `eino.go`, `search.go`, `toolaudit.go`: backends, tools, audit log.
- `chatui.go`, `llmui.go`, `prompt.go`, `view.go`, `cues.go`: window, settings
  panel, prompt editor, render scaling and cue parsing.
- `main.go`: flags and entry points. `brand.go`: product name constants.

## Tests

```bash
go test ./...
```

Tests that need the network or a live provider skip by default. Set
`MOCHI_LIVE=1` to run them.

Headless captures and the parity harness:

```bash
go run . -offline -shot _out/shot.png -shotAt 150
go run . -frames 300 -snap _out/go_snap.json -png _out/go_png
```

`harness/parity.mjs` drives the JavaScript reference in headless Chrome and
`harness/compare.mjs` diffs the snapshots. The scripts expect read-only
reference clones under `_ref/`.

## Attribution

- Character motion: [blessonism/grok-icon-study](https://github.com/blessonism/grok-icon-study).
- Lyric player logic: [amll-dev/applemusic-like-lyrics](https://github.com/amll-dev/applemusic-like-lyrics),
  AGPL-3.0-only. Its spring solver derives from MIT-licensed
  [pushkine](https://github.com/pushkine). No AMLL source is vendored here.
- Ebiten and [debugui](https://github.com/ebitengine/debugui) are Apache-2.0.
- The lyric font is loaded from the OS, falling back to Go's regular font.
