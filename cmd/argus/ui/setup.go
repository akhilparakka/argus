package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	argus "github.com/akhilparakka/argus"
)

const banner = `
   █████╗ ██████╗  ██████╗ ██╗   ██╗███████╗
  ██╔══██╗██╔══██╗██╔════╝ ██║   ██║██╔════╝
  ███████║██████╔╝██║  ███╗██║   ██║███████╗
  ██╔══██║██╔══██╗██║   ██║██║   ██║╚════██║
  ██║  ██║██║  ██║╚██████╔╝╚██████╔╝███████║
  ╚═╝  ╚═╝╚═╝  ╚═╝ ╚═════╝  ╚═════╝ ╚══════╝
`

var (
	colorAccent    = lipgloss.Color("#A78BFA")
	colorMuted     = lipgloss.Color("#6B7280")
	colorText      = lipgloss.Color("#E5E7EB")
	colorCursor    = lipgloss.Color("#22D3EE")
	colorError     = lipgloss.Color("#F87171")
	colorOk        = lipgloss.Color("#34D399")

	bannerStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#A78BFA")).
			MarginBottom(1)

	fieldLabelStyle = lipgloss.NewStyle().
			Foreground(colorAccent).
			Bold(true).
			MarginBottom(1)

	inputStyle = lipgloss.NewStyle().
			Foreground(colorText).
			BorderStyle(lipgloss.NormalBorder()).
			BorderForeground(lipgloss.Color("#4B5563")).
			Padding(0, 1)

	hintStyle = lipgloss.NewStyle().
			Foreground(colorMuted).
			MarginTop(1)

	errorStyle = lipgloss.NewStyle().
			Foreground(colorError).
			MarginTop(1)

	okStyle = lipgloss.NewStyle().
			Foreground(colorOk).
			MarginTop(1)

	spinnerStyle = lipgloss.NewStyle().
			Foreground(colorCursor)

	footerStyle = lipgloss.NewStyle().
			Foreground(colorMuted).
			MarginTop(2)
)

// SetupResult holds the config values collected from the interactive setup form.
type SetupResult struct {
	FalkorDBAddr string
	GraphName    string
	TEIURL       string
	EmbeddingDim int
	WorkspaceID  string
	CodebasePath string
	RerankURL    string
	RerankToken  string
}

// field represents a single configuration question.
type field struct {
	Label       string
	Hint        string
	Placeholder string
	Validate    func(string) error
	Required    bool
	AsyncCheck  func(string) tea.Cmd // returns a tea.Cmd that sends a validationMsg
	Set         func(*SetupResult, string)
}

// validateMsg is sent back after an async connection check.
type validateMsg struct {
	idx   int
	field string
	err   error
}

// dimFetchMsg is sent back after fetching TEI dimension.
type dimFetchMsg struct {
	dim int
	err error
}

var setupFields = []field{
	{
		Label:       "Enter your Codebase Path.",
		Hint:        "Absolute path to the project you want to index.",
		Placeholder: "/path/to/your/project",
		Required:    true,
		Validate: func(s string) error {
			if s == "" {
				return fmt.Errorf("codebase path is required")
			}
			info, err := os.Stat(s)
			if err != nil {
				return fmt.Errorf("path does not exist: %s", s)
			}
			if !info.IsDir() {
				return fmt.Errorf("not a directory: %s", s)
			}
			return nil
		},
		Set: func(r *SetupResult, s string) { r.CodebasePath = s },
	},
	{
		Label:       "Enter your FalkorDB Address.",
		Hint:        "host:port for the FalkorDB graph database.",
		Placeholder: "localhost:6379",
		Required:    true,
		Validate: func(s string) error {
			if s == "" {
				return fmt.Errorf("FalkorDB address is required")
			}
			return nil
		},
		AsyncCheck: func(addr string) tea.Cmd {
			return func() tea.Msg {
				if err := argus.PingFalkorDB(addr); err != nil {
					return validateMsg{idx: 1, field: "FalkorDB", err: err}
				}
				return validateMsg{idx: 1, field: "FalkorDB", err: nil}
			}
		},
		Set: func(r *SetupResult, s string) { r.FalkorDBAddr = s },
	},
	{
		Label:       "Enter your Graph Name.",
		Hint:        "Name of the graph inside FalkorDB.",
		Placeholder: "argus",
		Required:    true,
		Validate: func(s string) error {
			if s == "" {
				return fmt.Errorf("graph name is required")
			}
			return nil
		},
		Set: func(r *SetupResult, s string) { r.GraphName = s },
	},
	{
		Label:       "Enter your TEI URL.",
		Hint:        "Text Embeddings Inference endpoint (required for semantic search).",
		Placeholder: "http://localhost:8081",
		Required:    true,
		Validate: func(s string) error {
			if s == "" {
				return fmt.Errorf("TEI URL is required")
			}
			return nil
		},
		AsyncCheck: func(url string) tea.Cmd {
			return func() tea.Msg {
				if err := argus.PingTEI(url); err != nil {
					return validateMsg{idx: 3, field: "TEI", err: err}
				}
				return validateMsg{idx: 3, field: "TEI", err: nil}
			}
		},
		Set: func(r *SetupResult, s string) { r.TEIURL = s },
	},
	{
		Label:       "Enter your Embedding Dimension.",
		Hint:        "Auto-fetched from TEI. Adjust if needed.",
		Placeholder: "768",
		Required:    true,
		Validate: func(s string) error {
			if s == "" {
				return fmt.Errorf("embedding dimension is required")
			}
			if _, err := strconv.Atoi(s); err != nil {
				return fmt.Errorf("must be a number")
			}
			return nil
		},
		Set: func(r *SetupResult, s string) {
			if d, err := strconv.Atoi(s); err == nil {
				r.EmbeddingDim = d
			}
		},
	},
	{
		Label:       "Enter your Workspace ID.",
		Hint:        "Identifier for this workspace (optional, defaults to \"default\").",
		Placeholder: "default",
		Required:    false,
		Set:         func(r *SetupResult, s string) { r.WorkspaceID = s },
	},
	{
		Label:       "Enter your Rerank URL.",
		Hint:        "Cross-encoder reranking endpoint (optional).",
		Placeholder: "http://localhost:8082",
		Required:    false,
		Set:         func(r *SetupResult, s string) { r.RerankURL = s },
	},
	{
		Label:       "Enter your Rerank Token.",
		Hint:        "Bearer token for rerank service (optional).",
		Placeholder: "",
		Required:    false,
		Set:         func(r *SetupResult, s string) { r.RerankToken = s },
	},
}

