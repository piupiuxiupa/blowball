package fs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/lush/blowball/pkg/model"
)

// CopySessionAttachments prepares a fresh target session directory with the
// same immutable attachment IDs and bytes. It never mutates the source and
// removes a newly created target on every failure.
func (s *Store) CopySessionAttachments(ctx context.Context, userID, sourceSessionID, targetSessionID string, attachments []model.Attachment) (err error) {
	if len(attachments) == 0 {
		return nil
	}
	if !validAttachmentPathComponent(userID) || !validAttachmentPathComponent(sourceSessionID) ||
		!validAttachmentPathComponent(targetSessionID) || sourceSessionID == targetSessionID {
		return fmt.Errorf("fs attachment copy: invalid user or session path")
	}
	root := filepath.Join(s.userDir(userID), "attachments")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("fs attachment copy: create root: %w", err)
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("fs attachment copy: resolve root: %w", err)
	}
	sourceReal, err := filepath.EvalSymlinks(s.UserAttachmentDir(userID, sourceSessionID))
	if err != nil {
		return fmt.Errorf("fs attachment copy: resolve source: %w", err)
	}
	if !attachmentPathWithin(rootReal, sourceReal) {
		return fmt.Errorf("fs attachment copy: source escapes attachment root")
	}

	target := s.UserAttachmentDir(userID, targetSessionID)
	if err := os.Mkdir(target, 0o755); err != nil {
		return fmt.Errorf("fs attachment copy: create target: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(target))
		}
	}()
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil {
		return fmt.Errorf("fs attachment copy: resolve target: %w", err)
	}
	if !attachmentPathWithin(rootReal, targetReal) {
		return fmt.Errorf("fs attachment copy: target escapes attachment root")
	}
	sourceRoot, err := os.OpenRoot(sourceReal)
	if err != nil {
		return fmt.Errorf("fs attachment copy: open source: %w", err)
	}
	defer func() { err = errors.Join(err, sourceRoot.Close()) }()
	targetRoot, err := os.OpenRoot(targetReal)
	if err != nil {
		return fmt.Errorf("fs attachment copy: open target: %w", err)
	}
	defer func() { err = errors.Join(err, targetRoot.Close()) }()

	for _, attachment := range attachments {
		extension, ok := model.AttachmentMIMEExt[attachment.MIME]
		if !ok || !validAttachmentPathComponent(attachment.ID) {
			return fmt.Errorf("fs attachment copy: invalid attachment identity")
		}
		name := attachment.ID + extension
		logFS(ctx, "attachment.conversion_copy", name)
		if err := copyConversionAttachment(sourceRoot, targetRoot, name, attachment.Size); err != nil {
			return fmt.Errorf("fs attachment copy: %w", err)
		}
	}
	return nil
}

// RemoveSessionAttachments removes only a validated per-session attachment
// directory. It is used to clean a losing or failed conversion's target.
func (s *Store) RemoveSessionAttachments(ctx context.Context, userID, sessionID string) error {
	if !validAttachmentPathComponent(userID) || !validAttachmentPathComponent(sessionID) {
		return fmt.Errorf("fs attachment cleanup: invalid user or session path")
	}
	dir := s.UserAttachmentDir(userID, sessionID)
	logFS(ctx, "attachment.conversion_cleanup", dir)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("fs attachment cleanup: %w", err)
	}
	return nil
}

func validAttachmentPathComponent(value string) bool {
	return value != "" && value != "." && filepath.IsLocal(value) && filepath.Base(value) == value && !strings.ContainsAny(value, `/\`)
}

func attachmentPathWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

func copyConversionAttachment(sourceRoot, targetRoot *os.Root, name string, expectedSize int64) (err error) {
	source, err := sourceRoot.Open(name)
	if err != nil {
		return fmt.Errorf("open source file: %w", err)
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	info, err := source.Stat()
	if err != nil {
		return fmt.Errorf("stat source file: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() != expectedSize {
		return fmt.Errorf("source file is not regular or has changed size")
	}
	target, err := targetRoot.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create target file: %w", err)
	}
	defer func() { err = errors.Join(err, target.Close()) }()
	written, err := io.Copy(target, source)
	if err != nil {
		return fmt.Errorf("copy bytes: %w", err)
	}
	if written != expectedSize {
		return fmt.Errorf("copy bytes: copied %d of %d", written, expectedSize)
	}
	return nil
}
