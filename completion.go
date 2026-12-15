package main

import (
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
)

const maxCompletions = 8

type composerCandidate struct {
	skill         *skillOption
	label, detail string
}

type composerCompletion struct {
	items                [maxCompletions]composerCandidate
	error                string
	query                string
	skillError           string
	dismissed            string
	skills               []skillOption
	count                int
	revision             uint64
	start, end, selected int // Byte offsets in the draft; events use rune offsets.
	caret                int
	dismissedCaret       uint32
	kind                 byte
	skillsLoaded         bool
	searching            bool
	acceptPending        bool
}

func runeByteOffset(value string, offset uint32) int {
	for index := range value {
		if offset == 0 {
			return index
		}
		offset--
	}
	return len(value)
}

func completionToken(value string, anchor, focus uint32) (kind byte, start, end int) {
	if anchor != focus {
		return
	}
	end = runeByteOffset(value, focus)
	start = end
	for start > 0 {
		r, size := utf8.DecodeLastRuneInString(value[:start])
		if unicode.IsSpace(r) {
			break
		}
		start -= size
	}
	if start == end {
		return
	}
	if value[start] == '@' || value[start] == '/' && strings.TrimSpace(value[:start]) == "" {
		kind = value[start]
	}
	return
}

func (a *agent) draft() string {
	if a.selected != nil {
		return a.selected.draft
	}
	return a.drafts[a.context.ProjectPath]
}

func (a *agent) setDraft(value string) {
	if a.selected != nil {
		if (a.selected.busy || a.selected.interrupted) && (strings.TrimSpace(a.selected.draft) == "") != (strings.TrimSpace(value) == "") {
			a.selected.dirty = true
		}
		a.selected.draft = value
	} else {
		if a.drafts == nil {
			a.drafts = make(map[string]string)
		}
		a.drafts[a.context.ProjectPath] = value
	}
}

func (a *agent) dismissCompletion() {
	p := &a.completion
	if p.kind != 0 {
		p.kind, p.count, p.query = 0, 0, ""
		p.searching, p.acceptPending = false, false
		clear(p.items[:])
		a.workspaceDirty = true
	}
}

func (a *agent) updateCompletion(e peb.EditorEvent) {
	p := &a.completion
	if p.dismissed != "" && e.Value == p.dismissed && e.Anchor == p.dismissedCaret && e.Focus == p.dismissedCaret {
		return
	}
	p.dismissed = ""
	kind, start, end := completionToken(e.Value, e.Anchor, e.Focus)
	if kind == 0 {
		a.dismissCompletion()
		return
	}
	query := e.Value[start+1 : end]
	if p.kind == kind && p.query == query && (kind != '/' || p.skillsLoaded || p.skillError != "") {
		if p.start != start {
			p.acceptPending = false
		}
		p.start, p.end = start, end
		return
	}
	opening := p.kind != kind
	p.searching, p.acceptPending = false, false
	p.kind, p.start, p.end, p.query, p.selected, p.count = kind, start, end, query, 0, 0
	clear(p.items[:])
	if kind == '/' {
		if !p.skillsLoaded && (opening || p.skillError == "") {
			p.skillError = ""
			if err := a.loadSkills(); err != nil {
				p.skillError = "无法加载技能：" + err.Error()
			} else if p.kind == kind && !a.modelsLoaded {
				// Skill suggestions remain available if model discovery fails.
				_ = a.loadModels()
			}
			if p.kind != kind {
				return
			}
		}
		folded := strings.ToLower(query)
		if (a.selected == nil || !a.selected.busy) && a.turnModel(a.selected).supports(persistentEffort) {
			for _, command := range [...]string{"/persistent", "/goal"} {
				if strings.HasPrefix(command[1:], folded) {
					p.items[0] = composerCandidate{label: command, detail: "本轮使用持续模式，可能消耗更多额度"}
					p.count = 1
					break
				}
			}
		}
		skills := p.skills
		if !p.skillsLoaded {
			skills = nil
		}
		for index := range skills {
			skill := &skills[index]
			if strings.Contains(skill.search, folded) {
				p.items[p.count] = composerCandidate{label: skill.Name, detail: skill.detail, skill: skill}
				p.count++
				if p.count == len(p.items) {
					break
				}
			}
		}
	} else {
		p.searching, p.error = a.context.ProjectPath != "", ""
		if !p.searching {
			p.error = "请先打开项目目录"
		}
	}
	a.workspaceDirty = true
}

func (a *agent) applyPathSearch(e peb.UIEvent) {
	p := &a.completion
	if p.kind != '@' || e.Event.Ref != "completion-list" || e.Event.Value != p.query || e.Context.ProjectPath != a.context.ProjectPath {
		return
	}
	p.searching, p.error, p.count = false, "", 0
	if e.Reason != "" {
		p.error = "无法搜索项目文件：" + e.Reason
	} else {
		for file := range strings.SplitSeq(e.Event.Data, "\x00") {
			if file == "" {
				continue
			}
			p.items[p.count] = composerCandidate{label: path.Base(file), detail: file}
			p.count++
			if p.count == len(p.items) {
				break
			}
		}
	}
	clear(p.items[p.count:])
	p.selected = min(p.selected, max(0, p.count-1))
	a.workspaceDirty = true
	if p.acceptPending {
		p.acceptPending = false
		a.acceptCompletion()
	}
}

