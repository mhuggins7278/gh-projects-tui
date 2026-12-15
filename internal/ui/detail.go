package ui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/glamour"
	glamouransi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type detailViewportState struct {
	detailOffset  int
	detailShowAll bool
}

// Keep one rendered document per model. Scrolling only slices these lines;
// new detail data, panel width, and the field toggle select a new document.
type detailLineCache struct {
	mu      sync.Mutex
	detail  *github.ItemDetail
	width   int
	showAll bool
	state   string
	lines   []string
	blocks  markdownBlockCache
}

func (m Model) renderedDetailLines() []string {
	if m.detail == nil {
		return nil
	}
	cache := m.detailRenderCache
	if cache == nil {
		return detailLines(*m.detail, m.detailPanelWidth(), m.detailShowAll)
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	state := ""
	if m.detail.Content != nil {
		state = m.detail.Content.State
	}
	width := m.detailPanelWidth()
	if cache.detail != m.detail || cache.width != width || cache.showAll != m.detailShowAll || cache.state != state {
		cache.lines = detailLinesWithMarkdown(*m.detail, width, m.detailShowAll, cache.blocks.renderer(width-4))
		cache.detail, cache.width, cache.showAll, cache.state = m.detail, width, m.detailShowAll, state
	}
	return cache.lines
}

func (m Model) renderDetailPanel() string {
	frame := detailFrameStyle.Width(m.detailPanelWidth())
	if m.detailVisible {
		frame = frame.Height(m.detailPanelHeight())
	}
	if m.detailLoading {
		return frame.Render(sectionStyle.Render("Loading item details..."))
	}
	if m.detailErr != nil {
		body := errorStyle.Render("Detail failed: "+m.detailErr.Error()) + "\n" + mutedStyle.Render("Press esc to return to the board.")
		return frame.Render(body)
	}
	if m.detail == nil {
		return frame.Render(mutedStyle.Render("No item selected."))
	}
	if m.tableEditor != nil && m.tableEditor.detail {
		return frame.Render(m.renderTableEditor())
	}
	if m.issueMetadataEditor != nil {
		return frame.Render(m.renderIssueMetadataEditor())
	}
	if m.commentEditing {
		target := "issue"
		if m.detail.Content.Number > 0 {
			target = fmt.Sprintf("issue #%d", m.detail.Content.Number)
		}
		return frame.Render(sectionStyle.Render("New comment on "+target) + "\n" + truncateText(m.detail.Content.Title, m.detailPanelWidth()-4) + "\n\n" + m.renderCommentMentions() + m.commentDraft + "_\n\n" + mutedStyle.Render(commentKeyHints))
	}
	if m.issueActionConfirm {
		action := "Reopen"
		if m.issueActionClosing {
			action = "Close"
		}
		return frame.Render(sectionStyle.Render(fmt.Sprintf("%s issue #%d?", action, m.detail.Content.Number)) + "\n" + truncateText(m.detail.Content.Title, m.detailPanelWidth()-4) + "\n\n" + mutedStyle.Render("enter confirm · esc cancel"))
	}

	lines := m.renderedDetailLines()
	viewport := m.detailViewportLines()
	start := 0
	var end int
	for {
		// Reapply the requested offset after reserving space for scroll markers.
		// The usable viewport can shrink when a marker is needed, which changes
		// the maximum valid start position by a line or two.
		start = m.detailOffset
		if start < 0 {
			start = 0
		}
		maxStart := len(lines) - viewport
		if maxStart < 0 {
			maxStart = 0
		}
		if start > maxStart {
			start = maxStart
		}
		end = start + viewport
		if end > len(lines) {
			end = len(lines)
		}
		markers := 0
		if start > 0 {
			markers++
		}
		if end < len(lines) {
			markers++
		}
		available := m.bodyCanvasHeight() - 4 - markers
		if available >= viewport || viewport <= 6 {
			break
		}
		viewport = available
	}
	visible := append([]string(nil), lines[start:end]...)
	if start > 0 {
		visible = append([]string{mutedStyle.Render("... scroll up for more")}, visible...)
	}
	if end < len(lines) {
		visible = append(visible, mutedStyle.Render("... scroll down for more"))
	}
	return frame.Render(strings.Join(visible, "\n"))
}

func (m Model) detailPanelWidth() int {
	if m.detailVisible {
		width := (m.frameContentWidth() - 4) * 85 / 100
		if width > 160 {
			width = 160
		}
		if width < 12 {
			return 12
		}
		return width
	}
	width := m.frameContentWidth() - 8
	if width > 108 {
		width = 108
	}
	if width < 24 {
		width = m.frameContentWidth() - 4
	}
	if width < 16 {
		return 16
	}
	return width
}

func (m Model) detailPanelHeight() int {
	height := m.bodyCanvasHeight() - 4
	if height < 4 {
		return 4
	}
	return height
}

func (m Model) detailViewportLines() int {
	lines := m.bodyCanvasHeight() - 4
	if lines < 6 {
		return 6
	}
	return lines
}

func (m Model) detailMaxOffset() int {
	if m.detail == nil {
		return 0
	}
	lineCount := len(m.renderedDetailLines())
	viewport := m.detailViewportLines()
	if lineCount <= viewport {
		return 0
	}
	if viewport > 6 {
		viewport--
	}
	return lineCount - viewport
}

func (m *Model) moveDetail(delta int) {
	if m.detail == nil {
		return
	}
	max := m.detailMaxOffset()
	if m.detailOffset > max {
		m.detailOffset = max
	}
	m.detailOffset += delta
	if m.detailOffset < 0 {
		m.detailOffset = 0
	}
	if m.detailOffset > max {
		m.detailOffset = max
	}
}

func renderPopover(base, popup string, width, height int) string {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	baseLines := strings.Split(base, "\n")
	popupLines := strings.Split(popup, "\n")
	popupWidth := 0
	for _, line := range popupLines {
		if lineWidth := ansi.StringWidth(line); lineWidth > popupWidth {
			popupWidth = lineWidth
		}
	}
	if popupWidth > width {
		popupWidth = width
	}
	if len(popupLines) > height {
		popupLines = popupLines[:height]
	}
	x := (width - popupWidth) / 2
	y := (height - len(popupLines)) / 2
	if y < 0 {
		y = 0
	}
	lines := make([]string, height)
	for row := 0; row < height; row++ {
		baseLine := ""
		if row < len(baseLines) {
			baseLine = baseLines[row]
		}
		if row < y || row >= y+len(popupLines) {
			lines[row] = padANSI(baseLine, width)
			continue
		}
		popupLine := ansi.Truncate(popupLines[row-y], popupWidth, "")
		popupLine = padANSI(popupLine, popupWidth)
		left := ansi.Cut(baseLine, 0, x)
		left = padANSI(left, x)
		right := ansi.Cut(baseLine, x+popupWidth, width)
		right = padANSI(right, width-x-popupWidth)
		// A clipped highlighted row may leave its background active. Reset
		// terminal attributes at each overlay boundary so it cannot tint the
		// detail panel or the remainder of the row.
		lines[row] = left + "\x1b[0m" + popupLine + "\x1b[0m" + right
	}
	return strings.Join(lines, "\n")
}

func padANSI(value string, width int) string {
	remaining := width - ansi.StringWidth(value)
	if remaining <= 0 {
		return value
	}
	return value + strings.Repeat(" ", remaining)
}

func detailLines(detail github.ItemDetail, width int, showAllFields bool) []string {
	return detailLinesWithMarkdown(detail, width, showAllFields, newMarkdownRenderer(width-4).render)
}

func detailLinesWithMarkdown(detail github.ItemDetail, width int, showAllFields bool, renderMarkdown func(string) []string) []string {
	lines := make([]string, 0, len(detail.Fields)+12)
	if detail.Content == nil {
		lines = append(lines, detailLabelStyle.Render("Content"), errorStyle.Render("Unavailable or deleted"))
		return lines
	}
	identity := contentKind(detail.Content)
	if detail.Content.Number > 0 {
		identity += fmt.Sprintf(" #%d", detail.Content.Number)
	}
	lines = append(lines,
		titleStyle.Render(truncateText(detail.Content.Title, width-4)),
		itemKindStyle(contentKind(detail.Content)).Render(identity),
	)
	if detail.Content.Kind == "Issue" && detail.Content.State != "" {
		lines = append(lines, "State: "+detail.Content.State)
	}
	if detail.Content.Kind == "Issue" && detail.Content.Author != "" {
		lines = append(lines, "Author: @"+detail.Content.Author)
	}
	if detail.Content.URL != "" {
		lines = append(lines, mutedStyle.Render(truncateText(detail.Content.URL, width-4)))
	}

	if pills := detailFieldPills(detail.Fields, width-4, showAllFields); len(pills) > 0 {
		lines = append(lines, "")
		if detail.Content.Kind != "Issue" {
			propertyHeading := "Properties"
			if showAllFields {
				propertyHeading += " (all fields)"
			}
			lines = append(lines, detailLabelStyle.Render(propertyHeading))
		}
		lines = append(lines, pills...)
	}

	lines = append(lines, "")
	if detail.Content.Kind != "Issue" {
		lines = append(lines, sectionStyle.Render("Body"))
	}
	if !detail.Content.BodyAvailable {
		lines = append(lines, statusStyle.Render("Body unavailable or inaccessible"))
	} else if strings.TrimSpace(detail.Content.Body) == "" {
		lines = append(lines, mutedStyle.Render("(empty body)"))
	} else {
		lines = append(lines, renderMarkdown(detail.Content.Body)...)
	}

	if detail.Content.Kind == "Issue" {
		lines = append(lines, "")
		switch {
		case detail.CommentsError != "":
			lines = append(lines, errorStyle.Render("Comments unavailable: "+detail.CommentsError))
		case detail.CommentsLoading:
			lines = append(lines, mutedStyle.Render("Loading comments…"))
		case !detail.CommentsLoaded:
			lines = append(lines, mutedStyle.Render("Comments have not been loaded"))
		case len(detail.Comments) == 0:
			lines = append(lines, mutedStyle.Render("No comments yet."))
		}
		if len(detail.Comments) > 0 {
			for index, comment := range detail.Comments {
				if index > 0 {
					lines = append(lines, "")
				}
				lines = append(lines, detailLabelStyle.Render(comment.Author+" · "+formatCommentTime(comment.CreatedAt)))
				if strings.TrimSpace(comment.Body) == "" {
					lines = append(lines, mutedStyle.Render("(empty comment)"))
				} else {
					lines = append(lines, renderMarkdown(comment.Body)...)
				}
			}
		}
	}

	return lines
}

func formatCommentTime(raw string) string {
	created, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return raw
	}
	return created.Local().Format("Jan 2, 2006 3:04 PM")
}

