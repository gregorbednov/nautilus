package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/lsp"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
)

type omronIECRecipe struct {
	endpoint     string
	profile      codec.Profile
	settings     compiler.N1ImageSettings
	settingsData []byte
	sourceHash   string
	tasks        []compiler.IECTask
	library      []*st.FunctionBlockDecl
	bindings     map[string]string
}

type omronIECBuild struct {
	*omronIECRecipe
	image *compiler.N1Image
}

func readOmronIECManifest(root fs.FS, manifest string) (*project.Manifest, error) {
	m, err := project.ReadManifest(root, manifest)
	if err != nil {
		return nil, err
	}
	return m, validateOmronIECManifest(m)
}

func validateOmronIECManifest(m *project.Manifest) error {
	if m.Target == nil || m.Target.Omron == nil || !strings.EqualFold(m.Dialect, "omron") {
		return errors.New("CJ1 IEC projects require dialect omron and target.omron")
	}
	for _, problem := range m.Target.Problems() {
		return fmt.Errorf("%s: %s", problem.Path, problem.Message)
	}
	return nil
}

func loadOmronIEC(dir, manifest string) (*omronIECBuild, error) {
	recipe, err := readOmronIECRecipe(dir, manifest)
	if err != nil {
		return nil, err
	}
	image, err := compiler.CompileIECImage(recipe.profile, recipe.tasks, recipe.library, recipe.bindings, recipe.settings)
	if err != nil {
		return nil, err
	}
	return &omronIECBuild{omronIECRecipe: recipe, image: image}, nil
}

func readOmronIECRecipe(dir, manifest string) (*omronIECRecipe, error) {
	return readOmronIECRecipeWithBuffer(dir, manifest, "", "")
}

func readOmronIECRecipeWithBuffer(dir, manifest, file, source string) (*omronIECRecipe, error) {
	return readOmronIECRecipeFS(os.DirFS(dir), manifest, file, source)
}

func readOmronIECRecipeFS(root fs.FS, manifest, file, source string) (*omronIECRecipe, error) {
	m, err := readOmronIECManifest(root, manifest)
	if err != nil {
		return nil, err
	}
	target := m.Target.Omron
	if target.ImportReport != "" {
		data, err := fs.ReadFile(root, target.ImportReport)
		if err != nil {
			return nil, err
		}
		var report omronIECImportReport
		if err := json.Unmarshal(data, &report); err != nil {
			return nil, err
		}
		if report.SchemaVersion != 1 || len(report.Blocking) != 0 {
			return nil, fmt.Errorf("%s: import requires review: %s", target.ImportReport, strings.Join(report.Blocking, "; "))
		}
	}
	settingsData, err := fs.ReadFile(root, target.Settings)
	if err != nil {
		return nil, err
	}
	settings, err := parseOmronImageSettings(settingsData)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", target.Settings, err)
	}
	if len(m.Tasks) == 0 || len(m.Tasks) > 32 {
		return nil, errors.New("CJ1 requires one to 32 tasks in the manifest")
	}
	profile := codec.Profile{Model: target.Model, TimerCounterMode: codec.TimerCounterMode(target.TimerCounterMode)}
	hash := sha256.New()
	for _, key := range sortedNames(target.Bindings) {
		fmt.Fprintf(hash, "%q=%q\n", key, target.Bindings[key])
	}
	libs, err := stproject.Libraries(root, nil)
	if err != nil {
		return nil, err
	}
	var declarations []*st.FunctionBlockDecl
	var libraries []string
	for _, library := range libs {
		p, err := st.Parse(library.ST)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", library.Path, err)
		}
		if len(p.TypeDecls)+len(p.FuncDecls)+len(p.GlobalConsts)+len(p.VarBlocks)+len(p.Statements) != 0 {
			return nil, fmt.Errorf("%s: CJ1 libraries currently support FUNCTION_BLOCK declarations", library.Path)
		}
		declarations = append(declarations, p.FBDecls...)
		libraries = append(libraries, library.ST)
		fmt.Fprintf(hash, "%q=%q\n", library.Path, library.ST)
	}
	var tasks []compiler.IECTask
	var foundBuffer bool
	for _, t := range m.Tasks {
		if t.DtTag != "" {
			return nil, fmt.Errorf("%s: dt-tag is unavailable for CJ1 cyclic tasks", t.Program)
		}
		path := t.Program
		var data []byte
		if file != "" && filepath.ToSlash(filepath.Clean(path)) == file {
			data = []byte(source)
			foundBuffer = true
		} else {
			data, err = fs.ReadFile(root, path)
			if err != nil {
				return nil, err
			}
		}
		fmt.Fprintf(hash, "%q=%q\n", path, data)
		src, mapLine, err := transpileOmronIEC(path, string(data), libraries)
		if err != nil {
			return nil, &omronIECTaskParseError{path, fmt.Errorf("%s: %w", path, err)}
		}
		program, err := st.Parse(src)
		if err != nil {
			if pos, ok := st.ParseErrorPos(err); ok {
				return nil, &omronIECTaskParseError{path, fmt.Errorf("%s:%d:%d: %v", path, mapLine(pos.Line), pos.Col, err)}
			}
			return nil, &omronIECTaskParseError{path, fmt.Errorf("%s: %w", path, err)}
		}
		tasks = append(tasks, compiler.IECTask{Path: path, Program: program, SourceLine: mapLine})
	}
	if file != "" && !foundBuffer {
		return nil, fmt.Errorf("%s is not a cyclic task in the CJ1 project", file)
	}
	return &omronIECRecipe{endpoint: target.Endpoint, profile: profile, settings: settings, settingsData: settingsData,
		sourceHash: fmt.Sprintf("%x", hash.Sum(nil)), tasks: tasks, library: declarations, bindings: target.Bindings}, nil
}

