package covergate

import (
	"strings"
	"testing"
)

func observedAll(outcomes []Outcome, hits uint64) map[string]uint64 {
	observed := make(map[string]uint64, len(outcomes))
	for _, outcome := range outcomes {
		observed[outcome.ID()] = hits
	}
	return observed
}

func TestVerifyAcceptsFullyCoveredInventory(t *testing.T) {
	expected := []Outcome{
		oc("sample", "sample.go", 3, 2, "true"),
		oc("sample", "sample.go", 3, 2, "false"),
	}
	observed := map[string]uint64{
		"sample:sample.go:3:2:true":  1,
		"sample:sample.go:3:2:false": 1,
	}
	if err := Verify(expected, observed); err != nil {
		t.Fatalf("Verify rejected complete coverage: %v", err)
	}
}

func TestVerifyRejectsMissingOutcome(t *testing.T) {
	expected := []Outcome{
		oc("sample", "sample.go", 3, 2, "true"),
		oc("sample", "sample.go", 3, 2, "false"),
	}
	observed := map[string]uint64{
		"sample:sample.go:3:2:true": 1,
	}

	err := Verify(expected, observed)
	if err == nil {
		t.Fatal("Verify accepted a missing outcome")
	}
	if !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), "sample:sample.go:3:2:false") {
		t.Fatalf("Verify error does not name the missing outcome: %v", err)
	}
}

func TestVerifyRejectsZeroHits(t *testing.T) {
	const id = "sample:sample.go:3:2:true"
	expected := []Outcome{oc("sample", "sample.go", 3, 2, "true")}
	observed := map[string]uint64{id: 0}

	err := Verify(expected, observed)
	if err == nil {
		t.Fatal("Verify accepted a zero hit count")
	}
	if !strings.Contains(err.Error(), "zero") || !strings.Contains(err.Error(), id) {
		t.Fatalf("Verify error does not name the zero-hit outcome: %v", err)
	}
}

func TestVerifyRejectsUnexpectedObservation(t *testing.T) {
	const extra = "sample:sample.go:9:2:default"
	expected := []Outcome{oc("sample", "sample.go", 3, 2, "true")}
	observed := map[string]uint64{
		"sample:sample.go:3:2:true": 1,
		extra:                       1,
	}

	err := Verify(expected, observed)
	if err == nil {
		t.Fatal("Verify accepted an outcome outside the inventory")
	}
	if !strings.Contains(err.Error(), "unexpected") || !strings.Contains(err.Error(), extra) {
		t.Fatalf("Verify error does not name the unexpected outcome: %v", err)
	}
}

func TestVerifyRejectsDuplicateExpectedIDs(t *testing.T) {
	expected := []Outcome{
		oc("sample", "sample.go", 3, 2, "true"),
		oc("sample", "sample.go", 3, 2, "true"),
	}
	err := Verify(expected, map[string]uint64{"sample:sample.go:3:2:true": 1})
	if err == nil {
		t.Fatal("Verify accepted duplicate expected outcomes")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("Verify error does not report a duplicate: %v", err)
	}
}

func TestVerifyRejectsNilInventory(t *testing.T) {
	var missing []Outcome
	for _, observed := range []map[string]uint64{nil, {"sample:sample.go:3:2:true": 1}} {
		err := Verify(missing, observed)
		if err == nil {
			t.Fatal("Verify accepted a nil inventory")
		}
		if !strings.Contains(err.Error(), "nil") {
			t.Fatalf("Verify error does not identify a nil inventory: %v", err)
		}
	}
}

func TestVerifyAcceptsZeroDecisionInventory(t *testing.T) {
	empty := []Outcome{}
	if err := Verify(empty, nil); err != nil {
		t.Fatalf("Verify rejected a valid zero-decision inventory: %v", err)
	}
	if err := Verify(empty, map[string]uint64{}); err != nil {
		t.Fatalf("Verify rejected a valid zero-decision inventory with an empty observation set: %v", err)
	}
}

func TestVerifyRejectsObservationsForZeroDecisionInventory(t *testing.T) {
	err := Verify([]Outcome{}, map[string]uint64{"sample:sample.go:3:2:true": 1})
	if err == nil {
		t.Fatal("Verify accepted observations for a zero-decision inventory")
	}
	if !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("Verify error does not report the unexpected observation: %v", err)
	}
}

func TestVerifyRejectsMalformedExpectedOutcome(t *testing.T) {
	err := Verify([]Outcome{{Package: "sample"}}, nil)
	if err == nil {
		t.Fatal("Verify accepted a malformed expected outcome")
	}
	if !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("Verify error does not report an invalid outcome: %v", err)
	}
}

func TestVerifyTreatsNilObservationsAsMissing(t *testing.T) {
	expected := []Outcome{oc("sample", "sample.go", 3, 2, "false")}
	err := Verify(expected, nil)
	if err == nil {
		t.Fatal("Verify accepted nil observations for a non-empty inventory")
	}
	if !strings.Contains(err.Error(), "missing") {
		t.Fatalf("Verify error does not report missing observations: %v", err)
	}
}

