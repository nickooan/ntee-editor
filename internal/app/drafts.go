package app

import (
	"strings"
	"time"

	"github.com/nickooan/ntee-editor/internal/input"
	"github.com/nickooan/ntee-editor/internal/store"
)

// Drafts persist a file's unsaved edits (content + recent undo steps) so
// switching tabs/files — or quitting — never silently loses work. A draft is
// deleted by Ctrl+S (saved) or Esc (deliberate discard).

// draftMaxSteps caps how many undo steps a draft carries.
const draftMaxSteps = 15

// stashDraftIfDirty persists the current buffer as a draft when it has unsaved
// edits. Called before switching away (openFileAt) and on quit.
func (m Model) stashDraftIfDirty() Model {
	if m.openFile == nil || !m.edit.dirty {
		return m
	}
	m = m.flushBurst() // the timeline head must equal the live buffer

	// Name the last draftMaxSteps undo steps up to the cursor, skipping
	// index 0: that baseline is the on-disk content, re-seeded by
	// beginEditSession on restore. The snapshots themselves (full file
	// content each) are read where the store saves the draft — off the UI
	// goroutine when it queues its writes.
	var stepSeqs []int64
	if m.undoCursor >= 1 && m.undoCursor < len(m.undoSeqs) {
		lo := max(1, m.undoCursor+1-draftMaxSteps)
		stepSeqs = m.undoSeqs[lo : m.undoCursor+1]
	}
	_ = store.StashDraft(m.db, store.DraftStash{
		Draft: store.Draft{
			Path:    m.openRel,
			Content: m.edit.contentJoined(),
			Cx:      m.edit.cx,
			Cy:      m.edit.cy,
			ScrollY: m.fileScrollY,
			At:      time.Now().UnixMilli(),
		},
		StepSeqs: stepSeqs,
	})
	m.draftSet[m.openRel] = true
	return m
}

// restoreDraft rebuilds the unsaved state from a stashed draft. It runs right
// after beginEditSession, so the timeline is [disk baseline]; the draft's steps
// stack on top — undo walks back down to the on-disk content.
func (m Model) restoreDraft(d store.Draft) Model {
	m = m.restoreDraftState(d)
	return m.refreshFileHighlights()
}

func (m Model) restoreDraftState(d store.Draft) Model {
	head := ""
	if cur, ok := m.db.SnapshotGet(m.undoSeqs[len(m.undoSeqs)-1]); ok {
		head = cur.Content
	}
	var headStep *store.DraftStep
	for index, step := range d.Steps {
		if step.Content == head {
			continue // draft step equals the baseline — a no-op undo stop
		}
		seq := nextSeqAfter(m.nextSeq)
		m.nextSeq = seq
		_ = m.db.SnapshotPut(m.openRel, seq, step.Kind, step.Content)
		m.undoSeqs = append(m.undoSeqs, seq)
		head, headStep = step.Content, &d.Steps[index]
	}
	// Only the head's meta is read before an undo or redo re-seeds it
	// (checkpoint dedupes against the cursor's step), so hash that one alone.
	headHash := ""
	if headStep != nil {
		headHash = store.ContentHash(headStep.Content)
		if m.snapMeta != nil {
			m.snapMeta[m.undoSeqs[len(m.undoSeqs)-1]] = snapMetaEntry{hash: headHash, kind: headStep.Kind}
		}
	}
	m.undoCursor = len(m.undoSeqs) - 1

	prevRev := m.edit.rev
	draftHash := ""
	if headStep != nil && headStep.Content == d.Content {
		draftHash = headHash
	}
	m.edit = newEditorAtRevision(d.Content, prevRev+1, draftHash)
	m.edit.cx, m.edit.cy = d.Cx, d.Cy
	m.edit.clampCursor()
	m.edit.dirty = d.Content != strings.ReplaceAll(m.openFile.Content, "\r\n", "\n")
	m.fileScrollY = input.Clamp(d.ScrollY, 0, max(0, len(m.edit.lines)-1))
	m.snapDirty = false

	if !m.edit.dirty {
		// Disk caught up with the draft (saved elsewhere) — self-heal.
		_ = m.db.DeleteDraft(m.openRel)
		delete(m.draftSet, m.openRel)
	} else {
		m.draftSet[m.openRel] = true
		m.notice = "restored unsaved draft"
	}
	if client, ok := m.lsp.ClientFor(m.openFile.Path); ok {
		client.DidChange(m.openFile.Path, d.Content, m.edit.rev)
	}
	return m
}
