package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pencode-labs/pencode/peb"
)

func TestPersistentModelSelection(t *testing.T) {
	ctx := peb.ActionContext{ProjectPath: t.TempDir()}
	const model = "gpt-6.3-astra"
	a := &agent{context: ctx, publisher: &capturedUI{}, modelSettings: true,
		models: []modelOption{
			{Model: "other", SupportedReasoningEfforts: []reasoningEffortOption{{"high"}}},
			{Model: model, DefaultReasoningEffort: "high", SupportedReasoningEfforts: []reasoningEffortOption{{"high"}, {"persistent"}}},
		}}
	click := func(ref string) {
		t.Helper()
		if err := a.handleModelEvent(peb.EditorEvent{Kind: "click", Ref: ref}); err != nil {
			t.Fatal(err)
		}
	}
	click("model/other")
	if strings.Contains(a.modelsView().HTML, "持续模式") {
		t.Fatal("unsupported model offered persistent mode")
	}
	click("effort/persistent")
	if !a.modelSettings || a.model != "" {
		t.Fatal("accepted unsupported effort")
	}
	click("models-back")
	click("model/" + model)
	view := a.modelsView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, "∞ 持续模式") || !strings.Contains(view.HTML, "更多额度") || !hasElement(view.HTML, "button", "data-ref", "effort/persistent", "aria-checked", "false") {
		t.Fatal(view.HTML)
	}
	click("effort/persistent")
	a = &agent{publisher: &capturedUI{}, models: a.models, modelsLoaded: true}
	if err := a.setContext(ctx); err != nil || a.model != model || a.turnEffort() != "persistent" || !strings.Contains(a.composerView().HTML, "∞ 持续模式") {
		t.Fatal("failed to restore persistent selection", err)
	}
	a.modelSettings = true
	click("model/" + model)
	if !hasElement(a.modelsView().HTML, "button", "data-ref", "effort/persistent", "aria-checked", "true") {
		t.Fatal("persistent selection not marked")
	}
	click("effort/high")
	if a.turnEffort() != "high" || strings.Contains(a.composerView().HTML, "持续模式") {
		t.Fatal("ordinary effort did not exit persistent mode")
	}
}

func TestPersistentCompletions(t *testing.T) {
	a := &agent{model: "astra", modelsLoaded: true,
		models: []modelOption{{Model: "astra", SupportedReasoningEfforts: []reasoningEffortOption{{"persistent"}}}}}
	a.completion.skillsLoaded = true
	for _, command := range []string{"/persistent", "/goal"} {
		a.setDraft(command[:3])
		a.updateCompletion(completionInput(a.draft(), 3))
		view := a.composerView()
		validateBindings(t, view)
		if !strings.Contains(view.HTML, command) || !strings.Contains(view.HTML, "更多额度") {
			t.Fatal(view.HTML)
		}
		a.acceptCompletion()
		if a.draft() != command+" " || a.effort != "" {
			t.Fatal("command should only complete the draft", a.draft())
		}
	}
	a.model = "other"
	a.updateCompletion(completionInput("/per", 4))
	if a.completion.count != 0 {
		t.Fatal("offered persistent mode on unsupported model")
	}
}

