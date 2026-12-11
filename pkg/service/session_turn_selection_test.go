package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

func TestSessionService_RecordTurnSelection(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   model.TurnSelection
		want model.TurnSelection
	}{
		{
			name: "raw axes are trimmed and the format passes through",
			in:   model.TurnSelection{Model: " glm-5.3\t", ReasoningEffort: " high ", OutputFormat: "docx", CiteSources: true},
			want: model.TurnSelection{Model: "glm-5.3", ReasoningEffort: "high", OutputFormat: "docx", CiteSources: true},
		},
		{
			name: "blank axes stay unspecified",
			in:   model.TurnSelection{Model: "   ", ReasoningEffort: "\t\n"},
			want: model.TurnSelection{},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeMySQLStore{}
			svc := NewSessionService(SessionDeps{MySQL: store})

			require.NoError(t, svc.RecordTurnSelection(context.Background(), "session-1", tc.in))

			assert.Equal(t, 1, store.updateTurnSelectionCalls)
			assert.Equal(t, "session-1", store.updateTurnSelectionID)
			assert.Equal(t, tc.want, store.updateTurnSelectionArg)
		})
	}
}

func TestSessionService_RecordTurnSelectionWrapsStoreErrors(t *testing.T) {
	unavailable := errors.New("sessions table unavailable")
	store := &fakeMySQLStore{updateTurnSelectionErr: unavailable}
	svc := NewSessionService(SessionDeps{MySQL: store})

	err := svc.RecordTurnSelection(context.Background(), "session-1", model.TurnSelection{Model: "glm-5.3"})

	require.ErrorIs(t, err, unavailable)
	assert.ErrorContains(t, err, "session.record_turn_selection")
}
