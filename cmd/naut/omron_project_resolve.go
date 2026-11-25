package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
)

// omronResolveProject identifies which editor resource uses CJ1 without
// compiling the project or consulting a controller.
func omronResolveProject(args []string) error {
	if len(args) != 1 {
		return errors.New("resolve-project requires a file or directory")
	}
	location, err := filepath.Abs(args[0])
	if err != nil {
		return err
	}
	info, err := os.Stat(location)
	if err != nil {
		return err
	}
	dir := location
	if !info.IsDir() {
		dir = filepath.Dir(location)
	}
	result := struct {
		Directory string `json:"directory,omitempty"`
	}{}
	for {
		if _, err := os.Stat(filepath.Join(dir, project.ManifestName)); err == nil {
			m, err := project.ReadManifest(os.DirFS(dir), "")
			if err != nil {
				return err
			}
			if (m.Target != nil && m.Target.Omron != nil) || strings.EqualFold(m.Dialect, "omron") {
				if err := validateOmronIECManifest(m); err != nil {
					return err
				}
				result.Directory = dir
			}
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err := os.Stat(filepath.Join(dir, "cj1.json")); err == nil {
			result.Directory = dir
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		parent := filepath.Dir(dir)
		if info.IsDir() || parent == dir {
			break
		}
		dir = parent
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
