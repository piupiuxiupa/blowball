package boot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/configsource/configsourcetest"
	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelselect"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/mysql"
	redisstore "github.com/lush/blowball/pkg/store/redis"
	"github.com/lush/blowball/pkg/store/testsupport"
)

func TestModelCatalogSnapshotFrozenUntilNextStartup(t *testing.T) {
	mysqlStore := setupFrozenCatalogMySQL(t)
	mini := miniredis.RunT(t)
	redisStore, err := redisstore.New(mini.Addr(), "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisStore.Close() })
	seedFrozenCatalog(t, mysqlStore)

	newRuntime := func() *Runtime {
		return &Runtime{Cfg: &config.Config{}, Role: string(config.RoleAgent), Log: zap.NewNop()}
	}
	firstRuntime := newRuntime()
	require.NoError(t, initModelCatalog(t.Context(), firstRuntime, mysqlStore, redisStore))
	firstResolver := modelselect.NewConfig(firstRuntime.ModelCatalog, false)
	firstList := handler.NewModelListHandler(firstRuntime.ModelCatalog)
	llm := &frozenCatalogLLM{}
	vision, err := agent.NewVisionClient(llm, firstRuntime.ModelCatalog, "vision", 123)
	require.NoError(t, err)

	beforeList := renderModelList(t, firstList)
	selection, code, _ := modelselect.Resolve(firstResolver, "", "")
	require.Empty(t, code)
	assert.Equal(t, "old", selection.Model)

	ctx := t.Context()
	_, err = mysqlStore.DB().ExecContext(ctx, `UPDATE model_catalog_entries
		SET name = 'renamed', max_context_tokens = 999999,
		    base_url = 'https://new.models.test/v1', api_key = 'sk-new-model-secret'
		WHERE name = 'old'`)
	require.NoError(t, err)
	_, err = mysqlStore.DB().ExecContext(ctx, `DELETE FROM model_catalog_entries WHERE name = 'vision'`)
	require.NoError(t, err)
	_, err = mysqlStore.DB().ExecContext(ctx, `INSERT INTO model_catalog_entries
		(name, display, max_context_tokens, max_completion_tokens, thinking, sort_order)
		VALUES ('new-model', 'New Model', 333333, 3333, FALSE, -10)`)
	require.NoError(t, err)
	_, err = mysqlStore.DB().ExecContext(ctx, `UPDATE model_catalog_settings
		SET default_model = 'new-model', title_model = '' WHERE id = 1`)
	require.NoError(t, err)
	require.NoError(t, redisStore.Client().Set(ctx, redisstore.ModelCatalogSnapshotKey, "external-write", 0).Err())
	require.NoError(t, redisStore.Client().Del(ctx, redisstore.ModelCatalogSnapshotKey).Err())

	selection, code, _ = modelselect.Resolve(firstResolver, "", "")
	require.Empty(t, code)
	assert.Equal(t, "old", selection.Model)
	selection, code, _ = modelselect.Resolve(firstResolver, "vision", "")
	require.Empty(t, code)
	assert.Equal(t, 222222, selection.MaxContextTokens)
	assert.Equal(t, beforeList, renderModelList(t, firstList))
	_, err = vision.Describe(ctx, "question", "none", []byte("png"), "image/png")
	require.NoError(t, err)
	require.Len(t, llm.requests, 1)
	assert.Equal(t, "vision", llm.requests[0].Model)
	assert.Equal(t, 123, llm.requests[0].MaxCompletionTokens)

	// A second startup creates a new generation and republishes Redis, but does
	// not mutate the first process's resolver/list/sidecar or private connection.
	oldEntry, ok := firstRuntime.ModelCatalog.FindEntry("old")
	require.True(t, ok)
	assert.Equal(t, "https://old.models.test/v1", oldEntry.BaseURL)
	assert.Equal(t, "sk-old-model-secret", oldEntry.APIKey)
	secondRuntime := newRuntime()
	require.NoError(t, initModelCatalog(ctx, secondRuntime, mysqlStore, redisStore))
	assert.Equal(t, "new-model", secondRuntime.ModelCatalog.DefaultModel)
	assert.Equal(t, []string{"new-model", "renamed"}, frozenEntryNames(secondRuntime.ModelCatalog))
	secondEntry, ok := secondRuntime.ModelCatalog.FindEntry("renamed")
	require.True(t, ok)
	assert.Equal(t, "https://new.models.test/v1", secondEntry.BaseURL)
	assert.Equal(t, "sk-new-model-secret", secondEntry.APIKey)
	ttl, err := redisStore.Client().TTL(ctx, redisstore.ModelCatalogSnapshotKey).Result()
	require.NoError(t, err)
	assert.Equal(t, time.Duration(-1), ttl)
	payload, err := redisStore.Client().Get(ctx, redisstore.ModelCatalogSnapshotKey).Result()
	require.NoError(t, err)
	assert.Contains(t, payload, "new-model")
	assert.Contains(t, payload, "renamed")
	assert.NotContains(t, payload, `"name":"vision"`)
	assert.NotContains(t, payload, `"name":"old"`)

	selection, code, _ = modelselect.Resolve(firstResolver, "", "")
	require.Empty(t, code)
	assert.Equal(t, "old", selection.Model)
	assert.Equal(t, beforeList, renderModelList(t, firstList))
}

func TestSetupModelCatalogLocalAndNacosRestart(t *testing.T) {
	for _, source := range []string{"local", "nacos"} {
		t.Run(source, func(t *testing.T) {
			mysqlStore := setupFrozenCatalogMySQL(t)
			mini := miniredis.RunT(t)
			redisStore, err := redisstore.New(mini.Addr(), "", 0, time.Hour)
			require.NoError(t, err)
			t.Cleanup(func() { _ = redisStore.Close() })
			var dbConfig string
			if testsupport.IsPostgres() {
				dbConfig = fmt.Sprintf("database:\n  backend: postgres\npostgres:\n  dsn: %q\n", testsupport.TestDSN("boot_model_catalog"))
			} else {
				dbConfig = fmt.Sprintf("mysql:\n  dsn: %q\n", os.Getenv("MYSQL_TEST_DSN"))
			}
			body := fmt.Sprintf(`server:
  port: 0
%sredis:
  addr: %q
jwt:
  secret: setup-test
openai:
  any_output_schema: false
landlock:
  enabled: false
logging:
  output: [stderr]
`, dbConfig, mini.Addr())
			configPath := "missing-local.yaml"
			if source == "local" {
				disableNacos(t)
				configPath = t.TempDir() + "/api.yaml"
				require.NoError(t, os.WriteFile(configPath, []byte(body), 0o600))
			} else {
				server := configsourcetest.NewServer(t, body)
				t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
				t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
				t.Setenv("BLOWBALL_NACOS_DATA_ID", "")
				t.Setenv("BLOWBALL_NACOS_NAMESPACE_ID", "")
				t.Setenv("BLOWBALL_NACOS_GROUP", "")
			}

			runtime, err := Setup(configPath, t.TempDir(), "api")
			require.ErrorIs(t, err, modelcatalog.ErrInvalidSnapshot)
			assert.Nil(t, runtime)
			exists, err := redisStore.Client().Exists(t.Context(), redisstore.ModelCatalogSnapshotKey).Result()
			require.NoError(t, err)
			assert.Zero(t, exists, "an invalid database generation must not overwrite Redis")

			seedFrozenCatalog(t, mysqlStore)
			first, err := Setup(configPath, t.TempDir(), "api")
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = first.RedisStore.Close()
				_ = first.MySQLStore.Close()
			})
			assert.Equal(t, "old", first.ModelCatalog.DefaultModel)

			_, err = mysqlStore.DB().ExecContext(t.Context(), `UPDATE model_catalog_settings
				SET default_model = 'vision' WHERE id = 1`)
			require.NoError(t, err)
			second, err := Setup(configPath, t.TempDir(), "api")
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = second.RedisStore.Close()
				_ = second.MySQLStore.Close()
			})
			assert.Equal(t, "vision", second.ModelCatalog.DefaultModel)
			assert.Equal(t, "old", first.ModelCatalog.DefaultModel)
			ttl, err := redisStore.Client().TTL(t.Context(), redisstore.ModelCatalogSnapshotKey).Result()
			require.NoError(t, err)
			assert.Equal(t, time.Duration(-1), ttl)
		})
	}
}

