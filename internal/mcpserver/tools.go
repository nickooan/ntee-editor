package mcpserver

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/rexterm"
)

const (
	defaultWaitSeconds = 300
	maxWaitSeconds     = int(extmsg.MaxSessionWait / time.Second)
	// waitReplyMargin is how much longer than its budget a wait listens:
	// the editor answers "ok waiting" just before the budget runs out.
	waitReplyMargin = 5 * time.Second
	// defaultReadLines and maxReadLineRunes shape read_file's output like a
	// numbered file read.
	defaultReadLines = 2000
	maxReadLineRunes = 2000
)

const (
	toolReplace = "edit_replace"
	toolWrite   = "edit_write"
	toolRead    = "read_file"
	toolStatus  = "edit_status"
	toolDiscard = "edit_discard"
	toolEnd     = "edit_end"
	toolWait    = "edit_wait"
	toolSandbox = "edit_sandbox"
	toolCheck   = "edit_check"
	toolReport  = "edit_report"
	toolDelete  = "edit_delete"
)

type toolArguments struct {
	Session         string   `json:"session"`
	Path            string   `json:"path"`
	OldText         *string  `json:"old_text"`
	NewText         *string  `json:"new_text"`
	ReplaceAll      bool     `json:"replace_all"`
	Line            int      `json:"line"`
	Content         *string  `json:"content"`
	TimeoutSeconds  int      `json:"timeout_seconds"`
	Offset          int      `json:"offset"`
	Limit           int      `json:"limit"`
	Fresh           bool     `json:"fresh"`
	Drop            bool     `json:"drop"`
	Include         []string `json:"include"`
	Result          string   `json:"result"`
	Note            string   `json:"note"`
	WorkingDir      string   `json:"working_dir"`
	Commit          string   `json:"commit"`
	PullRequest     string   `json:"pull_request"`
	Base            string   `json:"base"`
	Comment         string   `json:"comment"`
	Text            string   `json:"text"`
	BackToAgent     bool     `json:"back_to_agent"`
	Reason          string   `json:"reason"`
	TargetName      string   `json:"target_name"`
	TargetFileTypes string   `json:"target_file_types"`
	Name            *string  `json:"name"`
	FileTypes       *string  `json:"file_types"`
	Command         *string  `json:"command"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError"`
}

func textResult(text string, isError bool) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: text}}, IsError: isError}
}

// editTools turns tool calls into edit session requests. Each server process
// is one agent, named by prefix on every edit, end and status. Without a
// session argument, calls share one generated session id per process: it
// starts on the first edit (or is the other agent's session an edit joined)
// and is let go once the editor answers end or discard, so the next edit
// opens a new session; wait then targets the session that ended last.
type editTools struct {
	config Config
	prefix string

	mu        sync.Mutex
	current   string
	lastEnded string
	// lastOver: the session that ended last is the user's now (or over), so
	// the next edit starts a new session rather than reopening it.
	lastOver bool
	// lastSettled: a wait heard how the session that ended last finished
	// (applied, discarded, closed), so focus_editor no longer returns to it.
	lastSettled bool
	count       int
	// versions is each file's version as this agent last saw it (read_file
	// or an edit's reply), sent with its next edit so a change made under
	// it by another agent is caught.
	versions map[string]string
	// workingDir resolves relative paths: the launch folder until the agent
	// names another with working_dir. Changing it never touches the session.
	workingDir string
	// walkthrough is the show tools' live review session (show_tools.go):
	// started by the first walkthrough_step, let go once it ends;
	// lastWalkthrough is the one walkthrough_wait waits on after that.
	walkthrough      string
	walkthroughCount int
	lastWalkthrough  string
	// editorBlock is the editor's Rex tab as its last reply named it (a jump
	// to it, or a recall's answer): focus_editor's way back when the editor
	// cannot be asked.
	editorBlock string
}

func newEditTools(config Config) *editTools {
	stamp := config.Now().Format("20060102-150405")
	return &editTools{config: config, prefix: "mcp-" + stamp + "-" + strconv.Itoa(os.Getpid()), versions: map[string]string{}, workingDir: config.WorkingDir}
}

func (tools *editTools) currentWorkingDir() string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	return tools.workingDir
}

