package compiler

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/cxp"
)

// IECTask is a typed IEC program after the common graphical frontends have
// lowered to ST. SourceLine maps generated ST positions to editor positions.
type IECTask struct {
	Path       string
	Program    *st.Program
	SourceLine func(int) int
}

// IECTimerBinding identifies a compiled timer completion flag. Instance is
// empty for native instructions with an explicit slot.
type IECTimerBinding struct {
	Program  string
	Instance string
	Slot     int
}

type iecTaskCompiler struct {
	profile      codec.Profile
	task         IECTask
	addresses    map[string]string
	types        map[string]string
	instances    map[string]*FBInstance
	definitions  map[string]*cxp.FBDefinitionSource
	timers       map[string]*iecTimer
	pending      []Rung
	body         Body
	calls        []FBCallLink
	nativeTimers []IECTimerBinding
}

var iecTaskName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,23}$`)

// CompileIECImage uses the same native instruction and record encoders and N1
// linker as CXT. The source adapter validates every consumed IEC form.
func CompileIECImage(profile codec.Profile, tasks []IECTask, library []*st.FunctionBlockDecl, addresses map[string]string, settings N1ImageSettings) (*N1Image, error) {
	if err := validateImageSettings(profile, settings); err != nil {
		return nil, err
	}
	if len(tasks) == 0 || len(tasks) > 32 {
		return nil, fmt.Errorf("%w: CJ1 requires one to 32 cyclic tasks", ErrStructure)
	}
	bindings := make(map[string]string, len(addresses))
	for name, address := range addresses {
		key := strings.ToUpper(name)
		if _, duplicate := bindings[key]; duplicate || address == "" || strings.ContainsAny(address, " \t\r\n") {
			return nil, fmt.Errorf("%w: invalid or duplicated binding %q", ErrStructure, name)
		}
		bindings[key] = address
	}
	const resource = "Resource[0]"
	sources := make([]*cxp.TaskSource, len(tasks))
	byPath := make(map[string]int, len(tasks))
	names := map[string]bool{}
	for i, task := range tasks {
		if task.Program == nil || task.Program.TopKeyword != "PROGRAM" || !iecTaskName.MatchString(task.Program.Name) ||
			names[strings.ToUpper(task.Program.Name)] || task.Path == "" {
			return nil, fmt.Errorf("%w: invalid CJ1 cyclic program in %s", ErrStructure, task.Path)
		}
		if _, exists := byPath[task.Path]; exists {
			return nil, fmt.Errorf("%w: duplicate source path %s", ErrStructure, task.Path)
		}
		names[strings.ToUpper(task.Program.Name)] = true
		sources[i] = &cxp.TaskSource{Path: task.Path, Name: task.Program.Name, Number: 256 + i, OperationStart: 1}
		byPath[task.Path] = i
	}
	planner, err := planIECFBs(profile, resource, tasks, library, settings)
	if err != nil {
		return nil, err
	}
	timers, err := planIECTimers(tasks, bindings, settings, planner.byTask)
	if err != nil {
		return nil, err
	}
	body := &ResourceBody{FBPrefix: planner.prefix, TaskConfiguration: makeTaskConfiguration(resource, sources), Calls: []FBCallLink{}}
	var nativeTimers []IECTimerBinding
	body.TaskBlock, err = makeTaskBlock(resource, sources, func(source *cxp.TaskSource) (*TaskRecord, error) {
		task := tasks[byPath[source.Path]]
		c := iecTaskCompiler{profile: profile, task: task, addresses: bindings, types: map[string]string{},
			instances: planner.byTask[source.Path], definitions: planner.sources, timers: timers[source.Path]}
		if err := c.compile(); err != nil {
			return nil, err
		}
		body.Calls = append(body.Calls, c.calls...)
		nativeTimers = append(nativeTimers, c.nativeTimers...)
		return makeTaskRecord(source, &c.body)
	})
	if err != nil {
		return nil, err
	}
	body.InstanceOffsetWords = planner.prefix.InstanceOffsetWords
	body.TaskDirectoryOffsetWords = len(planner.prefix.Words)
	body.Words = append(append([]uint32{}, planner.prefix.Words...), body.TaskBlock.Words...)
	image, err := linkImage(profile, body, settings)
	if err != nil {
		return nil, err
	}
	for _, task := range tasks {
		for _, timer := range timers[task.Path] {
			if timer.called {
				image.iecTimers = append(image.iecTimers, IECTimerBinding{task.Path, timer.name, timer.slot})
			}
		}
	}
	sort.Slice(image.iecTimers, func(i, j int) bool { return image.iecTimers[i].Slot < image.iecTimers[j].Slot })
	image.iecTimers = append(image.iecTimers, nativeTimers...)
	return image, nil
}

func (c *iecTaskCompiler) problem(line int, message string) error {
	return failure(Diagnostic{Rung: c.task.Path, Line: c.line(line)}, "iec-cj1", message, ErrStructure)
}

func (c *iecTaskCompiler) line(line int) int {
	if c.task.SourceLine != nil && line > 0 {
		return c.task.SourceLine(line)
	}
	return line
}

func (c *iecTaskCompiler) compile() error {
	p := c.task.Program
	if len(p.TypeDecls)+len(p.FuncDecls)+len(p.FBDecls)+len(p.GlobalConsts) != 0 {
		return c.problem(1, "use bound scalar variables and declare the FB definitions in a project library")
	}
	for _, block := range p.VarBlocks {
		if block.Constant || block.Retain || (block.Kind != "VAR" && block.Kind != "VAR_GLOBAL" && block.Kind != "VAR_EXTERNAL") {
			return c.problem(1, "unsupported CJ1 program declaration section")
		}
		for _, v := range block.Variables {
			key := strings.ToUpper(v.Name)
			if v.Initial != nil || c.types[key] != "" {
				return c.problem(v.Pos.Line, "unsupported initializer or duplicate declaration: "+v.Name)
			}
			if c.instances[key] != nil {
				c.types[key] = "FB"
				continue
			}
			typ := strings.ToUpper(v.Datatype)
			switch typ {
			case "BOOL":
				if _, err := codec.ParseBitAddress(c.addresses[key]); err != nil {
					return c.problem(v.Pos.Line, "provide a CJ1 bit binding for "+v.Name)
				}
			case "TON":
				if c.timers[key] == nil || block.Kind != "VAR" {
					return c.problem(v.Pos.Line, "CJ1 TON requires a program-local VAR instance")
				}
			case "WORD":
				if _, err := codec.ParseWordAddress(c.addresses[key]); err != nil {
					return c.problem(v.Pos.Line, "provide a CJ1 word binding for "+v.Name)
				}
			default:
				return c.problem(v.Pos.Line, "unsupported CJ1 declaration type: "+v.Datatype)
			}
			c.types[key] = typ
		}
	}
	for index := 0; index < len(p.Statements); index++ {
		statement := p.Statements[index]
		if call, ok := statement.(*st.CallStmt); ok && index+1 < len(p.Statements) {
			if output, ok := p.Statements[index+1].(*st.AssignStmt); ok {
				if combined := c.wiredFBCall(call, output); combined != nil {
					statement = combined
					index++
				}
			}
		}
		if err := c.statement(statement); err != nil {
			return err
		}
	}
	if err := c.flush(); err != nil {
		return err
	}
	return c.body.finishProgram(c.profile, c.task.Path)
}

func (c *iecTaskCompiler) add(line int, instructions ...string) {
	rung := Rung{Path: c.task.Path}
	for _, ins := range instructions {
		rung.Lines = append(rung.Lines, Line{Number: c.line(line), Text: ins})
	}
	c.pending = append(c.pending, rung)
}

func (c *iecTaskCompiler) append(body *Body) error {
	offset := len(c.body.Words)
	if offset+len(body.Words) > MaxInstructions {
		return ErrSourceLimit
	}
	c.body.Words = append(c.body.Words, body.Words...)
	for _, span := range body.Spans {
		span.OffsetWords += offset
		c.body.Spans = append(c.body.Spans, span)
	}
	for _, span := range body.Generated {
		span.OffsetWords += offset
		c.body.Generated = append(c.body.Generated, span)
	}
	c.body.MaxLogicDepth = max(c.body.MaxLogicDepth, body.MaxLogicDepth)
	c.body.HasEnd = body.HasEnd
	return nil
}

func (c *iecTaskCompiler) flush() error {
	if len(c.pending) == 0 {
		return nil
	}
	body, err := CompileRungs(c.profile, c.pending)
	if err != nil {
		return err
	}
	c.pending = nil
	return c.append(body)
}

func (c *iecTaskCompiler) statement(statement st.Statement) error {
	switch statement := statement.(type) {
	case *st.AssignStmt:
		return c.assignment(statement, nil)
	case *st.IfStmt:
		if len(statement.Else)+len(statement.ElsIfs) == 0 && len(statement.Then) == 1 {
			if assign, ok := statement.Then[0].(*st.AssignStmt); ok {
				return c.assignment(assign, statement.Condition)
			}
		}
	case *st.CallStmt:
		if c.instances[strings.ToUpper(statement.Call.Name)] != nil {
			return c.callFB(statement)
		}
		if timer := c.timers[strings.ToUpper(statement.Call.Name)]; timer != nil {
			return c.callIECTimer(statement, timer)
		}
		return c.nativeCall(statement)
	}
	return c.problem(iecLine(statement), "statement outside the qualified CJ1 IEC subset")
}

func (c *iecTaskCompiler) operand(expr st.Expression, kind string, literal bool) (string, error) {
	if id, ok := expr.(*st.IdentExpr); ok {
		key := strings.ToUpper(id.Name)
		if c.types[key] == kind {
			return c.addresses[key], nil
		}
		return "", c.problem(id.Pos.Line, "expected a bound "+kind+" variable: "+id.Name)
	}
	if n, ok := expr.(*st.NumberLit); ok && kind == "WORD" && literal {
		value, err := strconv.ParseUint(strings.ReplaceAll(n.Value, "_", ""), n.Base, 16)
		if err == nil {
			if n.Base == 16 {
				return fmt.Sprintf("#%04X", value), nil
			}
			return "&" + strconv.FormatUint(value, 10), nil
		}
	}
	return "", c.problem(iecLine(expr), "expected a "+kind+" operand")
}

func (c *iecTaskCompiler) condition(expr st.Expression) ([]string, error) {
	switch e := expr.(type) {
	case *st.BoolLit:
		return c.constantCondition(e.Value, e.Pos.Line)
	case *st.IdentExpr:
		bit, err := c.operand(e, "BOOL", false)
		return []string{"LD " + bit}, err
	case *st.MemberExpr:
		if id, ok := e.Object.(*st.IdentExpr); ok {
			if timer := c.timers[strings.ToUpper(id.Name)]; timer != nil {
				if !strings.EqualFold(e.Member, "Q") {
					return nil, c.problem(e.Pos.Line, "CJ1 TON exposes Q only")
				}
				return []string{fmt.Sprintf("LD T%d", timer.slot)}, nil
			}
		}
	case *st.UnaryExpr:
		if e.Op == "NOT" {
			if id, ok := e.Operand.(*st.IdentExpr); ok {
				bit, err := c.operand(id, "BOOL", false)
				return []string{"LDNOT " + bit}, err
			}
			lines, err := c.condition(e.Operand)
			return append(lines, "NOT"), err
		}
	case *st.BinaryExpr:
		op := strings.ToUpper(e.Op)
		if op == "AND" || op == "OR" {
			left, err := c.condition(e.Left)
			if err != nil {
				return nil, err
			}
			switch right := e.Right.(type) {
			case *st.IdentExpr:
				bit, err := c.operand(right, "BOOL", false)
				return append(left, op+" "+bit), err
			case *st.UnaryExpr:
				if operand, ok := right.Operand.(*st.IdentExpr); ok && right.Op == "NOT" {
					bit, err := c.operand(operand, "BOOL", false)
					return append(left, op+"NOT "+bit), err
				}
			}
			right, err := c.condition(e.Right)
			return append(append(left, right...), op+"LD"), err
		}
	}
	return nil, c.problem(iecLine(expr), "expected a CJ1 boolean execution condition")
}

func (c *iecTaskCompiler) constantCondition(value bool, line int) ([]string, error) {
	if c.profile.TimerCounterMode != codec.TimerModeBCD {
		return nil, c.problem(line, "constant execution conditions require the qualified BCD CF113 contact")
	}
	if value {
		return []string{"LD CF113"}, nil
	}
	return []string{"LD CF113", "NOT"}, nil
}

func (c *iecTaskCompiler) assignment(a *st.AssignStmt, enabled st.Expression) error {
	kind := c.types[strings.ToUpper(a.Target)]
	if kind != "BOOL" && kind != "WORD" {
		return c.problem(a.Pos.Line, "expected a bound BOOL or WORD assignment")
	}
	target, err := c.operand(a.TargetExpr, kind, false)
	if err != nil {
		return err
	}
	if call, ok := a.Value.(*st.CallExpr); ok && kind == "WORD" && enabled == nil &&
		strings.EqualFold(call.Name, "SEL") && len(call.Args) == 3 && call.Callee == nil &&
		len(call.NamedArgs)+len(call.OutputBindings) == 0 {
		if unchanged, ok := call.Args[1].(*st.IdentExpr); ok && strings.EqualFold(unchanged.Name, a.Target) {
			// The common LD assignment box emits SEL(power, target, value).
			copy := *a
			copy.Value = call.Args[2]
			return c.assignment(&copy, call.Args[0])
		}
	}
	var lines []string
	switch kind {
	case "BOOL":
		if enabled == nil {
			lines, err = c.condition(a.Value)
			lines = append(lines, "OUT "+target)
		} else {
			value, ok := a.Value.(*st.BoolLit)
			if !ok {
				return c.problem(a.Pos.Line, "conditional BOOL assignment requires TRUE or FALSE")
			}
			lines, err = c.condition(enabled)
			if value.Value {
				lines = append(lines, "SET "+target)
			} else {
				lines = append(lines, "RSET "+target)
			}
		}
	case "WORD":
		value, err := c.operand(a.Value, "WORD", true)
		if err != nil {
			return err
		}
		if enabled == nil {
			lines, err = c.constantCondition(true, a.Pos.Line)
		} else {
			lines, err = c.condition(enabled)
		}
		if err != nil {
			return err
		}
		lines = append(lines, "MOV "+value+" "+target)
	default:
		return c.problem(a.Pos.Line, "expected a bound BOOL or WORD assignment")
	}
	if err != nil {
		return err
	}
	c.add(a.Pos.Line, lines...)
	return nil
}

func iecLine(node st.Node) int {
	if n, ok := node.(interface{ NodePos() st.Pos }); ok {
		return n.NodePos().Line
	}
	return 1
}