func TestVerifyDoesNotInferExpectedFromObserved(t *testing.T) {
	expected := []Outcome{oc("sample", "sample.go", 3, 2, "true")}
	observed := map[string]uint64{
		"sample:sample.go:3:2:true":   1,
		"sample:sample.go:99:99:else": 100,
	}
	err := Verify(expected, observed)
	if err == nil {
		t.Fatal("Verify accepted observations that are absent from the inventory")
	}
	if !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("Verify inferred an expectation from observations: %v", err)
	}
}

func TestVerifyAcceptsAnyPositiveHitCount(t *testing.T) {
	expected := []Outcome{oc("sample", "sample.go", 3, 2, "true")}
	for _, hits := range []uint64{1, 2, 1 << 40} {
		observed := map[string]uint64{"sample:sample.go:3:2:true": hits}
		if err := Verify(expected, observed); err != nil {
			t.Fatalf("Verify rejected %d hits: %v", hits, err)
		}
	}
}

func TestVerifyReportsDeterministically(t *testing.T) {
	first := []Outcome{
		oc("sample", "sample.go", 3, 2, "true"),
		oc("sample", "sample.go", 4, 2, "false"),
	}
	second := []Outcome{first[1], first[0]}

	firstErr := Verify(first, nil)
	secondErr := Verify(second, nil)
	if firstErr == nil || secondErr == nil {
		t.Fatal("Verify accepted an empty observation set")
	}
	if firstErr.Error() != secondErr.Error() {
		t.Fatalf("Verify diagnostics depend on expected order\nfirst:  %v\nsecond: %v", firstErr, secondErr)
	}
}

func TestVerifyRejectsNeverExecutedShortCircuitOperand(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "and.go", `package sample

func decide(a, b bool) bool {
    return a && b
}
`)

	expected, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	if len(expected) != 2 {
		t.Fatalf("Inventory returned %d outcomes, want 2", len(expected))
	}

	observed := map[string]uint64{
		"sample:and.go:4:17:short-circuit-skipped": 1,
		"sample:and.go:4:17:not-an-inventory-edge": 1,
	}
	err = Verify(expected, observed)
	if err == nil {
		t.Fatal("Verify accepted a never-executed right operand")
	}
	const missingID = "sample:and.go:4:17:short-circuit-evaluated"
	if !strings.Contains(err.Error(), missingID) {
		t.Fatalf("Verify error does not name %q: %v", missingID, err)
	}
	const unexpectedID = "sample:and.go:4:17:not-an-inventory-edge"
	if !strings.Contains(err.Error(), "unexpected") || !strings.Contains(err.Error(), unexpectedID) {
		t.Fatalf("Verify error does not reject unexpected short-circuit IDs: %v", err)
	}
}

func TestVerifyAcceptsFullyCoveredShortCircuitOperand(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "and.go", `package sample

func decide(a, b bool) bool {
    return a && b
}
`)

	expected, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	observed := observedAll(expected, 1)
	if err := Verify(expected, observed); err != nil {
		t.Fatalf("Verify rejected fully covered short-circuit outcomes: %v", err)
	}
}

func TestVerifyRequiresLoopExitBeyondBodyIteration(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "loop.go", `package sample

func run(flag bool) {
    for flag {
        flag = false
    }
}
`)

	expected, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	if len(expected) != 2 {
		t.Fatalf("Inventory returned %d outcomes, want 2", len(expected))
	}

	observed := map[string]uint64{"sample:loop.go:4:5:loop-body": 1}
	err = Verify(expected, observed)
	if err == nil {
		t.Fatal("Verify accepted a loop body without a loop-exit outcome")
	}
	const exitID = "sample:loop.go:4:5:loop-exit"
	if !strings.Contains(err.Error(), exitID) {
		t.Fatalf("Verify error does not require %q: %v", exitID, err)
	}
}

func TestVerifyUsesFixedInventoryUnderChangingHits(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "decisions.go", decisionsSource)

	inventory, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	if len(inventory) != 17 {
		t.Fatalf("Inventory returned %d outcomes, want 17", len(inventory))
	}

	again, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory again: %v", err)
	}
	if len(again) != len(inventory) {
		t.Fatalf("denominator changed between inventories: %d vs %d", len(inventory), len(again))
	}

	for _, hits := range []uint64{1, 1000} {
		if err := Verify(inventory, observedAll(inventory, hits)); err != nil {
			t.Fatalf("Verify rejected a complete denominator with %d hits: %v", hits, err)
		}
	}

	observed := observedAll(inventory, 1)
	delete(observed, inventory[0].ID())
	if err := Verify(inventory, observed); err == nil {
		t.Fatal("Verify accepted an unseen outcome from the fixed denominator")
	}

	third, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory third: %v", err)
	}
	if len(third) != len(inventory) {
		t.Fatalf("denominator changed after hit data: %d vs %d", len(inventory), len(third))
	}
}
