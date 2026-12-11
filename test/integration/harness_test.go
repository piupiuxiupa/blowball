// Package integration exercises the blowball backend end-to-end through the
// HTTP layer with no external dependencies: MySQL is replaced by an in-memory
// fake, Redis by miniredis, and the LLM by a scripted fake. The real FS store,
// real services, real handlers, real agent orchestrator, and real SSE writer
// are all on the critical path so these tests catch wiring regressions the
// unit tests in each package cannot.
package integration

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	cursorpkg "github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/jwt"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/memory"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/store/fs"
	mysqlstore "github.com/lush/blowball/pkg/store/mysql"
	redisstore "github.com/lush/blowball/pkg/store/redis"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/skill"
)

// registerAllRoutes mounts both route partitions plus the health check on one
// engine — the in-process test-harness shape. The production union
// handler.RegisterRoutes was removed with the development monolith
// (split-service-configs); each service registers only its own partition.
func registerAllRoutes(r *gin.Engine, deps handler.RouteDeps) {
	handler.RegisterHealthz(r)
	handler.RegisterAPIRoutes(r, deps)
	handler.RegisterAgentRoutes(r, deps)
}

const (
	integrationTestSecret = "integration-test-secret"
	defaultUserID         = "user-int"
	defaultSessionID      = "sess-int"
)

func init() {
	gin.SetMode(gin.TestMode)
	// Tests run with the no-op default logger; assign a Nop explicitly so any
	// earlier test that called logger.Init cannot leak a noisy JSON logger in.
	logger.SetDefault(logger.L())
}

// scriptedLLMResponse is one entry in a scriptedLLMClient's queue. The client
// pops these FIFO across StreamChat calls, emitting tokens via onToken before
// returning the aggregated response. err short-circuits StreamChat before any
// token is emitted, unless errAfterTokens is set, in which case the tokens are
// streamed first and err is returned afterwards (modelling a mid-stream
// provider failure such as a 429 that lands after partial content was sent).
type scriptedLLMResponse struct {
	tokens           []string
	reasoningTokens  []string
	reasoningContent string
	content          string
	finishReason     string
	toolCalls        []agent.ToolCall
	usage            agent.Usage
	err              error
	// errAfterTokens, when true together with err, streams tokens/reasoningTokens
	// via the callbacks first and then returns err — modelling a provider failure
	// that lands mid-stream after partial content was already emitted.
	errAfterTokens bool
	// tokenDelay is inserted before each content token so tests can interrupt
	// the stream mid-response.
	tokenDelay time.Duration
}

// scriptedTitleModel routes title-generation calls in the shared scripted
// client. It must match the TitleModel every test env wires into
// TitleService. Routing by model keeps scripts deterministic under
// title-generation-cadence: the send-time title call races the turn's own
// LLM calls, so a single FIFO queue could hand a turn a scripted title
// response (or vice versa) depending on goroutine scheduling.
const scriptedTitleModel = "title-model"

// scriptedLLMClient is a fake agent.LLMClient shared across the agent tree.
// Each StreamChat call pops the next prepared response; a panic surfaces if
// the queue runs dry, since that always indicates a test-authoring bug.
// Requests whose model is scriptedTitleModel (the async title generation)
// pop from the separate titleResponses queue instead — falling back to a
// canned response when a test did not script one, so the cadence's extra
// title calls never perturb the turn scripting. The client is
// concurrency-safe because parallel sub-agent dispatch hits the same client
// from multiple goroutines.
type scriptedLLMClient struct {
	mu             sync.Mutex
	responses      []scriptedLLMResponse
	titleResponses []scriptedLLMResponse
	calls          []agent.LLMRequest
	// followUpResponses scripts the end-of-turn follow-up pass and
	// followUpCalls records only those pass requests (see StreamChat).
	followUpResponses []scriptedLLMResponse
	followUpCalls     []agent.LLMRequest
}

func newScriptedLLMClient(responses ...scriptedLLMResponse) *scriptedLLMClient {
	return &scriptedLLMClient{responses: responses}
}

// withTitleResponses queues scripted responses consumed by title-generation
// calls only (see scriptedTitleModel). Returns the client for chaining at
// env construction.
func (c *scriptedLLMClient) withTitleResponses(resps ...scriptedLLMResponse) *scriptedLLMClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.titleResponses = append(c.titleResponses, resps...)
	return c
}

func (c *scriptedLLMClient) StreamChat(ctx context.Context, req agent.LLMRequest, onToken func(string) error, onReasoning func(string) error) (agent.LLMResponse, error) {
	c.mu.Lock()
	var resp scriptedLLMResponse
	followUpPass := false
	if isFollowUpPass(req) {
		// The end-of-turn follow-up pass is a separate channel, like title
		// generation: it is served from its own queue and is never recorded in
		// calls. A test that scripted nothing sees a model that offered no
		// suggestions, and call-count assertions keep describing the main loop.
		followUpPass = true
		c.followUpCalls = append(c.followUpCalls, req)
		resp = scriptedLLMResponse{finishReason: "stop"}
		if len(c.followUpResponses) > 0 {
			resp = c.followUpResponses[0]
			c.followUpResponses = c.followUpResponses[1:]
		}
	} else if req.Model == scriptedTitleModel {
		if len(c.titleResponses) > 0 {
			resp = c.titleResponses[0]
			c.titleResponses = c.titleResponses[1:]
		} else {
			resp = scriptedLLMResponse{content: "Scripted Title", finishReason: "stop"}
		}
	} else {
		if len(c.responses) == 0 {
			c.mu.Unlock()
			panic("scriptedLLMClient: responses queue exhausted; test scripted too few LLM rounds")
		}
		resp = c.responses[0]
		c.responses = c.responses[1:]
	}
	if !followUpPass {
		c.calls = append(c.calls, req)
	}
	c.mu.Unlock()

	if resp.err != nil && !resp.errAfterTokens {
		// Mirror the real client's failure shape: the response carries what
		// the (partial) stream produced — including usage — so round-retry
		// tests can assert real-spend accounting on failed attempts.
		return agent.LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, resp.err
	}

	for _, tok := range resp.reasoningTokens {
		if err := ctx.Err(); err != nil {
			return agent.LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
		}
		if onReasoning != nil {
			if err := onReasoning(tok); err != nil {
				return agent.LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
			}
		}
	}

	for _, tok := range resp.tokens {
		if err := ctx.Err(); err != nil {
			return agent.LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
		}
		if resp.tokenDelay > 0 {
			time.Sleep(resp.tokenDelay)
		}
		if onToken != nil {
			if err := onToken(tok); err != nil {
				return agent.LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
			}
		}
	}
	// errAfterTokens: the partial stream has been emitted; now surface the
	// modelled provider failure so the orchestrator takes its error path.
	if resp.err != nil {
		return agent.LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, resp.err
	}
	return agent.LLMResponse{
		FinishReason:     resp.finishReason,
		Content:          resp.content,
		ReasoningContent: resp.reasoningContent,
		ToolCalls:        resp.toolCalls,
		Usage:            resp.usage,
	}, nil
}

