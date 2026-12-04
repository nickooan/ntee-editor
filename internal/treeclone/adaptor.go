package treeclone

// adaptor is one system's way to clone a folder. supports answers before
// any work is done; clone may assume it said yes.
type adaptor interface {
	supports(source, targetDir string) error
	clone(source, target string) error
}
