package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/x/ansi"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	argus "github.com/akhilparakka/argus"
)

// ── Palette ──────────────────────────────────────────────────────────────

var (
	cAccent    = lipgloss.Color("#A78BFA")
	cAccentDim = lipgloss.Color("#8B7FD4")
	cText      = lipgloss.Color("#E5E7EB")
	cMuted     = lipgloss.Color("#9CA3AF")
	cDim       = lipgloss.Color("#6B7280")
	cError     = lipgloss.Color("#F87171")
	cSuccess   = lipgloss.Color("#34D399")
	cBorder    = lipgloss.Color("#3F3F46")
)

// chatBanner is the full Argus ASCII logo (same as setup wizard).
const chatBanner = `
   █████╗ ██████╗  ██████╗ ██╗   ██╗███████╗
  ██╔══██╗██╔══██╗██╔════╝ ██║   ██║██╔════╝
  ███████║██████╔╝██║  ███╗██║   ██║███████╗
  ██╔══██║██╔══██╗██║   ██║██║   ██║╚════██║
  ██║  ██║██║  ██║╚██████╔╝╚██████╔╝███████║
  ╚═╝  ╚═╝╚═╝  ╚═╝ ╚═════╝  ╚═════╝ ╚══════╝
`

// ── Styles ─────────────────────────────────────────────────────────────

var (
	// No background — use terminal default (dark). Padding only for spacing.
	chatCardStyle = lipgloss.NewStyle().
			Padding(1, 2).
			MarginBottom(1)

	// Separator between cards
	cardSepStyle = lipgloss.NewStyle().
			Foreground(cBorder).
			MarginBottom(1)

	queryBadgeStyle = lipgloss.NewStyle().
			Background(cAccent).
			Foreground(lipgloss.Color("#0D0D0F")).
			Padding(0, 1).
			Bold(true).
			MarginRight(1)

	queryStyle = lipgloss.NewStyle().
			Foreground(cAccent).
			Bold(true)

	answerStyle = lipgloss.NewStyle().
			Foreground(cText).
			MarginTop(1).
			MarginBottom(1)

	metaStyle = lipgloss.NewStyle().
			Foreground(cDim).
			MarginTop(1).
			MarginBottom(1)

	sourcePanelStyle = lipgloss.NewStyle().
				BorderStyle(lipgloss.HiddenBorder()).
				PaddingLeft(2).
				MarginTop(1).
				Foreground(cDim)

	sourceKindStyle = lipgloss.NewStyle().
			Foreground(cSuccess).
			Bold(true)

	sourceNameStyle = lipgloss.NewStyle().
			Foreground(cAccentDim).
			Bold(true)

	chatInputStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(cBorder).
			Padding(0, 1)

	welcomeTitle = lipgloss.NewStyle().
			Foreground(cAccent).
			Bold(true).
			MarginBottom(1)

	welcomeBody = lipgloss.NewStyle().
			Foreground(cMuted).
			MarginBottom(1)

	cmdKeyStyle = lipgloss.NewStyle().
			Foreground(cAccentDim).
			Bold(true)

	cmdDescStyle = lipgloss.NewStyle().
			Foreground(cDim)

	chatErrorStyle = lipgloss.NewStyle().
			Foreground(cError).
			Bold(true)

	highlightStyle = lipgloss.NewStyle().
			Background(cAccentDim)
)

// ── Markdown cleaner ───────────────────────────────────────────────────

// stripMarkdown converts common markdown/LaTeX to plain text for terminal display.
func stripMarkdown(s string) string {
	replacements := []struct{ old, new string }{
		{"### ", ""}, {"## ", ""}, {"# ", ""},
		{"**", ""}, {"*", "• "},
		{"|", " | "},
		{"\\rightarrow", "→"}, {"\\leftarrow", "←"},
		{"```", ""}, {"`", ""},
	}
	for _, r := range replacements {
		s = strings.ReplaceAll(s, r.old, r.new)
	}
	// Collapse multiple blank lines
	for strings.Contains(s, "\n\n\n") {
		s = strings.ReplaceAll(s, "\n\n\n", "\n\n")
	}
	return s
}

// ── Messages ───────────────────────────────────────────────────────────

type chatResultMsg struct {
	result ChatResult
	err    error
}

