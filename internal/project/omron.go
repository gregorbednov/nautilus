package project

import (
	"net/netip"
	"runtime"

	"github.com/joyautomation/nautilus/siemens/station"
)

// OmronTarget describes a CJ1 project. Bindings map IEC names to
// controller memory; settings supplies the separately reviewed memory banks.
type OmronTarget struct {
	Model            string            `yaml:"model"`
	TimerCounterMode string            `yaml:"timer-counter-mode"`
	Endpoint         string            `yaml:"endpoint,omitempty"`
	Settings         string            `yaml:"settings"`
	Bindings         map[string]string `yaml:"bindings"`
	ImportReport     string            `yaml:"import-report,omitempty"`
}

func (o *OmronTarget) problems() []station.Problem {
	if runtime.GOOS == "js" {
		return []station.Problem{{Path: "target.omron", Message: "CJ1 projects require the desktop toolchain"}}
	}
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
	if o.Endpoint != "" {
		addr, err := netip.ParseAddrPort(o.Endpoint)
		if err != nil || addr.Port() == 0 {
			add("endpoint", "enter a FINS/TCP IPv4 address or bracketed IPv6 address with a nonzero port")
		}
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
