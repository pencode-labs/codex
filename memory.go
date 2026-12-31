package main

import "unsafe"

// Completed background transcripts are reloadable from app-server. Keep a
// small recent cache, while live subscriptions, approvals and edits own their
// full working state independently of whether their tab is visible.
func (a *agent) trimConversations() {
	for {
		var oldest *conversation
		count, bytes := 0, 0
		for _, c := range a.conversations {
			if c == a.selected && a.workspaceOpen && !a.workspaceHidden || c.busy || c.observing || len(c.requests) != 0 || c.editing != nil {
				continue
			}
			c.itemsByID = nil
			c.releasePaintBefore(len(c.items))
			size := c.reloadableTranscriptBytes()
			if size == 0 {
				continue
			}
			count++
			bytes += size
			if oldest == nil || c.viewed < oldest.viewed {
				oldest = c
			}
		}
		if count <= 4 && bytes <= 1<<20 {
			return
		}
		oldest.clearServerHistory()
		oldest.progress, oldest.files = nil, nil
		oldest.cursor, oldest.loaded = "", false
	}
}

func (c *conversation) reloadableTranscriptBytes() int {
	bytes := 0
	var files *turnFiles
	for _, item := range c.items {
		if item.sendError != "" {
			continue
		}
		bytes += int(unsafe.Sizeof((*chatItem)(nil))) + int(unsafe.Sizeof(chatItem{})) + item.text.Cap() + item.output.Cap() + len(item.data.Command)
		for _, change := range item.data.Changes {
			bytes += len(change.Diff)
		}
		for _, path := range item.attachments {
			bytes += len(path)
		}
		for _, image := range item.images {
			bytes += len(image.url) + len(image.path) + len(image.preview)
		}
		if item.files != nil && item.files != files {
			files = item.files
			for _, file := range files.files {
				for _, diff := range file.diffs {
					bytes += len(diff.text)
				}
			}
		}
	}
	return bytes
}

func (c *conversation) releasePaintBefore(end int) {
	var visible *turnFiles
	if end < len(c.items) {
		visible = c.items[end].files
	}
	for _, item := range c.items[:end] {
		item.html, item.linkBindings, item.flowcharts = "", nil, nil
		if files := item.files; files != nil && files != visible {
			files.html, files.liveHTML = "", ""
			files.bindings = nil
		}
	}
}
