package main

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pencode-labs/pencode/peb"
)

func TestHistoryCalendar(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*60*60)
	midnight := time.Date(2026, 1, 2, 0, 0, 0, 0, zone)
	days := historyCalendar(midnight.Add(30 * time.Minute))
	for _, tc := range []struct {
		group, stamp string
		offset       time.Duration
	}{
		{"今天", "00:00", 0},
		{"昨天", "23:59", -time.Second},
		{"昨天", "00:00", -24 * time.Hour},
		{"过去七天", "周三", -24*time.Hour - time.Second},
		{"过去七天", "周六", -6 * 24 * time.Hour},
		{"更早", "12/26", -6*24*time.Hour - time.Second},
	} {
		row := thread{UpdatedAt: midnight.Add(tc.offset).Unix()}
		if group, stamp := days.label(&row); group != tc.group || stamp != tc.stamp {
			t.Errorf("offset %v: got %q %q, want %q %q", tc.offset, group, stamp, tc.group, tc.stamp)
		}
	}
	if group, stamp := days.label(&thread{}); group != "更早" || stamp != "" {
		t.Fatalf("missing timestamp produced %q %q", group, stamp)
	}
	row := thread{CreatedAt: midnight.Unix()}
	if allocs := testing.AllocsPerRun(100, func() { days.label(&row) }); allocs != 0 {
		t.Fatalf("warm timestamp formatting allocated %g times", allocs)
	}
	if group, stamp := historyCalendar(midnight.AddDate(0, 0, 8)).label(&row); group != "更早" || stamp != "01/02" {
		t.Fatalf("cached time did not roll over: %q %q", group, stamp)
	}
}

func TestHistoryMovesUpdatedThreadAcrossGroups(t *testing.T) {
	now := time.Now()
	c := &conversation{thread: thread{ID: "old", UpdatedAt: now.AddDate(0, 0, -8).Unix()}}
	a := agent{showHistory: true, history: threadPage{Data: []thread{
		{ID: "first", Name: "First", UpdatedAt: now.Unix()},
		{ID: "second", CreatedAt: now.AddDate(0, 0, -1).Unix()},
		{ID: "old", Name: "Saved <title>", UpdatedAt: c.UpdatedAt},
	}}}
	view := a.composerView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, ">更早</h4>") || !strings.Contains(view.HTML, "Saved &lt;title&gt;") {
		t.Fatal("missing older history or escaped title", view.HTML)
	}
	a.recordActivity(c, now.Unix())
	a.history.include(thread{ID: "old", UpdatedAt: now.AddDate(0, 0, -3).Unix()})
	if !a.historyDirty || len(a.history.Data) != 3 || a.history.Data[0].ID != "old" || a.history.Data[0].Name != "Saved <title>" {
		t.Fatal("lost title, order or uniqueness", a.history.Data)
	}
	html := a.historyView().HTML
	today, _, found := strings.Cut(html, ">昨天</h4>")
	if !found || strings.Count(today, ">今天</h4>") != 1 || strings.Contains(html, ">更早</h4>") || strings.Count(today, ">"+now.Format("15:04")+"</span>") != 2 {
		t.Fatal("groups or timestamps did not follow activity", html)
	}
}

func TestWorkspaceStartersAndSidebar(t *testing.T) {
	a := agent{context: peb.ActionContext{ProjectPath: t.TempDir()}}
	click := func(ref string) {
		t.Helper()
		if err := a.handleCommand(command{event: peb.UIEvent{ID: "composer", Event: peb.EditorEvent{Kind: "click", Ref: ref}}}); err != nil {
			t.Fatal(err)
		}
	}
	view := a.composerView()
	validateBindings(t, view)
	for _, s := range starters {
		if !slices.Contains(view.Events, peb.EditorBinding{Ref: s.ref, Kind: "click"}) {
			t.Fatalf("missing starter %q", s.ref)
		}
		a.setDraft("保留草稿🙂")
		click(s.ref)
		click(s.ref)
		want := "保留草稿🙂\n" + s.prompt
		if a.draft() != want || a.completion.caret != utf8.RuneCountInString(want) || a.sending != nil || a.client != nil {
			t.Fatalf("starter lost draft, caret or sent a message: %q", a.draft())
		}
	}
	click("close-sidebar")
	if !strings.Contains(a.composerView().HTML, `data-sidebar="closed"`) {
		t.Fatal("sidebar did not collapse")
	}
	click("open-sidebar")
	view = a.historyView()
	validateBindings(t, view)
	if !strings.Contains(view.HTML, `data-sidebar="open"`) || !strings.Contains(view.HTML, `data-ref="dismiss-sidebar"`) {
		t.Fatal("sidebar did not open")
	}
	click("dismiss-sidebar")
	if a.sidebar != "" || strings.Contains(a.historyView().HTML, `data-ref="dismiss-sidebar"`) {
		t.Fatal("dismiss left the drawer overlay active")
	}
	click("open-sidebar")
	c := &conversation{thread: thread{ID: "saved", Name: "Saved"}, draft: "another draft"}
	c.GitInfo.Branch = "feature/ui"
	a.selectConversation(c)
	click(starters[0].ref)
	view = a.composerView()
	validateBindings(t, view)
	if a.sidebar != "" || c.draft != "another draft" || strings.Contains(view.HTML, "codex-welcome") || strings.Contains(view.HTML, "starter/") || !strings.Contains(view.HTML, "feature/ui") {
		t.Fatal("active thread retained welcome controls or lost context", view.HTML)
	}
	click("new")
	if !strings.HasPrefix(a.draft(), "保留草稿🙂") || !strings.Contains(a.composerView().HTML, "codex-welcome") {
		t.Fatal("new conversation lost the project draft")
	}
}
