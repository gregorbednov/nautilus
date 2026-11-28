package nbhmi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/joyautomation/nautilus/internal/mimicdoc"
	"github.com/joyautomation/nautilus/internal/nbhmi/nbpanel"
)

const (
	mimicPanelWidth  = 800
	mimicPanelHeight = 480
)

type mimicScreen struct {
	Name      string
	Canvas    struct{ Width, Height float64 }
	Equipment []mimicEquipment
	Pipes     []mimicPipe
	Labels    []mimicLabel
	Links     []mimicLink
}

type mimicLabel struct {
	Text, Bind, Unit, Color string
	X, Y                    float64
	FontSize                float64
	Decimals                *int
}

type mimicLink struct {
	Label, To           string
	X, Y, Width, Height float64
}

type mimicEquipment struct {
	ID, Component, Label string
	X, Y, Width, Height  float64
	Behind               bool
	Props                json.RawMessage
	Bind                 map[string]string
	Ports                []mimicPort
}

type mimicPort struct {
	Name string
	X, Y float64
	Part string
}

type mimicAnchor struct {
	Equip, Port string
}

type mimicPipe struct {
	ID, Routing string
	Points      [][]float64
	From, To    *mimicAnchor
	Props       map[string]json.RawMessage
	Bind        map[string]string
}

type mimicLayout struct {
	width, height    float64
	scale, left, top float64
	viewport         bounds
}

// MimicExport contains the input paths and options for an NB10W export.
type MimicExport struct {
	Sources        []string
	Destination    string
	Bindings       string
	App            string
	StaticElements []string
}

type mimicExportContext struct {
	source   string
	routes   map[string]int
	static   map[string]bool
	report   *[]string
	viewport bounds
}

// ExportMimic writes a new NB10W project directory from one Nautilus mimic.
// Bindings is an optional JSON object mapping tag names to NB bit addresses.
func ExportMimic(source, bindings, destination string) error {
	_, err := ExportMimics(MimicExport{Sources: []string{source}, Bindings: bindings, Destination: destination})
	return err
}

// ExportMimics writes user screens in argument order. System screen IDs 1–9
// belong to the reference package, including its keyboard and dialogs.
func ExportMimics(opts MimicExport) ([]string, error) {
	if len(opts.Sources) == 0 || len(opts.Sources) > 32759 {
		return nil, fmt.Errorf("expected between 1 and 32759 screen sources")
	}
	bits, err := loadMimicBindings(opts.Bindings)
	if err != nil {
		return nil, err
	}
	routes := make(map[string]int, len(opts.Sources))
	seen := make(map[string]bool, len(opts.Sources))
	sourceRoutes := make([]string, len(opts.Sources))
	for i, source := range opts.Sources {
		base := filepath.Base(source)
		var route string
		switch {
		case len(base) > len(".mimic.json") && strings.HasSuffix(strings.ToLower(base), ".mimic.json"):
			route = "/" + mimicSourceName(source)
			if i == 0 {
				route = "/"
			}
		case base == "+page.svelte":
			route, err = svelteScreenRoute(opts.App, source)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("expected a *.mimic.json source or +page.svelte, got %q", source)
		}
		source = filepath.Clean(source)
		if _, exists := routes[route]; exists || seen[source] {
			return nil, fmt.Errorf("duplicate screen source or route %q", source)
		}
		routes[route], seen[source] = screenID(i), true
		sourceRoutes[i] = route
	}
	static := make(map[string]bool, len(opts.StaticElements))
	for _, selector := range opts.StaticElements {
		source, element, ok := strings.Cut(selector, "#")
		if !ok || source == "" || element == "" {
			return nil, fmt.Errorf("invalid static element %q: expected a source file and element ID", selector)
		}
		static[filepath.Clean(source)+"#"+element] = false
	}
	var report []string
	files := make(map[string][]byte)
	doc := document{Version: 1, Width: mimicPanelWidth, Height: mimicPanelHeight}
	for i, source := range opts.Sources {
		raw, err := os.ReadFile(source)
		if err != nil {
			return nil, err
		}
		ctx := mimicExportContext{source: filepath.Clean(source), routes: routes, static: static, report: &report}
		var screen window
		if filepath.Base(source) == "+page.svelte" {
			screen, err = convertSvelteScreen(raw, sourceRoutes[i], opts.App, bits, ctx, files)
		} else {
			screen, err = convertMimicScreen(raw, mimicSourceName(source), bits, ctx)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", source, err)
		}
		screen.ID = screenID(i)
		doc.Windows = append(doc.Windows, screen)
	}
	for _, selector := range sortedKeys(static) {
		if !static[selector] {
			return nil, fmt.Errorf("static element %q did not match a supported approximation", selector)
		}
	}
	doc.Name, doc.Title = doc.Windows[0].Name, doc.Windows[0].Name
	model, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	files[path.Join("hmi", ModelPath)] = append(model, '\n')
	return report, publish(opts.Destination, files)
}