// ChatModel is the chat pane.
type ChatModel struct {
	input      textinput.Model
	viewport   viewport.Model
	history    []ChatResult
	expanded   map[int]bool // which cards have sources expanded
	loading    bool
	spinner    spinner.Model
	engine     *ChatEngine
	workspace  string
	width      int
	height     int
	ready      bool
	scope      *argus.ComponentScope // nil = unscoped
	scopeComp  *argus.ComponentNode  // the component being scoped to (for display)
	// mouse selection state (stored in CONTENT coordinates, not terminal coordinates)
	selStart   [2]int // {contentX, contentY} — content line indices
	selEnd     [2]int
	selActive  bool
	// plain text copy of viewport content (without ANSI) for highlight maths
	rawLines   []string
	// glamour markdown renderer (lazy init)
	glamourRenderer *glamour.TermRenderer
}

// NewChatModel creates a new chat pane with the given engine and workspace.
func NewChatModel(engine *ChatEngine, workspace string) ChatModel {
	ti := textinput.New()
	ti.Placeholder = "Ask about the codebase..."
	ti.Focus()
	ti.CharLimit = 2000
	ti.Prompt = "> "
	styles := textinput.DefaultDarkStyles()
	styles.Focused.Prompt = lipgloss.NewStyle().Foreground(cAccent)
	styles.Focused.Text = lipgloss.NewStyle().Foreground(cText)
	styles.Focused.Placeholder = lipgloss.NewStyle().Foreground(cDim)
	styles.Blurred = styles.Focused
	ti.SetStyles(styles)

	sp := spinner.New(spinner.WithSpinner(spinner.Dot))
	sp.Style = lipgloss.NewStyle().Foreground(cAccent)

	return ChatModel{
		input:     ti,
		spinner:   sp,
		engine:    engine,
		workspace: workspace,
		expanded:  make(map[int]bool),
	}
}

func (m *ChatModel) SetSize(w, h int) {
	m.width = w
	m.height = h

	inputHeight := 3
	vpHeight := h - inputHeight
	if vpHeight < 1 {
		vpHeight = 1
	}

	if !m.ready {
		m.viewport = viewport.New(viewport.WithWidth(w), viewport.WithHeight(vpHeight))
		welcome := m.welcomeText()
		m.viewport.SetContent(welcome)
		m.rawLines = strings.Split(ansi.Strip(welcome), "\n")
		m.ready = true
	} else {
		oldWidth := m.viewport.Width()
		m.viewport.SetWidth(w)
		m.viewport.SetHeight(vpHeight)
		if w != oldWidth {
			m.rebuildViewport()
		}
	}

	m.input.SetWidth(w - 6)
}

func (m ChatModel) welcomeText() string {
	contentWidth := m.width - 8
	if contentWidth < 20 {
		contentWidth = 20
	}

	var b strings.Builder

	b.WriteString(welcomeTitle.Render(chatBanner))
	b.WriteString("\n\n")

	if m.scopeComp != nil {
		// Scoped welcome: show component details
		comp := m.scopeComp
		b.WriteString(welcomeBody.Width(contentWidth).Render(
			fmt.Sprintf("Chatting with: %s [%s]", comp.Name, comp.Role),
		))
		b.WriteString("\n")
		if comp.Description != "" {
			b.WriteString(welcomeBody.Width(contentWidth).Render(comp.Description))
			b.WriteString("\n")
		}
		b.WriteString(welcomeBody.Width(contentWidth).Render(
			fmt.Sprintf("%d symbols | depends on: %s", comp.FileCount, strings.Join(comp.Downstream, ", ")),
		))
		b.WriteString("\n\n")
		b.WriteString(welcomeBody.Render("Press Esc to return to global chat"))
		b.WriteString("\n")
	} else {
		// Unscoped welcome
		b.WriteString(welcomeBody.Width(contentWidth).Render(
			"Ask a question about your codebase. The AI retrieves relevant symbols and synthesizes an answer.",
		))
		b.WriteString("\n\n")

		b.WriteString(welcomeBody.Render("Navigation:"))
		b.WriteString("\n")

		cmds := []struct{ key, desc string }{
			{"Tab", "open component selector"},
			{"Enter", "select component / submit query"},
			{"Esc", "return to global chat (when scoped)"},
			{"Ctrl+E", "expand/collapse sources"},
			{"Ctrl+Y", "copy selected text"},
		}

		for _, c := range cmds {
			key := cmdKeyStyle.Render(fmt.Sprintf("%-18s", c.key))
			desc := cmdDescStyle.Render(c.desc)
			b.WriteString(fmt.Sprintf("  %s %s\n", key, desc))
		}
	}

	return b.String()
}

