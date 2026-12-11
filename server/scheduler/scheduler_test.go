package scheduler

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestRunAtStartAndStop(t *testing.T) {
	registered = nil // isolate from other registrations
	var runs int32
	Register(Job{
		Name:       "test",
		Interval:   10 * time.Millisecond,
		RunAtStart: true,
		Run:        func() { atomic.AddInt32(&runs, 1) },
	})

	s := Start()
	time.Sleep(35 * time.Millisecond)
	s.Stop()

	if atomic.LoadInt32(&runs) < 2 {
		t.Fatalf("expected job to run at least twice (start + ticks), got %d", runs)
	}
}

func TestUntilNextWithinDay(t *testing.T) {
	d := untilNext("23:59")
	if d <= 0 || d > 24*time.Hour {
		t.Fatalf("untilNext returned out-of-range duration: %v", d)
	}
	if d := untilNext("bogus"); d != time.Hour {
		t.Fatalf("invalid time should fall back to 1h, got %v", d)
	}
}

func TestPauseWaitsForRunningJobAndBlocksFutureRuns(t *testing.T) {
	registered = nil
	t.Cleanup(func() { registered = nil })
	Resume()
	defer Resume()

	var runs int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	Register(Job{
		Name:     "pause-test",
		Interval: time.Millisecond,
		Run: func() {
			if atomic.AddInt32(&runs, 1) == 1 {
				started <- struct{}{}
				<-release
			}
		},
	})

	s := Start()
	defer s.Stop()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("job did not start")
	}

	paused := make(chan struct{})
	go func() {
		Pause()
		close(paused)
	}()
	select {
	case <-paused:
		t.Fatal("Pause returned before the running job finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-paused:
	case <-time.After(time.Second):
		t.Fatal("Pause did not return after the running job finished")
	}
	if !Paused() {
		t.Fatal("scheduler should remain paused")
	}

	runsWhilePaused := atomic.LoadInt32(&runs)
	time.Sleep(20 * time.Millisecond)
	if got := atomic.LoadInt32(&runs); got != runsWhilePaused {
		t.Fatalf("job ran while scheduler was paused: before=%d after=%d", runsWhilePaused, got)
	}

	Resume()
	if Paused() {
		t.Fatal("scheduler did not resume")
	}
	deadline := time.Now().Add(time.Second)
	for atomic.LoadInt32(&runs) == runsWhilePaused && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := atomic.LoadInt32(&runs); got == runsWhilePaused {
		t.Fatal("job did not run after scheduler resumed")
	}
}

func TestPauseIsReferenceCounted(t *testing.T) {
	Resume()
	defer Resume()
	Pause()
	Pause()
	Resume()
	if !Paused() {
		t.Fatal("one outstanding Pause should keep the scheduler frozen")
	}
	Resume()
	if Paused() {
		t.Fatal("scheduler should resume after all Pause calls are released")
	}
}
