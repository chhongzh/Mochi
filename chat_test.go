package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestOpenAIBackendStreamsLocalModel exercises the OpenAI-compatible backend
// and the chat controller against the local provider. It is skipped when the
// endpoint is not listening.
func TestOpenAIBackendStreamsLocalModel(t *testing.T) {
	const base = "http://127.0.0.1:8001/v1"
	probe := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := probe.Get(base + "/models")
	if err != nil {
		t.Skipf("local OpenAI-compatible provider not reachable at %s: %v", base, err)
	}
	resp.Body.Close()

	b := newOpenAIBackend(base, "deepseek-v4.1-flash", "")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ch, err := b.Stream(ctx, []chatMsg{{Role: "user", Text: "用一句话介绍你自己。"}})
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	chunks, done := 0, false
	for ev := range ch {
		if ev.Err != nil {
			t.Fatalf("stream error: %v", ev.Err)
		}
		if ev.Text != "" {
			chunks++
			sb.WriteString(ev.Text)
		}
		if ev.Done {
			done = true
		}
	}
	if !done {
		t.Fatal("stream ended without a Done event")
	}
	text := strings.TrimSpace(sb.String())
	if text == "" {
		t.Fatal("empty answer")
	}
	if !utf8.ValidString(text) {
		t.Fatalf("answer is not valid UTF-8: %q", text)
	}
	if chunks < 2 {
		t.Fatalf("expected the answer to arrive as streamed deltas, got %d chunk(s): %q", chunks, text)
	}
	t.Logf("live reply in %d chunks: %q", chunks, text)

	// Same path the UI uses: controller.Send -> streaming deltas -> chatDone.
	ctrl := newChatController(b)
	ctrl.Send("你好")
	deadline := time.Now().Add(60 * time.Second)
	for {
		s := ctrl.Snapshot()
		if s.Status == chatDone {
			if s.Err != nil {
				t.Fatalf("controller error: %v", s.Err)
			}
			if strings.TrimSpace(s.Answer) == "" {
				t.Fatal("controller finished with an empty answer")
			}
			t.Logf("controller answer: %q", s.Answer)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("controller still %v after 60s (partial %q)", s.Status, s.Answer)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
