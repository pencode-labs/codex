package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pencode-labs/pencode/peb"
)

func TestAttachmentsFollowDraftScope(t *testing.T) {
	a := &agent{context: peb.ActionContext{ProjectPath: "one"}}
	a.addAttachment("first.go")
	a.addAttachment("first.go")
	if len(a.attachments[a.attachmentScope()]) != 1 {
		t.Fatal("duplicate attachment")
	}
	a.selected = &conversation{thread: thread{ID: "saved"}}
	if len(a.attachments[a.attachmentScope()]) != 0 {
		t.Fatal("new draft attachment leaked into a conversation")
	}
	a.addAttachment("saved.go")
	a.selected = nil
	a.context.ProjectPath = "two"
	if len(a.attachments[a.attachmentScope()]) != 0 {
		t.Fatal("attachment leaked into another project")
	}
	a.context.ProjectPath = "one"
	view := a.composerView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, "first.go") || strings.Contains(view.HTML, "saved.go") {
		t.Fatal("draft attachment was not restored", view.HTML)
	}
	if n := testing.AllocsPerRun(100, func() {
		a.addAttachment("first.go")
		attachmentPrompt("task", nil)
	}); n != 0 {
		t.Fatalf("unchanged attachments allocate: %g", n)
	}
	a.removeAttachment("-1")
	a.removeAttachment("1")
	if len(a.attachments[a.attachmentScope()]) != 1 {
		t.Fatal("invalid removal changed attachments")
	}
	a.removeAttachment("0")
	if _, ok := a.attachments[a.attachmentScope()]; ok {
		t.Fatal("empty attachment draft retained")
	}
}

func TestPickedFilesPreserveDraftAndEscapeNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes & context.txt")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a := &agent{}
	a.setDraft("保留草稿")
	event := peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "pick", Ref: "add-file", InputType: "files", Data: path}}
	if err := a.handleCommand(command{event: event}); err != nil {
		t.Fatal(err)
	}
	view := a.composerView()
	validateBindings(t, view)
	if a.draft() != "保留草稿" || !strings.Contains(view.HTML, "notes &amp; context.txt") ||
		!hasElement(view.HTML, "button", "data-ref", "add-file", "data-pencode-action", "pick-files") {
		t.Fatal(view.HTML)
	}
	event.Event.InputType, event.Event.Data = "error", "dialog unavailable"
	if err := a.handleCommand(command{event: event}); err == nil || !strings.Contains(err.Error(), event.Event.Data) || a.draft() != "保留草稿" || len(a.attachments[a.attachmentScope()]) != 1 {
		t.Fatal("picker failure lost draft or attachments", err)
	}
	if prompt := attachmentPrompt("review", []string{path, "line\nbreak.go"}); !strings.HasPrefix(prompt, "review\n\n附加文件") || !strings.Contains(prompt, `line\nbreak.go`) {
		t.Fatal("file references were not included or quoted", prompt)
	}
}

func TestPastedAndDroppedFiles(t *testing.T) {
	root := t.TempDir()
	video, doc := filepath.Join(root, "演示 视频.mp4"), filepath.Join(root, "notes & more.pdf")
	for _, name := range []string{video, doc} {
		if err := os.WriteFile(name, []byte{0, 255}, 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := &agent{context: peb.ActionContext{ProjectPath: root}}
	key := a.attachmentScope()
	event := peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "paste", Ref: "prompt", InputType: "files", Data: video + "\x00" + doc, Value: "保留草稿"}}
	if err := a.handleCommand(command{event: event}); err != nil {
		t.Fatal(err)
	}
	if got := a.attachments[key]; len(got) != 2 || got[0] != video || got[1] != doc || a.draft() != event.Event.Value {
		t.Fatal("paste lost files or text", got, a.draft())
	}
	a.removeAttachment("0")
	event.Event.Kind = "drop"
	if err := a.handleCommand(command{event: event}); err != nil {
		t.Fatal(err)
	}
	view := a.composerView()
	validateBindings(t, view)
	if len(a.attachments[key]) != 2 || !strings.Contains(view.HTML, "data-pencode-paste-files") ||
		!strings.Contains(view.HTML, "演示 视频.mp4") || !strings.Contains(view.HTML, "notes &amp; more.pdf") {
		t.Fatal("drop lost names or attached duplicate paths", view.HTML)
	}
	event.Event.Data = root
	if err := a.handleCommand(command{event: event}); err == nil || len(a.attachments[key]) != 2 {
		t.Fatal("accepted a directory")
	}
}

