package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
)

func testImageURL(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 320, 200))); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestPastedImagesFollowDraftAndCanBeRemoved(t *testing.T) {
	a := &agent{context: peb.ActionContext{ProjectPath: "one"}}
	e := peb.EditorEvent{Kind: "paste", Ref: "prompt", InputType: "image/png", Data: testImageURL(t), Value: "看这张图"}
	if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: e}}); err != nil {
		t.Fatal(err)
	}
	images := a.images[a.attachmentScope()]
	if len(images) != 1 || images[0].url != e.Data || a.draft() != e.Value {
		t.Fatal("paste lost image bytes or current text")
	}
	data, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(images[0].preview, "data:image/png;base64,"))
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 160 || config.Height != 100 {
		t.Fatal("preview did not preserve aspect ratio", config, err)
	}
	view := a.composerView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, `data-pencode-paste-images`) || !strings.Contains(view.HTML, images[0].preview) || !strings.Contains(view.HTML, `data-ref="remove-image/0"`) {
		t.Fatal("missing paste support, preview or remove action")
	}
	if !strings.Contains(view.HTML, `data-ref="preview-image/0"`) {
		t.Fatal("thumbnail has no separate preview action")
	}
	a.selected = &conversation{thread: thread{ID: "other"}}
	if len(a.images[a.attachmentScope()]) != 0 {
		t.Fatal("image leaked into another conversation")
	}
	a.selected = nil
	a.context.ProjectPath = "two"
	if len(a.images[a.attachmentScope()]) != 0 {
		t.Fatal("image leaked into another project")
	}
	a.context.ProjectPath = "one"
	a.removeImage("-1")
	a.removeImage("1")
	if len(a.images[a.attachmentScope()]) != 1 {
		t.Fatal("invalid removal changed images")
	}
	if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "click", Ref: "remove-image/0"}}}); err != nil {
		t.Fatal(err)
	}
	if len(a.images) != 0 || a.draft() != e.Value {
		t.Fatal("removal lost text or retained image")
	}
}

