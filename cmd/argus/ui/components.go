package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	argus "github.com/akhilparakka/argus"
)

// componentSelectedMsg is sent when a component is selected (Enter or click).
type componentSelectedMsg struct {
	component argus.ComponentNode
}

// ComponentsModel is the right-side pane showing detected components.
type ComponentsModel struct {
	components []argus.ComponentNode
	cursor     int
	viewport   viewport.Model
	width      int
	height     int
	ready      bool
}

// NewComponentsModel creates a new components pane.
func NewComponentsModel() ComponentsModel {
	return ComponentsModel{}
}

// SetComponents replaces the component list.
func (m *ComponentsModel) SetComponents(c []argus.ComponentNode) {
	m.components = c
	m.cursor = 0
	m.rebuildContent()
}

// SetSize sets the pane dimensions.
func (m *ComponentsModel) SetSize(w, h int) {
	m.width = w
	m.height = h
	if !m.ready {
		m.viewport = viewport.New(viewport.WithWidth(w), viewport.WithHeight(h))
		m.ready = true
	} else {
		m.viewport.SetWidth(w)
		m.viewport.SetHeight(h)
	}
	m.rebuildContent()
}

// Update handles key messages for cursor movement and forwards mouse/scroll to the viewport.
func (m ComponentsModel) Update(msg tea.Msg) (ComponentsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		switch msg.String() {
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
				m.ensureCursorVisible()
				m.rebuildContent()
			}
		case "down", "j":
			if m.cursor < len(m.components)-1 {
				m.cursor++
				m.ensureCursorVisible()
				m.rebuildContent()
			}
		case "enter":
			if m.cursor >= 0 && m.cursor < len(m.components) {
				return m, func() tea.Msg {
					return componentSelectedMsg{component: m.components[m.cursor]}
				}
			}
		}
	case tea.MouseClickMsg:
		if msg.Button == tea.MouseLeft {
			// Determine which component was clicked based on Y position
			// Header is 2 lines, each component is 3 lines
			clickY := msg.Y - 1 + m.viewport.YOffset() // account for header
			if clickY >= 2 {
				compIndex := (clickY - 2) / 3
				if compIndex >= 0 && compIndex < len(m.components) {
					m.cursor = compIndex
					m.rebuildContent()
					return m, func() tea.Msg {
						return componentSelectedMsg{component: m.components[compIndex]}
					}
				}
			}
		}
	}

	// Forward mouse/scroll to the viewport so it handles wheel events
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	return m, cmd
}

// ensureCursorVisible adjusts viewport offset so the cursor row is visible.
func (m *ComponentsModel) ensureCursorVisible() {
	// Each component is 3 lines; header is 2 lines (title + blank).
	cursorTop := 2 + m.cursor*3
	cursorBottom := cursorTop + 2 // the 3 lines for this component

	if cursorTop < m.viewport.YOffset() {
		m.viewport.SetYOffset(cursorTop)
	} else if cursorBottom > m.viewport.YOffset()+m.height {
		m.viewport.SetYOffset(cursorBottom - m.height)
	}
}

// rebuildContent renders all components into the viewport.
func (m *ComponentsModel) rebuildContent() {
	if !m.ready {
		return
	}

	if len(m.components) == 0 {
		m.viewport.SetContent(lipgloss.NewStyle().
			Padding(1, 2).
			Render("No components detected."))
		return
	}

	headerStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	selectedStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("11"))
	dimStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("8"))

	var lines []string

	header := fmt.Sprintf(" Components (%d total)", len(m.components))
	lines = append(lines, headerStyle.Render(header))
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

	m.viewport.SetContent(strings.Join(lines, "\n"))
}

// View renders the components pane.
func (m ComponentsModel) View() string {
	if !m.ready {
		return ""
	}
	return m.viewport.View()
}
