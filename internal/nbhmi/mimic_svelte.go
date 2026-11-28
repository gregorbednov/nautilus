package nbhmi

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/nbhmi/nbpanel"
)

var exportRoute = regexp.MustCompile(`^/(?:[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*)?$`)

func svelteScreenRoute(app, source string) (string, error) {
	if app == "" {
		return "", fmt.Errorf("%s: Svelte pages require --app", source)
	}
	routes, err := filepath.Abs(filepath.Join(app, "src", "routes"))
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(filepath.Dir(source))
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(routes, dir)
	if err != nil {
		return "", err
	}
	route := "/"
	if rel != "." {
		route += filepath.ToSlash(rel)
	}
	if !exportRoute.MatchString(route) {
		return "", fmt.Errorf("%s: expected a static page inside the app's src/routes directory", source)
	}
	return route, nil
}

type svelteFragment struct{ Nodes []svelteNode }

type svelteNode struct {
	Type, Name, Data string
	Start            int
	Attributes       []svelteAttribute
	Fragment         svelteFragment
}

type svelteAttribute struct {
	Type, Name string
	Value      json.RawMessage
}

type svelteImport struct {
	Type       string
	Source     struct{ Value string }
	Specifiers []struct {
		Type     string
		Local    struct{ Name string }
		Imported struct{ Name string }
	}
}

func (n svelteNode) attribute(name string) json.RawMessage {
	for _, attr := range n.Attributes {
		if attr.Type == "Attribute" && attr.Name == name {
			return attr.Value
		}
	}
	return nil
}

func svelteLiteral(raw json.RawMessage) (string, bool) {
	var terms []struct{ Type, Data string }
	if json.Unmarshal(raw, &terms) == nil && len(terms) == 1 && terms[0].Type == "Text" {
		return terms[0].Data, true
	}
	return "", false
}

func svelteIdentifier(raw json.RawMessage) string {
	var term struct {
		Type       string
		Expression struct{ Type, Name string }
	}
	if json.Unmarshal(raw, &term) == nil && term.Type == "ExpressionTag" && term.Expression.Type == "Identifier" {
		return term.Expression.Name
	}
	return ""
}

func meaningfulSvelteNodes(fragment svelteFragment) []svelteNode {
	var result []svelteNode
	for _, n := range fragment.Nodes {
		if n.Type != "Comment" && (n.Type != "Text" || strings.TrimSpace(n.Data) != "") {
			result = append(result, n)
		}
	}
	return result
}

func svelteNodeError(raw []byte, n svelteNode, err error) error {
	line, offset := 1, n.Start
	for _, r := range string(raw) {
		if offset <= 0 {
			break
		}
		if r == '\n' {
			line++
		}
		offset--
		if r > 0xffff {
			offset-- // Svelte indexes UTF-16 code units.
		}
	}
	return fmt.Errorf("line %d: %w", line, err)
}