func detailFieldPills(fields []github.DetailField, width int, showAll bool) []string {
	if width < 12 {
		width = 12
	}
	lines := make([]string, 0, len(fields))
	current := ""
	for _, field := range fields {
		name := strings.TrimSpace(field.Field.Name)
		if name == "" {
			name = "Unnamed field"
		}
		if strings.EqualFold(name, "title") {
			continue
		}
		value, populated := detailFieldDisplay(field)
		unavailable := field.Value != nil && !field.Value.Available
		if !showAll && (!populated || unavailable) {
			continue
		}
		pillText := truncateText(name+": "+value, width-2)
		pill := detailFieldPillStyleFor(name, populated, unavailable).Render(pillText)
		if current == "" {
			current = pill
			continue
		}
		if ansi.StringWidth(current)+2+ansi.StringWidth(pill) <= width {
			current += "  " + pill
			continue
		}
		lines = append(lines, current)
		current = pill
	}
	if current != "" {
		lines = append(lines, current)
	}
	return lines
}

func detailFieldDisplay(field github.DetailField) (string, bool) {
	if field.Value == nil {
		return "No value", false
	}
	if !field.Value.Available {
		return "Unavailable", true
	}
	if strings.TrimSpace(field.Value.Value) == "" {
		return "No value", false
	}
	return field.Value.Value, true
}

