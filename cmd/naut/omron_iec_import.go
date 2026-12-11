package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
	"github.com/joyautomation/nautilus/omron/cxp"
	"gopkg.in/yaml.v3"
)

type omronIECImportReport struct {
	SchemaVersion         int      `json:"schemaVersion"`
	Source                string   `json:"source"`
	Converted             []string `json:"converted"`
	Blocking              []string `json:"blocking"`
	SavedPlacementChecked bool     `json:"savedPlacementChecked"`
}

func omronImportIEC(args []string) error {
	flags := flag.NewFlagSet("omron import-iec", flag.ContinueOnError)
	model := flags.String("model", "", "CJ1 CPU model")
	timer := flags.String("timer-mode", "", "bcd or binary")
	settingsFile := flags.String("settings", "", "explicit image settings file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 || *settingsFile == "" {
		return errors.New("import-iec needs -model, -timer-mode, -settings, a CXP/CXT file and a new directory")
	}
	target := &project.OmronTarget{Model: *model, TimerCounterMode: *timer, Settings: "settings.json", ImportReport: "import-report.json", Bindings: map[string]string{}}
	cfg := &project.TargetConfig{Omron: target}
	for _, problem := range cfg.Problems() {
		return fmt.Errorf("%s: %s", problem.Path, problem.Message)
	}
	raw, err := readOmronFile(flags.Arg(0))
	if err != nil {
		return err
	}
	doc, err := cxp.Read(raw)
	if err != nil {
		return err
	}
	settingsData, err := readOmronFile(*settingsFile)
	if err != nil {
		return err
	}
	settings, err := parseOmronImageSettings(settingsData)
	if err != nil {
		return err
	}
	profile := codec.Profile{Model: *model, TimerCounterMode: codec.TimerCounterMode(*timer)}
	extension := strings.ToLower(filepath.Ext(flags.Arg(0)))
	if extension != ".cxp" && extension != ".cxt" {
		return errors.New("source extension must be .cxp or .cxt")
	}
	doc.Encoding = "utf-8"
	normalized, err := doc.MarshalCXT()
	if err != nil {
		return err
	}
	report := omronIECImportReport{SchemaVersion: 1, Source: "original" + extension, Converted: []string{}, Blocking: []string{}}
	files := map[string][]byte{report.Source: raw, "settings.json": settingsData}
	if extension != ".cxt" {
		files["reference.cxt"] = normalized
	}
	resource := "Resource[0]"
	doc.Walk(func(path string, field cxp.Field) {
		if strings.HasPrefix(path, "Resource[") && !strings.Contains(path, ".") && path != resource {
			report.Blocking = append(report.Blocking, path+": additional resources require manual conversion")
		}
	})
	definitions, err := doc.SourceForFBDefinitions(resource)
	if err != nil {
		report.Blocking = append(report.Blocking, err.Error())
	}
	_, placementErr := compiler.CompileCXPFBInstances(profile, doc, resource)
	if placementErr != nil {
		report.Blocking = append(report.Blocking, placementErr.Error())
	} else {
		report.SavedPlacementChecked = true
	}
	for _, definition := range definitions {
		report.Blocking = append(report.Blocking, definition.Path+": native FB definition requires manual conversion")
	}

	manifest := omronIECManifest{Name: "Omron import", Dialect: "omron", Target: cfg}
	tasks, err := doc.SourceForTasks(resource)
	if err != nil {
		report.Blocking = append(report.Blocking, err.Error())
	}
	var programs []compiler.IECTask
	var want [][]uint32
	for i, task := range tasks {
		file := fmt.Sprintf("task%02d.st", i)
		if task.Number != 256+i || task.OperationStart != 1 {
			report.Blocking = append(report.Blocking, task.Path+": task IDs or startup options require manual conversion")
		}
		source, bindings, err := convertOmronTask(doc, task, i)
		if err != nil {
			report.Blocking = append(report.Blocking, err.Error())
			continue
		}
		original, err := compiler.CompileCXPProgramBody(profile, doc, task.Path)
		if err != nil {
			report.Blocking = append(report.Blocking, err.Error())
			continue
		}
		parsed, err := st.Parse(source)
		if err != nil {
			return fmt.Errorf("%s: %w", task.Path, err)
		}
		programs = append(programs, compiler.IECTask{Path: file, Program: parsed})
		want = append(want, original.Words)
		maps.Copy(target.Bindings, bindings)
		files[file] = []byte(source)
		report.Converted = append(report.Converted, file)
		manifest.Tasks = append(manifest.Tasks, omronIECTaskManifest{Name: task.Name, Program: file, Scan: "10ms"})
	}
	if len(report.Blocking) == 0 {
		image, err := compiler.CompileIECImage(profile, programs, nil, target.Bindings, settings)
		if err != nil {
			report.Blocking = append(report.Blocking, err.Error())
		} else {
			for i, task := range image.ResourceBody.TaskBlock.Tasks {
				if !slices.Equal(task.Code.Words, want[i]) {
					report.Blocking = append(report.Blocking, programs[i].Path+": regenerated task instructions differ from original")
				}
			}
		}
	}
	manifestData, err := yaml.Marshal(manifest)
	if err != nil {
		return err
	}
	reportData, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	files[target.ImportReport] = append(reportData, '\n')
	dir := flags.Arg(1)
	if err := writeOmronWorkspace(dir, files, manifestData); err != nil {
		return err
	}
	fmt.Println(filepath.Join(dir, target.ImportReport))
	return nil
}