func setupFrozenCatalogMySQL(t *testing.T) *mysql.Store {
	t.Helper()
	dsn := testsupport.TestDSN("boot_model_catalog")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN/PG_TEST_DSN not set; skipping model catalog freeze test")
	}
	backend := dialect.MySQLBackend
	if testsupport.IsPostgres() {
		backend = dialect.PostgresBackend
	}
	store, err := mysql.NewForBackend(backend, dsn)
	require.NoError(t, err)
	ctx := t.Context()
	conn, err := store.DB().Connx(ctx)
	require.NoError(t, err)
	require.NoError(t, store.Dialect().AcquireNamedLock(ctx, conn, "blowball_test_store_schema", 60*time.Second))
	t.Cleanup(func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.Dialect().ReleaseNamedLock(releaseCtx, conn, "blowball_test_store_schema")
		_ = conn.Close()
		_ = store.Close()
	})
	if testsupport.IsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
		return store
	}
	for _, table := range []string{"model_catalog_entry_efforts", "model_catalog_settings", "model_catalog_entries"} {
		_, _ = store.DB().ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
	}
	t.Cleanup(func() {
		for _, table := range []string{"model_catalog_entry_efforts", "model_catalog_settings", "model_catalog_entries"} {
			_, _ = store.DB().ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table)
		}
	})
	execFrozenCatalogSQL(t, store, "../../migrations/mysql/033_model_catalog.sql")
	execFrozenCatalogSQL(t, store, "../../migrations/mysql/037_model_catalog_entry_connections.sql")
	execFrozenCatalogSQL(t, store, "../../migrations/mysql/039_model_catalog_entry_protocol.sql")
	execFrozenCatalogSQL(t, store, "../../migrations/mysql/044_model_catalog_entry_efforts.sql")
	return store
}

