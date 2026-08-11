package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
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
	// Colors (dark theme)
	colorAccent    = lipgloss.Color("#A78BFA") // soft purple
	colorMuted     = lipgloss.Color("#6B7280") // gray
	colorText      = lipgloss.Color("#E5E7EB") // light gray
	colorCursor    = lipgloss.Color("#22D3EE") // cyan
	colorError     = lipgloss.Color("#F87171") // red
	colorHighlight = lipgloss.Color("#C4B5FD") // light purple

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
	Label      string
	Hint       string
	Placeholder string
	Validate   func(string) error
	Required   bool
	Set        func(*SetupResult, string)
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
		Set: func(r *SetupResult, s string) { r.TEIURL = s },
	},
	{
		Label:       "Enter your Embedding Dimension.",
		Hint:        "Vector dimension from your TEI model (e.g. 768 for bge-base).",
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
	width      int
	height     int
	showHint   bool
	lastError  string
	quitting   bool
	done       bool
}

func initialSetupModel() setupModel {
	result := &SetupResult{
		FalkorDBAddr: "localhost:6379",
		GraphName:    "argus",
		EmbeddingDim: 768,
		WorkspaceID:  "default",
	}

	// Try to set current directory as default codebase path
	if cwd, err := os.Getwd(); err == nil {
		result.CodebasePath = cwd
	}

	m := setupModel{
		result: result,
		fields: setupFields,
		idx:    0,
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

	// Pre-fill known defaults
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
		switch msg.Type {
		case tea.KeyEnter:
			val := strings.TrimSpace(m.input.Value())
			// If empty and not required, use placeholder or skip
			if val == "" {
				if m.fields[m.idx].Required {
					m.lastError = "This field is required."
					return m, nil
				}
				// Use placeholder as default for optional fields
				val = m.fields[m.idx].Placeholder
			}
			// Validate
			if m.fields[m.idx].Validate != nil {
				if err := m.fields[m.idx].Validate(val); err != nil {
					m.lastError = err.Error()
					return m, nil
				}
			}
			// Store value
			m.fields[m.idx].Set(m.result, val)
			m.lastError = ""
			m.idx++
			if m.idx >= len(m.fields) {
				m.done = true
				return m, tea.Quit
			}
			m.input = m.newInputForField(m.idx)
			return m, textinput.Blink

		case tea.KeyCtrlC, tea.KeyEsc:
			m.quitting = true
			return m, tea.Quit
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	}

	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m setupModel) View() string {
	if m.quitting {
		return ""
	}
	if m.done {
		return ""
	}

	// Vertical centering
	availableHeight := m.height
	if availableHeight < 1 {
		availableHeight = 24
	}

	// Build the view
	var b strings.Builder

	// Banner
	b.WriteString(bannerStyle.Render(banner))
	b.WriteString("\n")

	// Field label
	f := m.fields[m.idx]
	b.WriteString(fieldLabelStyle.Render(f.Label))
	b.WriteString("\n\n")

	// Input field
	b.WriteString(m.input.View())
	b.WriteString("\n")

	// Hint or error
	if m.lastError != "" {
		b.WriteString(errorStyle.Render("✗ " + m.lastError))
	} else {
		b.WriteString(hintStyle.Render(f.Hint))
	}

	// Footer: config path hint
	configHint := fmt.Sprintf("\nThis will be written in your global configuration:\n%s", configPath())
	b.WriteString(footerStyle.Render(configHint))

	// Footer: key hints
	b.WriteString("\n")
	b.WriteString(footerStyle.Render("enter submit · esc exit"))

	content := b.String()

	// Center vertically if we have height
	lines := strings.Split(content, "\n")
	contentHeight := len(lines)
	if contentHeight < availableHeight {
		padding := (availableHeight - contentHeight) / 3
		if padding > 0 {
			content = strings.Repeat("\n", padding) + content
		}
	}

	return content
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
