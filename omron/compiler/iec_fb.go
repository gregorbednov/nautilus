package compiler

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/cxp"
)

type iecFBPlan struct {
	prefix  *FBPrefix
	byTask  map[string]map[string]*FBInstance
	sources map[string]*cxp.FBDefinitionSource
}

func planIECFBs(profile codec.Profile, resource string, tasks []IECTask, library []*st.FunctionBlockDecl, settings N1ImageSettings) (*iecFBPlan, error) {
	if len(settings.DefinitionNumbers) != 0 || settings.NextEnable != [7]uint32{} || settings.InOutBOOLVersion != "" {
		return nil, fmt.Errorf("%w: IEC FB identities are allocated by the compiler and require zero next-enable state", ErrStructure)
	}
	decls := map[string]*st.FunctionBlockDecl{}
	for _, decl := range library {
		key := strings.ToUpper(decl.Name)
		if decls[key] != nil {
			return nil, fmt.Errorf("%w: repeated FB definition %s", ErrStructure, decl.Name)
		}
		decls[key] = decl
	}
	plan := &iecFBPlan{byTask: map[string]map[string]*FBInstance{}, sources: map[string]*cxp.FBDefinitionSource{}}
	instances := &FBInstances{Resource: resource, Instances: []*FBInstance{}, Regions: []FBInstanceRegion{}}
	var definitions []*FBDefinition
	compiled := map[string]*FBDefinition{}
	word, err := strconv.Atoi(strings.TrimPrefix(settings.Memory.Bases[3].Address, "H"))
	if err != nil {
		return nil, err
	}
	for _, task := range tasks {
		locals := map[string]*FBInstance{}
		plan.byTask[task.Path] = locals
		for _, block := range task.Program.VarBlocks {
			for _, v := range block.Variables {
				kind, name := strings.ToUpper(v.Datatype), strings.ToUpper(v.Name)
				if decls[kind] == nil {
					continue
				}
				if locals[name] != nil || len(instances.Instances) >= 2048 || len(definitions) >= 256 && compiled[kind] == nil {
					return nil, fmt.Errorf("%w: duplicate instance or CJ1 FB identity limit at %s.%s", ErrStructure, task.Path, v.Name)
				}
				if compiled[kind] == nil {
					source, err := iecFBSource(decls[kind], 1024+len(definitions))
					if err != nil {
						return nil, err
					}
					body, err := compileScalarFBBody(profile, source)
					if err != nil {
						return nil, err
					}
					definition, err := makeFBDefinition(profile, source, len(definitions), body)
					if err != nil {
						return nil, err
					}
					compiled[kind], plan.sources[source.Path] = definition, source
					definitions = append(definitions, definition)
				}
				def := compiled[kind]
				source := &cxp.FBInstanceSource{Path: task.Path + "." + v.Name, Name: v.Name, Number: len(instances.Instances), Definition: def.Name, DefinitionPath: def.Definition}
				for bank, base := range settings.Memory.Bases {
					source.Bases[bank].Address = base.Address
				}
				source.Bases[2].Address = "#9FFF" // The instance uses the encoded DIFF8191 base.
				size := def.Allocation.Memory[3].Words
				source.Bases[3] = cxp.FBInstanceBase{Address: fmt.Sprintf("H%d", word), Size: size}
				instances.Regions = append(instances.Regions, FBInstanceRegion{Instance: source.Path, BaseRegister: 3, Area: "H", StartWord: word, EndWord: word + size})
				word += size
				instance, err := makeFBInstance(profile, plan.sources[def.Definition], source, def.Allocation)
				if err != nil {
					return nil, fmt.Errorf("%s:%d: %w", task.Path, v.Pos.Line, err)
				}
				locals[name] = instance
				instances.Instances = append(instances.Instances, instance)
			}
		}
	}
	if err := checkFBRegions(instances.Regions); err != nil {
		return nil, err
	}
	defs, err := makeFBDefinitionSection(resource, definitions)
	if err != nil {
		return nil, err
	}
	section := &FBInstanceSection{Instances: instances, Words: []uint32{}}
	if len(instances.Instances) != 0 {
		section, err = makeFBInstanceSection(instances, settings.NextEnable)
		if err != nil {
			return nil, err
		}
	}
	if len(defs.Words) > MaxInstructions-len(section.Words) {
		return nil, ErrSourceLimit
	}
	words := append(append([]uint32{}, defs.Words...), section.Words...)
	plan.prefix = &FBPrefix{Definitions: defs, Instances: section, InstanceOffsetWords: len(defs.Words), Words: words}
	return plan, nil
}

