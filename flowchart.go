package main

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/html/markup"
	mermaid "github.com/zkrebbekx/go-mermaid"
	"github.com/zkrebbekx/go-mermaid/raster"
)

var flowchartTheme = mermaid.WithCustomTheme("pencode", mermaid.Palette{
	Background: "none", NodeFill: "none", NodeStroke: "#808080", Text: "#808080", Edge: "#808080",
})

func (s *chatMarkdownState) flowchart(source string) string {
	// Leave half the 512 KiB message budget for prose, controls and source.
	const budget = 256 << 10
	if len(source) > 32<<10 || s.flowchartBytes >= budget {
		return ""
	}
	chart := s.item.cachedFlowchart(source)
	s.flowchartBytes += len(chart)
	if s.flowchartBytes > budget {
		return ""
	}
	return chart
}

// Cache closed fences, including failed parses, while more text arrives.
// The completed message owns its rendered HTML and drops this cache.
func (i *chatItem) cachedFlowchart(source string) string {
	if i != nil {
		if chart, ok := i.flowcharts[source]; ok {
			return chart
		}
	}
	chart := renderFlowchart(source)
	if i != nil && !i.complete {
		if i.flowcharts == nil {
			i.flowcharts = make(map[string]string)
		}
		i.flowcharts[strings.Clone(source)] = chart
	}
	return chart
}

type flowchartText struct {
	Anchor string `xml:"text-anchor,attr"`
	Text   string `xml:",chardata"`
	Lines  []struct {
		Text string  `xml:",chardata"`
		X    float64 `xml:"x,attr"`
		Y    float64 `xml:"y,attr"`
	} `xml:"tspan"`
	X  float64 `xml:"x,attr"`
	Y  float64 `xml:"y,attr"`
	DY float64 `xml:"dy,attr"`
}

// Rasterize only the geometry. The host draws the labels with its CJK fonts
// and theme, and never receives raw SVG or Mermaid links from chat text.
func renderFlowchart(source string) (chart string) {
	sequence, title := false, "流程图"
	for line := range strings.Lines(source) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "%%") {
			continue
		}
		if end := strings.IndexAny(line, " \t;"); end >= 0 {
			line = line[:end]
		}
		switch line {
		case "graph", "flowchart":
		case "sequenceDiagram":
			sequence, title = true, "时序图"
		default:
			return ""
		}
		break
	}
	// Malformed diagram styles must not interrupt the rest of the transcript.
	defer func() {
		if recover() != nil {
			chart = ""
		}
	}()
	svg, err := mermaid.Render(source, flowchartTheme, mermaid.WithTransparentBackground(), mermaid.WithSpacing(24, 42), mermaid.WithPadding(12))
	if err != nil {
		return ""
	}

	b := markup.Acquire()
	defer b.Release()
	b.Open("div", "class", "codex-flowchart")
	canvas := b.Open("div", "class", "codex-flowchart-canvas", "role", "img", "aria-label", title)
	image := b.Element("img", "loading", "lazy", "alt", "", "aria-hidden", "true")
	decoder := xml.NewDecoder(bytes.NewReader(svg))
	var geometry bytes.Buffer
	var dx, dy float64
	var last int64
	hasLabels, message := false, false
	for {
		start := decoder.InputOffset()
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ""
		}
		element, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch element.Name.Local {
		case "svg":
			var width, height float64
			for _, attr := range element.Attr {
				switch attr.Name.Local {
				case "width":
					width, _ = strconv.ParseFloat(attr.Value, 64)
				case "height":
					height, _ = strconv.ParseFloat(attr.Value, 64)
				}
			}
			if !(width > 0 && height > 0 && width <= 2048 && height <= 2048) {
				return ""
			}
			canvas.SetAttr("style", fmt.Sprintf("width:%.2fpx;height:%.2fpx", width, height))
			image.SetAttr("width", strconv.Itoa(int(width)))
			image.SetAttr("height", strconv.Itoa(int(height)))
		case "g":
			// go-mermaid translates the entire graph for padding and subgraphs.
			for _, attr := range element.Attr {
				if attr.Name.Local == "transform" {
					if _, err := fmt.Sscanf(attr.Value, "translate(%f,%f)", &dx, &dy); err != nil {
						return ""
					}
				}
			}
		case "line", "path":
			// Sequence messages follow a horizontal line or a self-call path.
			message = sequence
		case "text":
			var label flowchartText
			if decoder.DecodeElement(&label, &element) != nil {
				return ""
			}
			geometry.Write(svg[last:start])
			last = decoder.InputOffset()
			hasLabels = true
			label.write(b, dx, dy, message)
			message = false
		case "rect", "polygon":
			message = false
			var shape flowchartShape
			if decoder.DecodeElement(&shape, &element) != nil {
				return ""
			}
			// Keep activation bars and frames behind the arrows. Only
			// participant headers start at the top of a sequence diagram.
			if sequence && shape.Y != 0 {
				continue
			}
			// Subroutine boxes have interior lines. Keep those in the raster.
			if !shape.node() || bytes.HasPrefix(svg[decoder.InputOffset():], []byte("<line ")) {
				continue
			}
			geometry.Write(svg[last:start])
			last = decoder.InputOffset()
			if shape.Points != "" {
				// Onix only supports solid CSS borders. Match the dashed
				// decision outline used by Markdown preview.
				fmt.Fprintf(&geometry, `<rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="16" ry="16" fill="none" stroke="#808080" stroke-dasharray="2,2"/>`, shape.X, shape.Y, shape.Width, shape.Height)
			} else {
				b.Element("div", "class", "codex-flowchart-node", "aria-hidden", "true", "style", fmt.Sprintf("left:%.2fpx;top:%.2fpx;width:%.2fpx;height:%.2fpx", shape.X+dx, shape.Y+dy, shape.Width, shape.Height))
			}
		}
	}
	if !hasLabels {
		return ""
	}
	geometry.Write(svg[last:])
	png, err := raster.RasterizeSVG(geometry.Bytes(), 1)
	if err != nil {
		return ""
	}
	image.SetAttr("src", "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png))
	b.End()
	b.End()
	return b.String()
}