func convertSvelteScreen(raw []byte, route, app string, bits map[string]mimicTag, ctx mimicExportContext, files map[string][]byte) (window, error) {
	tree, err := hmibuild.ParseSvelte(string(raw), ctx.source)
	if err != nil {
		return window{}, err
	}
	var ast struct {
		Fragment svelteFragment
		Instance struct{ Content struct{ Body []svelteImport } }
	}
	if err := json.Unmarshal(tree, &ast); err != nil {
		return window{}, err
	}
	var root *svelteNode
	for _, node := range ast.Fragment.Nodes {
		if node.Type == "RegularElement" && len(node.attribute("data-nb-screen")) != 0 {
			if root != nil {
				return window{}, fmt.Errorf("expected exactly one top-level data-nb-screen element")
			}
			root = &node
		}
	}
	if root == nil {
		return window{}, fmt.Errorf("missing top-level data-nb-screen element")
	}
	imports, mimics := make(map[string]string), make(map[string]bool)
	for _, item := range ast.Instance.Content.Body {
		if item.Type != "ImportDeclaration" {
			continue
		}
		for _, spec := range item.Specifiers {
			if spec.Type == "ImportDefaultSpecifier" && strings.HasSuffix(item.Source.Value, ".mimic.json") {
				imports[spec.Local.Name] = item.Source.Value
			}
			if spec.Type == "ImportSpecifier" && spec.Imported.Name == "Mimic" && item.Source.Value == "@joyautomation/nautilus-hmi" {
				mimics[spec.Local.Name] = true
			}
		}
	}
	view := bounds{W: mimicPanelWidth, H: mimicPanelHeight}
	rawTitle := root.attribute("data-nb-screen")
	title, literal := svelteLiteral(rawTitle)
	if !literal && string(rawTitle) != "true" {
		return window{}, svelteNodeError(raw, *root, fmt.Errorf("data-nb-screen must be bare or contain a literal title"))
	}
	if title == "" {
		title = route
	}
	screen := window{Name: title, Background: "#000000", Bounds: view}
	for _, block := range meaningfulSvelteNodes(root.Fragment) {
		box, err := sveltePanelBox(block)
		if err != nil {
			return window{}, svelteNodeError(raw, block, err)
		}
		children := meaningfulSvelteNodes(block.Fragment)
		if len(children) != 1 {
			return window{}, svelteNodeError(raw, block, fmt.Errorf("expected exactly one element inside data-nb-box"))
		}
		node := children[0]
		var parts []part
		if node.Type == "Component" && mimics[node.Name] {
			parts, err = svelteMimic(node, box, app, imports, bits, ctx)
		} else {
			parts, err = sveltePanelElement(node, box, app, ctx.routes, files)
		}
		if err != nil {
			return window{}, svelteNodeError(raw, node, err)
		}
		screen.Parts = append(screen.Parts, parts...)
	}
	if len(screen.Parts) == 0 {
		return window{}, fmt.Errorf("data-nb-screen has no exportable elements")
	}
	return screen, nil
}

func sveltePanelBox(node svelteNode) (bounds, error) {
	for _, attr := range node.Attributes {
		if attr.Type != "Attribute" || strings.HasPrefix(strings.ToLower(attr.Name), "on") || attr.Name == "hidden" {
			return bounds{}, fmt.Errorf("unsupported wrapper attribute %q", attr.Name)
		}
	}
	value, ok := svelteLiteral(node.attribute("data-nb-box"))
	fields := strings.Split(value, ",")
	if node.Type != "RegularElement" || !ok || len(fields) != 4 {
		return bounds{}, fmt.Errorf("expected a wrapper with literal data-nb-box=\"x,y,w,h\"")
	}
	var xywh [4]int
	for i, field := range fields {
		v, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil || v < 0 || v > mimicPanelWidth {
			return bounds{}, fmt.Errorf("invalid panel box %q", value)
		}
		xywh[i] = v
	}
	x, y, w, h := xywh[0], xywh[1], xywh[2], xywh[3]
	if w == 0 || h == 0 || x+w > mimicPanelWidth || y+h > mimicPanelHeight {
		return bounds{}, fmt.Errorf("panel box %q is outside 800×480", value)
	}
	return bounds{X: x, Y: y, W: w, H: h}, nil
}