// ── Bubble Tea Model ───────────────────────────────────────────────────

type setupModel struct {
	result     *SetupResult
	fields     []field
	idx        int            // current field index
	input      textinput.Model
	spinner    spinner.Model
	width      int
	height     int
	lastError  string
	statusMsg  string // ok / connecting / error
	quitting   bool
	done       bool
	checking   bool // true while async check is running
}

func initialSetupModel() setupModel {
	result := &SetupResult{
		FalkorDBAddr: "localhost:6379",
		GraphName:    "argus",
		EmbeddingDim: 768,
		WorkspaceID:  "default",
	}

	if cwd, err := os.Getwd(); err == nil {
		result.CodebasePath = cwd
	}

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	sp.Style = spinnerStyle

	m := setupModel{
		result:  result,
		fields:  setupFields,
		idx:     0,
		spinner: sp,
	}
	m.input = m.newInputForField(0)
	return m
}

func (m setupModel) newInputForField(i int) textinput.Model {
	ti := textinput.New()
	ti.Focus()
	ti.CharLimit = 256
	ti.Width = 50
	ti.Placeholder = m.fields[i].Placeholder
	ti.Prompt = "> "
	ti.PromptStyle = lipgloss.NewStyle().Foreground(colorCursor)
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(colorCursor)
	ti.TextStyle = lipgloss.NewStyle().Foreground(colorText)
	ti.PlaceholderStyle = lipgloss.NewStyle().Foreground(colorMuted)

	switch i {
	case 0:
		if m.result.CodebasePath != "" {
			ti.SetValue(m.result.CodebasePath)
		}
	case 1:
		if m.result.FalkorDBAddr != "" {
			ti.SetValue(m.result.FalkorDBAddr)
		}
	case 2:
		if m.result.GraphName != "" {
			ti.SetValue(m.result.GraphName)
		}
	case 3:
		if m.result.TEIURL != "" {
			ti.SetValue(m.result.TEIURL)
		}
	case 4:
		if m.result.EmbeddingDim != 0 {
			ti.SetValue(strconv.Itoa(m.result.EmbeddingDim))
		}
	case 5:
		if m.result.WorkspaceID != "" {
			ti.SetValue(m.result.WorkspaceID)
		}
	}
	return ti
}

func (m setupModel) Init() tea.Cmd {
	return textinput.Blink
}

