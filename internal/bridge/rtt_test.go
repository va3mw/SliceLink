package bridge

import (
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	const ms = time.Millisecond
	var r rtt
	t0 := time.Now()
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	r.reply(9, t0) // a reply to something not timed
	if r.average(t0) != 0 {
		t.Fatal("a value without any samples")
	}
	r.send(1, at(0))
	r.reply(1, at(100*ms))
	r.send(2, at(1500*ms))
	r.send(3, at(1510*ms))
	r.reply(3, at(1540*ms)) // out of order
	r.reply(2, at(1550*ms))
	if got := r.average(at(1600 * ms)); got != 40*ms { // 30 and 50; 100 is too old
		t.Fatalf("average %v", got)
	}
	if got := r.average(at(4000 * ms)); got != 50*ms { // the latest one
		t.Fatalf("latest %v", got)
	}
	if got := r.average(at(9000 * ms)); got != 0 {
		t.Fatalf("stale %v", got)
	}
	if got := r.String(); got != "round trip 60 ms average, 30 to 100 ms" {
		t.Fatal(got)
	}
	for i := range uint64(10_000) { // a radio that never answers
		r.send(100+i, t0)
	}
	if len(r.sent) > rttPending {
		t.Fatalf("%d pending", len(r.sent))
	}
}
