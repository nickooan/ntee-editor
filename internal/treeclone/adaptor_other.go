//go:build !darwin && !linux

package treeclone

import (
	"fmt"
	"runtime"
)

// system elsewhere has no adaptor: every clone is refused.
var system adaptor = unsupportedAdaptor{}

type unsupportedAdaptor struct{}

func (unsupportedAdaptor) supports(string, string) error {
	return fmt.Errorf("%s has no copy-on-write clone adaptor — %s", runtime.GOOS, supportedFilesystems)
}

func (unsupportedAdaptor) clone(string, string) error {
	return ErrUnsupported
}
