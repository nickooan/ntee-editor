// Package rexterm detects Superlogical Rex terminal environments and invokes
// the Rex CLI to focus terminal blocks and sessions without blocking the UI.
package rexterm

import (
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

// Location identifies one terminal pane (block) on an optional Rex server
// endpoint. Rex exports only REX_BLOCK and REX_SERVER to a pane, so the
// block's session and window (tab) are looked up with InspectBlock when needed.
type Location struct {
	Server string
	Block  string
}

// BlockInfo holds the live session, window (tab) and owning Rex app client
// returned by `rex block inspect --json`.
type BlockInfo struct {
	SessionID     string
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
	block := strings.TrimSpace(getenv("REX_BLOCK"))
	server := strings.TrimSpace(getenv("REX_SERVER"))
	if !ValidateID(block) {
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
			Server: server,
			Block:  block,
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
// server when the target omitted one.
func (env Environment) ResolveTarget(target Location) (Location, error) {
	if !env.Detected {
		return Location{}, errors.New("editor is not running in Rex terminal")
	}
	block := strings.TrimSpace(target.Block)
	if !ValidateID(block) {
		return Location{}, fmt.Errorf("invalid Rex block id %q", target.Block)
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
	return Location{Server: server, Block: block}, nil
}

// InspectBlock queries the Rex server for target's current session, window
// (tab) and owning app client IDs.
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
	args := baseArgs(resolved.Server, "", "block", "inspect", resolved.Block, "--json")
	output, err := runner(inspectCtx, env.BinaryPath, args...)
	if err != nil {
		return BlockInfo{}, formatCommandError("rex block inspect", output, err)
	}
	var payload struct {
		SessionID string `json:"session_id"`
		Block     struct {
			WindowID string `json:"window_id"`
			Owner    string `json:"owner"`
		} `json:"block"`
	}
	if err := json.Unmarshal(output, &payload); err != nil {
		return BlockInfo{}, fmt.Errorf("parse rex block inspect: %w", err)
	}
	var info BlockInfo
	if ValidateID(payload.SessionID) {
		info.SessionID = payload.SessionID
	}
	if ValidateID(payload.Block.WindowID) {
		info.WindowID = payload.Block.WindowID
	}
	if ValidateID(payload.Block.Owner) {
		info.OwnerClientID = payload.Block.Owner
	}
	return info, nil
}

// Focus looks up target's session, window and owning app client, switches Rex
// focus to target's block, and instructs that client to display the window
// (tab) via `session.select`. `rex block focus` alone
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

	info, err := env.InspectBlock(focusCtx, resolved)
	if err != nil {
		return err
	}
	if info.SessionID == "" {
		return errors.New("rex block inspect: no session for block " + resolved.Block)
	}

	focusArgs := baseArgs(resolved.Server, "", "block", "focus", resolved.Block)
	if output, err := runner(focusCtx, env.BinaryPath, focusArgs...); err != nil {
		return formatCommandError("rex block focus", output, err)
	}

	selectTail := []string{"do", "session.select", "session_id=" + info.SessionID}
	if info.WindowID != "" {
		selectTail = append(selectTail, "window_id="+info.WindowID)
	}
	selectArgs := baseArgs(resolved.Server, info.OwnerClientID, selectTail...)
	if output, err := runner(focusCtx, env.BinaryPath, selectArgs...); err != nil {
		return formatCommandError("rex do session.select", output, err)
	}
	return nil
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
