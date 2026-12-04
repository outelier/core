package cli

import (
	"bytes"
	"context"
	"errors"
	"reflect"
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
	for _, args := range [][]string{{"--config"}, {"--cwd"}, {"--config="}, {"--cwd="}} {
		if _, err := parse(args, Streams{}); err == nil {
			t.Fatalf("args=%#v accepted", args)
		}
	}
}

func TestParseFlagsRequiresEqualsForDashValue(t *testing.T) {
	if _, err := parse([]string{"--config", "-x"}, Streams{}); err == nil {
		t.Fatal("dash value accepted without equals")
	}
	got, err := parse([]string{"--config=-x", "run"}, Streams{})
	if err != nil {
		t.Fatal(err)
	}
	if got.inv.ConfigPath != "-x" {
		t.Fatalf("path=%q", got.inv.ConfigPath)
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
