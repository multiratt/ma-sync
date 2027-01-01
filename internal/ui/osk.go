package ui

import (
	"strings"

	"ma-rocknix/internal/ui/gfx"
)

var oskRowsLower = [][]string{
	{"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"},
	{"q", "w", "e", "r", "t", "y", "u", "i", "o", "p"},
	{"a", "s", "d", "f", "g", "h", "j", "k", "l", "-"},
	{"z", "x", "c", "v", "b", "n", "m", ".", "/", ":"},
	{"SHIFT", "SPACE", "DEL", "CLEAR", "OK"},
}

type OSK struct {
	Title    string
	Value    string
	Mask     bool
	Shift    bool
	Row      int
	Col      int
	OnDone   func(string)
	OnCancel func()
}

func (o *OSK) Handle(act Action) {
	rows := oskRowsLower
	switch act {
	case ActionUp:
		o.Row = (o.Row + len(rows) - 1) % len(rows)
		if o.Col >= len(rows[o.Row]) {
			o.Col = len(rows[o.Row]) - 1
		}
	case ActionDown:
		o.Row = (o.Row + 1) % len(rows)
		if o.Col >= len(rows[o.Row]) {
			o.Col = len(rows[o.Row]) - 1
		}
	case ActionLeft:
		o.Col = (o.Col + len(rows[o.Row]) - 1) % len(rows[o.Row])
	case ActionRight:
		o.Col = (o.Col + 1) % len(rows[o.Row])
	case ActionX:
		o.backspace()
	case ActionStart:
		if o.OnDone != nil {
			o.OnDone(o.Value)
		}
	case ActionBack:
		if o.OnCancel != nil {
			o.OnCancel()
		}
	case ActionConfirm:
		key := rows[o.Row][o.Col]
		switch key {
		case "SHIFT":
			o.Shift = !o.Shift
		case "SPACE":
			o.Value += " "
		case "DEL":
			o.backspace()
		case "CLEAR":
			o.Value = ""
		case "OK":
			if o.OnDone != nil {
				o.OnDone(o.Value)
			}
		default:
			if o.Shift {
				key = strings.ToUpper(key)
			}
			o.Value += key
		}
	}
}

func (o *OSK) backspace() {
	r := []rune(o.Value)
	if len(r) > 0 {
		o.Value = string(r[:len(r)-1])
	}
}

func (o *OSK) Render(c *gfx.Canvas) {
	c.FillRect(0, 0, c.W, c.H, colOverlay)
	mw := minInt(580, c.W-32)
	mh := minInt(340, c.H-40)
	mx := (c.W - mw) / 2
	my := (c.H - mh) / 2
	c.FillRoundRect(mx, my, mw, mh, 12, colPanel)
	c.StrokeRoundRect(mx, my, mw, mh, 12, colAccent)
	c.DrawTextClipped(mx+18, my+28, mw-36, o.Title, 15, true, colAccent)

	disp := o.Value
	if o.Mask {
		disp = strings.Repeat("*", len([]rune(disp)))
	}
	c.FillRoundRect(mx+16, my+38, mw-32, 34, 6, colBg)
	c.StrokeRect(mx+16, my+38, mw-32, 34, 1, colBorder)
	c.DrawTextClipped(mx+26, my+60, mw-52, disp+"_", 14, false, colText)

	keyH := maxInt(28, (mh-110)/len(oskRowsLower))
	for r, row := range oskRowsLower {
		gap := 5
		kw := (mw - 32 - (len(row)-1)*gap) / len(row)
		ky := my + 84 + r*(keyH+gap)
		for col, label := range row {
			if len(label) == 1 && o.Shift {
				label = strings.ToUpper(label)
			}
			kx := mx + 16 + col*(kw+gap)
			bg := colCard
			fg := colText
			if r == o.Row && col == o.Col {
				bg = colAccent
				fg = colBg
			}
			c.FillRoundRect(kx, ky, kw, keyH, 5, bg)
			tw := c.Fonts.MeasureWidth(label, 11.5, true)
			c.DrawText(kx+(kw-tw)/2, ky+keyH/2+4, label, 11.5, true, fg)
		}
	}
	c.DrawTextClipped(mx+18, my+mh-10, mw-36, "A: Type  X: Del  Start: Done  B: Cancel", 10.5, false, colMuted)
}