// useWorkingDir checks a working_dir argument and makes it the base for
// relative paths; changed reports whether it differs from the last one.
func (tools *editTools) useWorkingDir(folder string) (changed bool, err error) {
	if !filepath.IsAbs(folder) {
		return false, fmt.Errorf("working_dir must be an absolute folder, got %q", folder)
	}
	info, err := os.Stat(folder)
	if err != nil || !info.IsDir() {
		return false, fmt.Errorf("working_dir %s is not an existing folder", folder)
	}
	folder = filepath.Clean(folder)
	tools.mu.Lock()
	defer tools.mu.Unlock()
	changed = folder != tools.workingDir
	tools.workingDir = folder
	return changed, nil
}

func (tools *editTools) resolve(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(tools.currentWorkingDir(), path)
}

// sessionFor picks the call's session: the explicit one, else (for wait)
// the session that ended last, else the current one, started when needed.
func (tools *editTools) sessionFor(name, explicit string) (string, error) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if explicit != "" {
		// An edit naming another agent's session joins it: later calls
		// without a session go there too.
		if changesFiles(name) && tools.current == "" {
			tools.current = explicit
		}
		return explicit, nil
	}
	switch name {
	case toolRead:
		return tools.current, nil
	case toolSandbox, toolCheck:
		// After edit_end the session finalises: its sandbox and checks
		// belong to the session that ended.
		if session := cmp.Or(tools.current, tools.lastEnded); session != "" {
			return session, nil
		}
		return "", fmt.Errorf("no edit session yet — stage your edits and call %s first, or pass session", toolEnd)
	case toolWait, toolReport:
		if tools.lastEnded != "" {
			return tools.lastEnded, nil
		}
		if tools.current != "" {
			return tools.current, nil
		}
		return "", fmt.Errorf("no edit session to %s — call %s first, or pass session", map[string]string{toolWait: "wait on", toolReport: "report on"}[name], toolEnd)
	case toolReplace, toolWrite, toolDelete:
		switch {
		case tools.current != "":
		case tools.lastEnded != "" && !tools.lastOver:
			// A fix after edit_end goes to the same session: it is still
			// being edited or finalising, and the editor reopens it.
			tools.current = tools.lastEnded
		default:
			tools.count++
			tools.current = tools.prefix + "-" + strconv.Itoa(tools.count)
		}
	}
	if tools.current == "" {
		return "", fmt.Errorf("no edit session yet — stage an edit with %s or %s first, or pass session", toolReplace, toolWrite)
	}
	return tools.current, nil
}

// sessionClosed lets the current session go once the editor has answered
// its end or discard.
func (tools *editTools) sessionClosed(name, session string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if session == tools.current {
		tools.current = ""
	}
	if name == toolDiscard {
		tools.versions = map[string]string{}
	}
	if name == toolEnd {
		tools.lastEnded, tools.lastOver, tools.lastSettled = session, false, false
	}
}

// sessionSettled notes that a wait heard how the session finished.
func (tools *editTools) sessionSettled(session string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if session == tools.lastEnded {
		tools.lastSettled = true
	}
}

// sessionOver notes that the session is the user's now, or finished: the
// next edit starts a new session.
func (tools *editTools) sessionOver(session string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	// The versions this agent saw were of that session's copies, gone
	// now: its next edits are checked again once it reads.
	tools.versions = map[string]string{}
	if session == tools.lastEnded {
		tools.lastOver = true
	}
	if session == tools.current {
		tools.current = ""
	}
}

// sessionReopened notes that the user's comments sent back a session this
// agent ended: it is open for edits again, so the next edit without a
// session goes back to it instead of starting a new one.
func (tools *editTools) sessionReopened(session string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	tools.versions = map[string]string{} // read again before editing
	if tools.current == "" {
		tools.lastEnded, tools.lastOver, tools.lastSettled = session, false, false
	}
}

func (tools *editTools) versionOf(path string) string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	return tools.versions[path]
}

func (tools *editTools) saw(path, version string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	tools.versions[path] = version
}

// overReply reports whether a reply says the session takes no more edits:
// the user is reviewing it, it finished, or an edit was refused for that.
func overReply(line string) bool {
	return strings.Contains(line, extmsg.PhraseUserReviewing) || strings.HasPrefix(line, "ok finished") || strings.HasPrefix(line, "ended ") ||
		strings.HasPrefix(line, "error edit session") && strings.Contains(line, " applied ") || strings.Contains(line, extmsg.PhraseStartNewSession)
}

