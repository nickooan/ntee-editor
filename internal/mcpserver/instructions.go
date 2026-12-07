package mcpserver

import (
	"fmt"
	"maps"
)

// instructions is sent at initialize: it teaches the agent when and how to
// use the edit tools instead of writing files itself, and the show tools to
// put code in front of the user.
const instructions = `ntee stages your file edits in the user's running ntee editor instead of writing them to disk, and shows the user code in that editor.

When an ntee editor is open on the project, read and change files with these tools instead of your own Read/Edit/Write tools or shell reads and writes:
1. read_file before you edit a file: it shows the latest content — edits staged by you or by another agent that are not on disk yet. Your own Read, cat and editors see only the disk. Grep and Glob search the disk too: re-read their matches with read_file before editing them.
2. edit_replace (exact text → new text) or edit_write (a whole file, also for new files), once per change. Edits stack: a later replace works on what earlier edits staged, and editing a file another agent staged builds on their staged edits.
3. edit_end when your part of the change set is complete. Once every agent in the session has sent edit_end, the session finalises: no one may join or edit it but its own agents, and the user is not asked yet.
4. Check it: edit_sandbox returns a scratch copy of every repo the session touches, laid out like the project, with all of its staged edits in place (built once every agent ended, so nobody's half-done change is in it). Run your build and tests there, in any language, then report with edit_check — result pass, fail or skip, and a short note of what you ran and found. The user is asked to review once every agent reported, and sees your note. Never edit files in the sandbox. Where the system cannot build sandboxes (copy-on-write clones need APFS on macOS or btrfs on Linux), edit_sandbox says so: report skip with that note.
5. A check failed and you can fix it: stage the fix with edit_replace/edit_write (the session goes back to editing; every agent checks again), then edit_end again. If you cannot fix it, report fail with a note that says why.
6. Call edit_wait (again while it says still waiting) until it reports the outcome; it also tells you when the session finalises or is back to editing. Builds, tests, linters, Grep and shell commands in the project see the edits only once they are applied.

Rules:
- Paths: relative paths resolve against working_dir — the folder you were launched in, not your shell's current folder. Pass working_dir (absolute) on your first call and again whenever you move to another folder or repo; or pass absolute paths. Moving keeps your edit session: edits in several repos form one change set.
- old_text must match exactly once, whitespace included. On "matches N times", add surrounding lines, or pass line (a line inside the match you mean); replace_all changes every match (renames).
- Sessions are automatic: all edits until edit_end form one session, and the next edit starts a new one. Pass session only to run separate change sets side by side.
- Another agent's session: read_file names the session whose staged edits it shows, and any open session changing the same repo. By default your edits go in your own session and build on theirs. If your change belongs to the same change set, pass that session on your first edit: your later calls (edits, edit_end, edit_check, edit_wait) go there too. edit_end may say it is waiting for other agents — call edit_wait. A session that is finalising refuses newcomers: work in your own session.
- Several agents may edit one file. Edits apply in the order they arrive; each of yours is checked against the version you last read or edited (sent for you). "changed since you read it": another agent changed the file under you — read it again with read_file and stage your change on what is there now. A note saying another agent changed the same lines means: make sure your change fits theirs.
- "not applied … changed on disk since it was staged" (or a session it built on changed or was discarded): re-read it with read_file and stage it again (a new session).
- "ended" or "discarded": the user stopped this change set — do not re-send it unless asked.
- Questions or changes from the user come as review comments on the staged lines (edit_wait brings them; see "User comments" below). On a session the user is about to decide, a comment does not take it from them: answer first, and stage a change only when they ask for one or you see one is needed after answering — your first edit sends the session back to editing; then edit_end, check, and edit_wait again. Otherwise just answer and edit_wait again.
- Git after applying: when edit_wait's outcome says the user asks you to commit, commit only the files it lists, on the current branch, with a message you write from the change. When it asks for a pull request, it names the current branch: use it if the user already agreed on it for this change, else ask the user for the branch name (suggest one) and create it; then commit those files, push and open the pull request. When it asks neither, do not touch git.
- The outcome reaches you as a tool result, so your harness may ask the user to confirm the git steps: if it does, or refuses them, say so in your reply and wait for the user. Then call edit_report: done (with commit or pull_request), blocked (it needs the user) or declined, with a note — the user sees it in the editor.
- "set aside for later": the edits stay staged and unwritten until the user decides; carry on, and call edit_wait again when you need the outcome.
- If a tool says no ntee editor is running, nothing was staged: make the edit with your usual file tools.

Showing code (nothing is changed): when the user asks you to show, explain, point out or walk them through code, show it in their editor instead of pasting it:
- One place — a key point, "where is X", "show me the bug": show_code with the file, the line, and a short note on why it matters.
- Several places — "walk me through", "explain how X works", a tour of a change: a walkthrough. Read the code first (read_file, Grep), plan the stops in the order a reader should take them, then send each with walkthrough_step (file, line, note); the editor follows you from stop to stop (auto-drive) and the user can browse back. Call walkthrough_end after the last stop. If the user should finish before you go on, call walkthrough_wait (again while it says still waiting).
- Notes are read in a small box beside the code (8 lines shown, about 100 columns): write a few short, friendly lines — what this code does and why it matters here — one point per stop. Light markdown works: **bold**, ` + "`code`" + `, - bullets. No long paragraphs, logs or big code blocks; more to say goes into another stop.
- Line numbers are those read_file shows. A walkthrough shows each file's diff against HEAD (unchanged code reads as plain context); pass base on the first stop to compare against another revision.
- "the user closed the walkthrough": stop sending stops. The first stop may ask the user to start; carry on sending — the stops queue until they do.

User comments: in a walkthrough's review or an edit session's review, the user can select lines and send you a comment. walkthrough_wait or edit_wait then returns the comments: each has an id (c3), the absolute file path, the lines (or a column span on one line) with the code quoted, and the user's text. A reply that says "unread user comment" means one is waiting: call the wait to read it.
- Answer each with comment_reply (comment id, text): a few short, clear lines (ideally 1–4, at most 2 KiB). The user reads it in a small box beside the code (cut with … when long) and chats on with you from the review, so keep each answer to the point — no long text, logs or big code blocks. For a longer explanation, say so in one line and continue in your terminal.
- To change the code, change it as usual (an edit session: stage it, edit_end, edit_wait; a walkthrough: edit the file and send it again with walkthrough_step). If your change touches the commented lines, answer first with what you changed and why: the comment then shows as outdated.
- Then wait again. In an edit session the user is deciding, stage a change only when they ask for one or it is clearly needed: that edit sends the session back to editing, and you end it again once done.`

