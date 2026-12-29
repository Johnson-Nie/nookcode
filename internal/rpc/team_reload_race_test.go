package rpc

import (
	"sync"
	"testing"
	"time"
)

func TestConcurrentTeamStatusAndReloadPluginsRaceFree(t *testing.T) {
	a, runner, _ := setupTestApp(t, "auto", []fakeStep{
		{kind: "text", text: "ok"},
	})
	d := startDriver(t, a, runner)
	d.waitFor("ready", 5*time.Second)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 20 {
			mode := "on"
			if i%2 == 1 {
				mode = "off"
			}
			d.send(map[string]any{"id": "tm", "type": "set_team_mode", "mode": mode})
			d.send(map[string]any{"id": "rp", "type": "reload_plugins"})
			d.send(map[string]any{"id": "ts", "type": "team_status"})
			d.send(map[string]any{"id": "lp", "type": "list_plugins"})
			d.send(map[string]any{"id": "hp", "type": "help"})
		}
	}()
	wg.Wait()
	// Drain queued responses cleanly by shutting down via quit.
	d.send(map[string]any{"id": "q-final", "type": "quit"})
	deadline := time.After(15 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for final quit response")
		default:
			ev := d.waitFor("response", 15*time.Second)
			if ev["id"] == "q-final" {
				return
			}
		}
	}
}
