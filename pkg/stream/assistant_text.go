package stream

import "strings"

// AssistantTextCollector incrementally reproduces the merged top-level
// assistant token text. Every non-mergeable event closes the current run;
// sub-agent token events are excluded but still break adjacent root runs.
// Observe calls must be serialized with the event producer's send order.
type AssistantTextCollector struct {
	runs   []*strings.Builder
	agent  string
	active bool
}

// Observe adds one accepted stream event to the collection.
func (c *AssistantTextCollector) Observe(e StreamEvent) {
	parentRun, _ := e.Meta[MetaParentToolCallID].(string)
	instance, _ := e.Meta[MetaAgentInstanceID].(string)
	isTopLevelToken := e.Type == EventToken && parentRun == "" && instance == ""
	if !isTopLevelToken {
		c.active = false
		return
	}
	if !c.active || c.agent != e.Agent {
		c.runs = append(c.runs, new(strings.Builder))
		c.agent = e.Agent
		c.active = true
	}
	c.runs[len(c.runs)-1].WriteString(e.Content)
}

// Text returns non-empty token runs joined exactly like turn finalization.
func (c *AssistantTextCollector) Text() string {
	runs := make([]string, 0, len(c.runs))
	for _, run := range c.runs {
		if run.Len() > 0 {
			runs = append(runs, run.String())
		}
	}
	return strings.Join(runs, "\n\n")
}
