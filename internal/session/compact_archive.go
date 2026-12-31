package session

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"nook/internal/llm"
)

// CompactArchivePrefix starts the suffix that names a pre-compaction archive
// after the session ID. Only the suffix is recorded, so archives keep
// resolving after the session is renamed.
const CompactArchivePrefix = "pre-compact-"

const maxCompactArchiveBytes = 256 << 20

var compactArchiveSuffix = regexp.MustCompile(`^pre-compact-[0-9]{1,20}$`)

// LoadCompactArchive replays this session's pre-compaction transcript named by
// suffix. It refuses links, non-regular files, oversized files and archives
// from another session family.
func (s *Store) LoadCompactArchive(suffix string) ([]llm.Message, error) {
	if !compactArchiveSuffix.MatchString(suffix) {
		return nil, fmt.Errorf("invalid compaction archive %q", suffix)
	}
	s.mu.Lock()
	id := s.ID
	outputID := ""
	if s.header != nil {
		outputID = s.header.OutputID
	}
	s.mu.Unlock()
	name := id + "-" + suffix + ".jsonl"
	root, err := os.OpenRoot(Dir())
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := checkRootRegularOrMissing(root, name, "compaction archive")
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, fmt.Errorf("compaction archive %s is missing", name)
	}
	if info.Size() > maxCompactArchiveBytes {
		return nil, fmt.Errorf("compaction archive %s exceeds %d bytes", name, maxCompactArchiveBytes)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) {
		return nil, errors.New("compaction archive changed while opening")
	}
	return replayTranscript(io.LimitReader(f, maxCompactArchiveBytes), outputID)
}
