package agent

import (
	"strings"
	"testing"
)

// The report rule is a code-owned tail: an operator editing a prompt body in
// the database must not be able to remove the instruction that says where
// deliverables belong.
func TestReportRuleInCodeOwnedPromptTails(t *testing.T) {
	tails := map[string]string{
		"chat":         chatWorkDirSpec("/data/sessions/conv-31"),
		"main/planner": artifactSpec("/data/tasks/7/main"),
		"worker":       workerArtifactSpec("/data/tasks/7/i3"),
	}
	for name, got := range tails {
		for _, want := range []string{"publish_report", "list_reports", "Reports page", "Writing a .md file into the working directory alone"} {
			if !strings.Contains(got, want) {
				t.Errorf("%s tail is missing %q: %s", name, want, got)
			}
		}
	}
}

func TestReportRuleSurvivesPromptOverride(t *testing.T) {
	t.Cleanup(func() { SetPromptOverride(nil) })
	SetPromptOverride(func(string) (string, bool) { return "Operator BODY", true })

	for name, got := range map[string]string{
		"chat":    chatSystem("pentest", "/data", "/data/sessions/conv-31"),
		"planner": plannerSystem("goal", "/data", "/data"),
		"worker":  workerSystem("", "", "/data", "/data/tasks/7/main"),
	} {
		if !strings.Contains(got, "publish_report") {
			t.Errorf("%s system prompt lost the report rule: %s", name, got)
		}
	}
}
