package project

import "github.com/joyautomation/nautilus/siemens/station"

// OmronTarget describes an offline CJ1 build. Bindings map IEC names to
// controller memory; settings supplies the separately reviewed memory banks.
type OmronTarget struct {
	Model            string            `yaml:"model"`
	TimerCounterMode string            `yaml:"timer-counter-mode"`
	Settings         string            `yaml:"settings"`
	Bindings         map[string]string `yaml:"bindings"`
	ImportReport     string            `yaml:"import-report,omitempty"`
}

func (o *OmronTarget) problems() []station.Problem {
	var problems []station.Problem
	add := func(field, message string) {
		problems = append(problems, station.Problem{Path: "target.omron." + field, Message: message})
	}
	if o.Model != "CJ1M CPU21" && o.Model != "CJ1H-H CPU65" {
		add("model", "select CJ1M CPU21 or CJ1H-H CPU65")
	}
	if o.TimerCounterMode != "bcd" && o.TimerCounterMode != "binary" {
		add("timer-counter-mode", "select bcd or binary")
	}
	if p, err := projectPath(o.Settings); err != nil || p == "." {
		add("settings", "select a project-relative settings file")
	}
	if o.ImportReport != "" {
		if p, err := projectPath(o.ImportReport); err != nil || p == "." {
			add("import-report", "select a project-relative report file")
		}
	}
	return problems
}
