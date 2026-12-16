package cli

type RecoveryError struct{ Err error }

func (e *RecoveryError) Error() string { return e.Err.Error() }
func (e *RecoveryError) Unwrap() error { return e.Err }

type UsageError struct{ Err error }

func (e *UsageError) Error() string { return e.Err.Error() }
func (e *UsageError) Unwrap() error { return e.Err }

// ExitCodeError maps a product-chosen nonzero exit code in the portable range
// 1-255. Usage, lock, and recovery errors take precedence over its code.
type ExitCodeError struct {
	Code int
	Err  error
}

func (e *ExitCodeError) Error() string {
	if e == nil || e.Err == nil {
		return "exit code error"
	}
	return e.Err.Error()
}

func (e *ExitCodeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

const (
	ExitOK       = 0
	ExitError    = 1
	ExitUsage    = 2
	ExitRecovery = 3
	ExitLock     = 4
)
