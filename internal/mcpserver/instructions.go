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
- Git after applying: when edit_wait's outcome says the user asks you to commit, commit only the files it lists, on the current branch, with a message you write from the change. When it asks to commit & PR, it names the current branch: check whether that branch is the default branch or already has an open PR — if it has an open PR (and is not the default branch), check with the user that they are happy to commit only those files and push to that existing PR; otherwise (no open PR or on the default branch), ask the user to create a new branch (suggest a name from the change), commit only those files, push and open a pull request. When it asks neither, do not touch git.
- The outcome reaches you as a tool result, so your harness may ask the user to confirm the git steps: if it does, or refuses them, say so in your reply and wait for the user. Then call edit_report: done (with commit or pull_request), blocked (it needs the user) or declined, with a note — the user sees it in the editor.
- "set aside for later": the edits stay staged and unwritten until the user decides; carry on, and call edit_wait again when you need the outcome.
- If a tool says no ntee editor is running, nothing was staged: make the edit with your usual file tools.

Files outside the project (outside the folder the editor has open, such as ~/.claude/settings.json or another repo): use the same tools — read_file, edit_write, edit_replace, and edit_delete to delete one — not your own file tools, so the user sees and logs every change.
- They are never staged and never sandboxed: an applied edit is written to disk at once (the reply says "written outside the project") and needs no edit_end or edit_check of its own. The editor logs each one under your edit session, before and after.
- The user's setting decides whether such an edit asks them first. While it asks, the tool call waits for their answer (up to 5 minutes); do not call it again meanwhile.
- "the user rejected": nothing was changed. Do not retry it or make the change another way. If your task can go on without it, carry on; if it cannot, stop and tell the user plainly what you needed to change and why, and ask how to proceed.
- "no answer from the user": nothing was changed; ask the user in your terminal whether to try again.
- edit_delete takes only files outside the project; delete a project file the usual way.

Showing code (nothing is changed): when the user asks you to show, explain, point out or walk them through code, show it in their editor instead of pasting it:
- One place — a key point, "where is X", "show me the bug": show_code with the file, the line, and a short note on why it matters.
- Several places — "walk me through", "explain how X works", a tour of a change: a walkthrough. Read the code first (read_file, Grep), plan the stops in the order a reader should take them, then send each with walkthrough_step (file, line, note); the editor follows you from stop to stop (auto-drive) and the user can browse back. Call walkthrough_end after the last stop. If the user should finish before you go on, call walkthrough_wait (again while it says still waiting). Send each walkthrough call one at a time, never in parallel — the stops must arrive in order, before the end. While the user still has the walkthrough open, a further walkthrough_step after walkthrough_end adds to the same walkthrough (the new stop appears in the review); call walkthrough_end again after it. Only once they finished or closed it does a step start a new walkthrough.
- Notes are read in a small box beside the code (8 lines shown, about 100 columns): write a few short, friendly lines — what this code does and why it matters here — one point per stop. Light markdown works: **bold**, ` + "`code`" + `, - bullets. No long paragraphs, logs or big code blocks; more to say goes into another stop.
- Line numbers are those read_file shows. A walkthrough shows each file's diff against HEAD (unchanged code reads as plain context); pass base on the first stop to compare against another revision.
- "the user closed the walkthrough": stop sending stops. The first stop may ask the user to start; carry on sending — the stops queue until they do.

User comments: in a walkthrough's review or an edit session's review, the user can select lines and send you a comment. walkthrough_wait or edit_wait then returns the comments: each has an id (c3), the absolute file path, the lines (or a column span on one line) with the code quoted, and the user's text. A reply that says "unread user comment" means one is waiting: call the wait to read it.
- Answer each with comment_reply (comment id, text): a few short, clear lines (ideally 1–4, at most 2 KiB). The user reads it in a small box beside the code (cut with … when long) and chats on with you from the review, so keep each answer to the point — no long text, logs or big code blocks. For a longer explanation, say so in one line and continue in your terminal.
- To change the code, change it as usual (an edit session: stage it, edit_end, edit_wait; a walkthrough: edit the file and send it again with walkthrough_step). If your change touches the commented lines, answer first with what you changed and why: the comment then shows as outdated.
- Then wait again. In an edit session the user is deciding, stage a change only when they ask for one or it is clearly needed: that edit sends the session back to editing, and you end it again once done.