func (tools *editTools) call(ctx context.Context, name string, raw json.RawMessage) toolResult {
	var arguments toolArguments
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &arguments); err != nil {
			return textResult("bad arguments: "+err.Error(), true)
		}
	}
	if arguments.WorkingDir != "" && !takesWorkingDir(name) {
		return textResult(name+" takes no working_dir", true)
	}
	if arguments.BackToAgent && name != toolCommentReply {
		return textResult(name+" takes no back_to_agent — only "+toolCommentReply+" does", true)
	}
	workingDirNote := ""
	if arguments.WorkingDir != "" {
		changed, err := tools.useWorkingDir(arguments.WorkingDir)
		if err != nil {
			return textResult(err.Error()+" — nothing was sent", true)
		}
		if changed {
			workingDirNote = "working_dir now " + tools.currentWorkingDir() + " (relative paths resolve against it; your edit session is unchanged)\n"
		}
	}
	var result toolResult
	switch {
	case name == toolRecallUser:
		return tools.callRecallUser(ctx, arguments)
	case name == toolFocusEditor:
		return tools.callFocusEditor(ctx)
	case isOpCommandTool(name):
		result = tools.callOpCommand(ctx, name, arguments)
	case isShowTool(name):
		result = tools.callShow(ctx, name, arguments)
	default:
		result = tools.callEditor(ctx, name, arguments)
	}
	if result.IsError && (needsPath(name) || showNeedsPath(name)) && !filepath.IsAbs(arguments.Path) && strings.Contains(result.Content[0].Text, "no such file") {
		result.Content[0].Text += "\n(" + arguments.Path + " resolved against " + tools.currentWorkingDir() +
			" — if your current folder is elsewhere, pass working_dir or an absolute path)"
	}
	result.Content[0].Text = workingDirNote + tools.jumpToEditorWhenAsked(ctx, result.Content[0].Text)
	return result
}