func TestAttachmentUploadStaysWithOriginalDraft(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "recording.mov")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	a := &agent{context: peb.ActionContext{ProjectPath: root}}
	key := a.attachmentScope()
	event := peb.UIEvent{ID: "composer", Reason: "1", Event: peb.EditorEvent{Kind: "drop", Ref: "prompt", InputType: "upload", Value: "first"}}
	if err := a.handleCommand(command{event: event}); err != nil || !a.uploading() || a.send() == nil {
		t.Fatal("upload did not guard submission", err)
	}
	view := a.composerView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, "正在上传附件") || strings.Contains(view.HTML, `data-ref="send"`) {
		t.Fatal("pending upload offers send or hides upload status")
	}
	a.setDraft("updated")
	a.selectConversation(&conversation{thread: thread{ID: "other"}, draft: "separate"})
	event.Event.InputType, event.Event.Data, event.Event.Value = "files", file, ""
	if err := a.handleCommand(command{event: event}); err != nil || a.draft() != "separate" || len(a.attachments[a.attachmentScope()]) != 0 {
		t.Fatal("upload changed another draft", err)
	}
	a.selectConversation(nil)
	if a.draft() != "updated" || a.uploading() || len(a.attachments[key]) != 1 || a.attachments[key][0] != file {
		t.Fatal("upload lost original draft", a.attachments)
	}
	event.Event = peb.EditorEvent{Kind: "paste", Ref: "prompt", InputType: "upload", Value: a.draft()}
	if err := a.handleCommand(command{event: event}); err != nil {
		t.Fatal(err)
	}
	event.Event.InputType, event.Event.Value, event.Event.Data = "error", "", "连接断开"
	if err := a.handleCommand(command{event: event}); err == nil || a.uploading() || a.draft() != "updated" || len(a.attachments[key]) != 1 {
		t.Fatal("failed upload blocked sending or changed draft", err)
	}
}

func TestAttachmentHistoryAndCopy(t *testing.T) {
	root := t.TempDir()
	files := []string{filepath.Join(root, "飞书 & 录屏.mp4"), filepath.Join(root, "report.pdf")}
	for _, prompt := range []string{"", "看一下 **视频**\n  保留格式"} {
		text := attachmentPrompt(prompt, files)
		for _, item := range []threadItem{
			{ID: "direct", Type: "userMessage", Text: text},
			{ID: "history", Type: "userMessage", Content: []input{{Type: "text", Text: text}}},
		} {
			i := newChatItem(item, true)
			i.replace(item, true)
			a := &agent{selected: &conversation{items: []*chatItem{i}}}
			view := a.composerView()
			validateBindings(t, view)
			if i.text.String() != prompt || len(i.attachments) != 2 || i.attachments[0] != files[0] || i.attachments[1] != files[1] ||
				strings.Contains(i.html, "请读取这些文件") || !hasElement(i.html, "div", "class", "codex-attachment", "title", files[0]) ||
				!hasElement(i.html, "img", "data-pencode-file-icon", filepath.Base(files[0])) ||
				!strings.Contains(i.html, ">飞书 &amp; 录屏.mp4</span>") || !strings.Contains(i.html, ">report.pdf</span>") {
				t.Fatal("attachment history leaked the prompt or lost files", i.html)
			}
			if strings.Contains(i.html, "codex-user-bubble") != (prompt != "") || strings.Contains(i.html, "data-pencode-copy") != (prompt != "") ||
				prompt != "" && !hasElement(i.html, "button", "data-pencode-copy", prompt) {
				t.Fatal("copy or bubble included attachments", i.html)
			}
		}
	}
}

func TestAttachmentTextRequiresCompleteUserBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	wire := attachmentPrompt("原文", []string{path})
	for _, text := range []string{"原文 " + path, wire + "\n继续", wire + "\n- broken", attachmentPrompt("原文", []string{"relative.txt"})} {
		i := newChatItem(threadItem{Type: "userMessage", Text: text}, true)
		if i.text.String() != text || len(i.attachments) != 0 {
			t.Fatal("ordinary user text was hidden", text)
		}
	}
	i := newChatItem(threadItem{Type: "agentMessage", Text: wire}, true)
	if i.text.String() != wire || len(i.attachments) != 0 {
		t.Fatal("agent reply was treated as attachments")
	}
}
