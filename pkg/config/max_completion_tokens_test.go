package config

import (
	"fmt"
	"strings"
	"testing"
)

// TestLoad_AgentMaxTokensResidualRejected keeps the legacy-agent migration
// pointer after quotas move from YAML to model_catalog_entries.
func TestLoad_AgentMaxTokensResidualRejected(t *testing.T) {
	for _, agent := range []string{"confucius", "chongzhi", "liang"} {
		for _, line := range []string{"max_tokens: 8192", "max_tokens: 0", "max_tokens:"} {
			t.Run(agent+"/"+line, func(t *testing.T) {
				body := fmt.Sprintf(validBaseYAML, "")
				if agent == "confucius" {
					body = strings.Replace(body,
						`system_prompt: "you are confucius"`,
						`system_prompt: "you are confucius"`+"\n    "+line, 1)
				} else {
					body += fmt.Sprintf("  %s:\n    name: %s\n    system_prompt: legacy\n    %s\n", agent, agent, line)
				}
				_, err := Load(writeTempYAML(t, body), RoleAgent)
				if err == nil {
					t.Fatalf("Load accepted residual agents.%s.%s; want migration error", agent, line)
				}
				for _, fragment := range []string{
					fmt.Sprintf("agents.%s", agent),
					"max_tokens",
					"model_catalog_entries.max_completion_tokens",
				} {
					if !strings.Contains(err.Error(), fragment) {
						t.Errorf("error %q does not contain %q", err, fragment)
					}
				}
				if agent != "confucius" && !strings.Contains(err.Error(), "was removed by dynamic-subagents") {
					t.Errorf("error %q omits the legacy role-section migration", err)
				}
			})
		}
	}
}