Ctrl+R op-commands (global shell command templates stored in ~/.ntee-editor/global/): when the user asks you to list, generate, create, modify or delete a Ctrl+R script, use op_command_list, op_command_create, op_command_update and op_command_delete — never edit ~/.ntee-editor directly.
- Call op_command_list first before creating, updating or deleting when you are unsure what commands already exist.
- Templates are single-line sh -c commands (join steps with && or ; — no embedded newlines) executed from the editor's workspace root.
- Placeholders: {$1}, {$2}, … for required user args; {$N or default} / {$N or "quoted text"} / {$N or ""} for optional args; {#"-flag $N"} for a fragment included only when $N is given; {$fpath} for the open file's workspace-relative path; {$dpath} for its directory. Values are auto-shell-quoted at run time, so placeholders must sit bare outside quotes and never right after \ or $.
- file_types is "*" (all files) or a comma list of extensions/names such as "go,rb" or "Dockerfile".
- Depending on the user's setting (Ctrl+T › external › op-commands), create/update/delete may ask for their OK in the editor (waiting up to 5 minutes). On "the user rejected", nothing was changed — do not retry it.`

const rexInstructions = `

Rex terminal (Superlogical Rex): you run in a Rex tab, and tab jumps are automatic — ntee --mcp tells the editor your tab, jumps the user to the editor's tab when something is ready for them, and the editor jumps them back to your tab when they finish. Pass no Rex ids.
- comment_reply: when an answer needs more than the small box, write a short pointer, pass back_to_agent: true (the editor adds a clickable "↗ Back to agent" link that jumps the user to your tab), and continue in your terminal.
- recall_user: brings the user from the editor back to your tab, with a one-line reason they see first (the editor counts down, and they may choose to stay). Call it when you need the user in your terminal and they are in the editor — above all after they rejected a file outside the project that your task cannot go on without, when commit & PR needs their confirmation (whether to push to an existing open PR, or to create a new branch and push), or when a comment needs a longer answer: call recall_user, then ask or explain in your terminal. Do not call it for routine progress.
- Commit & PR after applying: when edit_wait reports a commit & PR follow-up, check whether the current branch is the default branch or has an open PR, then call recall_user to bring the user back to your Rex tab before asking them — either to confirm pushing to the existing open PR (when one is open and not on the default branch) or to confirm creating a new branch and pushing (when no PR is open or on the default branch).
- "the user came back to your tab": a wait answers so when the user clicked Back to agent in the review.
- The user in your terminal (after a recall, or that answer): the session, review or walkthrough stays open — do not end or discard it. But do not wait while they are with you: talk, and end your turn so they can type freely. Nothing is lost meanwhile: new comments and their decision wait in the editor for your next edit_wait / walkthrough_wait.
- Starting a new edit session in auto mode: when you work without asking the user before each step (auto mode, or edits accepted automatically), call focus_editor right after the edit that starts a new edit session (its reply says so), so the user watches your edits live in the editor's review instead of your terminal; then carry on editing — no wait needed until edit_end. If the user approves your steps in your terminal, do not move them.
- focus_editor: takes the user back to the editor's tab — when they ask, or when your answer is done and they should carry on reviewing there. Only then call edit_wait / walkthrough_wait again. Replies that jump name the editor's tab.
- Session ended in the editor: if focus_editor answers that the session already ended (applied, discarded or closed), the user was not sent there. Tell them it ended; do not start a new session, and do not send them to the editor unless they ask.`

func instructionsFor(rexEnabled bool) string {
	if !rexEnabled {
		return instructions
	}
	return instructions + rexInstructions
}

var (
	backToAgentProperty = map[string]any{
		"type":        "boolean",
		"description": "Append a clickable '↗ Back to agent' link at the end of this reply when the full explanation belongs in your Rex terminal tab.",
	}
)

// toolDefinitionsFor returns the MCP tool definitions for tools/list; the
// back_to_agent argument is included only when ntee --mcp runs in Rex.
func toolDefinitionsFor(rexEnabled bool) []toolDefinition {
	if !rexEnabled {
		return toolDefinitions
	}
	out := make([]toolDefinition, len(toolDefinitions), len(toolDefinitions)+len(rexToolDefinitions))
	for index, definition := range toolDefinitions {
		out[index] = definition
		var extra map[string]any
		switch definition.Name {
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
	return append(out, rexToolDefinitions...)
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

var opCommandFileTypesProperty = map[string]any{
	"type":        "string",
	"description": "Which files Ctrl+R offers this command for: '*' for all files, or a comma list of extensions or filenames such as 'go,rb' or 'Dockerfile'.",
}

var opCommandTemplateProperty = map[string]any{
	"type": "string",
	"description": "Single-line sh -c command template (no newlines; join steps with && or ;). " +
		"Placeholders: {$1}, {$2}, … (required args), {$N or default} / {$N or \"quoted\"} / {$N or \"\"} (optional args), " +
		"{#\"-flag $N\"} (conditional fragment), {$fpath} (open file path), {$dpath} (open file directory). Placeholders must sit bare outside quotes.",
}

// opCommandToolDefinitions manage the user's global Ctrl+R op-commands
// (opcmd_tools.go): no edit session, so no session property.
var opCommandToolDefinitions = []toolDefinition{
	{
		Name:        toolOpCommandList,
		Title:       "List saved Ctrl+R op-commands",
		Description: "List all saved global Ctrl+R op-commands from the running ntee editor, showing each command's name, file_types and template.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"working_dir": workingDirProperty,
			},
			"additionalProperties": false,
		},
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:  toolOpCommandCreate,
		Title: "Create a Ctrl+R op-command",
		Description: "Create a new global Ctrl+R op-command (shell command template) in the running ntee editor. " +
			"Fails if a command with the same name and overlapping file_types already exists. " +
			"When the user's setting asks first, the call waits for their OK in the editor (up to 5 minutes).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        map[string]any{"type": "string", "description": "Command key shown in Ctrl+R (no spaces or '@', single line)."},
				"file_types":  opCommandFileTypesProperty,
				"command":     opCommandTemplateProperty,
				"working_dir": workingDirProperty,
			},
			"required":             []string{"name", "command"},
			"additionalProperties": false,
		},
	},
	{
		Name:  toolOpCommandUpdate,
		Title: "Update a Ctrl+R op-command",
		Description: "Update an existing global Ctrl+R op-command in the running ntee editor: change its command template, rename it, or change its file_types. " +
			"Identifies the command by target_name (and target_file_types when multiple commands share that name). " +
			"When the user's setting asks first, the call waits for their OK in the editor (up to 5 minutes).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"target_name":       map[string]any{"type": "string", "description": "Existing command name to update."},
				"target_file_types": map[string]any{"type": "string", "description": "Existing file_types spec (optional when target_name is unique; required when multiple variants share that name)."},
				"name":              map[string]any{"type": "string", "description": "New command name (omit to keep current)."},
				"file_types":        opCommandFileTypesProperty,
				"command":           opCommandTemplateProperty,
				"working_dir":       workingDirProperty,
			},
			"required":             []string{"target_name"},
			"additionalProperties": false,
		},
	},
	{
		Name:  toolOpCommandDelete,
		Title: "Delete a Ctrl+R op-command",
		Description: "Delete an existing global Ctrl+R op-command from the running ntee editor. " +
			"Identifies the command by name (and file_types when multiple commands share that name). " +
			"When the user's setting asks first, the call waits for their OK in the editor (up to 5 minutes).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        map[string]any{"type": "string", "description": "Existing command name to delete."},
				"file_types":  map[string]any{"type": "string", "description": "Existing file_types spec (optional when name is unique; required when multiple variants share that name)."},
				"working_dir": workingDirProperty,
			},
			"required":             []string{"name"},
			"additionalProperties": false,
		},
		Annotations: map[string]any{"destructiveHint": true},
	},
}

