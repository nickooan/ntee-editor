package filetree

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrFileTooLarge is returned by ReadContainedFileMax when a file exceeds the
// caller's byte cap before being read into memory.
var ErrFileTooLarge = errors.New("file too large")

// OpenViewFile is a file loaded for viewing/editing.
type OpenViewFile struct {
	FileName string
	Path     string // absolute path
	Content  string
	// Binary is true when the file looks like a native/binary file (not safe to
	// display as text). Content is left empty in that case.
	Binary bool
}

// LooksBinary is looksBinary for callers outside the jail, such as the agents'
// edits to files outside the project.
func LooksBinary(data []byte) bool {
	return looksBinary(data)
}

// looksBinary reports whether data appears to be a binary (non-text) file. A NUL
// byte in the leading window is the classic, cheap heuristic used by editors.
func looksBinary(data []byte) bool {
	limit := len(data)
	if limit > 8000 {
		limit = 8000
	}
	for i := 0; i < limit; i++ {
		if data[i] == 0 {
			return true
		}
	}
	return false
}

// ReadViewFile reads a file under root for viewing/editing, jailed to the
// root (symlink-aware: an in-root link pointing outside the root is refused).
// Read errors surface as the file content. ok is false when the path escapes
// the root or is empty.
func ReadViewFile(root, relativePath string) (OpenViewFile, bool) {
	if root == "" || relativePath == "" {
		return OpenViewFile{}, false
	}
	lexical, real, ok := containedPath(root, relativePath)
	if !ok {
		return OpenViewFile{}, false
	}

	name := filepath.Base(relativePath)
	data, err := os.ReadFile(real)
	if err != nil {
		return OpenViewFile{FileName: name, Path: lexical, Content: err.Error()}, true
	}
	if looksBinary(data) {
		return OpenViewFile{FileName: name, Path: lexical, Binary: true}, true
	}
	return OpenViewFile{FileName: name, Path: lexical, Content: string(data)}, true
}

// JailedReader resolves a root's symlinked path once so bulk reads (like repo
// grep indexing) avoid re-evaluating root symlinks per file and can reject
// oversized files before reading them into memory.
type JailedReader struct {
	resolvedRoot string
	realRoot     string
}

// NewJailedReader prepares a JailedReader for root. ok is false when root is
// empty or cannot be resolved.
func NewJailedReader(root string) (*JailedReader, bool) {
	resolvedRoot, realRoot, ok := resolveJailRoot(root)
	if !ok {
		return nil, false
	}
	return &JailedReader{resolvedRoot: resolvedRoot, realRoot: realRoot}, true
}

// ReadTextMax reads root/relativePath under the same symlink jail as
// ReadViewFile, rejecting binaries, non-regular files, and files larger than
// maxBytes (when maxBytes > 0) before reading their contents.
func (reader *JailedReader) ReadTextMax(relativePath string, maxBytes int) (string, bool) {
	if reader == nil || relativePath == "" {
		return "", false
	}
	_, realPath, ok := containedPathResolved(reader.resolvedRoot, reader.realRoot, relativePath)
	if !ok {
		return "", false
	}
	if maxBytes > 0 {
		info, err := os.Stat(realPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() > int64(maxBytes) {
			return "", false
		}
	}
	data, err := os.ReadFile(realPath)
	if err != nil || looksBinary(data) {
		return "", false
	}
	if maxBytes > 0 && len(data) > maxBytes {
		return "", false
	}
	return string(data), true
}

// ReadContainedFile reads root/rel under the same jail as ReadViewFile but
// keeps the error: a missing file reports fs.ErrNotExist (review mode tells
// a deleted file from a read failure) and a jail escape reports
// fs.ErrInvalid. binary is the same NUL sniff ReadViewFile uses.
func ReadContainedFile(root, rel string) (data []byte, binary bool, err error) {
	return ReadContainedFileMax(root, rel, 0)
}

// ReadContainedFileMax is ReadContainedFile with an optional byte cap
// (maxBytes > 0) and a regular-file check run via os.Stat before reading so
// huge files and named pipes never exhaust RAM or block indefinitely.
func ReadContainedFileMax(root, rel string, maxBytes int64) (data []byte, binary bool, err error) {
	if root == "" || rel == "" {
		return nil, false, fs.ErrInvalid
	}
	_, real, ok := containedPath(root, rel)
	if !ok {
		return nil, false, fs.ErrInvalid
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", rel)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, false, ErrFileTooLarge
	}
	data, err = os.ReadFile(real)
	if err != nil {
		return nil, false, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, false, ErrFileTooLarge
	}
	return data, looksBinary(data), nil
}

// IsContained reports whether rel stays inside root — lexically and after
// symlink resolution — whether or not it exists yet. It is the jail check
// for paths named by outside callers (external messages).
func IsContained(root, rel string) bool {
	_, _, ok := containedPath(root, rel)
	return ok
}

// WriteViewFile atomically writes content to root/rel, jailed like
// ReadViewFile: the content lands in a temp file in the target's directory
// which is then renamed over the target, so a crash mid-save cannot leave a
// truncated file. An existing file's permissions are preserved (new files get
// 0o644); saving through an in-root symlink replaces the resolved file and
// keeps the link itself intact.
func WriteViewFile(root, rel, content string) error {
	if rel == "" {
		return os.ErrInvalid
	}
	resolvedRoot, realRoot, ok := resolveJailRoot(root)
	if !ok {
		return os.ErrInvalid
	}
	lexical, target, ok := containedPathResolved(resolvedRoot, realRoot, rel)
	if !ok || lexical == resolvedRoot || target == realRoot {
		return os.ErrInvalid
	}
	return WriteFileAtomic(target, content, 0o644)
}

// WriteFileAtomic replaces target's content in one step: written beside it,
// then renamed over it, so a reader never sees half a file. An existing
// file keeps its permissions (an executable stays one); a new one gets
// newMode. It does no jailing — callers resolve target first.
func WriteFileAtomic(target, content string, newMode fs.FileMode) error {
	mode := newMode
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".ntee-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// ListDirFiles lists the non-directory entry names in one directory under
// root ("" = the root itself), jailed like ReadViewFile. Names come back in
// os.ReadDir's sorted order. ok is false when the path escapes the root or
// cannot be read.
func ListDirFiles(root, dirRel string) ([]string, bool) {
	if root == "" {
		return nil, false
	}
	_, resolvedDir, ok := containedPath(root, dirRel)
	if !ok {
		return nil, false
	}
	entries, err := os.ReadDir(resolvedDir)
	if err != nil {
		return nil, false
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, true
}
