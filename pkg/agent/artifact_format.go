package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/prompt"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/stream"
	"go.uber.org/zap"
)

const (
	// ArtifactFormatMismatchCode marks both the recoverable correction signal and
	// the terminal failure after the turn's single correction budget is spent.
	ArtifactFormatMismatchCode     = "artifact_format_mismatch"
	artifactIntentCompletionTokens = 128
	artifactIntentTimeout          = 30 * time.Second
)

const artifactIntentResponseFormat = `{"type":"json_schema","json_schema":{"name":"artifact_intent","strict":true,"schema":{"type":"object","properties":{"needs_artifact":{"type":"boolean"}},"required":["needs_artifact"],"additionalProperties":false}}}`

// ArtifactCandidate is one valid workspace file declared by root assistant text.
type ArtifactCandidate struct {
	Path      string
	Size      int64
	Mime      string
	Extension string
}

// ArtifactInspection is the agent-facing, side-effect-free format check result.
type ArtifactInspection struct {
	ExpectedExtension string
	DeclaredLinks     int
	DeclaredTargets   []string
	Candidates        []ArtifactCandidate
	HasExpected       bool
}

// ArtifactValidator inspects the current turn's root assistant text against the
// selected format. Implementations are installed per turn by the turn executor.
type ArtifactValidator interface {
	ValidateArtifactFormat(ctx context.Context, assistantText string) (ArtifactInspection, error)
}

// ArtifactValidatorFunc adapts a function to ArtifactValidator.
type ArtifactValidatorFunc func(context.Context, string) (ArtifactInspection, error)

// ValidateArtifactFormat implements ArtifactValidator.
func (f ArtifactValidatorFunc) ValidateArtifactFormat(ctx context.Context, assistantText string) (ArtifactInspection, error) {
	return f(ctx, assistantText)
}

type artifactValidatorContextKey struct{}

// WithArtifactValidator installs the current turn's artifact validator.
func WithArtifactValidator(ctx context.Context, validator ArtifactValidator) context.Context {
	return context.WithValue(ctx, artifactValidatorContextKey{}, validator)
}

// ArtifactValidatorFromContext returns the current turn's validator, if wired.
func ArtifactValidatorFromContext(ctx context.Context) ArtifactValidator {
	if ctx == nil {
		return nil
	}
	validator, _ := ctx.Value(artifactValidatorContextKey{}).(ArtifactValidator)
	return validator
}

// ArtifactFormatMismatchError reports the selected extension and the valid
// non-matching extensions after the correction budget cannot produce a target.
type ArtifactFormatMismatchError struct {
	ExpectedExtension string
	ActualExtensions  []string
}

func (e *ArtifactFormatMismatchError) Error() string {
	if len(e.ActualExtensions) == 0 {
		return fmt.Sprintf("artifact format mismatch: expected %s, but no valid target artifact was delivered", e.ExpectedExtension)
	}
	return fmt.Sprintf("artifact format mismatch: expected %s, observed valid extensions %s",
		e.ExpectedExtension, strings.Join(e.ActualExtensions, ", "))
}

func newArtifactFormatMismatch(inspection ArtifactInspection) *ArtifactFormatMismatchError {
	extensions := make([]string, 0, len(inspection.Candidates))
	for _, candidate := range inspection.Candidates {
		if candidate.Extension != "" {
			extensions = append(extensions, candidate.Extension)
		}
	}
	slices.Sort(extensions)
	extensions = slices.Compact(extensions)
	return &ArtifactFormatMismatchError{
		ExpectedExtension: inspection.ExpectedExtension,
		ActualExtensions:  extensions,
	}
}

func artifactFormatCorrectionInstruction(expected string, inspection ArtifactInspection) string {
	declared := "(no workspace links were declared)"
	if len(inspection.DeclaredTargets) > 0 {
		declared = strings.Join(inspection.DeclaredTargets, ", ")
	}
	valid := "(no valid declared files)"
	if len(inspection.Candidates) > 0 {
		paths := make([]string, 0, len(inspection.Candidates))
		for _, candidate := range inspection.Candidates {
			paths = append(paths, fmt.Sprintf("%s (%s)", candidate.Path, candidate.Extension))
		}
		valid = strings.Join(paths, ", ")
	}
	return fmt.Sprintf(`The previous reply did not deliver the required primary artifact. Correct it now.
Required format extension: %s.
Declared, missing, or invalid candidates: %s.
Valid non-matching candidates: %s.
Use the available tools to create a genuine, non-empty regular file in the required format at a visible workspace-relative path outside tmp/. Do not merely rename another format. Then deliver it with a markdown link of the form [filename](blowball://workspace/relative/path%s).`, expected, declared, valid, expected)
}

