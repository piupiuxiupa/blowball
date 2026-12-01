package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/fs"
	"github.com/lush/blowball/pkg/store/mysql"
	"github.com/lush/blowball/pkg/trace"
)

type conversionStoreFake struct {
	plan         mysql.ScheduledConversionPlan
	lookupErr    error
	convertErr   error
	result       mysql.ScheduledConversionResult
	conversion   mysql.ScheduledConversion
	convertCalls int
	order        *[]string
}

func (f *conversionStoreFake) LookupScheduledConversion(_ context.Context, _, _ string) (*mysql.ScheduledConversionPlan, error) {
	if f.order != nil {
		*f.order = append(*f.order, "lookup")
	}
	if f.lookupErr != nil {
		return nil, f.lookupErr
	}
	plan := f.plan
	return &plan, nil
}

func (f *conversionStoreFake) ConvertScheduledSession(_ context.Context, conversion mysql.ScheduledConversion) (mysql.ScheduledConversionResult, error) {
	if f.order != nil {
		*f.order = append(*f.order, "convert")
	}
	f.conversion = conversion
	f.convertCalls++
	if f.convertErr != nil {
		return mysql.ScheduledConversionResult{}, f.convertErr
	}
	if f.result.SessionID == "" {
		return mysql.ScheduledConversionResult{SessionID: conversion.TargetSessionID, Created: true}, nil
	}
	return f.result, nil
}

func serviceConversionAttachment(sessionID string) model.Attachment {
	return model.Attachment{
		ID: "60000000-0000-7000-8000-000000000001", UserID: conversionServiceUserID,
		SessionID: &sessionID, Filename: "image.png", MIME: "image/png", Size: 4,
	}
}

const (
	conversionServiceUserID   = "10000000-0000-7000-8000-000000000001"
	conversionServiceSourceID = "20000000-0000-7000-8000-000000000001"
)

func TestScheduledSessionConverter_ExistingMappingSkipsGuardAndCopy(t *testing.T) {
	store := &conversionStoreFake{plan: mysql.ScheduledConversionPlan{ExistingSessionID: "existing-target"}}
	converter := NewScheduledSessionConverter(store, nil).WithExecutionGuard(func(context.Context, string) (string, error) {
		t.Fatal("an existing mapping must not re-read execution facts")
		return "", nil
	})
	got, err := converter.Convert(context.Background(), conversionServiceUserID, conversionServiceSourceID)
	require.NoError(t, err)
	assert.Equal(t, "existing-target", got)
	assert.Zero(t, store.convertCalls)
}

func TestScheduledSessionConverter_ValidatesSourceBeforeGuard(t *testing.T) {
	store := &conversionStoreFake{lookupErr: mysql.ErrScheduledConversionNotFound}
	guardCalls := 0
	converter := NewScheduledSessionConverter(store, nil).WithExecutionGuard(func(context.Context, string) (string, error) {
		guardCalls++
		return "", nil
	})
	_, err := converter.Convert(context.Background(), conversionServiceUserID, conversionServiceSourceID)
	assert.ErrorIs(t, err, ErrScheduledSessionNotFound)
	assert.Zero(t, guardCalls)
	assert.Zero(t, store.convertCalls)
}

func TestScheduledSessionConverter_ExecutionGuardFailsClosed(t *testing.T) {
	for _, reason := range []string{"running", "uncertain", "hold"} {
		t.Run(reason, func(t *testing.T) {
			store := &conversionStoreFake{}
			converter := NewScheduledSessionConverter(store, nil).WithExecutionGuard(func(context.Context, string) (string, error) {
				return reason, nil
			})
			_, err := converter.Convert(context.Background(), conversionServiceUserID, conversionServiceSourceID)
			assert.ErrorIs(t, err, ErrScheduledSessionActive)
			assert.Zero(t, store.convertCalls)
		})
	}
	t.Run("fact read error", func(t *testing.T) {
		store := &conversionStoreFake{}
		converter := NewScheduledSessionConverter(store, nil).WithExecutionGuard(func(context.Context, string) (string, error) {
			return "", errors.New("scheduler unavailable")
		})
		_, err := converter.Convert(context.Background(), conversionServiceUserID, conversionServiceSourceID)
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrScheduledSessionActive)
		assert.Zero(t, store.convertCalls)
	})
}