// isFollowUpPass reports whether req is the end-of-turn follow-up pass: the
// only request that offers suggest_follow_ups.
func isFollowUpPass(req agent.LLMRequest) bool {
	return strings.Contains(string(req.Tools), agent.SuggestFollowUpsTool)
}

// withFollowUpResponses queues scripted responses consumed only by the
// end-of-turn follow-up pass. Returns the client for chaining.
func (c *scriptedLLMClient) withFollowUpResponses(resps ...scriptedLLMResponse) *scriptedLLMClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.followUpResponses = append(c.followUpResponses, resps...)
	return c
}

// followUpRequests returns every follow-up pass request observed so far.
func (c *scriptedLLMClient) followUpRequests() []agent.LLMRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]agent.LLMRequest(nil), c.followUpCalls...)
}

// callCount returns the total number of StreamChat invocations observed.
func (c *scriptedLLMClient) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// requests returns a snapshot of every LLMRequest observed by StreamChat.
func (c *scriptedLLMClient) requests() []agent.LLMRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]agent.LLMRequest, len(c.calls))
	copy(out, c.calls)
	return out
}

// turnRequests is requests() minus the title-generation calls (the send-time
// title round races the turn; tests asserting the turn's exact call sequence
// want it excluded).
func (c *scriptedLLMClient) turnRequests() []agent.LLMRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []agent.LLMRequest
	for _, r := range c.calls {
		if r.Model != scriptedTitleModel {
			out = append(out, r)
		}
	}
	return out
}

// memoryMySQL is an in-memory service.MySQLStore. It records messages by
// session and supports the same GetSessionByID / ListMessages calls the real
// sqlx-backed store does, so integration tests can verify the third
// persistence tier without spinning up MySQL.
type memoryMySQL struct {
	mu        sync.Mutex
	sessions  map[string]*model.Session
	titles    map[string]model.Title
	messages  map[string][]model.Message
	toolCalls map[string][]model.ToolCall
	// attachments is the image-attachment registry (add-image-attachments);
	// deletedAttachments mirrors the session-delete archive step.
	attachments        map[string]model.Attachment
	deletedAttachments map[string]model.Attachment
	nextID             int64

	// insertAttempts counts every row handed to AppendMessages including the
	// ones INSERT IGNORE would drop (duplicate client_msg_id).
	insertAttempts int

	// turnUsages records every TurnUsage row handed to SaveTurnUsage, keyed by
	// session_id, so integration tests can assert per-turn cost persistence and
	// the session-deletion cascade (DeleteSession clears the slice).
	turnUsages       map[string][]model.TurnUsage
	saveTurnUsageErr error

	// Archive mirrors, populated by DeleteSession so integration tests can
	// assert the source rows landed in the *_deleted tier alongside the purge.
	deletedSessions map[string]model.Session
	deletedTitles   map[string]model.Title
	deletedMessages map[string][]model.Message
	deletionIDs     map[string]string // sessionID -> deletion_id of its delete

	// Compaction storage (context-compaction capability): the append-only
	// record list per session (latest-wins stitching reads the last entry)
	// and the set of sessions whose context_compacted flag was set.
	compactions       map[string][]model.ContextCompaction
	compacted         map[string]bool
	subagentInstances map[string]model.SubAgentInstance
	subagentRuns      map[string][]model.SubAgentRun
}

func newMemoryMySQL() *memoryMySQL {
	return &memoryMySQL{
		sessions:           map[string]*model.Session{},
		titles:             map[string]model.Title{},
		messages:           map[string][]model.Message{},
		turnUsages:         map[string][]model.TurnUsage{},
		deletedSessions:    map[string]model.Session{},
		deletedTitles:      map[string]model.Title{},
		deletedMessages:    map[string][]model.Message{},
		deletedAttachments: map[string]model.Attachment{},
		deletionIDs:        map[string]string{},
		compactions:        map[string][]model.ContextCompaction{},
		compacted:          map[string]bool{},
		subagentInstances:  map[string]model.SubAgentInstance{},
		subagentRuns:       map[string][]model.SubAgentRun{},
		attachments:        map[string]model.Attachment{},
	}
}

func (m *memoryMySQL) CreateSession(_ context.Context, sess model.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[sess.SessionID]; ok {
		return fmt.Errorf("memoryMySQL: duplicate session %q", sess.SessionID)
	}
	cp := sess
	m.sessions[sess.SessionID] = &cp
	return nil
}

func (m *memoryMySQL) GetSessionByID(_ context.Context, sessionID string) (*model.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[sessionID]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, nil
}

func (m *memoryMySQL) DeleteSession(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Idempotent: a missing session archives nothing and purges nothing,
	// mirroring the real store's behaviour.
	sess, ok := m.sessions[sessionID]
	if !ok {
		return nil
	}
	m.deletionIDs[sessionID] = uuid.NewString()
	// Snapshot verbatim into the archive mirrors.
	m.deletedSessions[sessionID] = *sess
	if t, ok := m.titles[sessionID]; ok {
		m.deletedTitles[sessionID] = t
	}
	if msgs, ok := m.messages[sessionID]; ok {
		cp := make([]model.Message, len(msgs))
		copy(cp, msgs)
		m.deletedMessages[sessionID] = cp
	}
	for id, a := range m.attachments {
		if a.SessionID != nil && *a.SessionID == sessionID {
			m.deletedAttachments[id] = a
			delete(m.attachments, id)
		}
	}
	// Purge the live rows (mirrors the source tables' ON DELETE CASCADE).
	delete(m.sessions, sessionID)
	delete(m.titles, sessionID)
	delete(m.messages, sessionID)
	// turn_usage cascades with the session delete via its FK ON DELETE CASCADE
	// (migration 010); mirror that here so integration tests can assert it.
	delete(m.turnUsages, sessionID)
	// context_compactions cascades the same way (migration 013).
	delete(m.compactions, sessionID)
	delete(m.compacted, sessionID)
	delete(m.subagentInstances, sessionID)
	delete(m.subagentRuns, sessionID)
	return nil
}

func (m *memoryMySQL) InsertAttachment(_ context.Context, a model.Attachment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.attachments[a.ID] = a
	return nil
}

func (m *memoryMySQL) GetAttachment(_ context.Context, id, userID, sessionID string) (*model.Attachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.attachments[id]; ok && a.UserID == userID && a.SessionID != nil && *a.SessionID == sessionID {
		cp := a
		return &cp, nil
	}
	return nil, nil
}

func (m *memoryMySQL) CountStagedAttachments(_ context.Context, userID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, a := range m.attachments {
		if a.UserID == userID && a.SessionID == nil {
			n++
		}
	}
	return n, nil
}

func (m *memoryMySQL) InsertStagedAttachment(_ context.Context, a model.Attachment, limit int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit > 0 {
		n := 0
		for _, row := range m.attachments {
			if row.UserID == a.UserID && row.SessionID == nil {
				n++
			}
		}
		if n >= limit {
			return false, nil
		}
	}
	m.attachments[a.ID] = a
	return true, nil
}

