package lobby

import (
	"sync"
	"testing"
	"time"
)

func TestSchedulerFiresInDeadlineOrder(t *testing.T) {
	scheduler := NewScheduler()
	defer scheduler.Stop()

	var mu sync.Mutex
	var order []string
	note := func(name string) func() {
		return func() {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
		}
	}

	now := time.Now()
	scheduler.At(now.Add(60*time.Millisecond), note("third"))
	scheduler.At(now.Add(20*time.Millisecond), note("first"))
	scheduler.At(now.Add(40*time.Millisecond), note("second"))

	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 3 || order[0] != "first" || order[1] != "second" || order[2] != "third" {
		t.Errorf("fired %v, want first second third", order)
	}
}

func TestSchedulerCancelStopsAFiring(t *testing.T) {
	scheduler := NewScheduler()
	defer scheduler.Stop()

	var fired sync.WaitGroup
	fired.Add(1)
	var mu sync.Mutex
	count := 0

	cancel := scheduler.At(time.Now().Add(20*time.Millisecond), func() {
		mu.Lock()
		count++
		mu.Unlock()
	})
	cancel()
	scheduler.At(time.Now().Add(40*time.Millisecond), func() { fired.Done() })
	fired.Wait()

	mu.Lock()
	defer mu.Unlock()
	if count != 0 {
		t.Errorf("cancelled deadline fired %d times", count)
	}
	if pending := scheduler.Pending(); pending != 0 {
		t.Errorf("scheduler still holds %d deadlines", pending)
	}
}

func TestSchedulerHandlesManyDeadlinesOnOneTimer(t *testing.T) {
	scheduler := NewScheduler()
	defer scheduler.Stop()

	const total = 200
	var wg sync.WaitGroup
	wg.Add(total)
	base := time.Now()
	for i := range total {
		scheduler.At(base.Add(time.Duration(i%20)*time.Millisecond), wg.Done)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlines did not all fire")
	}
	if pending := scheduler.Pending(); pending != 0 {
		t.Errorf("scheduler still holds %d deadlines", pending)
	}
}

func (s *Scheduler) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}
