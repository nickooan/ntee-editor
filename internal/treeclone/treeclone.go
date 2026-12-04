// Package treeclone makes copy-on-write clones of folders. Each supported
// system has an adaptor — APFS on macOS, btrfs on Linux — and callers never
// see which one runs; anywhere else Clone refuses with ErrUnsupported.
package treeclone

import (
	"errors"
	"fmt"
	"path/filepath"
)

// ErrUnsupported is wrapped by every refusal because this system or
// filesystem cannot clone: the error's text names the reason.
var ErrUnsupported = errors.New("copy-on-write clones are not supported here")

// supportedFilesystems ends every refusal of a filesystem no adaptor serves.
const supportedFilesystems = "sandboxes need APFS (macOS) or btrfs (Linux)"

// Supported reports whether source can be cloned into the folder
// targetDir: nil, or an error wrapping ErrUnsupported with the reason. It
// costs a couple of statfs calls.
func Supported(source, targetDir string) error {
	if reason := system.supports(source, targetDir); reason != nil {
		return fmt.Errorf("%w: %w", ErrUnsupported, reason)
	}
	return nil
}

// Clone makes target, which must not exist, an exact copy-on-write clone
// of the folder source — .git, dependencies and links included — sharing
// its disk blocks. Where no adaptor applies it fails with ErrUnsupported
// before touching anything. A failed clone may leave part of target
// behind: build under a temporary name and rename it in.
func Clone(source, target string) error {
	if err := Supported(source, filepath.Dir(target)); err != nil {
		return err
	}
	return system.clone(source, target)
}
