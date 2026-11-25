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
	switch name {
	case "OMRON_MOV", "OMRON_CMP":
		if len(args) != 3 {
			return c.problem(line, "expected condition and two word operands")
		}
		lines, err := c.condition(args[0])
		if err != nil {
			return err
		}
		a, err := c.operand(args[1], "WORD", true)
		if err != nil {
			return err
		}
		b, err := c.operand(args[2], "WORD", name == "OMRON_CMP")
		if err != nil {
			return err
		}
		if name == "OMRON_CMP" && a == "#DEAD" && b == "#DEAD" {
			return c.problem(line, "CMP #DEAD #DEAD is reserved as a section marker")
		}
		c.add(line, append(lines, name[6:]+" "+a+" "+b)...)
	case "OMRON_TIM", "OMRON_TIMH", "OMRON_CNT":
		inputs := 1
		if name == "OMRON_CNT" {
			inputs = 2
		}
		if len(args) != inputs+2 {
			return c.problem(line, "expected execution conditions, slot and preset")
		}
		slot, ok := args[inputs].(*st.NumberLit)
		if !ok {
			return c.problem(line, "timer or counter slot must be an integer literal")
		}
		number, err := iecTimerNumber(slot)
		if err != nil {
			return c.problem(line, "timer or counter slot outside 0..4095")
		}
		preset, err := c.operand(args[inputs+1], "WORD", true)
		if err != nil {
			return err
		}
		instruction := name[6:]
		if c.profile.TimerCounterMode == codec.TimerModeBinary {
			instruction += "X"
		}
		if c.profile.TimerCounterMode == codec.TimerModeBCD && strings.HasPrefix(preset, "&") {
			value, _ := strconv.ParseUint(preset[1:], 10, 16)
			if value > 9999 {
				return c.problem(line, "BCD preset outside 0..9999")
			}
			preset = "#" + preset[1:]
		}
		var lines []string
		for i := 0; i < inputs; i++ {
			condition, err := c.condition(args[i])
			if err != nil {
				return err
			}
			lines = append(lines, condition...)
		}
		c.add(line, append(lines, instruction+" "+strconv.FormatUint(number, 10)+" "+preset)...)
	default:
		return c.problem(line, "unknown or unsupported CJ1 operation "+stmt.Call.Name)
	}
	return nil
}

func iecTimerNumber(n *st.NumberLit) (uint64, error) {
	return strconv.ParseUint(strings.ReplaceAll(n.Value, "_", ""), n.Base, 12)
}