func convertOmronTask(doc *cxp.Document, task *cxp.TaskSource, index int) (string, map[string]string, error) {
	program, err := doc.SourceForProgram(task.Path)
	if err != nil {
		return "", nil, err
	}
	tables, err := doc.SymbolsForProgram(task.Path)
	if err != nil {
		return "", nil, err
	}
	named := map[string]string{}
	for _, table := range [][]cxp.Symbol{tables.Globals, tables.Locals} {
		for _, symbol := range table {
			if symbol.Name != "" {
				named[symbol.Name] = symbol.Address
			}
		}
	}
	bindings := map[string]string{}
	names := map[string]string{}
	var declarations, statements bytes.Buffer
	operand := func(text, kind string) (string, error) {
		address := text
		if named[text] != "" {
			address = named[text]
		}
		var err error
		if kind == "WORD" {
			_, err = codec.ParseWordAddress(address)
		} else {
			_, err = codec.ParseBitAddress(address)
		}
		if err != nil {
			return "", err
		}
		key := kind + ":" + address
		if name := names[key]; name != "" {
			return name, nil
		}
		name := fmt.Sprintf("Task%02dTag%d", index, len(names)+1)
		names[key], bindings[name] = name, address
		fmt.Fprintf(&declarations, "    %s : %s;\n", name, kind)
		return name, nil
	}
	var condition func([]ld.Element) (string, error)
	condition = func(elements []ld.Element) (string, error) {
		var parts []string
		for _, element := range elements {
			switch element.Kind {
			case "contact":
				name, err := operand(element.Ref, "BOOL")
				if err != nil {
					return "", err
				}
				if element.Neg {
					name = "NOT " + name
				}
				parts = append(parts, name)
			case "branch":
				var legs []string
				for _, leg := range element.Legs {
					expr, err := condition(leg)
					if err != nil {
						return "", err
					}
					legs = append(legs, expr)
				}
				parts = append(parts, "("+strings.Join(legs, " OR ")+")")
			default:
				return "", errors.New("unsupported condition")
			}
		}
		if len(parts) == 0 {
			return "", errors.New("empty condition")
		}
		return strings.Join(parts, " AND "), nil
	}
	for _, section := range program.Sections {
		for _, rung := range section.Rungs {
			if len(rung.Instructions) == 0 && len(rung.Graphic) == 0 {
				continue
			}
			rows, err := omronLadderRung(doc, task.Path, rung)
			if err != nil {
				return "", nil, fmt.Errorf("%s line %d: %w", rung.Path, rung.Line, err)
			}
			for _, row := range rows {
				elements := row.Elements
				if len(elements) > 0 && elements[len(elements)-1].Kind == "fn" {
					f := elements[len(elements)-1]
					if f.Fn == "END" || f.Fn == "END(001)" {
						continue
					}
					op := strings.Fields(f.Text)
					if f.Fn == "MOV" || f.Fn == "MOV(021)" {
						guard, e := condition(elements[:len(elements)-1])
						if e != nil {
							return "", nil, fmt.Errorf("%s line %d: %w", rung.Path, rung.Line, e)
						}
						var a string
						if strings.HasPrefix(op[1], "#") || strings.HasPrefix(op[1], "&") {
							literal, err := codec.ParseLiteral16(op[1])
							if err != nil {
								return "", nil, fmt.Errorf("%s line %d: %w", rung.Path, rung.Line, err)
							}
							a = fmt.Sprintf("16#%04X", literal.Value)
							if literal.Decimal {
								a = fmt.Sprint(literal.Value)
							}
						} else {
							a, e = operand(op[1], "WORD")
							if e != nil {
								return "", nil, fmt.Errorf("%s line %d: %w", rung.Path, rung.Line, e)
							}
						}
						b, e := operand(op[2], "WORD")
						if e != nil {
							return "", nil, fmt.Errorf("%s line %d: %w", rung.Path, rung.Line, e)
						}
						fmt.Fprintf(&statements, "    IF %s THEN %s := %s; END_IF;\n", guard, b, a)
						continue
					}
				}
				guard, e := condition(elements)
				if e != nil || len(row.Coils) != 1 {
					return "", nil, fmt.Errorf("%s line %d: manual conversion required", rung.Path, rung.Line)
				}
				coil := row.Coils[0]
				name, e := operand(coil.Ref, "BOOL")
				if e != nil {
					return "", nil, fmt.Errorf("%s line %d: %w", rung.Path, rung.Line, e)
				}
				switch coil.Mode {
				case "":
					fmt.Fprintf(&statements, "    %s := %s;\n", name, guard)
				case "S":
					fmt.Fprintf(&statements, "    IF %s THEN %s := TRUE; END_IF;\n", guard, name)
				case "R":
					fmt.Fprintf(&statements, "    IF %s THEN %s := FALSE; END_IF;\n", guard, name)
				default:
					return "", nil, fmt.Errorf("%s line %d: unsupported coil", rung.Path, rung.Line)
				}
			}
		}
	}
	return fmt.Sprintf("PROGRAM %s\nVAR\n%sEND_VAR\n%sEND_PROGRAM\n", task.Name, declarations.String(), statements.String()), bindings, nil
}
