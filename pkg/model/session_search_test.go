package model

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeSessionContentSearchQuery(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		expected  string
		wantError bool
	}{
		{name: "missing", input: "", wantError: true},
		{name: "whitespace", input: " \t\n", wantError: true},
		{name: "one ascii rune", input: "a", wantError: true},
		{name: "one cjk rune", input: "季", wantError: true},
		{name: "two runes", input: " 季度 ", expected: "季度"},
		{name: "english", input: " report ", expected: "report"},
		{name: "maximum runes", input: strings.Repeat("界", 100), expected: strings.Repeat("界", 100)},
		{name: "too many runes", input: strings.Repeat("界", 101), wantError: true},
		{name: "emoji counts as runes", input: "📊📈", expected: "📊📈"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeSessionContentSearchQuery(tt.input)
			if tt.wantError {
				assert.ErrorIs(t, err, ErrInvalidSessionContentSearchQuery)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
			assert.LessOrEqual(t, utf8.RuneCountInString(got), 100)
		})
	}
}

func TestNormalizeSessionContentSearchLimit(t *testing.T) {
	tests := []struct {
		name      string
		input     int
		expected  int
		wantError bool
	}{
		{name: "omitted uses default", input: 0, expected: 20},
		{name: "minimum", input: 1, expected: 1},
		{name: "maximum", input: 100, expected: 100},
		{name: "negative", input: -1, wantError: true},
		{name: "above maximum", input: 101, wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeSessionContentSearchLimit(tt.input)
			if tt.wantError {
				assert.ErrorIs(t, err, ErrInvalidSessionContentSearchLimit)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got)
		})
	}
}
