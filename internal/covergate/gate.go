package covergate

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Verify requires every expected outcome to be observed at least once and
// rejects observations that are not in the fixed inventory. It never derives
// or relaxes expectations from observed data.
//
// A non-nil empty inventory is valid: it means the selected production sources
// contain no decisions, so Verify accepts no observed IDs. A nil inventory is
// missing input and always fails; F2b must validate that an explicit report and
// source set exist instead of passing an absent report as an empty inventory.
func Verify(expected []Outcome, observed map[string]uint64) error {
	if expected == nil {
		return errors.New("covergate: nil expected inventory; a missing inventory never verifies")
	}

	required := make(map[string]struct{}, len(expected))
	for _, outcome := range expected {
		if err := outcome.validate(); err != nil {
			return fmt.Errorf("covergate: invalid expected outcome %+v: %w", outcome, err)
		}
		id := outcome.ID()
		if _, ok := required[id]; ok {
			return fmt.Errorf("covergate: duplicate expected outcome %q", id)
		}
		required[id] = struct{}{}
	}

	ids := make([]string, 0, len(required))
	for id := range required {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var missing, zero, unexpected []string
	for _, id := range ids {
		hits, ok := observed[id]
		switch {
		case !ok:
			missing = append(missing, id)
		case hits == 0:
			zero = append(zero, id)
		}
	}
	for id := range observed {
		if _, ok := required[id]; !ok {
			unexpected = append(unexpected, id)
		}
	}
	sort.Strings(unexpected)

	if len(missing) == 0 && len(zero) == 0 && len(unexpected) == 0 {
		return nil
	}

	var message strings.Builder
	message.WriteString("covergate: coverage verification failed")
	if len(missing) > 0 {
		fmt.Fprintf(&message, "; missing=%s", strings.Join(missing, ","))
	}
	if len(zero) > 0 {
		fmt.Fprintf(&message, "; zero=%s", strings.Join(zero, ","))
	}
	if len(unexpected) > 0 {
		fmt.Fprintf(&message, "; unexpected=%s", strings.Join(unexpected, ","))
	}
	return errors.New(message.String())
}
