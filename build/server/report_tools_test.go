package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
)

func TestReportSlug(t *testing.T) {
	cases := map[string]string{
		"Executive Summary — example.com": "executive-summary-examplecom",
		"  A/B  Test_Report  ":            "ab-test-report",
		"../../../etc/passwd":             "etcpasswd",
		"###":                             "report",
		"":                                "report",
	}
	for in, want := range cases {
		if got := reportSlug(in); got != want {
			t.Errorf("reportSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReportScopeFromRunInfo(t *testing.T) {
	taskID, convID := reportScope(agent.RunInfo{TaskID: 7, SessionID: "conv-31", AgentKey: "pentest"})
	if taskID == nil || *taskID != 7 || convID == nil || *convID != 31 {
		t.Fatalf("scope = %v, %v", taskID, convID)
	}
	taskID, convID = reportScope(agent.RunInfo{})
	if taskID != nil || convID != nil {
		t.Fatalf("empty run info should have no scope: %v, %v", taskID, convID)
	}
	_, convID = reportScope(agent.RunInfo{SessionID: "conv-not-a-number"})
	if convID != nil {
		t.Fatalf("malformed session id became a conversation: %v", *convID)
	}
}

// The host tools publish to PostgreSQL and write a clean copy under <data>/reports.
func TestPublishReportTool(t *testing.T) {
	skipWithoutDSN(t)
	dataDir := t.TempDir()
	m, err := NewManager(dataDir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // no background loops needed for a tool call
	s := New(ctx, m, t.TempDir(), dataDir, t.TempDir())
	t.Cleanup(func() { agent.SetToolResolve(nil) })

	// Both tools must survive ToolResolve for an agent with no binding row:
	// that is what lets a report requested in any chat be published.
	resolve := agent.ToolResolve()
	if resolve == nil {
		t.Fatal("ToolResolve was not wired")
	}
	host, _ := s.hostTools(context.Background())
	kept := resolve(context.Background(), "unbound_custom_agent", host)
	seen := map[string]bool{}
	for _, tool := range kept {
		seen[tool.Name()] = true
	}
	if !seen["publish_report"] || !seen["list_reports"] {
		t.Fatalf("report tools dropped for an unbound agent: %v", seen)
	}

	title := fmt.Sprintf("Executive assessment %d", time.Now().UnixNano())
	callCtx := agent.WithRunInfo(context.Background(), agent.RunInfo{SessionID: "conv-31", AgentKey: "pentest"})
	input := json.RawMessage(fmt.Sprintf(`{"title":%q,"kind":"executive","target":"example.com","summary":"two findings","content":"# Executive\n\nBody\n"}`, title))

	res, err := s.toolPublishReport().Call(callCtx, input, nil)
	if err != nil || res.IsError {
		t.Fatalf("publish_report: %v %s", err, res.Flatten())
	}
	var out struct {
		Action   string `json:"action"`
		ReportID int64  `json:"report_id"`
		Kind     string `json:"kind"`
		FilePath string `json:"file_path"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &out); err != nil {
		t.Fatalf("decode publish result %q: %v", res.Flatten(), err)
	}
	if out.Action != "created" || out.ReportID <= 0 || out.Kind != "executive" {
		t.Fatalf("unexpected publish result: %+v", out)
	}
	t.Cleanup(func() {
		_, _ = s.m.pg.DeleteReport(out.ReportID)
		if out.FilePath != "" {
			_ = s.removeReportCopy(out.FilePath)
		}
	})

	row, err := s.m.pg.GetReport(out.ReportID)
	if err != nil || row == nil {
		t.Fatalf("GetReport = %+v, %v", row, err)
	}
	if row.ConversationID == nil || *row.ConversationID != 31 || row.TaskID != nil {
		t.Fatalf("attribution = task %v conv %v, want conv 31 only", row.TaskID, row.ConversationID)
	}
	if row.AgentKey != "pentest" || row.Target != "example.com" || row.Content != "# Executive\n\nBody\n" {
		t.Fatalf("stored report = %+v", row)
	}
	if out.FilePath == "" || !strings.HasPrefix(out.FilePath, "reports/") {
		t.Fatalf("file_path = %q", out.FilePath)
	}
	copyPath := filepath.Join(dataDir, filepath.FromSlash(out.FilePath))
	data, err := os.ReadFile(copyPath)
	if err != nil || string(data) != row.Content {
		t.Fatalf("clean copy %s = %q, %v", copyPath, data, err)
	}

	// list_reports finds the published document (and never returns content).
	list, err := s.toolListReports().Call(context.Background(), json.RawMessage(fmt.Sprintf(`{"q":%q}`, title)), nil)
	if err != nil || list.IsError || !strings.Contains(list.Flatten(), fmt.Sprintf(`"id":%d`, out.ReportID)) {
		t.Fatalf("list_reports: %v %s", err, list.Flatten())
	}
	if strings.Contains(list.Flatten(), "Executive\\n\\nBody") {
		t.Fatalf("list_reports leaked document content: %s", list.Flatten())
	}

	// A follow-up with report_id updates the same row and refreshes its copy.
	updated, err := s.toolPublishReport().Call(callCtx,
		json.RawMessage(fmt.Sprintf(`{"report_id":%d,"title":%q,"kind":"technical","content":"# Revised\n"}`, out.ReportID, title)), nil)
	if err != nil || updated.IsError || !strings.Contains(updated.Flatten(), `"action":"updated"`) {
		t.Fatalf("update via publish_report: %v %s", err, updated.Flatten())
	}
	row, err = s.m.pg.GetReport(out.ReportID)
	if err != nil || row.Kind != "technical" || row.Content != "# Revised\n" {
		t.Fatalf("updated row = %+v, %v", row, err)
	}
	data, err = os.ReadFile(copyPath)
	if err != nil || string(data) != "# Revised\n" {
		t.Fatalf("clean copy not refreshed: %q, %v", data, err)
	}
}
