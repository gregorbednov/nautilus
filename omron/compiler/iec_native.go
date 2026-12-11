package compiler

import (
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/omron/codec"
)

func (c *iecTaskCompiler) nativeCall(stmt *st.CallStmt) error {
	name := strings.ToUpper(stmt.Call.Name)
	args := stmt.Call.Args
	line := stmt.Pos.Line
	if stmt.Call.Callee != nil || len(stmt.Call.NamedArgs)+len(stmt.Call.OutputBindings) != 0 {
		return c.problem(line, "native CJ1 operations take positional arguments")
	}
	// The older OMRON_* timer spellings select BCD/Binary from the profile.
	// CJ1_* calls always name a specific native instruction.
	if strings.HasPrefix(name, "OMRON_") {
		switch name {
		case "OMRON_MOV", "OMRON_CMP", "OMRON_TIM", "OMRON_TIMH", "OMRON_CNT":
			name = "CJ1_" + strings.TrimPrefix(name, "OMRON_")
			if c.profile.TimerCounterMode == codec.TimerModeBinary && name != "CJ1_MOV" && name != "CJ1_CMP" {
				name += "X"
			}
		}
	}
	form, ok := codec.IECInstructionForm(c.profile, name)
	if !ok {
		profile := c.profile
		profile.TimerCounterMode = ""
		if known, found := codec.IECInstructionForm(profile, name); found {
			return c.problem(line, known.Mnemonic+" requires CJ1 timer/counter mode "+string(known.Mode))
		}
		return c.problem(line, "unknown or unsupported CJ1 operation "+stmt.Call.Name)
	}
	return c.exactNativeCall(form, args, line)
}

func iecTimerNumber(n *st.NumberLit) (uint64, error) {
	return strconv.ParseUint(strings.ReplaceAll(n.Value, "_", ""), n.Base, 12)
}

func (c *iecTaskCompiler) exactNativeCall(form codec.InstructionForm, args []st.Expression, line int) error {
	if len(args) != len(form.Inputs) {
		return c.problem(line, form.Mnemonic+" requires "+strings.Join(form.Inputs, ", "))
	}
	if form.Context == "standalone" {
		c.add(line, form.Mnemonic)
		return nil
	}
	var lines []string
	conditions := 1
	if form.Context == "counter" {
		conditions = 2
	}
	for _, arg := range args[:conditions] {
		condition, err := c.condition(arg)
		if err != nil {
			return err
		}
		lines = append(lines, condition...)
	}
	operands := make([]string, 0, len(args)-conditions)
	switch {
	case form.Context == "timer" || form.Context == "counter":
		slot, ok := args[conditions].(*st.NumberLit)
		if !ok {
			return c.problem(line, "timer or counter slot must be an integer literal")
		}
		number, err := iecTimerNumber(slot)
		if err != nil {
			return c.problem(line, "timer or counter slot outside 0..4095")
		}
		preset, err := c.operand(args[conditions+1], "WORD", true)
		if err != nil {
			return err
		}
		if c.profile.TimerCounterMode == codec.TimerModeBCD && strings.HasPrefix(preset, "&") {
			value, _ := strconv.ParseUint(preset[1:], 10, 16)
			if value > 9999 {
				return c.problem(line, "BCD preset outside 0..9999")
			}
			preset = "#" + preset[1:]
		}
		operands = append(operands, strconv.FormatUint(number, 10), preset)
		if form.Context == "timer" {
			c.nativeTimers = append(c.nativeTimers, IECTimerBinding{Program: c.task.Path, Slot: int(number)})
		}
	case form.Mnemonic == "MOV" || form.Mnemonic == "CMP":
		left, err := c.operand(args[1], "WORD", true)
		if err != nil {
			return err
		}
		right, err := c.operand(args[2], "WORD", form.Mnemonic == "CMP")
		if err != nil {
			return err
		}
		if form.Mnemonic == "CMP" && left == "#DEAD" && right == "#DEAD" {
			return c.problem(line, "CMP #DEAD #DEAD is reserved as a section marker")
		}
		operands = append(operands, left, right)
	default:
		bit, err := c.operand(args[1], "BOOL", false)
		if err != nil {
			return err
		}
		operands = append(operands, bit)
	}
	c.add(line, append(lines, strings.Join(append([]string{form.Mnemonic}, operands...), " "))...)
	return nil
}
