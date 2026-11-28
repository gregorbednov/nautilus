package nbpanel

import (
	"bytes"
	"testing"

	"golang.org/x/image/font/gofont/goregular"
)

func TestBuildNumberDisplayRelocatesControlAndAddsFallbackFont(t *testing.T) {
	reference, err := ParsePackage(bytes.NewReader(panelArtworkFixture()))
	if err != nil {
		t.Fatal(err)
	}
	display := NumberDisplay{X: 12, Y: 30, Width: 200, Height: 50, Word: 22, FontSize: 20, Decimals: 1, Signed: true, RGB: 0x00ff00}
	caption := Text{X: 12, Y: 10, Width: 200, Height: 20, Value: "Текущий этаж:", Size: 20, RGB: 0x00ff00}
	data, err := reference.BuildOffline([]OfflineScreen{{ID: 0, Objects: []Object{display, caption}}})
	if err != nil {
		t.Fatal(err)
	}
	built, err := ParsePackage(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := built.suffixOffsets(data); err != nil {
		t.Fatal(err)
	}
	component := built.Screens[0].Components[0]
	if component.Type != 0x203 || component.Size < numberDisplaySize {
		t.Fatalf("expected a Number Display record, got %+v", component)
	}
	start := built.hmi + component.Offset
	record := data[start : start+numberDisplaySize]
	if u32(record, 8) != 0x02000000 || u32(record, 12) != 0xff02 || u32(record, 16) != 22 || u32(record, 20) != 0x01000001 {
		t.Fatalf("wrong local word descriptor: %x", record[8:24])
	}
	if !bytes.Equal(record[68:72], []byte{0, 0, 5, 1}) || int32(little.Uint32(record[76:])) != -32768 ||
		little.Uint16(record[88:]) != 0x07e0 || record[91] != 2 || u32(record, 92) != 20 {
		t.Fatalf("wrong display format or font: %x", record[68:96])
	}
	if u32(record, 148) != component.Offset+172 || u32(record, 152) != component.Offset+236 ||
		u32(record, 208) != component.Offset+216 || !bytes.Equal(record[156:172], make([]byte, 16)) {
		t.Fatal("wrong passive control descriptor")
	}
	captionAt := built.hmi + built.Screens[0].Components[1].Offset
	if data[captionAt+23] != record[91] {
		t.Fatal("caption glyphs should use the fallback font too")
	}
	fontTable := u32(data, built.project+148)
	first, second := u32(data, fontTable+8), u32(data, fontTable+20)
	if u32(data, built.project+144) != 2 || !bytes.Equal(data[first:second], []byte("\x7fELF")) ||
		!bytes.Equal(data[second:second+u32(data, fontTable+16)], goregular.TTF) || u32(reference.data, reference.project+144) != 1 {
		t.Fatal("appending the fallback font changed the reference font or its ID")
	}
}
