package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/pencode-labs/pencode/peb"
)

func TestHistoryRetriesWhenStateDBIsUnavailable(t *testing.T) {
	var requests bytes.Buffer
	messages := make(chan envelope, 4)
	messages <- envelope{ID: json.RawMessage(`1`), Error: &rpcError{
		Code: -32603, Message: "failed to list threads: thread-store internal error: state DB unavailable for filtered thread listing",
	}}
	messages <- envelope{ID: json.RawMessage(`2`), Result: json.RawMessage(`{"data":[{"id":"saved"}],"nextCursor":"older-page"}`)}
	messages <- envelope{ID: json.RawMessage(`3`), Result: json.RawMessage(`{"data":[{"id":"older"}],"nextCursor":null}`)}
	messages <- envelope{ID: json.RawMessage(`4`), Result: json.RawMessage(`{"data":[],"nextCursor":null}`)}
	close(messages)
	root := t.TempDir()
	a := &agent{
		client:  &rpcClient{ctx: t.Context(), writer: json.NewEncoder(&requests), messages: messages},
		context: peb.ActionContext{ProjectPath: root},
	}
	if err := a.listHistory(""); err != nil {
		t.Fatal(err)
	}
	if !a.showHistory || a.historyLoading || !a.history.contains("saved") || a.history.NextCursor != "older-page" {
		t.Fatalf("fallback did not load the first page: %v", a.history)
	}
	if err := a.listHistory(a.history.NextCursor); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.history.Data, []thread{{ID: "saved"}, {ID: "older"}}) || a.history.NextCursor != "" {
		t.Fatalf("fallback did not load the next page: %v", a.history)
	}
	if err := a.listHistory(""); err != nil || !a.showHistory || len(a.history.Data) != 0 {
		t.Fatalf("refresh did not load the empty project history: %v, %v", a.history, err)
	}
	decoder := json.NewDecoder(&requests)
	for i, useDB := range []bool{true, false, false, true} {
		var request struct {
			Method string `json:"method"`
			Params struct {
				Cwd            string   `json:"cwd"`
				SortKey        string   `json:"sortKey"`
				Cursor         string   `json:"cursor"`
				SourceKinds    []string `json:"sourceKinds"`
				Limit          int      `json:"limit"`
				UseStateDBOnly bool     `json:"useStateDbOnly"`
			} `json:"params"`
		}
		if err := decoder.Decode(&request); err != nil {
			t.Fatal(err)
		}
		cursor := ""
		if i == 2 {
			cursor = "older-page"
		}
		p := request.Params
		if request.Method != "thread/list" || p.Cwd != root || p.SortKey != "updated_at" || p.Limit != 20 || p.Cursor != cursor || p.UseStateDBOnly != useDB || !slices.Equal(p.SourceKinds, []string{"cli", "vscode", "appServer"}) {
			t.Fatalf("unexpected request %d: %+v", i+1, request)
		}
	}
}

func TestHistorySkipsBlockedRolloutScan(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PENCODE_CODEX_PATH", path)
	fixtureExecutable(t)
	t.Setenv("PENCODE_CODEX_HISTORY_PAGES", "1")
	t.Setenv("PENCODE_CODEX_HISTORY_SCAN_GATE", filepath.Join(t.TempDir(), "blocked"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := &agent{ctx: ctx, context: peb.ActionContext{ProjectPath: t.TempDir()}}
	defer func() { a.client.close() }()
	for _, cursor := range []string{"", "", "second"} {
		if err := a.listHistory(cursor); err != nil {
			t.Fatal("history waited for rollout scanning", err)
		}
		if !a.history.contains("saved") || a.historyLoading {
			t.Fatal("history did not finish loading", a.history)
		}
	}
	if !a.history.contains("older") || a.history.NextCursor != "" {
		t.Fatal("state database history lost pagination", a.history)
	}
}

func TestHistoryCompactionPreservesOrderWithoutAllocations(t *testing.T) {
	data := []thread{{ID: "first"}, {ID: "second"}, {ID: "first"}, {}, {ID: "third"}, {ID: "second"}}
	page := threadPage{Data: make([]thread, len(data)), NextCursor: "next"}
	if allocations := testing.AllocsPerRun(100, func() {
		page.Data = page.Data[:len(data)]
		copy(page.Data, data)
		page.compact()
	}); allocations != 0 {
		t.Fatalf("history compaction allocates: %g", allocations)
	}
	if !slices.Equal(page.Data, []thread{{ID: "first"}, {ID: "second"}, {ID: "third"}}) || page.NextCursor != "next" {
		t.Fatal("compaction lost order or cursor", page)
	}
	for _, entry := range page.Data[len(page.Data):cap(page.Data)] {
		if entry != (thread{}) {
			t.Fatal("compaction retained removed entries", entry)
		}
	}
}

func TestHistoryFollowsProjectChanges(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PENCODE_CODEX_PATH", path)
	fixtureExecutable(t)
	t.Setenv("PENCODE_CODEX_HISTORY_PROJECTS", "1")
	first, second := t.TempDir(), t.TempDir()
	a := &agent{ctx: t.Context(), conversations: make(map[string]*conversation), drafts: map[string]string{first: "first draft", second: "second draft"}}
	if err := a.setContext(peb.ActionContext{ID: "chat", ProjectPath: first}); err != nil {
		t.Fatal(err)
	}
	if err := a.listHistory(""); err != nil {
		t.Fatal(err)
	}
	defer a.client.close()
	if err := a.resume(first + "/saved"); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{second, first, second, "", first} {
		err := a.handleCommand(command{event: peb.UIEvent{
			ID: "composer", Context: peb.ActionContext{ID: "chat", ProjectPath: root},
			Event: peb.EditorEvent{Kind: "projectchange"},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if a.context.ProjectPath != root || a.selected != nil {
			t.Fatal("project change retained the previous conversation", a.context, a.selected)
		}
		if root == "" {
			if len(a.history.Data) != 0 || a.showHistory {
				t.Fatal("closing the last project retained history", a.history)
			}
			continue
		}
		if len(a.history.Data) != 1 || a.history.Data[0].ID != root+"/saved" || !a.showHistory {
			t.Fatal("project change loaded another project's history", a.history)
		}
		view := a.composerView()
		validateBindings(t, view)
		if a.drafts[root] == "" {
			t.Fatal("project change lost the draft")
		}
	}
}
