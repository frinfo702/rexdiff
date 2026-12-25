package tui

import (
	"cmp"
	"image/color"

	"charm.land/lipgloss/v2"
)

// theme is a set of colours for the setting theme or diff_colors. A nil
// colour keeps the ANSI palette of the terminal.
type theme struct {
	added, deleted color.Color // the diff and the counts of the file list
	accent         color.Color // the cursor and the notes
	header         color.Color // the headers
}

// themes are the values of the settings theme and diff_colors. "terminal",
// the default, follows the palette of the terminal.
var themes = map[string]theme{
	"terminal": {},
	"blood": {
		added:   lipgloss.Color("#3fa34d"),
		deleted: lipgloss.Color("#b3001b"),
		accent:  lipgloss.Color("#e5383b"),
		header:  lipgloss.Color("#a4161a"),
	},
	"classic": {
		added:   lipgloss.Color("#2ea043"),
		deleted: lipgloss.Color("#f85149"),
		accent:  lipgloss.Color("#d29922"),
		header:  lipgloss.Color("#58a6ff"),
	},
	"ocean": {
		added:   lipgloss.Color("#4fd1c5"),
		deleted: lipgloss.Color("#f687b3"),
		accent:  lipgloss.Color("#90cdf4"),
		header:  lipgloss.Color("#3182ce"),
	},
	"forest": {
		added:   lipgloss.Color("#8fbf5a"),
		deleted: lipgloss.Color("#c8553d"),
		accent:  lipgloss.Color("#e0c068"),
		header:  lipgloss.Color("#588157"),
	},
	"colorblind": { // blue and orange, which most colour blind people tell apart
		added:   lipgloss.Color("#3b8eea"),
		deleted: lipgloss.Color("#f5a623"),
		accent:  lipgloss.Color("#f5a623"),
		header:  lipgloss.Color("#3b8eea"),
	},
}

// themeNames lists themes in the order of the error messages.
var themeNames = []string{"terminal", "blood", "classic", "ocean", "forest", "colorblind"}

// theme returns the colours that the settings choose: those of theme, with
// the diff colours of diff_colors if it is set.
func (c config) theme() theme {
	t := themes[c.Theme]
	if c.DiffColors != "" {
		d := themes[c.DiffColors]
		t.added, t.deleted = d.added, d.deleted
	}
	return t
}

// applyTheme sets the colours of the screen from the settings theme and
// diff_colors.
func applyTheme(c config) {
	t := c.theme()
	// or returns c, or the ANSI colour ansi if c is nil.
	or := func(c color.Color, ansi string) color.Color { return cmp.Or(c, lipgloss.Color(ansi)) }
	addStyle = addStyle.Foreground(or(t.added, "2"))
	delStyle = delStyle.Foreground(or(t.deleted, "1"))
	cursorStyle = cursorStyle.Foreground(or(t.accent, "3"))
	noteStyle = noteStyle.Foreground(or(t.accent, "3"))
	headerStyle = headerStyle.Foreground(or(t.header, "4"))
}

// diffColors returns the colours of inserted and deleted lines that the
// settings fix, or nil to follow the terminal.
func (c config) diffColors() (added, deleted color.Color) {
	t := c.theme()
	return t.added, t.deleted
}
