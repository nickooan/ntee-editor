package treeclone

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// fileCloner clones one regular file to a target that does not exist yet.
type fileCloner func(source, target string, mode fs.FileMode) error

// cloneFiles rebuilds the folder source at target for a filesystem that
// clones files but not folders: one walk makes the folders (parents before
// children) and the links inline, and a pool of workers clones the regular
// files. Everything is kept, .git included. The first error stops the walk
// and the workers; none outlives the call.
func cloneFiles(source, target string, cloneFile fileCloner) error {
	type job struct {
		source, target string
		mode           fs.FileMode
	}
	jobs := make(chan job, 256)
	var (
		workers  sync.WaitGroup
		failOnce sync.Once
		failure  error
		failed   = make(chan struct{})
	)
	fail := func(err error) {
		failOnce.Do(func() {
			failure = err
			close(failed)
		})
	}
	for range min(runtime.NumCPU(), 8) {
		workers.Go(func() {
			for work := range jobs {
				select {
				case <-failed:
					continue // drain: the clone already failed
				default:
				}
				if err := cloneFile(work.source, work.target, work.mode); err != nil {
					fail(err)
				}
			}
		})
	}

	walkErr := filepath.WalkDir(source, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		select {
		case <-failed:
			return filepath.SkipAll
		default:
		}
		rel, err := filepath.Rel(source, current)
		if err != nil {
			return err
		}
		destination := filepath.Join(target, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		switch mode := info.Mode(); {
		case mode.IsDir():
			return os.Mkdir(destination, mode.Perm()|0o700)
		case mode&fs.ModeSymlink != 0:
			link, err := os.Readlink(current)
			if err != nil {
				return err
			}
			return os.Symlink(link, destination)
		case mode.IsRegular():
			jobs <- job{source: current, target: destination, mode: mode.Perm()}
		}
		return nil // sockets, devices and pipes are not part of a build
	})
	close(jobs)
	workers.Wait()
	if walkErr != nil {
		return walkErr
	}
	return failure
}
