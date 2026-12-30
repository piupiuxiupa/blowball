package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
)

// driveModelsList registers GET /api/v1/models behind a no-op auth middleware
// (auth is enforced by the route group, not the handler) and drives it.
func driveModelsList(t *testing.T, h *ModelListHandler) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1")
	authed := v1.Group("/")
	authed.Use(func(c *gin.Context) { c.Next() })
	authed.GET("/models", h.List)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestModelListHandler_CatalogEcho(t *testing.T) {
	modelDefault := "high"
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "gpt-5", Display: "GPT 5", SortOrder: 0, MaxContextTokens: 400000, MaxCompletionTokens: 16384, Thinking: true,
			ReasoningEfforts: modelcatalog.AllReasoningEfforts(), DefaultReasoningEffort: &modelDefault,
			BaseURL: "https://list.models.test/v1", APIKey: "sk-model-list-secret", Protocol: modelcatalog.ProtocolResponses,
			LengthContinue: modelcatalog.LengthContinue{ExpandStep: 8192, MaxRetries: 2}},
		{Name: "glm-5.3", Display: "GLM 5.3", SortOrder: 10, MaxContextTokens: 200000, MaxCompletionTokens: 8192, Thinking: false, Vision: true},
	}, modelcatalog.Settings{DefaultModel: "gpt-5", DefaultReasoningEffort: "none", TitleModel: "title-only"})
	h := NewModelListHandler(snapshot)

	w := driveModelsList(t, h)
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Models               []modelEntry `json:"models"`
		Default              string       `json:"default"`
		DefaultReasoningEfft string       `json:"default_reasoning_effort"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Models, 2)
	high := "high"
	assert.Equal(t, modelEntry{Name: "gpt-5", Display: "GPT 5", MaxContextTokens: 400000, MaxCompletionTokens: 16384, Thinking: true, Vision: false,
		ReasoningEfforts: modelcatalog.AllReasoningEfforts(), DefaultReasoningEffort: &high}, body.Models[0])
	assert.Equal(t, modelEntry{Name: "glm-5.3", Display: "GLM 5.3", MaxContextTokens: 200000, MaxCompletionTokens: 8192, Thinking: false, Vision: true,
		ReasoningEfforts: []string{}, DefaultReasoningEffort: nil}, body.Models[1])
	assert.Equal(t, "gpt-5", body.Default)
	assert.Equal(t, "none", body.DefaultReasoningEfft, "top-level deployment default is preserved separately from model defaults")
	assert.NotContains(t, w.Body.String(), "length_continue")
	assert.NotContains(t, w.Body.String(), "expand_step")
	assert.NotContains(t, w.Body.String(), "title_model")
	assert.NotContains(t, w.Body.String(), "sort_order")
	assert.NotContains(t, w.Body.String(), "base_url")
	assert.NotContains(t, w.Body.String(), "api_key")
	assert.NotContains(t, w.Body.String(), "protocol")
	assert.NotContains(t, w.Body.String(), modelcatalog.ProtocolResponses)
	assert.NotContains(t, w.Body.String(), "https://list.models.test/v1")
	assert.NotContains(t, w.Body.String(), "sk-model-list-secret")
}

func TestModelListHandler_DefaultEffortNone(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "gpt-4o-mini", Display: "GPT 4o Mini", MaxContextTokens: 128000, MaxCompletionTokens: 8192},
	}, modelcatalog.Settings{})
	h := NewModelListHandler(snapshot)

	w := driveModelsList(t, h)
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Models               []modelEntry `json:"models"`
		Default              string       `json:"default"`
		DefaultReasoningEfft string       `json:"default_reasoning_effort"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Models, 1)
	assert.Equal(t, modelEntry{Name: "gpt-4o-mini", Display: "GPT 4o Mini", MaxContextTokens: 128000, MaxCompletionTokens: 8192,
		ReasoningEfforts: []string{}, DefaultReasoningEffort: nil}, body.Models[0])
	assert.Equal(t, "gpt-4o-mini", body.Default)
	assert.Equal(t, "none", body.DefaultReasoningEfft)
	assert.Contains(t, w.Body.String(), `"reasoning_efforts":[]`)
	assert.Contains(t, w.Body.String(), `"default_reasoning_effort":null`)
}

func TestModelListHandler_UnauthenticatedRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1")
	authed := v1.Group("/")
	authed.Use(func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": gin.H{"code": "UNAUTHORIZED"}})
	})
	h := NewModelListHandler(modelcatalog.Snapshot{})
	authed.GET("/models", h.List)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