func screenID(i int) int {
	if i == 0 {
		return 0
	}
	return i + 9
}

func mimicSourceName(source string) string {
	base := filepath.Base(source)
	return base[:len(base)-len(".mimic.json")]
}

func convertMimicScreen(raw []byte, title string, bits map[string]mimicTag, ctx mimicExportContext) (window, error) {
	raw, _, err := mimicdoc.ExpandUnits(raw)
	if err != nil {
		return window{}, err
	}
	var source mimicScreen
	if err := json.Unmarshal(raw, &source); err != nil {
		return window{}, err
	}
	w, h := source.Canvas.Width, source.Canvas.Height
	view := ctx.viewport
	if view == (bounds{}) {
		view = bounds{W: mimicPanelWidth, H: mimicPanelHeight}
	}
	k := min(float64(view.W)/w, float64(view.H)/h)
	if w <= 0 || h <= 0 || math.IsInf(k, 0) || w*k < 1 || h*k < 1 {
		return window{}, fmt.Errorf("expected positive canvas dimensions that fit the panel")
	}
	layout := mimicLayout{w, h, k, float64(view.X) + (float64(view.W)-w*k)/2, float64(view.Y) + (float64(view.H)-h*k)/2, view}
	if source.Name != "" {
		title = source.Name
	}
	screen := window{
		Name: title, Background: "#000000", Bounds: bounds{W: mimicPanelWidth, H: mimicPanelHeight},
	}
	var foreground []part
	equipment := make(map[string]mimicEquipment)
	for i, eq := range source.Equipment {
		if _, exists := equipment[eq.ID]; eq.ID == "" || exists {
			return window{}, fmt.Errorf("equipment %d: expected a unique nonempty id, got %q", i+1, eq.ID)
		}
		equipment[eq.ID] = eq
		parts, err := layout.equipment(eq, bits)
		if err != nil {
			return window{}, fmt.Errorf("equipment %q (%s): %w", eq.ID, eq.Component, err)
		}
		if eq.Behind {
			screen.Parts = append(screen.Parts, parts...)
		} else {
			foreground = append(foreground, parts...)
		}
	}
	pipes := make(map[string]bool, len(source.Pipes))
	for _, pipe := range source.Pipes {
		if pipe.ID == "" || pipes[pipe.ID] {
			return window{}, fmt.Errorf("expected a unique nonempty pipe ID, got %q", pipe.ID)
		}
		pipes[pipe.ID] = true
		if _, exists := ctx.static[ctx.source+"#"+pipe.ID]; exists {
			if _, conflict := equipment[pipe.ID]; conflict {
				return window{}, fmt.Errorf("static pipe identifier %q is also an equipment ID", pipe.ID)
			}
		}
		parts, err := layout.pipe(pipe, equipment, ctx)
		if err != nil {
			return window{}, fmt.Errorf("pipe %q: %w", pipe.ID, err)
		}
		screen.Parts = append(screen.Parts, parts...)
	}
	screen.Parts = append(screen.Parts, foreground...)
	for i, item := range source.Labels {
		parts, err := layout.label(item, bits)
		if err != nil {
			return window{}, fmt.Errorf("label %d (%q): %w", i+1, item.Text, err)
		}
		screen.Parts = append(screen.Parts, parts...)
	}
	for _, link := range source.Links {
		target, ok := ctx.routes[link.To]
		if !ok {
			return window{}, fmt.Errorf("link %q: destination %q was not exported", link.Label, link.To)
		}
		box, err := layout.box(mimicEquipment{X: link.X, Y: link.Y, Width: link.Width, Height: link.Height}, 120, 48)
		if err != nil {
			return window{}, fmt.Errorf("link %q: %w", link.Label, err)
		}
		caption, err := layout.buttonText(box, link.Label)
		if err != nil {
			return window{}, fmt.Errorf("link %q: %w", link.Label, err)
		}
		screen.Parts = append(screen.Parts, part{
			Kind: "Function Key", Function: "Change Frame", Name: link.Label, Bounds: box,
			Target: &target, LabelBox: &caption.Bounds, Labels: []label{*caption.Text},
		})
	}
	if len(screen.Parts) == 0 {
		return window{}, fmt.Errorf("mimic has no exportable screen elements")
	}
	return screen, nil
}

