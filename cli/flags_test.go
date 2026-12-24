package cli

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestParseFlagsEqualsAndSpace(t *testing.T) {
	got, err := parse([]string{"--cwd", "/tmp", "--config=/x", "run"}, Streams{})
	if err != nil {
		t.Fatal(err)
	}
	if got.inv.CWD != "/tmp" || got.inv.ConfigPath != "/x" || !reflect.DeepEqual(got.inv.Args, []string{"run"}) {
		t.Fatalf("parsed=%#v", got)
	}
}

func TestParseFlagsTerminator(t *testing.T) {
	got, err := parse([]string{"--json", "run", "--", "--config", "x"}, Streams{})
	if err != nil {
		t.Fatal(err)
	}
	if !got.inv.JSON || !reflect.DeepEqual(got.inv.Args, []string{"run", "--config", "x"}) {
		t.Fatalf("parsed=%#v", got)
	}
}

func TestParseFlagsRejectsMissingValue(t *testing.T) {
	for _, args := range [][]string{{"--config"}, {"--cwd"}, {"--config="}, {"--cwd="}, {"--config", ""}, {"--cwd", ""}} {
		if _, err := parse(args, Streams{}); err == nil {
			t.Fatalf("args=%#v accepted", args)
		}
	}
}

func TestParseFlagsRejectsDashValuesInBothForms(t *testing.T) {
	rejected := [][]string{
		{"--config", "-x"},
		{"--config=-x", "run"},
		{"--cwd=-dir", "run"},
		{"--config=-", "run"},
		{"--cwd=--json", "run"},
	}
	for _, args := range rejected {
		got, err := parse(args, Streams{})
		if err == nil {
			t.Fatalf("parse accepted %#v", args)
		}
		cmdArgs, cmdErr := CommandArgs(args)
		if cmdErr == nil {
			t.Fatalf("CommandArgs accepted %#v", args)
		}
		if err.Error() != cmdErr.Error() {
			t.Fatalf("args=%#v parse error=%q, CommandArgs error=%q", args, err, cmdErr)
		}
		if cmdArgs == nil {
			t.Fatalf("args=%#v CommandArgs returned a nil slice", args)
		}
		if got.inv.CWD != "" || got.inv.ConfigPath != "" {
			t.Fatalf("args=%#v parsed=%#v", args, got)
		}
	}

	accepted := []struct {
		args       []string
		wantArgs   []string
		wantCWD    string
		wantConfig string
	}{
		{args: []string{"--config=relative.yaml", "run"}, wantArgs: []string{"run"}, wantConfig: "relative.yaml"},
		{args: []string{"--cwd=/absolute/path", "run"}, wantArgs: []string{"run"}, wantCWD: "/absolute/path"},
	}
	for _, tc := range accepted {
		got, err := parse(tc.args, Streams{})
		if err != nil {
			t.Fatalf("parse rejected %#v: %v", tc.args, err)
		}
		cmdArgs, cmdErr := CommandArgs(tc.args)
		if cmdErr != nil {
			t.Fatalf("CommandArgs rejected %#v: %v", tc.args, cmdErr)
		}
		if !slices.Equal(got.inv.Args, tc.wantArgs) || !slices.Equal(cmdArgs, tc.wantArgs) {
			t.Fatalf("args=%#v parse=%#v CommandArgs=%#v", tc.args, got.inv.Args, cmdArgs)
		}
		if got.inv.CWD != tc.wantCWD || got.inv.ConfigPath != tc.wantConfig {
			t.Fatalf("args=%#v CWD=%q ConfigPath=%q", tc.args, got.inv.CWD, got.inv.ConfigPath)
		}
	}
}

