package app

import (
	"fmt"
	"time"

	"nook/internal/llm"
	"nook/internal/session"
	"nook/internal/tools"
)

// maxRollbackArchives bounds how many nested compactions one rollback unwinds.
const maxRollbackArchives = 16

// Rollback drops the last n turns from the session after archiving the pre-rollback
// transcript, then rewrites the session file to the kept prefix.
func (r *Runner) Rollback(n int) (dropped int, archive string, err error) {
	if n <= 0 {
		return 0, "", fmt.Errorf("rollback needs a positive turn count, got %d", n)
	}
	if err := r.prepareInput(); err != nil {
		return 0, "", err
	}
	if r.App == nil || r.App.Store == nil {
		return 0, "", fmt.Errorf("no active session store")
	}
	kept, dropped := session.Rollback(r.App.History, n)
	if dropped == 0 {
		return 0, "", fmt.Errorf("nothing to roll back: no turns in this session")
	}
	kept, restored := r.restoreCompactedTurns(r.App.History, n, kept)
	archive, err = r.App.Store.ArchiveCopy(fmt.Sprintf("%s-pre-rollback-%d", r.App.Store.ID, time.Now().UnixNano()))
	if err != nil {
		return 0, "", err
	}
	if err := r.App.Store.Rewrite(kept); err != nil {
		return 0, archive, err
	}
	r.App.History = kept
	if r.App.Cfg != nil {
		r.App.Cfg.ResetPromptTokenState()
	}
	if r.Turns > n {
		r.Turns -= n
	} else {
		r.Turns = 0
	}
	r.LastErr = nil
	args := fmt.Sprintf("turns=%d dropped=%d", n, dropped)
	if restored != "" {
		args += " restored=" + restored
	}
	_ = r.App.Store.Audit(tools.AuditEntry{TS: time.Now(), Kind: "rollback", Args: args, ExitCode: -1})
	return dropped, archive, nil
}

// restoreCompactedTurns handles a rollback that removes a compaction message.
// The summary describes the dropped turn, so keeping it would keep that turn;
// dropping it loses every earlier turn it summarized. Instead, the earlier
// turns come back from the pre-compaction archive, with the dropped turns
// removed there too. If an archive cannot be read, the plain rollback stands.
func (r *Runner) restoreCompactedTurns(history []llm.Message, n int, kept []llm.Message) ([]llm.Message, string) {
	restored := ""
	for range maxRollbackArchives {
		at := -1
		for i := len(history) - 1; i >= len(kept); i-- {
			if c := history[i].Compaction; c != nil && c.Archive != "" {
				at = i
				break
			}
		}
		if at < 0 {
			break
		}
		later := 0
		for _, m := range history[at+1:] {
			if session.IsTurnStart(m) {
				later++
			}
		}
		archived, err := r.App.Store.LoadCompactArchive(history[at].Compaction.Archive)
		if err != nil {
			r.Print("[rollback] could not restore turns from %s: %v", history[at].Compaction.Archive, err)
			break
		}
		// The compacted turn is the archive's last turn, so it counts again there.
		n -= later
		next, dropped := session.Rollback(archived, n)
		if dropped == 0 {
			break
		}
		history, kept, restored = archived, next, history[at].Compaction.Archive
	}
	return kept, restored
}
