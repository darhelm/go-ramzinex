package stream

import "sync"

// maxWaiting is how many messages may wait for their handlers. It leaves room for
// the first messages of all channels at once.
const maxWaiting = 10_000

// queue runs the callbacks of the user one at a time, in order. The library must
// not run them itself: it reads nothing meanwhile, not even the replies to other
// subscriptions, and gives up the connection when those seem to be late.
type queue struct {
	limit int // Of messages.

	mu       sync.Mutex // Not held while a callback runs.
	calls    []call
	messages int       // How many calls are messages.
	room     sync.Cond // Signaled when a message may be added, or never will be.
	running  bool      // There is a goroutine, as long as there are calls.
	closed   bool
}

type call struct {
	f       func()
	sub     *Subscription // The call is dropped if this one has ended. May be nil.
	message bool
}

func newQueue() *queue {
	q := &queue{limit: maxWaiting}
	q.room.L = &q.mu
	return q
}

// add puts a call at the end. A message waits while there are too many, unless it
// is to be dropped.
func (q *queue) add(c call) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for c.message && q.messages >= q.limit && !q.dropped(c) {
		q.room.Wait()
	}
	q.calls = append(q.calls, c)
	if c.message {
		q.messages++
	}
	if !q.running {
		q.running = true
		go q.run()
	}
}

func (q *queue) dropped(c call) bool { return q.closed || c.sub != nil && c.sub.ended }

func (q *queue) run() {
	done := false
	defer func() {
		if !done { // A callback ended the goroutine with runtime.Goexit.
			go q.run()
		}
	}()
	for {
		c, ok := q.next()
		if !ok {
			done = true
			return
		}
		c.f()
	}
}

// next takes out the first call that is still wanted.
func (q *queue) next() (call, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.calls) > 0 {
		c := q.calls[0]
		q.calls[0] = call{} // For the garbage collector.
		q.calls = q.calls[1:]
		if c.message {
			q.messages--
			q.room.Broadcast()
		}
		if !q.dropped(c) {
			return c, true
		}
	}
	q.running = false
	return call{}, false
}

// end drops the calls of s, now and later.
func (q *queue) end(s *Subscription) {
	q.mu.Lock()
	defer q.mu.Unlock()
	s.ended = true
	q.room.Broadcast()
}

// close drops all calls, now and later.
func (q *queue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed, q.calls = true, nil
	q.room.Broadcast()
}