func (a *agent) replaceDraft(value string, caret int) {
	a.setDraft(value)
	a.completion.caret = caret
	a.completion.revision++
	a.workspaceDirty = true
}

func (a *agent) handleCompletion(e peb.EditorEvent) error {
	p := &a.completion
	if p.kind == 0 {
		return nil
	}
	if e.Kind == "completion" {
		a.setDraft(e.Value)
	}
	if e.Data == "dismiss" {
		a.dismissCompletion()
		p.dismissed, p.dismissedCaret = a.draft(), e.Focus
		a.replaceDraft(a.draft(), int(e.Focus))
		return nil
	}
	if e.Kind == "completion" {
		// Selection or text may have changed before this key was delivered.
		kind, start, end := completionToken(e.Value, e.Anchor, e.Focus)
		if kind != p.kind || start != p.start || end != p.end || e.Value[start+1:end] != p.query {
			a.updateCompletion(e)
			p.acceptPending = p.searching && e.Data == "accept"
			return nil
		}
	}
	switch e.Data {
	case "next", "previous":
		if p.count > 0 {
			delta := 1
			if e.Data == "previous" {
				delta = -1
			}
			p.selected = (p.selected + delta + p.count) % p.count
			a.workspaceDirty = true
		}
	case "accept":
		a.acceptCompletion()
	}
	return nil
}

func (a *agent) acceptCompletion() {
	p := &a.completion
	if p.count == 0 {
		p.acceptPending = p.searching
		return
	}
	draft := a.draft()
	if p.start < 0 || p.end > len(draft) || draft[p.start] != p.kind || draft[p.start+1:p.end] != p.query {
		a.dismissCompletion()
		return
	}
	before, after := draft[:p.start], draft[p.end:]
	item := p.items[p.selected]
	var reference string
	if p.kind == '@' {
		reference = markdownFileReference(item.detail)
	} else if item.skill != nil {
		reference = item.skill.reference
	} else {
		reference = item.label
	}
	a.dismissCompletion()
	reference += " "
	a.replaceDraft(before+reference+after, utf8.RuneCountInString(before)+utf8.RuneCountInString(reference))
}

func markdownFileReference(path string) string {
	label := filepath.Base(path)
	if strings.HasSuffix(path, "/") {
		label += "/"
	}
	return markdownReference(label, path)
}

func markdownReference(label, path string) string {
	for _, character := range []string{`\`, `[`, `]`, `(`, `)`} {
		label = strings.ReplaceAll(label, character, `\`+character)
	}
	path = strings.ReplaceAll(url.PathEscape(filepath.ToSlash(path)), "%2F", "/")
	return "[" + label + "](" + path + ")"
}

func (a *agent) renderCompletion(b *markup.Builder, bindings []peb.EditorBinding) []peb.EditorBinding {
	p := &a.completion
	if p.kind == 0 {
		return bindings
	}
	b.Open("section", "class", "codex-completion", "aria-label", "输入建议")
	b.Open("div", "class", "codex-completion-heading")
	b.Open("span")
	if p.kind == '/' {
		if p.count > 0 && p.items[0].skill == nil {
			b.Text("命令与技能")
		} else {
			b.Text("技能")
		}
	} else {
		b.Text("项目文件和文件夹")
	}
	b.End()
	b.TextElement("span", "↑↓ 选择 · Enter / Tab 确认 · Esc 关闭")
	b.End()
	list := b.Open("div", "id", "pencode-extension-codex-completion-list", "class", "codex-completion-list", "data-ref", "completion-list", "data-pencode-region", "", "role", "listbox", "aria-label", "输入建议")
	if p.kind == '@' && a.context.ProjectPath != "" {
		list.SetAttr("data-pencode-search-paths", p.query)
	}
	for index, item := range p.items[:p.count] {
		ref := "completion/" + strconv.Itoa(index)
		b.Open("button", "id", "pencode-extension-codex-completion-option-"+strconv.Itoa(index), "type", "button", "class", "codex-completion-item", "role", "option", "data-ref", ref, "aria-selected", strconv.FormatBool(index == p.selected))
		if p.kind == '/' && item.skill == nil {
			b.TextElement("span", "∞", "class", "codex-completion-icon", "aria-hidden", "true")
		} else if p.kind == '/' {
			b.Element("img", "class", "codex-completion-icon", "src", "resources/icons/layers-2.svg", "alt", "", "aria-hidden", "true")
		} else {
			b.Element("img", "class", "codex-completion-icon", "data-ref", "completion-icon/"+strconv.Itoa(index), "data-pencode-file-icon", item.detail, "alt", "", "aria-hidden", "true")
		}
		b.TextElement("span", item.label, "class", "codex-completion-label")
		b.TextElement("span", item.detail, "class", "codex-completion-detail")
		b.End()
		bindings = append(bindings, peb.EditorBinding{Ref: ref, Kind: "click"})
	}
	if p.count == 0 {
		message := "没有匹配的技能"
		if p.skillError != "" {
			message = p.skillError
		}
		if p.kind == '@' {
			message = "没有匹配的项目文件或文件夹"
			if p.searching {
				message = "正在搜索项目文件和文件夹…"
			} else if p.error != "" {
				message = p.error
			}
		}
		b.TextElement("p", message, "class", "codex-muted", "role", "status")
	}
	b.End()
	b.End()
	return bindings
}
