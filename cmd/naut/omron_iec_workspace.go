package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/joyautomation/nautilus/internal/project"
	"gopkg.in/yaml.v3"
)

type omronIECManifest struct {
	Name    string                 `yaml:"name"`
	Dialect string                 `yaml:"dialect"`
	Target  *project.TargetConfig  `yaml:"target"`
	Tasks   []omronIECTaskManifest `yaml:"tasks"`
}

type omronIECTaskManifest struct {
	Name    string `yaml:"name"`
	Program string `yaml:"program"`
	Scan    string `yaml:"scan"`
}

func newOmronIECProject(dir, model, mode, language string) error {
	program := "PROGRAM Main\nVAR\n    InputBit : BOOL;\n    OutputBit : BOOL;\nEND_VAR\n"
	switch language {
	case "st":
		program += "OutputBit := InputBit;\n"
	case "ld":
		program += "LD\n  RUNG copy\n    InputBit ( OutputBit )\nEND_LD\n"
	case "fbd":
		program += "FBD\n  OutputBit := InputBit\nEND_FBD\n"
	default:
		return fmt.Errorf("unsupported IEC starter language %q", language)
	}
	program += "END_PROGRAM\n"
	filename := "main." + language
	target := &project.OmronTarget{Model: model, TimerCounterMode: mode, Settings: "settings.json", Bindings: map[string]string{"InputBit": "W0.00", "OutputBit": "W0.01"}}
	manifest := omronIECManifest{Name: filepath.Base(dir), Dialect: "omron", Target: &project.TargetConfig{Omron: target},
		Tasks: []omronIECTaskManifest{{Name: "Main", Program: filename, Scan: "10ms"}}}
	data, err := yaml.Marshal(manifest)
	if err != nil {
		return err
	}
	return writeOmronWorkspace(dir, map[string][]byte{filename: []byte(program), "settings.json": omronStarterSettings}, data)
}

// Write the manifest last so another process cannot build an incomplete copy.
func writeOmronWorkspace(dir string, files map[string][]byte, manifest []byte) error {
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	var written []string
	for _, name := range append(sortedNames(files), project.ManifestName) {
		path := filepath.Join(dir, name)
		data := files[name]
		if name == project.ManifestName {
			data = manifest
		}
		if err := writeNewOmronFile(path, data); err != nil {
			for _, previous := range written {
				_ = os.Remove(previous)
			}
			_ = os.Remove(dir)
			return err
		}
		written = append(written, path)
	}
	return nil
}
