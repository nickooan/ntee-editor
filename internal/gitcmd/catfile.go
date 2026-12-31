package gitcmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// CatFileObject is one object a CatFileBatch read, in request order.
type CatFileObject struct {
	Name    string // as requested, e.g. "HEAD:src/main.go"
	Type    string // "blob", "tree", "commit", …; empty when Missing
	Size    int64
	Missing bool // the name resolves to no object (or is ambiguous)
	// Oversized: Size is over the caller's limit, so Content was not kept.
	// ContainsNul still covers the whole object.
	Oversized   bool
	ContainsNul bool
	Content     []byte
}

// CatFileBatch reads every named object through one `git cat-file --batch`
// child, so a review loading many files pays one process per repo instead of
// one `git show` each. The output is the raw object, exactly what
// `git show <rev>:<path>` prints for a blob. Objects larger than
// maxContentBytes (> 0) are streamed past without being kept, still scanned
// for a NUL byte. It runs under the same deadline as Out.
func CatFileBatch(root string, names []string, maxContentBytes int64) ([]CatFileObject, error) {
	for _, name := range names {
		if strings.ContainsAny(name, "\n\r") {
			return nil, fmt.Errorf("git cat-file: object name %q holds a line break", name)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "cat-file", "--batch")
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// The names go in from their own goroutine: git answers while it reads,
	// and writing them all first could fill its stdout pipe and deadlock.
	go func() {
		defer stdin.Close()
		writer := bufio.NewWriter(stdin)
		for _, name := range names {
			if _, err := writer.WriteString(name + "\n"); err != nil {
				return
			}
		}
		_ = writer.Flush()
	}()

	objects, readErr := readCatFileBatch(bufio.NewReaderSize(stdout, 64<<10), names, maxContentBytes)
	if readErr != nil {
		_ = cmd.Process.Kill()
	} else {
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("git cat-file: timed out after %s", Timeout)
	}
	if readErr != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("git cat-file: %s", message)
		}
		return nil, readErr
	}
	if waitErr != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return nil, fmt.Errorf("git cat-file: %s", message)
		}
		return nil, waitErr
	}
	return objects, nil
}

// readCatFileBatch parses one `<oid> <type> <size>\n<content>\n` record, or
// a `<name> missing|ambiguous\n` line, per requested name.
func readCatFileBatch(reader *bufio.Reader, names []string, maxContentBytes int64) ([]CatFileObject, error) {
	objects := make([]CatFileObject, 0, len(names))
	scratch := make([]byte, 32<<10)
	for _, name := range names {
		header, err := reader.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file: answer for %q: %w", name, err)
		}
		header = strings.TrimSuffix(header, "\n")
		object := CatFileObject{Name: name}
		if strings.HasSuffix(header, " missing") || strings.HasSuffix(header, " ambiguous") {
			object.Missing = true
			objects = append(objects, object)
			continue
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			return nil, fmt.Errorf("git cat-file: unexpected answer %q for %q", header, name)
		}
		object.Type = fields[1]
		object.Size, err = strconv.ParseInt(fields[2], 10, 64)
		if err != nil || object.Size < 0 {
			return nil, fmt.Errorf("git cat-file: bad size in %q", header)
		}
		if maxContentBytes > 0 && object.Size > maxContentBytes {
			object.Oversized = true
			object.ContainsNul, err = skipScanningForNul(reader, object.Size, scratch)
		} else {
			object.Content = make([]byte, object.Size)
			_, err = io.ReadFull(reader, object.Content)
			object.ContainsNul = bytes.IndexByte(object.Content, 0) >= 0
		}
		if err != nil {
			return nil, fmt.Errorf("git cat-file: content of %q: %w", name, err)
		}
		if terminator, err := reader.ReadByte(); err != nil || terminator != '\n' {
			return nil, errors.New("git cat-file: record not terminated by a newline")
		}
		objects = append(objects, object)
	}
	return objects, nil
}

// skipScanningForNul consumes size bytes, reporting whether any was NUL.
func skipScanningForNul(reader io.Reader, size int64, scratch []byte) (bool, error) {
	containsNul := false
	for size > 0 {
		chunk := scratch[:min(int64(len(scratch)), size)]
		if _, err := io.ReadFull(reader, chunk); err != nil {
			return containsNul, err
		}
		containsNul = containsNul || bytes.IndexByte(chunk, 0) >= 0
		size -= int64(len(chunk))
	}
	return containsNul, nil
}
