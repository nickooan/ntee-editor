# internal/mcpserver

**Introduction**

`ntee --mcp` serves the agent edit sessions ([staging.md](staging.md)) as MCP tools, so a coding agent stages its file edits in the user's running editor through typed tool calls: no shell heredocs, no `<<< :new` separator, no session ids or exit codes to manage. It also gives the agent **show tools**, so when the user asks to see, explain or walk through code, the agent shows it in the editor with short notes instead of pasting it into the chat. The server's `instructions` and tool descriptions teach the agent to use these tools instead of its own file-writing tools whenever an ntee editor is open on the project, and to run builds and tests only once the edits are applied.

Set it up once per agent, for example in Claude Code:

```
claude mcp add ntee -- ntee --mcp
```

The agent then sees `read_file`, `edit_replace`, `edit_write`, `edit_delete` (files outside the project only), `edit_status`, `edit_discard`, `edit_end` and `edit_wait` (plus the sandbox, check and report tools, and under Rex `recall_user`), the show tools `show_code`, `walkthrough_step`, `walkthrough_end` and `walkthrough_wait`, and `comment_reply`, which answers a comment the user left in a review. `read_file` reads a file's latest content through the editor — edits staged by any agent and not yet on disk included — so a second agent working on the project sees the first one's staged changes, and its edits to those files build on them.

The agent's own Read, Edit and Write tools only see the disk. To keep Claude Code from using them on a file with staged edits, add the optional hook `ntee --hook` to the project's `.claude/settings.json`:

```json
{
  "hooks": {
    "PreToolUse": [
      { "matcher": "Read|Edit|MultiEdit|Write", "hooks": [{ "type": "command", "command": "ntee --hook" }] }
    ]
  }
}
```

Before each matched call the hook asks the running editor whether the file has staged edits (`staged`). If it has, the call is denied with a reason pointing at `mcp__ntee__read_file` / `edit_replace` / `edit_write`; otherwise — and whenever there is no editor to ask — it is allowed silently. The hook reads a payload of up to 64 MiB (`maxHookPayloadBytes`), since a Write carries the file's whole content. The user may also deny the built-in `Edit` and `Write` tools outright in the project's permissions. Both are the user's choice; ntee configures nothing.

**Architecture**

The transport is stdio, not a socket or HTTP endpoint of the editor's own. MCP clients cannot reach a unix socket, and an HTTP listener would need a port per editor (which the client config would have to follow), a token, and Origin checks. The client instead starts one `ntee --mcp` process per agent session in the project folder. Each tool call becomes one request on the editor's existing socket, found with `findEditorSocket` like `ntee --msg` (`--msg-root` picks one). So the server follows the right project, outlives editor restarts, and says plainly when no editor is open: nothing was staged, and the agent should edit the usual way. The editor itself is unchanged; it cannot tell an MCP edit from a `--msg` one, since both send `extmsg.EditRequest` bytes.

The protocol is newline-delimited JSON-RPC 2.0, hand-rolled for its five methods (`initialize`, `ping`, `tools/list`, `tools/call`, and the `notifications/cancelled` notification) rather than pulling in an SDK. Stdout carries only protocol messages.

Concurrency rule: the reading loop dispatches in order, and each `tools/call` runs on its own goroutine with its own context, registered under its request id before the loop reads on. Responses are written whole under one mutex. So a long `edit_wait` never holds up an `edit_status`, and a cancellation always finds its call. A cancelled call closes its socket connection and sends no response, as MCP asks. When stdin ends, calls still running get to answer before `Serve` returns, because a client closes stdin first and signals only if the process lingers.

After `edit_end` the session finalises once every agent ended: `edit_sandbox` and `edit_check` (result `pass`/`fail`/`skip` and a note) then go to the session that ended, and an edit without `session` goes there too — a fix, which takes it back to editing. Once a reply says the user is reviewing it (or it finished), the next edit starts a new session; an edit the editor refuses because the session is the user's is retried in a new one. `edit_wait` passes on the finalising and back-to-editing notices, in tool terms. `edit_sandbox` (with `fresh`, `drop`, `include`) asks for the current session's sandbox and never starts a session: the reply names a scratch copy of every repo the session touches, with its staged files in place, where the agent builds, tests and searches before the user reviews — the instructions' step 5. `read_file`'s header also lists the open sessions changing the file's repo (from the read's detail), so an agent can join one before it starts its own.

