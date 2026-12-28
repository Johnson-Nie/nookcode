package session

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const (
	teamMembersFile = "members.json"
	teamMailboxDir  = "mailbox"
)

const (
	TeamMemberRunning = "running"
	TeamMemberWaiting = "waiting"
	TeamMemberDone    = "done"
	TeamMemberStopped = "stopped"
)

// TeamMember tracks a named teammate participating in the session's team.
type TeamMember struct {
	Name         string `json:"name"`
	Profile      string `json:"profile,omitempty"`
	InvocationID string `json:"invocation_id,omitempty"`
	Transcript   string `json:"transcript,omitempty"`
	WorktreeID   string `json:"worktree_id,omitempty"`
	State        string `json:"state"`
	UpdatedAt    string `json:"updated_at"`
}

// TeamMessage is one direct mailbox message between named members (or "lead").
type TeamMessage struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Body      string `json:"body"`
	Timestamp string `json:"timestamp"`
}

// ValidateTeamMemberName enforces a safe identifier usable as a mailbox filename.
func ValidateTeamMemberName(name string) error {
	name = strings.TrimSpace(name)
	if len(name) == 0 || len(name) > 32 {
		return fmt.Errorf("invalid team member name %q (length must be 1..32)", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_'
		if !ok || (i == 0 && (c == '-' || c == '_')) {
			return fmt.Errorf("invalid team member name %q (use lowercase a-z, 0-9, -, _)", name)
		}
	}
	return nil
}

func (s *Store) withTeamMembers(mutate bool, fn func(members *[]TeamMember) error) error {
	return s.withOpenManagementLock(func() error {
		family, _, err := s.openFamilyRootLocked(mutate)
		if err != nil {
			if !mutate && os.IsNotExist(err) {
				var empty []TeamMember
				return fn(&empty)
			}
			return err
		}
		defer family.Close()
		dir, err := openSessionChildDirRoot(family, teamDirName, mutate)
		if err != nil {
			if !mutate && os.IsNotExist(err) {
				var empty []TeamMember
				return fn(&empty)
			}
			return err
		}
		defer dir.Close()

		var members []TeamMember
		f, err := dir.OpenFile(teamMembersFile, os.O_RDONLY, 0)
		if err == nil {
			data, readErr := io.ReadAll(f)
			_ = f.Close()
			if readErr != nil {
				return readErr
			}
			if len(strings.TrimSpace(string(data))) > 0 {
				if err := json.Unmarshal(data, &members); err != nil {
					return fmt.Errorf("parse %s: %w", teamMembersFile, err)
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}

		if err := fn(&members); err != nil {
			return err
		}
		if !mutate {
			return nil
		}
		data, err := json.MarshalIndent(members, "", "  ")
		if err != nil {
			return err
		}
		tmpName := teamMembersFile + ".tmp-" + rand.Text()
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
		if err := dir.Rename(tmpName, teamMembersFile); err != nil {
			_ = dir.Remove(tmpName)
			return err
		}
		return syncRootDirectory(dir)
	})
}

func (s *Store) UpsertTeamMember(m TeamMember) error {
	m.Name = strings.TrimSpace(m.Name)
	if err := ValidateTeamMemberName(m.Name); err != nil {
		return err
	}
	if m.State == "" {
		m.State = TeamMemberRunning
	}
	m.UpdatedAt = nowRFC3339()
	return s.withTeamMembers(true, func(members *[]TeamMember) error {
		for i := range *members {
			if (*members)[i].Name == m.Name {
				(*members)[i] = m
				return nil
			}
		}
		*members = append(*members, m)
		return nil
	})
}

func (s *Store) ListTeamMembers() ([]TeamMember, error) {
	var out []TeamMember
	err := s.withTeamMembers(false, func(members *[]TeamMember) error {
		out = slices.Clone(*members)
		return nil
	})
	return out, err
}

func (s *Store) GetTeamMember(name string) (TeamMember, bool, error) {
	name = strings.TrimSpace(name)
	if err := ValidateTeamMemberName(name); err != nil {
		return TeamMember{}, false, err
	}
	var found TeamMember
	var ok bool
	err := s.withTeamMembers(false, func(members *[]TeamMember) error {
		for _, m := range *members {
			if m.Name == name {
				found = m
				ok = true
				return nil
			}
		}
		return nil
	})
	return found, ok, err
}

func (s *Store) SendTeamMessage(from, to, body string) (TeamMessage, error) {
	from = strings.TrimSpace(from)
	if from == "" {
		from = "lead"
	}
	to = strings.TrimSpace(to)
	body = strings.TrimSpace(body)
	if err := ValidateTeamMemberName(from); err != nil {
		return TeamMessage{}, fmt.Errorf("sender: %w", err)
	}
	if err := ValidateTeamMemberName(to); err != nil {
		return TeamMessage{}, fmt.Errorf("recipient: %w", err)
	}
	if body == "" {
		return TeamMessage{}, errors.New("team message body cannot be empty")
	}
	msg := TeamMessage{From: from, To: to, Body: body, Timestamp: nowRFC3339()}
	line, err := json.Marshal(msg)
	if err != nil {
		return TeamMessage{}, err
	}
	line = append(line, '\n')
	err = s.withOpenManagementLock(func() error {
		family, _, err := s.openFamilyRootLocked(true)
		if err != nil {
			return err
		}
		defer family.Close()
		teamDir, err := openSessionChildDirRoot(family, teamDirName, true)
		if err != nil {
			return err
		}
		defer teamDir.Close()
		mbDir, err := openSessionChildDirRoot(teamDir, teamMailboxDir, true)
		if err != nil {
			return err
		}
		defer mbDir.Close()
		f, err := mbDir.OpenFile(to+".jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err := f.Write(line); err != nil {
			return errors.Join(err, f.Close())
		}
		return errors.Join(f.Sync(), f.Close(), syncRootDirectory(mbDir))
	})
	return msg, err
}

func (s *Store) ReadTeamMailbox(name string) ([]TeamMessage, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "lead"
	}
	if err := ValidateTeamMemberName(name); err != nil {
		return nil, err
	}
	var out []TeamMessage
	err := s.withOpenManagementLock(func() error {
		family, _, err := s.openFamilyRootLocked(false)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		defer family.Close()
		teamDir, err := openSessionChildDirRoot(family, teamDirName, false)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		defer teamDir.Close()
		mbDir, err := openSessionChildDirRoot(teamDir, teamMailboxDir, false)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		defer mbDir.Close()
		f, err := mbDir.OpenFile(name+".jsonl", os.O_RDONLY, 0)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 16*1024), maxRecordBytes)
		for scanner.Scan() {
			raw := bytes.TrimSpace(scanner.Bytes())
			if len(raw) == 0 {
				continue
			}
			var m TeamMessage
			if err := json.Unmarshal(raw, &m); err != nil {
				return fmt.Errorf("parse mailbox %s: %w", name, err)
			}
			out = append(out, m)
		}
		return scanner.Err()
	})
	return out, err
}