func svelteMimic(node svelteNode, box bounds, app string, imports map[string]string, bits map[string]mimicTag, ctx mimicExportContext) ([]part, error) {
	for _, attr := range node.Attributes {
		if attr.Type != "Attribute" || attr.Name != "doc" && (attr.Name != "tags" || svelteIdentifier(attr.Value) == "") {
			return nil, fmt.Errorf("unsupported Mimic attribute %q in NB export", attr.Name)
		}
	}
	source := imports[svelteIdentifier(node.attribute("doc"))]
	if !strings.HasPrefix(source, "./") && !strings.HasPrefix(source, "../") {
		return nil, fmt.Errorf("Mimic doc must be a relative *.mimic.json import")
	}
	filename := filepath.Join(filepath.Dir(ctx.source), filepath.FromSlash(source))
	input, err := readSvelteProjectFile(filepath.Dir(filepath.Clean(app)), filename)
	if err != nil {
		return nil, err
	}
	ctx.viewport, ctx.source = box, filename
	screen, err := convertMimicScreen(input, mimicSourceName(filename), bits, ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	for _, p := range screen.Parts {
		if p.Write != nil {
			return nil, fmt.Errorf("Mimic %q contains a write control without a verified Svelte write adapter", source)
		}
	}
	return screen.Parts, nil
}

func sveltePanelElement(node svelteNode, box bounds, app string, routes map[string]int, files map[string][]byte) ([]part, error) {
	if node.Type != "RegularElement" {
		return nil, fmt.Errorf("unsupported Svelte element %q (%s)", node.Name, node.Type)
	}
	for _, attr := range node.Attributes {
		if attr.Type != "Attribute" || strings.HasPrefix(strings.ToLower(attr.Name), "on") {
			return nil, fmt.Errorf("unsupported attribute %q in NB export", attr.Name)
		}
	}
	if node.Name == "img" {
		if len(node.attribute("srcset")) != 0 {
			return nil, fmt.Errorf("srcset cannot be represented as one panel image")
		}
		src, ok := svelteLiteral(node.attribute("src"))
		rel := strings.TrimPrefix(src, "/")
		if !ok || !strings.HasPrefix(src, "/") || !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\?#") {
			return nil, fmt.Errorf("expected a literal image path under the app's static directory")
		}
		static := filepath.Join(app, "static")
		image, err := readSvelteProjectFile(static, filepath.Join(static, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		if _, err := nbpanel.NewBitmap(image, box.X, box.Y, box.W, box.H); err != nil {
			return nil, fmt.Errorf("%s: %w", src, err)
		}
		files[path.Join("hmi", "static", rel)] = image
		return []part{{Kind: "draw", Name: src, Drawing: &drawing{Kind: "image", Bounds: box, Image: src}}}, nil
	}
	switch node.Name {
	case "a", "p", "span", "h1", "h2", "h3", "div":
	default:
		return nil, fmt.Errorf("unsupported HTML element %q", node.Name)
	}
	children := meaningfulSvelteNodes(node.Fragment)
	if len(children) != 1 || children[0].Type != "Text" {
		return nil, fmt.Errorf("expected a literal text node in %q", node.Name)
	}
	text := strings.TrimSpace(children[0].Data)
	layout := mimicLayout{scale: 1}
	if node.Name == "a" {
		href, literal := svelteLiteral(node.attribute("href"))
		id, ok := routes[href]
		if !literal || !ok {
			return nil, fmt.Errorf("link must name an exported page, got %q", href)
		}
		caption, err := layout.buttonText(box, text)
		if err != nil {
			return nil, err
		}
		return []part{{
			Kind: "Function Key", Function: "Change Frame", Name: text, Bounds: box,
			Target: &id, LabelBox: &caption.Bounds, Labels: []label{*caption.Text},
		}}, nil
	}
	font := min(layout.fontSize(), box.H)
	if raw := node.attribute("data-nb-font-size"); raw != nil {
		size, ok := svelteLiteral(raw)
		value, err := strconv.Atoi(size)
		if !ok || err != nil || value < 8 || value > 64 || value > box.H {
			return nil, fmt.Errorf("data-nb-font-size must be an integer in 8–64 that fits the box")
		}
		font = value
	}
	if font < 8 {
		return nil, fmt.Errorf("text box is too small")
	}
	p := mimicText(text, text, box, font)
	if raw := node.attribute("data-nb-color"); raw != nil {
		color, ok := svelteLiteral(raw)
		if _, err := panelColor(color); !ok || err != nil {
			return nil, fmt.Errorf("data-nb-color must be a literal #RRGGBB color")
		}
		p.Drawing.Text.Color = color
	}
	return []part{p}, nil
}

func readSvelteProjectFile(dir, filename string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(dir, filename)
	if err != nil || !fs.ValidPath(filepath.ToSlash(rel)) {
		return nil, fmt.Errorf("asset %q is outside %q", filename, dir)
	}
	return fs.ReadFile(root.FS(), filepath.ToSlash(rel))
}