func (label *flowchartText) write(b *markup.Builder, dx, dy float64, message bool) {
	const base = "codex-flowchart-label"
	class := base
	switch {
	case message && label.Anchor == "middle":
		class = base + " codex-sequence-message"
		dy -= 15 // Leave a gap above the arrow.
	case message:
		class = base + " codex-sequence-message codex-flowchart-group"
		dy -= 7 // Self-call labels are centered beside the loop.
	case label.DY != 0:
		class = base + " codex-flowchart-edge"
	default:
		dy -= 12 // Mermaid's 14px text coordinates are baselines.
		if label.Anchor != "middle" {
			class = base + " codex-flowchart-group"
		}
	}
	if len(label.Lines) == 0 {
		b.TextElement("span", label.Text, "class", class, "style", fmt.Sprintf("left:%.2fpx;top:%.2fpx", label.X+dx, label.Y+dy))
	}
	for _, line := range label.Lines {
		b.TextElement("span", line.Text, "class", class, "style", fmt.Sprintf("left:%.2fpx;top:%.2fpx", line.X+dx, line.Y+dy))
	}
}

type flowchartShape struct {
	Points string  `xml:"points,attr"`
	Fill   string  `xml:"fill,attr"`
	Stroke string  `xml:"stroke,attr"`
	Dash   string  `xml:"stroke-dasharray,attr"`
	X      float64 `xml:"x,attr"`
	Y      float64 `xml:"y,attr"`
	Width  float64 `xml:"width,attr"`
	Height float64 `xml:"height,attr"`
}

// Use native surfaces for default boxes and the bounds of decision diamonds.
// Keep subgraphs, custom styles and other shapes in the image.
func (shape *flowchartShape) node() bool {
	if shape.Fill != "none" || shape.Stroke != "#808080" || shape.Dash != "" {
		return false
	}
	if shape.Points == "" {
		return true
	}
	var x1, y1, x2, y2, x3, y3, x4, y4 float64
	n, _ := fmt.Sscanf(shape.Points, "%f,%f %f,%f %f,%f %f,%f", &x1, &y1, &x2, &y2, &x3, &y3, &x4, &y4)
	if n != 8 || x1 != x3 || y2 != y4 || x2 <= x4 || y3 <= y1 {
		return false
	}
	shape.X, shape.Y, shape.Width, shape.Height = x4, y1, x2-x4, y3-y1
	return true
}
