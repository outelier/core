package acceptance

import "testing"

func TestVerdictPassAtThreshold(t *testing.T) {
	if got := Verdict(5, 5); got != "pass" {
		t.Fatalf("Verdict(5, 5) = %q, want %q", got, "pass")
	}
}

func TestVerdictFailBelowThreshold(t *testing.T) {
	if got := Verdict(4, 5); got != "fail" {
		t.Fatalf("Verdict(4, 5) = %q, want %q", got, "fail")
	}
}