Each process remembers every file's version as its agent last saw it — from `read_file` and from each edit's reply (`versionIn`) — and sends it with the agent's next `edit_replace`/`edit_write` (`--expect=`), so an edit made on a stale read is caught without the agent tracking anything. `read_file`'s header also warns when the agent's own staged copy can no longer be applied (its base changed and could not be replayed).

Each server process is one agent: its id (`mcp-<start time>-<pid>`) goes on every edit, `edit_end` and `edit_status` as `--agent=`. Agents may share a session: `read_file` names the session whose staged edits it shows, and an edit that passes that session while this process has none joins it — later calls without `session` go there too. The user reviews a shared session once every agent in it sent `edit_end`; an earlier `edit_end` answers that it is waiting for the others, and `edit_wait` hears the outcome.

Sessions are automatic: one generated id per server process (`mcp-<start time>-<pid>-<n>`), started by the first edit and let go once the editor answers `edit_end` or `edit_discard`, so the next edit starts a new one. `edit_wait` without a session waits on the session that ended last. `read_file` reads as the current session (its own staged copy) and never starts one. Every reply but `read_file`'s names its session. An explicit `session` argument runs a separate change set side by side.

**Functions**

### server.go

- `Serve` — the server loop: reads one message per line (at most `maxLineBytes`, 16 MiB; a longer line is drained and answered with a parse error), answers until stdin ends or the context is done. `initialize` echoes a known protocol version (else `2025-06-18`) and carries the instructions (`instructionsFor`), and `tools/list` serves `toolDefinitionsFor`. Both key their Rex parts on `Config.RexEnv.Detected` — whether this `ntee --mcp` runs in a Rex tab — which is fixed for the process, so the tool list a client caches never goes stale. Bad JSON gets -32700, a request without `jsonrpc: "2.0"` or a method -32600, an unknown method -32601, a call without a known tool name -32602.
- `startCall` — runs one tool call on its goroutine, tracked in `inflight` for cancellation; its result is written only if it was not cancelled.

*Plus: `readLine`, `dispatch`, `initializeResult`, `cancel`, `reply`.*

### tools.go

Every part of a reply the tools act on — the phrases `overReply` and the `edit_wait` cases match, the version a read or an edit names, where a read came from, its stale note and the other sessions changing its repo — is read with extmsg's edit-reply helpers (edit_replies.go), never by matching wording of its own. The timeouts default to extmsg's shared ones.


- `editTools.call` — one tool call: checks the arguments (`commandFor`), resolves a relative path against the working directory, finds the editor, picks the session, builds the request (`extmsg.EditRequest`, or `EditWaitRequest` with the call's budget, default 300 s, at most 1 h), and sends it with `extmsg.SendEdit`. An `error …` reply, a refused argument or a missing editor is an `isError` result with a sentence saying how to fix it. `edit_end` waits up to 45 s, since the editor may be writing every staged file. A wait the editor answers `ok waiting`, or one that runs out first, says to call `edit_wait` again. When the user set the session aside for later (Esc → Keep for later, or Later on the ready prompt), the reply says so: the edits are still staged and unwritten, and the agent may carry on and wait again when it needs the outcome. A finished outcome may carry the git work the user asked for with applying: commit the listed files on the current branch, or open a pull request on a new branch whose name the agent agrees with the user first. The instructions tell the agent to do just that, and to leave git alone when nothing is asked. Questions and changes from the user come as review comments on the staged lines (show_tools.go, `commentsText`): a session they sent back is open for edits again. An editor that hangs up without answering (`extmsg.ErrNoReply`, e.g. restarted mid-wait) is an `isError` result telling the agent to check `edit_status` and call again: a pending session survives the restart.
- `readText` — `read_file`'s output: a header saying where the content came from ("on disk, no staged edits", "latest staged content from edit session A, NOT on disk yet", or the caller's own staged copy), then the lines numbered like `cat -n` from `offset` for `limit` lines (default 2000; a line over 2000 characters is cut, saying so), and a footer naming the next offset when lines are left.
- `forTools` — rewrites the editor's `ntee --msg` hints into tool terms (`call edit_wait`, `read_file shows`, `read it again (read_file)`, `pass line`, `with replace_all`), so the agent is never told to run a command it does not use.
- `sessionFor` / `sessionClosed` / `sessionOver` (with `overReply`) — the automatic session id, as described under Architecture. `sessionReopened` undoes `sessionOver` when an `edit_wait` brings the user's comments: a follow-up edit without a session goes back to that session (a ready one takes it from its own agent and goes back to editing).

