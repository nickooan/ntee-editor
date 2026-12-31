package outsidefiles

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nickooan/ntee-editor/internal/filetree"
	"github.com/nickooan/ntee-editor/internal/staging"
)

type Action string

const (
	ActionCreated  Action = "created"
	ActionModified Action = "modified"
	ActionDeleted  Action = "deleted"
)

type Change struct {
	Path         string
	Action       Action
	BeforeExists bool
	Before       string
	After        string
	Added        int
	Removed      int
}

var ErrProtected = errors.New("ntee's own state cannot be edited")

type StaleError struct {
	Path string
}

func (e *StaleError) Error() string {
	return fmt.Sprintf("%s changed since you read it — read it again and make the change on the current content", e.Path)
}

func PlanWrite(path, content, expectVersion string) (Change, error) {
	if len(content) > staging.MaxFileBytes {
		return Change{}, fmt.Errorf("the new content of %s is over %d MiB — edits take files up to that size", path, staging.MaxFileBytes>>20)
	}
	before, exists, err := readForChange(path, expectVersion)
	if err != nil {
		return Change{}, err
	}
	action := ActionModified
	if !exists {
		action = ActionCreated
	}
	return newChange(path, action, exists, before, content), nil
}

func PlanReplace(path string, replacement staging.Replacement) (Change, error) {
	if replacement.Old == "" {
		return Change{}, errors.New("old_text must not be empty")
	}
	if replacement.Old == replacement.New {
		return Change{}, errors.New("old_text and new_text are the same — nothing to replace")
	}
	before, exists, err := readForChange(path, replacement.Expect)
	if err != nil {
		return Change{}, err
	}
	if !exists {
		return Change{}, fmt.Errorf("%s does not exist — create it with a whole-file write", path)
	}
	after, _, err := staging.ReplaceText(before, path, replacement)
	if err != nil {
		return Change{}, err
	}
	if len(after) > staging.MaxFileBytes {
		return Change{}, fmt.Errorf("%s would grow over %d MiB — edits take files up to that size", path, staging.MaxFileBytes>>20)
	}
	return newChange(path, ActionModified, true, before, after), nil
}

func PlanDelete(path string) (Change, error) {
	before, exists, err := readForChange(path, "")
	if err != nil {
		return Change{}, err
	}
	if !exists {
		return Change{}, fmt.Errorf("%s does not exist — nothing to delete", path)
	}
	return newChange(path, ActionDeleted, true, before, ""), nil
}

func ReadFile(path string) (string, error) {
	content, exists, err := readCurrent(path)
	if err != nil {
		return "", err
	}
	if !exists {
		return "", fmt.Errorf("no such file: %s", path)
	}
	return content, nil
}

func Apply(change Change) error {
	if IsProtected(change.Path) {
		return ErrProtected
	}
	current, exists, err := readCurrent(change.Path)
	if err != nil {
		return err
	}
	if exists != change.BeforeExists || current != change.Before {
		return &StaleError{Path: change.Path}
	}
	if change.Action == ActionDeleted {
		return os.Remove(change.Path)
	}
	target := writeTarget(change.Path)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return filetree.WriteFileAtomic(target, change.After, 0o644)
}

func IsProtected(path string) bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	protectedRoot := filepath.Join(home, ".ntee-editor")
	if resolvedRoot, err := filepath.EvalSymlinks(protectedRoot); err == nil {
		if isWithin(resolvedRoot, writeTarget(path)) {
			return true
		}
	}
	return isWithin(protectedRoot, filepath.Clean(path)) || isWithin(protectedRoot, writeTarget(path))
}

func newChange(path string, action Action, beforeExists bool, before, after string) Change {
	_, _, added, removed := staging.LineChanges(before, after)
	return Change{Path: path, Action: action, BeforeExists: beforeExists, Before: before, After: after, Added: added, Removed: removed}
}

func readForChange(path, expectVersion string) (string, bool, error) {
	if !filepath.IsAbs(path) {
		return "", false, fmt.Errorf("%s is not an absolute path", path)
	}
	if IsProtected(path) {
		return "", false, ErrProtected
	}
	content, exists, err := readCurrent(path)
	if err != nil {
		return "", false, err
	}
	if expectVersion != "" && (!exists || staging.Version(content) != expectVersion) {
		return "", false, &StaleError{Path: path}
	}
	return content, exists, nil
}

func readCurrent(path string) (string, bool, error) {
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, err
	case info.IsDir():
		return "", false, fmt.Errorf("%s is a folder — edits take files", path)
	case info.Size() > staging.MaxFileBytes:
		return "", false, fmt.Errorf("%s is over %d MiB — edits take files up to that size", path, staging.MaxFileBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	if filetree.LooksBinary(data) {
		return "", false, fmt.Errorf("%s is a binary file — edits take text files only", path)
	}
	return string(data), true, nil
}

const maxSymlinkHops = 40

func writeTarget(path string) string {
	return resolveTargetPath(path, maxSymlinkHops)
}

func resolveTargetPath(path string, maxHops int) string {
	p, suffix := filepath.Clean(path), ""
	for {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(resolved, suffix)
		}
		if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 && maxHops > 0 {
			if linkTarget, readErr := os.Readlink(p); readErr == nil {
				var nextTarget string
				if filepath.IsAbs(linkTarget) {
					nextTarget = filepath.Join(linkTarget, suffix)
				} else {
					parentResolved := resolveTargetPath(filepath.Dir(p), maxHops-1)
					nextTarget = filepath.Join(parentResolved, linkTarget, suffix)
				}
				return resolveTargetPath(nextTarget, maxHops-1)
			}
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Clean(path)
		}
		suffix = filepath.Join(filepath.Base(p), suffix)
		p = parent
	}
}

func isWithin(root, path string) bool {
	root = filepath.Clean(root)
	path = filepath.Clean(path)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		if strings.EqualFold(path, root) {
			return true
		}
		return len(path) > len(root) && path[len(root)] == filepath.Separator && strings.EqualFold(path[:len(root)], root)
	}
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}
