package config

import (
	"errors"
	"regexp"
)

var (
	yamlUnmarshalValue = regexp.MustCompile(`(?s)cannot unmarshal .+ into `)
	yamlDecodeValue    = regexp.MustCompile(`(?s)cannot decode .+ as a `)
	quotedErrorValue   = regexp.MustCompile("\"(?:\\\\.|[^\"\\\\])*\"|`[^`]*`|'[^']*'")
)

// RedactParseError removes value excerpts from YAML and configuration validation
// errors. It deliberately does not retain an unredacted cause in the error chain.
// File-compatible Load callers keep their original error semantics.
func RedactParseError(err error) error {
	message := yamlUnmarshalValue.ReplaceAllString(err.Error(), "cannot unmarshal [redacted] into ")
	message = yamlDecodeValue.ReplaceAllString(message, "cannot decode [redacted] as a ")
	return errors.New(quotedErrorValue.ReplaceAllString(message, "[redacted]"))
}
