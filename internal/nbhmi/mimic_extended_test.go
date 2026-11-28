package nbhmi

import (
	"bytes"
	"encoding/json"
	"image"
	imagecolor "image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/nbhmi/nbpanel"
)

func TestBoundMimicLabelExportsReadOnlyNumberDisplay(t *testing.T) {
	const raw = `{"canvas":{"width":800,"height":480},"labels":[
		{"text":"Текущий этаж:","x":20,"y":60,"fontSize":22,"color":"#40ff80","bind":"Floor","unit":"этаж","decimals":0},
		{"x":20,"y":140,"bind":"Pressure"}]}`
	tags := make(map[string]mimicTag)
	for name, spec := range map[string]string{
		"Floor":    `{"address":"LW20","type":"i16"}`,
		"Pressure": `{"address":"LW22","type":"u16","decimals":1}`,
	} {
		var err error
		tags[name], err = decodeMimicBinding(json.RawMessage(spec))
		if err != nil {
			t.Fatal(err)
		}
	}
	screen, err := convertMimicScreen([]byte(raw), "test", tags, mimicExportContext{})
	if err != nil {
		t.Fatal(err)
	}
	parts := screen.Parts
	if len(parts) != 4 || parts[0].Drawing.Text.Text != "Текущий этаж:" || parts[2].Drawing.Text.Text != "этаж" {
		t.Fatalf("unexpected caption, value and unit: %+v", parts)
	}
	for _, test := range []struct {
		part, word, decimals int
		signed               bool
	}{{1, 20, 0, true}, {3, 22, 1, false}} {
		p := parts[test.part]
		if p.Kind != "Number Display" || p.Write != nil || p.Keyboard != nil {
			t.Fatalf("expected a passive numeric display: %+v", p)
		}
		obj, err := panelObject(nil, p)
		display, ok := obj.(nbpanel.NumberDisplay)
		if err != nil || !ok || display.Word != test.word || display.Decimals != test.decimals || display.Signed != test.signed {
			t.Fatalf("unexpected panel display: %+v, %v", obj, err)
		}
	}
	broken := strings.Replace(raw, `"decimals":0`, `"decimals":2`, 1)
	if _, err := convertMimicScreen([]byte(broken), "test", tags, mimicExportContext{}); err == nil || !strings.Contains(err.Error(), "decimal places must match") {
		t.Fatalf("expected a diagnostic for a scale mismatch, got %v", err)
	}
}