func detailFieldPillStyleFor(name string, populated, unavailable bool) lipgloss.Style {
	if unavailable {
		return warningPillStyle
	}
	if !populated {
		return emptyPillStyle
	}
	switch strings.ToLower(name) {
	case "status", "state":
		return statusPillStyle
	case "priority":
		return priorityPillStyle
	default:
		return detailPillStyle
	}
}

func renderMarkdown(body string, width int) []string {
	return newMarkdownRenderer(width).render(body)
}

// A renderer belongs to one document render; it is never shared across models
// or goroutines. Render converts each body into its own output buffer.
type markdownRenderer struct {
	term        *glamour.TermRenderer
	width       int
	initialized bool
}

func newMarkdownRenderer(width int) *markdownRenderer {
	return &markdownRenderer{width: width}
}

func markdownStyle() glamouransi.StyleConfig {
	style := styles.DarkStyleConfig
	margin := uint(0)
	headingColor := "#58a6ff"
	codeColor := "#d2a8ff"
	linkColor := "#58a6ff"
	style.Document.Margin = &margin
	style.CodeBlock.Margin = &margin
	style.Heading.Color = &headingColor
	style.H1.BackgroundColor = nil
	style.H1.Prefix, style.H1.Suffix = "", ""
	style.H2.Prefix, style.H3.Prefix = "", ""
	style.H4.Prefix, style.H5.Prefix, style.H6.Prefix = "", "", ""
	style.Code.Color = &codeColor
	style.Code.BackgroundColor = nil
	style.Code.Prefix, style.Code.Suffix = "", ""
	style.Link.Color = &linkColor
	style.LinkText.Color = &linkColor
	return style
}

