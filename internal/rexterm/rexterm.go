// Package rexterm detects Superlogical Rex terminal environments and invokes
// the Rex CLI to focus terminal blocks and sessions without blocking the UI.
package rexterm

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	focusTimeout    = 5 * time.Second
	cliTimeoutValue = "4s"
	maxIDLength     = 128
	maxServerLength = 512
)

// Location identifies one terminal pane (block) inside a Rex session, optional
// window (tab), and optional server endpoint.
type Location struct {
	Server  string
	Session string
	Window  string
	Block   string
}

// BlockInfo holds the live window (tab) and owning Rex app client returned by
// `rex block inspect --json`.
type BlockInfo struct {
	WindowID      string
	OwnerClientID string
}

// Environment holds the Rex terminal context detected from the current process.
type Environment struct {
	Detected   bool
	Location   Location
	BinaryPath string

	runCommand func(ctx context.Context, binary string, args ...string) ([]byte, error)
}

// Detect inspects the current process environment and PATH for Superlogical Rex.
func Detect() Environment {
	return DetectFrom(os.Getenv, exec.LookPath, isExecutableFile)
}

// DetectFrom detects Rex using injected environment and binary lookups.
func DetectFrom(
	getenv func(string) string,
	lookPath func(string) (string, error),
	isExecutable func(string) bool,
) Environment {
	if !strings.EqualFold(strings.TrimSpace(getenv("TERM_PROGRAM")), "rex") {
		return Environment{}
	}
	session := strings.TrimSpace(getenv("REX_SESSION"))
	block := strings.TrimSpace(getenv("REX_BLOCK"))
	server := strings.TrimSpace(getenv("REX_SERVER"))
	if !ValidateID(session) || !ValidateID(block) {
		return Environment{}
	}
	if server != "" && !ValidateServer(server) {
		return Environment{}
	}
	binary := resolveBinary(strings.TrimSpace(getenv("REX_BIN_DIR")), lookPath, isExecutable)
	if binary == "" {
		return Environment{}
	}
	return Environment{
		Detected: true,
		Location: Location{
			Server:  server,
			Session: session,
			Block:   block,
		},
		BinaryPath: binary,
	}
}

// WithRunner returns a copy of env that executes Rex commands through runner.
func (env Environment) WithRunner(runner func(ctx context.Context, binary string, args ...string) ([]byte, error)) Environment {
	env.runCommand = runner
	return env
}

// SameServer reports whether targetServer refers to the same Rex server as env.
// An empty targetServer is accepted so callers that omit REX_SERVER still work
// after verifying they share the same Rex instance.
func (env Environment) SameServer(targetServer string) bool {
	if !env.Detected {
		return false
	}
	targetServer = strings.TrimSpace(targetServer)
	if targetServer == "" {
		return true
	}
	return env.Location.Server != "" && env.Location.Server == targetServer
}

// ResolveTarget validates a remote Rex target against env and fills in env's
// session when the target omitted one.
func (env Environment) ResolveTarget(target Location) (Location, error) {
	if !env.Detected {
		return Location{}, errors.New("editor is not running in Rex terminal")
	}
	block := strings.TrimSpace(target.Block)
	if !ValidateID(block) {
		return Location{}, fmt.Errorf("invalid Rex block id %q", target.Block)
	}
	session := strings.TrimSpace(target.Session)
	if session == "" {
		session = env.Location.Session
	}
	if !ValidateID(session) {
		return Location{}, fmt.Errorf("invalid Rex session id %q", target.Session)
	}
	server := strings.TrimSpace(target.Server)
	if server != "" && !ValidateServer(server) {
		return Location{}, fmt.Errorf("invalid Rex server %q", target.Server)
	}
	if !env.SameServer(server) {
		return Location{}, errors.New("target belongs to a different Rex server")
	}
	if server == "" {
		server = env.Location.Server
	}
	window := strings.TrimSpace(target.Window)
	if window != "" && !ValidateID(window) {
		return Location{}, fmt.Errorf("invalid Rex window id %q", target.Window)
	}
	return Location{
		Server:  server,
		Session: session,
		Window:  window,
		Block:   block,
	}, nil
}

