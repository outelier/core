// Package lockx provides nonblocking, exclusive advisory file leases.
//
// The lease assumes a tool-owned, stable lock-file path and its containing
// directory. On Unix, flock cannot prevent another actor from unlinking or
// replacing that path; lockx never unlinks it and the kernel releases the
// lease when its descriptor is closed or the process exits.
package lockx

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	metadataLimit           = 4096
	maxCommandLabelLength   = 64
	maxDiagnosticFieldRunes = 64
)

// ErrHeld reports that another process currently owns the lease.
var ErrHeld = errors.New("lock is held")

// Owner describes the process that holds a lease. Fields are diagnostic only
// and never authorize access or ownership decisions.
type Owner struct {
	PID       int       `json:"pid"`
	Command   string    `json:"command"`
	StartedAt time.Time `json:"started_at"`
	Hostname  string    `json:"hostname"`
}

// HeldError reports lock contention and carries safe diagnostic details when
// valid holder metadata was available.
type HeldError struct {
	Owner *Owner
}

// Error includes bounded, sanitized holder details when available.
func (e *HeldError) Error() string {
	if e == nil || e.Owner == nil {
		return ErrHeld.Error()
	}
	owner := e.Owner
	return fmt.Sprintf("%s: pid=%d command=%s started_at=%s hostname=%s",
		ErrHeld,
		owner.PID,
		strconv.Quote(sanitizeDiagnostic(owner.Command)),
		owner.StartedAt.UTC().Format(time.RFC3339),
		strconv.Quote(sanitizeDiagnostic(owner.Hostname)),
	)
}

// Unwrap makes errors.Is(err, ErrHeld) true for contention errors.
func (e *HeldError) Unwrap() error {
	return ErrHeld
}

type lockIO interface {
	size() (int64, error)
	readAt(p []byte, offset int64) (int, error)
	writeAt(p []byte, offset int64) (int, error)
	truncate(size int64) error
}

var (
	getpidFn          = os.Getpid
	nowFn             = time.Now
	hostnameFn        = os.Hostname
	marshalOwner      = json.Marshal
	readOwnerSnapshot = readMetadataSnapshot
	writeOwnerData    = writeAllAt
	truncateOwnerData = func(handle lockIO, size int64) error {
		return handle.truncate(size)
	}
)

// Acquire cleans path, opens or creates its final component without following
// a final symlink, and takes a nonblocking exclusive advisory lease. The
// command label is a bounded, non-secret diagnostic identifier. On success the
// holder writes bounded JSON metadata to the lock file. Empty, directory,
// nonregular, and final-reparse/symlink paths are rejected. The lock file
// remains on disk after Close; the kernel releases the lease when the owning
// process exits.
func Acquire(path, command string) (io.Closer, error) {
	if err := validateCommandLabel(command); err != nil {
		return nil, err
	}
	closer, err := acquire(path, command)
	if err != nil {
		return nil, err
	}
	return closer, nil
}

func validateCommandLabel(command string) error {
	if command == "" {
		return errors.New("lock command label is empty")
	}
	if len(command) > maxCommandLabelLength {
		return errors.New("lock command label is too long")
	}
	previousSpace := true
	for i := 0; i < len(command); i++ {
		c := command[i]
		if c == ' ' {
			if previousSpace {
				return errors.New("lock command label is invalid")
			}
			previousSpace = true
			continue
		}
		if !isCommandLabelByte(c) {
			return errors.New("lock command label is invalid")
		}
		previousSpace = false
	}
	if previousSpace {
		return errors.New("lock command label is invalid")
	}
	return nil
}

func isCommandLabelByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

func generateOwnerMetadata(command string) ([]byte, error) {
	hostname, err := hostnameFn()
	if err != nil {
		return nil, fmt.Errorf("lock owner hostname: %w", err)
	}
	owner := Owner{
		PID:       getpidFn(),
		Command:   command,
		StartedAt: nowFn().UTC(),
		Hostname:  hostname,
	}
	data, err := marshalOwner(owner)
	if err != nil {
		return nil, fmt.Errorf("lock owner metadata: %w", err)
	}
	if len(data) > metadataLimit {
		return nil, fmt.Errorf("lock owner metadata exceeds %d bytes", metadataLimit)
	}
	return data, nil
}

func clearOwnerMetadata(handle lockIO) error {
	return handle.truncate(0)
}

func writeOwnerMetadata(handle lockIO, command string) error {
	data, err := generateOwnerMetadata(command)
	if err != nil {
		return err
	}
	if err := clearOwnerMetadata(handle); err != nil {
		return err
	}
	if err := writeOwnerData(handle, data); err != nil {
		return err
	}
	return truncateOwnerData(handle, int64(len(data)))
}

func writeAllAt(handle lockIO, data []byte) error {
	offset := int64(0)
	for offset < int64(len(data)) {
		n, err := handle.writeAt(data[offset:], offset)
		if n > 0 {
			offset += int64(n)
		}
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
	}
	return nil
}

func readMetadataSnapshot(handle lockIO) ([]byte, error) {
	size, err := handle.size()
	if err != nil {
		return nil, err
	}
	if size <= 0 || size > metadataLimit {
		return nil, errors.New("lock metadata size is invalid")
	}
	data := make([]byte, size)
	n, err := handle.readAt(data, 0)
	if err != nil {
		return nil, err
	}
	if n != len(data) {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

func readOwnerOnContention(handle lockIO) *Owner {
	first, err := readOwnerSnapshot(handle)
	if err != nil {
		return nil
	}
	second, err := readOwnerSnapshot(handle)
	if err != nil {
		return nil
	}
	if !bytes.Equal(first, second) {
		return nil
	}
	owner, err := parseOwner(first)
	if err != nil {
		return nil
	}
	return owner
}

type ownerMetadata struct {
	PID       *int    `json:"pid"`
	Command   *string `json:"command"`
	StartedAt *string `json:"started_at"`
	Hostname  *string `json:"hostname"`
}

func parseOwner(data []byte) (*Owner, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("lock owner metadata is not an object")
	}
	var wire ownerMetadata
	if err := jsonv2.Unmarshal(trimmed, &wire, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("decode lock owner metadata: %w", err)
	}
	if wire.PID == nil || wire.Command == nil || wire.StartedAt == nil || wire.Hostname == nil {
		return nil, errors.New("lock owner metadata is incomplete")
	}
	if *wire.PID <= 0 {
		return nil, errors.New("lock owner pid is invalid")
	}
	startedAt, err := time.Parse(time.RFC3339, *wire.StartedAt)
	if err != nil {
		return nil, fmt.Errorf("parse lock owner start time: %w", err)
	}
	return &Owner{
		PID:       *wire.PID,
		Command:   *wire.Command,
		StartedAt: startedAt,
		Hostname:  *wire.Hostname,
	}, nil
}

func sanitizeDiagnostic(value string) string {
	var builder strings.Builder
	count := 0
	for _, r := range value {
		if count == maxDiagnosticFieldRunes {
			builder.WriteString("...")
			break
		}
		if !unicode.IsPrint(r) {
			r = '?'
		}
		builder.WriteRune(r)
		count++
	}
	return builder.String()
}