func (l mimicLayout) contains(x, y float64) bool {
	return x >= 0 && y >= 0 && x <= l.width && y <= l.height
}

func (l mimicLayout) pixel(x, y float64) point {
	return point{
		min(int(math.Round(l.left+x*l.scale)), l.viewport.X+l.viewport.W-1),
		min(int(math.Round(l.top+y*l.scale)), l.viewport.Y+l.viewport.H-1),
	}
}

func (l mimicLayout) box(e mimicEquipment, defaultWidth, defaultHeight float64) (bounds, error) {
	w, h := e.dimensions(defaultWidth, defaultHeight)
	if w <= 0 || h <= 0 || !l.contains(e.X, e.Y) || !l.contains(e.X+w, e.Y+h) {
		return bounds{}, fmt.Errorf("bounds are outside the canvas")
	}
	p := l.pixel(e.X, e.Y)
	right := int(math.Round(l.left + (e.X+w)*l.scale))
	bottom := int(math.Round(l.top + (e.Y+h)*l.scale))
	if right <= p.X || bottom <= p.Y {
		return bounds{}, fmt.Errorf("element is smaller than one panel pixel")
	}
	return bounds{X: p.X, Y: p.Y, W: right - p.X, H: bottom - p.Y}, nil
}

func (e mimicEquipment) dimensions(defaultWidth, defaultHeight float64) (float64, float64) {
	w, h := e.Width, e.Height
	if w == 0 {
		w = defaultWidth
	}
	if h == 0 {
		h = w * defaultHeight / defaultWidth
	}
	return w, h
}

func (l mimicLayout) fontSize() int {
	return int(math.Round(max(8, min(32, 14*l.scale))))
}

func (l mimicLayout) pipe(p mimicPipe, equipment map[string]mimicEquipment, ctx mimicExportContext) ([]part, error) {
	key := ctx.source + "#" + p.ID
	if len(p.Props) != 0 {
		return nil, fmt.Errorf("pipe properties are unsupported")
	}
	if len(p.Bind) != 0 {
		for _, prop := range sortedKeys(p.Bind) {
			if prop != "flowing" && prop != "rate" {
				return nil, fmt.Errorf("unsupported pipe binding %q", prop)
			}
		}
		if _, ok := ctx.static[key]; !ok {
			return nil, fmt.Errorf("pipe animation requires --static-element %q", key)
		}
		ctx.static[key] = true
		*ctx.report = append(*ctx.report, fmt.Sprintf("%s: pipe flow animation rendered as a static line", key))
	}
	vertices := make([][]float64, 0, len(p.Points)+2)
	for i, anchor := range []*mimicAnchor{p.From, p.To} {
		if anchor != nil {
			xy, err := anchoredMimicPoint(*anchor, equipment)
			if err != nil {
				return nil, err
			}
			vertices = append(vertices, xy)
		}
		if i == 0 {
			vertices = append(vertices, p.Points...)
		}
	}
	if len(vertices) < 2 {
		return nil, fmt.Errorf("expected at least two pipe points")
	}
	if p.Routing != "" && p.Routing != "direct" && p.Routing != "orthogonal" {
		return nil, fmt.Errorf("unsupported routing %q", p.Routing)
	}
	const stroke = 2
	points := make([]point, 0, len(vertices))
	for i, xy := range vertices {
		if len(xy) != 2 || !l.contains(xy[0], xy[1]) {
			return nil, fmt.Errorf("point %d must be an XY pair inside the canvas", i+1)
		}
		pixel := l.pixel(xy[0], xy[1])
		pixel.X = max(stroke, min(mimicPanelWidth-stroke, pixel.X))
		pixel.Y = max(stroke, min(mimicPanelHeight-stroke, pixel.Y))
		points = append(points, pixel)
	}
	if p.Routing == "orthogonal" {
		points = orthogonalMimicPoints(points)
	}
	var parts []part
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if a != b {
			parts = append(parts, part{Kind: "draw", Name: p.ID, Drawing: &drawing{
				Kind: "line", Bounds: bounds{X: a.X, Y: a.Y}, X2: b.X, Y2: b.Y,
				Stroke: "#9a9a9a", StrokeWidth: stroke,
			}})
		}
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("all pipe points coincide at panel resolution")
	}
	return parts, nil
}

