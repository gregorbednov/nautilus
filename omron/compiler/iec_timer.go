package compiler

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
)

type iecTimer struct {
	name   string
	slot   int
	called bool
}

// TON instances share the PLC's timer address space across cyclic tasks.
// Reserve explicit T bindings, native timer instructions and the private FB
// bank before placing them in task and declaration order.
func planIECTimers(tasks []IECTask, bindings map[string]string, settings N1ImageSettings, instances map[string]map[string]*FBInstance) (map[string]map[string]*iecTimer, error) {
	var used [4096]bool
	for _, address := range bindings {
		if bit, err := codec.ParseBitAddress(address); err == nil && bit.Area == codec.Timer {
			used[bit.Word] = true
		}
	}
	for _, task := range tasks {
		for _, statement := range task.Program.Statements {
			if slot, ok := NativeIECTimerSlot(statement); ok {
				used[slot] = true
			}
		}
	}
	// validateImageSettings has already validated the canonical T address.
	limit, _ := strconv.Atoi(strings.TrimPrefix(settings.Memory.Bases[0].Address, "T"))
	result := make(map[string]map[string]*iecTimer)
	next := 0
	for _, task := range tasks {
		c := iecTaskCompiler{task: task}
		for _, block := range task.Program.VarBlocks {
			for _, v := range block.Variables {
				key := strings.ToUpper(v.Name)
				if !strings.EqualFold(v.Datatype, "TON") || instances[task.Path][key] != nil {
					continue
				}
				if _, explicit := bindings[key]; explicit {
					return nil, c.problem(v.Pos.Line, "bind timer operands separately; CJ1 TON allocates its own timer slot")
				}
				if result[task.Path] == nil {
					result[task.Path] = map[string]*iecTimer{}
				}
				if result[task.Path][key] != nil {
					return nil, c.problem(v.Pos.Line, "duplicate TON declaration: "+v.Name)
				}
				for next < limit && used[next] {
					next++
				}
				if next == limit {
					return nil, c.problem(v.Pos.Line, "no free CJ1 timer slots below the private FB bank")
				}
				result[task.Path][key] = &iecTimer{name: v.Name, slot: next}
				next++
			}
		}
	}
	return result, nil
}

// NativeIECTimerSlot reports the explicit slot of a native timer call.
func NativeIECTimerSlot(statement st.Statement) (uint64, bool) {
	call, ok := statement.(*st.CallStmt)
	if !ok || len(call.Call.Args) != 3 {
		return 0, false
	}
	switch strings.ToUpper(call.Call.Name) {
	case "OMRON_TIM", "OMRON_TIMH", "CJ1_TIM", "CJ1_TIMX", "CJ1_TIMH", "CJ1_TIMHX":
		if n, ok := call.Call.Args[1].(*st.NumberLit); ok {
			slot, err := iecTimerNumber(n)
			return slot, err == nil
		}
	}
	return 0, false
}

var iecTimerDuration = regexp.MustCompile(`(?i)^(?:[0-9]{1,7}(?:ms|s|m|h|d))+$`)

func (c *iecTaskCompiler) callIECTimer(stmt *st.CallStmt, timer *iecTimer) error {
	call := stmt.Call
	line := stmt.Pos.Line
	if timer.called || call.Callee != nil {
		return c.problem(line, "CJ1 TON supports one call per instance in its cyclic program")
	}
	var in, pt st.Expression
	if len(call.Args) == 2 && len(call.NamedArgs) == 0 {
		in, pt = call.Args[0], call.Args[1]
	} else if len(call.Args) == 0 {
		for _, arg := range call.NamedArgs {
			switch {
			case strings.EqualFold(arg.Name, "IN") && in == nil:
				in = arg.Value
			case strings.EqualFold(arg.Name, "PT") && pt == nil:
				pt = arg.Value
			default:
				return c.problem(arg.Pos.Line, "CJ1 TON accepts IN and PT once each")
			}
		}
	}
	if in == nil || pt == nil {
		return c.problem(line, "CJ1 TON requires IN and a constant TIME preset PT")
	}
	if typed, ok := pt.(*st.TypedLit); ok && typed.TypeName == "TIME" {
		pt = typed.Inner
	}
	duration, ok := pt.(*st.TimeLit)
	if !ok || len(duration.Raw) > 40 || !iecTimerDuration.MatchString(duration.Raw) {
		return c.problem(iecLine(pt), "CJ1 TON requires a constant TIME preset PT")
	}
	ms := st.ParseTimeMs(duration.Raw)
	if ms <= 0 || ms%100 != 0 {
		return c.problem(duration.Pos.Line, "CJ1 TON preset must be a positive multiple of 100 ms")
	}
	ticks := ms / 100
	mode, prefix, limit := "TIM", "#", int64(9999)
	if c.profile.TimerCounterMode == codec.TimerModeBinary {
		mode, prefix, limit = "TIMX", "&", 65535
	}
	if ticks > limit {
		return c.problem(duration.Pos.Line, "CJ1 TON preset exceeds the selected timer profile range")
	}
	lines, err := c.condition(in)
	if err != nil {
		return err
	}
	if len(call.OutputBindings) > 1 || (len(call.OutputBindings) == 1 && !strings.EqualFold(call.OutputBindings[0].Name, "Q")) {
		return c.problem(line, "CJ1 TON supports only the Q output")
	}
	c.add(line, append(lines, fmt.Sprintf("%s %d %s%d", mode, timer.slot, prefix, ticks))...)
	if len(call.OutputBindings) == 1 {
		output := call.OutputBindings[0]
		bit, err := c.operand(output.Target, "BOOL", false)
		if err != nil {
			return err
		}
		c.add(output.Pos.Line, fmt.Sprintf("LD T%d", timer.slot), "OUT "+bit)
	}
	timer.called = true
	return nil
}
