package turn

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/artifact"
)

func TestExecutor_ArtifactValidatorUsesSelectedFormat(t *testing.T) {
	for _, format := range []OutputFormat{"html", "docx", "pptx", "pdf", "xlsx", "md"} {
		t.Run(string(format), func(t *testing.T) {
			executor, _, recorder := newExecutorFormatEnv(t)
			executor.SetArtifactService(artifact.NewService(nil, nil, 0))
			workspace := filepath.Join(executor.dataDir, "user", "workspace")
			rel := "reports/report" + strings.ToUpper(format.Extension())
			require.NoError(t, os.MkdirAll(filepath.Join(workspace, "reports"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(workspace, filepath.FromSlash(rel)), []byte("contents"), 0o644))

			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "make a report",
				OutputFormat: format, UserMsgTime: time.Now(),
			})
			require.NotNil(t, recorder.validator)
			got, err := recorder.validator.ValidateArtifactFormat(t.Context(),
				"[report](blowball://workspace/"+rel+")")
			require.NoError(t, err)
			assert.Equal(t, format.Extension(), got.ExpectedExtension)
			assert.True(t, got.HasExpected)
			assert.Equal(t, 1, got.DeclaredLinks)
			assert.Equal(t, []string{rel}, got.DeclaredTargets)
			require.Len(t, got.Candidates, 1)
			assert.Equal(t, rel, got.Candidates[0].Path)
			assert.Equal(t, strings.ToUpper(format.Extension()), got.Candidates[0].Extension)
			assert.Equal(t, int64(len("contents")), got.Candidates[0].Size)
			assert.NotEmpty(t, got.Candidates[0].Mime)
		})
	}
}

func TestExecutor_ArtifactValidatorAbsentForAutoOrUnconfiguredService(t *testing.T) {
	for _, tc := range []struct {
		name        string
		format      OutputFormat
		withService bool
	}{
		{name: "auto with service", format: "auto", withService: true},
		{name: "empty with service", withService: true},
		{name: "docx without service", format: "docx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, _, recorder := newExecutorFormatEnv(t)
			if tc.withService {
				executor.SetArtifactService(artifact.NewService(nil, nil, 0))
			}
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "question",
				OutputFormat: tc.format, UserMsgTime: time.Now(),
			})
			assert.Nil(t, recorder.validator)
		})
	}
}

func TestExecutor_ArtifactValidatorInstalledOnDetachedTurnContext(t *testing.T) {
	executor, _, recorder := newExecutorFormatEnv(t)
	executor.SetArtifactService(artifact.NewService(nil, nil, 0))
	recorder.entered = make(chan struct{})
	recorder.release = make(chan struct{})
	requestCtx, cancelRequest := context.WithCancel(t.Context())
	started, err := executor.Start(requestCtx, &Request{
		SessionID: "session", UserID: "user", RunID: "run", Content: "make a report",
		OutputFormat: "docx", UserMsgTime: time.Now(),
	})
	require.NoError(t, err)
	<-recorder.entered
	cancelRequest()
	assert.NoError(t, recorder.turnCtx.Err(), "request cancellation must not cancel the detached turn")
	assert.NotNil(t, recorder.validator)
	close(recorder.release)
	select {
	case <-started.TurnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("turn never completed")
	}
	result := <-started.ResultCh
	require.NoError(t, result.Err)
}
