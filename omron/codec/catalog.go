package codec

// InstructionForm is an authoring form for an existing CJ1 encoder.
type InstructionForm struct {
	Mnemonic  string           `json:"mnemonic"`
	Operands  []string         `json:"operands"`
	Context   string           `json:"context"`
	Mode      TimerCounterMode `json:"timerCounterMode,omitempty"`
	Languages []string         `json:"languages"`
}

// InstructionForms includes both timer profiles when mode is unspecified.
func InstructionForms(profile Profile) ([]InstructionForm, error) {
	if err := profile.validate(); err != nil {
		return nil, err
	}
	var forms []InstructionForm
	add := func(name, context string, mode TimerCounterMode, operands ...string) {
		languages := []string{"cxt"}
		switch name {
		case "LD", "LDNOT", "AND", "ANDNOT", "OR", "ORNOT", "ANDLD", "ORLD", "OUT", "NOT", "MOV":
			languages = append(languages, "ld", "fbd", "st")
		case "SET", "RSET", "CMP", "TIM", "TIMX", "TIMH", "TIMHX", "CNT", "CNTX":
			languages = append(languages, "st")
		}
		forms = append(forms, InstructionForm{Mnemonic: name, Operands: operands, Context: context, Mode: mode, Languages: languages})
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
