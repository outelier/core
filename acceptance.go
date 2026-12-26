// Package acceptance is an independent Core consumer acceptance fixture.
package acceptance

// Verdict reports whether value meets threshold.
func Verdict(value, threshold int) string {
	if value >= threshold {
		return "pass"
	}
	return "fail"
}
