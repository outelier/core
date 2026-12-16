package dist

import (
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const maxArchiveEntries = 10000
const maxArchiveBytes int64 = 4 << 30

func validateName(name string) error {
	if name == "" || !utf8.ValidString(name) || len(name) > 255 {
		return fmt.Errorf("invalid name %q", name)
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == '/' || r == '\\' || strings.ContainsRune("<>:\"|?*", r) {
			return fmt.Errorf("invalid name %q", name)
		}
	}
	if name == "." || name == ".." || strings.HasPrefix(name, " ") || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
		return fmt.Errorf("invalid name %q", name)
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimSpace(base)
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL", "CLOCK$", "CONIN$", "CONOUT$", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
		return fmt.Errorf("reserved device name %q", name)
	}
	return nil
}

func validateSlashPath(name string) error {
	if name == "" || !utf8.ValidString(name) || len(name) > 1024 || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.Contains(name, "\\") {
		return fmt.Errorf("invalid slash path %q", name)
	}
	parts := strings.Split(name, "/")

	for _, part := range parts {
		if err := validateName(part); err != nil {
			return fmt.Errorf("invalid slash path %q: %w", name, err)
		}
	}
	return nil
}

func foldName(name string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(name) {
		fold := r
		for next := unicode.SimpleFold(fold); next != r; next = unicode.SimpleFold(next) {
			if next < fold {
				fold = next
			}
		}
		b.WriteRune(fold)
	}
	return norm.NFD.String(b.String())
}

type archivePathSet struct {
	names map[string]string
	keys  []string
}

func (s *archivePathSet) add(name string) error {
	if s.names == nil {
		s.names = make(map[string]string)
	}
	key := foldName(name)
	if _, ok := s.names[key]; ok {
		return fmt.Errorf("duplicate archive name %q", name)
	}
	for i := 0; i < len(key); i++ {
		if key[i] != '/' {
			continue
		}
		if conflict, ok := s.names[key[:i]]; ok {
			return fmt.Errorf("archive name %q conflicts with %q", name, conflict)
		}
	}
	prefix := key + "/"
	pos := sort.SearchStrings(s.keys, prefix)
	if pos < len(s.keys) && strings.HasPrefix(s.keys[pos], prefix) {
		return fmt.Errorf("archive name %q conflicts with %q", name, s.names[s.keys[pos]])
	}
	s.names[key] = name
	insert := sort.SearchStrings(s.keys, key)
	s.keys = append(s.keys, "")
	copy(s.keys[insert+1:], s.keys[insert:])
	s.keys[insert] = key
	return nil
}

func validateHash(hash string) error {
	if len(hash) != 64 {
		return fmt.Errorf("invalid sha256")
	}
	for _, r := range hash {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return fmt.Errorf("invalid sha256")
		}
	}
	return nil
}

func validateManifest(m Manifest) error {
	if m.SchemaVersion != 1 || m.Version == "" {
		return fmt.Errorf("invalid manifest schema or version")
	}
	seen := make(map[string]struct{}, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if err := validateName(a.Name); err != nil {
			return err
		}
		if err := validateSlashPath(a.Path); err != nil {
			return err
		}
		if !strings.HasSuffix(a.Path, "/"+a.Name) {
			return fmt.Errorf("artifact path does not match name")
		}
		key := foldName(a.Name)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicate artifact name")
		}
		seen[key] = struct{}{}
		if a.Format != "raw" && a.Format != "tar.gz" && a.Format != "zip" {
			return fmt.Errorf("invalid artifact format")
		}
		if a.Size < 0 {
			return fmt.Errorf("negative artifact size")
		}
		if err := validateHash(a.SHA256); err != nil {
			return err
		}
		if (a.OS == nil) != (a.Arch == nil) {
			return fmt.Errorf("platform fields must be paired")
		}
		if a.OS != nil && (*a.OS == "" || *a.Arch == "") {
			return fmt.Errorf("platform fields must be nonempty")
		}
	}
	return nil
}