func (m *memoryMySQL) DeleteStagedAttachment(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	row, ok := m.attachments[id]
	if !ok || row.SessionID != nil {
		return false, nil
	}
	delete(m.attachments, id)
	return true, nil
}

func (m *memoryMySQL) GetAttachmentByUser(_ context.Context, id, userID string) (*model.Attachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.attachments[id]; ok && a.UserID == userID {
		cp := a
		return &cp, nil
	}
	return nil, nil
}

func (m *memoryMySQL) ClaimAttachment(_ context.Context, id, userID, sessionID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.attachments[id]
	if !ok || a.UserID != userID || a.SessionID != nil {
		return false, nil
	}
	a.SessionID = &sessionID
	m.attachments[id] = a
	return true, nil
}

func (m *memoryMySQL) UnclaimAttachment(_ context.Context, id, userID, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.attachments[id]
	if !ok || a.UserID != userID || a.SessionID == nil || *a.SessionID != sessionID {
		return nil
	}
	a.SessionID = nil
	m.attachments[id] = a
	return nil
}

func (m *memoryMySQL) UpdateSessionTime(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[sessionID]; ok {
		s.UpdateTime = time.Now().UTC()
	}
	return nil
}

// UpdateSessionTurnSelection stores the session's turn-selection mirror. Like
// the real UPDATE it neither touches update_time nor fails for a missing row,
// and it maps an unspecified (empty) value to NULL.
func (m *memoryMySQL) UpdateSessionTurnSelection(_ context.Context, sessionID string, sel model.TurnSelection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		return nil
	}
	sess.LastModel = nullableMirrorValue(sel.Model)
	sess.LastReasoningEffort = nullableMirrorValue(sel.ReasoningEffort)
	sess.LastOutputFormat = nullableMirrorValue(sel.OutputFormat)
	return nil
}

func nullableMirrorValue(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (m *memoryMySQL) SearchSessionContent(_ context.Context, _ string, _ model.SessionContentSearchParams) ([]model.SessionContentSearchResult, string, error) {
	return []model.SessionContentSearchResult{}, "", nil
}

func (m *memoryMySQL) ListSessionsWithTitle(_ context.Context, userID string, filter model.HistoryListFilter) ([]mysqlstore.SessionWithTitle, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]mysqlstore.SessionWithTitle, 0)
	for _, s := range m.sessions {
		if s.UserID != userID {
			continue
		}
		selectedTime := s.UpdateTime
		if filter.TimeField == "create_time" {
			selectedTime = s.CreateTime
		}
		if filter.StartTime != nil && selectedTime.Before(*filter.StartTime) {
			continue
		}
		if filter.EndTime != nil && !selectedTime.Before(*filter.EndTime) {
			continue
		}
		row := mysqlstore.SessionWithTitle{
			SessionID:  s.SessionID,
			UserID:     s.UserID,
			TraceID:    s.TraceID,
			UpdateTime: s.UpdateTime,
			CreateTime: s.CreateTime,
		}
		if t, ok := m.titles[s.SessionID]; ok {
			row.Title = t.Title
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b mysqlstore.SessionWithTitle) int {
		aTime, bTime := a.UpdateTime, b.UpdateTime
		if filter.TimeField == "create_time" {
			aTime, bTime = a.CreateTime, b.CreateTime
		}
		if byTime := bTime.Compare(aTime); byTime != 0 {
			return byTime
		}
		return cmp.Compare(b.SessionID, a.SessionID)
	})
	count := int64(len(out))
	limit := filter.Limit
	if limit < 1 {
		limit = 20
	}
	limit = min(limit, 100)
	offset := max(filter.Offset, 0)
	start := min(offset, len(out))
	end := min(start+limit, len(out))
	return out[start:end], count, nil
}

// UpsertTitle mirrors the AI upsert's SQL manual-guard (title-generation-
// cadence): a pre-existing is_manual = TRUE row is left untouched — title,
// trace_id and is_manual all keep their values. Non-manual rows are inserted
// or overwritten as before.
func (m *memoryMySQL) UpsertTitle(_ context.Context, t model.Title) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.titles[t.SessionID]; ok && cur.IsManual {
		return nil
	}
	m.titles[t.SessionID] = t
	return nil
}

func (m *memoryMySQL) UpsertTitleManual(_ context.Context, t model.Title) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.titles[t.SessionID] = t
	return nil
}

func (m *memoryMySQL) GetTitle(_ context.Context, sessionID string) (*model.Title, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.titles[sessionID]; ok {
		cp := t
		return &cp, nil
	}
	return nil, nil
}

func (m *memoryMySQL) AppendMessage(_ context.Context, msg model.Message) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	msg.ID = m.nextID
	msg.UpdateTime = time.Now().UTC()
	m.messages[msg.SessionID] = append(m.messages[msg.SessionID], msg)
	return msg.ID, nil
}

// AppendMessages mirrors the real store's INSERT IGNORE on the UNIQUE
// client_msg_id: a redelivered record (drain running after a partial flush,
// crash-recovery replay) counts as an attempt but lands no second row. The
// attempts counter lets tests assert idempotency explicitly.
func (m *memoryMySQL) AppendMessages(_ context.Context, msgs []model.Message) ([]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.insertAttempts += len(msgs)
	known := make(map[string]struct{}, len(m.messages))
	for sid := range m.messages {
		for _, r := range m.messages[sid] {
			if r.ClientMsgID != "" {
				known[r.ClientMsgID] = struct{}{}
			}
		}
	}
	ids := make([]int64, 0, len(msgs))
	for i := range msgs {
		if msgs[i].ClientMsgID != "" {
			if _, dup := known[msgs[i].ClientMsgID]; dup {
				continue
			}
			known[msgs[i].ClientMsgID] = struct{}{}
		}
		m.nextID++
		msgs[i].ID = m.nextID
		msgs[i].UpdateTime = time.Now().UTC()
		m.messages[msgs[i].SessionID] = append(m.messages[msgs[i].SessionID], msgs[i])
		ids = append(ids, msgs[i].ID)
	}
	return ids, nil
}

// AppendFinalBatch mirrors the real store's cross-table transaction: messages
// land with the same client_msg_id dedup as AppendMessages; tool_calls land
// with INSERT IGNORE semantics on (session_id, tool_call_id).
func (m *memoryMySQL) AppendFinalBatch(ctx context.Context, msgs []model.Message, calls []model.ToolCall) error {
	if _, err := m.AppendMessages(ctx, msgs); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.toolCalls == nil {
		m.toolCalls = make(map[string][]model.ToolCall)
	}
	known := make(map[string]struct{})
	for sid := range m.toolCalls {
		for _, c := range m.toolCalls[sid] {
			known[c.SessionID+""+c.ToolCallID] = struct{}{}
		}
	}
	for _, c := range calls {
		k := c.SessionID + "" + c.ToolCallID
		if _, dup := known[k]; dup {
			continue
		}
		known[k] = struct{}{}
		m.toolCalls[c.SessionID] = append(m.toolCalls[c.SessionID], c)
	}
	return nil
}

