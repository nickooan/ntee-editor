package app

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nickooan/ntee-editor/internal/extmsg"
	"github.com/nickooan/ntee-editor/internal/staging"
	"github.com/nickooan/ntee-editor/internal/store"
)

// handleAgentEditMessage takes an edit session's end or wait from the
// socket (its edits never reach the UI).
func (m Model) handleAgentEditMessage(msg externalMessageMsg) (tea.Model, tea.Cmd) {
	id := msg.record.Session
	registry := m.agentEdits.registry
	if registry == nil {
		sendExternalReply(msg.reply, extmsg.ErrorReply("this editor takes no agent edits"))
		return m, nil
	}
	if msg.record.Command == extmsg.CommandWait {
		if record, ok := registry.Finished(id); ok {
			sendExternalReply(msg.reply, agentEditOutcomeReply(record))
			return m, nil
		}
		record, ok := registry.Snapshot(id)
		if !ok {
			sendExternalReply(msg.reply, extmsg.ErrorReply("no edit session "+id+" — nothing was staged"))
			return m, nil
		}
		source := threadSource{kind: extmsg.SessionEdit, session: id}
		if store.QueuedReviewThreads(m.threadsOf(source)) > 0 {
			// The user commented while this agent was not waiting.
			return m.deliverEditComments(source, msg.reply)
		}
		if next, back := m.takeUserBack(id); back {
			// The user went to this agent's tab while it was not waiting.
			sendExternalReply(msg.reply, userBackReply(source))
			return next, nil
		}
		if _, open := record.OpenChangeRequest(); open && record.Phase() == store.PhaseEditing {
			// A round logged by an older editor (a plain change request) that
			// no edit or end has answered yet: the session is open for edits.
			sendExternalReply(msg.reply, agentEditCommentsReopenedReply(id))
			return m, nil
		}
		waiters := cloneWaiters(m.agentEdits.waiters)
		waiters[id] = append(slices.Clip(waiters[id]), msg.reply)
		m.agentEdits.waiters = waiters
		// A blocked waiter is an agent alive and waiting on the user: the
		// label says so with the still agentWaitingIcon.
		return m, nil
	}

	m = m.refreshAgentEditsPending()
	record, ok := registry.Snapshot(id)
	if !ok {
		sendExternalReply(msg.reply, extmsg.ErrorReply("no edit session "+id+" — nothing was staged"))
		return m, nil
	}
	bases, failed := m.pendingBaseSessions(record), failedChecks(record)
	if msg.agentEdits.policy == store.AgentEditPolicyApply && len(bases) == 0 && len(failed) == 0 {
		return m.startAgentEditApply(id, store.AgentEditPolicyApply, false, store.GitFollowUpNone, msg.agentEdits.keep, msg.reply)
	}
	reviewing := "edit session " + id + " ended — " + extmsg.PhraseUserReviewing + " " + countText(len(record.Files), "staged file")
	switch {
	case len(bases) > 0:
		reviewing += " (it builds on edit session " + strings.Join(bases, ", ") + ", still pending, so the user decides)"
	case len(failed) > 0 && msg.agentEdits.policy == store.AgentEditPolicyApply:
		reviewing += " (a check failed, so the user decides)"
	}
	reply := reviewing + "; to hear the outcome run: ntee --msg --msg-edit-session " + id + " wait"
	if target, ok := m.rexTargetForSession(extmsg.SessionEdit, id); ok {
		reply += m.rexFocusEditorSuffix(&target)
	}
	sendExternalReply(msg.reply, reply)
	switch {
	case msg.agentEdits.policy == store.AgentEditPolicyApply && len(bases) > 0:
		m.notice = "✎ edit session " + id + " builds on " + strings.Join(bases, ", ") + "'s pending edits — review it"
	case msg.agentEdits.policy == store.AgentEditPolicyApply:
		m.notice = "✎ edit session " + id + ": " + staging.AgentNames(failed) + "'s check failed — review it"
	}
	if m.mode == modeReview && m.review.agentEdits == id && !m.review.agentEditsTrace {
		// The user watched it live: it unlocks where they are.
		m, refresh := m.refreshAgentEditReview(id)
		m.notice = agentEditsFinishedNotice(record)
		return m, refresh
	}
	if m.choice.open() || m.reviewSessionRunning() {
		m.notice = "✎ agent edits ready: session " + id + " · " + countText(len(record.Files), "file") + " — review them under Ctrl+T › agent edits"
		return m, nil
	}
	if msg.sessionAutoStart || msg.agentEdits.policy == store.AgentEditPolicyApply {
		m, prepare := m.enterAgentEditReview(record, false)
		if msg.agentEdits.policy != store.AgentEditPolicyApply {
			m.notice = "✎ EDITS opened without asking"
		}
		return m, prepare
	}
	if m.canAutoJumpToAgentReview() {
		m, prepare := m.enterAgentEditReview(record, false)
		m.notice = agentEditsFinishedNotice(record)
		return m, prepare
	}
	m.agentEdits.choiceSession = id
	m.choice = agentEditsReadyChoice(record)
	return m, nil
}