func TestExportMimicScreensWithNavigationAndSetpoint(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home.mimic.json")
	details := filepath.Join(dir, "details.mimic.json")
	tags := filepath.Join(dir, "tags.json")
	opts := MimicExport{Sources: []string{home, details}, Destination: filepath.Join(dir, "panel"), Bindings: tags}
	writeExportFixture(t, home, `{
		"canvas":{"width":800,"height":480},
		"equipment":[{"id":"pump","component":"Pump","x":120,"y":160,"width":120}],
		"pipes":[{"id":"inlet","points":[[30,218]],"to":{"equip":"pump","port":"in"},"bind":{"flowing":"Run"}}],
		"labels":[{"text":"Home","x":30,"y":60,"fontSize":22,"color":"#40ff80"}],
		"links":[{"label":"Details","x":400,"y":340,"width":120,"height":48,"to":"/details"}]
	}`)
	writeExportFixture(t, details, `{
		"canvas":{"width":800,"height":480},
		"equipment":[{"id":"threshold","component":"SetpointGroup","x":60,"y":130,"width":220,
			"props":{"items":[{"tag":"Level","label":"Level","min":0.5,"max":99.9,"decimals":1}]}}],
		"links":[{"label":"Home","x":400,"y":340,"width":120,"height":48,"to":"/"}]
	}`)
	writeExportFixture(t, tags, `{"Level":{"address":"LW20","type":"u32","access":"readwrite","decimals":1}}`)
	if _, err := ExportMimics(opts); err == nil || !strings.Contains(err.Error(), "--static-element") {
		t.Fatalf("expected opt-in for pipe animation, got %v", err)
	}
	opts.StaticElements = []string{home + "#inlet"}
	report, err := ExportMimics(opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(report) != 1 || !strings.Contains(report[0], "inlet") {
		t.Fatalf("unexpected approximation report: %v", report)
	}
	doc := readExportedModel(t, opts.Destination)
	if len(doc.Windows) != 2 || doc.Windows[0].ID != 0 || doc.Windows[1].ID != 10 {
		t.Fatalf("unexpected screens: %+v", doc.Windows)
	}
	first := doc.Windows[0].Parts
	if len(first) != 5 || first[0].Drawing.X2 != 120 || first[0].Drawing.Y2 != 218 ||
		first[3].Drawing.Text.Size != 22 || first[3].Drawing.Text.Color != "#40ff80" ||
		first[4].Target == nil || *first[4].Target != 10 {
		t.Fatalf("wrong pipe, typography or navigation: %+v", first)
	}
	second := doc.Windows[1].Parts
	if len(second) != 3 || second[1].Read == nil || second[1].Write == nil ||
		*second[1].Read != *second[1].Write || second[1].Write.Index != 20 ||
		!slices.Equal(second[1].Parameters, []int{5, 999, 1}) ||
		second[2].Target == nil || *second[2].Target != 0 {
		t.Fatalf("wrong setpoint or return link: %+v", second)
	}
	for _, screen := range doc.Windows {
		for _, p := range screen.Parts {
			if _, err := panelObject(os.DirFS(opts.Destination), p); err != nil {
				t.Fatalf("%s: %v", p.Name, err)
			}
		}
	}
}

func TestExportAnnotatedSvelteScreens(t *testing.T) {
	dir := t.TempDir()
	app := filepath.Join(dir, "hmi")
	home := filepath.Join(app, "src", "routes", "+page.svelte")
	details := filepath.Join(app, "src", "routes", "manual", "+page.svelte")
	opts := MimicExport{Sources: []string{home, details}, App: app, Destination: filepath.Join(dir, "panel")}
	writeExportFixture(t, filepath.Join(dir, "floor.mimic.json"),
		`{"canvas":{"width":200,"height":100},"labels":[{"text":"Площадка","x":0,"y":0}]}`)
	writeExportFixture(t, home, `<script>
		import { Mimic as Screen } from '@joyautomation/nautilus-hmi';
		import doc from '../../../floor.mimic.json';
		throw new Error('The export must only parse this file');
	</script>
	<header>Web header</header>
	<main data-nb-screen="Floor">
		<div data-nb-box="20,30,400,200"><Screen {doc} /></div>
		<div data-nb-box="340,320,140,48"><a href="/manual">Manual</a></div>
	</main>`)
	writeExportFixture(t, details, `<section data-nb-screen>
		<div data-nb-box="20,20,350,50"><h1 data-nb-color="#f0d080" data-nb-font-size="30">Manual</h1></div>
		<div data-nb-box="340,320,140,48"><a href="/">Back</a></div>
		<div data-nb-box="50,180,30,30"><img src="/lamp.png" alt="Lamp" /></div>
	</section>`)
	art := image.NewRGBA(image.Rect(0, 0, 2, 2))
	art.Set(0, 0, imagecolor.RGBA{R: 255, A: 255})
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, art); err != nil {
		t.Fatal(err)
	}
	writeExportFixture(t, filepath.Join(app, "static", "lamp.png"), pngData.String())
	if _, err := ExportMimics(opts); err != nil {
		t.Fatal(err)
	}
	doc := readExportedModel(t, opts.Destination)
	if doc.Windows[0].Name != "Floor" || len(doc.Windows[0].Parts) != 2 || len(doc.Windows[1].Parts) != 3 {
		t.Fatalf("unexpected screens: %+v", doc.Windows)
	}
	first := doc.Windows[0].Parts
	if first[0].Drawing.Bounds.X != 20 || first[0].Drawing.Bounds.Y != 30 || first[1].Target == nil || *first[1].Target != 10 {
		t.Fatalf("wrong embedded box or target: %+v", first)
	}
	second := doc.Windows[1].Parts
	if second[0].Drawing.Text.Size != 30 || second[1].Target == nil || *second[1].Target != 0 {
		t.Fatalf("wrong caption or return target: %+v", second)
	}
	if _, err := panelObject(os.DirFS(opts.Destination), second[2]); err != nil {
		t.Fatal(err)
	}
	writeExportFixture(t, details, `<section data-nb-screen>
		<div data-nb-box="20,20,300,50"><p>{live()}</p></div>
	</section>`)
	opts.Destination = filepath.Join(dir, "bad")
	if _, err := ExportMimics(opts); err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "literal") {
		t.Fatalf("missing diagnostic for dynamic Svelte expression: %v", err)
	}
}

func TestReadOnlyMimicToggleEmitsNoWrite(t *testing.T) {
	raw := `{"canvas":{"width":800,"height":480},"equipment":[{"id":"lamp","component":"WriteToggle","x":20,"y":40,
	 "props":{"tag":"Unused","readonly":true,"offColor":"#606060","onColor":"#408020"},"bind":{"value":"Run"}}]}`
	tag, err := decodeMimicBinding(json.RawMessage(`{"address":"LB20","type":"bool"}`))
	if err != nil {
		t.Fatal(err)
	}
	w, err := convertMimicScreen([]byte(raw), "test", map[string]mimicTag{"Run": tag}, mimicExportContext{})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Parts) != 2 || w.Parts[0].Kind != "Bit Lamp" || w.Parts[0].Read == nil ||
		w.Parts[0].Read.Index != 20 || w.Parts[0].Write != nil || len(w.Parts[0].Assets) != 2 {
		t.Fatalf("read-only control changed semantics: %+v", w.Parts)
	}
	if _, err := panelObject(nil, w.Parts[0]); err != nil {
		t.Fatal(err)
	}
}

func writeExportFixture(t *testing.T, filename, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readExportedModel(t *testing.T, dir string) document {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "hmi", ModelPath))
	if err != nil {
		t.Fatal(err)
	}
	var model document
	if err := json.Unmarshal(raw, &model); err != nil {
		t.Fatal(err)
	}
	return model
}
