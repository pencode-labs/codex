package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
)

type attachmentScope struct{ project, thread string }

func (a *agent) attachmentScope() attachmentScope {
	key := attachmentScope{project: a.context.ProjectPath}
	if a.selected != nil {
		key.thread = a.selected.ID
	}
	return key
}

func (a *agent) addAttachment(path string) {
	a.attachPath(a.attachmentScope(), path)
}

func (a *agent) attachPath(key attachmentScope, path string) {
	if slices.Contains(a.attachments[key], path) {
		return
	}
	if a.attachments == nil {
		a.attachments = make(map[attachmentScope][]string)
	}
	a.attachments[key] = append(a.attachments[key], path)
	a.workspaceDirty = true
}

func (a *agent) uploading() bool {
	current := a.attachmentScope()
	for _, scope := range a.uploads {
		if scope == current {
			return true
		}
	}
	return false
}

func (a *agent) receiveFiles(e peb.UIEvent) error {
	event, key := e.Event, a.attachmentScope()
	if e.Reason == "" || event.InputType == "upload" {
		if event.Kind != "pick" {
			a.setDraft(event.Value)
		}
		a.dismissCompletion()
		if event.InputType == "upload" {
			if a.uploads == nil {
				a.uploads = make(map[string]attachmentScope)
			}
			a.uploads[e.Reason] = key
			a.workspaceDirty = true
			return nil
		}
	} else {
		// A transfer may finish after typing, switching threads or closing a project.
		var ok bool
		key, ok = a.uploads[e.Reason]
		if !ok {
			return nil
		}
		delete(a.uploads, e.Reason)
		a.workspaceDirty = true
	}
	if event.InputType == "error" {
		if e.Reason == "" {
			return fmt.Errorf("无法添加文件：%s", event.Data)
		}
		return fmt.Errorf("附件上传失败：%s", event.Data)
	}
	var first error
	for name := range strings.SplitSeq(event.Data, "\x00") {
		name = filepath.Clean(name)
		info, err := os.Stat(name)
		if err != nil || !filepath.IsAbs(name) || !info.Mode().IsRegular() {
			if first == nil {
				first = fmt.Errorf("无法添加文件，请选择可访问的普通文件：%s", name)
			}
			continue
		}
		if !a.attachImageFile(key, name) {
			a.attachPath(key, name)
		}
	}
	return first
}

func (a *agent) removeAttachment(index string) {
	n, err := strconv.Atoi(index)
	key := a.attachmentScope()
	files := a.attachments[key]
	if err != nil || n < 0 || n >= len(files) {
		return
	}
	files = slices.Delete(files, n, n+1)
	if len(files) == 0 {
		delete(a.attachments, key)
	} else {
		a.attachments[key] = files
	}
	a.workspaceDirty = true
}

const attachmentHeader = "\n\n附加文件（请读取这些文件作为本次任务的上下文）："

// File references use the workspace server's paths, including for remote
// projects. Leave file reads to Codex under the selected permission policy.
func attachmentPrompt(prompt string, files []string) string {
	if len(files) == 0 {
		return prompt
	}
	var b strings.Builder
	b.Grow(len(prompt) + len(attachmentHeader) + len(files[0]) + 5)
	b.WriteString(prompt)
	b.WriteString(attachmentHeader)
	for _, path := range files {
		b.WriteString("\n- ")
		b.WriteString(strconv.Quote(path))
	}
	return b.String()
}

// Only a complete, trailing list of quoted absolute paths is an attachment
// block. History may outlive uploaded files, so never stat these references.
func splitAttachments(text string, dst []string) (string, []string) {
	start := strings.LastIndex(text, attachmentHeader+"\n- ")
	if start < 0 {
		return text, dst
	}
	files := dst
	for quoted := range strings.SplitSeq(text[start+len(attachmentHeader+"\n- "):], "\n- ") {
		if !strings.HasPrefix(quoted, `"`) {
			return text, dst
		}
		path, err := strconv.Unquote(quoted)
		if err != nil || !filepath.IsAbs(path) || strings.IndexByte(path, 0) >= 0 {
			return text, dst
		}
		files = append(files, path)
	}
	return text[:start], files
}

func (i *chatItem) appendMessageText(text string) {
	if i.data.Type == "userMessage" {
		text, i.attachments = splitAttachments(text, i.attachments)
	}
	appendText(&i.text, text)
}

func renderAttachments(b *markup.Builder, bindings []peb.EditorBinding, files []string, id string, removable bool) []peb.EditorBinding {
	if len(files) == 0 {
		return bindings
	}
	b.Open("div", "class", "codex-attachments", "aria-label", "附加文件")
	for index, path := range files {
		name := filepath.Base(path)
		suffix := strconv.Itoa(index)
		if removable {
			ref := "remove-file/" + suffix
			b.Open("button", "class", "codex-attachment", "type", "button", "data-ref", ref, "title", path, "aria-label", "移除文件 "+name)
			bindings = append(bindings, peb.EditorBinding{Ref: ref, Kind: "click"})
		} else {
			b.Open("div", "class", "codex-attachment", "title", path)
			suffix += "/" + id
		}
		b.Element("img", "data-ref", "attachment-icon/"+suffix, "data-pencode-file-icon", name, "alt", "")
		b.TextElement("span", name, "class", "codex-attachment-name")
		if removable {
			b.TextElement("span", "×", "aria-hidden", "true")
		}
		b.End()
	}
	b.End()
	return bindings
}
