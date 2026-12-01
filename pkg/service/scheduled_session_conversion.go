package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/mysql"
	"github.com/lush/blowball/pkg/trace"
)

// ScheduledConversionStore is the narrow cross-table persistence surface used
// only by explicit scheduled-session conversion.
type ScheduledConversionStore interface {
	LookupScheduledConversion(ctx context.Context, sourceSessionID, userID string) (*mysql.ScheduledConversionPlan, error)
	ConvertScheduledSession(ctx context.Context, conversion mysql.ScheduledConversion) (mysql.ScheduledConversionResult, error)
}

// ScheduledConversionAttachments prepares and cleans session-scoped files.
type ScheduledConversionAttachments interface {
	CopySessionAttachments(ctx context.Context, userID, sourceSessionID, targetSessionID string, attachments []model.Attachment) error
	RemoveSessionAttachments(ctx context.Context, userID, sessionID string) error
}

// ScheduledSessionConverter coordinates the stop guard, file preparation, and
// atomic database copy. It deliberately has no Redis or run-store dependency.
type ScheduledSessionConverter struct {
	store       ScheduledConversionStore
	attachments ScheduledConversionAttachments
	guard       func(ctx context.Context, sessionID string) (string, error)
}

func NewScheduledSessionConverter(store ScheduledConversionStore, attachments ScheduledConversionAttachments) *ScheduledSessionConverter {
	return &ScheduledSessionConverter{store: store, attachments: attachments}
}

// WithExecutionGuard installs the same authoritative stop-proof check used by
// scheduled-session deletion.
func (s *ScheduledSessionConverter) WithExecutionGuard(fn func(ctx context.Context, sessionID string) (string, error)) *ScheduledSessionConverter {
	s.guard = fn
	return s
}

// Convert returns the existing live copy or creates one new interactive copy.
func (s *ScheduledSessionConverter) Convert(ctx context.Context, userID, sourceSessionID string) (string, error) {
	plan, err := s.store.LookupScheduledConversion(ctx, sourceSessionID, userID)
	if errors.Is(err, mysql.ErrScheduledConversionNotFound) {
		return "", ErrScheduledSessionNotFound
	}
	if err != nil {
		return "", fmt.Errorf("scheduled session conversion: lookup: %w", err)
	}
	if plan == nil {
		return "", fmt.Errorf("scheduled session conversion: empty lookup result")
	}
	if plan.ExistingSessionID != "" {
		return plan.ExistingSessionID, nil
	}
	if s.guard != nil {
		reason, err := s.guard(ctx, sourceSessionID)
		if err != nil {
			return "", fmt.Errorf("scheduled session conversion: execution fact read: %w", err)
		}
		if reason != "" {
			return "", fmt.Errorf("%w: %s", ErrScheduledSessionActive, reason)
		}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("scheduled session conversion: mint target id: %w", err)
	}
	targetSessionID := id.String()
	prepared := false
	if len(plan.Attachments) > 0 {
		if s.attachments == nil {
			return "", fmt.Errorf("scheduled session conversion: attachment store is not configured")
		}
		if err := s.attachments.CopySessionAttachments(ctx, userID, sourceSessionID, targetSessionID, plan.Attachments); err != nil {
			return "", fmt.Errorf("scheduled session conversion: prepare attachments: %w", err)
		}
		prepared = true
	}

	result, err := s.store.ConvertScheduledSession(ctx, mysql.ScheduledConversion{
		SourceSessionID: sourceSessionID,
		TargetSessionID: targetSessionID,
		UserID:          userID,
		TraceID:         trace.FromContext(ctx),
	})
	if err != nil {
		if prepared && !errors.Is(err, mysql.ErrScheduledConversionOutcomeUnknown) {
			err = errors.Join(err, s.attachments.RemoveSessionAttachments(ctx, userID, targetSessionID))
		}
		if errors.Is(err, mysql.ErrScheduledConversionNotFound) {
			return "", ErrScheduledSessionNotFound
		}
		return "", fmt.Errorf("scheduled session conversion: copy: %w", err)
	}
	if result.SessionID == "" || (result.Created && result.SessionID != targetSessionID) {
		if prepared {
			err = s.attachments.RemoveSessionAttachments(ctx, userID, targetSessionID)
		}
		return "", errors.Join(fmt.Errorf("scheduled session conversion: invalid store result"), err)
	}
	if result.SessionID != targetSessionID && prepared {
		if err := s.attachments.RemoveSessionAttachments(ctx, userID, targetSessionID); err != nil {
			logger.FromContext(ctx).Warn("scheduled conversion losing attachment cleanup failed",
				zap.String("op", "scheduled_session.convert"), zap.String("session_id", targetSessionID), zap.Error(err))
		}
	}
	return result.SessionID, nil
}
