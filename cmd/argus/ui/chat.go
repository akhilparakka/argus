package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	argus "github.com/akhilparakka/argus"
)

// queryResult stores one query and its results.
type queryResult struct {
	query   string
	nodes   []argus.CodeNode
	content string
}

// queryResultMsg is sent when a query completes.
type queryResultMsg struct {
	result queryResult
	err    error
}

// ChatModel is the left pane: text input at bottom + scrollable results viewport.
type ChatModel struct {
	input    textinput.Model
	viewport viewport.Model
	history  []queryResult
	loading  bool
	spinner  spinner.Model
	builder  *argus.CodeContextBuilder
	workspace string
	width    int
	height   int
	ready    bool
	nullEmbed bool // true when using NullEmbedder
}

// NewChatModel creates a new chat pane.
func NewChatModel(builder *argus.CodeContextBuilder, workspace string, nullEmbed bool) ChatModel {
	ti := textinput.New()
	ti.Placeholder = "Ask about the codebase..."
	ti.Focus()
	ti.CharLimit = 500

	sp := spinner.New()
	sp.Spinner = spinner.Dot

	return ChatModel{
		input:     ti,
		spinner:   sp,
		builder:   builder,
		workspace: workspace,
		nullEmbed: nullEmbed,
	}
}

// SetSize sets the chat pane dimensions and initializes/resizes the viewport.
func (m *ChatModel) SetSize(w, h int) {
	m.width = w
	m.height = h

	inputHeight := 3 // input line + borders
	vpHeight := h - inputHeight
	if vpHeight < 1 {
		vpHeight = 1
	}

	if !m.ready {
		m.viewport = viewport.New(w, vpHeight)
		m.viewport.SetContent(m.welcomeText())
		m.ready = true
	} else {
		m.viewport.Width = w
		m.viewport.Height = vpHeight
	}

	m.input.Width = w - 4
}

func (m ChatModel) welcomeText() string {
	var b strings.Builder
	b.WriteString("Welcome to Argus Code Search\n")
	b.WriteString(strings.Repeat("-", 40) + "\n\n")
	b.WriteString("Type a question about your codebase and press Enter.\n\n")
	if m.nullEmbed {
		b.WriteString("NOTE: No TEI endpoint configured. Semantic search is disabled.\n")
		b.WriteString("Only BM25 full-text search is active.\n\n")
	}
	b.WriteString("Examples:\n")
	b.WriteString("  How does authentication work?\n")
	b.WriteString("  What does the Indexer do?\n")
	b.WriteString("  Show me the retrieval pipeline\n")
	return b.String()
}

// Init returns the initial command (spinner tick).
func (m ChatModel) Init() tea.Cmd {
	return m.spinner.Tick
}

// Update handles messages for the chat pane.
func (m ChatModel) Update(msg tea.Msg) (ChatModel, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case queryResultMsg:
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
			return m, nil // ignore input while loading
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

	// Forward to input and viewport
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
	builder := m.builder
	ws := m.workspace
	return func() tea.Msg {
		ctx := context.Background()
		result, err := builder.Build(ctx, argus.CodeContextBuilderParams{
			Query:       query,
			WorkspaceID: ws,
		})
		if err != nil {
			return queryResultMsg{err: err}
		}
		return queryResultMsg{
			result: queryResult{
				query:   query,
				nodes:   result.Nodes,
				content: result.Content,
			},
		}
	}
}

func (m *ChatModel) appendError(err error) {
	m.history = append(m.history, queryResult{
		query:   "(error)",
		content: fmt.Sprintf("Error: %v", err),
	})
}

func (m *ChatModel) rebuildViewport() {
	var b strings.Builder
	b.WriteString(m.welcomeText())

	queryStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("4"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("8"))

	for _, r := range m.history {
		b.WriteString("\n" + queryStyle.Render("> "+r.query) + "\n")
		if len(r.nodes) > 0 {
			b.WriteString(dimStyle.Render(fmt.Sprintf("  %d symbols found", len(r.nodes))) + "\n")
		}
		b.WriteString(r.content + "\n")
		b.WriteString(strings.Repeat("-", 40) + "\n")
	}

	m.viewport.SetContent(b.String())
}

// View renders the chat pane.
func (m ChatModel) View() string {
	if !m.ready {
		return "Initializing..."
	}

	vpView := m.viewport.View()

	var inputLine string
	if m.loading {
		inputLine = m.spinner.View() + " Searching..."
	} else {
		inputLine = m.input.View()
	}

	inputBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("8")).
		Width(m.width - 2).
		Render(inputLine)

	return lipgloss.JoinVertical(lipgloss.Left, vpView, inputBox)
}