func (m ChatModel) Init() tea.Cmd {
	return m.spinner.Tick
}

// SetScope sets the component scope and rebuilds the welcome screen.
func (m *ChatModel) SetScope(comp *argus.ComponentNode) {
	m.scopeComp = comp
	if comp != nil {
		m.scope = &argus.ComponentScope{
			Name:        comp.Name,
			IncludeDeps: true,
			MaxDeps:     3,
		}
		m.input.Placeholder = fmt.Sprintf("Ask about %s...", comp.Name)
	} else {
		m.scope = nil
		m.scopeComp = nil
		m.input.Placeholder = "Ask about the codebase..."
	}
	m.history = nil
	m.expanded = make(map[int]bool)
	m.rebuildViewport()
}

func (m ChatModel) Update(msg tea.Msg) (ChatModel, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case chatResultMsg:
		m.loading = false
		if msg.err != nil {
			m.appendError(msg.err)
		} else {
			m.history = append(m.history, msg.result)
		}
		m.rebuildViewport()
		m.viewport.GotoBottom()
		return m, nil

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			cmds = append(cmds, cmd)
		}

	case tea.KeyPressMsg:
		if m.loading {
			// ctrl+c is handled at the TUIModel level (shows quit dialog)
			return m, nil
		}
		// Toggle sources with Ctrl+e
		if msg.String() == "ctrl+e" {
			if len(m.history) > 0 {
				lastIdx := len(m.history) - 1
				m.expanded[lastIdx] = !m.expanded[lastIdx]
				m.rebuildViewport()
			}
			return m, nil
		}
		// Copy selected text or visible viewport with Ctrl+y
		if msg.String() == "ctrl+y" {
			text := m.getSelectedText()
			if text == "" {
				text = ansi.Strip(m.viewport.GetContent())
			}
			if text != "" {
				return m, tea.Sequence(
					tea.SetClipboard(text),
					func() tea.Msg {
						_ = clipboard.WriteAll(text)
						return nil
					},
				)
			}
			return m, nil
		}
		// Clear scope with Escape (only when scoped)
		if msg.String() == "esc" && m.scope != nil {
			m.SetScope(nil)
			return m, nil
		}
		switch msg.Key().Code {
		case tea.KeyEnter:
			query := strings.TrimSpace(m.input.Value())
			if query == "" {
				return m, nil
			}
			m.input.SetValue("")
			m.loading = true
			m.clearSelection()
			cmds = append(cmds, m.executeQuery(query), m.spinner.Tick)
			return m, tea.Batch(cmds...)
		}

	// Mouse click starts selection — store in CONTENT coordinates
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			m.selStart = [2]int{msg.X - 1, msg.Y - 1 + m.viewport.YOffset()}
			m.selEnd = m.selStart
			m.selActive = true
			m.applyHighlight()
			return m, nil
		}

	// Mouse drag updates selection end and auto-scrolls at edges
	case tea.MouseMotionMsg:
		if m.selActive && msg.Button == tea.MouseLeft {
			// Store in content coordinates
			m.selEnd = [2]int{msg.X - 1, msg.Y - 1 + m.viewport.YOffset()}

			// Auto-scroll when dragging near viewport edges
			contentTop := 1     // just inside top border
			contentBottom := m.viewport.Height() - 2 // just above bottom edge
			if msg.Y <= contentTop && m.viewport.YOffset() > 0 {
				m.viewport.ScrollUp(1)
			} else if msg.Y >= contentBottom {
				// Approximate max offset: total lines - visible height
				maxOffset := len(m.rawLines) - m.viewport.Height()
				if maxOffset < 0 {
					maxOffset = 0
				}
				if m.viewport.YOffset() < maxOffset {
					m.viewport.ScrollDown(1)
				}
			}

			m.applyHighlight()
			return m, nil
		}

	// Mouse release: stop selection and optionally copy
	case tea.MouseReleaseMsg:
		if m.selActive && msg.Button == tea.MouseLeft {
			m.selEnd = [2]int{msg.X - 1, msg.Y - 1 + m.viewport.YOffset()}
			m.selActive = false
			m.applyHighlight()
			selected := m.getSelectedText()
			if selected != "" {
				return m, tea.Sequence(
					tea.SetClipboard(selected),
					func() tea.Msg {
						_ = clipboard.WriteAll(selected)
						return nil
					},
				)
			}
			return m, nil
		}
	}

	// Forward to input and viewport (viewport handles scroll keys naturally)
	if !m.loading {
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		cmds = append(cmds, cmd)
	}

	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	cmds = append(cmds, cmd)

	return m, tea.Batch(cmds...)
}