// ListToolCalls returns the session's tool interactions in insertion order.
func (m *memoryMySQL) ListToolCalls(_ context.Context, sessionID string) ([]model.ToolCall, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.ToolCall, len(m.toolCalls[sessionID]))
	copy(out, m.toolCalls[sessionID])
	return out, nil
}

func (m *memoryMySQL) ListMessages(_ context.Context, sessionID string) ([]model.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.Message, len(m.messages[sessionID]))
	copy(out, m.messages[sessionID])
	return out, nil
}

func (m *memoryMySQL) AppendSubAgentRun(_ context.Context, instance model.SubAgentInstance, run model.SubAgentRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := instance.SessionID + "\x00" + instance.AgentInstanceID
	current, ok := m.subagentInstances[key]
	if !ok {
		if run.PreviousRunID != "" {
			return model.ErrSubAgentChainConflict
		}
		instance.LatestRunID = run.RunID
		m.subagentInstances[key] = instance
		m.subagentRuns[key] = append(m.subagentRuns[key], run)
		return nil
	}
	if current.LatestRunID != run.RunID && current.LatestRunID != run.PreviousRunID {
		return model.ErrSubAgentChainConflict
	}
	for i := range m.subagentRuns[key] {
		if m.subagentRuns[key][i].RunID == run.RunID {
			m.subagentRuns[key][i] = run
			instance.LatestRunID = run.RunID
			m.subagentInstances[key] = instance
			return nil
		}
	}
	instance.LatestRunID = run.RunID
	m.subagentInstances[key] = instance
	m.subagentRuns[key] = append(m.subagentRuns[key], run)
	return nil
}

func (m *memoryMySQL) GetSubAgentInstance(_ context.Context, sessionID, instanceID string) (model.SubAgentInstance, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := sessionID + "\x00" + instanceID
	instance, ok := m.subagentInstances[key]
	return instance, ok, nil
}

func (m *memoryMySQL) ListSubAgentRuns(_ context.Context, sessionID, instanceID string) ([]model.SubAgentRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]model.SubAgentRun(nil), m.subagentRuns[sessionID+"\x00"+instanceID]...), nil
}

func (m *memoryMySQL) ListSubAgentChildRuns(_ context.Context, sessionID, parentInstanceID string) ([]model.SubAgentRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.SubAgentRun
	for key, runs := range m.subagentRuns {
		if !strings.HasPrefix(key, sessionID+"\x00") {
			continue
		}
		for _, run := range runs {
			if run.ParentInstanceID == parentInstanceID {
				out = append(out, run)
			}
		}
	}
	if out == nil {
		out = []model.SubAgentRun{}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RunNo != out[j].RunNo {
			return out[i].RunNo < out[j].RunNo
		}
		return out[i].AgentInstanceID < out[j].AgentInstanceID
	})
	return out, nil
}

func (m *memoryMySQL) GetSubAgentRun(_ context.Context, sessionID, instanceID, runID string) (model.SubAgentRun, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, run := range m.subagentRuns[sessionID+"\x00"+instanceID] {
		if run.RunID == runID {
			return run, true, nil
		}
	}
	return model.SubAgentRun{}, false, nil
}

func (m *memoryMySQL) GetSubAgentHistory(_ context.Context, sessionID, instanceID string) (model.SubAgentHistory, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := sessionID + "\x00" + instanceID
	instance, ok := m.subagentInstances[key]
	if !ok {
		return model.SubAgentHistory{}, false, nil
	}
	return model.SubAgentHistory{
		Instance: instance,
		Runs:     append([]model.SubAgentRun(nil), m.subagentRuns[key]...),
	}, true, nil
}

func (m *memoryMySQL) ListMessagesPaged(_ context.Context, sessionID, cursorStr string, pageSize int, order, subagentContent string) ([]model.Message, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := make([]model.Message, len(m.messages[sessionID]))
	copy(rows, m.messages[sessionID])

	if subagentContent == model.SubagentContentPlaceholder {
		// Mirror the production placeholder filter (see subagentPlaceholderFilter
		// in internal/store/mysql/message.go), applied BEFORE cursor/limit
		// pagination: keep rows with no dynamic instance identity; for
		// instance-attributed rows keep only the lifecycle markers; drop the
		// parent's spawn tool_result rows whose tool_call_id matches a
		// subagent_runs.run_id of this session (the parent tool_call row stays).
		runIDs := make(map[string]struct{})
		for key, runs := range m.subagentRuns {
			if !strings.HasPrefix(key, sessionID+"\x00") {
				continue
			}
			for _, run := range runs {
				runIDs[run.RunID] = struct{}{}
			}
		}
		kept := rows[:0]
		for _, msg := range rows {
			if msg.AgentInstanceID != "" &&
				msg.ToolCallID == "" &&
				msg.EventType != model.EventTypeAgentStart &&
				msg.EventType != model.EventTypeAgentEnd &&
				msg.EventType != model.EventTypeAgentError {
				continue
			}
			if msg.AgentInstanceID == "" && msg.EventType == model.EventTypeToolResult && len(runIDs) > 0 {
				var payload struct {
					ToolCallID string `json:"tool_call_id"`
				}
				if err := json.Unmarshal([]byte(msg.Content), &payload); err == nil {
					if _, dup := runIDs[payload.ToolCallID]; dup {
						continue
					}
				}
			}
			kept = append(kept, msg)
		}
		rows = kept
	}

	less := func(i, j int) bool {
		if rows[i].MsgTime.Equal(rows[j].MsgTime) {
			if rows[i].MsgIndex == rows[j].MsgIndex {
				return rows[i].ID < rows[j].ID
			}
			return rows[i].MsgIndex < rows[j].MsgIndex
		}
		return rows[i].MsgTime.Before(rows[j].MsgTime)
	}
	for i := 0; i < len(rows); i++ {
		for j := i + 1; j < len(rows); j++ {
			if !less(i, j) {
				rows[i], rows[j] = rows[j], rows[i]
			}
		}
	}
	if order == "desc" {
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
	}

	if pageSize < 1 {
		pageSize = 1
	}
	if pageSize > 200 {
		pageSize = 200
	}

	start := 0
	if cursorStr != "" {
		for i, msg := range rows {
			enc, err := cursorpkg.Encode(cursorpkg.Cursor{MsgTime: msg.MsgTime, MsgIndex: msg.MsgIndex, ID: msg.ID})
			if err != nil {
				return nil, "", err
			}
			if enc == cursorStr {
				start = i + 1
				break
			}
		}
	}
	end := min(start+pageSize, len(rows))
	page := rows[start:end]
	if len(page) == 0 {
		return page, "", nil
	}
	if end >= len(rows) {
		return page, "", nil
	}
	last := page[len(page)-1]
	next, err := cursorpkg.Encode(cursorpkg.Cursor{MsgTime: last.MsgTime, MsgIndex: last.MsgIndex, ID: last.ID})
	if err != nil {
		return nil, "", err
	}
	return page, next, nil
}

