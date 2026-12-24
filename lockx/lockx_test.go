package lockx

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Worst-case HeldError.Error() length on 64-bit: two quoted diagnostic
// fields (2 quotes + 64 printable runes * 4 UTF-8 bytes + "..." = 261 bytes
// each), a 19-digit positive PID, a 20-byte RFC 3339 UTC timestamp, and the
// fixed labels.
const worstCaseHeldDiagnosticBytes = 610

const validOwnerJSON = `{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`

func TestMain(m *testing.M) {
	if os.Getenv("LOCKX_HELPER") != "" {
		if err := helper(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func stubSeam[T any](t *testing.T, target *T, value T) func() {
	t.Helper()
	original := *target
	*target = value
	restore := func() { *target = original }
	t.Cleanup(restore)
	return restore
}

func TestLockxSecondAcquireReturnsErrHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startHolder(t, path, "hold", "outflow hooks")

	second, err := Acquire(path, "outflow run-on-staged")
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("second acquire error = %v, want ErrHeld", err)
	}
	if second != nil {
		t.Fatal("second acquire returned a closer")
	}
	h.release(t)

	third, err := Acquire(path, "outlease")
	if err != nil {
		t.Fatal(err)
	}
	if err := third.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxReleasesOnProcessDeath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	h := startHolder(t, path, "exit", "outflow hooks")
	h.wait(t)

	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxKeepsLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("lock mode = %s, want regular file", info.Mode())
	}
	closer, err = Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxRejectsUnsafePath(t *testing.T) {
	if closer, err := Acquire("", "outflow hooks"); err == nil || closer != nil {
		t.Fatalf("empty path result = %v, %v", closer, err)
	}
	dir := t.TempDir()
	if closer, err := Acquire(dir, "outflow hooks"); err == nil || closer != nil {
		t.Fatalf("directory result = %v, %v", closer, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unsafe acquire created %d entries", len(entries))
	}
}

func TestLockxRejectsFinalSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "lease.lock")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink fixture: %v", err)
	}
	closer, err := Acquire(link, "outflow hooks")
	if err == nil || closer != nil {
		t.Fatalf("symlink acquire result = %v, %v", closer, err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireMetadataAndContention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	command := "outflow hooks"
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	h := startHolder(t, path, "hold", command)
	holderPID := h.cmd.Process.Pid

	metadata, err := readMetadataFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata) == 0 || len(metadata) > metadataLimit {
		t.Fatalf("metadata length = %d, want 1..%d", len(metadata), metadataLimit)
	}
	assertValidMetadataJSON(t, metadata)
	var decoded Owner
	if err := json.Unmarshal(metadata, &decoded); err != nil {
		t.Fatalf("decode generated metadata: %v", err)
	}
	if decoded.PID != holderPID || decoded.Command != command || decoded.Hostname != hostname {
		t.Fatalf("generated owner = %#v, want pid=%d command=%q hostname=%q", decoded, holderPID, command, hostname)
	}
	if decoded.StartedAt.IsZero() || time.Since(decoded.StartedAt) > 5*time.Minute || time.Until(decoded.StartedAt) > 5*time.Minute {
		t.Fatalf("generated started_at = %v, want recent UTC time", decoded.StartedAt)
	}

	closer, err := Acquire(path, "outflow run-on-staged")
	if closer != nil {
		t.Fatalf("contending acquire returned closer %v", closer)
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire error = %v, want ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("contending acquire error = %T, want *HeldError", err)
	}
	if held.Owner == nil {
		t.Fatal("contending acquire omitted available owner details")
	}
	if held.Owner.PID != holderPID || held.Owner.Command != command || held.Owner.Hostname != hostname {
		t.Fatalf("contender owner = %#v, want pid=%d command=%q hostname=%q", held.Owner, holderPID, command, hostname)
	}
	if !held.Owner.StartedAt.Equal(decoded.StartedAt) {
		t.Fatalf("contender started_at = %v, want %v", held.Owner.StartedAt, decoded.StartedAt)
	}
	message := held.Error()
	for _, part := range []string{"pid=", command, "started_at=", "hostname="} {
		if !strings.Contains(message, part) {
			t.Fatalf("HeldError.Error() = %q, want it to contain %q", message, part)
		}
	}

	after, err := readMetadataFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, metadata) {
		t.Fatalf("contention changed metadata:\n before %q\n after  %q", metadata, after)
	}
	h.release(t)

	reacquired, err := Acquire(path, "outflow run-on-staged")
	if err != nil {
		t.Fatal(err)
	}
	if err := reacquired.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireInvalidMetadataOnContention(t *testing.T) {
	missing := func(field string) []byte {
		switch field {
		case "pid":
			return []byte(`{"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)
		case "command":
			return []byte(`{"pid":1234,"started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)
		case "started_at":
			return []byte(`{"pid":1234,"command":"outflow hooks","hostname":"holder-host"}`)
		case "hostname":
			return []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z"}`)
		default:
			t.Fatalf("unknown field %q", field)
			return nil
		}
	}
	cases := []struct {
		name     string
		metadata []byte
	}{
		{name: "unavailable", metadata: nil},
		{name: "truncated", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z"`)},
		{name: "malformed-first-byte", metadata: []byte(`xnot-json`)},
		{name: "null", metadata: []byte(`null`)},
		{name: "empty-object", metadata: []byte(`{}`)},
		{name: "missing-pid", metadata: missing("pid")},
		{name: "missing-command", metadata: missing("command")},
		{name: "missing-started-at", metadata: missing("started_at")},
		{name: "missing-hostname", metadata: missing("hostname")},
		{name: "pid-zero", metadata: []byte(`{"pid":0,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "pid-negative", metadata: []byte(`{"pid":-1,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "pid-string", metadata: []byte(`{"pid":"1234","command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "pid-fraction", metadata: []byte(`{"pid":12.5,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "pid-null", metadata: []byte(`{"pid":null,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "command-number", metadata: []byte(`{"pid":1234,"command":7,"started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "command-null", metadata: []byte(`{"pid":1234,"command":null,"started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "started-at-invalid", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14 10:11:12","hostname":"holder-host"}`)},
		{name: "started-at-number", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":7,"hostname":"holder-host"}`)},
		{name: "started-at-null", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":null,"hostname":"holder-host"}`)},
		{name: "hostname-number", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":7}`)},
		{name: "hostname-null", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":null}`)},
		{name: "unknown-field", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host","extra":true}`)},
		{name: "duplicate-pid", metadata: []byte(`{"pid":1234,"command":"outflow hooks","pid":5678,"started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "duplicate-command", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","command":"other","hostname":"holder-host"}`)},
		{name: "duplicate-started-at", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "duplicate-hostname", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host","hostname":"other-host"}`)},
		{name: "case-variant-pid", metadata: []byte(`{"PID":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "case-variant-command", metadata: []byte(`{"pid":1234,"Command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "case-variant-started-at", metadata: []byte(`{"pid":1234,"command":"outflow hooks","STARTED_AT":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)},
		{name: "case-variant-hostname", metadata: []byte(`{"pid":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","Hostname":"holder-host"}`)},
		{name: "invalid-utf8-value", metadata: []byte("{\"pid\":1234,\"command\":\"\xff\",\"started_at\":\"2026-12-14T10:11:12Z\",\"hostname\":\"holder-host\"}")},
		{name: "invalid-utf8-key", metadata: []byte("{\"pid\":1234,\"command\":\"outflow hooks\",\"started_at\":\"2026-12-14T10:11:12Z\",\"ho\xffstname\":\"holder-host\"}")},
		{name: "trailing-junk", metadata: []byte(validOwnerJSON + ` x`)},
		{name: "trailing-object", metadata: []byte(validOwnerJSON + validOwnerJSON)},
		{name: "malformed-json", metadata: []byte(`{"pid":`)},
		{name: "oversized", metadata: bytes.Repeat([]byte("x"), metadataLimit+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lease.lock")
			h := startRawHolder(t, path, tc.metadata, "hold")
			assertMetadataUnchanged(t, path, tc.metadata)

			closer, err := Acquire(path, "outflow run-on-staged")
			if closer != nil {
				t.Fatalf("contending acquire returned closer %v", closer)
			}
			if !errors.Is(err, ErrHeld) {
				t.Fatalf("contending acquire error = %v, want ErrHeld", err)
			}
			var held *HeldError
			if !errors.As(err, &held) {
				t.Fatalf("contending acquire error = %T, want *HeldError", err)
			}
			if held.Owner != nil {
				t.Fatalf("invalid metadata yielded owner %#v, want nil", held.Owner)
			}
			if held.Error() != ErrHeld.Error() {
				t.Fatalf("HeldError.Error() = %q, want fallback %q", held.Error(), ErrHeld.Error())
			}
			assertMetadataUnchanged(t, path, tc.metadata)
			h.release(t)
		})
	}

	t.Run("observably-changing", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "lease.lock")
		metadata := []byte(validOwnerJSON)
		h := startRawHolder(t, path, metadata, "hold")
		calls := 0
		first := []byte(validOwnerJSON)
		second := []byte(`{"pid":5678,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`)
		restore := stubSeam(t, &readOwnerSnapshot, func(lockIO) ([]byte, error) {
			calls++
			if calls == 1 {
				return first, nil
			}
			return second, nil
		})
		closer, err := Acquire(path, "outflow run-on-staged")
		restore()
		if closer != nil {
			t.Fatalf("contending acquire returned closer %v", closer)
		}
		if !errors.Is(err, ErrHeld) {
			t.Fatalf("contending acquire error = %v, want ErrHeld", err)
		}
		var held *HeldError
		if !errors.As(err, &held) {
			t.Fatalf("contending acquire error = %T, want *HeldError", err)
		}
		if held.Owner != nil {
			t.Fatalf("changing metadata yielded owner %#v, want nil", held.Owner)
		}
		if calls != 2 {
			t.Fatalf("metadata reads = %d, want 2", calls)
		}
		h.release(t)
	})
}

func TestAcquireContentionReadFailures(t *testing.T) {
	injected := errors.New("injected read failure")
	for _, tc := range []struct {
		name  string
		fail  func(call int) error
		calls int
	}{
		{name: "first-read", fail: func(int) error { return injected }, calls: 1},
		{name: "second-read", fail: func(call int) error {
			if call == 2 {
				return injected
			}
			return nil
		}, calls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lease.lock")
			metadata := []byte(validOwnerJSON)
			h := startRawHolder(t, path, metadata, "hold")
			calls := 0
			restore := stubSeam(t, &readOwnerSnapshot, func(lockIO) ([]byte, error) {
				calls++
				if err := tc.fail(calls); err != nil {
					return nil, err
				}
				return []byte(validOwnerJSON), nil
			})
			closer, err := Acquire(path, "outflow run-on-staged")
			restore()
			if closer != nil {
				t.Fatalf("contending acquire returned closer %v", closer)
			}
			if !errors.Is(err, ErrHeld) {
				t.Fatalf("contending acquire error = %v, want ErrHeld", err)
			}
			var held *HeldError
			if !errors.As(err, &held) {
				t.Fatalf("contending acquire error = %T, want *HeldError", err)
			}
			if held.Owner != nil {
				t.Fatalf("read failure yielded owner %#v, want nil", held.Owner)
			}
			if calls != tc.calls {
				t.Fatalf("metadata reads = %d, want %d", calls, tc.calls)
			}
			h.release(t)
		})
	}
}

func TestAcquireMetadataAtSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	metadata := append([]byte(validOwnerJSON), bytes.Repeat([]byte(" "), metadataLimit-len(validOwnerJSON))...)
	if len(metadata) != metadataLimit {
		t.Fatalf("metadata length = %d, want %d", len(metadata), metadataLimit)
	}
	h := startRawHolder(t, path, metadata, "hold")
	assertMetadataUnchanged(t, path, metadata)

	closer, err := Acquire(path, "outflow run-on-staged")
	if closer != nil {
		t.Fatalf("contending acquire returned closer %v", closer)
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire error = %v, want ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("contending acquire error = %T, want *HeldError", err)
	}
	if held.Owner == nil || held.Owner.PID != 1234 || held.Owner.Command != "outflow hooks" || held.Owner.Hostname != "holder-host" {
		t.Fatalf("owner at size limit = %#v", held.Owner)
	}
	h.release(t)
}

func TestAcquireMetadataRewriteWhileHeld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	rewritten := []byte(`{"pid":4242,"command":"rewritten","started_at":"2026-12-14T10:11:12Z","hostname":"rewrite-host"}`)
	h := startHolder(t, path, "hold", "outflow hooks", "LOCKX_REWRITE="+base64.StdEncoding.EncodeToString(rewritten))

	readBack, err := readMetadataFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readBack, rewritten) {
		t.Fatalf("rewritten metadata = %q, want %q", readBack, rewritten)
	}

	closer, err := Acquire(path, "outflow run-on-staged")
	if closer != nil {
		t.Fatalf("contending acquire returned closer %v", closer)
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire error = %v, want ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("contending acquire error = %T, want *HeldError", err)
	}
	if held.Owner == nil || held.Owner.PID != 4242 || held.Owner.Command != "rewritten" || held.Owner.Hostname != "rewrite-host" {
		t.Fatalf("rewritten owner = %#v", held.Owner)
	}
	h.release(t)
}

func TestAcquireTruncatesExistingMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 3000), 0600); err != nil {
		t.Fatal(err)
	}
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := readMetadataFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(metadata) >= 3000 {
		t.Fatalf("metadata length = %d, want truncated below 3000", len(metadata))
	}
	assertValidMetadataJSON(t, metadata)
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseClearsOwnerMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	command := "outflow verify"
	closer, err := Acquire(path, command)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := readMetadataFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertValidMetadataJSON(t, metadata)
	var owner Owner
	if err := json.Unmarshal(metadata, &owner); err != nil {
		t.Fatalf("decode owner metadata: %v", err)
	}
	if owner.PID != os.Getpid() || owner.Command != command || owner.Hostname == "" {
		t.Fatalf("owner = %#v, want pid=%d command=%q with hostname", owner, os.Getpid(), command)
	}
	if owner.StartedAt.IsZero() {
		t.Fatal("owner started_at is zero")
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("lock mode = %s, want regular file", info.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatalf("metadata after close = %q (%d bytes), want exactly empty", data, len(data))
	}
}

func TestContentionAfterNormalReleaseReportsNoPreviousOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	firstCommand := "outflow verify"
	first, err := Acquire(path, firstCommand)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	h := startRawHolder(t, path, nil, "hold")
	closer, err := Acquire(path, "outflow hooks")
	if closer != nil {
		t.Fatalf("contending acquire returned closer %v", closer)
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("contending acquire error = %v, want ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("contending acquire error = %T, want *HeldError", err)
	}
	if held.Owner != nil {
		t.Fatalf("contending acquire owner = %#v, want nil", held.Owner)
	}
	if strings.Contains(err.Error(), firstCommand) || strings.Contains(err.Error(), "pid=") {
		t.Fatalf("contending acquire error = %q, must not name previous owner", err)
	}
	h.release(t)
}

func TestWriteOwnerMetadataReplacesPriorBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	old := append([]byte(validOwnerJSON), bytes.Repeat([]byte(" "), 1024)...)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	command := "outflow verify"
	started := time.Date(2026, 12, 14, 10, 11, 12, 0, time.UTC)
	stubSeam(t, &getpidFn, func() int { return 4321 })
	stubSeam(t, &hostnameFn, func() (string, error) { return "new-host", nil })
	stubSeam(t, &nowFn, func() time.Time { return started })
	want, err := json.Marshal(Owner{PID: 4321, Command: command, StartedAt: started, Hostname: "new-host"})
	if err != nil {
		t.Fatal(err)
	}
	closer, err := Acquire(path, command)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, want) {
		t.Fatalf("lock metadata = %q, want exactly %q", data, want)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWriteOwnerMetadataFailureReleasesLease(t *testing.T) {
	injected := errors.New("injected metadata failure")
	t.Run("write-failure-after-clear", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "lease.lock")
		old := append([]byte(validOwnerJSON), bytes.Repeat([]byte(" "), 512)...)
		if err := os.WriteFile(path, old, 0600); err != nil {
			t.Fatal(err)
		}
		failedCommand := "outflow failed"
		recoverWrite := stubSeam(t, &writeOwnerData, func(lockIO, []byte) error { return injected })
		closer, err := Acquire(path, failedCommand)
		recoverWrite()
		if closer != nil || err == nil {
			t.Fatalf("Acquire() = %v, %v; want write failure", closer, err)
		}
		if !errors.Is(err, injected) {
			t.Fatalf("Acquire() error = %v, want wrapped injected failure", err)
		}
		if errors.Is(err, ErrHeld) {
			t.Fatalf("Acquire() error = %v, want non-contention error", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != 0 {
			t.Fatalf("metadata after failed write = %q (%d bytes), want cleared", data, len(data))
		}
		reacquired, err := Acquire(path, "outflow hooks")
		if err != nil {
			t.Fatalf("reacquire after write failure = %v", err)
		}
		metadata, err := readMetadataFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var owner Owner
		if err := json.Unmarshal(metadata, &owner); err != nil {
			t.Fatal(err)
		}
		if owner.Command != "outflow hooks" || owner.Command == failedCommand {
			t.Fatalf("owner command = %q, want reacquiring holder, not failed holder", owner.Command)
		}
		if err := reacquired.Close(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("clear-failure", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "lease.lock")
		old := append([]byte(validOwnerJSON), bytes.Repeat([]byte(" "), 512)...)
		if err := os.WriteFile(path, old, 0600); err != nil {
			t.Fatal(err)
		}
		recoverClear := stubLockClear(t, injected)
		closer, err := Acquire(path, "outflow failed")
		recoverClear()
		if closer != nil || err == nil {
			t.Fatalf("Acquire() = %v, %v; want clear failure", closer, err)
		}
		if !errors.Is(err, injected) {
			t.Fatalf("Acquire() error = %v, want wrapped injected failure", err)
		}
		if errors.Is(err, ErrHeld) {
			t.Fatalf("Acquire() error = %v, want non-contention error", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, old) {
			t.Fatalf("metadata after failed clear = %q, want old bytes preserved", data)
		}
		reacquired, err := Acquire(path, "outflow hooks")
		if err != nil {
			t.Fatalf("reacquire after clear failure = %v", err)
		}
		metadata, err := readMetadataFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertValidMetadataJSON(t, metadata)
		var owner Owner
		if err := json.Unmarshal(metadata, &owner); err != nil {
			t.Fatal(err)
		}
		if owner.Command != "outflow hooks" {
			t.Fatalf("owner command = %q, want reacquiring holder", owner.Command)
		}
		if err := reacquired.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCloseHoldsLeaseUntilDescriptorRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	seamCalled := false
	recoverClose := stubLockCloseHook(t, func() {
		seamCalled = true
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("read metadata at close seam: %v", err)
			return
		}
		if len(data) != 0 {
			t.Errorf("metadata at close seam = %q, want exactly empty", data)
		}
		contending, err := Acquire(path, "outflow contender")
		if contending != nil {
			_ = contending.Close()
			t.Errorf("contending acquire at close seam returned closer %v", contending)
		}
		if !errors.Is(err, ErrHeld) {
			t.Errorf("contending acquire at close seam error = %v, want ErrHeld", err)
		}
	})
	err = closer.Close()
	recoverClose()
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if !seamCalled {
		t.Fatal("close seam was not invoked before descriptor release")
	}
	reacquired, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatalf("reacquire after close = %v", err)
	}
	if err := reacquired.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCloseReportsMetadataClearFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected clear failure")
	closeCalls := 0
	recoverClear := stubLockClear(t, injected)
	recoverClose := stubLockClose(t, nil, &closeCalls)
	err = closer.Close()
	recoverClose()
	recoverClear()
	if !errors.Is(err, injected) {
		t.Fatalf("Close() error = %v, want clearing error", err)
	}
	if closeCalls != 1 {
		t.Fatalf("close calls = %d, want 1", closeCalls)
	}
	reacquired, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatalf("reacquire after failed-clear close = %v", err)
	}
	if err := reacquired.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCloseReportsReleaseFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected close failure")
	closeCalls := 0
	recoverClose := stubLockClose(t, injected, &closeCalls)
	err = closer.Close()
	recoverClose()
	if !errors.Is(err, injected) {
		t.Fatalf("Close() error = %v, want close error", err)
	}
	if closeCalls != 1 {
		t.Fatalf("close calls = %d, want 1", closeCalls)
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("cleanup Close() = %v", err)
	}
}

func TestCloseJoinsClearAndCloseErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatal(err)
	}
	clearErr := errors.New("injected clear failure")
	closeErr := errors.New("injected close failure")
	closeCalls := 0
	recoverClear := stubLockClear(t, clearErr)
	recoverClose := stubLockClose(t, closeErr, &closeCalls)
	err = closer.Close()
	recoverClose()
	recoverClear()
	if !errors.Is(err, clearErr) || !errors.Is(err, closeErr) {
		t.Fatalf("Close() error = %v, want joined clear and close errors", err)
	}
	if closeCalls != 1 {
		t.Fatalf("close calls = %d, want 1", closeCalls)
	}
	if err := closer.Close(); err != nil {
		t.Fatalf("cleanup Close() = %v", err)
	}
}

func TestAcquireRejectsInvalidCommandLabel(t *testing.T) {
	cases := []string{
		"",
		" ",
		"  ",
		" outflow",
		"outflow ",
		"outflow  hooks",
		"outflow\thooks",
		"outflow\nhooks",
		"outflow\x00hooks",
		"secret=token",
		"outflow/hooks",
		`outflow "hooks"`,
		strings.Repeat("a", 65),
	}
	for _, command := range cases {
		t.Run(fmt.Sprintf("%q", command), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lease.lock")
			closer, err := Acquire(path, command)
			if err == nil || closer != nil {
				t.Fatalf("Acquire(command=%q) = %v, %v; want an error", command, closer, err)
			}
			if errors.Is(err, ErrHeld) {
				t.Fatalf("Acquire(command=%q) error = %v, want non-contention error", command, err)
			}
			if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("invalid command created lock file: %v", statErr)
			}
		})
	}
}

func TestAcquireAcceptsValidCommandLabels(t *testing.T) {
	for _, command := range []string{"outrelease", "outflow hooks", "outflow run-on-staged", "Az09_-"} {
		t.Run(command, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lease.lock")
			closer, err := Acquire(path, command)
			if err != nil {
				t.Fatal(err)
			}
			metadata, err := readMetadataFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var owner Owner
			if err := json.Unmarshal(metadata, &owner); err != nil {
				t.Fatalf("decode metadata: %v", err)
			}
			if owner.Command != command {
				t.Fatalf("metadata command = %q, want %q", owner.Command, command)
			}
			if err := closer.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAcquireMetadataFailureReleasesLock(t *testing.T) {
	injected := errors.New("injected metadata failure")
	cases := []struct {
		name string
		stub func(t *testing.T) func()
	}{
		{
			name: "hostname",
			stub: func(t *testing.T) func() {
				return stubSeam(t, &hostnameFn, func() (string, error) { return "", injected })
			},
		},
		{
			name: "oversized",
			stub: func(t *testing.T) func() {
				return stubSeam(t, &hostnameFn, func() (string, error) { return strings.Repeat("h", metadataLimit), nil })
			},
		},
		{
			name: "marshal",
			stub: func(t *testing.T) func() {
				return stubSeam(t, &marshalOwner, func(any) ([]byte, error) { return nil, injected })
			},
		},
		{
			name: "write",
			stub: func(t *testing.T) func() {
				return stubSeam(t, &writeOwnerData, func(lockIO, []byte) error { return injected })
			},
		},
		{
			name: "truncate",
			stub: func(t *testing.T) func() {
				return stubSeam(t, &truncateOwnerData, func(lockIO, int64) error { return injected })
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "lease.lock")
			restore := tc.stub(t)
			closer, err := Acquire(path, "outflow hooks")
			if err == nil || closer != nil {
				t.Fatalf("Acquire() = %v, %v; want metadata failure", closer, err)
			}
			if !errors.Is(err, injected) && tc.name != "oversized" {
				t.Fatalf("Acquire() error = %v, want wrapped injected failure", err)
			}
			if errors.Is(err, ErrHeld) {
				t.Fatalf("Acquire() error = %v, want non-contention error", err)
			}
			restore()
			reacquired, err := Acquire(path, "outflow hooks")
			if err != nil {
				t.Fatalf("reacquire after metadata failure = %v", err)
			}
			metadata, err := readMetadataFile(path)
			if err != nil {
				t.Fatal(err)
			}
			assertValidMetadataJSON(t, metadata)
			if err := reacquired.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWriteAllAt(t *testing.T) {
	t.Run("partial-writes", func(t *testing.T) {
		var out []byte
		handle := &fakeLockIO{writeFn: func(p []byte, offset int64) (int, error) {
			if int64(len(out)) != offset {
				t.Fatalf("write offset = %d, want %d", offset, len(out))
			}
			if len(p) > 2 {
				p = p[:2]
			}
			out = append(out, p...)
			return len(p), nil
		}}
		if err := writeAllAt(handle, []byte("abcdef")); err != nil {
			t.Fatalf("writeAllAt() = %v", err)
		}
		if string(out) != "abcdef" {
			t.Fatalf("written bytes = %q, want %q", out, "abcdef")
		}
	})
	t.Run("empty", func(t *testing.T) {
		handle := &fakeLockIO{writeFn: func([]byte, int64) (int, error) {
			t.Fatal("empty write called the handle")
			return 0, nil
		}}
		if err := writeAllAt(handle, nil); err != nil {
			t.Fatalf("writeAllAt(nil) = %v", err)
		}
	})
	t.Run("error-after-progress", func(t *testing.T) {
		handle := &fakeLockIO{writeFn: func([]byte, int64) (int, error) { return 1, errors.New("write failed") }}
		if err := writeAllAt(handle, []byte("abc")); err == nil {
			t.Fatal("writeAllAt() ignored write error")
		}
	})
	t.Run("error-without-progress", func(t *testing.T) {
		handle := &fakeLockIO{writeFn: func([]byte, int64) (int, error) { return 0, errors.New("write failed") }}
		if err := writeAllAt(handle, []byte("abc")); err == nil {
			t.Fatal("writeAllAt() ignored immediate write error")
		}
	})
	t.Run("short-write", func(t *testing.T) {
		handle := &fakeLockIO{writeFn: func([]byte, int64) (int, error) { return 0, nil }}
		if err := writeAllAt(handle, []byte("abc")); !errors.Is(err, io.ErrShortWrite) {
			t.Fatalf("writeAllAt() error = %v, want io.ErrShortWrite", err)
		}
	})
}

func TestReadMetadataSnapshot(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		handle := &fakeLockIO{
			sizeValue: 3,
			readFn: func(p []byte, offset int64) (int, error) {
				if offset != 0 || len(p) != 3 {
					t.Fatalf("read p=%d offset=%d, want 3 at 0", len(p), offset)
				}
				return copy(p, "abc"), nil
			},
		}
		data, err := readMetadataSnapshot(handle)
		if err != nil || string(data) != "abc" {
			t.Fatalf("readMetadataSnapshot() = %q, %v", data, err)
		}
	})
	t.Run("size-failure", func(t *testing.T) {
		handle := &fakeLockIO{sizeErr: errors.New("stat failed")}
		if _, err := readMetadataSnapshot(handle); err == nil {
			t.Fatal("readMetadataSnapshot() ignored size failure")
		}
	})
	t.Run("empty", func(t *testing.T) {
		handle := &fakeLockIO{sizeValue: 0}
		if _, err := readMetadataSnapshot(handle); err == nil {
			t.Fatal("readMetadataSnapshot() accepted empty metadata")
		}
	})
	t.Run("oversized", func(t *testing.T) {
		handle := &fakeLockIO{sizeValue: metadataLimit + 1, readFn: func([]byte, int64) (int, error) {
			t.Fatal("oversized metadata was read")
			return 0, nil
		}}
		if _, err := readMetadataSnapshot(handle); err == nil {
			t.Fatal("readMetadataSnapshot() accepted oversized metadata")
		}
	})
	t.Run("read-failure", func(t *testing.T) {
		handle := &fakeLockIO{sizeValue: 3, readFn: func([]byte, int64) (int, error) {
			return 0, errors.New("read failed")
		}}
		if _, err := readMetadataSnapshot(handle); err == nil {
			t.Fatal("readMetadataSnapshot() ignored read failure")
		}
	})
	t.Run("short-read", func(t *testing.T) {
		handle := &fakeLockIO{sizeValue: 3, readFn: func(p []byte, _ int64) (int, error) {
			return copy(p, "ab"), nil
		}}
		if _, err := readMetadataSnapshot(handle); err == nil {
			t.Fatal("readMetadataSnapshot() accepted partial read")
		}
	})
}

func TestParseOwnerStrict(t *testing.T) {
	owner, err := parseOwner([]byte(" \n" + validOwnerJSON + "\n "))
	if err != nil {
		t.Fatalf("parseOwner() = %v", err)
	}
	if owner.PID != 1234 || owner.Command != "outflow hooks" || owner.Hostname != "holder-host" {
		t.Fatalf("parseOwner() = %#v", owner)
	}
	wantTime := time.Date(2026, 12, 14, 10, 11, 12, 0, time.UTC)
	if !owner.StartedAt.Equal(wantTime) {
		t.Fatalf("started_at = %v, want %v", owner.StartedAt, wantTime)
	}
	for _, input := range []string{
		"",
		" \t\n",
		validOwnerJSON + " extra",
		`{"pid":1234,"command":"outflow hooks","pid":5678,"started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`,
		`{"PID":1234,"command":"outflow hooks","started_at":"2026-12-14T10:11:12Z","hostname":"holder-host"}`,
		"{\"pid\":1234,\"command\":\"\xff\",\"started_at\":\"2026-12-14T10:11:12Z\",\"hostname\":\"holder-host\"}",
	} {
		if _, err := parseOwner([]byte(input)); err == nil {
			t.Fatalf("parseOwner(%q) succeeded, want error", input)
		}
	}
}

func TestHeldErrorDiagnostics(t *testing.T) {
	var nilHeld *HeldError
	if nilHeld.Error() != ErrHeld.Error() {
		t.Fatalf("nil HeldError.Error() = %q, want %q", nilHeld.Error(), ErrHeld.Error())
	}
	if nilHeld.Unwrap() != ErrHeld {
		t.Fatalf("nil HeldError.Unwrap() = %v, want ErrHeld", nilHeld.Unwrap())
	}
	empty := &HeldError{}
	if empty.Error() != ErrHeld.Error() {
		t.Fatalf("empty HeldError.Error() = %q, want %q", empty.Error(), ErrHeld.Error())
	}
	if !errors.Is(empty, ErrHeld) {
		t.Fatal("HeldError does not wrap ErrHeld")
	}
	owner := &Owner{
		PID:       7,
		Command:   "line\nbreak\x00" + strings.Repeat("c", 200),
		StartedAt: time.Date(2026, 12, 14, 10, 11, 12, 0, time.UTC),
		Hostname:  "host\r\n\x00" + strings.Repeat("h", 200),
	}
	held := &HeldError{Owner: owner}
	if !errors.Is(held, ErrHeld) {
		t.Fatal("HeldError with owner does not wrap ErrHeld")
	}
	message := held.Error()
	if message == ErrHeld.Error() {
		t.Fatal("HeldError with owner fell back to generic message")
	}
	if strings.ContainsAny(message, "\r\n\t\x00") {
		t.Fatalf("HeldError.Error() contains control characters: %q", message)
	}
	if len(message) > worstCaseHeldDiagnosticBytes {
		t.Fatalf("HeldError.Error() length = %d, want <= %d", len(message), worstCaseHeldDiagnosticBytes)
	}
	for _, part := range []string{"pid=7", "...", "2026-12-14T10:11:12Z"} {
		if !strings.Contains(message, part) {
			t.Fatalf("HeldError.Error() = %q, want it to contain %q", message, part)
		}
	}
}

func TestHeldErrorDiagnosticWorstCaseBound(t *testing.T) {
	startedAt := time.Date(2026, 12, 14, 10, 11, 12, 0, time.UTC)
	maxPID := int(^uint(0) >> 1)
	owner := &Owner{
		PID:       maxPID,
		Command:   strings.Repeat("😀", 1000),
		StartedAt: startedAt,
		Hostname:  strings.Repeat("😀", 1000),
	}
	message := (&HeldError{Owner: owner}).Error()
	truncatedField := strings.Repeat("😀", maxDiagnosticFieldRunes) + "..."
	quotedField := strconv.Quote(truncatedField)
	maxFieldBytes := 2 + maxDiagnosticFieldRunes*utf8.UTFMax + len("...")
	if len(quotedField) > maxFieldBytes {
		t.Fatalf("quoted worst-case field length = %d, want <= %d", len(quotedField), maxFieldBytes)
	}
	fixedBytes := len(ErrHeld.Error()) +
		len(": pid=") + len(strconv.Itoa(maxPID)) +
		len(" command=") + len(" started_at=") + len(startedAt.Format(time.RFC3339)) +
		len(" hostname=")
	wantBound := fixedBytes + 2*maxFieldBytes
	if wantBound > worstCaseHeldDiagnosticBytes {
		t.Fatalf("derived worst-case bound = %d, want <= justified %d", wantBound, worstCaseHeldDiagnosticBytes)
	}
	if len(message) > wantBound {
		t.Fatalf("worst-case HeldError.Error() length = %d, want <= %d", len(message), wantBound)
	}
	if !strings.Contains(message, quotedField) {
		t.Fatalf("worst-case HeldError.Error() did not include bounded quoted field %q", quotedField)
	}
}

func TestAcquireReacquiresAfterCrashInvalidMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.lock")
	truncated := []byte(`{"pid":1234`)
	h := startRawHolder(t, path, truncated, "exit")
	h.wait(t)
	assertMetadataUnchanged(t, path, truncated)

	closer, err := Acquire(path, "outflow hooks")
	if err != nil {
		t.Fatalf("reacquire after crash = %v", err)
	}
	metadata, err := readMetadataFile(path)
	if err != nil {
		t.Fatal(err)
	}
	assertValidMetadataJSON(t, metadata)
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLockxHelper(t *testing.T) {
	if runtime.GOOS == "windows" && strings.Contains(os.Getenv("LOCKX_PATH"), "/") {
		t.Skip("helper dispatch guard")
	}
}

type holder struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	waited bool
}

func startHolder(t *testing.T, path, action, command string, env ...string) *holder {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestLockxHelper", "--")
	cmd.Env = append(os.Environ(),
		"LOCKX_HELPER=1",
		"LOCKX_PATH="+path,
		"LOCKX_ACTION="+action,
		"LOCKX_COMMAND="+command,
	)
	cmd.Env = append(cmd.Env, env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "ready" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper readiness = %q, %v", line, err)
	}
	h := &holder{cmd: cmd, stdin: stdin}
	t.Cleanup(h.cleanup)
	return h
}

func startRawHolder(t *testing.T, path string, metadata []byte, action string) *holder {
	t.Helper()
	return startHolder(t, path, "raw-"+action, "unused", "LOCKX_METADATA="+base64.StdEncoding.EncodeToString(metadata))
}

func (h *holder) release(t *testing.T) {
	t.Helper()
	if h.stdin != nil {
		if _, err := h.stdin.Write([]byte("release\n")); err != nil {
			t.Fatal(err)
		}
		if err := h.stdin.Close(); err != nil {
			t.Fatal(err)
		}
		h.stdin = nil
	}
	h.wait(t)
}

func (h *holder) wait(t *testing.T) {
	t.Helper()
	if h.waited {
		return
	}
	if err := h.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	h.waited = true
}

func (h *holder) cleanup() {
	if h.stdin != nil {
		_ = h.stdin.Close()
	}
	if h.waited {
		return
	}
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
	_ = h.cmd.Wait()
	h.waited = true
}

func readMetadataFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if size <= 0 || size > metadataLimit {
		return nil, fmt.Errorf("metadata size = %d, want 1..%d", size, metadataLimit)
	}
	data := make([]byte, size)
	n, err := file.ReadAt(data, 0)
	if err != nil {
		return nil, err
	}
	if n != len(data) {
		return nil, fmt.Errorf("metadata read = %d bytes, want %d", n, len(data))
	}
	return data, nil
}

func assertValidMetadataJSON(t *testing.T, data []byte) {
	t.Helper()
	if len(data) == 0 || len(data) > metadataLimit {
		t.Fatalf("metadata length = %d, want 1..%d", len(data), metadataLimit)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	var raw map[string]json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		t.Fatalf("decode metadata %q: %v", data, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("metadata has trailing data: %v", err)
	}
	if len(raw) != 4 {
		t.Fatalf("metadata keys = %d, want 4: %s", len(raw), data)
	}
	for _, key := range []string{"pid", "command", "started_at", "hostname"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("metadata missing key %q: %s", key, data)
		}
	}
	var pid int
	if err := json.Unmarshal(raw["pid"], &pid); err != nil || pid <= 0 {
		t.Fatalf("metadata pid = %s (%v)", raw["pid"], err)
	}
	var command, startedAt, hostname string
	if err := json.Unmarshal(raw["command"], &command); err != nil {
		t.Fatalf("metadata command = %s (%v)", raw["command"], err)
	}
	if err := json.Unmarshal(raw["started_at"], &startedAt); err != nil {
		t.Fatalf("metadata started_at = %s (%v)", raw["started_at"], err)
	}
	if _, err := time.Parse(time.RFC3339, startedAt); err != nil {
		t.Fatalf("metadata started_at = %q is not RFC 3339: %v", startedAt, err)
	}
	if err := json.Unmarshal(raw["hostname"], &hostname); err != nil {
		t.Fatalf("metadata hostname = %s (%v)", raw["hostname"], err)
	}
}

func assertMetadataUnchanged(t *testing.T, path string, want []byte) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(len(want)) {
		t.Fatalf("metadata size = %d, want %d", info.Size(), len(want))
	}
	limit := len(want)
	if limit > metadataLimit {
		limit = metadataLimit
	}
	if limit == 0 {
		return
	}
	buf := make([]byte, limit)
	n, err := file.ReadAt(buf, 0)
	if err != nil {
		t.Fatalf("read metadata prefix: %v", err)
	}
	if n != limit {
		t.Fatalf("metadata prefix read = %d bytes, want %d", n, limit)
	}
	if !bytes.Equal(buf, want[:limit]) {
		t.Fatalf("metadata prefix = %q, want %q", buf, want[:limit])
	}
}

func helper() error {
	path := os.Getenv("LOCKX_PATH")
	command := os.Getenv("LOCKX_COMMAND")
	action := os.Getenv("LOCKX_ACTION")
	var (
		closer io.Closer
		err    error
	)
	if strings.HasPrefix(action, "raw-") {
		data, decodeErr := base64.StdEncoding.DecodeString(os.Getenv("LOCKX_METADATA"))
		if decodeErr != nil {
			return fmt.Errorf("decode raw metadata: %w", decodeErr)
		}
		closer, err = rawHoldTestFile(path, data)
	} else {
		closer, err = Acquire(path, command)
	}
	if err != nil {
		return err
	}
	if encoded := os.Getenv("LOCKX_REWRITE"); encoded != "" {
		data, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if decodeErr != nil {
			return fmt.Errorf("decode rewrite metadata: %w", decodeErr)
		}
		handle, ok := closer.(lockIO)
		if !ok {
			return fmt.Errorf("lock handle %T cannot rewrite metadata", closer)
		}
		if err := writeAllAt(handle, data); err != nil {
			return fmt.Errorf("rewrite metadata: %w", err)
		}
		if err := handle.truncate(int64(len(data))); err != nil {
			return fmt.Errorf("truncate metadata: %w", err)
		}
	}
	fmt.Println("ready")
	if action == "exit" || action == "raw-exit" {
		return nil
	}
	if action == "hold" || action == "raw-hold" {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			return fmt.Errorf("read helper release: %w", err)
		}
	}
	return closer.Close()
}

type fakeLockIO struct {
	sizeValue  int64
	sizeErr    error
	readFn     func([]byte, int64) (int, error)
	writeFn    func([]byte, int64) (int, error)
	truncateFn func(int64) error
}

func (f *fakeLockIO) size() (int64, error) { return f.sizeValue, f.sizeErr }

func (f *fakeLockIO) readAt(p []byte, offset int64) (int, error) {
	if f.readFn == nil {
		return 0, errors.New("unexpected read")
	}
	return f.readFn(p, offset)
}

func (f *fakeLockIO) writeAt(p []byte, offset int64) (int, error) {
	if f.writeFn == nil {
		return 0, errors.New("unexpected write")
	}
	return f.writeFn(p, offset)
}

func (f *fakeLockIO) truncate(size int64) error {
	if f.truncateFn == nil {
		return errors.New("unexpected truncate")
	}
	return f.truncateFn(size)
}
