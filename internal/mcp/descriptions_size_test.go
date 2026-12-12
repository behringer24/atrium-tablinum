package mcpserver

import "testing"

// Every tool description is read by the assistant on each connection, so the total is a budget: a new
// or longer description has to be paid for by tightening another. Raise the limit only on purpose.
func TestDescriptionBudget(t *testing.T) {
	const budget = 35500
	total := 0
	for _, d := range defaultDescriptions {
		total += len(d)
	}
	if total > budget {
		t.Errorf("the default descriptions of the tools take %d bytes, the budget is %d: tighten texts instead of adding", total, budget)
	}
}
