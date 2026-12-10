package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/omron/codec"
)

func omronCommandProfile(dir string) (codec.Profile, error) {
	if dir == "" {
		return codec.Profile{}, errors.New("select a CJ1 project with an explicit CPU and timer/counter mode")
	}
	p, err := readOmronProject(dir)
	if err == nil {
		return codec.Profile{Model: p.Model, TimerCounterMode: codec.TimerCounterMode(p.TimerMode)}, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return codec.Profile{}, err
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return codec.Profile{}, err
	}
	if m.Target == nil || m.Target.Omron == nil {
		return codec.Profile{}, errors.New("select a project with target.omron")
	}
	o := m.Target.Omron
	return codec.Profile{Model: o.Model, TimerCounterMode: codec.TimerCounterMode(o.TimerCounterMode)}, nil
}

func omronIECProfile(dir string) (codec.Profile, error) {
	m, err := readOmronIECManifest(os.DirFS(dir), "")
	if err != nil {
		return codec.Profile{}, err
	}
	target := m.Target.Omron
	return codec.Profile{Model: target.Model, TimerCounterMode: codec.TimerCounterMode(target.TimerCounterMode)}, nil
}

// The picker can explain a known spelling from the other timer mode when
// searched for directly. The default list and aliases use the active mode.
func editorOmronForms(profile codec.Profile) ([]codec.InstructionForm, error) {
	mode := profile.TimerCounterMode
	profile.TimerCounterMode = ""
	forms, err := codec.InstructionForms(profile)
	if err != nil {
		return nil, err
	}
	for i := range forms {
		form := &forms[i]
		if form.Mode != "" && mode != "" && form.Mode != mode {
			form.Unavailable = fmt.Sprintf("%s requires %s mode", form.Mnemonic, form.Mode)
		}
	}
	return forms, nil
}

func omronCatalog(args []string) error {
	f := flag.NewFlagSet("omron catalog", flag.ContinueOnError)
	model := f.String("model", codec.CJ1MCPU21, "CJ1 CPU model")
	file := f.String("iec-file", "", "resolve the CJ1 profile from an IEC source file")
	mode := f.String("timer-mode", "", "bcd, binary, or both when unspecified")
	if err := f.Parse(args); err != nil {
		return err
	}
	profile := codec.Profile{Model: *model, TimerCounterMode: codec.TimerCounterMode(*mode)}
	if *file != "" {
		if f.NArg() != 0 {
			return errors.New("use either -iec-file or a project directory")
		}
		dir := lsp.OmronProject(*file)
		if dir == "" {
			return json.NewEncoder(os.Stdout).Encode([]codec.InstructionForm{})
		}
		var err error
		profile, err = omronIECProfile(dir)
		if err != nil {
			return err
		}
	}
	switch f.NArg() {
	case 0:
	case 1:
		var err error
		profile, err = omronCommandProfile(f.Arg(0))
		if err != nil {
			return err
		}
	default:
		return errors.New("catalog accepts at most one project directory")
	}
	forms, err := codec.InstructionForms(profile)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(forms)
}