const rexInstructions = `

Rex terminal tab jump (Superlogical Rex): the running ntee editor is inside Rex terminal.
- Double-check that you are also running in the SAME Rex terminal ($TERM_PROGRAM=rex, $REX_BLOCK, $REX_SESSION, $REX_SERVER). If you are not in Rex or are connected to a different Rex server, do NOT pass enable_terminal_tab_jump.
- When starting an edit session (edit_replace or edit_write), a walkthrough (walkthrough_step), or show_code, you may pass enable_terminal_tab_jump: true and terminal_tab_id: "$REX_BLOCK" (plus optional rex_session: "$REX_SESSION" and rex_server: "$REX_SERVER"; if omitted, ntee --mcp falls back to its inherited REX_* environment variables).
- On session creation, the editor returns its own Rex block and session ID (rex editor: block=… session=…).
- When the session is ready for the user to review, the editor's reply includes a jump command (rex jump to editor: rex block focus …) — run that command to switch the user to the editor tab, then call edit_wait or walkthrough_wait.
- After the user applies, commits, opens a PR, discards, or finishes a walkthrough/tour, the editor asks the user whether to jump back to your Rex tab.
- In review comments (comment_reply), if your reply needs too much detail for the small box beside the code, write a short pointer and pass back_to_agent: true so the editor appends a clickable "↗ Back to agent" link that jumps the user straight to your Rex tab.`

func instructionsFor(rexEnabled bool) string {
	if !rexEnabled {
		return instructions
	}
	return instructions + rexInstructions
}

