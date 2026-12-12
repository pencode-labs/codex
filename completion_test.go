package main

import (
	"bytes"
	"encoding/json"
	"html"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pencode-labs/pencode/peb"
)

func completionInput(value string, caret int) peb.EditorEvent {
	return peb.EditorEvent{Kind: "input", Ref: "prompt", Value: value, Anchor: uint32(caret), Focus: uint32(caret)}
}

func pathResults(a *agent, query, paths string) peb.UIEvent {
	return peb.UIEvent{ID: "composer", Context: a.context, Event: peb.EditorEvent{
		Kind: "pathsearch", Ref: "completion-list", Value: query, Data: paths,
	}}
}

func TestMarkdownReferenceEscapesLabelsAndPaths(t *testing.T) {
	skill := skillOption{Name: `review [中文]`, Path: "/skills/space (dir)/SKILL.md"}
	skill.prepare()
	if want := `[review \[中文\]](/skills/space%20%28dir%29/SKILL.md)`; skill.reference != want {
		t.Fatalf("skill reference = %q, want %q", skill.reference, want)
	}
}

func TestCompletionToken(t *testing.T) {
	for _, test := range []struct {
		value, token string
		caret        int
		kind         byte
	}{
		{"/", "/", 1, '/'}, {" \n/model", "/model", 8, '/'},
		{"请检查 @中文.go 之后", "@中文.go", 10, '@'},
		{"@src/main.go tail", "@src/ma", 7, '@'},
		{"hello/", "", 6, 0}, {"a@b", "", 3, 0},
		{"https://example.com", "", 19, 0}, {"hello /new", "", 10, 0},
		{"", "", 0, 0}, {"@file ", "", 6, 0},
	} {
		t.Run(test.value, func(t *testing.T) {
			kind, start, end := completionToken(test.value, uint32(test.caret), uint32(test.caret))
			if kind != test.kind || kind != 0 && test.value[start:end] != test.token {
				t.Fatalf("token = %q %q; want %q %q", kind, test.value[start:end], test.kind, test.token)
			}
		})
	}
	if kind, _, _ := completionToken("@main.go", 1, 8); kind != 0 {
		t.Fatal("selected text opened completion")
	}
}

func TestSlashCompletionSkills(t *testing.T) {
	a := &agent{context: peb.ActionContext{ProjectPath: t.TempDir()}}
	for _, name := range []string{"code-review", "write-tests"} {
		skill := skillOption{Name: name, Path: filepath.Join(a.context.ProjectPath, ".agents", "skills", name, "SKILL.md"), Description: "项目技能"}
		skill.prepare()
		a.completion.skills = append(a.completion.skills, skill)
	}
	a.completion.skillsLoaded = true
	input := func(value string) {
		t.Helper()
		if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: completionInput(value, utf8.RuneCountInString(value))}}); err != nil {
			t.Fatal(err)
		}
	}
	key := func(data string) {
		t.Helper()
		event := completionInput(a.draft(), utf8.RuneCountInString(a.draft()))
		event.Kind, event.Data = "completion", data
		if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: event}}); err != nil {
			t.Fatal(err)
		}
	}
	input("/")
	if a.completion.count != 2 {
		t.Fatal("skills missing", a.completion.count)
	}
	view := a.composerView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, `data-pencode-completion="true"`) || !strings.Contains(view.HTML, `role="listbox"`) {
		t.Fatal("input is not connected to completion", view.HTML)
	}
	if strings.Count(view.HTML, `class="codex-completion-icon" src="resources/icons/layers-2.svg"`) != 2 || strings.Contains(view.HTML, `class="codex-completion-label">/`) {
		t.Fatal("skill suggestions must show icons instead of slash prefixes", view.HTML)
	}
	key("previous")
	if a.completion.selected != a.completion.count-1 {
		t.Fatal("previous did not wrap")
	}
	key("next")
	if a.completion.selected != 0 {
		t.Fatal("next did not wrap")
	}
	key("dismiss")
	input("/") // The host synchronizes the current draft before Enter.
	if a.draft() != "/" || a.completion.kind != 0 || strings.Contains(a.composerView().HTML, `role="listbox"`) {
		t.Fatal("dismiss changed draft or retained menu")
	}
	input("/code")
	if a.completion.count != 1 || a.completion.items[0].label != "code-review" {
		t.Fatal("skill filtering failed", a.completion)
	}
	key("accept")
	reference := a.completion.skills[0].reference + " "
	if !strings.HasPrefix(reference, "[code-review](") {
		t.Fatal("skill label retained a completion prefix", reference)
	}
	if a.completion.kind != 0 || a.draft() != reference || a.selected != nil || a.client != nil {
		t.Fatal("skill selection must insert its Markdown link without sending it", a.draft())
	}
	view = a.composerView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, `data-pencode-markdown-links`) || !strings.Contains(view.HTML, `data-pencode-caret="`+strconv.Itoa(utf8.RuneCountInString(reference))+`:`) || !strings.Contains(view.HTML, html.EscapeString(reference)+"</textarea>") {
		t.Fatal("skill Markdown or input caret missing", view.HTML)
	}
	input("/new")
	key("accept")
	if a.draft() != "/new" || a.completion.count != 0 {
		t.Fatal("built-in commands must not appear in the skill picker")
	}
	input("/does-not-exist")
	key("accept")
	if a.draft() != "/does-not-exist" || a.completion.count != 0 {
		t.Fatal("empty completion changed the draft")
	}
	input("ordinary text")
	if a.completion.kind != 0 {
		t.Fatal("ordinary text retained suggestions")
	}
}

