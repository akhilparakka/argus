package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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
	input     textinput.Model
	viewport  viewport.Model
	history   []ChatResult
	expanded  map[int]bool // which cards have sources expanded
	loading   bool
	spinner   spinner.Model
	engine    *ChatEngine
	workspace string
	width     int
	height    int
	ready     bool
}

func NewChatModel(engine *ChatEngine, workspace string) ChatModel {
	ti := textinput.New()
	ti.Placeholder = "Ask about the codebase..."
	ti.Focus()
	ti.CharLimit = 2000
	ti.Prompt = "> "
	ti.PromptStyle = lipgloss.NewStyle().Foreground(cAccent)
	ti.TextStyle = lipgloss.NewStyle().Foreground(cText)
	ti.PlaceholderStyle = lipgloss.NewStyle().Foreground(cDim)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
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
		m.viewport = viewport.New(w, vpHeight)
		m.viewport.SetContent(m.welcomeText())
		m.ready = true
	} else {
		oldWidth := m.viewport.Width
		m.viewport.Width = w
		m.viewport.Height = vpHeight
		if w != oldWidth {
			m.rebuildViewport()
		}
	}

	m.input.Width = w - 6
}

func (m ChatModel) welcomeText() string {
	contentWidth := m.width - 8
	if contentWidth < 20 {
		contentWidth = 20
	}

	var b strings.Builder

	b.WriteString(welcomeTitle.Render(chatBanner))
	b.WriteString("\n\n")

	b.WriteString(welcomeBody.Width(contentWidth).Render(
		"Ask a question about your codebase. The AI retrieves relevant symbols and synthesizes an answer.",
	))
	b.WriteString("\n\n")

	b.WriteString(welcomeBody.Render("Commands:"))
	b.WriteString("\n")

	cmds := []struct{ key, desc string }{
		{"/code <query>", "search code symbols"},
		{"/components", "list detected components"},
		{"/callgraph <func>", "show call graph"},
		{"/stats", "code graph stats"},
	}

	for _, c := range cmds {
		key := cmdKeyStyle.Render(fmt.Sprintf("%-18s", c.key))
		desc := cmdDescStyle.Render(c.desc)
		b.WriteString(fmt.Sprintf("  %s %s\n", key, desc))
	}

	return b.String()
}

func (m ChatModel) Init() tea.Cmd {
	return m.spinner.Tick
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

	case tea.KeyMsg:
		if m.loading {
			if msg.Type == tea.KeyCtrlC {
				return m, tea.Quit
			}
			return m, nil
		}
		// Toggle sources with Ctrl+e (won't conflict with typing 'e')
		if msg.String() == "ctrl+e" {
			if len(m.history) > 0 {
				lastIdx := len(m.history) - 1
				m.expanded[lastIdx] = !m.expanded[lastIdx]
				m.rebuildViewport()
			}
			return m, nil
		}
		switch msg.Type {
		case tea.KeyEnter:
			query := strings.TrimSpace(m.input.Value())
			if query == "" {
				return m, nil
			}
			m.input.SetValue("")
			m.loading = true
			cmds = append(cmds, m.executeQuery(query), m.spinner.Tick)
			return m, tea.Batch(cmds...)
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
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		result, err := engine.Ask(ctx, query, ws)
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
	m.viewport.SetContent(b.String())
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

	// Body (markdown cleaned)
	var body string
	if r.Error != "" {
		body = chatErrorStyle.Width(innerW).Render("Error: " + r.Error)
	} else {
		cleaned := stripMarkdown(r.Answer)
		body = answerStyle.Width(innerW).Render(cleaned)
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
