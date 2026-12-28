package session

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	teamDirName   = "team"
	teamTasksFile = "tasks.json"
)

const (
	TeamTaskPending    = "pending"
	TeamTaskInProgress = "in_progress"
	TeamTaskCompleted  = "completed"
	TeamTaskAccepted   = "accepted"
	TeamTaskDiscarded  = "discarded"
)

// TeamTask represents one item on the session's shared team task board.
type TeamTask struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	Status        string   `json:"status"`
	Owner         string   `json:"owner,omitempty"`
	DependsOn     []string `json:"depends_on,omitempty"`
	WorktreeID    string   `json:"worktree_id,omitempty"`
	WorktreeDir   string   `json:"worktree_dir,omitempty"`
	ResultSummary string   `json:"result_summary,omitempty"`
	UpdatedAt     string   `json:"updated_at"`
}

// Blocked reports whether the task has any prerequisite that is not yet
// completed or accepted.
func TeamTaskBlocked(task TeamTask, byID map[string]TeamTask) bool {
	for _, depID := range task.DependsOn {
		dep, ok := byID[depID]
		if !ok {
			return true
		}
		if dep.Status != TeamTaskCompleted && dep.Status != TeamTaskAccepted {
			return true
		}
	}
	return false
}

func (s *Store) withTeamTasks(mutate bool, fn func(tasks *[]TeamTask) error) error {
	return s.withOpenManagementLock(func() error {
		family, _, err := s.openFamilyRootLocked(mutate)
		if err != nil {
			if !mutate && os.IsNotExist(err) {
				var empty []TeamTask
				return fn(&empty)
			}
			return err
		}
		defer family.Close()
		dir, err := openSessionChildDirRoot(family, teamDirName, mutate)
		if err != nil {
			if !mutate && os.IsNotExist(err) {
				var empty []TeamTask
				return fn(&empty)
			}
			return err
		}
		defer dir.Close()

		var tasks []TeamTask
		f, err := dir.OpenFile(teamTasksFile, os.O_RDONLY, 0)
		if err == nil {
			data, readErr := io.ReadAll(f)
			_ = f.Close()
			if readErr != nil {
				return readErr
			}
			if len(strings.TrimSpace(string(data))) > 0 {
				if err := json.Unmarshal(data, &tasks); err != nil {
					return fmt.Errorf("parse %s: %w", teamTasksFile, err)
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}

		if err := fn(&tasks); err != nil {
			return err
		}
		if !mutate {
			return nil
		}
		data, err := json.MarshalIndent(tasks, "", "  ")
		if err != nil {
			return err
		}
		tmpName := teamTasksFile + ".tmp-" + rand.Text()
		tf, err := dir.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := tf.Write(append(data, '\n')); err != nil {
			_ = tf.Close()
			_ = dir.Remove(tmpName)
			return err
		}
		if err := errors.Join(tf.Sync(), tf.Close()); err != nil {
			_ = dir.Remove(tmpName)
			return err
		}
		if err := dir.Rename(tmpName, teamTasksFile); err != nil {
			_ = dir.Remove(tmpName)
			return err
		}
		return syncRootDirectory(dir)
	})
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func (s *Store) CreateTeamTask(title string, dependsOn []string) (TeamTask, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return TeamTask{}, errors.New("team task requires a non-empty title")
	}
	var created TeamTask
	err := s.withTeamTasks(true, func(tasks *[]TeamTask) error {
		byID := make(map[string]TeamTask, len(*tasks))
		for _, t := range *tasks {
			byID[t.ID] = t
		}
		var deps []string
		for _, d := range dependsOn {
			d = strings.TrimSpace(d)
			if d == "" || slices.Contains(deps, d) {
				continue
			}
			if _, ok := byID[d]; !ok {
				return fmt.Errorf("unknown dependency task %q", d)
			}
			deps = append(deps, d)
		}
		id := fmt.Sprintf("task-%d", len(*tasks)+1)
		created = TeamTask{
			ID:        id,
			Title:     title,
			Status:    TeamTaskPending,
			DependsOn: deps,
			UpdatedAt: nowRFC3339(),
		}
		*tasks = append(*tasks, created)
		return nil
	})
	return created, err
}

func (s *Store) ListTeamTasks() ([]TeamTask, error) {
	var out []TeamTask
	err := s.withTeamTasks(false, func(tasks *[]TeamTask) error {
		out = slices.Clone(*tasks)
		return nil
	})
	return out, err
}

func (s *Store) ClaimTeamTask(id, owner string) (TeamTask, error) {
	id = strings.TrimSpace(id)
	owner = strings.TrimSpace(owner)
	if id == "" || owner == "" {
		return TeamTask{}, errors.New("claim requires task id and owner")
	}
	var updated TeamTask
	err := s.withTeamTasks(true, func(tasks *[]TeamTask) error {
		byID := make(map[string]TeamTask, len(*tasks))
		for _, t := range *tasks {
			byID[t.ID] = t
		}
		for i := range *tasks {
			if (*tasks)[i].ID != id {
				continue
			}
			t := &(*tasks)[i]
			if t.Status != TeamTaskPending {
				return fmt.Errorf("task %q cannot be claimed in status %q", id, t.Status)
			}
			if TeamTaskBlocked(*t, byID) {
				return fmt.Errorf("task %q is blocked by unfinished dependencies", id)
			}
			t.Status = TeamTaskInProgress
			t.Owner = owner
			t.UpdatedAt = nowRFC3339()
			updated = *t
			return nil
		}
		return fmt.Errorf("task %q not found", id)
	})
	return updated, err
}

func (s *Store) CompleteTeamTask(id, owner, summary, worktreeID, worktreeDir string) (TeamTask, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return TeamTask{}, errors.New("complete requires task id")
	}
	var updated TeamTask
	err := s.withTeamTasks(true, func(tasks *[]TeamTask) error {
		for i := range *tasks {
			if (*tasks)[i].ID != id {
				continue
			}
			t := &(*tasks)[i]
			if t.Status == TeamTaskAccepted || t.Status == TeamTaskDiscarded {
				return fmt.Errorf("task %q is already settled (%s)", id, t.Status)
			}
			if owner != "" {
				t.Owner = strings.TrimSpace(owner)
			}
			if summary != "" {
				t.ResultSummary = strings.TrimSpace(summary)
			}
			if worktreeID != "" {
				t.WorktreeID = strings.TrimSpace(worktreeID)
			}
			if worktreeDir != "" {
				t.WorktreeDir = strings.TrimSpace(worktreeDir)
			}
			t.Status = TeamTaskCompleted
			t.UpdatedAt = nowRFC3339()
			updated = *t
			return nil
		}
		return fmt.Errorf("task %q not found", id)
	})
	return updated, err
}

func (s *Store) SettleTeamTask(id, action string) (TeamTask, error) {
	id = strings.TrimSpace(id)
	action = strings.TrimSpace(action)
	if id == "" {
		return TeamTask{}, errors.New("settle requires task id")
	}
	var targetStatus string
	switch action {
	case "accept":
		targetStatus = TeamTaskAccepted
	case "discard":
		targetStatus = TeamTaskDiscarded
	default:
		return TeamTask{}, fmt.Errorf("invalid settle action %q (want accept or discard)", action)
	}
	var updated TeamTask
	err := s.withTeamTasks(true, func(tasks *[]TeamTask) error {
		for i := range *tasks {
			if (*tasks)[i].ID != id {
				continue
			}
			t := &(*tasks)[i]
			if t.Status == TeamTaskAccepted || t.Status == TeamTaskDiscarded {
				return fmt.Errorf("task %q is already settled (%s)", id, t.Status)
			}
			if targetStatus == TeamTaskAccepted && t.Status != TeamTaskCompleted {
				return fmt.Errorf("task %q must be completed before accept (current status: %s)", id, t.Status)
			}
			t.Status = targetStatus
			t.UpdatedAt = nowRFC3339()
			updated = *t
			return nil
		}
		return fmt.Errorf("task %q not found", id)
	})
	return updated, err
}