// artifactIntentGate holds only turn-local enforcement state. In particular,
// correctionUsed is a budget, not a new round loop or a reset of existing caps.
type artifactIntentGate struct {
	preference     ArtifactOutputPreference
	validator      ArtifactValidator
	required       bool
	correctionUsed bool
}

func (c *Confucius) callArtifactIntent(
	ctx context.Context,
	rootText string,
	liveMessages []Message,
) (bool, Usage, error) {
	intentCtx, cancel := context.WithTimeout(ctx, artifactIntentTimeout)
	defer cancel()
	intentCtx = sessionlog.WithPurpose(intentCtx, model.SessionLogPurposeArtifactIntent)

	currentRequest := ""
	for _, message := range slices.Backward(liveMessages) {
		if message.Role == "user" && message.RuntimeStatus == "" {
			currentRequest = message.Content
			break
		}
	}
	preference := ArtifactOutputPreferenceFromContext(ctx)
	req := LLMRequest{
		Model: c.turn.Model,
		Messages: []Message{
			{Role: "system", Content: "Classify whether the current request requires a final workspace document under the supplied Document Output Strategy. A selected output format alone never forces a file. Return only the requested JSON boolean."},
			{Role: "user", Content: fmt.Sprintf("%s\n\nSelected output format: %s (%s)\n\nCurrent user/live request:\n%s\n\nCurrent turn root assistant output:\n%s",
				prompt.DocumentOutputStrategy(), preference.Format, preference.Extension, currentRequest, rootText)},
		},
		MaxCompletionTokens: artifactIntentCompletionTokens,
		Thinking:            c.turn.Thinking,
		ReasoningEffort:     c.turn.ReasoningEffort,
		ResponseFormat:      json.RawMessage(artifactIntentResponseFormat),
	}
	var streamed strings.Builder
	resp, err := c.client.StreamChat(intentCtx, req, func(delta string) error {
		streamed.WriteString(delta)
		return nil
	}, nil)
	usage := resp.Usage
	if err != nil {
		return false, usage, err
	}
	content := resp.Content
	if content == "" {
		content = streamed.String()
	}
	var payload struct {
		NeedsArtifact *bool `json:"needs_artifact"`
	}
	if err := decodeStrictInteractionArgs(content, &payload); err != nil {
		return false, usage, fmt.Errorf("artifact intent: %w", err)
	}
	if payload.NeedsArtifact == nil {
		return false, usage, fmt.Errorf("artifact intent: needs_artifact is required")
	}
	return *payload.NeedsArtifact, usage, nil
}

// assistantTrackingHub observes only events accepted by the underlying hub and
// serializes observation with sends so collector boundaries match adapter order.
type assistantTrackingHub struct {
	inner     stream.EventHub
	mu        sync.Mutex
	collector stream.AssistantTextCollector
}

func newAssistantTrackingHub(inner stream.EventHub) *assistantTrackingHub {
	return &assistantTrackingHub{inner: inner}
}

func (h *assistantTrackingHub) Send(e stream.StreamEvent) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ok := h.inner.Send(e)
	if ok {
		h.collector.Observe(e)
	}
	return ok
}

func (h *assistantTrackingHub) SendCtx(ctx context.Context, e stream.StreamEvent) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	ok := h.inner.SendCtx(ctx, e)
	if ok {
		h.collector.Observe(e)
	}
	return ok
}

func (h *assistantTrackingHub) Text() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.collector.Text()
}

func logArtifactValidationSkipped(ctx context.Context, reason string, err error) {
	logger.FromContext(ctx).Warn("artifact format validation skipped; completing with existing behavior",
		zap.String("op", "agent.artifact_format"),
		zap.String("reason", reason),
		zap.Error(err))
}