// messagesFor returns the recorded messages for sessionID. Test helper.
func (m *memoryMySQL) toolCallsFor(sessionID string) []model.ToolCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.ToolCall, len(m.toolCalls[sessionID]))
	copy(out, m.toolCalls[sessionID])
	return out
}

func (m *memoryMySQL) messagesFor(sessionID string) []model.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.Message, len(m.messages[sessionID]))
	copy(out, m.messages[sessionID])
	return out
}

// snapshotSubAgentInstances returns the instances persisted for sessionID.
// Test helper (unique-subagent-message-placeholders e2e).
func (m *memoryMySQL) snapshotSubAgentInstances(sessionID string) []model.SubAgentInstance {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []model.SubAgentInstance
	for key, inst := range m.subagentInstances {
		if strings.HasPrefix(key, sessionID+"\x00") {
			out = append(out, inst)
		}
	}
	return out
}

// snapshotSubAgentRuns returns the runs persisted for sessionID keyed by
// run_id (the parent spawn tool_call id). Test helper
// (unique-subagent-message-placeholders e2e).
func (m *memoryMySQL) snapshotSubAgentRuns(sessionID string) map[string]model.SubAgentRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]model.SubAgentRun{}
	for key, runs := range m.subagentRuns {
		if !strings.HasPrefix(key, sessionID+"\x00") {
			continue
		}
		for _, run := range runs {
			out[run.RunID] = run
		}
	}
	return out
}

// SaveTurnUsage records the per-turn usage row, mirroring the real store. It
// honors saveTurnUsageErr so tests can simulate a usage-write failure to
// verify the "messages win" isolation.
func (m *memoryMySQL) SaveTurnUsage(_ context.Context, tu model.TurnUsage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveTurnUsageErr != nil {
		return m.saveTurnUsageErr
	}
	m.nextID++
	tu.ID = m.nextID
	tu.CreatedAt = time.Now().UTC()
	m.turnUsages[tu.SessionID] = append(m.turnUsages[tu.SessionID], tu)
	return nil
}

func (m *memoryMySQL) LatestTurnUsage(_ context.Context, sessionID string) (*model.TurnUsage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.turnUsages[sessionID]
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[len(rows)-1]
	return &row, nil
}

// turnUsagesFor returns the recorded turn_usage rows for sessionID. Test helper.
func (m *memoryMySQL) turnUsagesFor(sessionID string) []model.TurnUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.TurnUsage, len(m.turnUsages[sessionID]))
	copy(out, m.turnUsages[sessionID])
	return out
}

// Compaction-storage members (context-compaction capability). Append-only per
// session; LatestCompaction returns the newest entry (latest-wins).
func (m *memoryMySQL) InsertCompaction(_ context.Context, rec model.ContextCompaction) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	rec.ID = m.nextID
	m.compactions[rec.SessionID] = append(m.compactions[rec.SessionID], rec)
	return nil
}

func (m *memoryMySQL) LatestCompaction(_ context.Context, sessionID string) (*model.ContextCompaction, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.compactions[sessionID]
	if len(rows) == 0 {
		return nil, nil
	}
	cp := rows[len(rows)-1]
	return &cp, nil
}

func (m *memoryMySQL) UpdateSessionCompacted(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[sessionID]; ok {
		s.ContextCompacted = true
	}
	m.compacted[sessionID] = true
	return nil
}

func (m *memoryMySQL) LatestContextTokens(_ context.Context, sessionID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := m.turnUsages[sessionID]
	if len(rows) == 0 {
		return 0, nil
	}
	return rows[len(rows)-1].ContextTokens, nil
}

// compactionsFor returns the recorded compaction records for sessionID. Test helper.
func (m *memoryMySQL) compactionsFor(sessionID string) []model.ContextCompaction {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]model.ContextCompaction, len(m.compactions[sessionID]))
	copy(out, m.compactions[sessionID])
	return out
}

// isCompacted reports whether UpdateSessionCompacted fired for sessionID. Test helper.
func (m *memoryMySQL) isCompacted(sessionID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.compacted[sessionID]
}

// testEnv is the wired-up integration harness: real handlers + real services
// + real agent orchestrator backed by a scripted LLM, real FS, real Redis
// (miniredis), and an in-memory MySQL fake.
type testEnv struct {
	t         *testing.T
	engine    *gin.Engine
	dataDir   string
	fsSvc     *fs.Store
	redisSvc  *redisstore.Store
	miniRedis *miniredis.Miniredis
	mysqlFake *memoryMySQL
	llm       agent.LLMClient
	sessSvc   *service.SessionService
	msgSvc    *service.MessageService
	// streamH / turnRunH / sessH are exposed for queue-feature tests
	// (session-message-queue) that flip the streaming handler's queue mode
	// and the session handler's queued-count markers after construction.
	streamH  *handler.MessageStreamHandler
	turnRunH *handler.TurnRunHandler
	sessH    *handler.SessionHandler
}

// waitForPersistedTurn waits until the session holds at least min message
// rows in the (fake) MySQL tier. Post refactor-message-storage the terminal
// batch is a synchronous transactional write that completes before the HTTP
// call returns, so this is a short backstop, not a flusher wait.
func (e *testEnv) waitForPersistedTurn(t *testing.T, sessionID string, min int) {
	t.Helper()
	waitForQueuedTurn(t, e.redisSvc, e.mysqlFake, sessionID, min)
}

