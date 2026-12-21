package handler

import (
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/service"
	"github.com/stretchr/testify/assert"
)

// noopHandler is a stand-in gin.HandlerFunc used to populate RouteDeps for
// route-set inspection without depending on any real handler.
func noopHandler(*gin.Context) {}

// stubRouteDeps returns a RouteDeps with every handler field set to a no-op so
// any partition can be registered purely for route-set inspection.
func stubRouteDeps() RouteDeps {
	noop := noopHandler
	return RouteDeps{
		AuthMW:                      noop,
		QueryTokenAuthMW:            noop,
		WorkspaceTokenDownload:      noop,
		Login:                       noop,
		SessionList:                 noop,
		SessionContentSearch:        noop,
		SessionCreate:               noop,
		SessionGet:                  noop,
		SessionContextUsage:         noop,
		SessionMessages:             noop,
		SubAgentRuns:                noop,
		SubAgentRunDetail:           noop,
		SendMessage:                 noop,
		TurnCancel:                  noop,
		TurnEvents:                  noop,
		SessionDelete:               noop,
		ScheduledTaskCreate:         noop,
		ScheduledTaskList:           noop,
		ScheduledTaskSearch:         noop,
		ScheduledTaskGet:            noop,
		ScheduledTaskUpdate:         noop,
		ScheduledTaskDelete:         noop,
		ScheduledTaskRuns:           noop,
		ScheduledResourceGet:        noop,
		ScheduledResourcePublish:    noop,
		ScheduledSessionList:        noop,
		ScheduledSessionSearch:      noop,
		ScheduledSessionGet:         noop,
		ScheduledSessionViewed:      noop,
		ScheduledSessionMessages:    noop,
		ScheduledSessionDelete:      noop,
		ScheduledSessionConvert:     noop,
		SessionUpdateTitle:          noop,
		WorkspaceList:               noop,
		WorkspaceUpload:             noop,
		WorkspaceSearch:             noop,
		WorkspaceDownload:           noop,
		WorkspaceContent:            noop,
		WorkspaceDelete:             noop,
		WorkspaceRename:             noop,
		WorkspaceOnlyOfficeConfig:   noop,
		WorkspaceOnlyOfficeCallback: noop,
		MCPTools:                    noop,
		SkillsList:                  noop,
		ModelsList:                  noop,
	}
}

// routeSet returns the sorted "METHOD path" strings registered on r. It is the
// shape used by the per-role partition assertions.
func routeSet(r *gin.Engine) []string {
	out := make([]string, 0, len(r.Routes()))
	for _, ri := range r.Routes() {
		out = append(out, ri.Method+" "+ri.Path)
	}
	sort.Strings(out)
	return out
}

// expectedAPIRoutes is the exact route set the api role registers
// (RegisterHealthz + RegisterAPIRoutes): health, auth, session CRUD, message
// history read, the queued-message list (session-message-queue), workspace
// file CRUD, the OnlyOffice save callback, skills, the model catalog list
// (per-request-model-selection), and the per-user LLM token management routes
// (user-llm-token). It must NOT contain the streaming message endpoint or the
// MCP tool list.
var expectedAPIRoutes = []string{
	"DELETE /api/v1/me/llm-token",
	"DELETE /api/v1/scheduled-tasks/:task_id",
	"DELETE /api/v1/scheduled-sessions/:session_id",
	"DELETE /api/v1/sessions/:session_id",
	"GET /api/v1/me/llm-token",
	"GET /api/v1/scheduled-tasks",
	"GET /api/v1/scheduled-tasks/search",
	"GET /api/v1/scheduled-tasks/:task_id",
	"GET /api/v1/scheduled-tasks/:task_id/runs",
	"GET /api/v1/scheduled-tasks/:task_id/resources",
	"GET /api/v1/scheduled-sessions",
	"GET /api/v1/scheduled-sessions/search",
	"GET /api/v1/scheduled-sessions/:session_id",
	"GET /api/v1/scheduled-sessions/:session_id/messages",
	"GET /api/v1/sessions",
	"GET /api/v1/sessions/search",
	"GET /api/v1/sessions/:session_id",
	"GET /api/v1/sessions/:session_id/attachments/:attachment_id/content",
	"GET /api/v1/sessions/:session_id/context-usage",
	"GET /api/v1/sessions/:session_id/messages",
	"GET /api/v1/sessions/:session_id/queue",
	"GET /api/v1/sessions/:session_id/subagents/:agent_instance_id/runs",
	"GET /api/v1/sessions/:session_id/subagents/:agent_instance_id/runs/:run_id",
	"GET /api/v1/skills",
	"GET /api/v1/models",
	"GET /api/v1/workspace/files",
	"GET /api/v1/workspace/files/*path",
	"GET /api/v1/workspace/search",
	"GET /api/v1/workspace/versions/:vid/content",
	"GET /api/v1/workspace/versions/resolve",
	"PATCH /api/v1/scheduled-tasks/:task_id",
	"PATCH /api/v1/sessions/:session_id",
	"POST /api/v1/attachments",
	"POST /api/v1/scheduled-tasks",
	"POST /api/v1/scheduled-tasks/:task_id/resources/publish",
	"POST /api/v1/scheduled-sessions/:session_id/convert",
	"POST /api/v1/auth/login",
	"POST /api/v1/sessions",
	"POST /api/v1/sessions/:session_id/attachments",
	"POST /api/v1/workspace/files/*path",
	"POST /api/v1/workspace/onlyoffice-callback",
	"POST /api/v1/workspace/upload",
	"PUT /api/v1/me/llm-token",
	"PUT /api/v1/scheduled-sessions/:session_id/viewed",
	"PUT /api/v1/workspace/files/*path",
	"DELETE /api/v1/workspace/files/*path",
	"GET /healthz",
}

