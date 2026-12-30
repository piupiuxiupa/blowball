package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lush/blowball/pkg/modelcatalog"
)

// ModelListHandler owns GET /api/v1/models (per-request-model-selection). It
// is pure config echo — no store, no agent dependency — so it lives in the
// api route partition next to the skills list.
type ModelListHandler struct {
	snapshot modelcatalog.Snapshot
}

// NewModelListHandler wires the fixed process startup snapshot. The handler is
// a synchronous memory echo: it never calls MySQL, Redis, or the model gateway.
func NewModelListHandler(snapshot modelcatalog.Snapshot) *ModelListHandler {
	return &ModelListHandler{snapshot: snapshot}
}

// modelEntry is one element of the GET /api/v1/models response array.
type modelEntry struct {
	Name                   string   `json:"name"`
	Display                string   `json:"display"`
	MaxContextTokens       int      `json:"max_context_tokens"`
	MaxCompletionTokens    int      `json:"max_completion_tokens"`
	Thinking               bool     `json:"thinking"`
	Vision                 bool     `json:"vision"`
	ReasoningEfforts       []string `json:"reasoning_efforts"`
	DefaultReasoningEffort *string  `json:"default_reasoning_effort"`
}

// List handles GET /api/v1/models. Returns 200 with the selectable model
// catalog, the default model name, and the deployment default reasoning
// effort. Each entry carries its own supported reasoning_efforts and effective
// default_reasoning_effort (null for non-thinking entries); a thinking flag
// identifies the wire family. Each entry also carries its max_completion_tokens
// output quota (per-model-completion-budget); the per-entry length_continue
// sub-block is deliberately NOT exposed (an operator-side continuation switch,
// not a user selection axis).
func (h *ModelListHandler) List(c *gin.Context) {
	models := make([]modelEntry, 0, len(h.snapshot.Entries))
	for _, e := range h.snapshot.Entries {
		efforts := append([]string{}, e.ReasoningEfforts...)
		var defaultEffort *string
		if e.DefaultReasoningEffort != nil {
			value := *e.DefaultReasoningEffort
			defaultEffort = &value
		}
		models = append(models, modelEntry{
			Name:                   e.Name,
			Display:                e.Display,
			MaxContextTokens:       e.MaxContextTokens,
			MaxCompletionTokens:    e.MaxCompletionTokens,
			Thinking:               e.Thinking,
			Vision:                 e.Vision,
			ReasoningEfforts:       efforts,
			DefaultReasoningEffort: defaultEffort,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"models":                   models,
		"default":                  h.snapshot.DefaultModel,
		"default_reasoning_effort": h.snapshot.DefaultReasoningEffort,
	})
}