func iecFBSource(decl *st.FunctionBlockDecl, id int) (*cxp.FBDefinitionSource, error) {
	source := &cxp.FBDefinitionSource{Path: "FUNCTION_BLOCK " + decl.Name, Name: decl.Name, TaskID: id}
	invalid := func(line int) error {
		return fmt.Errorf("%w: %s line %d requires one BOOL input, one BOOL output and an input or negated-input assignment", ErrStructure, source.Path, line)
	}
	var pins [3]string
	for _, block := range decl.VarBlocks {
		usage := 1
		if block.Kind == "VAR_OUTPUT" {
			usage = 2
		}
		if block.Kind != "VAR_INPUT" && block.Kind != "VAR_OUTPUT" || block.Constant || block.Retain {
			return nil, invalid(decl.Pos.Line)
		}
		for _, variable := range block.Variables {
			if variable.Datatype != "BOOL" || variable.Initial != nil || pins[usage] != "" {
				return nil, invalid(variable.Pos.Line)
			}
			pins[usage] = strings.ToUpper(variable.Name)
			source.Variables = append(source.Variables, cxp.FBVariable{Name: pins[usage], Usage: usage, TypeName: "BOOL", Line: variable.Pos.Line, RemainingColumns: [4]string{"", "0", "", "0"}})
		}
	}
	if pins[1] == "" || pins[2] == "" || len(decl.Statements) != 1 {
		return nil, invalid(decl.Pos.Line)
	}
	assign, ok := decl.Statements[0].(*st.AssignStmt)
	if !ok || !strings.EqualFold(assign.Target, pins[2]) {
		return nil, invalid(iecLine(decl.Statements[0]))
	}
	mnemonic, expr := "LD", assign.Value
	if unary, ok := expr.(*st.UnaryExpr); ok && unary.Op == "NOT" {
		mnemonic, expr = "LDNOT", unary.Operand
	}
	input, ok := expr.(*st.IdentExpr)
	if !ok || !strings.EqualFold(input.Name, pins[1]) {
		return nil, invalid(assign.Pos.Line)
	}
	source.Rungs = []cxp.FBDefinitionRung{{Path: source.Path, Instructions: []cxp.FBInstruction{
		{Mnemonic: mnemonic, Line: assign.Pos.Line, Operands: []cxp.FBReference{{Name: pins[1], TypeName: "BOOL"}}},
		{Mnemonic: "OUT", Line: assign.Pos.Line, Operands: []cxp.FBReference{{Name: pins[2], TypeName: "BOOL"}}},
	}}}
	return source, nil
}

func (c *iecTaskCompiler) wiredFBCall(call *st.CallStmt, output *st.AssignStmt) *st.CallStmt {
	if c.instances[strings.ToUpper(call.Call.Name)] == nil || len(call.Call.OutputBindings) != 0 {
		return nil
	}
	member, ok := output.Value.(*st.MemberExpr)
	if !ok {
		return nil
	}
	object, ok := member.Object.(*st.IdentExpr)
	if !ok || !strings.EqualFold(object.Name, call.Call.Name) {
		return nil
	}
	expr := *call.Call
	expr.OutputBindings = []st.OutputBinding{{Name: member.Member, Target: output.TargetExpr, Pos: output.Pos}}
	return &st.CallStmt{Pos: call.Pos, Call: &expr}
}

func (c *iecTaskCompiler) callFB(stmt *st.CallStmt) error {
	line := stmt.Pos.Line
	if len(c.calls) != 0 || len(stmt.Call.Args) != 0 || stmt.Call.Callee != nil {
		return c.problem(line, "CJ1 qualifies one named-argument scalar FB call per task")
	}
	instance := c.instances[strings.ToUpper(stmt.Call.Name)].Source
	def := c.definitions[instance.DefinitionPath]
	call := &cxp.FBCallPlan{Program: c.task.Path, Rung: c.task.Path, CallLine: c.line(line), Instance: instance.Name, InstanceNumber: instance.Number, Definition: def.Name, DefinitionPath: def.Path, TaskID: def.TaskID}
	var input, output cxp.FBVariable
	for _, pin := range def.Variables {
		if pin.Usage == 1 {
			input = pin
		} else {
			output = pin
		}
	}
	for _, arg := range stmt.Call.NamedArgs {
		value, err := c.operand(arg.Value, "BOOL", false)
		if err != nil {
			return err
		}
		where := cxp.FBCallOperand{Source: value, Operand: value, Line: c.line(arg.Pos.Line)}
		switch {
		case strings.EqualFold(arg.Name, "EN") && call.Enable.Operand == "":
			call.Enable = where
		case strings.EqualFold(arg.Name, input.Name) && len(call.Inputs) == 0:
			call.Inputs = append(call.Inputs, cxp.FBCallPin{Declaration: input, Value: where})
		default:
			return c.problem(arg.Pos.Line, "unknown or repeated CJ1 FB input "+arg.Name)
		}
	}
	if len(stmt.Call.OutputBindings) != 1 || !strings.EqualFold(stmt.Call.OutputBindings[0].Name, output.Name) || len(call.Inputs) != 1 {
		return c.problem(line, "CJ1 requires one bound BOOL input and one bound BOOL output")
	}
	binding := stmt.Call.OutputBindings[0]
	bit, err := c.operand(binding.Target, "BOOL", false)
	if err != nil {
		return err
	}
	call.Outputs = []cxp.FBCallPin{{Declaration: output, Value: cxp.FBCallOperand{Source: bit, Operand: bit, Line: c.line(binding.Pos.Line)}}}
	if call.Enable.Operand == "" {
		call.Enable = cxp.FBCallOperand{Operand: "CF113", Line: c.line(line)}
	}
	if err := c.flush(); err != nil {
		return err
	}
	body, err := compileFBCall(c.profile, call, nil)
	if err != nil {
		return err
	}
	c.calls = append(c.calls, FBCallLink{Program: c.task.Path, Rung: c.task.Path, Instance: instance.Name, InstanceNumber: instance.Number, Definition: def.Name, BodyNumber: def.TaskID})
	return c.append(body)
}