// waitForQueuedTurn is waitForPersistedTurn for local harnesses that are not
// built around a testEnv but share the same store pair.
func waitForQueuedTurn(t *testing.T, redisSvc *redisstore.Store, mysqlFake *memoryMySQL, sessionID string, min int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rows, err := mysqlFake.ListMessages(context.Background(), sessionID)
		if err == nil && len(rows) >= min {
			return
		}
		if time.Now().After(deadline) {
			require.FailNow(t, "rows not durable in time",
				fmt.Sprintf("expected %d durable rows in MySQL, got %d (err=%v)", min, len(rows), err))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// agentConfig builds the per-agent config used by the orchestrator. Chongzhi
// is granted the Xizhi file tools so file_ops_test can drive a real
// xizhi_write_file invocation; Confucius carries no plain tools (it dispatches
// via the synthetic invoke_* entries the orchestrator injects automatically).
func agentConfig() config.AgentsConfig {
	return config.AgentsConfig{
		Confucius: config.AgentConfig{
			Name:         stream.AgentConfucius,
			SystemPrompt: "you are confucius",
			Tools:        []string{},
		},
		Subagent: config.SubAgentConfig{
			AgentConfig: config.AgentConfig{
				Name:         stream.AgentChongzhi,
				SystemPrompt: "you are chongzhi",
				Tools:        []string{"xizhi_write_file", "xizhi_read_file", "xizhi_modify_file"},
			},
			MaxDepth:         1,
			MaxConcurrent:    4,
			MaxTotalPerTurn:  12,
			MaxSnapshotBytes: 1 << 20,
		},
	}
}

// newTestEnv wires the full handler stack against in-process fakes. The
// returned engine has every /api/v1 route mounted with real auth middleware
// gated by integrationTestSecret; use authToken() to mint a Bearer token the
// middleware will accept. llm may be a *scriptedLLMClient or any wrapper that
// satisfies agent.LLMClient (e.g. the parallel test's trackingLLMClient).
//
// The returned engine wires goleak verification through t.Cleanup, registered
// BEFORE the miniredis cleanup so the LIFO cleanup order drains miniredis
// (and the redis client) first and only then samples for leaked goroutines.
func newTestEnv(t *testing.T, llm agent.LLMClient) *testEnv {
	return newTestEnvWithAgents(t, llm, agentConfig())
}

func newTestEnvWithAgents(t *testing.T, llm agent.LLMClient, agents config.AgentsConfig) *testEnv {
	t.Helper()

	// Register goleak FIRST so it runs LAST in the LIFO cleanup chain — after
	// the miniredis and redis.client goroutines have exited.
	t.Cleanup(func() { goleak.VerifyNone(t) })

	dataDir := t.TempDir()

	fsSvc, err := fs.New(dataDir)
	require.NoError(t, err)

	mr := miniredis.RunT(t)
	// Use the production constructor — it pings miniredis exactly like a real
	// server and the connection succeeds, exercising the same bootstrap path
	// main.go uses.
	redisSvc, err := redisstore.New(mr.Addr(), "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisSvc.Close() })

	mysqlFake := newMemoryMySQL()
	// Seed a session for the default user so legacy message-flow tests can
	// continue posting to the fixed defaultSessionID without first calling
	// POST /sessions.
	require.NoError(t, mysqlFake.CreateSession(context.Background(), model.Session{
		SessionID: defaultSessionID,
		UserID:    defaultUserID,
		TraceID:   "seed-trace",
	}))

	deps := service.SessionDeps{
		MySQL: mysqlFake,
		Redis: redisSvc,
		FS:    fsSvc,
		// Drain hook retired with the ingest queue (refactor-message-storage).
	}
	sessSvc := service.NewSessionService(deps).WithAttachmentDir(fsSvc.UserAttachmentDir)
	msgSvc := service.NewMessageService(deps, sessSvc.SaveMessage)
	// TitleService is given the same scripted LLM; for these tests we never
	// script a title round so it falls back to the first-20-chars heuristic.
	snapshot := testCatalogSnapshot(t)
	titleSvc := service.NewTitleService(llm, mysqlFake, snapshot.TitleModel)
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		JWT:    config.JWTConfig{Secret: integrationTestSecret, Expire: "1h"},
		Agents: agents,
	}
	baseReg := tool.NewRegistry()
	orch, err := agent.NewOrchestrator(llm, cfg, baseReg, nil, skill.NewLoader("", nil), nil, mysqlFake)
	require.NoError(t, err)
	orch.WithModelCatalog(snapshot)

	sessH := handler.NewSessionHandler(sessSvc, titleSvc, redisSvc.RunStore())
	runMgr := run.NewManager(redisSvc.RunStore(), run.NewRegistry())
	turnRunH := handler.NewTurnRunHandler(runMgr)
	streamH := handler.NewMessageStreamHandler(sessSvc, msgSvc, titleSvc, nil, nil, handler.NewOrchestratorAdapter(orch), dataDir, runMgr, handler.NewModelSelectionConfig(snapshot, cfg.OpenAI.AnyOutputSchema || cfg.Agents.HasOutputSchema()), 0).
		WithRuntimeStatusStore(redisSvc).
		WithAttachmentStore(mysqlFake)
	wsH := handler.NewWorkspaceHandler(fsSvc, 1<<20, handler.OnlyOfficeSettings{})
	attachmentH := handler.NewAttachmentHandler(mysqlFake, sessSvc, fsSvc)
	mcpH := handler.NewMCPHandler(tool.NewRegistry(), nil, fsSvc.UserWorkspace, nil)
	skillH := handler.NewSkillHandler(fsSvc, nil)

	r := gin.New()
	r.Use(middleware.TraceMiddleware())
	registerAllRoutes(r, handler.RouteDeps{
		AuthMW:                 middleware.AuthMiddleware(integrationTestSecret),
		QueryTokenAuthMW:       middleware.QueryTokenAuthMiddleware(integrationTestSecret),
		Login:                  func(*gin.Context) {},
		SessionList:            sessH.ListSessions,
		SessionCreate:          sessH.CreateSession,
		SessionGet:             sessH.GetSession,
		SessionContextUsage:    sessH.GetContextUsage,
		SessionQueue:           handler.NewQueueHandler(sessSvc, run.NewManager(redisSvc.RunStore(), nil)).ListQueue,
		SessionMessages:        sessH.GetSessionMessages,
		SubAgentRuns:           handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).ListRuns,
		SubAgentRunDetail:      handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).GetRun,
		SendMessage:            streamH.SendMessage,
		AttachmentUpload:       attachmentH.Upload,
		AttachmentStagedUpload: attachmentH.UploadStaged,
		AttachmentContent:      attachmentH.Content,
		TurnCancel:             turnRunH.CancelTurn,
		TurnEvents:             turnRunH.TurnEvents,
		SessionDelete:          sessH.DeleteSession,
		SessionUpdateTitle:     sessH.UpdateTitle,
		WorkspaceList:          wsH.List,
		WorkspaceUpload:        wsH.Upload,
		WorkspaceDownload:      wsH.Download,
		WorkspaceTokenDownload: wsH.TokenDownload,
		WorkspaceContent:       wsH.Content,
		WorkspaceWriteContent:  wsH.WriteContent,
		WorkspaceDelete:        wsH.Delete,
		WorkspaceRename:        wsH.Rename,
		WorkspaceCreate:        wsH.Create,
		MCPTools:               mcpH.Tools,
		SkillsList:             skillH.List,
		ModelsList:             handler.NewModelListHandler(snapshot).List,
	})

	return &testEnv{
		t:         t,
		engine:    r,
		dataDir:   dataDir,
		fsSvc:     fsSvc,
		redisSvc:  redisSvc,
		miniRedis: mr,
		mysqlFake: mysqlFake,
		llm:       llm,
		sessSvc:   sessSvc,
		msgSvc:    msgSvc,
		streamH:   streamH,
		turnRunH:  turnRunH,
		sessH:     sessH,
	}
}