// expectedAgentRoutes is the exact route set the agent role registers
// (RegisterHealthz + RegisterAgentRoutes): health, the streaming message
// endpoint, and the MCP tool list. It must NOT contain any CRUD route.
var expectedAgentRoutes = []string{
	"GET /healthz",
	"GET /api/v1/mcp/tools",
	"POST /api/v1/sessions/:session_id/messages",
	"POST /api/v1/sessions/:session_id/turns/:run_id/cancel",
	"GET /api/v1/sessions/:session_id/turns/:run_id/events",
	"POST /api/v1/scheduled-sessions/:session_id/runs/:run_id/cancel",
}

// TestRegisterAPIRoutes_ExactRouteSet asserts the api partition registers
// exactly the CRUD route set and nothing from the agent partition.
func TestRegisterAPIRoutes_ExactRouteSet(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHealthz(r)
	RegisterAPIRoutes(r, stubRouteDeps())

	got := routeSet(r)
	sort.Strings(expectedAPIRoutes)
	if !equalStringSlices(got, expectedAPIRoutes) {
		t.Errorf("api route set mismatch\ngot:  %v\nwant: %v", got, expectedAPIRoutes)
	}
}

// TestRegisterAgentRoutes_ExactRouteSet asserts the agent partition registers
// exactly the streaming + MCP route set and nothing from the CRUD partition.
func TestRegisterAgentRoutes_ExactRouteSet(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHealthz(r)
	RegisterAgentRoutes(r, stubRouteDeps())

	got := routeSet(r)
	sort.Strings(expectedAgentRoutes)
	if !equalStringSlices(got, expectedAgentRoutes) {
		t.Errorf("agent route set mismatch\ngot:  %v\nwant: %v", got, expectedAgentRoutes)
	}
}

// registerBoth mounts both route partitions plus healthz on one engine — the
// in-process test-harness shape. The production union RegisterRoutes was
// removed with the development monolith (split-service-configs); each service
// registers only its own partition.
func registerBoth(r *gin.Engine, deps RouteDeps) {
	RegisterHealthz(r)
	RegisterAPIRoutes(r, deps)
	RegisterAgentRoutes(r, deps)
}

// TestBothPartitionsOnOneEngineIsUnion asserts that mounting both partitions
// on one engine (the in-process test-harness shape; the production monolith
// union RegisterRoutes was removed by split-service-configs) yields the exact
// union of the two partitions plus a single health check.
func TestBothPartitionsOnOneEngineIsUnion(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerBoth(r, stubRouteDeps())

	want := append([]string{}, expectedAPIRoutes...)
	// Agent partition contributes its non-health routes (healthz already in
	// the API set): the streaming endpoint, the turn-lifecycle endpoints
	// (turn-detach-resume), and the MCP tool list.
	want = append(want,
		"GET /api/v1/mcp/tools",
		"POST /api/v1/sessions/:session_id/messages",
		"POST /api/v1/sessions/:session_id/turns/:run_id/cancel",
		"GET /api/v1/sessions/:session_id/turns/:run_id/events",
		"POST /api/v1/scheduled-sessions/:session_id/runs/:run_id/cancel")
	sort.Strings(want)

	got := routeSet(r)
	if !equalStringSlices(got, want) {
		t.Errorf("union route set mismatch\ngot:  %v\nwant: %v", got, want)
	}
}

