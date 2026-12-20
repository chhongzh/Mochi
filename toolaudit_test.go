package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/compose"
)

func TestToolAuditRecordsCalls(t *testing.T) {
	a := newToolAudit()
	id1 := a.begin("request_get", `{"url":"http://x/1"}`)
	// While the call runs it is listed as running.
	snap := a.snapshot()
	if len(snap) != 1 || !snap[0].Running || snap[0].ID != id1 || snap[0].Name != "request_get" || snap[0].Args != `{"url":"http://x/1"}` {
		t.Fatalf("snapshot while running = %+v", snap)
	}
	if ok, failed, running := a.counts(); ok != 0 || failed != 0 || running != 1 {
		t.Fatalf("counts while running = %d/%d/%d", ok, failed, running)
	}
	a.finish(id1, "the answer", nil)

	id2 := a.begin("python_execute", `{"code":"1/0"}`)
	a.finish(id2, "", errors.New("ZeroDivisionError"))
	// Unknown ids are ignored.
	a.finish(999, "nope", nil)

	snap = a.snapshot()
	if len(snap) != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
	// Newest first.
	if snap[0].ID != id2 || snap[0].Name != "python_execute" || snap[0].Running || snap[0].Err != "ZeroDivisionError" || snap[0].Result != "" {
		t.Errorf("newest entry = %+v", snap[0])
	}
	if snap[1].ID != id1 || snap[1].Running || snap[1].Err != "" || snap[1].Result != "the answer" || snap[1].Args != `{"url":"http://x/1"}` {
		t.Errorf("older entry = %+v", snap[1])
	}
	if snap[1].Duration < 0 || snap[0].Time.IsZero() {
		t.Errorf("duration/time not recorded: %+v", snap[1])
	}
	if ok, failed, running := a.counts(); ok != 1 || failed != 1 || running != 0 {
		t.Errorf("counts = %d/%d/%d, want 1/1/0", ok, failed, running)
	}

	a.clear()
	if len(a.snapshot()) != 0 {
		t.Error("clear left entries behind")
	}
	if ok, failed, running := a.counts(); ok+failed+running != 0 {
		t.Errorf("counts after clear = %d/%d/%d", ok, failed, running)
	}
	// Ids keep increasing after a clear.
	if id3 := a.begin("x", ""); id3 != id2+1 {
		t.Errorf("id after clear = %d, want %d", id3, id2+1)
	}
}

func TestToolAuditCap(t *testing.T) {
	a := newToolAudit()
	for i := 0; i < toolAuditCap+10; i++ {
		id := a.begin(fmt.Sprintf("tool%d", i), "")
		a.finish(id, "ok", nil)
	}
	snap := a.snapshot()
	if len(snap) != toolAuditCap {
		t.Fatalf("len(snapshot) = %d, want %d", len(snap), toolAuditCap)
	}
	if snap[0].Name != fmt.Sprintf("tool%d", toolAuditCap+9) {
		t.Errorf("newest = %q", snap[0].Name)
	}
	if last := snap[len(snap)-1]; last.Name != "tool10" || last.ID != 11 {
		t.Errorf("oldest kept = %+v, want tool10 (#11)", last)
	}
}

func TestToolAuditMiddleware(t *testing.T) {
	a := newToolAudit()
	mw := toolAuditMiddleware(a, nil)
	if mw.Invokable == nil {
		t.Fatal("middleware has no Invokable endpoint")
	}
	var inAuditDuringCall bool
	okNext := func(ctx context.Context, in *compose.ToolInput) (*compose.ToolOutput, error) {
		snap := a.snapshot()
		inAuditDuringCall = len(snap) == 1 && snap[0].Running && snap[0].Name == in.Name && snap[0].Args == in.Arguments
		return &compose.ToolOutput{Result: "status 200"}, nil
	}
	ep := mw.Invokable(okNext)
	out, err := ep(context.Background(), &compose.ToolInput{Name: "request_get", Arguments: `{"url":"u"}`, CallID: "c1"})
	if err != nil || out == nil || out.Result != "status 200" {
		t.Fatalf("endpoint returned %+v, %v", out, err)
	}
	if !inAuditDuringCall {
		t.Error("call was not recorded as running while the tool executed")
	}
	snap := a.snapshot()
	if len(snap) != 1 || snap[0].Name != "request_get" || snap[0].Args != `{"url":"u"}` || snap[0].Result != "status 200" || snap[0].Running || snap[0].Err != "" {
		t.Fatalf("audit after success = %+v", snap)
	}

	failNext := func(ctx context.Context, in *compose.ToolInput) (*compose.ToolOutput, error) {
		return &compose.ToolOutput{Result: "partial"}, errors.New("connection refused")
	}
	ep = mw.Invokable(failNext)
	if _, err := ep(context.Background(), &compose.ToolInput{Name: "duckduckgo_search", Arguments: `{"query":"go"}`, CallID: "c2"}); err == nil {
		t.Fatal("failing tool returned nil error")
	}
	snap = a.snapshot()
	if len(snap) != 2 || snap[0].Name != "duckduckgo_search" || snap[0].Running || !strings.Contains(snap[0].Err, "connection refused") || snap[0].Result != "partial" {
		t.Fatalf("audit after failure = %+v", snap[0])
	}
	if ok, failed, running := a.counts(); ok != 1 || failed != 1 || running != 0 {
		t.Errorf("counts = %d/%d/%d, want 1/1/0", ok, failed, running)
	}
	_ = time.Now()
}

// TestControllerToolAuditAccessor checks the controller exposes the audit and
// tool list only for backends that have them (the Eino agent).
func TestControllerToolAuditAccessor(t *testing.T) {
	c := newChatController(&fakeBackend{name: "plain"})
	if c.ToolAudit() != nil || c.ToolInventory() != nil {
		t.Fatal("plain backend should expose no tool audit")
	}
	eb, err := buildEinoBackend("127.0.0.1:1", "m", "")
	if err != nil {
		t.Fatal(err)
	}
	c.SetBackend(eb)
	if c.ToolAudit() != eb.ToolAudit() {
		t.Fatal("controller did not expose the Eino backend's audit")
	}
	if inv := c.ToolInventory(); len(inv) == 0 || inv[0] != eb.toolNames[0] {
		t.Fatalf("ToolInventory = %v, want %v", inv, eb.toolNames)
	}
	id := c.ToolAudit().begin("request_get", "{}")
	c.ToolAudit().finish(id, "ok", nil)
	if snap := c.ToolAudit().snapshot(); len(snap) != 1 || snap[0].Result != "ok" {
		t.Fatalf("snapshot via controller = %+v", snap)
	}
}