func TestMentionCompletionInsertsLinkAtCaret(t *testing.T) {
	a := &agent{context: peb.ActionContext{ProjectPath: t.TempDir()}}
	value := "请检查 @src/中文，然后继续"
	// Search in the middle of a Chinese message and preserve the suffix.
	caret := utf8.RuneCountInString("请检查 @src/中文")
	a.setDraft(value)
	a.updateCompletion(completionInput(value, caret))
	if !hasElement(a.composerView().HTML, "div", "data-pencode-search-paths", "src/中文") {
		t.Fatal("missing project search request")
	}
	a.applyPathSearch(pathResults(a, "src/", "src/old.go"))
	if !a.completion.searching || a.completion.count != 0 {
		t.Fatal("stale search replaced the current query")
	}
	result := pathResults(a, "src/中文", "src/中文 [notes].go")
	if err := a.handleCommand(command{event: result}); err != nil {
		t.Fatal(err)
	}
	view := a.composerView()
	validateBindings(t, view)
	if !hasElement(view.HTML, "img", "data-pencode-file-icon", "src/中文 [notes].go") {
		t.Fatal(view.HTML)
	}
	if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "click", Ref: "completion/0"}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.draft(), `请检查 [中文 \[notes\].go](src/`) || !strings.HasSuffix(a.draft(), " ，然后继续") || strings.Contains(a.draft(), "@src/") {
		t.Fatal("mention corrupted surrounding text", a.draft())
	}
	if len(a.attachments) != 0 {
		t.Fatal("mention must only insert its Markdown link")
	}
	if a.completion.caret != utf8.RuneCountInString(strings.TrimSuffix(a.draft(), "，然后继续")) {
		t.Fatal("caret did not follow inserted mention", a.completion.caret)
	}
	// A previous project's asynchronous reply can arrive after switching.
	if err := a.setContext(peb.ActionContext{ProjectPath: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	a.updateCompletion(completionInput("@", 1))
	result.Event.Value = ""
	a.applyPathSearch(result)
	if a.completion.count != 0 || !a.completion.searching || !hasElement(a.composerView().HTML, "div", "data-pencode-search-paths", "") {
		t.Fatal("project switch retained file candidates")
	}
}

func TestMentionCompletionIncludesEmptyDirectories(t *testing.T) {
	a := &agent{context: peb.ActionContext{ProjectPath: t.TempDir()}}
	a.setDraft("查看 @目录 后续")
	a.updateCompletion(completionInput(a.draft(), utf8.RuneCountInString("查看 @目录")))
	a.applyPathSearch(pathResults(a, "目录", "src/空 [目录]/\x00目录.go"))
	if a.completion.count != 2 || a.completion.items[0].label != "空 [目录]" || !hasElement(a.composerView().HTML, "img", "data-pencode-file-icon", "src/空 [目录]/") {
		t.Fatal("directory icon or search ordering lost", a.completion)
	}
	if err := a.handleCompletion(peb.EditorEvent{Kind: "click", Data: "accept"}); err != nil {
		t.Fatal(err)
	}
	want := `查看 [空 \[目录\]/](src/%E7%A9%BA%20%5B%E7%9B%AE%E5%BD%95%5D/)  后续`
	if a.draft() != want || len(a.attachments) != 0 {
		t.Fatalf("directory mention = %q; want %q", a.draft(), want)
	}
}

func TestMentionCompletionPendingSearch(t *testing.T) {
	a := &agent{context: peb.ActionContext{ProjectPath: t.TempDir()}}
	accept := func(value string) {
		t.Helper()
		a.setDraft(value)
		e := completionInput(value, utf8.RuneCountInString(value))
		a.updateCompletion(e)
		e.Kind, e.Data = "completion", "accept"
		if err := a.handleCompletion(e); err != nil {
			t.Fatal(err)
		}
	}
	accept("@ma")
	a.applyPathSearch(pathResults(a, "ma", "src/main.go"))
	if a.draft() != "[main.go](src/main.go) " || a.completion.kind != 0 {
		t.Fatal("early confirmation lost the result", a.draft())
	}
	accept("@a")
	a.setDraft("@ab")
	a.updateCompletion(completionInput("@ab", 3))
	a.applyPathSearch(pathResults(a, "a", "a.go"))
	a.applyPathSearch(pathResults(a, "ab", "ab.go"))
	if a.draft() != "@ab" || a.completion.count != 1 {
		t.Fatal("changing the query retained a pending confirmation")
	}
	accept("@missing")
	a.applyPathSearch(pathResults(a, "missing", ""))
	if a.draft() != "@missing" || !strings.Contains(a.composerView().HTML, "没有匹配的项目文件或文件夹") {
		t.Fatal("empty results modified the draft or left search pending")
	}
	failure := pathResults(a, "missing", "")
	failure.Reason = "索引不可用"
	a.applyPathSearch(failure)
	if !strings.Contains(a.composerView().HTML, failure.Reason) {
		t.Fatal("search error was hidden")
	}
	accept("@src")
	a.dismissCompletion()
	a.applyPathSearch(pathResults(a, "src", "src/"))
	if a.draft() != "@src" || a.completion.kind != 0 {
		t.Fatal("dismissed search accepted a late result")
	}
}

func TestCompletionLinksSendVerbatimAndRetry(t *testing.T) {
	root := t.TempDir()
	c := &conversation{thread: thread{ID: "saved", Name: "task"}, context: peb.ActionContext{ProjectPath: root}, loaded: true}
	a := &agent{context: c.context, selected: c}
	skill := skillOption{Name: "review", Path: filepath.Join(root, "skill space", "SKILL.md")}
	skill.prepare()
	a.completion.skills, a.completion.skillsLoaded = []skillOption{skill}, true
	for _, token := range []string{"/review", "@notes", "@目录"} {
		a.setDraft(a.draft() + token)
		e := completionInput(a.draft(), utf8.RuneCountInString(a.draft()))
		a.updateCompletion(e)
		switch token {
		case "@notes":
			a.applyPathSearch(pathResults(a, "notes", "notes [a].md"))
		case "@目录":
			a.applyPathSearch(pathResults(a, "目录", "目录/"))
		}
		if a.completion.count != 1 {
			t.Fatal("missing completion", token, a.completion)
		}
		e.Kind, e.Data = "completion", "accept"
		if err := a.handleCompletion(e); err != nil {
			t.Fatal(err)
		}
	}
	prompt := a.draft() + "\n检查这些内容，保留  空格。\n"
	a.setDraft(prompt)
	var output bytes.Buffer
	a.client = &rpcClient{ctx: t.Context(), writer: json.NewEncoder(&output), messages: make(chan envelope, 2)}
	a.client.messages <- envelope{ID: json.RawMessage(`1`), Error: &rpcError{Code: -32000, Message: "retry"}}
	a.client.messages <- envelope{ID: json.RawMessage(`2`), Result: json.RawMessage(`{"turn":{"id":"turn","status":"completed"}}`)}
	if err := a.send(); err != nil || a.draft() != "" || c.busy || len(c.items) != 1 ||
		c.items[0].text.String() != prompt || !strings.Contains(c.items[0].sendError, "retry") {
		t.Fatal("failed send did not retain the Markdown message", err)
	}
	a.setDraft(prompt)
	if err := a.send(); err != nil || a.draft() != "" {
		t.Fatal("successful retry did not clear the draft", err)
	}
	decoder := json.NewDecoder(&output)
	for range 2 {
		var request struct {
			Method string
			Params struct{ Input []input }
		}
		if err := decoder.Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.Method != "turn/start" || len(request.Params.Input) != 1 || request.Params.Input[0].Type != "text" || request.Params.Input[0].Text != prompt {
			t.Fatalf("Markdown was changed or augmented before sending: %+v", request)
		}
	}
}

func TestCompletionDismissRestoresCaret(t *testing.T) {
	for _, value := range []string{"/review", "请检查 @中文.go 后缀"} {
		t.Run(value, func(t *testing.T) {
			a := &agent{context: peb.ActionContext{ProjectPath: t.TempDir()}}
			a.completion.skillsLoaded = true
			caret := utf8.RuneCountInString(strings.TrimSuffix(value, " 后缀"))
			event := completionInput(value, caret)
			a.setDraft(value)
			a.updateCompletion(event)
			if a.completion.kind == 0 {
				t.Fatal("completion did not open")
			}
			event.Kind, event.Data = "completion", "dismiss"
			if err := a.handleCompletion(event); err != nil {
				t.Fatal(err)
			}
			view := a.composerView()
			validateBindings(t, view)
			if a.draft() != value || strings.Contains(view.HTML, `role="listbox"`) || !strings.Contains(view.HTML, `data-pencode-caret="`+strconv.Itoa(caret)+`:`) {
				t.Fatal("dismiss did not close suggestions and restore focus at the original caret", view.HTML)
			}
			a.updateCompletion(completionInput(value, caret))
			if a.completion.kind != 0 {
				t.Fatal("restoring focus reopened dismissed suggestions")
			}
		})
	}
}

func TestCompletionRejectsChangedSelectionAndEscapesNames(t *testing.T) {
	a := &agent{}
	a.setDraft("/review")
	a.updateCompletion(completionInput(a.draft(), 7))
	event := completionInput(a.draft(), 0)
	event.Kind, event.Data = "completion", "accept"
	if err := a.handleCompletion(event); err != nil || a.draft() != "/review" || a.completion.kind != 0 {
		t.Fatal("stale completion changed the draft", err)
	}
	a.completion.kind, a.completion.count = '@', 1
	a.completion.items[0] = composerCandidate{label: `<script>`, detail: `" onmouseover="bad`}
	view := a.composerView()
	validateBindings(t, view)
	detail := matchingElements(view.HTML, "span", "class", "codex-completion-detail")
	if hasElement(view.HTML, "script") || !strings.Contains(view.HTML, "&lt;script&gt;") || len(detail) != 1 || len(detail[0].Children) != 1 || detail[0].Children[0].Data != a.completion.items[0].detail {
		t.Fatal("completion names were not escaped", view.HTML)
	}
	a.selectConversation(&conversation{})
	if a.completion.kind != 0 {
		t.Fatal("conversation switch retained completion")
	}
}

func TestCompletionWarmInputDoesNotAllocate(t *testing.T) {
	a := &agent{drafts: map[string]string{"": ""}}
	plain := completionInput("ordinary input", 14)
	if n := testing.AllocsPerRun(100, func() { a.setDraft(plain.Value); a.updateCompletion(plain) }); n != 0 {
		t.Fatalf("ordinary input allocated %g", n)
	}
	a.context.ProjectPath = t.TempDir()
	a.updateCompletion(completionInput("@", 1))
	first, second := completionInput("@ma", 3), completionInput("@main", 5)
	reply := pathResults(a, "main", "src/main.go")
	if n := testing.AllocsPerRun(100, func() {
		a.updateCompletion(first)
		a.updateCompletion(second)
		a.applyPathSearch(reply)
	}); n != 0 {
		t.Fatalf("file completion allocated %g", n)
	}
	if a.completion.count != 1 {
		t.Fatal("allocation check did not apply search results")
	}
	skill := skillOption{Name: "code-review", Description: "审查代码", Path: filepath.Join(t.TempDir(), "SKILL.md")}
	skill.prepare()
	a.completion.skills, a.completion.skillsLoaded = []skillOption{skill}, true
	first, second = completionInput("/co", 3), completionInput("/code", 5)
	if n := testing.AllocsPerRun(100, func() { a.updateCompletion(first); a.updateCompletion(second) }); n != 0 {
		t.Fatalf("skill filtering allocated %g", n)
	}
	if a.completion.count != 1 {
		t.Fatal("allocation check did not filter cached skills")
	}
}
