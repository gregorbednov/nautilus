package codec

import (
	"slices"
	"testing"

	"github.com/joyautomation/nautilus/omron/il"
)

func TestInstructionCatalogMatchesEncoders(t *testing.T) {
	for _, mode := range []TimerCounterMode{TimerModeBCD, TimerModeBinary} {
		profile := Profile{Model: CJ1MCPU21, TimerCounterMode: mode}
		forms, err := InstructionForms(profile)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, form := range forms {
			if seen[form.Mnemonic] || !slices.Contains(form.Languages, "cxt") {
				t.Fatalf("duplicated or unavailable form %s", form.Mnemonic)
			}
			seen[form.Mnemonic] = true
			modifier, name := "", form.Mnemonic
			if name[0] == '@' || name[0] == '%' {
				modifier, name = name[:1], name[1:]
			}
			operands := make([]string, len(form.Operands))
			for i, operand := range form.Operands {
				switch operand {
				case "Bit":
					operands[i] = "W0.00"
				case "Number":
					operands[i] = "0"
				case "Preset":
					operands[i] = "D0"
				default:
					operands[i] = "D1"
				}
			}
			if _, err := EncodeInstruction(profile, il.Instruction{Mnemonic: name, Modifier: modifier, Operands: operands}); err != nil {
				t.Fatalf("%s: %v", form.Mnemonic, err)
			}
		}
		for _, name := range []string{"MOV", "CMP", "ANDLD", "ORLD", "IL", "ILC", "NOP", "END", "@LD", "%OR", "@SET", "%RSET"} {
			if !seen[name] {
				t.Errorf("catalog lacks %s", name)
			}
		}
		if seen["TIM"] == seen["TIMX"] || (mode == TimerModeBCD) != seen["TIM"] || seen["CNT"] == seen["CNTX"] {
			t.Fatalf("catalog has wrong timer/counter variants for %s", mode)
		}
	}
}
