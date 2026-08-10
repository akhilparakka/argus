package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	argus "github.com/akhilparakka/argus"
)

// ComponentsModel is the right-side pane showing detected components.
type ComponentsModel struct {
	components []argus.ComponentNode
	cursor     int
	width      int
	height     int
	scrollTop  int // first visible row
}

// NewComponentsModel creates a new components pane.
func NewComponentsModel() ComponentsModel {
	return ComponentsModel{}
}

// SetComponents replaces the component list.
func (m *ComponentsModel) SetComponents(c []argus.ComponentNode) {
	m.components = c
	m.cursor = 0
	m.scrollTop = 0
}

// SetSize sets the pane dimensions.
func (m *ComponentsModel) SetSize(w, h int) {
	m.width = w
	m.height = h
}

// Update handles key messages for scrolling.
func (m ComponentsModel) Update(msg tea.Msg) (ComponentsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
				if m.cursor < m.scrollTop {
					m.scrollTop = m.cursor
				}
			}
		case "down", "j":
			if m.cursor < len(m.components)-1 {
				m.cursor++
				visible := m.visibleRows()
				if m.cursor >= m.scrollTop+visible {
					m.scrollTop = m.cursor - visible + 1
				}
			}
		}
	}
	return m, nil
}

func (m ComponentsModel) visibleRows() int {
	// Each component takes 3 lines (name+role, deps, blank)
	rows := m.height / 3
	if rows < 1 {
		rows = 1
	}
	return rows
}

// View renders the components pane.
func (m ComponentsModel) View() string {
	if len(m.components) == 0 {
		return lipgloss.NewStyle().
			Width(m.width).
			Height(m.height).
			Padding(1, 2).
			Render("No components detected.")
	}

	headerStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	selectedStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("11"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("8"))

	var lines []string
	lines = append(lines, headerStyle.Render(fmt.Sprintf(" Components (%d)", len(m.components))))
	lines = append(lines, "")

	for i, c := range m.components {
		prefix := "  "
		nameStyle := lipgloss.NewStyle()
		if i == m.cursor {
			prefix = "> "
			nameStyle = selectedStyle
		}

		name := c.Name
		if c.Role != "" {
			name += dimStyle.Render(fmt.Sprintf(" [%s]", c.Role))
		}
		lines = append(lines, nameStyle.Render(prefix+name))

		details := fmt.Sprintf("    %d symbols", c.FileCount)
		if len(c.Downstream) > 0 {
			details += fmt.Sprintf("  -> %s", strings.Join(c.Downstream, ", "))
		}
		lines = append(lines, dimStyle.Render(details))
		lines = append(lines, "")
	}

	content := strings.Join(lines, "\n")

	return lipgloss.NewStyle().
		Width(m.width).
		Height(m.height).
		Render(content)
}