func (r *markdownRenderer) render(body string) []string {
	// Empty/unavailable body and comment sections need no Markdown renderer.
	if !r.initialized {
		r.term, _ = glamour.NewTermRenderer(
			glamour.WithStyles(markdownStyle()),
			glamour.WithWordWrap(r.width),
			glamour.WithPreservedNewLines(),
			glamour.WithTableWrap(false),
			glamour.WithEmoji(),
		)
		r.initialized = true
	}
	if r.term != nil {
		rendered, renderErr := r.term.Render(body)
		if renderErr == nil {
			rendered = strings.Trim(rendered, "\n")
			if rendered == "" {
				return []string{""}
			}
			var lines []string
			for _, line := range strings.Split(rendered, "\n") {
				if r.width > 0 && ansi.StringWidth(line) > r.width {
					line = ansi.Hardwrap(line, r.width, true)
				}
				lines = append(lines, strings.Split(line, "\n")...)
			}
			return lines
		}
	}
	return renderMarkdownFallback(body, r.width)
}

func renderMarkdownFallback(body string, width int) []string {
	lines := make([]string, 0)
	inCode := false
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimRight(raw, " \t")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			for _, wrapped := range wrapText(line, width-2) {
				lines = append(lines, bodyCodeStyle.Render("  "+wrapped))
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "#"):
			heading := strings.TrimSpace(strings.TrimLeft(trimmed, "#"))
			for _, wrapped := range wrapText(heading, width) {
				lines = append(lines, sectionStyle.Render(wrapped))
			}
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			for index, wrapped := range wrapText(trimmed[2:], width-4) {
				prefix := "    "
				if index == 0 {
					prefix = "  - "
				}
				lines = append(lines, bodyTextStyle.Render(prefix+wrapped))
			}
		case strings.HasPrefix(trimmed, ">"):
			for _, wrapped := range wrapText(strings.TrimSpace(strings.TrimPrefix(trimmed, ">")), width-4) {
				lines = append(lines, bodyQuoteStyle.Render("  > "+wrapped))
			}
		case trimmed == "":
			lines = append(lines, "")
		default:
			for _, wrapped := range wrapText(trimmed, width) {
				lines = append(lines, bodyTextStyle.Render(wrapped))
			}
		}
	}
	return lines
}

func wrapText(value string, width int) []string {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" {
		return []string{""}
	}
	if width < 1 {
		return []string{value}
	}
	lines := strings.Split(ansi.Wrap(value, width, ""), "\n")
	// A grapheme wider than the whole column cannot fit; clip it without
	// splitting its combining marks or emitting an overflowing cell.
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], width, "")
	}
	return lines
}

type markdownBlockCache struct {
	width int
	bytes int
	lines map[string][]string
}

func (c *markdownBlockCache) renderer(width int) func(string) []string {
	var renderer *markdownRenderer
	return c.withRender(width, func(body string) []string {
		if renderer == nil {
			renderer = newMarkdownRenderer(width)
		}
		return renderer.render(body)
	})
}

func (c *markdownBlockCache) withRender(width int, render func(string) []string) func(string) []string {
	const maxBlocks = 512
	const maxBytes = 4 << 20
	if c.lines == nil || c.width != width {
		c.lines, c.bytes, c.width = make(map[string][]string), 0, width
	}
	return func(body string) []string {
		if lines, ok := c.lines[body]; ok {
			return lines
		}
		lines := render(body)
		size := len(body)
		for _, line := range lines {
			size += len(line) + 16
		}
		if size <= maxBytes {
			if len(c.lines) >= maxBlocks || c.bytes+size > maxBytes {
				clear(c.lines)
				c.bytes = 0
			}
			c.lines[body] = lines
			c.bytes += size
		}
		return lines
	}
}
