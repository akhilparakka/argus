package ui

import (
	"context"
	"fmt"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	argus "github.com/akhilparakka/argus"
)

type state int

const (
	stateIndexing state = iota
	stateMain
)

// indexDoneMsg is sent when indexing completes.
type indexDoneMsg struct {
	result *argus.IndexResult
	err    error
}

// componentsDoneMsg is sent when component loading completes.
type componentsDoneMsg struct {
	components []argus.ComponentNode
	err        error
}

// TUIModel is the top-level bubbletea model.
type TUIModel struct {
	state          state
	config         TUIConfig
	client         *argus.FalkorClient
	embedder       argus.Embedder
	spinner        spinner.Model
	chat           ChatModel
	components     ComponentsModel
	showComponents bool
	focusChat      bool // true = chat focused, false = components focused (when visible)
	width, height  int
	indexResult    *argus.IndexResult
	indexErr       error
	statusMsg      string
}

// TUIConfig holds the values the TUI needs from the CLI config.
type TUIConfig struct {
	CodebasePath string
	WorkspaceID  string
	LLMBaseURL   string
	LLMModel     string
	LLMAPIKey    string
	RerankURL    string
	RerankToken  string
}

// NewTUIModel creates the main TUI model.
func NewTUIModel(cfg TUIConfig, client *argus.FalkorClient, embedder argus.Embedder) TUIModel {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))

	builder := argus.NewCodeContextBuilder(client, embedder, cfg.RerankURL, cfg.RerankToken)

	var llmProvider argus.LLMProvider
	if cfg.LLMBaseURL != "" {
		llmProvider = argus.NewOllamaProvider(cfg.LLMBaseURL, cfg.LLMModel, cfg.LLMAPIKey)
	}
	chatEngine := NewChatEngine(builder, llmProvider)

	return TUIModel{
		state:      stateIndexing,
		config:     cfg,
		client:     client,
		embedder:   embedder,
		spinner:    sp,
		chat:       NewChatModel(chatEngine, cfg.WorkspaceID),
		components: NewComponentsModel(),
	}
}

// Init starts the spinner and kicks off indexing.
func (m TUIModel) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.startIndexing())
}

func (m TUIModel) startIndexing() tea.Cmd {
	client := m.client
	embedder := m.embedder
	cfg := m.config
	return func() tea.Msg {
		var opts []argus.IndexerOption
		if cfg.LLMBaseURL != "" {
			opts = append(opts, argus.WithProvider(
				argus.NewOllamaProvider(cfg.LLMBaseURL, cfg.LLMModel, cfg.LLMAPIKey),
			))
		}
		indexer, err := argus.NewIndexer(client, embedder, 8, opts...)
		if err != nil {
			return indexDoneMsg{result: nil, err: err}
		}
		result, err := indexer.Index(context.Background(), argus.IndexRequest{
			Path:        cfg.CodebasePath,
			WorkspaceID: cfg.WorkspaceID,
		})
		return indexDoneMsg{result: result, err: err}
	}
}

func (m TUIModel) loadComponents() tea.Cmd {
	client := m.client
	ws := m.config.WorkspaceID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		comps, err := client.GetComponentTree(ctx, ws)
		return componentsDoneMsg{components: comps, err: err}
	}
}

// Update handles all messages.
func (m TUIModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.layout()
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			if m.state == stateMain {
				// Only quit with q if not typing in input
				if msg.String() == "ctrl+c" {
					return m, tea.Quit
				}
				// Let 'q' through to chat input
			} else {
				return m, tea.Quit
			}
		case "tab":
			if m.state == stateMain {
				m.showComponents = !m.showComponents
				m.layout()
				return m, nil
			}
		}

	case indexDoneMsg:
		m.indexResult = msg.result
		m.indexErr = msg.err
		m.state = stateMain
		if msg.err != nil {
			m.statusMsg = fmt.Sprintf("Indexing failed: %v", msg.err)
		} else if msg.result != nil {
			m.statusMsg = fmt.Sprintf("Indexed %d files, %d symbols, %d edges",
				msg.result.FilesProcessed, msg.result.NodesCreated, msg.result.EdgesCreated)
		} else {
			m.statusMsg = "Indexing failed: no result"
		}
		m.layout()
		return m, tea.Batch(m.chat.Init(), m.loadComponents())

	case componentsDoneMsg:
		if msg.err != nil {
			m.statusMsg += fmt.Sprintf(" | Components: %v", msg.err)
		} else {
			m.components.SetComponents(msg.components)
		}
		return m, nil

	case spinner.TickMsg:
		if m.state == stateIndexing {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			cmds = append(cmds, cmd)
		}
	}

	// Forward to sub-models in main state
	if m.state == stateMain {
		var cmd tea.Cmd
		m.chat, cmd = m.chat.Update(msg)
		cmds = append(cmds, cmd)

		if m.showComponents {
			m.components, cmd = m.components.Update(msg)
			cmds = append(cmds, cmd)
		}
	}

	return m, tea.Batch(cmds...)
}

func (m *TUIModel) layout() {
	statusHeight := 2
	contentHeight := m.height - statusHeight
	if contentHeight < 1 {
		contentHeight = 1
	}

	if m.showComponents {
		compWidth := m.width * 30 / 100
		if compWidth < 25 {
			compWidth = 25
		}
		chatWidth := m.width - compWidth - 1 // 1 for border
		m.chat.SetSize(chatWidth, contentHeight)
		m.components.SetSize(compWidth, contentHeight)
	} else {
		m.chat.SetSize(m.width, contentHeight)
	}
}

// View renders the full TUI.
func (m TUIModel) View() string {
	switch m.state {
	case stateIndexing:
		return m.indexingView()
	case stateMain:
		return m.mainView()
	}
	return ""
}

func (m TUIModel) indexingView() string {
	style := lipgloss.NewStyle().
		Width(m.width).
		Height(m.height).
		Align(lipgloss.Center, lipgloss.Center)

	content := fmt.Sprintf(
		"%s Indexing %s...\n\n    This may take a moment for large codebases.",
		m.spinner.View(),
		m.config.CodebasePath,
	)

	return style.Render(content)
}

func (m TUIModel) mainView() string {
	borderStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("8"))

	var content string
	if m.showComponents {
		chatView := borderStyle.Render(m.chat.View())
		compView := borderStyle.Render(m.components.View())
		content = lipgloss.JoinHorizontal(lipgloss.Top, chatView, compView)
	} else {
		content = m.chat.View()
	}

	statusStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("8")).
		Width(m.width)

	helpText := "↑↓ scroll | ctrl+e: expand sources | Tab: components | Ctrl+C: quit"
	if m.showComponents {
		helpText = "↑↓ scroll | ctrl+e: expand | Tab: hide components | j/k: scroll comps | Ctrl+C: quit"
	}

	status := statusStyle.Render(
		fmt.Sprintf(" %s    %s", m.statusMsg, helpText),
	)

	return lipgloss.JoinVertical(lipgloss.Left, content, status)
}
