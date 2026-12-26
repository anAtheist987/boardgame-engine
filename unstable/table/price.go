package table

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"bge.invalid/engine/kernel"
	"bge.invalid/engine/kernel/wire"
)

// PriceReader is trusted title code. It must be pure, bounded and read only
// the supplied seat projection. Nil means incomplete, an empty map means
// explicitly no resource payment. The host runs it again under the match lock.
type PriceReader func(seat string, view wire.View, option wire.Action, preview wire.PreviewData) map[string]int64

// Quote keeps the full, ordered read-back comparable without combining units.
func (read PriceReader) Quote(seat string, view wire.View, option wire.Action, preview wire.PreviewData) string {
	if read == nil || preview.Stop != nil {
		return ""
	}
	return resources(read(seat, view, option, preview))
}

func resources(amounts map[string]int64) string {
	if amounts == nil {
		return ""
	}
	if len(amounts) == 0 {
		return "no resource payment"
	}
	var parts []string
	for _, unit := range slices.Sorted(maps.Keys(amounts)) {
		n := amounts[unit]
		if !wire.ValidID(unit) || n <= 0 || n > wire.MaxInt {
			return ""
		}
		parts = append(parts, fmt.Sprintf("%d %s", n, unit))
	}
	return strings.Join(parts, ", ")
}

// TermsReader is the title's positive proof for a checked option, including
// non-resource commitments. A nil debit map or a refusal means advice only.
// Only public version pins and the same acting-seat inputs reach the reader.
type TermsReader func(pins kernel.Versions, seat string, view wire.View, menu wire.ActionNode, action wire.Action, preview wire.PreviewData) (debits map[string]int64, commitments []string, unknown, refusal string)

func (read TermsReader) Quote(pins kernel.Versions, seat string, view wire.View, menu wire.ActionNode, action wire.Action, preview wire.PreviewData) (price, unknown, refusal string) {
	if read == nil {
		return "", "", ""
	}
	debits, items, unknown, refusal := read(pins, seat, view, menu, action, preview)
	if refusal != "" || debits == nil {
		return "", unknown, refusal
	}
	if (preview.Stop != nil) != (unknown != "") || strings.ContainsAny(unknown, "\r\n") {
		return "", "", ""
	}
	price = resources(debits)
	if price == "" {
		return "", unknown, ""
	}
	for _, item := range items {
		if strings.TrimSpace(item) == "" || strings.ContainsAny(item, "\r\n") {
			return "", unknown, ""
		}
		price += ", " + item
	}
	return price, unknown, ""
}
