package main

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/onix-engine/onix/html/markup"
	"github.com/pencode-labs/pencode/peb"
)

type imageAttachment struct{ url, path, preview string }

func (a *agent) attachImageFile(key attachmentScope, path string) bool {
	ext := filepath.Ext(path)
	if !strings.EqualFold(ext, ".png") && !strings.EqualFold(ext, ".jpg") && !strings.EqualFold(ext, ".jpeg") {
		return false
	}
	for _, existing := range a.images[key] {
		if existing.path == path {
			return true
		}
	}
	preview, err := localImagePreview(path, "", 160)
	if err != nil {
		return false
	}
	a.attachImage(key, imageAttachment{path: path, preview: preview})
	return true
}

func (a *agent) attachImage(key attachmentScope, image imageAttachment) {
	if a.images == nil {
		a.images = make(map[attachmentScope][]imageAttachment)
	}
	a.images[key] = append(a.images[key], image)
	a.workspaceDirty = true
}

func (i *chatItem) renderImages(b *markup.Builder, bindings []peb.EditorBinding, root string) []peb.EditorBinding {
	if len(i.images) == 0 {
		return bindings
	}
	b.Open("div", "class", "codex-message-images", "aria-label", "消息图片")
	for index := range i.images {
		image := &i.images[index]
		if image.preview == "" && image.path != "" {
			// Decode local images only when the history item is displayed.
			image.preview, _ = localImagePreview(image.path, root, 160)
		}
		if image.preview == "" {
			label := "[图片]"
			if image.path != "" {
				label = filepath.Base(image.path)
			}
			b.TextElement("span", label, "class", "codex-muted", "title", image.path)
			continue
		}
		ref := "preview-message-image/" + strconv.Itoa(index) + "/" + i.data.ID
		b.Open("button", "class", "codex-message-image", "type", "button", "data-ref", ref, "title", cmp.Or(image.path, "预览图片"), "aria-haspopup", "dialog", "aria-label", "预览已发送图片 "+strconv.Itoa(index+1))
		b.Element("img", "src", image.preview, "alt", "已发送图片")
		b.End()
		bindings = append(bindings, peb.EditorBinding{Ref: ref, Kind: "click"})
	}
	b.End()
	return bindings
}

func imagePreview(source string, limit int) (string, error) {
	if len(source) > peb.MaxDocument {
		return "", fmt.Errorf("图片过大，请粘贴小于 1.5 MiB 的图片")
	}
	header, encoded, ok := strings.Cut(source, ",")
	if !ok || header != "data:image/png;base64" && header != "data:image/jpeg;base64" {
		return "", fmt.Errorf("请粘贴 PNG 或 JPEG 图片")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("无法读取剪贴板图片：%w", err)
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || config.Width < 1 || config.Height < 1 || int64(config.Width)*int64(config.Height) > 64<<20 {
		return "", fmt.Errorf("图片无效或尺寸过大")
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("无法读取剪贴板图片：%w", err)
	}
	if max(config.Width, config.Height) <= limit {
		return source, nil
	}
	return scaledImagePreview(src, limit)
}

func scaledImagePreview(src image.Image, limit int) (string, error) {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if longest := max(w, h); longest > limit {
		w, h = max(1, w*limit/longest), max(1, h*limit/longest)
		thumb := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				thumb.Set(x, y, src.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h))
			}
		}
		src = thumb
	}
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		return "", err
	}
	// Leave room for the dialog markup inside the host's document limit.
	if base64.StdEncoding.EncodedLen(b.Len())+len("data:image/png;base64,") > peb.MaxDocument-512 {
		return scaledImagePreview(src, max(w, h)*3/4)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}

func (a *agent) openImage(index string) error {
	n, err := strconv.Atoi(index)
	images := a.images[a.attachmentScope()]
	if err != nil || n < 0 || n >= len(images) {
		return nil
	}
	return a.showImage(images[n])
}

func (a *agent) openMessageImage(ref string) error {
	index, id, ok := strings.Cut(ref, "/")
	n, err := strconv.Atoi(index)
	if !ok || err != nil || n < 0 || a.selected == nil {
		return nil
	}
	for _, item := range a.selected.items {
		if item.data.ID == id && item.data.Type == "userMessage" && n < len(item.images) {
			return a.showImage(item.images[n])
		}
	}
	return nil
}

func (a *agent) showImage(image imageAttachment) error {
	if image.path != "" {
		preview, err := localImagePreview(image.path, a.context.ProjectPath, 1600)
		if err != nil {
			return fmt.Errorf("无法预览图片：%w", err)
		}
		return a.showImagePreview(preview)
	}
	// Keep the source intact; only build the larger, host-sized preview
	// when opened so ordinary chat updates reuse the small thumbnail.
	preview, err := imagePreview(image.url, 1600)
	if err != nil {
		return err
	}
	return a.showImagePreview(preview)
}

func (a *agent) showImagePreview(preview string) error {
	if err := a.closeComposerMenus(); err != nil {
		return err
	}
	b := markup.Acquire()
	defer b.Release()
	b.Open("section", "class", "codex-image-preview")
	b.Element("img", "src", preview, "alt", "图片预览")
	b.End()
	return a.publisher.Show(peb.UI{
		ID: "image-preview", Title: "图片预览", Kind: peb.Dialog, Context: a.context,
		Placement: peb.UIPlacement{Width: 800},
		View: &peb.EditorView{
			HTML: b.String(),
			CSS:  chatCSS,
		},
	})
}

func (a *agent) pasteImage(e peb.EditorEvent) error {
	a.setDraft(e.Value)
	if e.InputType == "error" {
		return fmt.Errorf("%s", e.Data)
	}
	if e.InputType != "image/png" {
		return nil
	}
	preview, err := imagePreview(e.Data, 160)
	if err != nil {
		return err
	}
	a.attachImage(a.attachmentScope(), imageAttachment{url: e.Data, preview: preview})
	a.dismissCompletion()
	return nil
}

func (a *agent) removeImage(index string) {
	n, err := strconv.Atoi(index)
	key := a.attachmentScope()
	images := a.images[key]
	if err != nil || n < 0 || n >= len(images) {
		return
	}
	images = slices.Delete(images, n, n+1)
	if len(images) == 0 {
		delete(a.images, key)
	} else {
		a.images[key] = images
	}
	a.workspaceDirty = true
}
