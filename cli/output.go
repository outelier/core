package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

func singleJSON(data []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(data))
	var value json.RawMessage
	if dec.Decode(&value) != nil {
		return false
	}
	var extra json.RawMessage
	return dec.Decode(&extra) == io.EOF
}

func encodeJSON(value any) []byte {
	var buffer bytes.Buffer
	_ = json.NewEncoder(&buffer).Encode(value)
	return bytes.TrimSpace(buffer.Bytes())
}

type errorBody struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type errorEnvelope struct {
	SchemaVersion int       `json:"schema_version"`
	Error         errorBody `json:"error"`
}

func writeJSONError(w io.Writer, app App, code int) {
	if code == 0 {
		return
	}
	kind, message := "operational", "command failed"
	switch code {
	case ExitError:
	case ExitUsage:
		kind, message = "usage", "invalid command usage"
	case ExitRecovery:
		kind, message = "recovery_required", "recovery required"
	case ExitLock:
		kind, message = "lock_held", "lock held"
	default:
		if policy, ok := app.(JSONErrorPolicy); ok {
			if policyKind, policyMessage, handled := policy.JSONError(code); handled && policyKind != "recovery_required" {
				kind, message = policyKind, policyMessage
			}
		}
	}
	_, _ = w.Write(append(encodeJSON(errorEnvelope{
		SchemaVersion: 1,
		Error:         errorBody{Kind: kind, Message: message},
	}), '\n'))
}

func writeDiagnostic(w io.Writer, err error) {
	_, _ = fmt.Fprintln(w, safeError(err))
}

func safeStreams(streams Streams) Streams {
	if streams.In == nil {
		streams.In = strings.NewReader("")
	}
	if streams.Out == nil {
		streams.Out = io.Discard
	}
	if streams.Err == nil {
		streams.Err = io.Discard
	}
	return streams
}