func (m *ChatModel) executeQuery(query string) tea.Cmd {
	engine := m.engine
	ws := m.workspace
	scope := m.scope
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		result, err := engine.Ask(ctx, query, ws, scope)
		return chatResultMsg{result: result, err: err}
	}
}

func (m *ChatModel) appendError(err error) {
	m.history = append(m.history, ChatResult{
		Query: "(error)",
		Error: err.Error(),
	})
}

// ── Rendering ──────────────────────────────────────────────────────────

func (m *ChatModel) rebuildViewport() {
	var b strings.Builder
	b.WriteString(m.welcomeText())
	for i, r := range m.history {
		b.WriteString(m.renderCard(i, r))
	}
	content := b.String()
	m.viewport.SetContent(content)
	m.rawLines = strings.Split(ansi.Strip(content), "\n")
}

func (m *ChatModel) renderCard(idx int, r ChatResult) string {
	isExpanded := m.expanded[idx]

	innerW := m.width - 8
	if innerW < 10 {
		innerW = 10
	}

	// Header: badge + query
	badge := queryBadgeStyle.Render(fmt.Sprintf("Q%d", idx+1))
	query := queryStyle.Width(innerW - lipgloss.Width(badge) - 1).Render(r.Query)
	header := lipgloss.JoinHorizontal(lipgloss.Left, badge, " ", query)

	// Meta line with toggle hint
	var meta string
	if len(r.Sources) > 0 {
		srcCount := fmt.Sprintf("%d sources", len(r.Sources))
		hint := " [ctrl+e: expand]"
		if isExpanded {
			hint = " [ctrl+e: collapse]"
		}
		meta = metaStyle.Render(srcCount + hint)
	}

	// Body (markdown rendered with glamour, or plain error)
	var body string
	if r.Error != "" {
		body = chatErrorStyle.Width(innerW).Render("Error: " + r.Error)
	} else {
		body = m.renderMarkdown(r.Answer, innerW)
	}

	// Sources (expandable, NOT in main chat space by default)
	var sources string
	if isExpanded && len(r.Sources) > 0 {
		var sb strings.Builder
		for _, src := range r.Sources {
			sb.WriteString(m.renderSource(src, innerW-2))
			sb.WriteString("\n")
		}
		sources = sourcePanelStyle.Render(sb.String())
	}

	// Assemble card content
	parts := []string{header}
	if meta != "" {
		parts = append(parts, meta)
	}
	parts = append(parts, "", body)
	if sources != "" {
		parts = append(parts, sources)
	}
	content := lipgloss.JoinVertical(lipgloss.Left, parts...)

	return chatCardStyle.Width(m.width - 4).Render(content)
}

func (m *ChatModel) renderSource(src argus.CodeNode, width int) string {
	path := fmt.Sprintf("%s:%d", src.FilePath, src.StartLine)
	line := lipgloss.JoinHorizontal(lipgloss.Left,
		sourceKindStyle.Render(fmt.Sprintf("[%s]", src.Kind)),
		" ",
		sourceNameStyle.Render(src.Name),
		"  ",
		lipgloss.NewStyle().Foreground(cDim).Render(path),
	)

	var extra []string
	if src.Signature != "" {
		sig := lipgloss.NewStyle().Foreground(cDim).Width(width - 4).Render(src.Signature)
		extra = append(extra, "  "+sig)
	}
	if src.DocComment != "" {
		doc := src.DocComment
		if len(doc) > 100 {
			doc = doc[:100] + "..."
		}
		docLine := lipgloss.NewStyle().Foreground(cDim).Width(width - 4).Render(doc)
		extra = append(extra, "  "+docLine)
	}

	if len(extra) > 0 {
		return line + "\n" + strings.Join(extra, "\n")
	}
	return line
}

