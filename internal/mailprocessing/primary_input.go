package mailprocessing

import "github.com/enjoydarts/cycrio/internal/mailcontent"

// LiquidDecisionTextByteLimit is the observed cap for d1.1 and the documented
// text cap for d1.2 and d1.2-ultra. The token limit applies independently.
const LiquidDecisionTextByteLimit = 250000

// OversizedPrimaryInput identifies confirmed whole inputs that exceed the
// observed primary byte ceiling while retaining the physical message bound.
func OversizedPrimaryInput(w Work, inputBytes int) bool {
	if !w.FullEmail || w.Profile.Primary.Provider != "liquid" {
		return false
	}
	switch w.Profile.Primary.ModelID {
	case "d1.1", "d1.2", "d1.2-ultra":
		return inputBytes > LiquidDecisionTextByteLimit && inputBytes <= mailcontent.MaxWireBytes
	default:
		return false
	}
}
