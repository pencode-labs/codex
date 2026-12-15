package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pencode-labs/pencode/peb"
)

// The local Responses endpoint asks the real app-server to wait. A second
// client reattaches and wakes the same turn without any paid model requests.
func TestLivePersistentMode(t *testing.T) {
	liveCodexHome(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Generate *bool
			Input    json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if request.Generate == nil || *request.Generate {
			fmt.Fprint(w, `data: {"type":"response.created","response":{"id":"test","status":"in_progress","output":[]}}`+"\n\n")
			if strings.Contains(string(request.Input), "please wait") && !strings.Contains(string(request.Input), "wake now") {
				fmt.Fprint(w, `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"pause","call_id":"pause","namespace":"clock","name":"sleep","arguments":"{\"duration_ms\":60000}"}}`+"\n\n")
			} else {
				fmt.Fprint(w, `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"reply","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"awake"}]}}`+"\n\n")
			}
		}
		fmt.Fprint(w, `data: {"type":"response.completed","response":{"id":"test","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}}`+"\n\n")
	}))
	defer provider.Close()
	config := fmt.Sprintf(`model = "gpt-6.3-astra"
model_provider = "local_fixture"
[model_providers.local_fixture]
name = "Local fixture"
base_url = %q
wire_api = "responses"
requires_openai_auth = false
supports_websockets = false
`, provider.URL)
	if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	liveAppServer(t, root, "")
	client := func() *agent {
		a := &agent{ctx: t.Context(), context: peb.ActionContext{ProjectPath: root}, conversations: make(map[string]*conversation)}
		t.Cleanup(a.closeClient)
		return a
	}
	wait := func(a *agent, done func() bool) {
		t.Helper()
		timeout := time.After(8 * time.Second)
		for !done() {
			select {
			case msg, ok := <-a.client.messages:
				if !ok {
					t.Fatal(a.client.err)
				}
				a.onMessage(msg)
			case <-timeout:
				t.Fatal("timeout", a.composerView().HTML)
			}
		}
	}
	a := client()
	c, err := a.startThread()
	if err != nil {
		t.Fatal(err)
	}
	c.Name, c.draft = "test", "/persistent please wait"
	if err = a.send(); err != nil {
		t.Fatal(err)
	}
	wait(a, func() bool { return c.activeSleep() != nil })
	b := client()
	if err = b.resume(c.ID); err != nil {
		t.Fatal(err)
	}
	resumed := b.selected
	if resumed.ReasoningEffort != "persistent" || resumed.turnID != c.turnID || !strings.Contains(b.composerView().HTML, "休息中") {
		t.Fatal("lost persistent waiting turn", resumed.ReasoningEffort, resumed.turnID, b.composerView().HTML)
	}
	resumed.Name, resumed.draft = "test", "wake now"
	if err = b.send(); err != nil {
		t.Fatal(err)
	}
	wait(b, func() bool { return !resumed.busy })
	if !strings.Contains(b.composerView().HTML, "awake") || resumed.progress.id != c.turnID {
		t.Fatal("steering did not wake turn", b.composerView().HTML)
	}
	if err = b.startTurn(resumed, []input{{Type: "text", Text: "regular turn"}}); err != nil {
		t.Fatal(err)
	}
	wait(b, func() bool { return !resumed.busy })
	snapshot, err := call[struct {
		Thread thread `json:"thread"`
	}](b.client, "thread/read", map[string]string{"threadId": resumed.ID})
	if err != nil || snapshot.Thread.ReasoningEffort != "low" {
		t.Fatal("persistent effort leaked to following turn", snapshot.Thread, err)
	}
}