func (tools *editTools) callEditor(ctx context.Context, name string, arguments toolArguments) toolResult {
	command, payload, err := commandFor(name, arguments)
	if err != nil {
		return textResult(err.Error(), true)
	}
	absolutePath := ""
	if needsPath(name) {
		absolutePath = tools.resolve(arguments.Path)
	}
	var paths []string
	if absolutePath != "" {
		paths = []string{absolutePath}
	}
	socketPath, err := tools.config.FindSocket(paths)
	if err != nil {
		return textResult(noEditorText(err), true)
	}
	session, err := tools.sessionFor(name, arguments.Session)
	if err != nil {
		return textResult(err.Error(), true)
	}

	request, timeout := "", tools.config.RequestTimeout
	switch name {
	case toolWait:
		seconds := arguments.TimeoutSeconds
		if seconds <= 0 {
			seconds = defaultWaitSeconds
		}
		budget := time.Duration(min(seconds, maxWaitSeconds)) * time.Second
		request, timeout = extmsg.EditWaitRequest(session, budget), budget+waitReplyMargin
	case toolCheck:
		request = extmsg.CheckRequest(session, tools.prefix, arguments.Result, arguments.Note)
	case toolReport:
		request = extmsg.ReportRequest(session, extmsg.ReportArgs{Result: arguments.Result, Commit: arguments.Commit, PullRequest: arguments.PullRequest}, arguments.Note)
	case toolSandbox:
		mode := ""
		switch {
		case arguments.Drop:
			mode = extmsg.SandboxDrop
		case arguments.Fresh:
			mode = extmsg.SandboxFresh
		}
		include := make([]string, len(arguments.Include))
		for index, folder := range arguments.Include {
			include[index] = tools.resolve(folder)
		}
		request, timeout = extmsg.SandboxRequest(session, mode, include), tools.config.SandboxTimeout
	default:
		target := absolutePath
		if name == toolReplace && arguments.Line > 0 {
			target += "#L" + strconv.Itoa(arguments.Line)
		}
		if request, err = extmsg.EditRequest(command, session, tools.prefix, target, payload); err != nil {
			return textResult(err.Error(), true)
		}
		if name == toolReplace || name == toolWrite {
			request = extmsg.WithExpect(request, tools.versionOf(absolutePath))
		}
		if changesFiles(name) || name == toolEnd {
			request = extmsg.WithRexAgent(request, tools.rexAgent())
		}
		switch {
		case name == toolEnd:
			timeout = tools.config.EndTimeout
		case changesFiles(name):
			// A file outside the project may wait for the user's OK; a
			// project file is staged and answered at once all the same.
			timeout = tools.config.OutsideEditTimeout
		}
	}

	line, body, hasBody, err := extmsg.SendEdit(ctx, socketPath, command, request, timeout)
	if err != nil {
		if name == toolWait && os.IsTimeout(err) {
			return textResult(stillWaitingText(session), false)
		}
		if errors.Is(err, extmsg.ErrNoReply) && name == toolRead {
			return textResult(err.Error()+"; call "+toolRead+" again", true)
		}
		if errors.Is(err, extmsg.ErrNoReply) {
			return textResult(err.Error()+"; edit session "+session+" stays staged if it was pending — check with "+toolStatus+", then call "+name+" again if needed", true)
		}
		return textResult("cannot reach the editor: "+err.Error(), true)
	}
	if name == toolEnd || name == toolDiscard {
		tools.sessionClosed(name, session)
	}
	if name == toolEnd && extmsg.IsErrorReply(line) && strings.Contains(line, "no edit session "+session) {
		return textResult("nothing staged in edit session "+session+" — any edits outside the project were already written when you made them; nothing to end", false)
	}
	if version := extmsg.VersionIn(line); version != "" && absolutePath != "" && (name == toolRead || name == toolReplace || name == toolWrite) {
		tools.saw(absolutePath, version)
	}
	if name == toolWait && (extmsg.IsCommentsReply(line) || strings.HasPrefix(line, "ok waiting") && strings.Contains(line, extmsg.PhraseBackToEditing)) {
		// The user talks with this agent about the session: a follow-up edit
		// (without session) goes back to it — for a ready one, that edit is
		// what sends it back to editing.
		tools.sessionReopened(session)
	}
	if name == toolWait && extmsg.IsCommentsReply(line) {
		return textResult(commentsText(line, toolWait)+"\nedit session: "+session, false)
	}
	if name == toolWait && (strings.HasPrefix(line, "ok finished") || extmsg.IsEndedReply(line)) {
		tools.sessionSettled(session)
	}
	if name == toolWait && strings.Contains(line, extmsg.PhraseUserBack) {
		return textResult(userBackText("edit session "+session, toolWait)+"\nedit session: "+session, false)
	}
	if overReply(line) {
		tools.sessionOver(session)
		if (name == toolReplace || name == toolWrite) && arguments.Session == "" && strings.Contains(line, extmsg.PhraseStartNewSession) {
			// The session this edit went to is the user's now: the edit
			// opens a new one (which builds on it) instead.
			return tools.callEditor(ctx, name, arguments)
		}
	}
	switch {
	case hasBody && name == toolRead:
		return textResult(readText(arguments, session, extmsg.BodyDetail(line), body), false)
	case name == toolRead:
		return textResult(forTools(line), extmsg.IsErrorReply(line))
	case hasBody:
		return textResult(body+"\nedit session: "+session, false)
	case name == toolWait && strings.HasPrefix(line, "ok waiting") && (strings.Contains(line, extmsg.PhraseFinalising) || strings.Contains(line, extmsg.PhraseBackToEditing)):
		return textResult(forTools(line)+"\nedit session: "+session, false)
	case name == toolWait && strings.HasPrefix(line, "ok waiting") && strings.Contains(line, extmsg.PhraseSetAside):
		return textResult("the user set edit session "+session+" aside for later — still staged, nothing written; carry on with other work, and call "+toolWait+" when you need their decision", false)
	case name == toolWait && (strings.HasPrefix(line, "ok waiting") || strings.HasPrefix(line, "waiting")):
		return textResult(stillWaitingText(session), false)
	case changesFiles(name) && tools.config.RexEnv.Detected && strings.Contains(line, extmsg.PhraseSessionStarted):
		return textResult(forTools(line)+"\n"+watchInEditorHint+"\nedit session: "+session, false)
	}
	return textResult(forTools(line)+"\nedit session: "+session, extmsg.IsErrorReply(line))
}

func noEditorText(err error) string {
	if errors.Is(err, extmsg.ErrNoEditor) {
		return "no ntee editor is open on this project — nothing was staged; make the edit with your usual file tools"
	}
	return "cannot find the ntee editor (" + err.Error() + ") — nothing was staged; make the edit with your usual file tools"
}

func stillWaitingText(session string) string {
	return "still waiting — the user hasn't finished reviewing edit session " + session + "; call " + toolWait + " again"
}