- `rexAgent` / `jumpToEditorWhenAsked` — Rex tab jumping with no agent arguments: under Rex, `write`, `replace` and `edit_end` (and `show_code` / `walkthrough_step` in show_tools.go) carry `extmsg.WithRexAgent` with this process's inherited `REX_BLOCK`/`REX_SERVER`. Every tool result passes through `jumpToEditorWhenAsked`: when the editor's reply carries the focus-editor marker, it strips it, runs `RexEnv.Focus` on the editor's block, and says whether the jump worked (a failure, such as Rex.app's Remote Control being off, tells the agent to ask the user to switch).

- **Files outside the project.** The tools send them like any file; the editor decides (see app's outside_edit_receiver.go). `edit_delete` sends `delete`. `edit_write`, `edit_replace` and `edit_delete` (`changesFiles`) carry the agent's Rex tab and wait up to `OutsideEditTimeout` (default `extmsg.OutsideEditTimeout`, 5 min 15 s), since an outside file may wait for the user's OK; this process cannot tell an outside path from a project one, and a project edit still answers at once — the long limit only matters for an editor that hangs mid-request. Such an edit starts or joins the automatic session like any other, so the actions are logged under the session the agent's project edits use too. An `edit_end` on a session that staged nothing (only outside files) answers that nothing needs ending instead of the editor's "no edit session" error.

*Plus: `newEditTools`, `textResult`, `noEditorText`, `stillWaitingText`, `needsPath`, `changesFiles`, `knownTool` (it checks `toolDefinitionsFor`, so `recall_user` is known only under Rex).*

### rex_tools.go

Tools that exist only when this process runs in Rex (`rexToolDefinitions`, appended by `toolDefinitionsFor(true)`).

- `recall_user` (`callRecallUser`) — brings the user from the editor back to the agent's tab, with an optional one-line `reason`. It sends `recall` (`extmsg.RecallRequest`) with this process's tab and waits up to `RecallTimeout`: the editor shows its jump-back countdown with the reason and answers once the user jumped or stayed (or that another prompt is open). With no editor, an editor that does not answer, or one that refuses (outside Rex, another Rex server), this process focuses its own tab directly (`focusOwnTab`, `RexEnv.Focus`). The instructions teach the agent to call it when it needs the user in its terminal — above all after the user rejected an outside edit the task cannot go on without — and then to explain there. A recall ends nothing: the reply names the editor's tab (the editor adds it, `extmsg.WithRexEditorTab`) and what stays open for this agent (`stillOpenText`: the edit session it is editing, the one it ended and waits on, its walkthrough), telling it to call `edit_wait` / `walkthrough_wait` again once it has explained, and never to end, discard or stop waiting because of the recall.
- `focus_editor` (`callFocusEditor`) — takes the user to the editor's tab at once: it sends `focus` (`extmsg.FocusEditorRequest`), whose reply carries the focus-editor marker, so `jumpToEditorWhenAsked` jumps there as it does when a review is ready. When the user clicks the review's Back-to-agent link, `edit_wait` / `walkthrough_wait` answer `the user came back to your tab` (`userBackText`): the user is in the agent's terminal, the session or walkthrough stays open, and the agent talks with them, then waits again (and may `focus_editor` them back). With no editor to ask, `focus_editor` jumps to the tab the editor last named (`editorBlock`, remembered from every jump and recall reply, `rememberEditorBlock`); with none known it tells the agent to ask the user to switch. Every jump reply names the editor's tab.

### show_tools.go

The show tools change nothing; they put code in front of the user. They take no edit session, and never touch the edit tools' state.

- `callShow` — one show call. `show_code` sends an `open <file>#L<line>` with the note (`extmsg.BuildRequest`): the editor opens the file at the line with the note box, or asks first when the user is busy, which the reply says plainly so the agent carries on. A **walkthrough** is a live review session (`--review-session=`): each `walkthrough_step` reviews one file, its note on its line (no line = the file's first change; `base` on the first stop picks the revision every file is compared against), so the editor's auto-drive follows the agent from stop to stop and the user can browse back. Unchanged code shows as plain context with its note. `walkthrough_end` sends `end`; `walkthrough_wait` sends a budgeted `wait` (default 300 s, at most 1 h) and says to call again while the user is still going.
- **Comments.** A `walkthrough_wait` or `edit_wait` answered with the user's comments (`extmsg.IsCommentsReply`) becomes `commentsText`: the comments as the editor wrote them (absolute paths, lines, quoted code, the user's text), then how to answer. Answer each with `comment_reply`, in a few short lines, and point to the terminal for more. Answer first when a change touches the commented lines, which outdates the comment. Then wait again. A comment is no end: the walkthrough is not let go. For an edit session `edit_wait` goes through `sessionReopened`, so a follow-up edit returns to it. The text says where the session stands (`extmsg.PhraseStillUsers`): still the user's to decide, so answer first and stage a change only when the user asks for one or one is needed — that first edit sends it back to editing, then end it again — or open for edits as usual. `comment_reply` (`callCommentReply`) checks the id (`extmsg.IsCommentID`) and the length before it sends `reply <id>` with the answer as the note. `forTools` rewrites the editor's `reply` and `end` hints into `call comment_reply` / `call edit_end`.
- `walkthroughFor` / `walkthroughOver` — the automatic walkthrough id (`<prefix>-walk-<n>`): the first step starts one, `walkthrough_end`, the user closing it (`ended …`, which tells the agent to stop sending stops) or a finished wait let it go, and the next step starts a new one; wait takes the current walkthrough, else the one ended last.
- `checkShowArguments` — refuses what the editor would, before anything is sent: `show_code` needs a line, lines start at 1, a note stays under 16 KiB, `base` is one revision and only a walkthrough step takes it.
- `forShowTools` — rewrites the editor's `ntee --msg` hints (wait, end, `--msg-base`) into tool terms.

*Plus: `isShowTool`, `showNeedsPath`, `showCodeText`, `noShowEditorText` (no editor: show the code in the reply instead), `walkthroughTag`, `walkthroughWaitingText`.*

### instructions.go

- `instructions` / `instructionsFor` — the teaching text sent at `initialize` (its last part, "User comments", teaches the comment flow above; when this process runs in Rex, `rexInstructions` says tab jumps are automatic and teaches `comment_reply`'s `back_to_agent` link): when to use the tools, the read → replace → end → wait flow (read with `read_file`, since Read, Grep and Glob see only the disk), the matching rules, and what each outcome asks of the agent. Its "Showing code" part teaches the show tools: `show_code` for one key place, a walkthrough for several (read first, plan the stops in reading order, one point per stop), and how to write a note for the small box beside the code — a few short, friendly lines, light markdown, no long paragraphs.
- `toolDefinitions` / `toolDefinitionsFor` — `editToolDefinitions` then `showToolDefinitions` (no `session` property: the show tools have none), with their JSON schemas and hints (`readOnlyHint` for read_file, status and wait; `destructiveHint` for discard). When this process runs in Rex, `toolDefinitionsFor` clones `comment_reply`'s schema and adds its optional `back_to_agent`; no other tool takes a Rex argument.

- The instructions' "Files outside the project" part teaches the outside flow: use the same tools (and `edit_delete`) for files outside the opened folder, they are written at once and logged, an asking setting makes the call wait, and after "the user rejected" never retry — go on without it, or stop and tell the user what was needed and why. Under Rex, `rexInstructions` also teaches `recall_user`.

*Plus: `objectSchema`, which adds the optional `session` property to every edit tool (`read_file` has its own schema, with `offset` and `limit`).*
