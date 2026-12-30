package main

import (
	"io"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
	"github.com/yuin/goldmark/v2/ast"
	"github.com/yuin/goldmark/v2/renderer"
	markdownhtml "github.com/yuin/goldmark/v2/renderer/html"
)

func chatCodeBlockDecorator(next markdownhtml.NodeRenderer) markdownhtml.NodeRenderer {
	return markdownhtml.NodeRendererFunc(func(w io.Writer, source []byte, node ast.Node, entering bool, ctx renderer.Context) (ast.WalkStatus, error) {
		block := node.(*ast.CodeBlock)
		if block.CodeBlockKind != ast.CodeBlockKindFenced {
			return next.Render(w, source, node, entering, ctx)
		}
		if entering {
			state := ctx.Get(chatMarkdownContext).(*chatMarkdownState)
			state.writeCodeBlock(w.(io.StringWriter), source, block)
		}
		return ast.WalkContinue, nil
	})
}

func (s *chatMarkdownState) writeCodeBlock(w io.StringWriter, source []byte, block *ast.CodeBlock) {
	id := s.scope + "/" + strconv.Itoa(s.codeIndex)
	s.codeIndex++
	language, _ := block.Language(source)
	code := block.Value.Str(source)
	var diagram string
	if strings.EqualFold(language, "mermaid") {
		// Goldmark also ends an open fence at EOF. Wait for the closing
		// fence so a streaming reply never lays out a partial graph.
		lines := block.Value.Segments()
		if len(lines) > 0 && lines[len(lines)-1].Stop < len(source) {
			diagram = s.flowchart(code)
		}
	}

	label := language
	var lexer chroma.Lexer
	if diagram != "" {
		label = "Mermaid"
	} else if language == "" {
		label = "代码"
	} else if lexer = lexers.Get(language); lexer != nil {
		label = lexer.Config().Name
		if label == "plaintext" {
			label, lexer = "纯文本", nil
		}
	}
	b := markup.Acquire()
	defer b.Release()
	b.Open("div", "class", "codex-code-block")
	b.Open("div", "class", "codex-code-header")
	b.Element("img", "alt", "", "data-pencode-icon", "code", "data-ref", "code-icon/"+id)
	b.TextElement("span", label)
	wrapped := false
	if diagram == "" {
		wrapRef := "wrap-code/" + id
		wrapped = s.item != nil && s.item.wrappedCode[wrapRef]
		s.bindings = append(s.bindings, peb.EditorBinding{Ref: wrapRef, Kind: "click"})
		b.Open("button", "type", "button", "class", "codex-icon-button", "data-ref", wrapRef, "title", "自动换行", "aria-label", "自动换行", "aria-pressed", strconv.FormatBool(wrapped))
		b.Element("img", "data-pencode-icon", "word-wrap", "data-ref", "wrap-code-icon/"+id, "alt", "")
		b.End()
	}
	b.Open("button", "type", "button", "class", "codex-icon-button", "data-ref", "copy-code/"+id, "title", "复制代码", "aria-label", "复制代码", "data-pencode-copy", code)
	b.Element("img", "alt", "", "data-pencode-icon", "copy", "data-ref", "copy-code-icon/"+id)
	b.End()
	b.End()
	if diagram != "" {
		b.Embed(diagram)
	} else {
		writeCode(b, lexer, code, wrapped)
	}
	b.End()
	b.Text("\n")
	w.WriteString(b.String())
}

func writeCode(b *markup.Builder, lexer chroma.Lexer, code string, wrapped bool) {
	pre := b.Open("pre")
	if wrapped {
		pre.SetAttr("class", "codex-code-wrapped")
	}
	b.Open("code")
	if highlighted := highlightCode(lexer, code); highlighted != "" {
		b.Embed(highlighted)
	} else {
		b.Text(code)
	}
	b.End()
	b.End()
}

func highlightCode(lexer chroma.Lexer, code string) (fragment string) {
	// Keep token markup within the transcript's per-message display budget.
	const budget = 64 << 10
	if lexer == nil || len(code) > budget {
		return ""
	}
	// Chroma iterators may report a lexer error by panicking mid-stream.
	defer func() {
		if recover() != nil {
			fragment = ""
		}
	}()
	tokens, err := lexer.Tokenise(&chroma.TokeniseOptions{State: "root", Nested: true}, code)
	if err != nil {
		return ""
	}
	b := markup.Acquire()
	defer b.Release()
	active := ""
	for token := range tokens.Stdlib() {
		class := codeTokenClass(token.Type)
		if active != class {
			if active != "" {
				b.End()
			}
			if class != "" {
				b.Open("span", "class", class)
			}
			active = class
		}
		b.Text(token.Value)
		if b.SizeHint() > budget {
			return ""
		}
	}
	if active != "" {
		b.End()
	}
	return b.String()
}

func codeTokenClass(token chroma.TokenType) string {
	for ; token > 0; token = token.Parent() {
		switch token {
		case chroma.Keyword, chroma.NameTag:
			return "tok-keyword"
		case chroma.KeywordType, chroma.NameClass, chroma.NameBuiltin:
			return "tok-type"
		case chroma.NameFunction:
			return "tok-function"
		case chroma.NameVariable, chroma.NameAttribute:
			return "tok-variable"
		case chroma.LiteralString:
			return "tok-string"
		case chroma.LiteralNumber:
			return "tok-number"
		case chroma.Comment:
			return "tok-comment"
		case chroma.Operator:
			return "tok-operator"
		}
	}
	return ""
}