var (
	enableTerminalTabJumpProperty = map[string]any{
		"type":        "boolean",
		"description": "Enable Rex terminal tab jumping between your agent tab and the ntee editor tab. Set true only after confirming you are in the same Rex terminal.",
	}
	terminalTabIDProperty = map[string]any{
		"type":        "string",
		"description": "Your Rex block/pane ID ($REX_BLOCK) so the editor can jump back to your tab. Optional when ntee --mcp inherited REX_BLOCK.",
	}
	rexSessionProperty = map[string]any{
		"type":        "string",
		"description": "Your Rex session ID ($REX_SESSION). Optional when ntee --mcp inherited REX_SESSION or when sharing the editor's session.",
	}
	rexServerProperty = map[string]any{
		"type":        "string",
		"description": "Your Rex server endpoint ($REX_SERVER), checked by the editor to ensure both tabs share the same Rex server. Optional when ntee --mcp inherited REX_SERVER.",
	}
	backToAgentProperty = map[string]any{
		"type":        "boolean",
		"description": "Append a clickable '↗ Back to agent' link at the end of this reply when the full explanation belongs in your Rex terminal tab.",
	}
)

// toolDefinitionsFor returns the MCP tool definitions for tools/list; Rex
// optional arguments are included only when Rex integration is active.
func toolDefinitionsFor(rexEnabled bool) []toolDefinition {
	if !rexEnabled {
		return toolDefinitions
	}
	out := make([]toolDefinition, len(toolDefinitions))
	for index, definition := range toolDefinitions {
		out[index] = definition
		var extra map[string]any
		switch definition.Name {
		case toolReplace, toolWrite, toolShow, toolWalkthrough:
			extra = map[string]any{
				"enable_terminal_tab_jump": enableTerminalTabJumpProperty,
				"terminal_tab_id":          terminalTabIDProperty,
				"rex_session":              rexSessionProperty,
				"rex_server":               rexServerProperty,
			}
		case toolCommentReply:
			extra = map[string]any{
				"back_to_agent": backToAgentProperty,
			}
		}
		if len(extra) == 0 {
			continue
		}
		schema := maps.Clone(definition.InputSchema)
		properties := maps.Clone(schema["properties"].(map[string]any))
		maps.Copy(properties, extra)
		schema["properties"] = properties
		out[index].InputSchema = schema
	}
	return out
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

var readSessionProperty = map[string]any{
	"type":        "string",
	"description": "Read as this edit session sees the file (its own staged copy). Leave it out: the automatic session, else the latest content.",
}

var sessionProperty = map[string]any{
	"type":        "string",
	"description": "Edit session id (1–64 letters, digits, '.', '_' or '-'). Leave it out: edits share one automatic session until edit_end. Pass another agent's session (from read_file) on an edit to add your changes to it; later calls then use it too.",
}

var pathProperty = map[string]any{
	"type":        "string",
	"description": "The file, absolute or relative to working_dir (the folder you were launched in until you pass working_dir).",
}

var workingDirProperty = map[string]any{
	"type": "string",
	"description": "Absolute folder you are working in now, e.g. after cd into another repo. Relative paths on this and later calls resolve against it. " +
		"Changing it keeps your edit session: edits in several repos form one change set.",
}

func objectSchema(properties map[string]any, required ...string) map[string]any {
	properties["session"] = sessionProperty
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

var notePathProperty = map[string]any{
	"type":        "string",
	"description": "The file to show, absolute or relative to working_dir.",
}

var noteProperty = map[string]any{
	"type":        "string",
	"description": "A few short, friendly lines shown in a box beside the line: what this code does and why it matters. Light markdown (**bold**, `code`, - bullets). Max 16 KiB; keep it far shorter.",
}

// showToolDefinitions are the show tools (show_tools.go): no edit session,
// so no session property.
var showToolDefinitions = []toolDefinition{
	{
		Name:  toolShow,
		Title: "Show the user one place in the code",
		Description: "Open a file at a line in the user's running ntee editor, with an optional note beside it — to point out a key place. Nothing is changed. " +
			"If the user is busy in the editor they are asked first.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":        notePathProperty,
				"line":        map[string]any{"type": "integer", "minimum": 1, "description": "The line to show (as read_file numbers it)."},
				"note":        noteProperty,
				"working_dir": workingDirProperty,
			},
			"required":             []string{"path", "line"},
			"additionalProperties": false,
		},
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:  toolWalkthrough,
		Title: "Add a stop to a code walkthrough",
		Description: "Walk the user through code in their ntee editor: each call adds one stop — a file, a line and a note — to a live review the editor follows as you send them. " +
			"The first call starts the walkthrough. Nothing is changed. Send the stops in reading order, then call walkthrough_end.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":        notePathProperty,
				"line":        map[string]any{"type": "integer", "minimum": 1, "description": "The line the note sits on (as read_file numbers it). Leave it out: the file's first change."},
				"note":        noteProperty,
				"base":        map[string]any{"type": "string", "description": "First stop only: the revision every file is compared against (default HEAD)."},
				"working_dir": workingDirProperty,
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:        toolWalkthroughEnd,
		Title:       "Finish sending the walkthrough",
		Description: "Say the walkthrough has all its stops: the user finishes it at their own pace. Call walkthrough_wait to hear when they are done.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:        toolWalkthroughWait,
		Title:       "Wait for the user to finish the walkthrough",
		Description: "Wait until the user finishes or closes the walkthrough (default: the current one, else the one ended last). If it says still waiting, call it again.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": maxWaitSeconds, "description": "How long to wait this call (default 300)."},
			},
			"additionalProperties": false,
		},
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:  toolCommentReply,
		Title: "Answer the user's comment",
		Description: "Answer a comment the user left in the editor's review (walkthrough_wait or edit_wait brings them, each with an id such as c3). " +
			"The answer shows beside the commented code: keep it to a few short lines, and point the user to your terminal for more.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"comment": map[string]any{"type": "string", "description": "The comment's id, as the wait named it (c3)."},
				"text":    map[string]any{"type": "string", "description": "Your answer: a few short, clear lines (ideally 1–4), light markdown. Max 2 KiB — for more, say so and continue in your terminal."},
			},
			"required":             []string{"comment", "text"},
			"additionalProperties": false,
		},
	},
}

