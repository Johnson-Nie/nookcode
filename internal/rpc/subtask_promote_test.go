package rpc

import "testing"

func TestHasPendingSteering(t *testing.T) {
	s := &Server{}
	if s.hasPendingSteering() {
		t.Fatal("expected no pending steering initially")
	}
	s.workMu.Lock()
	s.steeringQueue = append(s.steeringQueue, "turn-1")
	s.workMu.Unlock()
	if !s.hasPendingSteering() {
		t.Fatal("expected hasPendingSteering() == true when steeringQueue is non-empty")
	}
	s.closeSteering()
	if s.hasPendingSteering() {
		t.Fatal("expected hasPendingSteering() == false after closeSteering()")
	}
}