// dropExpiredWait forgets a wait whose sender gave up, so a review left open
// for hours does not collect a dead channel per re-wait — nor count one as
// an agent still listening.
func (m Model) dropExpiredWait(reply chan<- string) Model {
	for id, channels := range m.agentEdits.waiters {
		if index := slices.Index(channels, reply); index >= 0 {
			waiters := cloneWaiters(m.agentEdits.waiters)
			waiters[id] = slices.Delete(slices.Clone(channels), index, index+1)
			if len(waiters[id]) == 0 {
				delete(waiters, id)
				expired := maps.Clone(m.agentEdits.waitExpiredAt)
				if expired == nil {
					expired = map[string]time.Time{}
				}
				expired[id] = time.Now()
				m.agentEdits.waitExpiredAt = expired
			}
			m.agentEdits.waiters = waiters
			return m
		}
	}
	if index := slices.Index(m.session.waiters, reply); index >= 0 {
		m.session.waiters = slices.Delete(slices.Clone(m.session.waiters), index, index+1)
	}
	return m
}

// cloneWaiters copies a waiter map for copy-on-write.
func cloneWaiters(waiters map[string][]chan<- string) map[string][]chan<- string {
	copied := make(map[string][]chan<- string, len(waiters)+1)
	for id, channels := range waiters {
		copied[id] = channels
	}
	return copied
}

// agentEditOutcomeReply is what the agent hears about a finished session:
// all applied is ok (exit 0), some not applied an error (exit 1) naming
// them, discarded ended (exit 3).
func agentEditOutcomeReply(record store.AgentEditSession) string {
	switch record.Status {
	case store.AgentEditApplied:
		return "finished — edit session " + record.Session + " " + record.Outcome + agentEditGitFollowUpText(record)
	case store.AgentEditDiscarded:
		return extmsg.EndedReply("edit session " + record.Session + " was " + record.Outcome + " — nothing was written")
	}
	return extmsg.ErrorReply("edit session " + record.Session + " " + record.Outcome + agentEditGitFollowUpText(record))
}

// maxFollowUpFiles caps the files a git follow-up names.
const maxFollowUpFiles = 20

// agentEditGitFollowUpText is the git work the user asked of the agent with
// applying, for its outcome reply; "" when they asked for none (the agent
// then leaves git alone).
func agentEditGitFollowUpText(record store.AgentEditSession) string {
	if record.GitFollowUp != store.GitFollowUpCommit && record.GitFollowUp != store.GitFollowUpPullRequest {
		return ""
	}
	var applied []string
	for _, file := range record.Files {
		if file.Result == store.AgentEditFileApplied {
			applied = append(applied, file.Rel)
		}
	}
	if len(applied) == 0 {
		return ""
	}
	files := strings.Join(applied[:min(len(applied), maxFollowUpFiles)], ", ")
	if len(applied) > maxFollowUpFiles {
		files += " … and " + strconv.Itoa(len(applied)-maxFollowUpFiles) + " more"
	}
	branches := gitBranchesText(record.GitBranches)
	afterwards := " · if your harness asks the user to confirm a git step, say so in your reply and wait for them; once done, blocked or declined, " +
		agentEditReportHint(record.Session)
	if record.GitFollowUp == store.GitFollowUpCommit {
		return " · the user asks you to commit the applied files on the current branch" + branches + ": commit only " + files +
			", with a message you write from the change — no new branch, no push" + afterwards
	}
	return " · the user asks to commit & PR: the current branch is" + cmp.Or(branches, " unknown") +
		" — check whether the current branch is the default branch or has an open PR: if it has an open PR (and is not the default branch), check with the user that they are happy to commit only " +
		files + " and push to that existing PR; otherwise (no open PR or on the default branch), ask the user to create a new branch (suggest a name from the change), commit only " +
		files + ", push it and open a pull request" + afterwards
}

// gitBranchesText is " (repo: branch, …)" for the outcome text, sorted by
// repo; "" when no branch is known.
func gitBranchesText(branches map[string]string) string {
	if len(branches) == 0 {
		return ""
	}
	var pairs []string
	for _, repo := range slices.Sorted(maps.Keys(branches)) {
		pairs = append(pairs, repo+": "+branches[repo])
	}
	return " (" + strings.Join(pairs, ", ") + ")"
}

