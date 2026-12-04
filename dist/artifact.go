package dist

import (
	"io/fs"
)

type Artifact struct {
	Name   string  `json:"name"`
	Path   string  `json:"path"`
	Format string  `json:"format"`
	SHA256 string  `json:"sha256"`
	OS     *string `json:"os"`
	Arch   *string `json:"arch"`
	Size   int64   `json:"size"`
}

type Manifest struct {
	SchemaVersion int        `json:"schema_version"`
	Version       string     `json:"version"`
	Artifacts     []Artifact `json:"artifacts"`
}

type InputFile struct {
	Source string
	Name   string
	Mode   fs.FileMode
}
