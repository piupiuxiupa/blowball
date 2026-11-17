package config

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactParseError_MultilineValues(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "decode",
			body: "yaml: cannot decode !!str `prefix`MAY_LEAK_SECRET\nsuffix` as a !!int",
			want: "yaml: cannot decode [redacted] as a !!int",
		},
		{
			name: "unmarshal",
			body: "yaml: cannot unmarshal !!str `prefix`MAY_LEAK_SECRET\nsuffix` into config.JWTConfig",
			want: "yaml: cannot unmarshal [redacted] into config.JWTConfig",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := RedactParseError(errors.New(tt.body))
			assert.EqualError(t, err, tt.want)
			assert.Nil(t, errors.Unwrap(err), "the sensitive cause must not be retained")
		})
	}
}
