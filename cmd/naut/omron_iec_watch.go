package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
)

func omronIECWatchBindings(args []string) error {
	if len(args) != 1 {
		return errors.New("watch-bindings requires a Nautilus YAML manifest")
	}
	model, err := loadOmronIECWatchBindings(os.DirFS(filepath.Dir(args[0])), filepath.Base(args[0]))
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(model)
}

// Explicit live reads use the saved declarations and bindings. Compiler-
// allocated instance slots require the image settings and a valid build.
func loadOmronIECWatchBindings(root fs.FS, manifest string) (*omronWatchModel, error) {
	m, err := readOmronIECManifest(root, manifest)
	if err != nil {
		return nil, err
	}
	bindings := map[string]string{}
	for _, name := range sortedNames(m.Target.Omron.Bindings) {
		key := strings.ToUpper(name)
		if _, exists := bindings[key]; exists {
			return nil, fmt.Errorf("duplicate Omron binding %q", name)
		}
		bindings[key] = m.Target.Omron.Bindings[name]
	}

	libraries, err := stproject.Libraries(root, nil)
	if err != nil {
		return nil, err
	}
	var prelude []string
	for _, library := range libraries {
		prelude = append(prelude, library.ST)
	}
	model := &omronWatchModel{Endpoint: m.Target.Omron.Endpoint}
	watch := newOmronWatchBindings(model)
	declared := map[string]string{}
	var hasTimer bool
	for _, task := range m.Tasks {
		raw, err := fs.ReadFile(root, task.Program)
		if err != nil {
			return nil, err
		}
		source, _, err := transpileOmronIEC(task.Program, string(raw), prelude)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", task.Program, err)
		}
		p, err := st.Parse(source)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", task.Program, err)
		}
		model.Programs = append(model.Programs, task.Program)
		for _, statement := range p.Statements {
			_, native := compiler.NativeIECTimerSlot(statement)
			hasTimer = hasTimer || native
		}
		for _, block := range p.VarBlocks {
			for _, v := range block.Variables {
				hasTimer = hasTimer || strings.EqualFold(v.Datatype, "TON")
				key := strings.ToUpper(v.Name)
				address, bound := bindings[key]
				if !bound {
					continue
				}
				typ := strings.ToUpper(v.Datatype)
				if previous, exists := declared[key]; exists {
					if previous != typ {
						return nil, fmt.Errorf("%s: conflicting types for Omron binding %s", task.Program, v.Name)
					}
					continue
				}
				declared[key] = typ
				switch typ {
				case "BOOL":
					bit, err := codec.ParseBitAddress(address)
					if err != nil {
						return nil, fmt.Errorf("%s: binding %s: %w", task.Program, v.Name, err)
					}
					address = omronWatchBitAddress(bit.String())
				case "WORD":
					if _, err := codec.ParseWordAddress(address); err != nil {
						return nil, fmt.Errorf("%s: binding %s: %w", task.Program, v.Name, err)
					}
				default:
					return nil, fmt.Errorf("%s: binding %s has unsupported type %s", task.Program, v.Name, typ)
				}
				watch.add(omronWatchRow{Name: v.Name, Address: address, Type: typ}, typ, false)
			}
		}
	}
	if hasTimer {
		// Explicit bindings remain usable when the saved source cannot build.
		// An uncompiled timer has no reliable slot to read.
		if recipe, err := readOmronIECRecipeFS(root, manifest, "", ""); err == nil {
			image, err := compiler.CompileIECImage(recipe.profile, recipe.tasks, recipe.library, recipe.bindings, recipe.settings)
			if err == nil {
				for _, timer := range image.IECTimerBindings() {
					name := timer.Instance
					if name == "" {
						name = fmt.Sprintf("__cj1_timer_%d", timer.Slot)
					}
					watch.add(omronWatchRow{
						Name: name + ".Q", Program: timer.Program,
						Address: fmt.Sprintf("T%d.Q", timer.Slot), Type: "BOOL",
					}, "BOOL", false)
				}
			}
		}
	}
	if len(model.Bindings) == 0 {
		return nil, errors.New("the Omron project has no declared BOOL or WORD tags with readable bindings")
	}
	return model, nil
}
