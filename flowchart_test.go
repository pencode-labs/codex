package main

import (
	"encoding/base64"
	"image/png"
	"strings"
	"testing"

	"github.com/onix-engine/onix/html/markup"
)

const chatFlowchart = `flowchart TD
  A[玩家参与活动] --> B[缓存原定结束时间]
  B --> C[玩家离线]
  C --> D[运营提前结束活动]
  D --> E[Operator 触发结算]
  E --> F[扫描参与玩家]
  F --> G{当前时间小于缓存结束时间}
  G -->|是| H[返回 true]
  H --> I[停止重试]
  I --> J[奖励未补发]
  G -->|否| K[正常邮件补发]
`

func TestChatMermaidFlowchart(t *testing.T) {
	var b markup.Builder
	events := renderMarkdown(&b, "2. 触发流程\n\n```mermaid\n"+chatFlowchart+"```\n\n后续正文", chatMarkdownState{scope: "reply"})
	body := b.String()
	if len(events) != 0 || strings.Contains(body, "<pre") || strings.Contains(body, "wrap-code/") ||
		!hasElement(body, "button", "data-pencode-copy", chatFlowchart) || !hasElement(body, "div", "role", "img", "aria-label", "流程图") {
		t.Fatal("expected a diagram with a source copy button", body)
	}
	for _, want := range []string{">玩家参与活动</span>", ">当前时间小于缓存结束时间</span>", ">是</span>", ">否</span>", ">正常邮件补发</span>", "<p>后续正文</p>"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	checkDiagramGeometry(t, body)
}

func TestChatMermaidSequenceDiagram(t *testing.T) {
	const source = `sequenceDiagram
    participant U as 用户
    participant A as 第三方应用
    participant S as 账号中心
    participant F as 飞书

    U->>A: 访问业务系统
    A->>S: 发起登录，携带 AppID 和 State
    S->>S: 校验已注册的回调地址
    S->>F: 发起飞书认证
    F-->>S: 返回认证结果
    S->>S: 生成60秒一次性授权码
    S-->>A: 回调携带 Code 和 State
    A->>S: 服务端携带应用凭证和 Code
    S->>S: 校验应用身份并销毁 Code
    S-->>A: 返回授权范围内的用户信息
    A->>A: 建立独立登录会话
    A-->>U: 登录成功
`
	var b markup.Builder
	events := renderMarkdown(&b, "```mermaid\n"+source+"```\n\n后文", chatMarkdownState{scope: "reply"})
	body := b.String()
	if len(events) != 0 || strings.Contains(body, "<pre") || !hasElement(body, "button", "data-pencode-copy", source) ||
		!hasElement(body, "div", "role", "img", "aria-label", "时序图") {
		t.Fatal("expected a sequence diagram with a source copy button")
	}
	if strings.Count(body, "codex-flowchart-node") != 4 || strings.Count(body, "codex-sequence-message") != 12 {
		t.Fatal("expected four participants and twelve messages including self-calls")
	}
	for _, want := range []string{">第三方应用</span>", ">发起登录，携带 AppID 和 State</span>", ">校验已注册的回调地址</span>", ">登录成功</span>", "<p>后文</p>"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	checkDiagramGeometry(t, body)
}

func checkDiagramGeometry(t *testing.T, body string) {
	t.Helper()
	_, encoded, _ := strings.Cut(body, "data:image/png;base64,")
	encoded, _, _ = strings.Cut(encoded, `"`)
	img, err := png.Decode(base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if _, _, _, alpha := img.At(x, y).RGBA(); alpha != 0 {
				return
			}
		}
	}
	t.Fatal("empty diagram geometry")
}

func TestChatFlowchartDuringStream(t *testing.T) {
	const source = "%% comment\ngraph LR; A[开始] --> B[结束]\n"
	i := newChatItem(threadItem{Type: "agentMessage", ID: "reply", Text: "~~~Mermaid\n" + source}, false)
	a := &agent{selected: &conversation{items: []*chatItem{i}}}
	validateBindings(t, a.composerView())
	if !strings.Contains(i.html, "<pre>") || i.flowcharts != nil {
		t.Fatal("open fence was rendered prematurely", i.html)
	}
	i.html = ""
	i.text.WriteString("~~~\n\n```go\nvar a = 1\n```")
	validateBindings(t, a.composerView())
	chart := i.flowcharts[source]
	if chart == "" || !strings.Contains(i.html, chart) || len(i.linkBindings) != 1 || !strings.HasSuffix(i.linkBindings[0].Ref, "/1") {
		t.Fatal("closed fence or following code block lost", i.html)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		if i.cachedFlowchart(source) != chart {
			t.Fatal("changed cached chart")
		}
	}); allocs != 0 {
		t.Fatalf("cached flowchart allocated %v times", allocs)
	}
	a.toggleTranscript(i.linkBindings[0].Ref)
	i.replace(threadItem{Type: "agentMessage", ID: "reply", Text: i.text.String() + "\n\n完成"}, true)
	validateBindings(t, a.composerView())
	if !strings.Contains(i.html, chart) || i.flowcharts != nil || !strings.Contains(i.html, "codex-code-wrapped") {
		t.Fatal("completion lost chart or code wrapping, or retained a duplicate", i.html)
	}
}

func TestChatFlowchartsRespectMessageBudget(t *testing.T) {
	const code = "graph TD; A --> B\n"
	const fence = "```mermaid\n" + code + "```\n"
	i := &chatItem{flowcharts: map[string]string{code: strings.Repeat("x", 140<<10)}}
	var b markup.Builder
	renderMarkdown(&b, fence+fence+"后文", chatMarkdownState{item: i})
	body := b.String()
	if len(body) > 256<<10 || strings.Count(body, "<pre>") != 1 || !strings.Contains(body, "<p>后文</p>") {
		t.Fatal("large diagrams should fall back to code before hiding the message")
	}
}

func TestChatMermaidFallback(t *testing.T) {
	for _, source := range []string{"flowchart TD\n A[", "graph LR", "sequenceDiagram\n A->>: hi", "pie\n \"A\" : 1", "flowchart TD; A[" + strings.Repeat("宽", 160) + "]", "graph LR; A --> B" + strings.Repeat(" ", 32<<10)} {
		var b markup.Builder
		events := renderMarkdown(&b, "```mermaid\n"+source+"\n```\n\n后文", chatMarkdownState{scope: "reply"})
		body := b.String()
		if !strings.Contains(body, "<pre><code>") || strings.Contains(body, "codex-flowchart") || len(events) != 1 || !hasElement(body, "button", "data-pencode-copy", source+"\n") || !strings.Contains(body, "<p>后文</p>") {
			t.Errorf("expected code fallback for %.40q", source)
		}
	}
}

func TestChatFlowchartEscapesLabelsAndDiscardsLinks(t *testing.T) {
	const source = "graph LR\n A[\"开始<br/><script>alert(1)</script>\"] --> B[完成]\n click B \"https://example.org/task\"\n"
	var b markup.Builder
	renderMarkdown(&b, "```mermaid\n"+source+"```", chatMarkdownState{})
	body := b.String()
	if !strings.Contains(body, ">开始</span>") || !strings.Contains(body, ">&lt;script&gt;alert(1)&lt;/script&gt;</span>") || strings.Contains(body, "<script>") || strings.Contains(body, "<svg") || strings.Contains(body, "href=") {
		t.Fatal("diagram contained unsafe markup or lost multiline labels", body)
	}
}