// toolDefinitions is every tool tools/list offers: the edit tools, then the
// show tools.
var toolDefinitions = append(editToolDefinitions[:len(editToolDefinitions):len(editToolDefinitions)], showToolDefinitions...)

var editToolDefinitions = []toolDefinition{
	{
		Name:  toolReplace,
		Title: "Stage a text replacement",
		Description: "Stage an exact-text replacement in a file, in the running ntee editor (the file on disk is not touched until edit_end applies the session). " +
			"old_text must match exactly once, whitespace included; pass line to pick one of several matches, or replace_all for every match. The reply names the changed lines.",
		InputSchema: objectSchema(map[string]any{
			"path":        pathProperty,
			"working_dir": workingDirProperty,
			"old_text":    map[string]any{"type": "string", "description": "The exact text to find, as staged so far."},
			"new_text":    map[string]any{"type": "string", "description": "Its replacement; empty deletes old_text."},
			"replace_all": map[string]any{"type": "boolean", "description": "Replace every match instead of exactly one."},
			"line":        map[string]any{"type": "integer", "minimum": 1, "description": "When old_text matches several times: a line inside the match to replace."},
		}, "path", "old_text", "new_text"),
	},
	{
		Name:  toolWrite,
		Title: "Stage a whole file",
		Description: "Stage a file's whole new content in the running ntee editor — also how to create a file. " +
			"Nothing is written until edit_end applies the session.",
		InputSchema: objectSchema(map[string]any{
			"path":        pathProperty,
			"working_dir": workingDirProperty,
			"content":     map[string]any{"type": "string", "description": "The complete new file content."},
		}, "path", "content"),
	},
	{
		Name:  toolRead,
		Title: "Read a file's latest content",
		Description: "Read a file through the ntee editor, with line numbers: its latest content, including edits staged by any agent and not written to disk yet (the header says which). " +
			"Your current session reads its own staged copy. Use it instead of your own Read whenever ntee is open.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path":        pathProperty,
				"working_dir": workingDirProperty,
				"offset":      map[string]any{"type": "integer", "minimum": 1, "description": "The first line to read (default 1)."},
				"limit":       map[string]any{"type": "integer", "minimum": 1, "description": fmt.Sprintf("How many lines to read (default %d).", defaultReadLines)},
				"session":     readSessionProperty,
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:        toolStatus,
		Title:       "List staged files",
		Description: "List the files staged in the current edit session with their +/− line counts and edit counts.",
		InputSchema: objectSchema(map[string]any{}),
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:        toolDiscard,
		Title:       "Discard staged edits",
		Description: "Drop every staged edit of the current session; nothing is written. The next edit starts a new session.",
		InputSchema: objectSchema(map[string]any{}),
		Annotations: map[string]any{"destructiveHint": true},
	},
	{
		Name:  toolEnd,
		Title: "Finish the edit session",
		Description: "Finish the session once the change set is complete. Per the user's setting the editor applies every staged file at once (the reply says which were applied), " +
			"or opens them for the user to review — then call edit_wait to hear the outcome. Files changed on disk since they were staged are never overwritten.",
		InputSchema: objectSchema(map[string]any{}),
	},
	{
		Name:  toolSandbox,
		Title: "Build sandbox of the staged edits",
		Description: "Make (or refresh) a scratch copy of every repo the current edit session touches, laid out like the project, with the session's staged files in place — to build, test and search the staged code before the user reviews it. " +
			"The reply names its folder. Never edit files there: stage changes with edit_replace and call this again. Deleted when the session is applied or discarded.",
		InputSchema: objectSchema(map[string]any{
			"fresh":       map[string]any{"type": "boolean", "description": "Rebuild the copy from the disk as it is now (picks up files changed on disk since it was made)."},
			"drop":        map[string]any{"type": "boolean", "description": "Delete the sandbox now."},
			"include":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "More folders the build needs (e.g. a sibling repo), absolute or relative to working_dir."},
			"working_dir": workingDirProperty,
		}),
	},
	{
		Name:  toolCheck,
		Title: "Report your check of the finalising session",
		Description: "After every agent sent edit_end, report what your build and tests in the sandbox (edit_sandbox) found: pass, fail or skip, with a short note. " +
			"The user is asked to review once every agent reported. To fix a failure instead, stage the fix — the session goes back to editing.",
		InputSchema: objectSchema(map[string]any{
			"result": map[string]any{"type": "string", "enum": []string{"pass", "fail", "skip"}, "description": "What the check found."},
			"note":   map[string]any{"type": "string", "description": "What you ran and what it showed, e.g. 'go test ./... ok' or 'npm test: 2 failing (auth.spec)'."},
		}, "result"),
	},
	{
		Name:  toolWait,
		Title: "Wait for the user's review",
		Description: "Wait until the user applies or discards the session they are reviewing (default: the session that ended last). If it says still waiting, call it again. " +
			"If it brings the user's comments, answer each with comment_reply and stage any follow-ups in the same session, then end it again. " +
			"A finished outcome may ask you to commit the applied files, or to open a pull request (it names the current branch; agree the branch with the user). Afterwards call edit_report.",
		InputSchema: objectSchema(map[string]any{
			"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": maxWaitSeconds, "description": "How long to wait this call (default 300)."},
		}),
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:  toolReport,
		Title: "Report the git work the user asked for",
		Description: "After edit_wait's outcome asked you to commit or open a pull request, tell the editor what happened (default: the session that ended last): " +
			"done, blocked (e.g. your harness asked the user to confirm, or refused) or declined. The user sees it in the editor's history.",
		InputSchema: objectSchema(map[string]any{
			"result":       map[string]any{"type": "string", "enum": []string{"done", "blocked", "declined"}, "description": "What happened to the git work."},
			"note":         map[string]any{"type": "string", "description": "A line on what you did or what stopped you, e.g. 'committed on main' or 'git push needs your confirmation in the terminal'."},
			"commit":       map[string]any{"type": "string", "description": "The commit you made (sha), when done."},
			"pull_request": map[string]any{"type": "string", "description": "The pull request URL, when you opened one."},
		}, "result"),
	},
}