// agentEditReportHint tells the agent how to report its git work; the MCP
// tools rewrite it into edit_report terms.
func agentEditReportHint(session string) string {
	return "report it — run: ntee --msg --msg-edit-session " + session + " --msg-note '<what happened>' report done|blocked|declined [commit=<sha>] [pr=<url>]"
}

// gitFollowUpLabel names a follow-up for the user: "commit", "PR", "".
func gitFollowUpLabel(followUp store.AgentEditGitFollowUp) string {
	switch followUp {
	case store.GitFollowUpCommit:
		return "commit"
	case store.GitFollowUpPullRequest:
		return "PR"
	}
	return ""
}

// answerAgentEditWaiters answers every agent waiting on the session with
// reply, a "waiting — …" that says what changed; they wait again.
func (m Model) answerAgentEditWaiters(id, reply string) Model {
	next, _ := m.answerAgentEditWaitersDelivered(id, reply)
	return next
}

// answerAgentEditWaitersDelivered answers parked waiters and reports whether
// at least one live waiter accepted the reply (expired waiters have already
// claimed their 1-slot buffer).
func (m Model) answerAgentEditWaitersDelivered(id, reply string) (Model, bool) {
	if len(m.agentEdits.waiters[id]) == 0 {
		return m, false
	}
	delivered := false
	for _, waiter := range m.agentEdits.waiters[id] {
		select {
		case waiter <- reply:
			delivered = true
		default:
		}
	}
	waiters := cloneWaiters(m.agentEdits.waiters)
	delete(waiters, id)
	m.agentEdits.waiters = waiters
	return m, delivered
}

// handleAgentEditsLayerChanged tells the waiting agents of a session that
// the copy one of its files builds on changed underneath it.
func (m Model) handleAgentEditsLayerChanged(msg agentEditsLayerChangedMsg) (tea.Model, tea.Cmd) {
	m = m.refreshAgentEditsPending()
	text := "waiting — edit session " + msg.below + " changed " + msg.rel + " after edit session " + msg.session + " built on it: "
	if msg.rebased {
		text += "your edits to it were replayed onto the new copy — read it again to see both; wait again to hear the outcome"
	} else {
		text += "your copy can no longer be applied as it is (" + msg.reason + ") — read it again and stage your change on the current content (in a new session, or join " + msg.below + ")"
		if m.mode != modeReview {
			m.notice = "✎ edit session " + msg.session + "'s " + msg.rel + " no longer fits edit session " + msg.below + "'s newer copy"
		}
	}
	m = m.answerAgentEditWaiters(msg.session, text)
	return m, nil
}

// handleAgentEditsFinalising asks the session's waiting agents to check it.
func (m Model) handleAgentEditsFinalising(msg agentEditsFinalisingMsg) (tea.Model, tea.Cmd) {
	m = m.refreshAgentEditsPending()
	m = m.answerAgentEditWaiters(msg.session, "waiting — edit session "+msg.session+" "+extmsg.PhraseFinalising+": every agent ended; build and test it in its sandbox (sandbox), report with check, then wait again for the user's decision")
	if m.mode != modeReview {
		m.notice = "⚙ edit session " + msg.session + " finalising — its agents check it in a sandbox"
	}
	return m.refreshAgentEditReview(msg.session)
}

// handleAgentEditsReopened tells the session's waiting agents it is back to
// editing: their checks are due again later.
func (m Model) handleAgentEditsReopened(msg agentEditsReopenedMsg) (tea.Model, tea.Cmd) {
	m = m.refreshAgentEditsPending()
	m = m.answerAgentEditWaiters(msg.session, "waiting — edit session "+msg.session+" is "+extmsg.PhraseBackToEditing+" ("+staging.AgentLabel(msg.agent)+" is fixing it): its sandbox is gone; check again once every agent has sent end — wait again to hear when")
	if m.mode != modeReview {
		m.notice = "✎ edit session " + msg.session + " is back to editing — " + staging.AgentLabel(msg.agent) + " is fixing it"
	}
	return m, nil
}

// agentEditCommentsReopenedReply answers a wait on a session an older
// editor reopened for the user's questions: it is open for edits, so the
// agent should end it again, not wait.
func agentEditCommentsReopenedReply(id string) string {
	return "waiting — edit session " + id + " is " + extmsg.PhraseBackToEditing + " for the user's comments: answer each: run: " +
		extmsg.CommentReplyHint(extmsg.SessionEdit, id) + "; stage any follow-ups in it, then end it again: run: ntee --msg --msg-edit-session " + id + " end"
}

func agentEditDeferredReply(id string) string {
	return "waiting — the user set edit session " + id + " " + extmsg.PhraseSetAside + ": still staged, nothing written; wait again to hear their decision"
}
