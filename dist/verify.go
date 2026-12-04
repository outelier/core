package dist

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
)

var (
	openConfinedRoot = func(root *os.Root, directory string) (*os.Root, error) {
		return root.OpenRoot(directory)
	}
	statConfinedRoot = func(root *os.Root) (os.FileInfo, error) {
		return root.Stat(".")
	}
	openRegularFile = func(root *os.Root, name string) (*os.File, error) {
		return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	statOpenedFile = func(file *os.File) (os.FileInfo, error) {
		return file.Stat()
	}
)

// Verify validates the manifest and verifies its files below directory.
func Verify(root, directory string, m Manifest) error {
	if err := validateManifest(m); err != nil {
		return err
	}

	confined, err := openDirectory(root, directory)
	if err != nil {
		return err
	}
	defer confined.Close()

	for i, artifact := range m.Artifacts {
		expectedPath := directory + "/" + artifact.Name
		if artifact.Path != expectedPath {
			return fmt.Errorf("artifact %d (%q): path must be %q", i, artifact.Name, expectedPath)
		}
		size, digest, err := sumFile(confined, artifact.Name)
		if err != nil {
			return fmt.Errorf("artifact %d (%q): %w", i, artifact.Name, err)
		}
		if size != artifact.Size {
			return fmt.Errorf("artifact %d (%q): size is %d, want %d", i, artifact.Name, size, artifact.Size)
		}
		if digest != artifact.SHA256 {
			return fmt.Errorf("artifact %d (%q): sha256 is %q, want %q", i, artifact.Name, digest, artifact.SHA256)
		}
	}
	return nil
}

// SumFile returns the size and SHA-256 digest of a regular file whose
// validated slash path is below directory.
func SumFile(root, directory, path string) (size int64, sha256Hex string, err error) {
	confined, err := openDirectory(root, directory)
	if err != nil {
		return 0, "", err
	}
	defer confined.Close()
	if err := validateSlashPath(path); err != nil {
		return 0, "", fmt.Errorf("invalid path %q: %w", path, err)
	}
	if !strings.HasPrefix(path, directory+"/") {
		return 0, "", fmt.Errorf("path %q is outside directory %q", path, directory)
	}
	return sumFile(confined, strings.TrimPrefix(path, directory+"/"))
}

func openDirectory(rootName, directory string) (*os.Root, error) {
	if err := validateSlashPath(directory); err != nil {
		return nil, fmt.Errorf("invalid directory %q: %w", directory, err)
	}

	projectRoot, err := os.OpenRoot(rootName)
	if err != nil {
		return nil, fmt.Errorf("open root: %w", err)
	}
	defer projectRoot.Close()
	validatedInfo, err := lstatPath(projectRoot, directory)
	if err != nil {
		return nil, fmt.Errorf("stat directory %q: %w", directory, err)
	}
	if !validatedInfo.IsDir() {
		return nil, fmt.Errorf("directory %q is not a directory", directory)
	}

	confined, err := openConfinedRoot(projectRoot, directory)
	if err != nil {
		return nil, fmt.Errorf("open confined directory %q: %w", directory, err)
	}
	confinedInfo, err := statConfinedRoot(confined)
	if err != nil {
		confined.Close()
		return nil, fmt.Errorf("stat confined directory %q: %w", directory, err)
	}
	if err := requireSameFile(validatedInfo, confinedInfo, "directory "+directory); err != nil {
		confined.Close()
		return nil, err
	}
	return confined, nil
}

func lstatPath(root *os.Root, name string) (os.FileInfo, error) {
	parts := strings.Split(name, "/")
	current := ""
	var info os.FileInfo
	for i, part := range parts {
		if i != 0 {
			current += "/"
		}
		current += part
		var err error
		info, err = root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%q is a symbolic link", current)
		}
		if i < len(parts)-1 && !info.IsDir() {
			return nil, fmt.Errorf("%q is not a directory", current)
		}
	}
	return info, nil
}

func sumFile(root *os.Root, name string) (int64, string, error) {
	info, err := lstatPath(root, name)
	if err != nil {
		return 0, "", fmt.Errorf("stat file %q: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return 0, "", fmt.Errorf("file %q is not regular", name)
	}

	file, err := openRegularFile(root, name)
	if err != nil {
		return 0, "", fmt.Errorf("open file %q: %w", name, err)
	}
	defer file.Close()
	openedInfo, err := statOpenedFile(file)
	if err != nil {
		return 0, "", fmt.Errorf("stat opened file %q: %w", name, err)
	}
	if err := requireSameFile(info, openedInfo, "file "+name); err != nil {
		return 0, "", err
	}

	n, digest, err := hashReader(file)
	if err != nil {
		return 0, "", fmt.Errorf("read file %q: %w", name, err)
	}
	return n, digest, nil
}

func requireSameFile(want, got os.FileInfo, subject string) error {
	if !os.SameFile(want, got) {
		return fmt.Errorf("%s changed while opening", subject)
	}
	return nil
}

func hashReader(reader io.Reader) (int64, string, error) {
	hash := sha256.New()
	n, err := io.Copy(hash, reader)
	if err != nil {
		return 0, "", err
	}
	return n, fmt.Sprintf("%x", hash.Sum(nil)), nil
}
