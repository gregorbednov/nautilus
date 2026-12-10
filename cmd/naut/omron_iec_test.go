package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
	"github.com/joyautomation/nautilus/omron/cxp"
	"github.com/joyautomation/nautilus/omron/il"
	"github.com/joyautomation/nautilus/omron/monitor"
)

const omronTestDecls = `PROGRAM Main
VAR
    Gate : BOOL;
    Stop : BOOL;
    Lamp : BOOL;
    Fan : BOOL;
    SourceWord : WORD;
    DestinationWord : WORD;
END_VAR
`

const omronTestLib = `FUNCTION_BLOCK Inverter
VAR_INPUT
    IN : BOOL;
END_VAR
VAR_OUTPUT
    Q : BOOL;
END_VAR
Q := NOT IN;
END_FUNCTION_BLOCK
`

func makeOmronIECProject(t *testing.T, model, timer, ext, src string, library bool) string {
	t.Helper()
	dir := t.TempDir()
	manifest := "name: Offline\ndialect: omron\ntarget:\n  omron:\n    model: " + model + "\n    timer-counter-mode: " + timer + `
    settings: settings.json
    bindings:
      Gate: W0.00
      Stop: W0.01
      Lamp: W0.02
      Fan: W0.03
      SourceWord: D0
      DestinationWord: D1
tasks:
  - name: Main
    program: main.` + ext + "\n    scan: 10ms\n"
	for filename, data := range map[string]string{
		"nautilus.yaml": manifest, "settings.json": string(omronStarterSettings), "main." + ext: src,
	} {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if library {
		if err := os.Mkdir(filepath.Join(dir, "lib"), 0700); err != nil {
			t.Fatal(err)
		}
		definition := omronTestLib
		switch ext {
		case "ld":
			definition = strings.Replace(definition, "Q := NOT IN;", "LD\nRUNG invert\n    /IN ( Q )\nEND_LD", 1)
		case "fbd":
			definition = strings.Replace(definition, "Q := NOT IN;", "FBD\nQ := NOT IN\nEND_FBD", 1)
		}
		if err := os.WriteFile(filepath.Join(dir, "lib", "inverter."+ext), []byte(definition), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestOmronIECProjectLanguageParity(t *testing.T) {
	for _, model := range []string{codec.CJ1MCPU21, codec.CJ1HCPU65} {
		t.Run(model, func(t *testing.T) {
			var baseline []byte
			for _, item := range []struct{ ext, source string }{
				{"st", "VAR\n    inv : Inverter;\nEND_VAR\nLamp := Gate AND NOT Stop;\nIF Gate THEN DestinationWord := SourceWord; END_IF;\ninv(IN := Gate, Q => Fan);\n"},
				{"fbd", "FBD\nLamp := AND(Gate, NOT Stop)\nDestinationWord := MOVE(SourceWord, EN := Gate)\ninv : Inverter(IN := Gate, Q => Fan)\nEND_FBD\n"},
				{"ld", "LD\nRUNG logic\n    Gate /Stop ( Lamp )\nRUNG move\n    Gate { DestinationWord := SourceWord }\nRUNG block\n    Gate inv:Inverter() ( Fan )\nEND_LD\n"},
			} {
				dir := makeOmronIECProject(t, model, "bcd", item.ext, omronTestDecls+item.source+"END_PROGRAM\n", true)
				build, err := loadOmronIEC(dir, "")
				if err != nil {
					t.Fatalf("%s: %v", item.ext, err)
				}
				body := build.image.ResourceBody
				if len(body.Calls) != 1 || len(body.FBPrefix.Instances.Instances.Regions) != 1 ||
					body.FBPrefix.Instances.Instances.Regions[0].StartWord != 512 ||
					len(body.TaskBlock.Tasks[0].Code.Words) < 10 {
					t.Fatalf("%s: missing native call, task or placement", item.ext)
				}
				if baseline == nil {
					baseline = build.image.Bytes()
				}
				if !bytes.Equal(build.image.Bytes(), baseline) {
					t.Fatalf("%s generated a different N1 image", item.ext)
				}
			}
		})
	}
}

func TestOmronIECTimerProfiles(t *testing.T) {
	for _, sample := range []struct {
		mode     codec.TimerCounterMode
		mnemonic string
	}{
		{codec.TimerModeBCD, "TIM 3 #0017"},
		{codec.TimerModeBinary, "TIMX 3 &17"},
	} {
		t.Run(string(sample.mode), func(t *testing.T) {
			dir := makeOmronIECProject(t, codec.CJ1MCPU21, string(sample.mode), "st",
				omronTestDecls+"OMRON_TIM(Gate, 3, 17);\nEND_PROGRAM\n", false)
			build, err := loadOmronIEC(dir, "")
			if err != nil {
				t.Fatal(err)
			}
			want, err := compiler.CompileRungs(codec.Profile{Model: codec.CJ1MCPU21, TimerCounterMode: sample.mode}, []compiler.Rung{
				{Lines: []compiler.Line{{Text: "LD W0.00"}, {Text: sample.mnemonic}}},
				{Lines: []compiler.Line{{Text: "END"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := build.image.ResourceBody.TaskBlock.Tasks[0].Code.Bytes()
			if !bytes.Equal(want.Bytes(), got) {
				t.Fatalf("native timer got %x, want %x", got, want.Bytes())
			}
		})
	}
}

func TestOmronIECManifestCheck(t *testing.T) {
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", "ld", omronTestDecls+"LD\nRUNG bad\n    Missing ( Lamp )\nEND_LD\nEND_PROGRAM\n", false)
	if code := runCheck([]string{dir}); code != 1 {
		t.Fatalf("check returned %d", code)
	}
	_, err := loadOmronIEC(dir, "")
	if err == nil || !strings.Contains(err.Error(), "main.ld line 11") || !strings.Contains(err.Error(), "Missing") {
		t.Fatalf("line diagnostic: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "build")); !os.IsNotExist(err) {
		t.Fatal("check wrote build output")
	}
}

func TestOmronIECStarterAndCopyImport(t *testing.T) {
	root := t.TempDir()
	for _, lang := range []string{"ld", "fbd", "st"} {
		dir := filepath.Join(root, lang)
		if err := omronNewProject([]string{"-iec", lang, "-model", codec.CJ1MCPU21, "-timer-mode", "bcd", dir}); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "main."+lang)
		source, err := os.ReadFile(path)
		if err != nil || slices.Contains(strings.Fields(string(source)), "END") {
			t.Fatalf("%s starter must omit the END rung: %v", lang, err)
		}
		if err := omronBuildProject([]string{dir}); err != nil {
			t.Fatal(err)
		}
		build, err := loadOmronIEC(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		recipe, err := readOmronIECRecipe(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		_, download, err := recipe.buildDownload()
		if err != nil || !bytes.Equal(download, build.image.Bytes()) {
			t.Fatalf("%s download differs from the build: %v", lang, err)
		}
		body := build.image.ResourceBody.TaskBlock.Tasks[0].Code
		assertOmronTerminalEnd(t, body)
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(after, source) {
			t.Fatalf("%s build or download preparation modified the source: %v", lang, err)
		}
		if code := runCheck([]string{dir}); code != 0 {
			t.Fatalf("%s reopened check returned %d", lang, code)
		}
		if _, err := os.Stat(filepath.Join(dir, "program.cxt")); !os.IsNotExist(err) {
			t.Fatalf("%s IEC project should build without a CXT: %v", lang, err)
		}
	}
	fixture := bytes.Replace(omronStarterSource, []byte(`SL:="END";`), []byte("SL:=\"LD W0.00\nOUT W0.01\nEND\";"), 1)
	if bytes.Equal(fixture, omronStarterSource) {
		t.Fatal("starter has no END rung")
	}
	original := filepath.Join(root, "input.cxt")
	settings := filepath.Join(root, "settings.json")
	for filename, data := range map[string][]byte{original: fixture, settings: omronStarterSettings} {
		if err := os.WriteFile(filename, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	imported := filepath.Join(root, "converted")
	args := []string{"-settings", settings, "-model", codec.CJ1MCPU21, "-timer-mode", "bcd", original, imported}
	if err := omronImportIEC(args); err != nil {
		t.Fatal(err)
	}
	archived, err := os.ReadFile(filepath.Join(imported, "original.cxt"))
	if err != nil || !bytes.Equal(archived, fixture) {
		t.Fatalf("archived source: %v", err)
	}
	if _, err := loadOmronIEC(imported, ""); err != nil {
		t.Fatal(err)
	}
	if err := omronImportIEC(args); !os.IsExist(err) {
		t.Fatalf("import overwrote existing project: %v", err)
	}

	unsupported := bytes.Replace(fixture, []byte("OUT W0.01"), []byte("TIM 0 #0010"), 1)
	if bytes.Equal(unsupported, fixture) {
		t.Fatal("test rung was not changed")
	}
	if err := os.WriteFile(original, unsupported, 0600); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = filepath.Join(root, "blocked")
	if err := omronImportIEC(args); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOmronIEC(args[len(args)-1], ""); err == nil || !strings.Contains(err.Error(), "import requires review") || !strings.Contains(err.Error(), "line") {
		t.Fatalf("expected a blocking source diagnostic: %v", err)
	}
}

func assertOmronTerminalEnd(t *testing.T, body *compiler.Body) {
	t.Helper()
	const endOpcode = 0xbb800001
	if !body.HasEnd || len(body.Words) == 0 || body.Words[len(body.Words)-1] != endOpcode {
		t.Fatalf("body does not end in END(001): %x", body.Words)
	}
	if slices.Contains(body.Words[:len(body.Words)-1], endOpcode) {
		t.Fatalf("body contains an early or duplicate END(001): %x", body.Words)
	}
}

func TestOmronIECInstanceBankExhaustion(t *testing.T) {
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", "st", omronTestDecls+`VAR
    inv : Inverter;
    spare : Inverter;
END_VAR
inv(IN := Gate, Q => Fan);
END_PROGRAM
`, true)
	build, err := loadOmronIEC(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	regions := build.image.ResourceBody.FBPrefix.Instances.Instances.Regions
	if len(regions) != 2 || regions[0].StartWord != 512 || regions[1].StartWord != 513 {
		t.Fatalf("non-deterministic placement: %v", regions)
	}
	settings := bytes.Replace(omronStarterSettings, []byte(`"size": 896`), []byte(`"size": 1`), 1)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOmronIEC(dir, ""); err == nil || !strings.Contains(err.Error(), "does not fit configured bank 3") {
		t.Fatalf("missing bank exhaustion diagnostic: %v", err)
	}
}

func TestOmronNativePaletteEdit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	if err := omronNewProject([]string{"-model", codec.CJ1MCPU21, "-timer-mode", "bcd", dir}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "program.cxt"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := cxp.Read(raw)
	if err != nil {
		t.Fatal(err)
	}
	model, err := omronLadderModel(doc, "Resource[0]")
	if err != nil {
		t.Fatal(err)
	}
	rung := model.CXT[model.Rungs[0].Line]
	if rung.Mnemonics == nil || strings.Join(*rung.Mnemonics, " ") != "END" {
		t.Fatalf("missing native rung: %+v", rung)
	}
	request := omronLadderEditRequest{Source: string(raw), Path: rung.Path, Op: &ld.EditOp{Type: "replaceMnemonics"}, ProjectDir: dir,
		Text: "LD W0.00\nLD W0.01\nCNT 1 #0010\nEND"}
	edit, err := omronLadderTextEdit(request)
	if err != nil {
		t.Fatal(err)
	}
	reopened := omronSourceWithEdit(strings.Split(request.Source, "\n"), edit.Line, edit.EndLine, edit.NewText)
	next, err := cxp.Read([]byte(reopened))
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := omronLadderModel(next, "Resource[0]")
	if err != nil {
		t.Fatal(err)
	}
	newRung := rendered.Rungs[0]
	if len(newRung.Elements) != 2 || len(newRung.Elements[0].Legs) != 2 ||
		newRung.Elements[0].Legs[0][1].Fn != "Count" || newRung.Elements[0].Legs[1][1].Fn != "Reset" {
		t.Fatalf("counter did not retain separate execution inputs: %+v", newRung)
	}
	request.Text = strings.Replace(request.Text, "CNT 1 #0010", "CNTX 1 &10", 1)
	if _, err = omronLadderTextEdit(request); err == nil {
		t.Fatal("native palette accepted a binary instruction for this BCD project")
	}
}

func TestOmronIECNativeCounterAndCompare(t *testing.T) {
	dir := makeOmronIECProject(t, codec.CJ1HCPU65, "binary", "st", omronTestDecls+
		"OMRON_CMP(Gate, SourceWord, 16#BEAF);\nOMRON_CNT(Gate, Stop, 1, 20);\nEND_PROGRAM\n", false)
	build, err := loadOmronIEC(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	want, err := compiler.CompileRungs(codec.Profile{Model: codec.CJ1HCPU65, TimerCounterMode: codec.TimerModeBinary}, []compiler.Rung{
		{Lines: []compiler.Line{{Text: "LD W0.00"}, {Text: "CMP D0 #BEAF"}}},
		{Lines: []compiler.Line{{Text: "LD W0.00"}, {Text: "LD W0.01"}, {Text: "CNTX 1 &20"}}},
		{Lines: []compiler.Line{{Text: "END"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := build.image.ResourceBody.TaskBlock.Tasks[0].Code.Bytes(); !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("code %x, want %x", got, want.Bytes())
	}
}

func TestOmronStandardGraphsAdvertiseTarget(t *testing.T) {
	for _, graph := range []struct {
		lang string
		run  func([]string) int
	}{{"ld", runLDGraph}, {"fbd", runFBDGraph}} {
		dir := filepath.Join(t.TempDir(), "project")
		if err := newOmronIECProject(dir, codec.CJ1MCPU21, "bcd", graph.lang); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "main."+graph.lang)
		output, err := captureOmronBodyCommand(t, func(args []string) error {
			if code := graph.run(args); code != 0 {
				return fmt.Errorf("graph returned %d", code)
			}
			return nil
		}, []string{path})
		if err != nil || !bytes.Contains(output, []byte(`"omronTarget":`)) {
			t.Fatalf("%s graph lacks CJ1 profile discovery", graph.lang)
		}
	}
}

func TestOmronIECWatchBindingsFromManifest(t *testing.T) {
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", "ld",
		omronTestDecls+"LD\nRUNG run\n    Gate ( Lamp )\nEND_LD\nEND_PROGRAM\n", false)
	manifest := filepath.Join(dir, "nautilus.yaml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	// Both IEC types can use the same T address, but the FINS monitor
	// must distinguish the BOOL completion flag from the WORD value.
	data = bytes.Replace(data, []byte("Gate: W0.00"), []byte("gAtE: T3"), 1)
	data = bytes.Replace(data, []byte("SourceWord: D0"), []byte("SourceWord: T3"), 1)
	if err := os.WriteFile(manifest, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "settings.json")); err != nil {
		t.Fatal(err)
	}
	result, err := captureOmronBodyCommand(t, omronIECWatchBindings, []string{manifest})
	if err != nil {
		t.Fatal(err)
	}
	var model omronWatchModel
	if err := json.Unmarshal(result, &model); err != nil {
		t.Fatal(err)
	}
	if len(model.Programs) != 1 || model.Programs[0] != "main.ld" {
		t.Fatalf("watch model does not identify the task sources: %v", model.Programs)
	}
	if len(model.Rows) != 6 || len(model.Bindings) != 6 {
		t.Fatalf("unexpected watch model: %+v", model)
	}
	for _, want := range []struct {
		name, address, typ string
	}{{"Gate", "T3.Q", "BOOL"}, {"SourceWord", "T3", "WORD"}} {
		found := false
		for _, row := range model.Rows {
			if row.Name != want.name {
				continue
			}
			found = true
			if row.Address != want.address || row.Type != want.typ || row.Scope != "" || row.Key == "" {
				t.Fatalf("wrong row for %s: %+v", want.name, row)
			}
		}
		if !found {
			t.Fatalf("missing row for %s", want.name)
		}
	}
}

func TestOmronIECTONLanguageParity(t *testing.T) {
	sources := map[string]string{
		"ld":  "LD\nRUNG delay\n    /Gate delay1:TON(PT := T#1S) ( Lamp )\nEND_LD\n",
		"fbd": "FBD\ndelay1 : TON(IN := NOT Gate, PT := T#1S)\nLamp := delay1.Q\nEND_FBD\n",
		"st":  "VAR\ndelay1 : TON;\nEND_VAR\ndelay1(IN := NOT Gate, PT := T#1S, Q => Lamp);\n",
	}
	for _, mode := range []codec.TimerCounterMode{codec.TimerModeBCD, codec.TimerModeBinary} {
		profile := codec.Profile{Model: codec.CJ1MCPU21, TimerCounterMode: mode}
		instruction := "TIM 0 #0010"
		if mode == codec.TimerModeBinary {
			instruction = "TIMX 0 &10"
		}
		want, err := compiler.CompileRungs(profile, []compiler.Rung{
			{Lines: []compiler.Line{{Text: "LDNOT W0.00"}, {Text: instruction}}},
			{Lines: []compiler.Line{{Text: "LD T0"}, {Text: "OUT W0.02"}}},
			{Lines: []compiler.Line{{Text: "END"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, language := range []string{"ld", "fbd", "st"} {
			t.Run(string(mode)+"/"+language, func(t *testing.T) {
				dir := makeOmronIECProject(t, profile.Model, string(mode), language,
					omronTestDecls+sources[language]+"END_PROGRAM\n", false)
				build, err := loadOmronIEC(dir, "")
				if err != nil {
					t.Fatal(err)
				}
				if got := build.image.ResourceBody.TaskBlock.Tasks[0].Code.Bytes(); !bytes.Equal(got, want.Bytes()) {
					t.Fatalf("native TON got %x, want %x", got, want.Bytes())
				}
			})
		}
	}
}

func TestOmronIECTONReservesNativeSlots(t *testing.T) {
	const preset = "T#1S"
	const src = "VAR\ndelay1 : TON;\nEND_VAR\ndelay1(IN := Gate, PT := " + preset + ");\nLamp := delay1.Q;\nOMRON_TIM(Stop, 1, 10);\nEND_PROGRAM\n"
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", "st", omronTestDecls+src, false)
	manifest := filepath.Join(dir, "nautilus.yaml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte("SourceWord: D0"), []byte("SourceWord: T0"), 1)
	if err := os.WriteFile(manifest, data, 0600); err != nil {
		t.Fatal(err)
	}
	build, err := loadOmronIEC(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	want, err := compiler.CompileRungs(codec.Profile{Model: codec.CJ1MCPU21, TimerCounterMode: codec.TimerModeBCD}, []compiler.Rung{
		{Lines: []compiler.Line{{Text: "LD W0.00"}, {Text: "TIM 2 #0010"}}},
		{Lines: []compiler.Line{{Text: "LD T2"}, {Text: "OUT W0.02"}}},
		{Lines: []compiler.Line{{Text: "LD W0.01"}, {Text: "TIM 1 #0010"}}},
		{Lines: []compiler.Line{{Text: "END"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := build.image.ResourceBody.TaskBlock.Tasks[0].Code.Bytes(); !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("unexpected timer allocation: %x, want %x", got, want.Bytes())
	}
	for _, reject := range []struct{ old, replacement, diagnostic string }{
		{preset, "T#15MS", "positive multiple of 100 ms"},
		{"Lamp := delay1.Q", "DestinationWord := delay1.ET", "expected a WORD operand"},
		{"Lamp := delay1.Q;", "delay1(IN := Stop, PT := T#1S);", "one call per instance"},
	} {
		source := omronTestDecls + strings.Replace(src, reject.old, reject.replacement, 1)
		if err := os.WriteFile(filepath.Join(dir, "main.st"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadOmronIEC(dir, ""); err == nil || !strings.Contains(err.Error(), reject.diagnostic) {
			t.Fatalf("%s: got %v, want %q", reject.replacement, err, reject.diagnostic)
		}
	}
}

func TestOmronIECDownloadPinsPreparedImageBeforeDial(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	if err := newOmronIECProject(dir, codec.CJ1MCPU21, "bcd", "ld"); err != nil {
		t.Fatal(err)
	}
	result, err := captureOmronBodyCommand(t, omronPrepareDownload, []string{dir})
	if err != nil {
		t.Fatal(err)
	}
	var report compiler.ImageBuildVerification
	if err := json.Unmarshal(result, &report); err != nil {
		t.Fatal(err)
	}
	offline, err := loadOmronIEC(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Method != "local-iec-download-build-v1" || report.Model != codec.CJ1MCPU21 ||
		report.ImageSHA256 != offline.image.Summary().SHA256 || report.SourceSHA256 != offline.sourceHash {
		t.Fatalf("download approval differs from normal build: %+v", report)
	}
	target := filepath.Join(dir, "missing-target.json")
	journal := filepath.Join(dir, "journal")
	args := []string{"-project", "-endpoint", "192.0.2.10:9600", "-target", target, "-journal", journal, "-execute"}
	if err := omronDownload(append(args, dir)); err == nil || !strings.Contains(err.Error(), "requires -expected-image-sha256") {
		t.Fatalf("download without approval: %v", err)
	}
	args = append(args, "-expected-image-sha256", report.ImageSHA256, dir)
	if err := omronDownload(args); !os.IsNotExist(err) || !strings.Contains(err.Error(), target) {
		t.Fatalf("unchanged project should reach the target snapshot check locally: %v", err)
	}
	file := filepath.Join(dir, "main.ld")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Replace(raw, []byte("InputBit ( OutputBit )"), []byte("/InputBit ( OutputBit )"), 1)
	if bytes.Equal(raw, changed) {
		t.Fatal("test source replacement missing")
	}
	if err := os.WriteFile(file, changed, 0600); err != nil {
		t.Fatal(err)
	}
	if err := omronDownload(args); err == nil || !strings.Contains(err.Error(), "differs from the approved SHA-256") {
		t.Fatalf("changed source reached the target snapshot check: %v", err)
	}
	if _, err := os.Stat(journal); !os.IsNotExist(err) {
		t.Fatalf("local rejection opened a journal: %v", err)
	}
}

func TestOmronIECDownloadRequiresUserFBArchive(t *testing.T) {
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", "st", omronTestDecls+
		"VAR\ninv : Inverter;\nEND_VAR\ninv(IN := Gate, Q => Fan);\nEND_PROGRAM\n", true)
	if _, err := loadOmronIEC(dir, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := captureOmronBodyCommand(t, omronPrepareDownload, []string{dir}); err == nil || !strings.Contains(err.Error(), "requires a source archive") {
		t.Fatalf("IEC user FB candidate was accepted: %v", err)
	}
}

func TestOmronIECEndpointPrefillsWithoutChangingImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	if err := newOmronIECProject(dir, codec.CJ1MCPU21, "bcd", "ld"); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "nautilus.yaml")
	original, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func() omronDownloadPreparation {
		t.Helper()
		result, err := captureOmronBodyCommand(t, omronPrepareDownload, []string{dir})
		if err != nil {
			t.Fatal(err)
		}
		var r omronDownloadPreparation
		if err := json.Unmarshal(result, &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	withEndpoint := func(endpoint string) {
		t.Helper()
		data := bytes.Replace(original, []byte("settings: settings.json"), []byte(fmt.Sprintf("endpoint: %q\n        settings: settings.json", endpoint)), 1)
		if bytes.Equal(data, original) {
			t.Fatal("starter settings entry missing")
		}
		if err := os.WriteFile(manifest, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	baseline := prepare()
	if baseline.Endpoint != "" {
		t.Fatalf("unexpected prefilled address: %q", baseline.Endpoint)
	}
	for _, endpoint := range []string{"192.0.2.10:9600", "[2001:db8::10]:9600"} {
		withEndpoint(endpoint)
		prepared := prepare()
		if prepared.Endpoint != endpoint || prepared.ImageBuildVerification != baseline.ImageBuildVerification {
			t.Fatalf("unexpected preparation: %+v", prepared)
		}
		watch, err := loadOmronIECWatchBindings(os.DirFS(dir), "")
		if err != nil || watch.Endpoint != endpoint {
			t.Fatalf("unexpected watch preset: %+v, %v", watch, err)
		}
	}
	for _, invalid := range []string{"192.0.2.10", "192.0.2.10:0", "plc.example:9600"} {
		withEndpoint(invalid)
		if _, err := loadOmronIEC(dir, ""); err == nil || !strings.Contains(err.Error(), "target.omron.endpoint") {
			t.Fatalf("invalid address %q: %v", invalid, err)
		}
	}
}

func TestOmronResolveProjectRoutesSelectedResource(t *testing.T) {
	root := t.TempDir()
	cj1 := filepath.Join(root, "iec")
	if err := newOmronIECProject(cj1, codec.CJ1MCPU21, "bcd", "ld"); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(root, "legacy")
	if err := omronNewProject([]string{"-model", codec.CJ1MCPU21, "-timer-mode", "bcd", legacy}); err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(cj1, "runtime")
	if err := os.Mkdir(runtimeDir, 0755); err != nil {
		t.Fatal(err)
	}
	const minimal = "name: Runtime\n"
	if err := os.WriteFile(filepath.Join(legacy, "nautilus.yaml"), []byte(minimal), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "nautilus.yaml"), []byte(minimal), 0600); err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(cj1, "lib", "switch.st")
	if err := os.Mkdir(filepath.Dir(library), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(library, []byte("draft"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ input, directory string }{
		{cj1, cj1}, {filepath.Join(cj1, "main.ld"), cj1}, {library, cj1}, {legacy, legacy},
		{filepath.Join(legacy, "program.cxt"), legacy}, {runtimeDir, ""}, {filepath.Join(runtimeDir, "nautilus.yaml"), ""}, {root, ""},
	} {
		got, err := captureOmronBodyCommand(t, omronResolveProject, []string{tc.input})
		if err != nil {
			t.Fatal(err)
		}
		var output struct{ Directory string }
		if err := json.Unmarshal(got, &output); err != nil || output.Directory != tc.directory {
			t.Fatalf("%s: decoded %+v, %v, want %q", tc.input, output, err, tc.directory)
		}
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "nautilus.yaml"), []byte(minimal+"dialect: omron\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureOmronBodyCommand(t, omronResolveProject, []string{runtimeDir}); err == nil || !strings.Contains(err.Error(), "target.omron") {
		t.Fatalf("invalid routing configuration: %v", err)
	}
}

func TestCJ1NativeDiagramInsertion(t *testing.T) {
	for _, model := range []string{codec.CJ1MCPU21, codec.CJ1HCPU65} {
		for _, mode := range []codec.TimerCounterMode{codec.TimerModeBCD, codec.TimerModeBinary} {
			timer, counter, preset := "TIM", "CNT", "#0017"
			if mode == codec.TimerModeBinary {
				timer, counter, preset = "TIMX", "CNTX", "&17"
			}
			for _, lang := range []string{"ld", "fbd", "st"} {
				t.Run(model+"/"+string(mode)+"/"+lang, func(t *testing.T) {
					body := map[string]string{
						"ld":  "LD\nRUNG move\n    Gate\nRUNG compare\n    Gate\nRUNG timer\n    Gate\nRUNG counter\n    Gate\nEND_LD\n",
						"fbd": "FBD\nNETWORK 'native'\nEND_FBD\n",
						"st":  "",
					}[lang]
					dir := makeOmronIECProject(t, model, string(mode), lang, omronTestDecls+body+"END_PROGRAM\n", false)
					file := filepath.Join(dir, "main."+lang)
					source := omronTestDecls + body + "END_PROGRAM\n"
					steps := []struct{ rung, mnemonic, args string }{
						{"move", "MOV", "SourceWord, DestinationWord"},
						{"compare", "CMP", "SourceWord, DestinationWord"},
						{"timer", timer, "3, 17"},
						{"counter", counter, "Stop, 2, 17"},
					}
					if lang == "ld" {
						// A candidate should remain compilable after each edit.
						source = strings.ReplaceAll(source, "    Gate\n", "    Gate ( Lamp )\n")
					}
					for _, step := range steps {
						args := step.args
						if lang != "ld" {
							args = "Gate, " + args
						}
						if lang == "st" {
							source = strings.Replace(source, "END_PROGRAM", "CJ1_"+step.mnemonic+"("+args+");\nEND_PROGRAM", 1)
							continue
						}
						request, err := json.Marshal(map[string]any{"source": source, "file": file, "op": map[string]any{
							"type": "insertCJ1", "rung": step.rung, "node": "n:1", "index": 999, "mnemonic": step.mnemonic, "args": args,
						}})
						if err != nil {
							t.Fatal(err)
						}
						result, code := targetDiagramEdit(lang, request)
						if code != 0 {
							t.Fatalf("insert %s: %v", step.mnemonic, result)
						}
						encoded, err := json.Marshal(result)
						if err != nil {
							t.Fatal(err)
						}
						var reply struct{ Edits []ld.TextEdit }
						if err := json.Unmarshal(encoded, &reply); err != nil || len(reply.Edits) == 0 {
							t.Fatalf("bad edit reply: %s (%v)", encoded, err)
						}
						source = applyCJ1DiagramEdits(source, reply.Edits)
						reopened, err := targetDiagramGraph(lang, source, file)
						if err != nil {
							t.Fatal(err)
						}
						data, err := json.Marshal(reopened)
						if err != nil || !bytes.Contains(data, []byte("CJ1_"+step.mnemonic)) {
							t.Fatalf("lost %s on reload: %s (%v)", step.mnemonic, data, err)
						}
					}
					if err := os.WriteFile(file, []byte(source), 0600); err != nil {
						t.Fatal(err)
					}
					build, err := loadOmronIEC(dir, "")
					if err != nil {
						t.Fatal(err)
					}
					var rungs []compiler.Rung
					add := func(lines ...string) {
						rung := compiler.Rung{}
						for _, line := range lines {
							rung.Lines = append(rung.Lines, compiler.Line{Text: line})
						}
						rungs = append(rungs, rung)
					}
					for _, lines := range [][]string{
						{"LD W0.00", "MOV D0 D1"},
						{"LD W0.00", "CMP D0 D1"},
						{"LD W0.00", timer + " 3 " + preset},
						{"LD W0.00", "LD W0.01", counter + " 2 " + preset},
					} {
						add(lines...)
						if lang == "ld" {
							add("LD W0.00", "OUT W0.02")
						}
					}
					add("END")
					want, err := compiler.CompileRungs(codec.Profile{Model: model, TimerCounterMode: mode}, rungs)
					if err != nil {
						t.Fatal(err)
					}
					if got := build.image.ResourceBody.TaskBlock.Tasks[0].Code.Bytes(); !bytes.Equal(got, want.Bytes()) {
						t.Fatalf("native code got %x, want %x", got, want.Bytes())
					}
				})
			}
		}
	}
}

func TestCJ1NativeDiagramRejectsInvalidEdit(t *testing.T) {
	source := omronTestDecls + "LD\nRUNG timer\n    Gate ( Lamp )\nEND_LD\nEND_PROGRAM\n"
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", "ld", source, false)
	file := filepath.Join(dir, "main.ld")
	for _, item := range []struct {
		mnemonic, args, reason string
		index                  int
	}{
		{"TIMX", "3, 17", "unavailable", 999},
		{"TIM", "3, 17", "execution condition", 0},
		{"TIM", "3, Gate", "bound WORD variable", 999},
		{"ANDLD", "", "standalone block", 999},
		{"MOV", "SourceWord, 7", "WORD operand", 999},
	} {
		t.Run(item.reason, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"source": source, "file": file, "op": map[string]any{
				"type": "insertCJ1", "rung": "timer", "index": item.index, "mnemonic": item.mnemonic, "args": item.args,
			}})
			if err != nil {
				t.Fatal(err)
			}
			reply, code := targetDiagramEdit("ld", raw)
			if code != 1 || !strings.Contains(fmt.Sprint(reply), item.reason) || strings.Contains(fmt.Sprint(reply), "edits:") {
				t.Fatalf("expected edit rejection mentioning %q, got %v", item.reason, reply)
			}
		})
	}

	// Explicit mnemonics from ST (and hand-edited graphical sources) also
	// enforce the selected mode at the compiler boundary.
	for _, mode := range []string{"bcd", "binary"} {
		correct, wrong := "TIM", "TIMX"
		if mode == "binary" {
			correct, wrong = wrong, correct
		}
		src := omronTestDecls + "CJ1_" + wrong + "(Gate, 0, 10);\nEND_PROGRAM\n"
		dir := makeOmronIECProject(t, codec.CJ1MCPU21, mode, "st", src, false)
		if _, err := loadOmronIEC(dir, ""); err == nil || !strings.Contains(err.Error(), wrong+" requires CJ1 timer/counter mode") {
			t.Fatalf("%s accepted %s instead of %s: %v", mode, wrong, correct, err)
		}
	}
}

func TestOmronTaskLSPDiagnostics(t *testing.T) {
	for _, example := range []struct {
		lang, body, anchor string
	}{
		{"ld", "LD\nRUNG timer (* Delay the signal *)\n  Gate { CJ1_TIM(1, 10) }\nEND_LD\n", "RUNG timer"},
		{"fbd", "FBD\n  CALL CJ1_TIM(Gate, 1, 10)\nEND_FBD\n", "CALL CJ1_TIM"},
		{"st", "CJ1_TIM(Gate, 1, 10);\n", "CJ1_TIM"},
	} {
		t.Run(example.lang, func(t *testing.T) {
			valid := omronTestDecls + example.body + "END_PROGRAM\n"
			dir := makeOmronIECProject(t, codec.CJ1MCPU21, "bcd", example.lang, valid, false)
			file := filepath.Join(dir, "main."+example.lang)
			uri := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(file), "/")}).String()
			var input, output bytes.Buffer
			send := func(method string, params any) {
				data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
				if err != nil {
					t.Fatal(err)
				}
				fmt.Fprintf(&input, "Content-Length: %d\r\n\r\n%s", len(data), data)
			}
			send("textDocument/didOpen", map[string]any{"textDocument": map[string]string{"uri": uri, "text": valid}})
			for i, source := range []string{strings.Replace(valid, "CJ1_TIM", "CJ1_TIMX", 1), valid} {
				send("textDocument/didChange", map[string]any{
					"textDocument":   map[string]any{"uri": uri, "version": i + 2},
					"contentChanges": []map[string]string{{"text": source}},
				})
			}
			if err := lsp.ServeWithChecker(&input, &output, checkOmronDocument); err != nil {
				t.Fatal(err)
			}
			var published [][]lsp.Diagnostic
			for _, frame := range strings.Split(output.String(), "Content-Length: ") {
				_, payload, ok := strings.Cut(frame, "\r\n\r\n")
				if !ok {
					continue
				}
				var message struct {
					Method string
					Params lsp.PublishDiagnosticsParams
				}
				if err := json.Unmarshal([]byte(payload), &message); err != nil {
					t.Fatal(err)
				}
				if message.Method == "textDocument/publishDiagnostics" && message.Params.URI == uri {
					published = append(published, message.Params.Diagnostics)
				}
			}
			if len(published) != 3 || len(published[0]) != 0 || len(published[2]) != 0 {
				t.Fatalf("valid buffer should be clean before and after the invalid edit: %+v", published)
			}
			wantLine := strings.Count(valid[:strings.Index(valid, example.anchor)], "\n")
			if bad := published[1]; len(bad) != 1 || bad[0].Source != "nautilus-cj1" ||
				bad[0].Range.Start.Line != wantLine || !strings.Contains(bad[0].Message, "TIMX requires CJ1 timer/counter mode binary") {
				t.Fatalf("expected mode diagnostic on line %d: %+v", wantLine+1, bad)
			}
		})
	}
}

func TestOmronIECWatchUsesCompiledTimerSlots(t *testing.T) {
	for _, mode := range []string{"bcd", "binary"} {
		t.Run(mode, func(t *testing.T) {
			raw := "TIM"
			if mode == "binary" {
				raw = "TIMX"
			}
			ld := omronTestDecls + "LD\nRUNG raw\n    Gate { CJ1_" + raw + "(0, 10) }\nRUNG delay\n    Gate Delay:TON(PT := T#1S) ( Lamp )\nEND_LD\nEND_PROGRAM\n"
			dir := makeOmronIECProject(t, codec.CJ1MCPU21, mode, "ld", ld, false)
			fbd := strings.Replace(omronTestDecls, "PROGRAM Main", "PROGRAM Second", 1) +
				"FBD\nDelay : TON(IN := Gate, PT := T#1S)\nFan := Delay.Q\nEND_FBD\nEND_PROGRAM\n"
			if err := os.WriteFile(filepath.Join(dir, "second.fbd"), []byte(fbd), 0600); err != nil {
				t.Fatal(err)
			}
			manifest := filepath.Join(dir, "nautilus.yaml")
			data, err := os.ReadFile(manifest)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, []byte("  - name: Second\n    program: second.fbd\n    scan: 20ms\n")...)
			if err := os.WriteFile(manifest, data, 0600); err != nil {
				t.Fatal(err)
			}
			build, err := loadOmronIEC(dir, "")
			if err != nil {
				t.Fatal(err)
			}
			for i, task := range build.image.ResourceBody.TaskBlock.Tasks {
				want := fmt.Sprintf("LD T%d", i+1)
				instruction, err := codec.EncodeInstruction(build.profile, il.Instruction{Mnemonic: "LD", Operands: []string{fmt.Sprintf("T%d", i+1)}})
				if err != nil || !slices.Contains(task.Code.Words, instruction[0]) {
					t.Fatalf("compiled task %d does not read %s: %v", i, want, err)
				}
			}
			model, err := loadOmronIECWatchBindings(os.DirFS(dir), "")
			if err != nil {
				t.Fatal(err)
			}
			var rows []omronWatchRow
			for _, row := range model.Rows {
				if row.Program != "" {
					rows = append(rows, row)
				}
			}
			if len(rows) != 3 {
				t.Fatalf("expected two TON flags and one native flag, got %+v", rows)
			}
			if row := rows[2]; row.Program != "main.ld" || row.Name != "__cj1_timer_0.Q" ||
				row.Address != "T0.Q" || row.Type != "BOOL" || row.Key == "" {
				t.Fatalf("wrong native timer completion flag: %+v", row)
			}
			for i, task := range []string{"main.ld", "second.fbd"} {
				row := rows[i]
				if row.Program != task || row.Name != "Delay.Q" || row.Address != fmt.Sprintf("T%d.Q", i+1) || row.Type != "BOOL" {
					t.Fatalf("wrong binding for %s: %+v", task, row)
				}
				if !slices.ContainsFunc(model.Bindings, func(b monitor.Binding) bool {
					return b.Name == row.Key && b.Address == row.Address && b.Type == "BOOL"
				}) {
					t.Fatalf("completion flag is absent from FINS requests: %+v", row)
				}
			}
			if err := os.Remove(filepath.Join(dir, "settings.json")); err != nil {
				t.Fatal(err)
			}
			model, err = loadOmronIECWatchBindings(os.DirFS(dir), "")
			if err != nil || len(model.Rows) != 6 {
				t.Fatalf("explicit watches should survive missing image settings: %+v, %v", model, err)
			}
		})
	}
}

func TestOmronIECWatchNativeTimerWithoutTON(t *testing.T) {
	dir := makeOmronIECProject(t, codec.CJ1MCPU21, "binary", "fbd",
		omronTestDecls+"FBD\nCALL CJ1_TIMX(Gate, 16#A, 10)\nEND_FBD\nEND_PROGRAM\n", false)
	model, err := loadOmronIECWatchBindings(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(model.Rows, func(row omronWatchRow) bool {
		return row.Program == "main.fbd" && row.Name == "__cj1_timer_10.Q" && row.Address == "T10.Q" && row.Key != ""
	}) {
		t.Fatal("missing native TIMX completion flag in a project without TON")
	}
}
