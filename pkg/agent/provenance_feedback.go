package agent

import (
	"encoding/json"
	"slices"
	"strings"
)

const citeSourcesWithdrawnInstructionBase = "cite_sources failed repeatedly and has been withdrawn for the rest of this turn, so it is no longer among your tools. Do not call it again. Continue with a COMPLETE answer and do not omit requested data. All earlier successful citation results remain valid: reuse every applicable verified markdown value verbatim wherever its value appears. Values without successful verification may remain plain text, but never invent new citation links."

func (c *Confucius) resetCitationFeedback() {
	c.verifiedCitationsMu.Lock()
	defer c.verifiedCitationsMu.Unlock()
	c.verifiedCitations = nil
	c.citationCorrectionUsed = false
}

func (c *Confucius) recordVerifiedCitations(items []provenanceCitationResult) {
	if len(items) == 0 {
		return
	}
	c.verifiedCitationsMu.Lock()
	defer c.verifiedCitationsMu.Unlock()

	type citationKey struct {
		content, markdown, toolCallID string
	}
	seen := make(map[citationKey]struct{}, len(c.verifiedCitations)+len(items))
	for _, item := range c.verifiedCitations {
		seen[citationKey{item.Content, item.Markdown, item.ToolCallID}] = struct{}{}
	}
	for _, item := range items {
		key := citationKey{item.Content, item.Markdown, item.ToolCallID}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		c.verifiedCitations = append(c.verifiedCitations, item)
	}
}

func (c *Confucius) verifiedCitationSnapshot() []provenanceCitationResult {
	c.verifiedCitationsMu.Lock()
	defer c.verifiedCitationsMu.Unlock()
	return slices.Clone(c.verifiedCitations)
}

func citationInstructionWithVerified(prefix string, citations []provenanceCitationResult) string {
	payload, err := json.Marshal(struct {
		Citations []provenanceCitationResult `json:"citations"`
	}{Citations: citations})
	if err != nil {
		return prefix
	}
	return prefix + "\n\nVerified citations already available:\n" + string(payload)
}

func (c *Confucius) citationWithdrawalInstruction() string {
	return citationInstructionWithVerified(citeSourcesWithdrawnInstructionBase, c.verifiedCitationSnapshot())
}

// missingCitationAdoptions finds only explicit, source-safe evidence of missed
// adoption: the value occurs in the answer, but none of its verified links does.
func missingCitationAdoptions(answer string, verified []provenanceCitationResult) []provenanceCitationResult {
	if answer == "" {
		return nil
	}
	linkedContent := make(map[string]bool, len(verified))
	for _, item := range verified {
		if strings.Contains(answer, item.Markdown) {
			linkedContent[item.Content] = true
		}
	}
	type citationKey struct {
		content, markdown, toolCallID string
	}
	seen := make(map[citationKey]struct{})
	var missing []provenanceCitationResult
	for _, item := range verified {
		if linkedContent[item.Content] || !strings.Contains(answer, item.Content) {
			continue
		}
		key := citationKey{item.Content, item.Markdown, item.ToolCallID}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		missing = append(missing, item)
	}
	return missing
}

func (c *Confucius) citationAdoptionCorrection(answer string) (string, bool) {
	missing := missingCitationAdoptions(answer, c.verifiedCitationSnapshot())
	if len(missing) == 0 {
		return "", false
	}
	instruction := citationInstructionWithVerified(
		"The previous answer contains values that already passed cite_sources validation, but their verified markdown was not used. Rewrite the COMPLETE answer without omitting any requested data. Insert every applicable verified markdown value below verbatim at each corresponding occurrence. Values without verified citations may remain plain text; do not invent links. Return only the revised complete answer.",
		missing,
	)
	return strings.Replace(instruction, "Verified citations already available:", "Missed verified citations:", 1), true
}