func seedFrozenCatalog(t *testing.T, store *mysql.Store) {
	t.Helper()
	_, err := store.DB().ExecContext(t.Context(), `INSERT INTO model_catalog_entries
		(name, display, max_context_tokens, max_completion_tokens, thinking, vision, sort_order, base_url, api_key)
		VALUES
		('old', 'Old', 111111, 1111, FALSE, FALSE, 0, 'https://old.models.test/v1', 'sk-old-model-secret'),
		('vision', 'Vision', 222222, 2222, TRUE, TRUE, 10, '', '')`)
	require.NoError(t, err)
	_, err = store.DB().ExecContext(t.Context(), `INSERT INTO model_catalog_entry_efforts (model_name, effort)
		VALUES ('vision', 'none'), ('vision', 'low'), ('vision', 'medium'),
		       ('vision', 'high'), ('vision', 'xhigh'), ('vision', 'max')`)
	require.NoError(t, err)
	_, err = store.DB().ExecContext(t.Context(), `INSERT INTO model_catalog_settings
		(id, default_model, default_reasoning_effort, title_model) VALUES (1, 'old', 'none', '')`)
	require.NoError(t, err)
}

func execFrozenCatalogSQL(t *testing.T, store *mysql.Store, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var statement strings.Builder
	for line := range strings.SplitSeq(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		statement.WriteString(line)
		statement.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			_, err := store.DB().ExecContext(t.Context(), statement.String())
			require.NoError(t, err, path)
			statement.Reset()
		}
	}
	require.Empty(t, strings.TrimSpace(statement.String()), path)
}

func renderModelList(t *testing.T, list *handler.ModelListHandler) string {
	t.Helper()
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/v1/models", nil)
	list.List(ctx)
	require.Equal(t, http.StatusOK, writer.Code)
	return writer.Body.String()
}

func frozenEntryNames(snapshot modelcatalog.Snapshot) []string {
	names := make([]string, 0, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		names = append(names, entry.Name)
	}
	return names
}

type frozenCatalogLLM struct {
	requests []agent.LLMRequest
}

func (f *frozenCatalogLLM) StreamChat(_ context.Context, req agent.LLMRequest, _ func(string) error, _ func(string) error) (agent.LLMResponse, error) {
	f.requests = append(f.requests, req)
	return agent.LLMResponse{Content: "ok", FinishReason: "stop"}, nil
}
