package diff

import (
	"image/color"

	"github.com/frinfo702/rexdiff/internal/diffview"
)

// Theme sets the colours of the output. The lightness of Background selects
// the dark or the light diff colours.
type Theme struct {
	// Background and Foreground are the colours of the terminal. They are nil
	// if the terminal does not report them. Then the diff tints no background.
	Background, Foreground color.Color
	// Green and Red are the ANSI colours 2 and 1 of the terminal. Inserted and
	// deleted lines get a tint toward them. If they are nil, the diff uses
	// fixed colours.
	Green, Red color.Color
	// Added and Deleted, if both are set, are the colours of a theme of
	// rexdiff. They win over Green and Red, and also colour the signs and the
	// line numbers. If only one is set, both are ignored.
	Added, Deleted color.Color
}

// dark reports whether the background is dark. An unknown background counts
// as dark.
func (t Theme) dark() bool {
	if t.Background == nil {
		return true
	}
	r, g, b, _ := t.Background.RGBA()
	hi, lo := max(r, g, b), min(r, g, b)
	// The HSL lightness, from 0 to 1.
	return float64(hi+lo)/2/0xffff < 0.5
}

// style returns the diff style of t. The syntax colours come from the
// terminal palette of 16 colours.
func (t Theme) style() diffview.Style {
	green, red := t.Green, t.Red
	themed := t.Added != nil && t.Deleted != nil
	if themed {
		green, red = t.Added, t.Deleted
	}
	return diffview.TerminalStyle(t.Background, t.Foreground, green, red, themed, t.dark())
}
