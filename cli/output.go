package cli

import (
	"bytes"
	"encoding/json"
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
