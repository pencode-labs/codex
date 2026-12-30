package main

import (
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
)

type historyDays struct {
	zone                   *time.Location
	today, yesterday, week int64
}

func historyCalendar(now time.Time) historyDays {
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	return historyDays{now.Location(), today.Unix(), today.AddDate(0, 0, -1).Unix(), today.AddDate(0, 0, -6).Unix()}
}

func (days historyDays) label(t *thread) (string, string) {
	at := t.timestamp()
	if at <= 0 {
		return "更早", ""
	}
	// Reuse the formatted timestamp across streaming paints and midnight.
	if t.stamp == "" {
		t.stamp = time.Unix(at, 0).In(days.zone).Format("01/02 15:04")
	}
	switch {
	case at >= days.today:
		return "今天", t.stamp[6:]
	case at >= days.yesterday:
		return "昨天", t.stamp[6:]
	case at >= days.week:
		return "过去七天", [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[time.Unix(at, 0).In(days.zone).Weekday()]
	default:
		return "更早", t.stamp[:5]
	}
}

func (a *agent) renderChatHeader(b *markup.Builder, bindings []peb.EditorBinding, title string) []peb.EditorBinding {
	b.Open("header", "class", "codex-chat-header")
	b.Open("button", "class", "codex-icon-button codex-show-sidebar", "type", "button", "data-ref", "open-sidebar", "title", "展开会话侧栏", "aria-label", "展开会话侧栏")
	b.Element("img", "src", "resources/icons/panel-left.svg", "alt", "")
	b.End()
	if path := a.context.ProjectPath; path != "" {
		b.Element("img", "src", "resources/icons/folder.svg", "alt", "")
		b.TextElement("span", filepath.Base(path), "class", "codex-project", "title", path)
		b.TextElement("span", "/", "aria-hidden", "true")
	}
	b.TextElement("span", title, "class", "codex-chat-title", "title", title)
	if c := a.selected; c != nil && c.GitInfo.Branch != "" {
		b.Open("div", "class", "codex-branch", "title", "创建会话时的分支："+c.GitInfo.Branch)
		b.Element("img", "data-ref", "branch-icon", "data-pencode-icon", "git-branch", "alt", "")
		b.TextElement("span", c.GitInfo.Branch)
		b.End()
	}
	b.End()
	return append(bindings, peb.EditorBinding{Ref: "open-sidebar", Kind: "click"})
}

var starters = [...]struct{ ref, label, prompt, icon string }{
	{"starter/review", "审查改动", "审查当前改动，指出潜在问题和遗漏的测试。", "resources/icons/review.svg"},
	{"starter/debug", "排查问题", "帮我定位以下问题的原因，并给出修复建议。", "resources/icons/bug.svg"},
	{"starter/explain", "解释代码", "解释这段代码的用途和主要执行流程。", "resources/icons/code.svg"},
}

func renderStarters(b *markup.Builder, bindings []peb.EditorBinding) []peb.EditorBinding {
	b.Open("div", "class", "codex-starters")
	for _, s := range starters {
		b.Open("button", "type", "button", "data-ref", s.ref, "title", s.prompt)
		b.Element("img", "src", s.icon, "alt", "")
		b.Text(s.label)
		b.End()
		bindings = append(bindings, peb.EditorBinding{Ref: s.ref, Kind: "click"})
	}
	b.End()
	return bindings
}

func (a *agent) applyStarter(ref string) {
	if a.selected != nil || a.sending != nil {
		return
	}
	for _, s := range starters {
		if s.ref == ref {
			draft := a.draft()
			if strings.HasSuffix(draft, s.prompt) {
				return
			}
			sep := ""
			if draft != "" && !strings.HasSuffix(draft, "\n") {
				sep = "\n"
			}
			draft += sep + s.prompt
			a.dismissCompletion()
			a.replaceDraft(draft, utf8.RuneCountInString(draft))
			return
		}
	}
}