// InspectBlock queries the Rex server for target's current window (tab) ID and
// owning app client ID.
func (env Environment) InspectBlock(ctx context.Context, target Location) (BlockInfo, error) {
	resolved, err := env.ResolveTarget(target)
	if err != nil {
		return BlockInfo{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	inspectCtx, cancel := context.WithTimeout(ctx, focusTimeout)
	defer cancel()

	runner := env.runCommand
	if runner == nil {
		runner = defaultRunCommand
	}
	args := baseArgs(resolved.Server, "", "block", "inspect", "--session", resolved.Session, resolved.Block, "--json")
	output, err := runner(inspectCtx, env.BinaryPath, args...)
	if err != nil {
		return BlockInfo{}, formatCommandError("rex block inspect", output, err)
	}
	var payload struct {
		Block struct {
			WindowID string `json:"window_id"`
			Owner    string `json:"owner"`
		} `json:"block"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		return BlockInfo{}, fmt.Errorf("parse rex block inspect: %w", err)
	}
	var info BlockInfo
	if ValidateID(payload.Block.WindowID) {
		info.WindowID = payload.Block.WindowID
	}
	if ValidateID(payload.Block.Owner) {
		info.OwnerClientID = payload.Block.Owner
	}
	return info, nil
}

// Focus switches Rex focus to target's block and instructs the Rex app client
// to display its window (tab) via `session.select`. `rex block focus` alone
// only updates server-side session state; Rex.app tracks its visible tab
// locally, so `session.select` is required to switch tabs in the GUI.
func (env Environment) Focus(ctx context.Context, target Location) error {
	resolved, err := env.ResolveTarget(target)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	focusCtx, cancel := context.WithTimeout(ctx, focusTimeout)
	defer cancel()

	runner := env.runCommand
	if runner == nil {
		runner = defaultRunCommand
	}

	focusArgs := baseArgs(resolved.Server, "", "block", "focus", "--session", resolved.Session, resolved.Block)
	if output, err := runner(focusCtx, env.BinaryPath, focusArgs...); err != nil {
		return formatCommandError("rex block focus", output, err)
	}

	info, _ := env.InspectBlock(focusCtx, resolved)
	windowID := cmp.Or(info.WindowID, resolved.Window)
	selectTail := []string{"do", "session.select", "session_id=" + resolved.Session}
	if windowID != "" {
		selectTail = append(selectTail, "window_id="+windowID)
	}
	selectArgs := baseArgs(resolved.Server, info.OwnerClientID, selectTail...)
	if output, err := runner(focusCtx, env.BinaryPath, selectArgs...); err != nil {
		return formatCommandError("rex do session.select", output, err)
	}
	return nil
}

// FocusCommand returns the Rex CLI command an agent should run to switch focus
// to editor's block and display its tab in Rex.app.
func FocusCommand(editor Location, callerSession string) string {
	command := fmt.Sprintf("rex block focus -s %s %s", editor.Session, editor.Block)
	switch {
	case editor.Window != "":
		command += fmt.Sprintf(" && rex do session.select session_id=%s window_id=%s", editor.Session, editor.Window)
	case callerSession != "" && callerSession != editor.Session:
		command += fmt.Sprintf(" && rex do session.select session_id=%s", editor.Session)
	}
	return command
}

// ValidateID reports whether value is a safe Rex resource identifier (such as
// block:<uuid> or session:<uuid>) that cannot be interpreted as a CLI flag.
func ValidateID(value string) bool {
	if len(value) == 0 || len(value) > maxIDLength || value[0] == '-' {
		return false
	}
	for index := 0; index < len(value); index++ {
		char := value[index]
		valid := (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == ':' || char == '.' || char == '_' || char == '-'
		if !valid {
			return false
		}
	}
	return true
}

// ValidateServer reports whether value is a safe Rex server endpoint string.
func ValidateServer(value string) bool {
	if len(value) == 0 || len(value) > maxServerLength || value[0] == '-' {
		return false
	}
	for index := 0; index < len(value); index++ {
		char := value[index]
		if char <= 0x20 || char >= 0x7f {
			return false
		}
	}
	return true
}

func baseArgs(server, client string, rest ...string) []string {
	args := make([]string, 0, len(rest)+6)
	if server != "" {
		args = append(args, "--server", server)
	}
	if client != "" {
		args = append(args, "--client", client)
	}
	args = append(args, "--timeout", cliTimeoutValue)
	return append(args, rest...)
}

func defaultRunCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, binary, args...).CombinedOutput()
}

func formatCommandError(command string, output []byte, err error) error {
	detail := strings.TrimSpace(string(output))
	if detail == "" {
		return fmt.Errorf("%s failed: %w", command, err)
	}
	if firstLine, _, _ := strings.Cut(detail, "\n"); firstLine != "" {
		detail = firstLine
	}
	return fmt.Errorf("%s: %s", command, detail)
}

func resolveBinary(binDir string, lookPath func(string) (string, error), isExecutable func(string) bool) string {
	name := "rex"
	if runtime.GOOS == "windows" {
		name = "rex.exe"
	}
	if binDir != "" && isExecutable != nil {
		candidate := filepath.Join(binDir, name)
		if isExecutable(candidate) {
			return candidate
		}
	}
	if lookPath != nil {
		if found, err := lookPath("rex"); err == nil && found != "" {
			return found
		}
	}
	return ""
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}