// newTestEnvWithRegistry is like newTestEnv but lets the caller supply a
// pre-populated tool registry and a list of tool names exposed to Confucius.
// Useful for integration tests that exercise real tool-call / tool-result
// memory across multiple turns.
func newTestEnvWithRegistry(t *testing.T, llm agent.LLMClient, baseReg *tool.Registry, confuciusTools []string) *testEnv {
	t.Helper()

	t.Cleanup(func() { goleak.VerifyNone(t) })

	dataDir := t.TempDir()

	fsSvc, err := fs.New(dataDir)
	require.NoError(t, err)

	mr := miniredis.RunT(t)
	redisSvc, err := redisstore.New(mr.Addr(), "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisSvc.Close() })

	mysqlFake := newMemoryMySQL()
	require.NoError(t, mysqlFake.CreateSession(context.Background(), model.Session{
		SessionID: defaultSessionID,
		UserID:    defaultUserID,
		TraceID:   "seed-trace",
	}))

	deps := service.SessionDeps{
		MySQL: mysqlFake,
		Redis: redisSvc,
		FS:    fsSvc,
		// Drain hook retired with the ingest queue (refactor-message-storage).
	}
	sessSvc := service.NewSessionService(deps).WithAttachmentDir(fsSvc.UserAttachmentDir)
	msgSvc := service.NewMessageService(deps, sessSvc.SaveMessage)
	snapshot := testCatalogSnapshot(t)
	titleSvc := service.NewTitleService(llm, mysqlFake, snapshot.TitleModel)
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		JWT:    config.JWTConfig{Secret: integrationTestSecret, Expire: "1h"},
		Agents: agentConfigWithTools(confuciusTools),
	}
	orch, err := agent.NewOrchestrator(llm, cfg, baseReg, nil, skill.NewLoader("", nil), nil, mysqlFake)
	require.NoError(t, err)
	orch.WithModelCatalog(snapshot)
	citationReviewer, err := agent.NewCitationReviewer(llm, snapshot, cfg.Tools.CiteSourcesReview)
	require.NoError(t, err)
	orch.WithCitationReviewer(citationReviewer)

	sessH := handler.NewSessionHandler(sessSvc, titleSvc, redisSvc.RunStore())
	runMgr := run.NewManager(redisSvc.RunStore(), run.NewRegistry())
	turnRunH := handler.NewTurnRunHandler(runMgr)
	streamH := handler.NewMessageStreamHandler(sessSvc, msgSvc, titleSvc, nil, nil, handler.NewOrchestratorAdapter(orch), dataDir, runMgr, handler.NewModelSelectionConfig(snapshot, cfg.OpenAI.AnyOutputSchema || cfg.Agents.HasOutputSchema()), 0).
		WithRuntimeStatusStore(redisSvc).
		WithAttachmentStore(mysqlFake)
	wsH := handler.NewWorkspaceHandler(fsSvc, 1<<20, handler.OnlyOfficeSettings{})
	attachmentH := handler.NewAttachmentHandler(mysqlFake, sessSvc, fsSvc)
	mcpH := handler.NewMCPHandler(baseReg, nil, fsSvc.UserWorkspace, nil)
	skillH := handler.NewSkillHandler(fsSvc, nil)

	r := gin.New()
	r.Use(middleware.TraceMiddleware())
	registerAllRoutes(r, handler.RouteDeps{
		AuthMW:                 middleware.AuthMiddleware(integrationTestSecret),
		QueryTokenAuthMW:       middleware.QueryTokenAuthMiddleware(integrationTestSecret),
		Login:                  func(*gin.Context) {},
		SessionList:            sessH.ListSessions,
		SessionCreate:          sessH.CreateSession,
		SessionGet:             sessH.GetSession,
		SessionContextUsage:    sessH.GetContextUsage,
		SessionQueue:           handler.NewQueueHandler(sessSvc, run.NewManager(redisSvc.RunStore(), nil)).ListQueue,
		SessionMessages:        sessH.GetSessionMessages,
		SubAgentRuns:           handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).ListRuns,
		SubAgentRunDetail:      handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).GetRun,
		SendMessage:            streamH.SendMessage,
		AttachmentUpload:       attachmentH.Upload,
		AttachmentStagedUpload: attachmentH.UploadStaged,
		AttachmentContent:      attachmentH.Content,
		TurnCancel:             turnRunH.CancelTurn,
		TurnEvents:             turnRunH.TurnEvents,
		SessionDelete:          sessH.DeleteSession,
		SessionUpdateTitle:     sessH.UpdateTitle,
		WorkspaceList:          wsH.List,
		WorkspaceUpload:        wsH.Upload,
		WorkspaceDownload:      wsH.Download,
		WorkspaceTokenDownload: wsH.TokenDownload,
		WorkspaceContent:       wsH.Content,
		WorkspaceWriteContent:  wsH.WriteContent,
		WorkspaceDelete:        wsH.Delete,
		WorkspaceRename:        wsH.Rename,
		WorkspaceCreate:        wsH.Create,
		MCPTools:               mcpH.Tools,
		SkillsList:             skillH.List,
		ModelsList:             handler.NewModelListHandler(snapshot).List,
	})

	return &testEnv{
		t:         t,
		engine:    r,
		dataDir:   dataDir,
		fsSvc:     fsSvc,
		redisSvc:  redisSvc,
		miniRedis: mr,
		mysqlFake: mysqlFake,
		llm:       llm,
		sessSvc:   sessSvc,
		msgSvc:    msgSvc,
		streamH:   streamH,
		turnRunH:  turnRunH,
		sessH:     sessH,
	}
}

// agentConfigWithTools returns the standard agent config with Confucius granted
// the named tools.
func agentConfigWithTools(confuciusTools []string) config.AgentsConfig {
	cfg := agentConfig()
	cfg.Confucius.Tools = confuciusTools
	return cfg
}

