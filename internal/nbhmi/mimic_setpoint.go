package nbhmi

import (
	"fmt"
	"math"
	"strings"
)

func (l mimicLayout) setpoints(e mimicEquipment, bindings map[string]mimicTag) ([]part, error) {
	var props struct {
		Title, Label, Look string
		Columns            int
		Items              []struct {
			Tag, Label, Unit string
			Decimals         *int
			Min, Max, Step   *float64
		}
	}
	if err := decodeMimicProps(e.Props, &props); err != nil {
		return nil, err
	}
	if len(e.Bind) != 0 || e.Height != 0 {
		return nil, fmt.Errorf("SetpointGroup requires literal items and an automatic height")
	}
	columns := max(1, props.Columns)
	if len(props.Items) == 0 || len(props.Items) > 32 || props.Columns < 0 || columns > 6 {
		return nil, fmt.Errorf("SetpointGroup requires 1–32 items and up to six columns")
	}
	font := l.fontSize()
	const gap, fieldHeight = 6, 50
	cellHeight := font + gap + fieldHeight
	rows := (len(props.Items) + columns - 1) / columns
	height := rows*cellHeight + (rows-1)*gap
	title := mimicCaption(props.Title, props.Label, e.Label)
	if title != "" {
		height += font + 2*gap
	}
	if e.Width == 0 {
		e.Width = 300
	}
	// Round the box from the same panel-pixel layout used for the fields.
	e.Height = float64(height) / l.scale
	box, err := l.box(e, 300, 1)
	if err != nil {
		return nil, err
	}
	cellWidth := (box.W - (columns-1)*gap) / columns
	if cellWidth < 120 {
		return nil, fmt.Errorf("each setpoint needs at least 120 panel pixels of width")
	}
	top := box.Y
	var parts []part
	if title != "" {
		parts = append(parts, mimicText(e.ID, title, bounds{X: box.X, Y: top, W: box.W, H: font + gap}, font))
		top += font + 2*gap
	}
	for i, item := range props.Items {
		tag := item.Tag
		binding, ok := bindings[tag]
		if tag == "" || tag != strings.TrimSpace(tag) || !ok || binding.Area != "LW" || binding.format != "u32" || binding.access != "readwrite" {
			return nil, fmt.Errorf("setpoint %q needs an explicit u32 LW readwrite binding", tag)
		}
		decimals := 1
		if item.Decimals != nil {
			decimals = *item.Decimals
		}
		if decimals != binding.decimals || item.Step != nil && *item.Step != math.Pow10(-decimals) {
			return nil, fmt.Errorf("setpoint %q needs the same decimals as its binding and the corresponding step", tag)
		}
		minimum, minOK := encodeSetpointLimit(item.Min, decimals)
		maximum, maxOK := encodeSetpointLimit(item.Max, decimals)
		if !minOK || !maxOK || minimum > maximum {
			return nil, fmt.Errorf("setpoint %q needs explicit representable min/max in the four-digit panel range", tag)
		}
		x := box.X + (i%columns)*(cellWidth+gap)
		y := top + (i/columns)*(cellHeight+gap)
		caption := mimicCaption(item.Label, tag)
		if item.Unit != "" {
			caption += " (" + item.Unit + ")"
		}
		parts = append(parts, mimicText(tag, caption, bounds{X: x, Y: y, W: cellWidth, H: font + gap}, font))
		address := binding.register
		parts = append(parts, part{
			Kind: "Number Input", Name: tag, Bounds: bounds{X: x, Y: y + font + gap, W: cellWidth, H: fieldHeight},
			Read: &address, Write: &address, Parameters: []int{minimum, maximum, decimals},
			Meta: map[string]string{"numberFormat": "1"},
		})
	}
	return parts, nil
}

func encodeSetpointLimit(limit *float64, decimals int) (int, bool) {
	if limit == nil {
		return 0, false
	}
	scaled := *limit * math.Pow10(decimals)
	rounded := math.Round(scaled)
	if scaled < 0 || rounded > 9999 || math.Abs(scaled-rounded) > 1e-8 {
		return 0, false
	}
	return int(rounded), true
}