func (m setupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		if m.checking {
			return m, nil // block input while async check runs
		}

		switch msg.Type {
		case tea.KeyEnter:
			val := strings.TrimSpace(m.input.Value())
			if val == "" {
				if m.fields[m.idx].Required {
					m.lastError = "This field is required."
					m.statusMsg = ""
					return m, nil
				}
				val = m.fields[m.idx].Placeholder
			}
			if m.fields[m.idx].Validate != nil {
				if err := m.fields[m.idx].Validate(val); err != nil {
					m.lastError = err.Error()
					m.statusMsg = ""
					return m, nil
				}
			}
			m.fields[m.idx].Set(m.result, val)
			m.lastError = ""

			// Async validation: start check, stay on field, show spinner
			if m.fields[m.idx].AsyncCheck != nil {
				m.checking = true
				m.statusMsg = "Checking connection…"
				return m, tea.Batch(m.spinner.Tick, m.fields[m.idx].AsyncCheck(val))
			}

			// Sync advance
			m, cmd = advanceField(m)
			return m, cmd

		case tea.KeyCtrlC, tea.KeyEsc:
			m.quitting = true
			return m, tea.Quit
		}

	case validateMsg:
		m.checking = false
		if msg.err != nil {
			m.lastError = fmt.Sprintf("%s: %v", msg.field, msg.err)
			m.statusMsg = ""
			return m, nil // stay on same field, let user fix or retry
		}
		m.statusMsg = fmt.Sprintf("%s connected.", msg.field)
		m.lastError = ""

		// After TEI validates, kick off dimension fetch in background
		var cmds []tea.Cmd
		if msg.idx == 3 {
			cmds = append(cmds, func() tea.Msg {
				dim, err := argus.FetchTEIDimension(m.result.TEIURL)
				return dimFetchMsg{dim: dim, err: err}
			})
		}
		m, cmd = advanceField(m)
		cmds = append(cmds, cmd)
		return m, tea.Batch(cmds...)

	case dimFetchMsg:
		if msg.err == nil && msg.dim > 0 {
			m.result.EmbeddingDim = msg.dim
			// Pre-fill the dimension field if we're on it now
			if m.idx == 4 {
				m.input.SetValue(strconv.Itoa(msg.dim))
			}
		}
		return m, nil

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	}

	if m.checking {
		m.spinner, cmd = m.spinner.Update(msg)
	} else {
		m.input, cmd = m.input.Update(msg)
	}
	return m, cmd
}

func advanceField(m setupModel) (setupModel, tea.Cmd) {
	m.idx++
	if m.idx >= len(m.fields) {
		m.done = true
		return m, tea.Quit
	}
	m.input = m.newInputForField(m.idx)
	m.lastError = ""
	m.statusMsg = ""
	m.checking = false
	return m, textinput.Blink
}

func (m setupModel) View() string {
	if m.quitting {
		return ""
	}
	if m.done {
		return ""
	}

	f := m.fields[m.idx]

	// Hint / error / status area (between input and footer)
	var mid string
	switch {
	case m.checking:
		mid = spinnerStyle.Render(m.spinner.View()) + " " + hintStyle.Render(m.statusMsg)
	case m.lastError != "":
		mid = errorStyle.Render("✗ " + m.lastError)
	case m.statusMsg != "":
		mid = okStyle.Render("✓ " + m.statusMsg)
	default:
		mid = hintStyle.Render(f.Hint)
	}

	// ── Build the top content ──────────────────────────────────────
	top := lipgloss.JoinVertical(
		lipgloss.Left,
		bannerStyle.Render(banner),
		"",
		fieldLabelStyle.Render(f.Label),
		"",
		m.input.View(),
		"",
		mid,
	)

	// ── Build the bottom footer ──────────────────────────────────────
	configHint := fmt.Sprintf("This will be written in your global configuration:\n%s", configPath())
	bottom := lipgloss.JoinVertical(
		lipgloss.Left,
		footerStyle.Render(configHint),
		"",
		footerStyle.Render("enter submit · esc exit"),
	)

	// ── Push footer to bottom with spacer ────────────────────────────
	availableHeight := m.height
	if availableHeight < 1 {
		availableHeight = 24
	}

	spacerHeight := availableHeight - lipgloss.Height(top) - lipgloss.Height(bottom)
	if spacerHeight < 0 {
		spacerHeight = 0
	}
	spacer := strings.Repeat("\n", spacerHeight)

	return lipgloss.JoinVertical(
		lipgloss.Left,
		top,
		spacer,
		bottom,
	)
}

// configPath returns the path where config will be saved.
func configPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".argus", "config.json")
	}
	return filepath.Join(home, ".argus", "config.json")
}

// RunSetup runs the interactive setup wizard and returns collected config values.
func RunSetup() (*SetupResult, error) {
	p := tea.NewProgram(initialSetupModel(), tea.WithAltScreen())
	m, err := p.Run()
	if err != nil {
		return nil, err
	}

	sm, ok := m.(setupModel)
	if !ok {
		return nil, fmt.Errorf("unexpected model type")
	}

	if sm.quitting {
		return nil, fmt.Errorf("setup cancelled")
	}

	if !sm.done {
		return nil, fmt.Errorf("setup incomplete")
	}

	return sm.result, nil
}