func anchoredMimicPoint(anchor mimicAnchor, equipment map[string]mimicEquipment) ([]float64, error) {
	e, ok := equipment[anchor.Equip]
	if !ok {
		return nil, fmt.Errorf("missing equipment %q", anchor.Equip)
	}
	w, h := e.dimensions(120, 48)
	if e.Component == "Pump" {
		w, h = e.dimensions(120, 110)
		if e.Ports == nil {
			// The kit measures the suction and discharge ports on the
			// symbol's nozzles. Apply its pumpGeometry sizing here.
			k := min(w/120, h/110)
			switch anchor.Port {
			case "in":
				return []float64{e.X, e.Y + (h-110*k)/2 + 58*k}, nil
			case "out":
				return []float64{e.X + (w-120*k)/2 + 58*k, e.Y}, nil
			}
		}
	}
	for _, port := range e.Ports {
		if port.Name == anchor.Port {
			if port.Part != "" || port.X < 0 || port.X > 1 || port.Y < 0 || port.Y > 1 {
				return nil, fmt.Errorf("port %q on %q needs normalized coordinates on the equipment box", anchor.Port, e.ID)
			}
			return []float64{e.X + port.X*w, e.Y + port.Y*h}, nil
		}
	}
	return nil, fmt.Errorf("unknown port %q on equipment %q", anchor.Port, e.ID)
}

func (l mimicLayout) label(item mimicLabel, tags map[string]mimicTag) ([]part, error) {
	if item.Text == "" && item.Bind == "" {
		return nil, nil
	}
	if !l.contains(item.X, item.Y) {
		return nil, fmt.Errorf("position is outside the canvas")
	}
	font := l.fontSize()
	if item.FontSize != 0 {
		if scaled := math.Round(item.FontSize * l.scale); scaled >= 8 && scaled <= 64 {
			font = int(scaled)
		} else {
			return nil, fmt.Errorf("fontSize must scale to 8–64 panel pixels")
		}
	}
	p := l.pixel(item.X, item.Y)
	availableHeight := l.viewport.Y + l.viewport.H - p.Y
	if availableHeight < font {
		return nil, fmt.Errorf("too close to the bottom of the panel")
	}
	box := bounds{
		X: p.X, Y: p.Y, W: l.viewport.X + l.viewport.W - p.X, H: min(font+4, availableHeight),
	}
	color := item.Color
	if color == "" {
		color = "#ffffff"
	}
	if _, err := panelColor(color); err != nil {
		return nil, err
	}
	if item.Bind != "" {
		box.H = availableHeight
		return mimicNumberLabel(item, tags, box, font, color)
	}
	text := mimicText(item.Text, item.Text, box, font)
	text.Drawing.Text.Color = color
	return []part{text}, nil
}