func TestParseFlagsLeavesProductArgs(t *testing.T) {
	got, err := parse([]string{"--unknown", "value", "run", "--flag", "value"}, Streams{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.inv.Args, []string{"--unknown", "value", "run", "--flag", "value"}) {
		t.Fatalf("args=%#v", got.inv.Args)
	}
}

func TestParseFlagsHelpVersionEarly(t *testing.T) {
	for _, flag := range []string{"--help", "--version"} {
		got, err := parse([]string{"unknown", flag}, Streams{})
		if err != nil {
			t.Fatal(err)
		}
		if flag == "--help" && !got.help || flag == "--version" && !got.version {
			t.Fatalf("flag=%s parsed=%#v", flag, got)
		}
	}
}

type sharedScanCase struct {
	name        string
	args        []string
	wantArgs    []string
	wantErr     bool
	wantHelp    bool
	wantVersion bool
	wantJSON    bool
	wantCWD     string
	wantConfig  string
}

var sharedScanCases = []sharedScanCase{
	{
		name:     "json before command",
		args:     []string{"--json", "run-on-staged", "--scope", "src"},
		wantArgs: []string{"run-on-staged", "--scope", "src"},
		wantJSON: true,
	},
	{
		name:       "cwd and config",
		args:       []string{"--cwd", "repo", "--config=outflow.yaml", "run-on-staged"},
		wantArgs:   []string{"run-on-staged"},
		wantCWD:    "repo",
		wantConfig: "outflow.yaml",
	},
	{
		name:     "json after command",
		args:     []string{"run-on-staged", "--json", "recover"},
		wantArgs: []string{"run-on-staged", "recover"},
		wantJSON: true,
	},
	{
		name:     "globals only",
		args:     []string{"--json", "--cwd", "repo"},
		wantArgs: []string{},
		wantJSON: true,
		wantCWD:  "repo",
	},
	{
		name:     "terminator stops global parsing",
		args:     []string{"--", "--json", "--cwd", "repo", "run"},
		wantArgs: []string{"--json", "--cwd", "repo", "run"},
	},
	{
		name:     "second terminator preserved",
		args:     []string{"--", "--", "run"},
		wantArgs: []string{"--", "run"},
	},
	{
		name:     "json with suffix is not global",
		args:     []string{"--json=1", "run"},
		wantArgs: []string{"--json=1", "run"},
	},
	{
		name:     "product flag before command",
		args:     []string{"--scope", "recover"},
		wantArgs: []string{"--scope", "recover"},
	},
	{
		name:       "last value wins",
		args:       []string{"--cwd", "one", "--cwd", "two", "--config=a", "--config", "b", "run"},
		wantArgs:   []string{"run"},
		wantCWD:    "two",
		wantConfig: "b",
	},
	{
		name:     "help skips working directory resolution",
		args:     []string{"--help", "--cwd", "missing"},
		wantArgs: []string{},
		wantHelp: true,
		wantCWD:  "missing",
	},
	{
		name:        "version before help",
		args:        []string{"--version", "--help"},
		wantArgs:    []string{},
		wantHelp:    true,
		wantVersion: true,
	},
	{
		name:     "missing value after help",
		args:     []string{"--help", "--cwd"},
		wantArgs: []string{},
		wantErr:  true,
		wantHelp: true,
	},
	{
		name:        "dash value after version",
		args:        []string{"--version", "--cwd", "-x"},
		wantArgs:    []string{},
		wantErr:     true,
		wantVersion: true,
	},
	{
		name:     "cwd missing value",
		args:     []string{"--cwd"},
		wantArgs: []string{},
		wantErr:  true,
	},
	{
		name:     "config empty value",
		args:     []string{"--config="},
		wantArgs: []string{},
		wantErr:  true,
	},
	{
		name:     "malformed cwd equals before json",
		args:     []string{"--cwd=", "--json"},
		wantArgs: []string{},
		wantErr:  true,
	},
	{
		name:     "malformed config equals before json",
		args:     []string{"--config=", "--json"},
		wantArgs: []string{},
		wantErr:  true,
	},
	{
		name:     "dash cwd equals before json",
		args:     []string{"--cwd=-dir", "--json"},
		wantArgs: []string{},
		wantErr:  true,
	},
	{
		name:     "dash config equals before json",
		args:     []string{"--config=-x", "--json"},
		wantArgs: []string{},
		wantErr:  true,
	},
	{
		name:     "dash cwd equals after json",
		args:     []string{"--json", "--cwd=-dir", "run"},
		wantArgs: []string{},
		wantErr:  true,
		wantJSON: true,
	},
	{
		name:     "malformed config equals after json",
		args:     []string{"--json", "--config="},
		wantArgs: []string{},
		wantErr:  true,
		wantJSON: true,
	},
	{
		name:     "verbose and quiet conflict",
		args:     []string{"--verbose", "--quiet", "run-on-staged"},
		wantArgs: []string{"run-on-staged"},
		wantErr:  true,
	},
	{
		name:     "verbose and quiet conflict before json",
		args:     []string{"--verbose", "--quiet", "--json", "run-on-staged"},
		wantArgs: []string{"run-on-staged"},
		wantErr:  true,
		wantJSON: true,
	},
	{
		name:     "verbose and quiet conflict after json",
		args:     []string{"--json", "--verbose", "--quiet", "run-on-staged"},
		wantArgs: []string{"run-on-staged"},
		wantErr:  true,
		wantJSON: true,
	},
	{
		name:     "json before missing cwd value",
		args:     []string{"--json", "--cwd"},
		wantArgs: []string{},
		wantErr:  true,
		wantJSON: true,
	},
	{
		name:     "missing cwd value before json",
		args:     []string{"--cwd", "--json"},
		wantArgs: []string{},
		wantErr:  true,
	},
}

func TestCommandArgs(t *testing.T) {
	oldGetwd, oldAbs := currentWorkingDirectory, absolutePath
	defer func() { currentWorkingDirectory, absolutePath = oldGetwd, oldAbs }()
	currentWorkingDirectory = func() (string, error) {
		t.Fatal("CommandArgs resolved the working directory")
		return "", nil
	}
	absolutePath = func(string) (string, error) {
		t.Fatal("CommandArgs resolved an absolute path")
		return "", nil
	}

	for _, tc := range sharedScanCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parse(tc.args, Streams{})
			args, cmdErr := CommandArgs(tc.args)

			if (err != nil) != (cmdErr != nil) {
				t.Fatalf("parse error=%v, CommandArgs error=%v", err, cmdErr)
			}
			if err != nil && err.Error() != cmdErr.Error() {
				t.Fatalf("parse error=%q, CommandArgs error=%q", err, cmdErr)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v, wantErr=%t", err, tc.wantErr)
			}
			if !slices.Equal(got.inv.Args, args) {
				t.Fatalf("parse args=%#v, CommandArgs args=%#v", got.inv.Args, args)
			}
			if args == nil {
				t.Fatal("CommandArgs returned a nil slice")
			}
			if !slices.Equal(args, tc.wantArgs) {
				t.Fatalf("CommandArgs args=%#v, want %#v", args, tc.wantArgs)
			}
			if got.help != tc.wantHelp {
				t.Fatalf("parse help=%t, want %t", got.help, tc.wantHelp)
			}
			if got.version != tc.wantVersion {
				t.Fatalf("parse version=%t, want %t", got.version, tc.wantVersion)
			}
			if got.inv.JSON != tc.wantJSON {
				t.Fatalf("parse JSON=%t, want %t", got.inv.JSON, tc.wantJSON)
			}
			if got.inv.CWD != tc.wantCWD {
				t.Fatalf("parse CWD=%q, want %q", got.inv.CWD, tc.wantCWD)
			}
			if got.inv.ConfigPath != tc.wantConfig {
				t.Fatalf("parse ConfigPath=%q, want %q", got.inv.ConfigPath, tc.wantConfig)
			}
		})
	}
}

func TestResolveCWDInjectedErrors(t *testing.T) {
	oldGetwd, oldAbs := currentWorkingDirectory, absolutePath
	defer func() { currentWorkingDirectory, absolutePath = oldGetwd, oldAbs }()
	currentWorkingDirectory = func() (string, error) { return "", errors.New("getwd") }
	if _, err := resolveCWD(""); err == nil {
		t.Fatal("getwd error ignored")
	}
	currentWorkingDirectory = oldGetwd
	absolutePath = func(string) (string, error) { return "", errors.New("abs") }
	if _, err := resolveCWD("relative"); err == nil {
		t.Fatal("abs error ignored")
	}
}

func TestRunHelpUsesOutput(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Run(context.Background(), []string{"--help"}, Streams{Out: &out, Err: &errOut}, &fakeApp{}); code != ExitOK {
		t.Fatal(code)
	}
}