// toolDefinitions is every tool tools/list offers: the edit tools, the show
// tools, then the Ctrl+R op-command tools.
var toolDefinitions = append(
	append(editToolDefinitions[:len(editToolDefinitions):len(editToolDefinitions)], showToolDefinitions...),
	opCommandToolDefinitions...,
)

var editToolDefinitions = []toolDefinition{
	{
		Name:  toolReplace,
		Title: "Stage a text replacement",
		Description: "Stage an exact-text replacement in a file, in the running ntee editor (the file on disk is not touched until edit_end applies the session). " +
			"old_text must match exactly once, whitespace included; pass line to pick one of several matches, or replace_all for every match. The reply names the changed lines. " +
			"A file outside the project is written at once instead (after the user's OK when their setting asks) and logged.",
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
			"Nothing is written until edit_end applies the session. " +
			"A file outside the project is written at once instead (after the user's OK when their setting asks) and logged.",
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
			"Your current session reads its own staged copy. Use it instead of your own Read whenever ntee is open — for files outside the project too (read from disk).",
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
		Name:  toolDelete,
		Title: "Delete a file outside the project",
		Description: "Delete a file outside the folder the editor has open (such as one under ~/.claude). It is never staged: the editor deletes it at once — after the user's OK when their setting asks — and logs its content. " +
			"Project files are refused: delete those the usual way.",
		InputSchema: objectSchema(map[string]any{
			"path":        pathProperty,
			"working_dir": workingDirProperty,
		}, "path"),
		Annotations: map[string]any{"destructiveHint": true},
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
			"A finished outcome may ask you to commit the applied files, or to commit & PR (check whether the current branch has an open PR or is the default branch, then confirm pushing to the existing PR or creating a new branch with the user). Afterwards call edit_report.",
		InputSchema: objectSchema(map[string]any{
			"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": maxWaitSeconds, "description": "How long to wait this call (default 300)."},
		}),
		Annotations: map[string]any{"readOnlyHint": true},
	},
	{
		Name:  toolReport,
		Title: "Report the git work the user asked for",
		Description: "After edit_wait's outcome asked you to commit or commit & PR, tell the editor what happened (default: the session that ended last): " +
			"done, blocked (e.g. your harness asked the user to confirm, or refused) or declined. The user sees it in the editor's history.",
		InputSchema: objectSchema(map[string]any{
			"result":       map[string]any{"type": "string", "enum": []string{"done", "blocked", "declined"}, "description": "What happened to the git work."},
			"note":         map[string]any{"type": "string", "description": "A line on what you did or what stopped you, e.g. 'committed on main' or 'git push needs your confirmation in the terminal'."},
			"commit":       map[string]any{"type": "string", "description": "The commit you made (sha), when done."},
			"pull_request": map[string]any{"type": "string", "description": "The pull request URL, when you opened or updated one."},
		}, "result"),
	},
}