func mimicNumberLabel(item mimicLabel, tags map[string]mimicTag, box bounds, font int, color string) ([]part, error) {
	if item.Bind != strings.TrimSpace(item.Bind) || strings.HasPrefix(item.Bind, "!") {
		return nil, fmt.Errorf("unsupported tag expression %q", item.Bind)
	}
	tag, ok := tags[item.Bind]
	if !ok {
		return nil, fmt.Errorf("tag %q needs an explicit NB word address in --bindings", item.Bind)
	}
	if tag.Area != "LW" || (tag.format != "i16" && tag.format != "u16") {
		return nil, fmt.Errorf("tag %q needs a one-word LW binding of type i16 or u16", item.Bind)
	}
	decimals := 1 // Mimic displays one decimal place by default.
	if item.Decimals != nil {
		decimals = *item.Decimals
	}
	if decimals != tag.decimals {
		return nil, fmt.Errorf("label decimal places must match tag %q (%d)", item.Bind, tag.decimals)
	}
	if strings.ContainsAny(item.Text+item.Unit, "\r\n\x00") {
		return nil, fmt.Errorf("a bound label needs a single-line caption and unit")
	}
	signed := tag.format == "i16"
	width, height := nbpanel.NumberDisplayExtent(font, decimals, signed)
	// These are separate NB objects, so leave space for the whole value to
	// change without moving the caption or unit.
	prefix := utf8.RuneCountInString(item.Text) * font
	suffix := utf8.RuneCountInString(item.Unit) * font
	gap := max(4, font/3)
	if prefix != 0 {
		prefix += gap
	}
	if suffix != 0 {
		suffix += gap
	}
	if prefix+width+suffix > box.W || height > box.H {
		return nil, fmt.Errorf("caption, number and unit need %d×%d available panel pixels", prefix+width+suffix, height)
	}
	format, low, high := "1", 0, 65535
	if signed {
		format, low, high = "0", -32768, 32767
	}
	parts := make([]part, 0, 3)
	if prefix != 0 {
		caption := mimicText(item.Text, item.Text, bounds{X: box.X, Y: box.Y, W: prefix - gap, H: height}, font)
		caption.Drawing.Text.Color = color
		parts = append(parts, caption)
	}
	parts = append(parts, part{
		Kind: "Number Display", Name: item.Bind, Read: &tag.register,
		Bounds:     bounds{X: box.X + prefix, Y: box.Y, W: width, H: height},
		Parameters: []int{low, high, decimals}, Labels: []label{{Size: font, Color: color}},
		Meta: map[string]string{"numberFormat": format},
	})
	if suffix != 0 {
		unit := mimicText(item.Unit, item.Unit, bounds{X: box.X + prefix + width + gap, Y: box.Y, W: suffix - gap, H: height}, font)
		unit.Drawing.Text.Color = color
		parts = append(parts, unit)
	}
	return parts, nil
}

func (l mimicLayout) buttonText(box bounds, text string) (drawing, error) {
	font := min(l.fontSize(), box.H-4)
	if font < 8 || box.W < 9 || strings.TrimSpace(text) == "" || strings.ContainsAny(text, "\r\n\x00") {
		return drawing{}, fmt.Errorf("expected a single-line caption and a box large enough for it")
	}
	return drawing{
		Bounds: bounds{X: 4, Y: (box.H - font) / 2, W: box.W - 8, H: font + 2},
		Text:   &label{Text: text, Size: font, Color: "#ffffff"},
	}, nil
}

// Match the Mimic orthogonal route: continue along the previous
// arrival axis, or start with the larger delta.
func orthogonalMimicPoints(points []point) []point {
	out := append(make([]point, 0, len(points)*2), points[0])
	var axisSet, horizontal bool
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if a.X != b.X && a.Y != b.Y {
			if !axisSet {
				horizontal = max(a.X-b.X, b.X-a.X) >= max(a.Y-b.Y, b.Y-a.Y)
			}
			corner := point{X: a.X, Y: b.Y}
			if horizontal {
				corner = point{X: b.X, Y: a.Y}
			}
			out = append(out, corner)
			horizontal, axisSet = !horizontal, true
		} else if a != b {
			horizontal, axisSet = a.Y == b.Y, true
		}
		out = append(out, b)
	}
	return out
}

func mimicText(name, text string, box bounds, font int) part {
	return part{Kind: "draw", Name: name, Drawing: &drawing{
		Kind: "text", Bounds: box, Text: &label{Text: text, Size: font, Color: "#ffffff"},
	}}
}