func TestScheduledSessionConverter_NoAttachmentsSkipsFilesystem(t *testing.T) {
	store := &conversionStoreFake{}
	converter := NewScheduledSessionConverter(store, nil)
	got, err := converter.Convert(context.Background(), conversionServiceUserID, conversionServiceSourceID)
	require.NoError(t, err)
	assert.Equal(t, store.conversion.TargetSessionID, got)
	assert.Equal(t, 1, store.convertCalls)
}

func TestScheduledSessionConverter_FileFirstAndFailureCleanup(t *testing.T) {
	for _, tc := range []struct {
		name        string
		writeSource bool
		convertErr  error
		result      mysql.ScheduledConversionResult
	}{
		{name: "success", writeSource: true},
		{name: "file failure", writeSource: false},
		{name: "database failure", writeSource: true, convertErr: errors.New("database failed")},
		{name: "concurrent winner", writeSource: true, result: mysql.ScheduledConversionResult{SessionID: "winner-target"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsStore, err := fs.New(t.TempDir())
			require.NoError(t, err)
			attachment := serviceConversionAttachment(conversionServiceSourceID)
			sourcePath := filepath.Join(fsStore.UserAttachmentDir(conversionServiceUserID, conversionServiceSourceID), attachment.ID+".png")
			if tc.writeSource {
				require.NoError(t, os.MkdirAll(filepath.Dir(sourcePath), 0o755))
				require.NoError(t, os.WriteFile(sourcePath, []byte("png!"), 0o644))
			}
			var order []string
			store := &conversionStoreFake{
				plan:       mysql.ScheduledConversionPlan{Attachments: []model.Attachment{attachment}},
				convertErr: tc.convertErr, result: tc.result, order: &order,
			}
			converter := NewScheduledSessionConverter(store, fsStore).WithExecutionGuard(func(context.Context, string) (string, error) {
				order = append(order, "guard")
				return "", nil
			})
			ctx := trace.WithContext(context.Background(), "conversion-request-trace")
			got, err := converter.Convert(ctx, conversionServiceUserID, conversionServiceSourceID)
			if tc.convertErr != nil || !tc.writeSource {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, []string{"lookup", "guard"}, order[:min(2, len(order))])
			if tc.writeSource {
				source, readErr := os.ReadFile(sourcePath)
				require.NoError(t, readErr)
				assert.Equal(t, []byte("png!"), source, "source bytes must never change")
			}
			if tc.name == "file failure" {
				assert.Zero(t, store.convertCalls)
				entries, readErr := os.ReadDir(filepath.Join(fsStore.Root(), conversionServiceUserID, "attachments"))
				require.NoError(t, readErr)
				assert.Empty(t, entries)
				return
			}
			require.Equal(t, []string{"lookup", "guard", "convert"}, order)
			targetDir := fsStore.UserAttachmentDir(conversionServiceUserID, store.conversion.TargetSessionID)
			assert.Equal(t, "conversion-request-trace", store.conversion.TraceID)
			switch tc.name {
			case "success":
				assert.Equal(t, store.conversion.TargetSessionID, got)
				target, readErr := os.ReadFile(filepath.Join(targetDir, attachment.ID+".png"))
				require.NoError(t, readErr)
				assert.Equal(t, []byte("png!"), target)
			case "database failure":
				_, statErr := os.Stat(targetDir)
				assert.True(t, os.IsNotExist(statErr), "database failure must clean prepared files")
			case "concurrent winner":
				assert.Equal(t, "winner-target", got)
				_, statErr := os.Stat(targetDir)
				assert.True(t, os.IsNotExist(statErr), "a losing attempt must clean its own target")
			}
		})
	}
}
