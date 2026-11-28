package nbpanel

import (
	"fmt"

	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/sfnt"
)

const (
	numberDisplayComponent = 0x203
	numberDisplaySize      = 244
	numberDisplayDigits    = 5
)

// NumberDisplay reads one local word as a fixed-point decimal.
type NumberDisplay struct {
	X, Y, Width, Height int
	Word, FontSize      int
	Decimals            int
	RGB                 uint32
	Signed              bool
}

// NumberDisplayExtent reserves room for all digits, the optional sign and
// decimal point at the selected panel font size.
func NumberDisplayExtent(fontSize, decimals int, signed bool) (width, height int) {
	chars := numberDisplayDigits
	if signed {
		chars++
	}
	if decimals != 0 {
		chars += 1 + decimals
	}
	return chars*fontSize + 2, 2*fontSize + 3
}

func (pkg *Package) encodeNumberDisplay(screen Screen, offset int, display NumberDisplay) ([]byte, error) {
	if display.Word < 0 || display.Word >= LocalWordLimit {
		return nil, fmt.Errorf("number display needs a user LW register below LW%d", LocalWordLimit)
	}
	if display.FontSize < 8 || display.FontSize > 64 || display.RGB > 0xffffff || display.Decimals < 0 || display.Decimals > 3 {
		return nil, fmt.Errorf("expected an 8–64 pixel font, RGB color and zero to three decimal places")
	}
	width, height := NumberDisplayExtent(display.FontSize, display.Decimals, display.Signed)
	if !fits(screen.Width, screen.Height, display.X, display.Y, display.Width, display.Height) ||
		display.Width < width || display.Height < height {
		return nil, fmt.Errorf("number display needs at least %d×%d pixels inside the screen", width, height)
	}
	format, low, high := byte(1), int32(0), uint32(65535)
	if display.Signed {
		format, low, high = 0, -32768, 32767
	}
	record := make([]byte, numberDisplaySize)
	putBounds(record, display.X, display.Y, display.Width, display.Height)
	putLocalWord(record[8:], display.Word, 1)
	little.PutUint16(record[64:], uint16(display.Width-1))
	little.PutUint16(record[66:], uint16(display.Height-1))
	record[68], record[70], record[71] = format, numberDisplayDigits, byte(display.Decimals)
	little.PutUint32(record[72:], high)
	little.PutUint32(record[76:], uint32(low))
	// The next pair is only used for proportional conversion, which is disabled.
	little.PutUint32(record[80:], high)
	little.PutUint32(record[84:], uint32(low))
	little.PutUint16(record[88:], rgb565(display.RGB))
	record[91] = pkg.numberFontID
	little.PutUint32(record[92:], uint32(display.FontSize))
	putLocalWord(record[100:], 0, 2) // Placeholder for the disabled indirect limit.
	little.PutUint32(record[116:], 0x1f)
	little.PutUint32(record[120:], 0x1f)
	// Stock passive component descriptor. No graphic, write address or keyboard.
	little.PutUint32(record[148:], uint32(offset+172))
	little.PutUint32(record[152:], uint32(offset+236))
	little.PutUint32(record[172:], 2)
	little.PutUint32(record[180:], 30)
	little.PutUint32(record[188:], 0xfe00)
	little.PutUint32(record[196:], 0x01000001)
	little.PutUint32(record[208:], uint32(offset+216))
	little.PutUint32(record[228:], 1)
	return record, nil
}

func (pkg *Package) withNumberDisplayFont(screens []OfflineScreen) (*Package, error) {
	if _, err := pkg.suffixOffsets(pkg.data); err != nil {
		return nil, err
	}
	result := *pkg
	table, count := u32(pkg.data, pkg.project+148), u32(pkg.data, pkg.project+144)
	fonts := make([]*sfnt.Font, min(count, 255))
	for i := range fonts {
		entry := table + 12*i
		at, size := u32(pkg.data, entry+8), u32(pkg.data, entry+4)
		fonts[i], _ = sfnt.Parse(pkg.data[at : at+size])
	}
	fallback, err := sfnt.Parse(goregular.TTF)
	if err != nil {
		return nil, fmt.Errorf("parse embedded numeric font: %w", err)
	}
	choose := func(value string) byte {
		for i, font := range fonts {
			if hasFontGlyphs(font, value) {
				return byte(i + 1)
			}
		}
		if hasFontGlyphs(fallback, value) && count < 255 {
			return byte(count + 1)
		}
		return 0
	}
	const numericGlyphs = "0123456789-."
	// Prefer the stock number font, then reuse another compatible resource.
	if len(fonts) >= 3 && hasFontGlyphs(fonts[2], numericGlyphs) {
		result.numberFontID = 3
	} else {
		result.numberFontID = choose(numericGlyphs)
	}
	if result.numberFontID == 0 {
		return nil, fmt.Errorf("reference package has no space for a font with all numeric glyphs")
	}
	needsFallback := int(result.numberFontID) == count+1
	// Text next to a number may introduce glyphs that the reference compiler
	// removed from its default font. Keep that font wherever it covers the text.
	result.textFontID = make(map[string]byte)
	for _, screen := range screens {
		for _, obj := range screen.Objects {
			if text, ok := obj.(Text); ok && result.textFontID[text.Value] == 0 {
				id := choose(text.Value)
				if id == 0 {
					return nil, fmt.Errorf("screen %d: no font covers text %q", screen.ID, text.Value)
				}
				result.textFontID[text.Value] = id
				needsFallback = needsFallback || int(id) == count+1
			}
		}
	}
	if !needsFallback {
		return &result, nil
	}

	// Vendor packages subset fonts to the glyphs used in the original project.
	// Append a complete font to keep all original font IDs intact.
	const entrySize = 12
	font := goregular.TTF
	growth := entrySize + len(font)
	if count >= 255 || growth > maxPackageSize-len(pkg.data) {
		return nil, fmt.Errorf("reference package has no capacity for the numeric font")
	}
	end := u32(pkg.data, pkg.project+156)
	entry := table + count*entrySize
	data := make([]byte, len(pkg.data)+growth)
	copy(data, pkg.data[:entry])
	copy(data[entry+entrySize:], pkg.data[entry:end])
	copy(data[end+entrySize:], font)
	copy(data[end+growth:], pkg.data[end:])
	for i := range count {
		field := table + i*entrySize + 8
		little.PutUint32(data[field:], uint32(u32(pkg.data, field)+entrySize))
	}
	little.PutUint32(data[entry:], uint32(count+1))
	little.PutUint32(data[entry+4:], uint32(len(font)))
	little.PutUint32(data[entry+8:], uint32(end+entrySize))
	for _, relative := range []int{4, 8, 132, 140, 156} {
		field := pkg.project + relative
		little.PutUint32(data[field:], uint32(u32(pkg.data, field)+growth))
	}
	little.PutUint32(data[pkg.project+144:], uint32(count+1))
	result.data = data
	return &result, nil
}

func hasFontGlyphs(font *sfnt.Font, value string) bool {
	if font == nil {
		return false
	}
	var buf sfnt.Buffer
	for _, ch := range value {
		if ch == '\n' {
			continue
		}
		glyph, err := font.GlyphIndex(&buf, ch)
		if err != nil || glyph == 0 {
			return false
		}
	}
	return true
}
