package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
)

type modelOption struct {
	Model                     string                  `json:"model"`
	DisplayName               string                  `json:"displayName"`
	DefaultReasoningEffort    string                  `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []reasoningEffortOption `json:"supportedReasoningEfforts"`
	Hidden                    bool                    `json:"hidden"`
	IsDefault                 bool                    `json:"isDefault"`
}

type reasoningEffortOption struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

const persistentEffort = "persistent"

func persistentPrompt(prompt string) (string, bool) {
	text := strings.TrimLeftFunc(prompt, unicode.IsSpace)
	if strings.HasPrefix(text, "/") {
		command, rest := text, ""
		if end := strings.IndexFunc(text, unicode.IsSpace); end >= 0 {
			command, rest = text[:end], text[end:]
		}
		if command == "/persistent" || command == "/goal" {
			return strings.TrimLeftFunc(rest, unicode.IsSpace), true
		}
	}
	return prompt, false
}

func (m *modelOption) supports(effort string) bool {
	return m != nil && effort != "" && slices.Contains(m.SupportedReasoningEfforts, reasoningEffortOption{effort})
}

func effortLabel(effort string) string {
	switch effort {
	case "none":
		return "无"
	case "minimal":
		return "最低"
	case "low":
		return "低"
	case "medium":
		return "中"
	case "high":
		return "高"
	case "xhigh":
		return "超高"
	case "max":
		return "最高"
	case "ultra":
		return "极高"
	case persistentEffort:
		return "∞ 持续模式"
	}
	return effort
}

func (m *modelOption) label() string {
	if m.DisplayName != "" {
		return m.DisplayName
	}
	return m.Model
}

func (a *agent) findModel(id string) *modelOption {
	if id == "" {
		return nil
	}
	for i := range a.models {
		if a.models[i].Model == id {
			return &a.models[i]
		}
	}
	return nil
}

func (a *agent) turnModel(c *conversation) *modelOption {
	if a.model != "" {
		return a.findModel(a.model)
	}
	if c != nil && c.Model != "" {
		return a.findModel(c.Model)
	}
	for i := range a.models {
		if a.models[i].IsDefault {
			return &a.models[i]
		}
	}
	return nil
}

func (a *agent) turnEffort() string {
	if a.effort != "" {
		return a.effort
	}
	if m := a.turnModel(a.selected); m != nil {
		return m.DefaultReasoningEffort
	}
	return ""
}

// App-server inherits omitted settings, including after a reconnect. Explicitly
// restore the model default when leaving a one-off persistent turn.
func (a *agent) resolveEffort(c *conversation, once bool) (string, error) {
	persistent := once || a.effort == persistentEffort
	restore := a.effort == "" && c.ReasoningEffort == persistentEffort
	if !persistent && !restore {
		return a.turnEffort(), nil
	}
	if err := a.loadModels(); err != nil {
		return "", err
	}
	m := a.turnModel(c)
	if persistent {
		if !m.supports(persistentEffort) {
			return "", fmt.Errorf("当前模型不支持持续模式，请检查模型选择和 Codex 服务版本")
		}
		return persistentEffort, nil
	}
	if m == nil || m.DefaultReasoningEffort == "" {
		return "", fmt.Errorf("无法恢复默认推理强度，请在模型菜单中选择推理强度")
	}
	return m.DefaultReasoningEffort, nil
}

func (a *agent) modelLabel() string {
	if a.model == "" {
		return "默认"
	}
	if m := a.findModel(a.model); m != nil {
		return m.label()
	}
	return a.model
}

func (a *agent) loadModels() error {
	if err := a.connect(); err != nil {
		return err
	}
	if a.modelsLoaded {
		return nil
	}
	var models []modelOption
	cursor := ""
	for {
		page, err := call[struct {
			NextCursor string        `json:"nextCursor"`
			Data       []modelOption `json:"data"`
		}](a.client, "model/list", struct {
			Cursor        string `json:"cursor,omitempty"`
			Limit         int    `json:"limit"`
			IncludeHidden bool   `json:"includeHidden"`
		}{Cursor: cursor, Limit: 100})
		if err != nil {
			return err
		}
		for _, m := range page.Data {
			if !m.Hidden && m.Model != "" {
				models = append(models, m)
			}
		}
		if page.NextCursor == "" {
			break
		}
		if page.NextCursor == cursor {
			return fmt.Errorf("Codex 返回了重复的模型分页游标")
		}
		cursor = page.NextCursor
	}
	a.models, a.modelsLoaded = models, true
	return nil
}

func (a *agent) openModels() error {
	if err := a.closePermissions(); err != nil {
		return err
	}
	a.modelSettings, a.workspaceDirty = true, true
	a.modelError = ""
	a.pendingModel = ""
	if !a.modelsLoaded {
		if err := a.showModels(); err != nil {
			return err
		}
	}
	if err := a.loadModels(); err != nil {
		a.modelError = err.Error()
	}
	if !a.modelSettings {
		return nil
	}
	return a.showModels()
}

func (a *agent) closeModels() error {
	if !a.modelSettings {
		return nil
	}
	a.modelSettings, a.pendingModel, a.workspaceDirty = false, "", true
	return a.publisher.CloseUI("models")
}

func (a *agent) handleModelEvent(e peb.EditorEvent) error {
	if e.Kind == "close" {
		a.modelSettings, a.pendingModel, a.workspaceDirty = false, "", true
		return nil
	}
	if e.Kind != "click" || !a.modelSettings {
		return nil
	}
	if e.Ref == "retry-models" {
		return a.openModels()
	}
	if a.pendingModel != "" {
		if e.Ref == "models-back" {
			a.pendingModel = ""
			return a.showModels()
		}
		if effort, ok := strings.CutPrefix(e.Ref, "effort/"); ok {
			if m := a.findModel(a.pendingModel); m.supports(effort) {
				if err := a.saveProjectSettings(m.Model, effort, a.permissionIndex); err != nil {
					return err
				}
				return a.closeModels()
			}
		}
		return nil
	}
	if e.Ref == "model-default" {
		if err := a.saveProjectSettings("", "", a.permissionIndex); err != nil {
			return err
		}
		return a.closeModels()
	}
	if id, ok := strings.CutPrefix(e.Ref, "model/"); ok {
		if m := a.findModel(id); m != nil {
			if len(m.SupportedReasoningEfforts) != 0 {
				a.pendingModel = id
				return a.showModels()
			}
			if err := a.saveProjectSettings(id, "", a.permissionIndex); err != nil {
				return err
			}
			return a.closeModels()
		}
	}
	return nil
}

func (a *agent) showModels() error {
	title := "选择模型"
	if a.pendingModel != "" {
		title = "选择推理强度"
	}
	return a.publisher.Show(peb.UI{
		ID: "models", Title: title, Kind: peb.ContextMenu,
		Anchor: "ui:composer#model-settings", Context: a.context,
		Placement: peb.UIPlacement{Mode: peb.PositionAnchorAbove, Y: -6, Width: 256},
		View:      a.modelsView(),
	})
}

func (a *agent) modelsView() *peb.EditorView {
	b := markup.Acquire()
	defer b.Release()
	b.Open("section", "class", "codex-model-menu", "role", "menu", "aria-label", "模型与推理强度")
	m := a.findModel(a.pendingModel)
	capacity := len(a.models) + 2
	if m != nil {
		capacity = len(m.SupportedReasoningEfforts) + 1
	}
	bindings := make([]peb.EditorBinding, 0, capacity)
	row := func(ref, label string, selected bool) {
		b.Open("button", "type", "button", "role", "menuitemradio", "data-ref", ref, "aria-checked", strconv.FormatBool(selected))
		b.TextElement("span", label)
		if selected {
			b.Element("img", "src", "resources/icons/check.svg", "alt", "")
		}
		b.End()
		bindings = append(bindings, peb.EditorBinding{Ref: ref, Kind: "click"})
	}
	if m != nil {
		b.TextElement("button", "返回模型列表", "type", "button", "role", "menuitem", "data-ref", "models-back")
		b.TextElement("h3", "选择推理强度")
		b.TextElement("p", m.label(), "class", "codex-model-group")
		bindings = append(bindings, peb.EditorBinding{Ref: "models-back", Kind: "click"})
		selected := m.DefaultReasoningEffort
		if m.Model == a.model && a.effort != "" {
			selected = a.effort
		}
		for _, option := range m.SupportedReasoningEfforts {
			effort := option.ReasoningEffort
			if effort == "" {
				continue
			}
			row("effort/"+effort, effortLabel(effort), selected == effort)
			if effort == persistentEffort {
				b.TextElement("p", "持续推进任务，可能消耗更多额度。", "class", "codex-model-message")
			}
		}
		b.End()
		return &peb.EditorView{HTML: b.String(), CSS: chatCSS, Events: bindings}
	}
	b.TextElement("h3", "选择模型")
	row("model-default", "默认", a.model == "")
	b.TextElement("p", "推荐模型集", "class", "codex-model-group")
	for _, m := range a.models {
		row("model/"+m.Model, m.label(), a.model == m.Model)
	}
	switch {
	case a.modelError != "":
		b.TextElement("p", a.modelError, "class", "codex-model-message", "role", "status")
		b.TextElement("button", "重新加载", "type", "button", "data-ref", "retry-models")
		bindings = append(bindings, peb.EditorBinding{Ref: "retry-models", Kind: "click"})
	case !a.modelsLoaded:
		b.TextElement("p", "正在加载模型…", "class", "codex-model-message", "role", "status")
	case len(a.models) == 0:
		b.TextElement("p", "暂无可用模型", "class", "codex-model-message", "role", "status")
	}
	b.End()
	return &peb.EditorView{HTML: b.String(), CSS: chatCSS, Events: bindings}
}
