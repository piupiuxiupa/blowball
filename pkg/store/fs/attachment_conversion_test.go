package fs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

const (
	attachmentUserID   = "10000000-0000-7000-8000-000000000001"
	attachmentSourceID = "20000000-0000-7000-8000-000000000001"
	attachmentTargetID = "30000000-0000-7000-8000-000000000001"
)

func conversionAttachment(id, mime string, size int64) model.Attachment {
	return model.Attachment{ID: id, UserID: attachmentUserID, SessionID: new(attachmentSourceID), Filename: "image", MIME: mime, Size: size}
}

func TestCopySessionAttachments_CopiesBytesAndPreservesSource(t *testing.T) {
	store, err := New(t.TempDir())
	require.NoError(t, err)
	sourceDir := store.UserAttachmentDir(attachmentUserID, attachmentSourceID)
	require.NoError(t, os.MkdirAll(sourceDir, 0o755))
	attachments := []model.Attachment{
		conversionAttachment("60000000-0000-7000-8000-000000000001", "image/png", 4),
		conversionAttachment("60000000-0000-7000-8000-000000000002", "image/jpeg", 4),
	}
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, attachments[0].ID+".png"), []byte("png!"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(sourceDir, attachments[1].ID+".jpg"), []byte("jpg!"), 0o644))

	require.NoError(t, store.CopySessionAttachments(context.Background(), attachmentUserID, attachmentSourceID, attachmentTargetID, attachments))
	for i, extension := range []string{".png", ".jpg"} {
		sourcePath := filepath.Join(sourceDir, attachments[i].ID+extension)
		targetPath := filepath.Join(store.UserAttachmentDir(attachmentUserID, attachmentTargetID), attachments[i].ID+extension)
		sourceBytes, err := os.ReadFile(sourcePath)
		require.NoError(t, err)
		targetBytes, err := os.ReadFile(targetPath)
		require.NoError(t, err)
		assert.Equal(t, sourceBytes, targetBytes)
	}
}

func TestCopySessionAttachments_FailsWithoutPartialTarget(t *testing.T) {
	t.Run("missing source", func(t *testing.T) {
		store, err := New(t.TempDir())
		require.NoError(t, err)
		attachment := conversionAttachment("60000000-0000-7000-8000-000000000001", "image/png", 4)
		err = store.CopySessionAttachments(context.Background(), attachmentUserID, attachmentSourceID, attachmentTargetID, []model.Attachment{attachment})
		require.Error(t, err)
		_, err = os.Stat(store.UserAttachmentDir(attachmentUserID, attachmentTargetID))
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("target write failure", func(t *testing.T) {
		store, err := New(t.TempDir())
		require.NoError(t, err)
		sourceDir := store.UserAttachmentDir(attachmentUserID, attachmentSourceID)
		require.NoError(t, os.MkdirAll(sourceDir, 0o755))
		attachment := conversionAttachment("60000000-0000-7000-8000-000000000001", "image/png", 4)
		require.NoError(t, os.WriteFile(filepath.Join(sourceDir, attachment.ID+".png"), []byte("png!"), 0o644))
		targetDir := store.UserAttachmentDir(attachmentUserID, attachmentTargetID)
		require.NoError(t, os.MkdirAll(targetDir, 0o755))
		targetPath := filepath.Join(targetDir, attachment.ID+".png")
		require.NoError(t, os.WriteFile(targetPath, []byte("existing"), 0o644))

		err = store.CopySessionAttachments(context.Background(), attachmentUserID, attachmentSourceID, attachmentTargetID, []model.Attachment{attachment})
		require.Error(t, err)
		content, readErr := os.ReadFile(targetPath)
		require.NoError(t, readErr)
		assert.Equal(t, []byte("existing"), content, "an existing target must never be overwritten or cleaned up")
		source, readErr := os.ReadFile(filepath.Join(sourceDir, attachment.ID+".png"))
		require.NoError(t, readErr)
		assert.Equal(t, []byte("png!"), source)
	})
}

func TestCopySessionAttachments_RejectsPathEscapes(t *testing.T) {
	validID := "60000000-0000-7000-8000-000000000001"
	for _, tc := range []struct {
		name       string
		sourceID   string
		targetID   string
		attachment model.Attachment
	}{
		{name: "source session", sourceID: "../source", targetID: attachmentTargetID, attachment: conversionAttachment(validID, "image/png", 1)},
		{name: "target session", sourceID: attachmentSourceID, targetID: "../target", attachment: conversionAttachment(validID, "image/png", 1)},
		{name: "attachment id", sourceID: attachmentSourceID, targetID: attachmentTargetID, attachment: conversionAttachment("../escape", "image/png", 1)},
		{name: "mime extension", sourceID: attachmentSourceID, targetID: attachmentTargetID, attachment: conversionAttachment(validID, "../../escape", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := New(t.TempDir())
			require.NoError(t, err)
			err = store.CopySessionAttachments(context.Background(), attachmentUserID, tc.sourceID, tc.targetID, []model.Attachment{tc.attachment})
			require.Error(t, err)
		})
	}
}

func TestCopySessionAttachments_RejectsSymlinkSources(t *testing.T) {
	store, err := New(t.TempDir())
	require.NoError(t, err)
	sourceDir := store.UserAttachmentDir(attachmentUserID, attachmentSourceID)
	require.NoError(t, os.MkdirAll(sourceDir, 0o755))
	outside := filepath.Join(t.TempDir(), "outside.png")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o644))
	attachment := conversionAttachment("60000000-0000-7000-8000-000000000001", "image/png", 6)
	require.NoError(t, os.Symlink(outside, filepath.Join(sourceDir, attachment.ID+".png")))

	err = store.CopySessionAttachments(context.Background(), attachmentUserID, attachmentSourceID, attachmentTargetID, []model.Attachment{attachment})
	require.Error(t, err)
	_, statErr := os.Stat(store.UserAttachmentDir(attachmentUserID, attachmentTargetID))
	assert.True(t, os.IsNotExist(statErr))
}