// commandFor checks a call's arguments and returns its socket command and,
// for write and replace, the payload.
func commandFor(name string, arguments toolArguments) (command, payload string, err error) {
	if needsPath(name) && strings.TrimSpace(arguments.Path) == "" {
		return "", "", fmt.Errorf("%s needs path: the file, relative to the project or absolute", name)
	}
	switch name {
	case toolReplace:
		if arguments.OldText == nil || *arguments.OldText == "" {
			return "", "", fmt.Errorf("%s needs old_text: the exact text to find (use %s to set a whole file)", name, toolWrite)
		}
		if arguments.NewText == nil {
			return "", "", fmt.Errorf("%s needs new_text: the replacement (an empty string deletes old_text)", name)
		}
		if arguments.Line > 0 && arguments.ReplaceAll {
			return "", "", fmt.Errorf("line picks one match — leave it off with replace_all")
		}
		return extmsg.CommandReplace, extmsg.EncodeReplace(extmsg.ReplacePayload{Old: *arguments.OldText, New: *arguments.NewText, All: arguments.ReplaceAll}), nil
	case toolWrite:
		if arguments.Content == nil {
			return "", "", fmt.Errorf("%s needs content: the whole new file", name)
		}
		return extmsg.CommandWrite, *arguments.Content, nil
	case toolDelete:
		return extmsg.CommandDelete, "", nil
	case toolRead:
		if arguments.Offset < 0 || arguments.Limit < 0 {
			return "", "", fmt.Errorf("offset and limit start at 1")
		}
		return extmsg.CommandRead, "", nil
	case toolStatus:
		return extmsg.CommandStatus, "", nil
	case toolDiscard:
		return extmsg.CommandDiscard, "", nil
	case toolEnd:
		return extmsg.CommandEnd, "", nil
	case toolCheck:
		if arguments.Result != extmsg.CheckPass && arguments.Result != extmsg.CheckFail && arguments.Result != extmsg.CheckSkip {
			return "", "", fmt.Errorf("%s needs result: pass, fail or skip", name)
		}
		return extmsg.CommandCheck, "", nil
	case toolReport:
		if arguments.Result != extmsg.ReportDone && arguments.Result != extmsg.ReportBlocked && arguments.Result != extmsg.ReportDeclined {
			return "", "", fmt.Errorf("%s needs result: done, blocked or declined", name)
		}
		if strings.ContainsAny(arguments.Commit+arguments.PullRequest, " \t\n") {
			return "", "", fmt.Errorf("commit and pull_request take a sha and a URL, without spaces")
		}
		return extmsg.CommandReport, "", nil
	case toolSandbox:
		if arguments.Drop && (arguments.Fresh || len(arguments.Include) > 0) {
			return "", "", fmt.Errorf("drop takes neither fresh nor include")
		}
		return extmsg.CommandSandbox, "", nil
	case toolWait:
		if arguments.TimeoutSeconds > maxWaitSeconds {
			return "", "", fmt.Errorf("timeout_seconds is at most %d", maxWaitSeconds)
		}
		return extmsg.CommandWait, "", nil
	}
	return "", "", fmt.Errorf("unknown tool: %s", name)
}

func needsPath(name string) bool {
	return name == toolReplace || name == toolWrite || name == toolRead || name == toolDelete
}

// changesFiles reports the tools that change a file: staged in the project,
// or written at once outside it.
func changesFiles(name string) bool {
	return name == toolReplace || name == toolWrite || name == toolDelete
}

func takesWorkingDir(name string) bool {
	return needsPath(name) || showNeedsPath(name) || isOpCommandTool(name) || name == toolSandbox
}

func (tools *editTools) rexAgent() *extmsg.RexAgent {
	if !tools.config.RexEnv.Detected {
		return nil
	}
	return &extmsg.RexAgent{Block: tools.config.RexEnv.Location.Block, Server: tools.config.RexEnv.Location.Server}
}

func (tools *editTools) jumpToEditorWhenAsked(ctx context.Context, text string) string {
	editorBlock, stripped, found := extmsg.RexFocusEditorIn(text)
	if !found {
		return text
	}
	if !tools.config.RexEnv.Detected {
		return stripped
	}
	tools.rememberEditorBlock(editorBlock)
	editor := rexterm.Location{Server: tools.config.RexEnv.Location.Server, Block: editorBlock}
	if err := tools.config.RexEnv.Focus(ctx, editor); err != nil {
		return stripped + "\ncould not jump the user to the editor's Rex tab (" + editorBlock + "): " + err.Error() + " — tell the user to switch to it"
	}
	return stripped + "\njumped the user to the editor's Rex tab (" + editorBlock + ")"
}