// TestAPIPartition_StreamingAndMCPRoutesReturn404 drives the api-role engine
// with a real (no-op) handler set and asserts the agent-owned routes — the
// streaming endpoint (POST /sessions/:id/messages) and the MCP tool list
// (GET /mcp/tools) — are not served (404). Note GET /sessions/:id/messages
// (history read) IS an api route and is excluded from this assertion. This is
// the behavioral half of the fault-isolation requirement (the structural half
// is wireAPI never constructing the agent layer).
func TestAPIPartition_StreamingAndMCPRoutesReturn404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHealthz(r)
	RegisterAPIRoutes(r, stubRouteDeps())

	agentOnly := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/sessions/sess-1/messages"},
		{http.MethodGet, "/api/v1/mcp/tools"},
	}
	for _, tc := range agentOnly {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("api engine: %s %s = %d, want 404 (agent route must not be registered)", tc.method, tc.path, w.Code)
		}
	}
}

// TestAgentPartition_CRUDRoutesReturn404 drives the agent-role engine and
// asserts the session/workspace/skills CRUD routes are not served (404),
// proving the agent role carries no CRUD entry point.
func TestAgentPartition_CRUDRoutesReturn404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterHealthz(r)
	RegisterAgentRoutes(r, stubRouteDeps())

	targets := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/sessions"},
		{http.MethodPost, "/api/v1/sessions"},
		{http.MethodGet, "/api/v1/sessions/sess-1"},
		{http.MethodGet, "/api/v1/sessions/sess-1/context-usage"},
		{http.MethodGet, "/api/v1/sessions/sess-1/messages"},
		{http.MethodGet, "/api/v1/sessions/sess-1/subagents/inst-1/runs"},
		{http.MethodGet, "/api/v1/sessions/sess-1/subagents/inst-1/runs/run-1"},
		{http.MethodDelete, "/api/v1/sessions/sess-1"},
		{http.MethodPost, "/api/v1/scheduled-tasks"},
		{http.MethodGet, "/api/v1/scheduled-tasks"},
		{http.MethodGet, "/api/v1/scheduled-tasks/search"},
		{http.MethodGet, "/api/v1/scheduled-tasks/task-1"},
		{http.MethodPatch, "/api/v1/scheduled-tasks/task-1"},
		{http.MethodDelete, "/api/v1/scheduled-tasks/task-1"},
		{http.MethodGet, "/api/v1/scheduled-tasks/task-1/runs"},
		{http.MethodPost, "/api/v1/scheduled-sessions/ss-1/convert"},
		{http.MethodPut, "/api/v1/scheduled-sessions/ss-1/viewed"},
		{http.MethodGet, "/api/v1/scheduled-sessions/search"},
		{http.MethodPost, "/api/v1/scheduled-sessions/ss-1/messages"},
		{http.MethodPost, "/api/v1/scheduled-sessions/ss-1/runs"},
		{http.MethodPatch, "/api/v1/sessions/sess-1"},
		{http.MethodGet, "/api/v1/workspace/files"},
		{http.MethodGet, "/api/v1/workspace/search"},
		{http.MethodGet, "/api/v1/skills"},
		{http.MethodGet, "/api/v1/models"},
		{http.MethodGet, "/api/v1/me/llm-token"},
		{http.MethodPut, "/api/v1/me/llm-token"},
		{http.MethodDelete, "/api/v1/me/llm-token"},
	}
	for _, tc := range targets {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Errorf("agent engine: %s %s = %d, want 404 (route must not be registered)", tc.method, tc.path, w.Code)
		}
	}
}

func TestAPIPartition_ContextUsageRequiresAuth(t *testing.T) {
	mysql := &handlerFakeMySQL{}
	h := NewSessionHandler(service.NewSessionService(service.SessionDeps{MySQL: mysql}), nil, nil)
	deps := stubRouteDeps()
	deps.AuthMW = middleware.AuthMiddleware("context-usage-test-secret")
	deps.SessionContextUsage = h.GetContextUsage
	r := gin.New()
	RegisterAPIRoutes(r, deps)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/sessions/sess-1/context-usage", nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Zero(t, mysql.latestTurnUsageCalls)
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
