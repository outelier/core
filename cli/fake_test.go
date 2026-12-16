package cli

import (
	"context"
	"testing"
)

type fakeApp struct {
	version         string
	stem            string
	starter         []byte
	validateErr     error
	validateSection []byte
	validateCWD     string
	doctor          Report
	doctorErr       error
	runErr          error
	runWrite        func(Invocation)
	runInv          Invocation
}

func (a *fakeApp) Name() string    { return "outflow" }
func (a *fakeApp) Version() string { return a.version }
func (a *fakeApp) ConfigStem() string {
	if a.stem == "" {
		return "outflow"
	}
	return a.stem
}
func (a *fakeApp) StarterConfig() []byte { return a.starter }
func (a *fakeApp) ValidateConfig(section []byte, cwd string) error {
	a.validateSection, a.validateCWD = append([]byte(nil), section...), cwd
	return a.validateErr
}
func (a *fakeApp) Doctor(_ context.Context, _ Invocation) (Report, error) {
	return a.doctor, a.doctorErr
}
func (a *fakeApp) Run(_ context.Context, inv Invocation) error {
	a.runInv = inv
	if a.runWrite != nil {
		a.runWrite(inv)
	}
	return a.runErr
}

func execute(t *testing.T, app *fakeApp, args ...string) (int, string, string) {
	return executeWithOpen(t, defaultOpenExclusive, app, args...)
}

func executeWithOpen(t *testing.T, open openExclusive, app *fakeApp, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut testBuffer
	code := runWithOpen(context.Background(), args, Streams{Out: &out, Err: &errOut}, app, open)
	return code, out.String(), errOut.String()
}

type testBuffer []byte

func (b *testBuffer) Write(p []byte) (int, error) { *b = append(*b, p...); return len(p), nil }
func (b *testBuffer) String() string              { return string(*b) }

func requireExit(t *testing.T, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("exit = %d, want %d", got, want)
	}
}