func (tools *editTools) rememberEditorBlock(block string) {
	tools.mu.Lock()
	tools.editorBlock = block
	tools.mu.Unlock()
}

func (tools *editTools) rememberedEditorBlock() string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	return tools.editorBlock
}

func knownTool(name string, rexEnabled bool) bool {
	for _, definition := range toolDefinitionsFor(rexEnabled) {
		if definition.Name == name {
			return true
		}
	}
	return false
}

var cliWaitHint = regexp.MustCompile(`run: ntee --msg --msg-edit-session \S+ wait`)

var cliEndHint = regexp.MustCompile(`run: ntee --msg --msg-edit-session \S+ end`)

var cliCommentReplyHint = regexp.MustCompile(`run: ntee --msg --msg-\S+-session \S+ --msg-note '<answer>' reply <comment id>`)

var cliSandboxHint = regexp.MustCompile(`run: ntee --msg --msg-edit-session \S+ sandbox`)

var cliReportHint = regexp.MustCompile(`run: ntee --msg --msg-edit-session \S+ --msg-note '<what happened>' report done\|blocked\|declined \[commit=<sha>\] \[pr=<url>\]`)

// hintsForTools rewrites the editor's ntee --msg hints into tool terms.
var hintsForTools = strings.NewReplacer(
	"ntee --msg show prints", toolRead+" shows",
	"read it again (ntee --msg read)", "read it again ("+toolRead+")",
	"its sandbox (sandbox)", "its sandbox ("+toolSandbox+")",
	"report with check pass, fail or skip", "report with "+toolCheck+" (pass, fail or skip)",
	"report with check,", "report with "+toolCheck+",",
	"add #L<n> to the path", "pass line",
	"with --msg-replace-all", "with replace_all",
)

func forTools(reply string) string {
	reply = cliReportHint.ReplaceAllString(reply, "call "+toolReport+" (result done, blocked or declined; commit or pull_request when you made one; a note saying what happened)")
	reply = cliSandboxHint.ReplaceAllString(reply, "call "+toolSandbox)
	reply = cliCommentReplyHint.ReplaceAllString(reply, "call "+toolCommentReply+" (comment, text)")
	reply = cliEndHint.ReplaceAllString(reply, "call "+toolEnd)
	return hintsForTools.Replace(cliWaitHint.ReplaceAllString(reply, "call "+toolWait))
}

// readText is read_file's output: a header saying where the content came
// from, the requested lines numbered like cat -n, and a footer when lines
// are left.
func readText(arguments toolArguments, session, detail, content string) string {
	header := arguments.Path + " — on disk, no staged edits"
	if from, staged := extmsg.StagedSessionIn(detail); staged {
		header = arguments.Path + " — latest staged content from edit session " + from + ", NOT on disk yet (your edits build on it; to add them to that change set instead, pass session=" + from + ")"
		if from == session {
			header = arguments.Path + " — your edit session " + from + "'s staged copy, NOT on disk yet"
		}
	}
	if stale, found := extmsg.StaleIn(detail); found {
		header += "\n⚠ your copy can no longer be applied as it is: " + stale + " — read the file without your session (or after leaving it) to see the latest, and stage your change on that in a new session, or join the session below it"
	}
	if repo, list, found := extmsg.AlsoEditingIn(detail); found {
		header += "\nopen edit sessions changing " + repo + ": " + list + " — if your change belongs with one of theirs, pass session=<its id> on your edits; else your own session builds on theirs"
	}
	if content == "" {
		return header + "\n(empty file)"
	}
	lines := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	first := max(arguments.Offset, 1)
	if first > len(lines) {
		return fmt.Sprintf("%s\n(offset %d is past the end: the file has %d lines)", header, first, len(lines))
	}
	count := arguments.Limit
	if count <= 0 {
		count = defaultReadLines
	}
	last := min(len(lines), first+count-1)
	var builder strings.Builder
	builder.WriteString(header + "\n")
	for index := first; index <= last; index++ {
		line := lines[index-1]
		if runes := []rune(line); len(runes) > maxReadLineRunes {
			line = string(runes[:maxReadLineRunes]) + fmt.Sprintf("… [line cut at %d characters]", maxReadLineRunes)
		}
		fmt.Fprintf(&builder, "%6d\t%s\n", index, line)
	}
	if last < len(lines) {
		fmt.Fprintf(&builder, "(lines %d–%d of %d — pass offset %d to read on)\n", first, last, len(lines), last+1)
	}
	return strings.TrimSuffix(builder.String(), "\n")
}
