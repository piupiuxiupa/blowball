package stream

import "testing"

var benchmarkAssistantText string

func BenchmarkAssistantTextCollector(b *testing.B) {
	events := assistantTokenEvents(4000)
	b.ReportAllocs()
	for b.Loop() {
		var collector AssistantTextCollector
		for _, event := range events {
			collector.Observe(event)
		}
		benchmarkAssistantText = collector.Text()
	}
}