func TestPersistentCommands(t *testing.T) {
	var output bytes.Buffer
	c := &conversation{thread: thread{ID: "thread", Name: "task", Model: "astra"}, loaded: true}
	a := &agent{selected: c, conversations: map[string]*conversation{c.ID: c}, modelsLoaded: true,
		models: []modelOption{{Model: "astra", IsDefault: true, DefaultReasoningEffort: "low", SupportedReasoningEfforts: []reasoningEffortOption{{"low"}, {"persistent"}}}}}
	a.client = &rpcClient{ctx: t.Context(), writer: json.NewEncoder(&output), messages: make(chan envelope, 1), handle: a.onMessage}
	for index, tc := range []struct{ prompt, want, effort string }{
		{"/persistent 检查日志", "检查日志", "persistent"},
		{"下一轮", "下一轮", "low"},
		{"  /goal\n监控构建", "监控构建", "persistent"},
		{"/goal/task", "/goal/task", "low"},
		{"普通 /persistent", "普通 /persistent", "low"},
	} {
		c.draft = tc.prompt
		a.client.messages <- envelope{ID: json.RawMessage{byte('1' + index)}, Result: json.RawMessage(`{"turn":{"id":"task","status":"inProgress"}}`)}
		if err := a.send(); err != nil {
			t.Fatal(err)
		}
		var request struct {
			Method string
			Params struct {
				Effort string
				Input  []input
			}
		}
		if err := json.Unmarshal(output.Bytes(), &request); err != nil || request.Method != "turn/start" || request.Params.Effort != tc.effort || len(request.Params.Input) != 1 || request.Params.Input[0].Text != tc.want || a.effort != "" {
			t.Fatal(tc, output.String(), err)
		}
		if strings.Contains(a.composerView().HTML, "∞ 持续模式") != (tc.effort == "persistent") {
			t.Fatal("incorrect active mode", tc)
		}
		output.Reset()
		a.onMessage(envelope{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"thread","turn":{"id":"task","status":"completed"}}`)})
	}
	c.draft = "/persistent"
	if err := a.send(); err == nil || c.draft == "" || output.Len() != 0 {
		t.Fatal("empty command sent")
	}
	a.model = "unsupported"
	c.draft = "/goal task"
	if err := a.send(); err != nil || output.Len() != 0 || c.busy || !strings.Contains(c.items[len(c.items)-1].sendError, "不支持持续模式") {
		t.Fatal("unsupported model started a turn", err)
	}
}

func TestPersistentSleep(t *testing.T) {
	c := &conversation{thread: thread{ID: "thread", ReasoningEffort: "persistent"}, loaded: true}
	a := &agent{selected: c, workspaceOpen: true, conversations: map[string]*conversation{c.ID: c}}
	notify := func(method, params string) {
		a.onMessage(envelope{Method: method, Params: json.RawMessage(params)})
	}
	notify("turn/started", `{"threadId":"thread","turn":{"id":"run","status":"inProgress"}}`)
	notify("item/completed", `{"threadId":"thread","item":{"type":"reasoning","id":"thought","summary":["检查进度"]}}`)
	notify("item/started", `{"threadId":"thread","item":{"type":"sleep","id":"pause","startedAtMs":1000,"durationMs":60000}}`)
	view := a.composerView()
	validateBindings(t, view)
	checkComposerAction(t, view, "stop")
	if !strings.Contains(view.HTML, "休息中，预计 "+time.Unix(61, 0).Format(time.TimeOnly)+" 自动继续") || strings.Contains(view.HTML, "codex-sweep-text") || a.progressVisible() {
		t.Fatal("waiting turn still thinking", view.HTML)
	}
	c.dirty = false
	if n := testing.AllocsPerRun(100, func() { a.updateProgress(time.Now().Add(time.Hour)) }); n != 0 || c.dirty {
		t.Fatal("sleep scheduled progress updates", n)
	}
	notify("item/completed", `{"threadId":"thread","item":{"type":"sleep","id":"pause","completedAtMs":61000}}`)
	if strings.Contains(a.composerView().HTML, "休息中") || !a.progressVisible() {
		t.Fatal("did not resume after sleep")
	}
	notify("item/started", `{"threadId":"thread","item":{"type":"sleep","id":"pause2","durationMs":60000}}`)
	notify("turn/completed", `{"threadId":"thread","turn":{"id":"run","status":"interrupted"}}`)
	view = a.composerView()
	checkComposerAction(t, view, "continue")
	if strings.Contains(view.HTML, "休息中") || c.busy {
		t.Fatal("interrupted sleep still active")
	}
}
