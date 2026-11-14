package main

import (
	"strings"
	"testing"
)

// TestParseServeArgs pins the bare-run CLI contract (split-service-configs):
// flags parse, defaults apply, and a bare word or an unknown flag (notably
// the removed --role) exits non-zero via an error.
func TestParseServeArgs(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantConfig string
		wantDir    string
		wantErr    string
	}{
		{name: "defaults", args: nil, wantConfig: "config.yaml", wantDir: "."},
		{name: "long flags", args: []string{"--config", "a.yaml", "--data-dir", "/d"}, wantConfig: "a.yaml", wantDir: "/d"},
		{name: "short flags", args: []string{"-f", "a.yaml", "-d", "/d"}, wantConfig: "a.yaml", wantDir: "/d"},
		{name: "unknown flag", args: []string{"--role", "agent"}, wantErr: "not defined"},
		{name: "bare word", args: []string{"frobnicate"}, wantErr: "unknown argument"},
		{name: "serve is not a subcommand", args: []string{"serve"}, wantErr: "unknown argument"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath, dataDir, err := parseServeArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if configPath != tt.wantConfig || dataDir != tt.wantDir {
				t.Fatalf("got (%q, %q), want (%q, %q)", configPath, dataDir, tt.wantConfig, tt.wantDir)
			}
		})
	}
}
