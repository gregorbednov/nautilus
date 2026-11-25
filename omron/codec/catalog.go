package codec

import "strings"

// InstructionForm is an authoring form for an existing CJ1 encoder.
type InstructionForm struct {
	Mnemonic    string           `json:"mnemonic"`
	Operands    []string         `json:"operands"`
	Context     string           `json:"context"`
	Mode        TimerCounterMode `json:"timerCounterMode,omitempty"`
	Languages   []string         `json:"languages"`
	Call        string           `json:"call,omitempty"`
	Number      string           `json:"number,omitempty"`
	Aliases     []string         `json:"aliases,omitempty"`
	Inputs      []string         `json:"inputs,omitempty"`
	Outputs     []string         `json:"outputs,omitempty"`
	Unavailable string           `json:"unavailable,omitempty"`
}

// InstructionForms includes both timer profiles when mode is unspecified.
func InstructionForms(profile Profile) ([]InstructionForm, error) {
	if err := profile.validate(); err != nil {
		return nil, err
	}
	var forms []InstructionForm
	add := func(name, context string, mode TimerCounterMode, operands ...string) {
		form := InstructionForm{Mnemonic: name, Operands: operands, Context: context, Mode: mode, Languages: []string{"cxt"}}
		switch strings.TrimLeft(name, "@%") {
		case "NOP":
			form.Number = "000"
		case "END":
			form.Number = "001"
		case "IL":
			form.Number = "002"
		case "ILC":
			form.Number = "003"
		case "NOT":
			form.Number = "520"
		case "UP":
			form.Number = "521"
		case "DOWN":
			form.Number = "522"
		}
		switch name {
		case "MOV":
			form.Number, form.Aliases = "021", []string{"MOVE"}
			form.Outputs = []string{"Destination (D)"}
		case "CMP":
			form.Number, form.Aliases = "020", []string{"compare"}
			form.Outputs = []string{"P_LT", "P_EQ", "P_GT", "P_LE", "P_GE", "P_NE"}
		case "TIM", "TIMX", "TIMH", "TIMHX":
			form.Number = map[string]string{"TIMX": "550", "TIMH": "015", "TIMHX": "551"}[name]
			form.Aliases = []string{"TON", "timer"}
			form.Outputs = []string{"Tn Completion Flag", "Tn PV"}
		case "CNT", "CNTX":
			if name == "CNTX" {
				form.Number = "546"
			}
			form.Aliases = []string{"CTD", "counter"}
			form.Outputs = []string{"Cn Completion Flag", "Cn PV"}
		case "OUT", "OUTNOT", "SET", "RSET", "@SET", "%SET", "@RSET", "%RSET":
			form.Outputs = []string{"Bit"}
		}
		if len(form.Outputs) != 0 || name == "NOP" {
			mnemonic := strings.NewReplacer("@", "UP_", "%", "DOWN_").Replace(name)
			form.Call = "CJ1_" + mnemonic
			form.Languages = append(form.Languages, "ld", "fbd", "st")
			form.Inputs = []string{"Execution condition"}
			switch context {
			case "standalone":
				form.Inputs = nil
			case "counter":
				form.Inputs = []string{"Count", "Reset", "N (counter number)", "SV (set value)"}
			case "timer":
				form.Inputs = append(form.Inputs, "N (timer number)", "SV (set value)")
			case "compare":
				form.Inputs = append(form.Inputs, "First word", "Second word")
			case "output":
				form.Inputs = append(form.Inputs, operands...)
			}
		}
		forms = append(forms, form)
	}
	for _, form := range bitInstructions {
		context := "condition"
		if form.write {
			context = "output"
		}
		add(form.name, context, "", "Bit")
	}
	for _, operation := range edgeInputs {
		for _, prefix := range []string{"@", "%"} {
			add(prefix+operation.name, "condition", "", "Bit")
		}
	}
	for _, prefix := range []string{"@", "%"} {
		for _, name := range []string{"SET", "RSET"} {
			add(prefix+name, "output", "", "Bit")
		}
	}
	for _, operation := range conditionInstructions {
		add(operation.name, "transform", "")
	}
	for _, operation := range branchInstructions {
		switch operation.name {
		case "IL", "ILC":
			add(operation.name, "interlock", "")
		case "NOT":
			add(operation.name, "transform", "")
		default:
			add(operation.name, "branch", "")
		}
	}
	for _, definition := range timerInstructions {
		context := "timer"
		if definition.area == Counter {
			context = "counter"
		}
		for _, mode := range []TimerCounterMode{TimerModeBCD, TimerModeBinary} {
			if profile.TimerCounterMode != "" && profile.TimerCounterMode != mode {
				continue
			}
			form := profile
			form.TimerCounterMode = mode
			name, _ := timerName(form, definition)
			add(name, context, mode, "Number", "Preset")
		}
	}
	add("MOV", "output", "", "Source word", "Destination word")
	add("CMP", "compare", "", "Left word", "Right word")
	add("NOP", "standalone", "")
	add("END", "task-end", "")
	return forms, nil
}

// IECInstructionForm resolves an exact native CJ1 dialect call. An empty
// mode is useful for explaining why a known form is unavailable.
func IECInstructionForm(profile Profile, call string) (InstructionForm, bool) {
	forms, err := InstructionForms(profile)
	if err != nil {
		return InstructionForm{}, false
	}
	for _, form := range forms {
		if form.Call != "" && strings.EqualFold(form.Call, call) {
			return form, true
		}
	}
	return InstructionForm{}, false
}
