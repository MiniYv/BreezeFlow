package session

import (
	"math/rand"
	"time"
)

type Backoff struct {
	Min    time.Duration
	Max    time.Duration
	Factor float64
	Jitter float64 // 0..1，例如 0.2 表示 ±20%

	cur time.Duration
	rnd *rand.Rand
}

func NewBackoff() *Backoff {
	return &Backoff{
		Min:    100 * time.Millisecond,
		Max:    5 * time.Second,
		Factor: 2,
		Jitter: 0.2,
		rnd:    rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

func (b *Backoff) Next() time.Duration {
	if b == nil {
		return 100 * time.Millisecond
	}
	if b.Min <= 0 {
		b.Min = 100 * time.Millisecond
	}
	if b.Max <= 0 {
		b.Max = 5 * time.Second
	}
	if b.Factor < 1.1 {
		b.Factor = 2
	}
	if b.cur <= 0 {
		b.cur = b.Min
	} else {
		b.cur = time.Duration(float64(b.cur) * b.Factor)
		if b.cur > b.Max {
			b.cur = b.Max
		}
	}
	d := b.cur
	if b.Jitter > 0 && b.rnd != nil {
		delta := float64(d) * b.Jitter
		d = time.Duration(float64(d) + (b.rnd.Float64()*2-1)*delta)
		if d < time.Millisecond {
			d = time.Millisecond
		}
	}
	return d
}

func (b *Backoff) Reset() {
	if b != nil {
		b.cur = 0
	}
}