func decodeMimicProps(raw json.RawMessage, target any) error {
	if len(raw) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func (l mimicLayout) equipment(e mimicEquipment, bits map[string]mimicTag) ([]part, error) {
	switch e.Component {
	case "WriteToggle":
		var props struct {
			Tag, Label, OnColor, OffColor, ReadonlyReason string
			Value, Alarm, Invert, Readonly                bool
			Present                                       *bool
		}
		if err := decodeMimicProps(e.Props, &props); err != nil {
			return nil, err
		}
		if props.Alarm || props.Invert || props.Present != nil && !*props.Present {
			return nil, fmt.Errorf("alarm, inverted or absent toggles are unsupported")
		}
		readTag := e.Bind["value"]
		if len(e.Bind) != 1 || readTag == "" {
			return nil, fmt.Errorf("WriteToggle requires a direct bind.value tag")
		}
		if !props.Readonly && readTag != props.Tag {
			return nil, fmt.Errorf("WriteToggle requires the same tag in props.tag and bind.value")
		}
		bit, err := mimicBinding(bits, readTag, !props.Readonly)
		if err != nil {
			return nil, err
		}
		box, err := l.box(e, 120, 48)
		if err != nil {
			return nil, err
		}
		text := mimicCaption(props.Label, e.Label, e.ID)
		artwork, err := mimicStateArtwork(props.OffColor, props.OnColor)
		if err != nil {
			return nil, err
		}
		if props.Readonly {
			font := min(l.fontSize(), box.H)
			side := min(box.H, box.W/3)
			if font < 8 || side < 8 || box.W-side <= 4 {
				return nil, fmt.Errorf("read-only toggle is too small for an indicator and its caption")
			}
			return []part{
				{Kind: "Bit Lamp", Name: e.ID, Bounds: bounds{X: box.X, Y: box.Y, W: side, H: side}, Read: &bit, Assets: artwork},
				mimicText(e.ID+" label", text, bounds{X: box.X + side + 4, Y: box.Y, W: box.W - side - 4, H: box.H}, font),
			}, nil
		}
		caption, err := l.buttonText(box, text)
		if err != nil {
			return nil, err
		}
		return []part{{
			Kind: "Switch", Name: e.ID, Bounds: box, Mode: 2,
			Read: &bit, Write: &bit, LabelBox: &caption.Bounds, Labels: []label{*caption.Text},
			Assets: artwork,
		}}, nil
	case "Pump":
		var props struct {
			Label, Look string
			Running     bool
			SpeedPct    float64
		}
		if err := decodeMimicProps(e.Props, &props); err != nil {
			return nil, err
		}
		if len(e.Bind) > 1 || len(e.Bind) == 1 && e.Bind["running"] == "" {
			return nil, fmt.Errorf("Pump supports the running bit binding")
		}
		box, err := l.box(e, 120, 110)
		if err != nil {
			return nil, err
		}
		font := min(l.fontSize(), box.H/2)
		if font < 8 {
			return nil, fmt.Errorf("pump is too small for a label at panel resolution")
		}
		marker := min(box.W, box.H-font-4)
		markerBox := bounds{X: box.X, Y: box.Y, W: marker, H: marker}
		indicator := part{Kind: "draw", Name: e.ID, Drawing: &drawing{
			Kind: "rect", Bounds: markerBox, Fill: "#5b5b5b",
		}}
		if tag := e.Bind["running"]; tag != "" {
			bit, err := mimicBinding(bits, tag, false)
			if err != nil {
				return nil, err
			}
			indicator = part{Kind: "Bit Lamp", Name: e.ID, Bounds: markerBox, Read: &bit}
		} else if props.Running {
			indicator.Drawing.Fill = "#00b060"
		}
		caption := mimicCaption(props.Label, e.Label, e.ID)
		text := mimicText(e.ID+" label", caption, bounds{X: box.X, Y: box.Y + marker + 2, W: box.W, H: font + 2}, font)
		return []part{indicator, text}, nil
	case "SetpointGroup":
		return l.setpoints(e, bits)
	default:
		return nil, fmt.Errorf("component cannot be exported to NB")
	}
}

func mimicCaption(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

type mimicTag struct {
	register
	format, access string
	decimals       int
}

var mimicAddress = regexp.MustCompile(`^(LB|LW|CIO|DM)([0-9]+)(?:\.([0-9]{1,2}))?$`)

func loadMimicBindings(filename string) (map[string]mimicTag, error) {
	if filename == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	var addresses map[string]json.RawMessage
	if err := json.Unmarshal(raw, &addresses); err != nil || addresses == nil {
		return nil, fmt.Errorf("%s: expected a JSON object mapping tags to NB addresses", filename)
	}
	bits := make(map[string]mimicTag, len(addresses))
	for _, tag := range sortedKeys(addresses) {
		binding, err := decodeMimicBinding(addresses[tag])
		if err != nil {
			return nil, fmt.Errorf("%s: tag %q: %w", filename, tag, err)
		}
		bits[tag] = binding
	}
	return bits, nil
}

func decodeMimicBinding(raw json.RawMessage) (mimicTag, error) {
	var spec struct {
		Address, Type, Access string
		Decimals              int
	}
	if len(raw) != 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &spec.Address); err != nil {
			return mimicTag{}, err
		}
		spec.Type, spec.Access = "bool", "readwrite"
	} else if err := decodeMimicProps(raw, &spec); err != nil {
		return mimicTag{}, err
	}
	if spec.Access == "" {
		spec.Access = "read"
	}
	if spec.Access != "read" && spec.Access != "readwrite" {
		return mimicTag{}, fmt.Errorf("expected access read or readwrite, got %q", spec.Access)
	}
	addr := strings.ToUpper(strings.TrimSpace(spec.Address))
	match := mimicAddress.FindStringSubmatch(addr)
	if len(match) != 4 {
		return mimicTag{}, fmt.Errorf("invalid NB address %q", spec.Address)
	}
	area, bitText := match[1], match[3]
	index, err := strconv.Atoi(match[2])
	if err != nil {
		return mimicTag{}, fmt.Errorf("invalid NB address %q", spec.Address)
	}
	count := 1
	if spec.Type == "bool" {
		if spec.Decimals != 0 {
			return mimicTag{}, fmt.Errorf("bool bindings cannot have decimal places")
		}
		if area == "LB" && bitText == "" && index < nbpanel.LocalBitLimit {
			return mimicTag{register{Key: fmt.Sprintf("LB%d", index), Area: area, Index: index, Count: count}, spec.Type, spec.Access, spec.Decimals}, nil
		}
		if area == "CIO" && bitText != "" && index < nbpanel.CIOBitLimit/16 {
			bit, _ := strconv.Atoi(bitText)
			if bit < 16 {
				return mimicTag{register{Key: cioBitTag(index, bit), Area: area, Index: index*16 + bit, Count: count}, spec.Type, spec.Access, spec.Decimals}, nil
			}
		}
		return mimicTag{}, fmt.Errorf("expected an LB or CIO bit address, got %q", spec.Address)
	}
	switch spec.Type {
	case "i16", "u16":
	case "i32", "u32":
		count = 2
	default:
		return mimicTag{}, fmt.Errorf("unsupported NB tag type %q", spec.Type)
	}
	if spec.Decimals < 0 || spec.Decimals > 3 {
		return mimicTag{}, fmt.Errorf("expected 0–3 fixed decimal places")
	}
	limits := map[string]int{"LW": nbpanel.LocalWordLimit, "CIO": nbpanel.CIOBitLimit / 16, "DM": 32768}
	// Compare before adding the word count so oversized address strings
	// cannot wrap an int into the valid address range.
	if bitText != "" || limits[area] < count || index > limits[area]-count {
		return mimicTag{}, fmt.Errorf("expected a valid NB word range for %s, got %q", spec.Type, spec.Address)
	}
	return mimicTag{register{Key: fmt.Sprintf("%s%d", area, index), Area: area, Index: index, Count: count}, spec.Type, spec.Access, spec.Decimals}, nil
}

func mimicBinding(bits map[string]mimicTag, tag string, write bool) (register, error) {
	if tag != strings.TrimSpace(tag) || strings.HasPrefix(tag, "!") {
		return register{}, fmt.Errorf("unsupported tag expression %q", tag)
	}
	bit, ok := bits[tag]
	if !ok {
		return register{}, fmt.Errorf("tag %q needs an explicit NB bit address in --bindings", tag)
	}
	if bit.format != "bool" {
		return register{}, fmt.Errorf("tag %q needs a bool binding", tag)
	}
	if write && bit.access != "readwrite" {
		return register{}, fmt.Errorf("tag %q needs readwrite access", tag)
	}
	return bit.register, nil
}