// newTestEnvWithConfig is the general newTestEnv variant taking a full config
// plus an explicit model snapshot for per-request-model-selection tests.
// The config drives the orchestrator, the streaming handler's model-selection
// state, and the models list endpoint, mirroring production wiring.
func newTestEnvWithConfig(t *testing.T, llm agent.LLMClient, cfg *config.Config, snapshot modelcatalog.Snapshot) *testEnv {
	t.Helper()

	t.Cleanup(func() { goleak.VerifyNone(t) })

	dataDir := t.TempDir()

	fsSvc, err := fs.New(dataDir)
	require.NoError(t, err)

	mr := miniredis.RunT(t)
	redisSvc, err := redisstore.New(mr.Addr(), "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisSvc.Close() })

	mysqlFake := newMemoryMySQL()
	require.NoError(t, mysqlFake.CreateSession(context.Background(), model.Session{
		SessionID: defaultSessionID,
		UserID:    defaultUserID,
		TraceID:   "seed-trace",
	}))

	deps := service.SessionDeps{
		MySQL: mysqlFake,
		Redis: redisSvc,
		FS:    fsSvc,
		// Drain hook retired with the ingest queue (refactor-message-storage).
	}
	sessSvc := service.NewSessionService(deps).WithAttachmentDir(fsSvc.UserAttachmentDir)
	msgSvc := service.NewMessageService(deps, sessSvc.SaveMessage)
	titleSvc := service.NewTitleService(llm, mysqlFake, snapshot.TitleModel)

	baseReg := tool.NewRegistry()
	orch, err := agent.NewOrchestrator(llm, cfg, baseReg, nil, skill.NewLoader("", nil), nil, mysqlFake)
	require.NoError(t, err)
	orch.WithModelCatalog(snapshot)

	sessH := handler.NewSessionHandler(sessSvc, titleSvc, redisSvc.RunStore())
	runMgr := run.NewManager(redisSvc.RunStore(), run.NewRegistry())
	turnRunH := handler.NewTurnRunHandler(runMgr)
	var memSvc *memory.Service
	if cfg.Memory.Enabled {
		memSvc = memory.NewService(cfg.Memory)
		t.Cleanup(func() { memSvc.Close() })
	}
	streamH := handler.NewMessageStreamHandler(sessSvc, msgSvc, titleSvc, nil, memSvc, handler.NewOrchestratorAdapter(orch), dataDir, runMgr, handler.NewModelSelectionConfig(snapshot, cfg.OpenAI.AnyOutputSchema || cfg.Agents.HasOutputSchema()), 0).
		WithRuntimeStatusStore(redisSvc).
		WithAttachmentStore(mysqlFake)
	wsH := handler.NewWorkspaceHandler(fsSvc, 1<<20, handler.OnlyOfficeSettings{})
	attachmentH := handler.NewAttachmentHandler(mysqlFake, sessSvc, fsSvc)
	mcpH := handler.NewMCPHandler(tool.NewRegistry(), nil, fsSvc.UserWorkspace, nil)
	skillH := handler.NewSkillHandler(fsSvc, nil)
	modelsH := handler.NewModelListHandler(snapshot)

	r := gin.New()
	r.Use(middleware.TraceMiddleware())
	registerAllRoutes(r, handler.RouteDeps{
		AuthMW:                 middleware.AuthMiddleware(integrationTestSecret),
		QueryTokenAuthMW:       middleware.QueryTokenAuthMiddleware(integrationTestSecret),
		Login:                  func(*gin.Context) {},
		SessionList:            sessH.ListSessions,
		SessionCreate:          sessH.CreateSession,
		SessionGet:             sessH.GetSession,
		SessionContextUsage:    sessH.GetContextUsage,
		SessionQueue:           handler.NewQueueHandler(sessSvc, run.NewManager(redisSvc.RunStore(), nil)).ListQueue,
		SessionMessages:        sessH.GetSessionMessages,
		SubAgentRuns:           handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).ListRuns,
		SubAgentRunDetail:      handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).GetRun,
		SendMessage:            streamH.SendMessage,
		AttachmentUpload:       attachmentH.Upload,
		AttachmentStagedUpload: attachmentH.UploadStaged,
		AttachmentContent:      attachmentH.Content,
		TurnCancel:             turnRunH.CancelTurn,
		TurnEvents:             turnRunH.TurnEvents,
		SessionDelete:          sessH.DeleteSession,
		SessionUpdateTitle:     sessH.UpdateTitle,
		WorkspaceList:          wsH.List,
		WorkspaceUpload:        wsH.Upload,
		WorkspaceDownload:      wsH.Download,
		WorkspaceTokenDownload: wsH.TokenDownload,
		WorkspaceContent:       wsH.Content,
		WorkspaceWriteContent:  wsH.WriteContent,
		WorkspaceDelete:        wsH.Delete,
		WorkspaceRename:        wsH.Rename,
		WorkspaceCreate:        wsH.Create,
		MCPTools:               mcpH.Tools,
		SkillsList:             skillH.List,
		ModelsList:             modelsH.List,
	})

	return &testEnv{
		t:         t,
		engine:    r,
		dataDir:   dataDir,
		fsSvc:     fsSvc,
		redisSvc:  redisSvc,
		miniRedis: mr,
		mysqlFake: mysqlFake,
		llm:       llm,
		sessSvc:   sessSvc,
		msgSvc:    msgSvc,
		streamH:   streamH,
		turnRunH:  turnRunH,
		sessH:     sessH,
	}
}

// authToken returns a Bearer JWT for the default test user that the real auth
// middleware will accept.
func authToken(t *testing.T, userID string) string {
	t.Helper()
	if userID == "" {
		userID = defaultUserID
	}
	tok, err := jwt.Sign(integrationTestSecret, userID, time.Hour)
	require.NoError(t, err)
	return tok
}

// postMessage posts a chat message and returns the recorded SSE body. The
// caller owns inspecting the body.
func (e *testEnv) postMessage(body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/sessions/"+defaultSessionID+"/messages",
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

// getSessionMessages GETs the session's message history with an optional raw
// query string (e.g. "?subagent_content=placeholder").
func (e *testEnv) getSessionMessages(sessionID, query, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/sessions/"+sessionID+"/messages"+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	e.engine.ServeHTTP(w, req)
	return w
}

// parseSSEBody splits an SSE body into (eventTypes, payloads) preserving
// order. Each block is "event: <type>\ndata: <json>\n\n".
func parseSSEBody(t *testing.T, body string) ([]string, []map[string]any) {
	t.Helper()
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, nil
	}
	types := make([]string, 0)
	payloads := make([]map[string]any, 0)
	for b := range strings.SplitSeq(body, "\n\n") {
		b = strings.TrimSpace(b)
		if b == "" {
			continue
		}
		var eventType string
		var dataLine string
		for line := range strings.SplitSeq(b, "\n") {
			switch {
			case strings.HasPrefix(line, "event: "):
				eventType = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				dataLine = strings.TrimPrefix(line, "data: ")
			}
		}
		require.NotEmpty(t, eventType, "block missing event: line: %q", b)
		require.NotEmpty(t, dataLine, "block missing data: line: %q", b)
		var payload map[string]any
		require.NoError(t, json.Unmarshal([]byte(dataLine), &payload), "block %q", b)
		types = append(types, eventType)
		payloads = append(payloads, payload)
	}
	return types, payloads
}

// requireEventSequence asserts the SSE event types contain the wanted subsequence
// (not necessarily contiguous). Each wanted type must appear in order.
func requireEventSubsequence(t *testing.T, got, want []string) {
	t.Helper()
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	require.Equal(t, len(want), i, "expected SSE subsequence %v within %v", want, got)
}

// requireEventPresent asserts that evt appears at least once in events.
func requireEventPresent(t *testing.T, events []string, evt string) {
	t.Helper()
	var n int
	for _, e := range events {
		if e == evt {
			n++
		}
	}
	require.Greaterf(t, n, 0, "expected SSE event %q in %v", evt, events)
}

// testCatalog is the standard single-entry integration fixture: a non-thinking
// default so parameter-less requests resolve to gpt-test / effort none.
func testCatalog() []modelcatalog.Entry {
	return []modelcatalog.Entry{{Name: "gpt-test", Display: "GPT Test", MaxContextTokens: 128000, MaxCompletionTokens: 512, Thinking: false}}
}

func testCatalogSnapshot(t testing.TB) modelcatalog.Snapshot {
	t.Helper()
	return modelcatalogtest.New(t, testCatalog(), modelcatalog.Settings{TitleModel: "title-model"})
}
