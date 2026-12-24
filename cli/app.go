package cli

import "context"

type Invocation struct {
	Streams    Streams
	CWD        string
	ConfigPath string
	DryRun     bool
	Verbose    bool
	Quiet      bool
	JSON       bool
	NoColor    bool
	Args       []string
}

// App callbacks are responsible for secret-safe errors, check details, and
// stream output. Core can redact configuration errors, but cannot sanitize
// arbitrary product errors or output emitted by an app.
type App interface {
	Name() string
	Version() string
	ConfigStem() string
	StarterConfig() []byte
	ValidateConfig(section []byte, cwd string) error
	Doctor(ctx context.Context, inv Invocation) (Report, error)
	Run(ctx context.Context, inv Invocation) error
}

// UsagePolicy optionally supplies the product usage line for --help.
type UsagePolicy interface {
	Usage() string
}

// JSONStreamPolicy optionally marks a dispatched product command as stream-only.
type JSONStreamPolicy interface {
	JSONStreamOnly(inv Invocation) bool
}

// JSONErrorPolicy optionally supplies an error kind and message for a product
// exit code outside the shared codes 1-4.
type JSONErrorPolicy interface {
	JSONError(code int) (kind, message string, ok bool)
}

type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type Report struct {
	SchemaVersion int     `json:"schema_version"`
	Checks        []Check `json:"checks"`
}
