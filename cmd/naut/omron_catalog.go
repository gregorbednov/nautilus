package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"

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

func omronCatalog(args []string) error {
	f := flag.NewFlagSet("omron catalog", flag.ContinueOnError)
	model := f.String("model", codec.CJ1MCPU21, "CJ1 CPU model")
	mode := f.String("timer-mode", "", "bcd, binary, or both when unspecified")
	if err := f.Parse(args); err != nil {
		return err
	}
	profile := codec.Profile{Model: *model, TimerCounterMode: codec.TimerCounterMode(*mode)}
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
