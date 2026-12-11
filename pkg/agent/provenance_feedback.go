package agent

import (
	"context"
	"sync"

	"github.com/lush/blowball/pkg/stream"
)

// citationRoundStream holds answer/reasoning output until a citation terminal
// decision or ordinary terminal gates accept the model round. Once another
// event forces pending output to be released, it can no longer be discarded.
type citationRoundStream struct {
	mu       sync.Mutex
	inner    stream.EventHub
	enabled  bool
	released bool
	pending  []stream.StreamEvent
}

func newCitationRoundStream(inner stream.EventHub, enabled bool) *citationRoundStream {
	return &citationRoundStream{inner: inner, enabled: enabled}
}

func (s *citationRoundStream) Send(e stream.StreamEvent) bool {
	return s.send(e, s.inner.Send)
}

func (s *citationRoundStream) SendCtx(ctx context.Context, e stream.StreamEvent) bool {
	return s.send(e, func(event stream.StreamEvent) bool { return s.inner.SendCtx(ctx, event) })
}

func (s *citationRoundStream) send(e stream.StreamEvent, send func(stream.StreamEvent) bool) bool {
	s.mu.Lock()
	if s.enabled && (e.Type == stream.EventToken || e.Type == stream.EventReasoning) {
		s.pending = append(s.pending, e)
		s.mu.Unlock()
		return true
	}
	s.mu.Unlock()
	if !s.release(send) {
		return false
	}
	return send(e)
}

func (s *citationRoundStream) release(send func(stream.StreamEvent) bool) bool {
	s.mu.Lock()
	pending := s.pending
	s.pending = nil
	if len(pending) > 0 {
		s.released = true
		s.enabled = false
	}
	s.mu.Unlock()
	for _, event := range pending {
		if !send(event) {
			return false
		}
	}
	return true
}

func (s *citationRoundStream) flush(ctx context.Context) {
	s.release(func(event stream.StreamEvent) bool { return s.inner.SendCtx(ctx, event) })
}

func (s *citationRoundStream) discardPending() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = nil
	s.enabled = false
}

func (s *citationRoundStream) canCorrect() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled && !s.released
}

// validationText includes the buffered current answer without publishing it to
// the tracking hub early. Accepted prior rounds already live in base.
func (s *citationRoundStream) validationText(base, current string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled || s.released || current == "" {
		return base
	}
	if base == "" {
		return current
	}
	return base + "\n\n" + current
}
