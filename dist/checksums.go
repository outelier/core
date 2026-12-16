package dist

import (
	"bytes"
	"fmt"
	"io"
	"sort"
)

// WriteChecksums writes sorted, canonical checksum records.
func WriteChecksums(w io.Writer, artifacts []Artifact) error {
	copyArtifacts := append([]Artifact(nil), artifacts...)
	seen := make(map[string]string, len(copyArtifacts))
	for _, artifact := range copyArtifacts {
		if err := validateSlashPath(artifact.Name); err != nil {
			return fmt.Errorf("checksum name %q: %w", artifact.Name, err)
		}
		if err := validateHash(artifact.SHA256); err != nil {
			return fmt.Errorf("checksum %q: %w", artifact.Name, err)
		}
		folded := foldName(artifact.Name)
		if previous, exists := seen[folded]; exists {
			return fmt.Errorf("duplicate checksum names %q and %q", previous, artifact.Name)
		}
		seen[folded] = artifact.Name
	}
	sort.Slice(copyArtifacts, func(i, j int) bool { return copyArtifacts[i].Name < copyArtifacts[j].Name })
	for _, artifact := range copyArtifacts {
		record := []byte(artifact.SHA256 + "  " + artifact.Name + "\n")
		n, err := w.Write(record)
		if err != nil {
			return fmt.Errorf("write checksums: %w", err)
		}
		if n != len(record) {
			return fmt.Errorf("write checksums: %w", io.ErrShortWrite)
		}
	}
	return nil
}

// ReadChecksums reads canonical checksum records and returns name-to-digest pairs.
func ReadChecksums(r io.Reader) (map[string]string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read checksums: %w", err)
	}
	if len(data) == 0 {
		return map[string]string{}, nil
	}
	if data[len(data)-1] != '\n' {
		return nil, fmt.Errorf("checksum file must end with LF")
	}

	result := make(map[string]string)
	seen := make(map[string]string)
	lines := bytes.Split(data, []byte{'\n'})
	var lastName string
	for _, raw := range lines[:len(lines)-1] {
		line := string(raw)
		if len(line) < 66 || line[64:66] != "  " {
			return nil, fmt.Errorf("checksum record must use exactly two spaces")
		}
		digest, name := line[:64], line[66:]
		if err := validateHash(digest); err != nil {
			return nil, err
		}
		if err := validateSlashPath(name); err != nil {
			return nil, err
		}
		if name <= lastName {
			return nil, fmt.Errorf("checksum records are not sorted")
		}
		folded := foldName(name)
		if previous, exists := seen[folded]; exists {
			return nil, fmt.Errorf("duplicate checksum names %q and %q", previous, name)
		}
		seen[folded] = name
		result[name] = digest
		lastName = name
	}
	return result, nil
}
