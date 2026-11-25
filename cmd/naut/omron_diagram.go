package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/diagram"
	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
)

func targetDiagramGraph(lang, source, file string) (any, error) {
	model, err := diagram.Graph(lang, source, file)
	if err != nil {
		return nil, err
	}
	dir := lsp.OmronProject(file)
	if dir == "" {
		return model, nil
	}
	profile, err := omronIECProfile(dir)
	if err != nil {
		return nil, err
	}
	forms, err := editorOmronForms(profile)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	fields["omronInstructions"] = forms
	return fields, nil
}

func targetDiagramEdit(lang string, request []byte) (any, int) {
	var req struct {
		Source string `json:"source"`
		File   string `json:"file"`
		Op     struct {
			Type     string `json:"type"`
			Mnemonic string `json:"mnemonic"`
			Args     string `json:"args"`
			Rung     string `json:"rung"`
			Path     []int  `json:"path"`
			Index    int    `json:"index"`
			Node     string `json:"node"`
		} `json:"op"`
	}
	if json.Unmarshal(request, &req) != nil || req.Op.Type != "insertCJ1" && req.Op.Type != "setCJ1Args" {
		return diagram.Edit(lang, request)
	}
	refuse := func(err error) (any, int) {
		return map[string]string{"error": req.Op.Mnemonic + ": " + err.Error()}, 1
	}
	dir := lsp.OmronProject(req.File)
	if dir == "" {
		return refuse(fmt.Errorf("select a project with dialect omron and target.omron"))
	}
	profile, err := omronIECProfile(dir)
	if err != nil {
		return refuse(err)
	}
	forms, err := codec.InstructionForms(profile)
	if err != nil {
		return refuse(err)
	}
	var form codec.InstructionForm
	for _, candidate := range forms {
		if strings.EqualFold(candidate.Mnemonic, req.Op.Mnemonic) {
			form = candidate
			break
		}
	}
	if form.Mnemonic == "" {
		return refuse(fmt.Errorf("instruction is unavailable for %s in %s mode", profile.Model, profile.TimerCounterMode))
	}
	if form.Call == "" {
		return refuse(fmt.Errorf("cannot insert a %s instruction as a standalone block in %s", form.Context, strings.ToUpper(lang)))
	}
	// An argument field must supply operands of this call only. Parse a
	// complete statement before handing it to the generic structural edit.
	expr := form.Call + "(" + req.Op.Args + ")"
	p, err := st.Parse("PROGRAM Native\n" + expr + ";\nEND_PROGRAM")
	if err != nil || len(p.Statements) != 1 {
		return refuse(fmt.Errorf("expected a single call with valid operands"))
	}
	call, ok := p.Statements[0].(*st.CallStmt)
	if !ok || call.Call.Name != form.Call {
		return refuse(fmt.Errorf("expected %s operands", form.Mnemonic))
	}
	var op any
	switch lang {
	case "ld":
		if req.Op.Type == "setCJ1Args" {
			op = ld.EditOp{Type: "setArgs", Kind: "native", Fn: form.Call, Args: req.Op.Args, Rung: req.Op.Rung, Path: req.Op.Path}
		} else {
			op = ld.EditOp{Type: "insert", Kind: "native", Fn: form.Call, Args: req.Op.Args, Rung: req.Op.Rung, Path: req.Op.Path, Index: req.Op.Index}
		}
	case "fbd":
		if req.Op.Type == "setCJ1Args" {
			return refuse(fmt.Errorf("FBD operands are edited on their input pins"))
		}
		op = fbd.EditOp{Type: "insertStatement", Node: req.Op.Node, Text: "CALL " + expr}
	default:
		return refuse(fmt.Errorf("unsupported diagram language %q", lang))
	}
	encoded, err := json.Marshal(map[string]any{"source": req.Source, "file": req.File, "op": op})
	if err != nil {
		return refuse(err)
	}
	out, code := diagram.Edit(lang, encoded)
	if code != 0 {
		return out, code
	}
	var edits []ld.TextEdit
	switch value := out.(map[string]any)["edits"].(type) {
	case []ld.TextEdit:
		edits = value
	case []fbd.TextEdit:
		for _, edit := range value {
			edits = append(edits, ld.TextEdit(edit))
		}
	}
	source := applyCJ1DiagramEdits(req.Source, edits)
	file, err := filepath.Abs(req.File)
	if err != nil {
		return refuse(err)
	}
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return refuse(err)
	}
	recipe, err := readOmronIECRecipeWithBuffer(dir, "", filepath.ToSlash(rel), source)
	if err != nil {
		return refuse(err)
	}
	if _, err := compiler.CompileIECImage(recipe.profile, recipe.tasks, recipe.library, recipe.bindings, recipe.settings); err != nil {
		return refuse(err)
	}
	return out, 0
}

func applyCJ1DiagramEdits(source string, edits []ld.TextEdit) string {
	starts := []int{0}
	for i, c := range source {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	sort.Slice(edits, func(i, j int) bool {
		a, b := edits[i], edits[j]
		return a.Line > b.Line || a.Line == b.Line && a.Col > b.Col
	})
	for _, edit := range edits {
		start := starts[edit.Line-1] + edit.Col - 1
		end := starts[edit.EndLine-1] + edit.EndCol - 1
		source = source[:start] + edit.NewText + source[end:]
	}
	return source
}
