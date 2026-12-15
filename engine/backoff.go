package engine

import (
	"fmt"
	"math/rand/v2"
	"time"
)

// backoff produces reconnect delays: one second, doubling every failed
// attempt up to one minute, jittered so clients do not retry in lock step.
// After a session that stayed up for stableSession the sequence starts over.
type backoff struct {
	min, max time.Duration
	stable   time.Duration
	attempt  int // consecutive failed attempts
}

func newBackoff() *backoff {
	return &backoff{min: time.Second, max: time.Minute, stable: stableSession}
}

// failureDelay is called after a failed attempt or after a session ended.
// upFor is how long that session stayed connected (zero if it never did).
// attempt is incremented so callers can report it.
func (b *backoff) failureDelay(upFor time.Duration) time.Duration {
	if upFor >= b.stable {
		b.attempt = 0
	}
	b.attempt++
	d := b.min
	for i := 1; i < b.attempt && d < b.max; i++ {
		d *= 2
	}
	if d > b.max {
		d = b.max
	}
	return jitter(d)
}

func (b *backoff) reset() { b.attempt = 0 }

// jitter spreads a delay by ±25%.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	spread := d / 4
	return d - spread + time.Duration(rand.Int64N(int64(2*spread)+1))
}

// formatDelay renders a duration for logs: "0.8 秒", "30 秒", "1 分 30 秒".
func formatDelay(d time.Duration) string {
	switch {
	case d < time.Minute:
		if secs := d.Seconds(); secs < 10 {
			return fmt.Sprintf("%.1f 秒", secs)
		}
		return fmt.Sprintf("%.0f 秒", d.Seconds())
	case d < time.Hour:
		minutes := int(d / time.Minute)
		seconds := int((d % time.Minute).Round(time.Second) / time.Second)
		if seconds == 0 {
			return fmt.Sprintf("%d 分钟", minutes)
		}
		return fmt.Sprintf("%d 分 %d 秒", minutes, seconds)
	default:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	}
}
