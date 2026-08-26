package lobby

import (
	"container/heap"
	"sync"
	"time"
)

const idleWait = time.Hour

type scheduled struct {
	at    time.Time
	fire  func()
	index int
}

type deadlines []*scheduled

func (d deadlines) Len() int           { return len(d) }
func (d deadlines) Less(a, b int) bool { return d[a].at.Before(d[b].at) }
func (d deadlines) Swap(a, b int)      { d[a], d[b] = d[b], d[a]; d[a].index = a; d[b].index = b }
func (d *deadlines) Push(value any) {
	item := value.(*scheduled)
	item.index = len(*d)
	*d = append(*d, item)
}
func (d *deadlines) Pop() any {
	old := *d
	last := old[len(old)-1]
	last.index = -1
	*d = old[:len(old)-1]
	return last
}

type Scheduler struct {
	mu      sync.Mutex
	pending deadlines
	wake    chan struct{}
	done    chan struct{}
	stopped sync.Once
}

func NewScheduler() *Scheduler {
	s := &Scheduler{wake: make(chan struct{}, 1), done: make(chan struct{})}
	go s.loop()
	return s
}

func (s *Scheduler) At(deadline time.Time, fire func()) func() {
	item := &scheduled{at: deadline, fire: fire}
	s.mu.Lock()
	heap.Push(&s.pending, item)
	earliest := s.pending[0] == item
	s.mu.Unlock()
	if earliest {
		s.nudge()
	}
	return func() { s.remove(item) }
}

func (s *Scheduler) Stop() {
	s.stopped.Do(func() { close(s.done) })
}

func (s *Scheduler) remove(item *scheduled) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.index >= 0 && item.index < len(s.pending) && s.pending[item.index] == item {
		heap.Remove(&s.pending, item.index)
	}
}

func (s *Scheduler) nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) loop() {
	timer := time.NewTimer(idleWait)
	defer timer.Stop()
	for {
		wait := s.untilNext()
		if wait <= 0 {
			s.fireDue()
			continue
		}
		timer.Reset(wait)
		select {
		case <-timer.C:
		case <-s.wake:
		case <-s.done:
			return
		}
	}
}

func (s *Scheduler) untilNext() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) == 0 {
		return idleWait
	}
	return time.Until(s.pending[0].at)
}

func (s *Scheduler) fireDue() {
	now := time.Now()
	s.mu.Lock()
	var due []*scheduled
	for len(s.pending) > 0 && !s.pending[0].at.After(now) {
		due = append(due, heap.Pop(&s.pending).(*scheduled))
	}
	s.mu.Unlock()
	for _, item := range due {
		item.fire()
	}
}