// checkOmronDocument uses the same recipe and compiler as Build for
// diagnostics on an unsaved cyclic task. The LSP still owns symbols and
// syntax recovery, and library documents keep their ordinary analysis.
func checkOmronDocument(file, source string) (*lsp.DocumentFinding, bool) {
	dir := lsp.OmronProject(file)
	if dir == "" {
		return nil, false
	}
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return nil, false
	}
	rel = filepath.ToSlash(rel)
	manifest, err := readOmronIECManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, false // manifest diagnostics are published separately
	}
	cyclic := false
	for _, task := range manifest.Tasks {
		if filepath.ToSlash(filepath.Clean(task.Program)) == rel {
			cyclic = true
			break
		}
	}
	if !cyclic {
		return nil, false
	}
	recipe, err := readOmronIECRecipeWithBuffer(dir, "", rel, source)
	var parseError *omronIECTaskParseError
	if errors.As(err, &parseError) {
		// The editor already maps syntax errors for its own buffer. Keep a
		// syntax failure on another task from marking this one.
		return nil, filepath.ToSlash(filepath.Clean(parseError.file)) != rel
	}
	if err == nil {
		_, err = compiler.CompileIECImage(recipe.profile, recipe.tasks, recipe.library, recipe.bindings, recipe.settings)
	}
	if err == nil {
		return nil, true
	}
	var diagnostic *compiler.Error
	if errors.As(err, &diagnostic) && diagnostic.Rung != "" {
		if filepath.ToSlash(filepath.Clean(diagnostic.Rung)) != rel {
			return nil, true
		}
		return &lsp.DocumentFinding{Line: max(1, diagnostic.Line), Code: diagnostic.Code, Source: "nautilus-cj1", Message: diagnostic.Message}, true
	}
	return &lsp.DocumentFinding{Line: 1, Source: "nautilus-cj1", Message: err.Error()}, true
}

type omronIECTaskParseError struct {
	file string
	error
}

func (e *omronIECTaskParseError) Unwrap() error { return e.error }

func transpileOmronIEC(file, src string, libraries []string) (string, func(int) int, error) {
	line := func(n int) int { return n }
	compose := func(lines []int) {
		previous := line
		line = func(n int) int {
			if n < 1 || n > len(lines) {
				return previous(n)
			}
			return previous(lines[n-1])
		}
	}
	var err error
	var lines []int
	switch strings.ToLower(filepath.Ext(file)) {
	case ".ld":
		src, lines, err = ld.TranspileWithLines(src, libraries...)
		if err != nil {
			return "", nil, err
		}
		compose(lines)
		fallthrough
	case ".fbd":
		src, lines, err = fbd.TranspileWithLines(src)
		if err != nil {
			return "", nil, err
		}
		compose(lines)
	case ".st":
	default:
		return "", nil, errors.New("CJ1 tasks must use LD, FBD or ST")
	}
	return src, line, nil
}

func checkOmronIEC(paths []string, manifest string) int {
	dir, ok := manifestDir(paths, manifest)
	if !ok && manifest == "" {
		for _, file := range paths {
			if dir = lsp.OmronProject(file); dir != "" {
				ok = true
				break
			}
		}
	}
	if !ok {
		fmt.Fprintln(os.Stderr, "naut check: target omron requires a project directory")
		return 2
	}
	_, err := loadOmronIEC(dir, manifest)
	if err == nil {
		return 0
	}
	var diagnostic *compiler.Error
	if errors.As(err, &diagnostic) {
		fmt.Fprintf(os.Stderr, "%s:%d:1: %s\n", filepath.Join(dir, diagnostic.Rung), diagnostic.Line, diagnostic.Message)
	} else {
		fmt.Fprintf(os.Stderr, "%s: %v\n", dir, err)
	}
	return 1
}
