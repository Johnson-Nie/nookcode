package agent

import (
	"sync"
	"time"
)

// compactThrashState suspends repeated auto-compaction when the first real
// provider measurement after compaction still meets or exceeds the trigger
// budget, re-arming on a structural drop, meaningful growth, or a 90% ceiling.
type compactThrashState struct {
	verifyAfterCompaction bool
	suspended             bool
	suspendedAtTokens     int
}

func (s *compactThrashState) noteCompacted() {
	s.verifyAfterCompaction = true
}

func (s *compactThrashState) verify(measuredPromptTokens, budget int) bool {
	if !s.verifyAfterCompaction || measuredPromptTokens <= 0 || budget <= 0 {
		return false
	}
	s.verifyAfterCompaction = false
	if measuredPromptTokens >= budget {
		s.suspended = true
		s.suspendedAtTokens = measuredPromptTokens
		return true
	}
	return false
}

func (s *compactThrashState) allow(currentTokens, budget, contextLimit int) bool {
	if !s.suspended {
		return true
	}
	if budget <= 0 || contextLimit <= 0 || currentTokens <= 0 {
		return false
	}
	dropTarget := int(float64(budget) * 0.85)
	growthStep := max(8192, contextLimit/10)
	ceiling := int(float64(contextLimit) * 0.90)
	switch {
	case currentTokens < dropTarget:
	case s.suspendedAtTokens > 0 && currentTokens >= s.suspendedAtTokens+growthStep:
	case currentTokens >= ceiling:
	default:
		return false
	}
	s.suspended = false
	s.suspendedAtTokens = 0
	return true
}

// activeDeadline counts only active execution time; time spent waiting in
// user dialogs (approval or continuation prompts) pauses the countdown.
type activeDeadline struct {
	mu        sync.Mutex
	remaining time.Duration
	startedAt time.Time
	paused    int
	stopped   bool
	fired     bool
	timer     *time.Timer
	onExpire  func()
}

func newActiveDeadline(d time.Duration, onExpire func()) *activeDeadline {
	ad := &activeDeadline{remaining: d, onExpire: onExpire}
	if d <= 0 {
		return ad
	}
	ad.startedAt = time.Now()
	ad.timer = time.AfterFunc(d, ad.fire)
	return ad
}

func (ad *activeDeadline) fire() {
	if ad == nil {
		return
	}
	ad.mu.Lock()
	if ad.stopped || ad.fired || ad.paused > 0 {
		ad.mu.Unlock()
		return
	}
	ad.fired = true
	ad.remaining = 0
	cb := ad.onExpire
	ad.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (ad *activeDeadline) pause() {
	if ad == nil {
		return
	}
	ad.mu.Lock()
	defer ad.mu.Unlock()
	if ad.stopped || ad.fired {
		return
	}
	ad.paused++
	if ad.paused > 1 {
		return
	}
	if ad.timer != nil {
		ad.timer.Stop()
		ad.timer = nil
	}
	if !ad.startedAt.IsZero() {
		elapsed := time.Since(ad.startedAt)
		ad.remaining -= elapsed
		if ad.remaining < 0 {
			ad.remaining = 0
		}
		ad.startedAt = time.Time{}
	}
}

func (ad *activeDeadline) resume() {
	if ad == nil {
		return
	}
	ad.mu.Lock()
	if ad.stopped || ad.fired || ad.paused == 0 {
		ad.mu.Unlock()
		return
	}
	ad.paused--
	if ad.paused > 0 {
		ad.mu.Unlock()
		return
	}
	if ad.remaining <= 0 {
		ad.fired = true
		cb := ad.onExpire
		ad.mu.Unlock()
		if cb != nil {
			cb()
		}
		return
	}
	ad.startedAt = time.Now()
	ad.timer = time.AfterFunc(ad.remaining, ad.fire)
	ad.mu.Unlock()
}

func (ad *activeDeadline) stop() {
	if ad == nil {
		return
	}
	ad.mu.Lock()
	ad.stopped = true
	if ad.timer != nil {
		ad.timer.Stop()
		ad.timer = nil
	}
	ad.mu.Unlock()
}
