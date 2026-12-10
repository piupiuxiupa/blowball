package agent

import (
	"context"
	"sync/atomic"
	"time"
)

// streamIdleGuard bounds the gap between accepted SSE frames. The timer starts
// at construction, before the streaming request, and stops with the call.
type streamIdleGuard struct {
	ctx    context.Context
	idle   time.Duration
	reset  chan struct{}
	fired  atomic.Bool
	cancel context.CancelFunc
}

func newStreamIdleGuard(parent context.Context, idle time.Duration) *streamIdleGuard {
	g := &streamIdleGuard{ctx: parent, idle: idle}
	if idle <= 0 {
		return g
	}
	g.ctx, g.cancel = context.WithCancel(parent)
	g.reset = make(chan struct{}, 1)
	go g.run()
	return g
}

func (g *streamIdleGuard) run() {
	timer := time.NewTimer(g.idle)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			g.fired.Store(true)
			g.cancel()
			return
		case <-g.reset:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(g.idle)
		case <-g.ctx.Done():
			return
		}
	}
}

// kick records one accepted frame. The buffered channel coalesces bursts and
// never blocks the stream reader.
func (g *streamIdleGuard) kick() {
	if g == nil || g.reset == nil {
		return
	}
	select {
	case g.reset <- struct{}{}:
	default:
	}
}

func (g *streamIdleGuard) stop() {
	if g != nil && g.cancel != nil {
		g.cancel()
	}
}
