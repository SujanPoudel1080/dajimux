package daemon

import (
	"errors"
	"io"
	"sync"
)

// maxQueuedInput bounds input waiting for a program that is not reading.
const maxQueuedInput = 16 << 20

var errInputFull = errors.New("too much unread input")

// inputQueue buffers keystrokes and pastes between clients and a PTY.
type inputQueue struct {
	mu     sync.Mutex
	ready  *sync.Cond
	buf    []byte
	closed bool
}

func newInputQueue() *inputQueue {
	q := &inputQueue{}
	q.ready = sync.NewCond(&q.mu)
	return q
}

func (q *inputQueue) push(data []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return io.ErrClosedPipe
	}
	if len(q.buf)+len(data) > maxQueuedInput {
		return errInputFull
	}
	q.buf = append(q.buf, data...)
	q.ready.Signal()
	return nil
}

func (q *inputQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.ready.Broadcast()
}

// drainTo writes queued input to w until the queue is closed or w fails.
func (q *inputQueue) drainTo(w io.Writer) {
	for {
		q.mu.Lock()
		for len(q.buf) == 0 && !q.closed {
			q.ready.Wait()
		}
		if q.closed {
			q.mu.Unlock()
			return
		}
		data := q.buf
		q.buf = nil
		q.mu.Unlock()

		if _, err := w.Write(data); err != nil {
			return
		}
	}
}
