package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/outelier/core/cli"
)

type contractApp struct {
	runErr error
	runInv cli.Invocation
}

func (a *contractApp) Name() string                        { return "acceptance" }
func (a *contractApp) Version() string                     { return "0.1.2" }
func (a *contractApp) ConfigStem() string                  { return "acceptance" }
func (a *contractApp) StarterConfig() []byte               { return []byte("acceptance:\n") }
func (a *contractApp) ValidateConfig([]byte, string) error { return nil }
func (a *contractApp) Doctor(context.Context, cli.Invocation) (cli.Report, error) {
	return cli.Report{}, nil
}
func (a *contractApp) Run(_ context.Context, inv cli.Invocation) error {
	a.runInv = inv
	return a.runErr
}

type policyApp struct {
	contractApp
	kind    string
	message string
}

func (a *policyApp) JSONError(int) (string, string, bool) {
	return a.kind, a.message, true
}

func runCLI(args []string, app cli.App) (int, string, string) {
	var out, errOut bytes.Buffer
	code := cli.Run(
		context.Background(),
		args,
		cli.Streams{In: strings.NewReader(""), Out: &out, Err: &errOut},
		app,
	)
	return code, out.String(), errOut.String()
}

type errorEnvelope struct {
	SchemaVersion int `json:"schema_version"`
	Error         struct {
		Kind    string `json:"kind"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeEnvelope(t *testing.T, output string) errorEnvelope {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal([]byte(output), &envelope); err != nil {
		t.Fatalf("decode JSON error envelope %q: %v", output, err)
	}
	return envelope
}

func TestExportedCLIJSONErrorBoundary(t *testing.T) {
	tests := []struct {
		name        string
		err         error
		wantCode    int
		wantKind    string
		wantMessage string
		wantStderr  string
	}{
		{
			name:        "operational error",
			err:         errors.New("boom"),
			wantCode:    cli.ExitError,
			wantKind:    "operational",
			wantMessage: "command failed",
			wantStderr:  "boom\n",
		},
		{
			name:        "usage error",
			err:         &cli.UsageError{Err: errors.New("bad usage")},
			wantCode:    cli.ExitUsage,
			wantKind:    "usage",
			wantMessage: "invalid command usage",
			wantStderr:  "bad usage\n",
		},
		{
			name:        "recovery error",
			err:         &cli.RecoveryError{Err: errors.New("recover first")},
			wantCode:    cli.ExitRecovery,
			wantKind:    "recovery_required",
			wantMessage: "recovery required",
			wantStderr:  "recover first\n",
		},
		{
			name:        "product exit code",
			err:         &cli.ExitCodeError{Code: 7, Err: errors.New("custom failure")},
			wantCode:    7,
			wantKind:    "operational",
			wantMessage: "command failed",
			wantStderr:  "custom failure\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI([]string{"--json", "run"}, &contractApp{runErr: tc.err})
			if code != tc.wantCode {
				t.Fatalf("exit code = %d, want %d", code, tc.wantCode)
			}
			if errOut != tc.wantStderr {
				t.Fatalf("stderr = %q, want %q", errOut, tc.wantStderr)
			}
			if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
				t.Fatalf("stdout envelope framing = %q", out)
			}
			envelope := decodeEnvelope(t, out)
			if envelope.SchemaVersion != 1 {
				t.Fatalf("schema_version = %d, want 1", envelope.SchemaVersion)
			}
			if envelope.Error.Kind != tc.wantKind || envelope.Error.Message != tc.wantMessage {
				t.Fatalf(
					"error = %+v, want kind %q message %q",
					envelope.Error, tc.wantKind, tc.wantMessage,
				)
			}
		})
	}
}

func TestExportedCLIJSONErrorPolicyBoundary(t *testing.T) {
	t.Run("product kind is used for a custom exit code", func(t *testing.T) {
		app := &policyApp{contractApp: contractApp{runErr: &cli.ExitCodeError{Code: 7, Err: errors.New("conflict")}}, kind: "conflict", message: "artifact exists"}
		code, out, _ := runCLI([]string{"--json", "run"}, app)
		if code != 7 {
			t.Fatalf("exit code = %d, want 7", code)
		}
		envelope := decodeEnvelope(t, out)
		if envelope.Error.Kind != "conflict" || envelope.Error.Message != "artifact exists" {
			t.Fatalf("error = %+v", envelope.Error)
		}
	})
	t.Run("policy cannot spoof recovery_required", func(t *testing.T) {
		app := &policyApp{contractApp: contractApp{runErr: &cli.ExitCodeError{Code: 7, Err: errors.New("conflict")}}, kind: "recovery_required", message: "spoofed"}
		code, out, _ := runCLI([]string{"--json", "run"}, app)
		if code != 7 {
			t.Fatalf("exit code = %d, want 7", code)
		}
		envelope := decodeEnvelope(t, out)
		if envelope.Error.Kind != "operational" || envelope.Error.Message != "command failed" {
			t.Fatalf("error = %+v, want default operational envelope", envelope.Error)
		}
	})
}

func TestExportedCLIJSONParseAndCWDErrorsEmitEnvelope(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{name: "empty cwd equals", args: []string{"--json", "--cwd="}, wantStderr: "--cwd requires a value\n"},
		{name: "empty config equals", args: []string{"--json", "--config="}, wantStderr: "--config requires a value\n"},
		{name: "dash cwd separate", args: []string{"--json", "--cwd", "-repo"}, wantStderr: "--cwd requires a value\n"},
		{name: "dash config separate", args: []string{"--json", "--config", "-x"}, wantStderr: "--config requires a value\n"},
		{name: "missing cwd directory", args: []string{"--json", "--cwd=/nonexistent-acceptance-dir", "run"}, wantStderr: "invalid working directory\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runCLI(tc.args, &contractApp{})
			if code != cli.ExitUsage {
				t.Fatalf("exit code = %d, want %d", code, cli.ExitUsage)
			}
			if errOut != tc.wantStderr {
				t.Fatalf("stderr = %q, want %q", errOut, tc.wantStderr)
			}
			envelope := decodeEnvelope(t, out)
			if envelope.SchemaVersion != 1 || envelope.Error.Kind != "usage" || envelope.Error.Message != "invalid command usage" {
				t.Fatalf("envelope = %+v", envelope)
			}
		})
	}
}

func TestExportedCLIStrictValueFlags(t *testing.T) {
	accepted := []struct {
		name string
		args []string
		want []string
	}{
		{name: "separate cwd", args: []string{"--cwd", "repo", "run", "--scope", "src"}, want: []string{"run", "--scope", "src"}},
		{name: "equals cwd", args: []string{"--cwd=repo", "run"}, want: []string{"run"}},
		{name: "separate config", args: []string{"--config", "acceptance.yaml", "run"}, want: []string{"run"}},
		{name: "equals config", args: []string{"--config=acceptance.yaml", "run"}, want: []string{"run"}},
		{name: "mixed forms", args: []string{"--cwd", "one", "--cwd=two", "--config=first.yaml", "--config", "second.yaml", "run"}, want: []string{"run"}},
		{name: "terminator", args: []string{"--", "--cwd=repo", "run"}, want: []string{"--cwd=repo", "run"}},
	}
	for _, tc := range accepted {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cli.CommandArgs(tc.args)
			if err != nil {
				t.Fatalf("CommandArgs(%#v) error = %v", tc.args, err)
			}
			if got == nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("CommandArgs(%#v) = %#v, want %#v", tc.args, got, tc.want)
			}
		})
	}
	rejected := []struct {
		name       string
		args       []string
		wantSubstr string
	}{
		{name: "missing separate cwd value", args: []string{"--cwd"}, wantSubstr: "--cwd requires a value"},
		{name: "missing separate config value", args: []string{"--config"}, wantSubstr: "--config requires a value"},
		{name: "empty equals cwd", args: []string{"--cwd=", "run"}, wantSubstr: "--cwd requires a value"},
		{name: "empty equals config", args: []string{"--config=", "run"}, wantSubstr: "--config requires a value"},
		{name: "dash cwd separate", args: []string{"--cwd", "-repo", "run"}, wantSubstr: "--cwd requires a value"},
		{name: "dash cwd equals", args: []string{"--cwd=-repo", "run"}, wantSubstr: "--cwd requires a value"},
		{name: "dash config separate", args: []string{"--config", "--json", "run"}, wantSubstr: "--config requires a value"},
		{name: "dash config equals", args: []string{"--config=--json", "run"}, wantSubstr: "--config requires a value"},
		{name: "empty separate cwd", args: []string{"--cwd", "", "run"}, wantSubstr: "--cwd requires a value"},
		{name: "conflicting output modes", args: []string{"--verbose", "--quiet", "run"}, wantSubstr: "cannot be combined"},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			got, err := cli.CommandArgs(tc.args)
			if err == nil {
				t.Fatalf("CommandArgs(%#v) accepted", tc.args)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("CommandArgs(%#v) error = %q, want substring %q", tc.args, err, tc.wantSubstr)
			}
			if got == nil {
				t.Fatalf("CommandArgs(%#v) returned a nil slice with error %v", tc.args, err)
			}
		})
	}
}

func TestExportedCLIValueFlagsReachInvocation(t *testing.T) {
	dir := t.TempDir()
	forms := []struct {
		name string
		args []string
	}{
		{name: "separate", args: []string{"--cwd", dir, "--config", "acceptance.yaml", "run"}},
		{name: "equals", args: []string{"--cwd=" + dir, "--config=acceptance.yaml", "run"}},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			app := &contractApp{}
			code, out, errOut := runCLI(form.args, app)
			if code != cli.ExitOK {
				t.Fatalf("exit code = %d, want %d", code, cli.ExitOK)
			}
			if out != "" || errOut != "" {
				t.Fatalf("output = %q, stderr = %q, want both empty", out, errOut)
			}
			if app.runInv.CWD != dir {
				t.Fatalf("CWD = %q, want %q", app.runInv.CWD, dir)
			}
			if app.runInv.ConfigPath != "acceptance.yaml" {
				t.Fatalf("ConfigPath = %q, want %q", app.runInv.ConfigPath, "acceptance.yaml")
			}
			if !reflect.DeepEqual(app.runInv.Args, []string{"run"}) {
				t.Fatalf("Args = %#v, want [run]", app.runInv.Args)
			}
		})
	}
}
