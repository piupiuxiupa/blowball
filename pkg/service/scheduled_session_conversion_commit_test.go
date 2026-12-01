package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/fs"
	"github.com/lush/blowball/pkg/store/mysql"
)

func TestScheduledSessionConverter_UnknownCommitOutcomePreservesPreparedFiles(t *testing.T) {
	fsStore, err := fs.New(t.TempDir())
	require.NoError(t, err)
	attachment := serviceConversionAttachment(conversionServiceSourceID)
	sourcePath := filepath.Join(fsStore.UserAttachmentDir(conversionServiceUserID, conversionServiceSourceID), attachment.ID+".png")
	require.NoError(t, os.MkdirAll(filepath.Dir(sourcePath), 0o755))
	require.NoError(t, os.WriteFile(sourcePath, []byte("png!"), 0o644))
	store := &conversionStoreFake{
		plan:       mysql.ScheduledConversionPlan{Attachments: []model.Attachment{attachment}},
		convertErr: mysql.ErrScheduledConversionOutcomeUnknown,
	}
	converter := NewScheduledSessionConverter(store, fsStore)
	_, err = converter.Convert(context.Background(), conversionServiceUserID, conversionServiceSourceID)
	require.Error(t, err)
	target := filepath.Join(fsStore.UserAttachmentDir(conversionServiceUserID, store.conversion.TargetSessionID), attachment.ID+".png")
	content, readErr := os.ReadFile(target)
	require.NoError(t, readErr, "an unreadable commit outcome must not delete files that may already be committed")
	assert.Equal(t, []byte("png!"), content)
}
