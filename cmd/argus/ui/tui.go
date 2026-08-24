package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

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
	showQuitDialog bool
}

// TUIConfig holds the values the TUI needs from the CLI config.
type TUIConfig struct {
	CodebasePath string
	LLMBaseURL   string
	LLMModel     string
	LLMAPIKey    string
	RerankURL    string
	RerankToken  string
}

// NewTUIModel creates the main TUI model.
func NewTUIModel(cfg TUIConfig, client *argus.FalkorClient, embedder argus.Embedder) TUIModel {
	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))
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
		focusChat:  true,
		spinner:    sp,
		chat:       NewChatModel(chatEngine),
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
			Path: cfg.CodebasePath,
		})
		return indexDoneMsg{result: result, err: err}
	}
}

func (m TUIModel) loadComponents() tea.Cmd {
	client := m.client
	codebasePath := m.config.CodebasePath
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		comps, err := client.GetComponentTree(ctx, codebasePath)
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

	case tea.KeyPressMsg:
		// Quit dialog handling
		if m.showQuitDialog {
			switch msg.String() {
			case "y", "enter":
				return m, tea.Quit
			case "n", "esc", "ctrl+c":
				m.showQuitDialog = false
				return m, nil
			}
			// Ignore all other keys while dialog is open
			return m, nil
		}

		switch msg.String() {
		case "ctrl+c":
			m.showQuitDialog = true
			return m, nil
		case "tab":
			if m.state == stateMain {
				if m.showComponents {
					m.showComponents = false
					m.focusChat = true
				} else {
					m.showComponents = true
					m.focusChat = false
				}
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
			// Embedding failures degrade to partial results — never hide them.
			if n := len(msg.result.Errors); n > 0 {
				m.statusMsg += fmt.Sprintf(" | ⚠ %d errors", n)
			}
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

	case componentSelectedMsg:
		m.chat.SetScope(&msg.component)
		m.showComponents = false
		m.focusChat = true
		m.layout()
		return m, nil

	case spinner.TickMsg:
		if m.state == stateIndexing {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			cmds = append(cmds, cmd)
		}
	}

	// Forward to sub-models ONLY when dialog is not shown
	if m.state == stateMain && !m.showQuitDialog {
		var cmd tea.Cmd

		isKey := false
		isMouse := false
		switch msg.(type) {
		case tea.KeyPressMsg:
			isKey = true
		case tea.MouseClickMsg, tea.MouseReleaseMsg, tea.MouseWheelMsg, tea.MouseMotionMsg:
			isMouse = true
		}

		if m.showComponents {
			// Components visible: route keys by focus, route mouse to both
			if isMouse {
				// Forward mouse to both — each viewport handles its own hit-testing
				m.components, cmd = m.components.Update(msg)
				cmds = append(cmds, cmd)
				m.chat, cmd = m.chat.Update(msg)
				cmds = append(cmds, cmd)
			} else if isKey && !m.focusChat {
				// Components panel is focused — all keys go to components
				if msg.(tea.KeyPressMsg).String() == "esc" {
					m.focusChat = true
					return m, nil
				}
				m.components, cmd = m.components.Update(msg)
				cmds = append(cmds, cmd)
			} else {
				// Chat focused or non-key message → forward to chat
				m.chat, cmd = m.chat.Update(msg)
				cmds = append(cmds, cmd)
			}
		} else {
			// Components hidden: all to chat
			m.chat, cmd = m.chat.Update(msg)
			cmds = append(cmds, cmd)
		}
	}

	return m, tea.Batch(cmds...)
}

func (m *TUIModel) layout() {
	statusHeight := 2

	if m.showComponents {
		// Each panel is wrapped in a RoundedBorder: +2 width, +2 height
		borderW := 2
		borderH := 2
		contentHeight := m.height - statusHeight - borderH
		if contentHeight < 1 {
			contentHeight = 1
		}

		compWidth := m.width * 30 / 100
		if compWidth < 25 {
			compWidth = 25
		}
		chatWidth := m.width - compWidth - 2*borderW // both panels have borders
		if chatWidth < 10 {
			chatWidth = 10
		}

		m.chat.SetSize(chatWidth, contentHeight)
		m.components.SetSize(compWidth, contentHeight)
	} else {
		// Components hidden: chat gets full width minus border space
		borderW := 2
		borderH := 2
		contentHeight := m.height - statusHeight - borderH
		if contentHeight < 1 {
			contentHeight = 1
		}
		chatWidth := m.width - 2*borderW
		if chatWidth < 10 {
			chatWidth = 10
		}
		m.chat.SetSize(chatWidth, contentHeight)
	}
}

// View renders the full TUI.
func (m TUIModel) View() tea.View {
	var v tea.View
	switch m.state {
	case stateIndexing:
		v = tea.NewView(m.indexingView())
	case stateMain:
		v = tea.NewView(m.mainView())
	default:
		v = tea.NewView("")
	}
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion

	// Overlay quit dialog when active
	if m.showQuitDialog {
		dialogContent := m.quitDialogView()
		overlay := tea.NewView(dialogContent)
		overlay.AltScreen = true
		overlay.MouseMode = tea.MouseModeCellMotion
		// Replace the base view with the dialog
		return overlay
	}

	return v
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
	var content string

	// Single consistent border color for ALL panels — no "active/inactive" distinction
	panelBorder := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(cBorder)

	if m.showComponents {
		chatView := panelBorder.Render(m.chat.View())
		compView := panelBorder.Render(m.components.View())
		content = lipgloss.JoinHorizontal(lipgloss.Top, chatView, compView)
	} else {
		content = panelBorder.Render(m.chat.View())
	}

	statusStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("8")).
		Width(m.width)

	helpText := "Tab: comps | Ctrl+Y: copy | Ctrl+C: quit"
	if m.showComponents {
		helpText = "Esc: chat | Tab: hide | Ctrl+Y: copy | Ctrl+C: quit"
	}
	if m.chat.scopeComp != nil {
		helpText = "Tab: comps | Esc: global | Ctrl+Y: copy | Ctrl+C: quit"
	}

	// Status left, help right
	statusLeft := m.statusMsg
	padding := m.width - lipgloss.Width(statusLeft) - lipgloss.Width(helpText) - 2
	if padding < 1 {
		padding = 1
	}
	status := statusStyle.Render(
		statusLeft + strings.Repeat(" ", padding) + helpText,
	)

	return lipgloss.JoinVertical(lipgloss.Left, content, status)
}

// quitDialogView renders a centered confirmation dialog over the TUI.
func (m TUIModel) quitDialogView() string {
	w := 40
	h := 5

	dialogStyle := lipgloss.NewStyle().
		Width(w).
		Height(h).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(cBorder).
		Padding(1, 2).
		Align(lipgloss.Center, lipgloss.Center)

	bgStyle := lipgloss.NewStyle().
		Width(m.width).
		Height(m.height).
		Align(lipgloss.Center, lipgloss.Center)

	title := lipgloss.NewStyle().Foreground(cAccent).Bold(true).Render("Quit?")
	body := lipgloss.NewStyle().Foreground(cText).Render("Are you sure you want to quit?")
	hint := lipgloss.NewStyle().Foreground(cDim).Render("Y = yes · N = no")

	dialog := dialogStyle.Render(lipgloss.JoinVertical(lipgloss.Center, title, body, hint))
	return bgStyle.Render(dialog)
}