func (m *ChatModel) renderMarkdown(md string, width int) string {
	if md == "" {
		return ""
	}
	// Lazy-init glamour renderer with dark theme and word wrap
	if m.glamourRenderer == nil {
		r, err := glamour.NewTermRenderer(
			glamour.WithAutoStyle(),
			glamour.WithWordWrap(width),
		)
		if err != nil {
			// Fallback to stripped markdown
			return answerStyle.Width(width).Render(stripMarkdown(md))
		}
		m.glamourRenderer = r
	}
	rendered, err := m.glamourRenderer.Render(md)
	if err != nil {
		return answerStyle.Width(width).Render(stripMarkdown(md))
	}
	return rendered
}

func (m ChatModel) View() string {
	if !m.ready {
		return "Initializing..."
	}

	vpView := m.viewport.View()

	var inputLine string
	if m.loading {
		inputLine = m.spinner.View() + "  Thinking..."
	} else {
		inputLine = m.input.View()
	}

	inputBox := chatInputStyle.Width(m.width - 2).Render(inputLine)

	return lipgloss.JoinVertical(lipgloss.Left, vpView, inputBox)
}

// clearSelection resets the mouse selection state and restores the styled content.
func (m *ChatModel) clearSelection() {
	m.selActive = false
	m.selStart = [2]int{-1, -1}
	m.selEnd = [2]int{-1, -1}
	m.rebuildViewport()
}

// applyHighlight rebuilds the viewport content with visual selection highlight.
// When there is no selection it restores the styled content via rebuildViewport().
func (m *ChatModel) applyHighlight() {
	if len(m.rawLines) == 0 {
		return
	}

	// No selection → restore styled view.
	if m.selStart == m.selEnd && !m.selActive {
		m.rebuildViewport()
		return
	}

	startX, startY := m.selStart[0], m.selStart[1]
	endX, endY := m.selEnd[0], m.selEnd[1]
	if startY > endY || (startY == endY && startX > endX) {
		startX, endX = endX, startX
		startY, endY = endY, startY
	}

	yOffset := m.viewport.YOffset()

	var out strings.Builder
	for vy, line := range m.rawLines {
		// Determine if this line is in the visible viewport
		termY := vy - yOffset
		if termY < 0 || termY >= m.viewport.Height() {
			out.WriteString(line)
		} else {
			if vy < startY || vy > endY {
				out.WriteString(line)
			} else {
				sx := startX
				if vy > startY {
					sx = 0
				}
				ex := endX + 1 // inclusive
				if vy < endY {
					ex = len(line)
				}
				if sx < 0 {
					sx = 0
				}
				if ex > len(line) {
					ex = len(line)
				}

				if sx < ex {
					if sx > 0 {
						out.WriteString(line[:sx])
					}
					out.WriteString(highlightStyle.Render(line[sx:ex]))
					if ex < len(line) {
						out.WriteString(line[ex:])
					}
				} else {
					out.WriteString(line)
				}
			}
		}
		if vy < len(m.rawLines)-1 {
			out.WriteString("\n")
		}
	}
	m.viewport.SetContent(out.String())
}

// getSelectedText extracts the text between selStart and selEnd.
// selStart/selEnd are stored in CONTENT coordinates (line indices in rawLines).
func (m *ChatModel) getSelectedText() string {
	if m.selStart == m.selEnd && !m.selActive {
		return ""
	}

	startX, startY := m.selStart[0], m.selStart[1]
	endX, endY := m.selEnd[0], m.selEnd[1]
	if startY > endY || (startY == endY && startX > endX) {
		startX, endX = endX, startX
		startY, endY = endY, startY
	}

	var b strings.Builder
	for y := startY; y <= endY; y++ {
		if y < 0 || y >= len(m.rawLines) {
			continue
		}
		line := m.rawLines[y]

		sx := startX
		ex := endX + 1 // inclusive
		if y > startY {
			sx = 0
		}
		if y < endY {
			ex = len(line)
		}
		if sx < 0 {
			sx = 0
		}
		if ex > len(line) {
			ex = len(line)
		}
		if sx < ex {
			b.WriteString(line[sx:ex])
		}
		if y < endY {
			b.WriteString("\n")
		}
	}
	return b.String()
}