func TestImagePreviewDoesNotRemoveDraft(t *testing.T) {
	updates := make(chan peb.UI, 2)
	a := &agent{publisher: syncPublisher{updates: updates}, context: peb.ActionContext{ID: "chat", ProjectPath: "one"}}
	src := image.NewNRGBA(image.Rect(0, 0, 3200, 200))
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, src); err != nil {
		t.Fatal(err)
	}
	source := "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes())
	if err := a.pasteImage(peb.EditorEvent{InputType: "image/png", Data: source, Value: "保留草稿"}); err != nil {
		t.Fatal(err)
	}
	click := func(ref string) {
		t.Helper()
		if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "click", Ref: ref}}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, index := range []string{"-1", "1", "invalid"} {
		click("preview-image/" + index)
	}
	if len(updates) != 0 {
		t.Fatal("invalid image index opened a preview")
	}
	click("preview-image/0")
	if len(updates) != 1 {
		t.Fatal("image click did not open a preview")
	}
	ui := <-updates
	if ui.ID != "image-preview" || ui.Kind != peb.Dialog || ui.Context != a.context || ui.Placement.Mode != peb.PositionDefault || ui.View == nil {
		t.Fatal("preview must be a centered, host-owned dialog", ui)
	}
	validateBindings(t, ui.View)
	previewImages := matchingElements(ui.View.HTML, "img", "alt", "图片预览")
	if len(previewImages) != 1 {
		t.Fatal("missing preview image")
	}
	preview, ok := strings.CutPrefix(previewImages[0].AttrValue("src"), "data:image/png;base64,")
	data, err := base64.StdEncoding.DecodeString(preview)
	if !ok || err != nil {
		t.Fatal("preview did not contain an inline image", err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width != 1600 || config.Height != 100 {
		t.Fatal("large preview lost aspect ratio or exceeded host limits", config, err)
	}
	if err := a.handleCommand(command{event: peb.UIEvent{ID: ui.ID, Event: peb.EditorEvent{Kind: "close"}}}); err != nil {
		t.Fatal(err)
	}
	images := a.images[a.attachmentScope()]
	if len(images) != 1 || images[0].url != source || a.draft() != "保留草稿" {
		t.Fatal("opening or closing the preview changed the draft")
	}
	click("remove-image/0")
	if len(a.images) != 0 || a.draft() != "保留草稿" || strings.Contains(a.composerView().HTML, `data-ref="preview-image/0"`) {
		t.Fatal("remove button retained image data or changed the draft")
	}
}

func TestSendImagesWithTextAndRetry(t *testing.T) {
	for _, prompt := range []string{"解释图片", ""} {
		t.Run(prompt, func(t *testing.T) {
			var output bytes.Buffer
			client := &rpcClient{ctx: t.Context(), writer: json.NewEncoder(&output), messages: make(chan envelope, 2)}
			client.messages <- envelope{ID: json.RawMessage(`1`), Error: &rpcError{Code: -32000, Message: "retry"}}
			client.messages <- envelope{ID: json.RawMessage(`2`), Result: json.RawMessage(`{"turn":{"id":"turn","status":"completed"}}`)}
			c := &conversation{thread: thread{ID: "saved", Name: "task"}, loaded: true}
			a := &agent{client: client, selected: c}
			source := testImageURL(t)
			if err := a.pasteImage(peb.EditorEvent{InputType: "image/png", Data: source, Value: prompt}); err != nil {
				t.Fatal(err)
			}
			if err := a.send(); err != nil || c.draft != "" || len(a.images) != 0 || c.busy {
				t.Fatal("failed send left input in the composer", err)
			}
			if len(c.items) != 1 || len(c.items[0].images) != 1 || c.items[0].images[0].url != source || c.items[0].sendError == "" {
				t.Fatal("failed send did not keep the image in the transcript")
			}
			if err := a.pasteImage(peb.EditorEvent{InputType: "image/png", Data: source, Value: prompt}); err != nil {
				t.Fatal(err)
			}
			if err := a.send(); err != nil || c.draft != "" || len(a.images) != 0 {
				t.Fatal("successful retry must clear the draft and images", err)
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
				parts := request.Params.Input
				if prompt != "" {
					if len(parts) == 0 || parts[0].Text != prompt {
						t.Fatal("missing image prompt")
					}
					parts = parts[1:]
				}
				if request.Method != "turn/start" || len(parts) != 1 || parts[0].Type != "image" || parts[0].URL != source {
					t.Fatalf("image was not sent alongside text: %+v", request)
				}
			}
		})
	}
}

func TestFailedImageSendStaysInNewChat(t *testing.T) {
	var output bytes.Buffer
	client := &rpcClient{ctx: t.Context(), writer: json.NewEncoder(&output), messages: make(chan envelope, 3)}
	client.messages <- envelope{ID: json.RawMessage(`1`), Error: &rpcError{Code: -32000, Message: "thread unavailable"}}
	client.messages <- envelope{ID: json.RawMessage(`2`), Result: json.RawMessage(`{"thread":{"id":"new","name":"task"}}`)}
	client.messages <- envelope{ID: json.RawMessage(`3`), Result: json.RawMessage(`{"turn":{"id":"turn","status":"inProgress"}}`)}
	a := &agent{client: client, conversations: make(map[string]*conversation)}
	if err := a.pasteImage(peb.EditorEvent{InputType: "image/png", Data: testImageURL(t), Value: "task"}); err != nil {
		t.Fatal(err)
	}
	if err := a.send(); err != nil || a.selected == nil || a.selected.ID != "" || len(a.selected.items) != 1 || len(a.images) != 0 {
		t.Fatal("failed thread creation did not retain the message locally", err)
	}
	view := a.composerView()
	if !strings.Contains(view.HTML, "编辑并重发") || strings.Contains(view.HTML, "thread unavailable") || !strings.Contains(view.HTML, `alt="已发送图片"`) {
		t.Fatal("new chat did not show the failed image and retry action with details collapsed", view.HTML)
	}
	failed := a.selected.items[0]
	a.setDraft("separate draft")
	a.addAttachment("separate.go")
	questionEvent(t, a, "edit-message/"+failed.data.ID, "click", "")
	questionEvent(t, a, "message-edit-text", "input", "modified task")
	questionEvent(t, a, "message-edit-form", "submit", "")
	if a.selected.ID != "new" || a.selected.draft != "separate draft" || len(a.attachments[a.attachmentScope()]) != 1 ||
		len(a.selected.items) != 1 || a.selected.items[0].text.String() != "modified task" || len(a.selected.items[0].images) != 1 {
		t.Fatal("retry in a new chat lost its prompt, image or separate draft")
	}
}

func TestImageMessagesAndInvalidPastes(t *testing.T) {
	source := testImageURL(t)
	i := newChatItem(threadItem{Type: "userMessage", Content: []input{{Type: "text", Text: "task"}, {Type: "image", URL: source}}}, true)
	var b markup.Builder
	i.render(&b, "", "")
	if !strings.Contains(b.String(), "task") || !strings.Contains(b.String(), `alt="已发送图片"`) || i.data.Content != nil {
		t.Fatal("message lost image preview or retained large payload")
	}
	a := &agent{}
	for _, data := range []string{"data:image/png;base64,broken", "data:image/svg+xml;base64,PHN2Zz4=", "https://example.com/image.png", strings.Repeat("x", peb.MaxDocument+1)} {
		if err := a.pasteImage(peb.EditorEvent{InputType: "image/png", Data: data, Value: "keep"}); err == nil || len(a.images) != 0 || a.draft() != "keep" {
			t.Fatal("invalid image was accepted or lost text", err)
		}
	}
	if err := a.pasteImage(peb.EditorEvent{InputType: "error", Data: "too large", Value: "keep"}); err == nil || err.Error() != "too large" {
		t.Fatal("paste error was hidden", err)
	}
}

func TestSentImagePreviewsSurviveCachedRendersAndHistory(t *testing.T) {
	source := testImageURL(t)
	for _, prompt := range []string{"看 [目录](./)", ""} {
		for _, history := range []bool{false, true} {
			t.Run(prompt+strconv.FormatBool(history), func(t *testing.T) {
				updates := make(chan peb.UI, 2)
				c := &conversation{thread: thread{ID: "thread"}}
				a := &agent{selected: c, conversations: map[string]*conversation{c.ID: c}, publisher: syncPublisher{updates: updates}}
				item := threadItem{ID: `user/"1`, Type: "userMessage", Content: []input{
					{Type: "text", Text: prompt}, {Type: "image", URL: source}, {Type: "image", URL: source},
				}}
				if history {
					a.reconcileObserved(c, []turn{{ID: "turn", Status: "completed", Items: []threadItem{item}}})
				} else {
					params, err := json.Marshal(map[string]any{"threadId": c.ID, "item": item})
					if err != nil {
						t.Fatal(err)
					}
					a.onMessage(envelope{Method: "item/completed", Params: params})
				}
				view := a.composerView()
				validateBindings(t, view)
				fragment := c.items[0].html
				if strings.Count(fragment, `alt="已发送图片"`) != 2 || strings.Contains(fragment, `class="codex-user-bubble"`) != (prompt != "") {
					t.Fatal("sent images or text bubble were lost", fragment)
				}
				if prompt != "" && strings.Index(fragment, `class="codex-message-images"`) > strings.Index(fragment, `class="codex-user-bubble"`) {
					t.Fatal("sent images must precede the text bubble", fragment)
				}
				c.items = append([]*chatItem{newChatItem(threadItem{ID: "older", Type: "userMessage", Text: "old"}, true)}, c.items...)
				validateBindings(t, a.composerView())
				if c.items[1].html != fragment {
					t.Fatal("unchanged message preview was regenerated")
				}
				click := func(ref string) {
					t.Helper()
					if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "click", Ref: "preview-message-image/" + ref}}}); err != nil {
						t.Fatal(err)
					}
				}
				for _, ref := range []string{"-1/" + item.ID, "2/" + item.ID, "invalid/" + item.ID, "0/missing", "0"} {
					click(ref)
				}
				if len(updates) != 0 {
					t.Fatal("invalid message image opened a preview")
				}
				for index := range 2 {
					click(strconv.Itoa(index) + "/" + item.ID)
					preview := <-updates
					if preview.ID != "image-preview" || preview.Kind != peb.Dialog || !strings.Contains(preview.View.HTML, source) {
						t.Fatal("sent image preview must use the original, not the thumbnail", preview)
					}
				}
			})
		}
	}
}

