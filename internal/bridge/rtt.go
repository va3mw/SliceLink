package bridge

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// rtt times the client's own commands against the radio's replies, so it adds
// no traffic. It covers this PC to the radio and back, not the client's hop.
type rtt struct {
	mu       sync.Mutex
	sent     map[uint64]time.Time
	recent   []rttSample // the last second, or the latest one
	n        int
	sum      time.Duration
	min, max time.Duration
}

type rttSample struct {
	at time.Time
	d  time.Duration
}

const (
	rttWindow  = time.Second
	rttStale   = 5 * time.Second // show nothing when the client has gone quiet
	rttPending = 256
)

// timed reports commands the radio answers at once. Others would add the
// radio's working time.
func (c command) timed() bool {
	return strings.HasPrefix(c.text, "ping") || strings.HasPrefix(c.text, "cw key") || strings.HasPrefix(c.text, "cw ptt")
}

func (r *rtt) send(seq uint64, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent == nil || len(r.sent) >= rttPending { // unanswered: start over
		r.sent = map[uint64]time.Time{}
	}
	r.sent[seq] = now
}

func (r *rtt) reply(seq uint64, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.sent[seq]
	if !ok {
		return
	}
	delete(r.sent, seq)
	d := now.Sub(t)
	if r.n == 0 || d < r.min {
		r.min = d
	}
	r.max = max(r.max, d)
	r.n++
	r.sum += d
	r.recent = append(r.recent, rttSample{now, d})
	r.trim(now)
}

func (r *rtt) trim(now time.Time) {
	i := 0
	for i < len(r.recent)-1 && now.Sub(r.recent[i].at) > rttWindow {
		i++
	}
	r.recent = append(r.recent[:0], r.recent[i:]...)
}

// average is over the last second, or the latest reply if that was a little
// earlier. It is 0 when there is nothing recent.
func (r *rtt) average(now time.Time) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.trim(now)
	if len(r.recent) == 0 || now.Sub(r.recent[len(r.recent)-1].at) > rttStale {
		return 0
	}
	var sum time.Duration
	for _, s := range r.recent {
		sum += s.d
	}
	return sum / time.Duration(len(r.recent))
}

func (r *rtt) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.n == 0 {
		return "round trip not measured"
	}
	ms := func(d time.Duration) int64 { return d.Round(time.Millisecond).Milliseconds() }
	return fmt.Sprintf("round trip %d ms average, %d to %d ms", ms(r.sum/time.Duration(r.n)), ms(r.min), ms(r.max))
}
