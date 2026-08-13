package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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
	colorAccent = lipgloss.Color("#A78BFA")
	colorMuted  = lipgloss.Color("#6B7280")
	colorText   = lipgloss.Color("#E5E7EB")
	colorCursor = lipgloss.Color("#22D3EE")
	colorError  = lipgloss.Color("#F87171")
	colorOk     = lipgloss.Color("#34D399")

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
	CodebasePath string
	LLMBaseURL   string
	LLMModel     string
	LLMAPIKey    string
}

// field represents a single configuration question.
type field struct {
	Label       string
	Hint        string
	Placeholder string
	Validate    func(string) error
	Required    bool
	Set         func(*SetupResult, string)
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
		Label:       "Enter your LLM Base URL.",
		Hint:        "Base URL only (e.g. https://ollama.com/api/chat). Leave empty to disable chat.",
		Placeholder: "http://localhost:11434",
		Required:    false,
		Validate: func(s string) error {
			if s != "" && !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
				return fmt.Errorf("must start with http:// or https://")
			}
			return nil
		},
		Set: func(r *SetupResult, s string) { r.LLMBaseURL = s },
	},
	{
		Label:       "Enter your LLM Model.",
		Hint:        "Model name for chat (optional, e.g. qwen2.5-coder:14b).",
		Placeholder: "qwen2.5-coder:14b",
		Required:    false,
		Set:         func(r *SetupResult, s string) { r.LLMModel = s },
	},
	{
		Label:       "Enter your LLM API Key.",
		Hint:        "Bearer token for the LLM endpoint (optional).",
		Placeholder: "",
		Required:    false,
		Set:         func(r *SetupResult, s string) { r.LLMAPIKey = s },
	},
}

// ── Bubble Tea Model ───────────────────────────────────────────────────

type setupModel struct {
	result    *SetupResult
	fields    []field
	idx       int // current field index
	input     textinput.Model
	spinner   spinner.Model
	width     int
	height    int
	lastError string
	statusMsg string // ok / error
	quitting  bool
	done      bool
}

func initialSetupModel() setupModel {
	result := &SetupResult{
		LLMBaseURL: "https://ollama.com/api/chat",
		LLMModel:   "gemma4:31b-cloud",
	}

	if cwd, err := os.Getwd(); err == nil {
		result.CodebasePath = cwd
	}

	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))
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
	ti.SetWidth(50)
	ti.Placeholder = m.fields[i].Placeholder
	ti.Prompt = "> "
	styles := textinput.DefaultDarkStyles()
	styles.Focused.Prompt = lipgloss.NewStyle().Foreground(colorCursor)
	styles.Focused.Text = lipgloss.NewStyle().Foreground(colorText)
	styles.Focused.Placeholder = lipgloss.NewStyle().Foreground(colorMuted)
	styles.Cursor.Color = colorCursor
	styles.Blurred = styles.Focused
	ti.SetStyles(styles)

	switch i {
	case 0:
		if m.result.CodebasePath != "" {
			ti.SetValue(m.result.CodebasePath)
		}
	case 1:
		if m.result.LLMBaseURL != "" {
			ti.SetValue(m.result.LLMBaseURL)
		}
	case 2:
		if m.result.LLMModel != "" {
			ti.SetValue(m.result.LLMModel)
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
	case tea.KeyPressMsg:
		switch msg.Key().Code {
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

			m.idx++
			if m.idx >= len(m.fields) {
				m.done = true
				return m, tea.Quit
			}
			m.input = m.newInputForField(m.idx)
			m.lastError = ""
			m.statusMsg = ""
			return m, textinput.Blink

		case tea.KeyEsc:
			m.quitting = true
			return m, tea.Quit
		}
		// Also handle ctrl+c via string match
		if msg.String() == "ctrl+c" {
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

func (m setupModel) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	if m.done {
		return tea.NewView("")
	}

	f := m.fields[m.idx]

	// Hint / error area
	var mid string
	switch {
	case m.lastError != "":
		mid = errorStyle.Render("✗ " + m.lastError)
	default:
		mid = hintStyle.Render(f.Hint)
	}

	// ── Build the top content ──────────────────────────────────────
	top := lipgloss.JoinVertical(
		lipgloss.Left,
		bannerStyle.Render(banner),
		"",
		fieldLabelStyle.Render(fmt.Sprintf("%s (%d/%d)", f.Label, m.idx+1, len(m.fields))),
		"",
		m.input.View(),
		"",
		mid,
	)

	// ── Build the bottom footer ──────────────────────────────────────
	configHint := fmt.Sprintf("Config will be saved to %s", configPath())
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

	v := tea.NewView(lipgloss.JoinVertical(
		lipgloss.Left,
		top,
		spacer,
		bottom,
	))
	v.AltScreen = true
	return v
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
	p := tea.NewProgram(initialSetupModel())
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