func TestSelectedImageUsesLocalImageAndRestoresThumbnail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "图片 & notes.png")
	writeViewedImage(t, path)
	var output bytes.Buffer
	client := &rpcClient{ctx: t.Context(), writer: json.NewEncoder(&output), messages: make(chan envelope, 1)}
	client.messages <- envelope{ID: json.RawMessage(`1`), Result: json.RawMessage(`{"turn":{"id":"turn","status":"completed"}}`)}
	c := &conversation{thread: thread{ID: "saved", Name: "task"}, loaded: true}
	a := &agent{client: client, selected: c}
	event := peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "pick", Ref: "add-file", InputType: "files", Data: path + "\x00" + path}}
	if err := a.receiveFiles(event); err != nil {
		t.Fatal(err)
	}
	view := a.composerView()
	validateBindings(t, view)
	if len(a.images[a.attachmentScope()]) != 1 || len(a.attachments) != 0 || !hasElement(view.HTML, "button", "title", path, "data-ref", "preview-image/0") {
		t.Fatal("did not show a single image preview")
	}
	if err := a.send(); err != nil {
		t.Fatal(err)
	}
	var req struct{ Params struct{ Input []input } }
	if err := json.Unmarshal(output.Bytes(), &req); err != nil || len(req.Params.Input) != 1 || req.Params.Input[0].Type != "localImage" || req.Params.Input[0].Path != path {
		t.Fatal("wrong native image input", err, output.String())
	}
	i := newChatItem(threadItem{ID: "image", Type: "userMessage", Content: req.Params.Input}, true)
	c.items = []*chatItem{i}
	view = a.composerView()
	validateBindings(t, view)
	if !hasElement(view.HTML, "button", "title", path, "data-ref", "preview-message-image/0/image") || i.images[0].preview == "" || strings.Contains(i.html, "codex-user-bubble") {
		t.Fatal("history lost local image preview", i.html)
	}
}
