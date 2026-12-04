package stream

import "testing"

const assistantTextTestDelta = "0123456789abcdef"

func assistantTokenEvents(count int) []StreamEvent {
	events := make([]StreamEvent, count)
	for i := range events {
		events[i] = TokenEvent(AgentConfucius, assistantTextTestDelta)
	}
	return events
}

func TestAssistantTextCollector_DeltaAllocationChurn(t *testing.T) {
	const deltaCount = 4000
	events := assistantTokenEvents(deltaCount)
	var text string
	allocations := testing.AllocsPerRun(1, func() {
		var collector AssistantTextCollector
		for _, event := range events {
			collector.Observe(event)
		}
		text = collector.Text()
	})
	if len(text) != deltaCount*len(assistantTextTestDelta) {
		t.Fatalf("collected text length = %d, want %d", len(text), deltaCount*len(assistantTextTestDelta))
	}
	if allocations > 64 {
		t.Fatalf("collected %d deltas with %.0f allocations; per-delta accumulated-string copying detected", deltaCount, allocations)
	}
}
