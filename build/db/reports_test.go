package db

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The validation tests are pure: they run even when no PostgreSQL is configured.
func TestReportInputNormalization(t *testing.T) {
	convID := int64(31)
	taskID := int64(0) // zero means "no task"
	in, err := normalizeReportInput(ReportInput{
		Title:          "  Executive   summary  ",
		Kind:           " EXECUTIVE ",
		Target:         "  example.com ",
		Summary:        "  two key findings  ",
		Content:        "# Report\n\nBody with trailing blank line\n",
		FilePath:       `reports/42-report.md`,
		SourcePath:     `sessions\conv-31\report.md`,
		TaskID:         &taskID,
		ConversationID: &convID,
		AgentKey:       " pentest ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if in.Title != "Executive summary" || in.Kind != ReportKindExecutive || in.Target != "example.com" || in.Summary != "two key findings" {
		t.Fatalf("normalization mismatch: %+v", in)
	}
	if in.Content != "# Report\n\nBody with trailing blank line\n" {
		t.Fatalf("content was rewritten: %q", in.Content)
	}
	if in.FilePath != "reports/42-report.md" || in.SourcePath != "sessions/conv-31/report.md" {
		t.Fatalf("paths were not normalized: %+v", in)
	}
	if in.TaskID != nil {
		t.Fatalf("task id 0 should normalize to nil, got %v", *in.TaskID)
	}
	if in.ConversationID == nil || *in.ConversationID != 31 {
		t.Fatalf("conversation id lost: %+v", in.ConversationID)
	}
	if in.AgentKey != "pentest" {
		t.Fatalf("agent key = %q", in.AgentKey)
	}

	emptyKind, err := normalizeReportInput(ReportInput{Title: "t", Content: "body"})
	if err != nil || emptyKind.Kind != ReportKindGeneral {
		t.Fatalf("empty kind: %+v, %v", emptyKind, err)
	}
}

func TestReportInputRejectsBadValues(t *testing.T) {
	cases := []struct {
		name string
		in   ReportInput
	}{
		{"empty title", ReportInput{Title: "  ", Content: "body"}},
		{"long title", ReportInput{Title: strings.Repeat("x", MaxReportTitleRunes+1), Content: "body"}},
		{"unknown kind", ReportInput{Title: "t", Kind: "marketing", Content: "body"}},
		{"empty content", ReportInput{Title: "t", Content: " \n "}},
		{"long content", ReportInput{Title: "t", Content: strings.Repeat("x", MaxReportContentBytes+1)}},
		{"long target", ReportInput{Title: "t", Content: "body", Target: strings.Repeat("x", MaxReportTargetRunes+1)}},
		{"absolute file path", ReportInput{Title: "t", Content: "body", FilePath: "/etc/passwd"}},
		{"escaping source path", ReportInput{Title: "t", Content: "body", SourcePath: "../keys/jwt.key"}},
		{"nul in path", ReportInput{Title: "t", Content: "body", FilePath: "reports/a\x00b.md"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := normalizeReportInput(tc.in); !errors.Is(err, ErrReportInvalid) {
				t.Fatalf("error = %v, want %v", err, ErrReportInvalid)
			}
		})
	}
}

func TestReportFilterValidation(t *testing.T) {
	if _, _, err := reportWhere(ReportFilter{Kind: "unknown"}); !errors.Is(err, ErrReportInvalid) {
		t.Fatalf("unknown kind error = %v", err)
	}
	if _, err := normalizeReportPage(ReportFilter{Offset: -1}); !errors.Is(err, ErrReportInvalid) {
		t.Fatalf("negative offset error = %v", err)
	}
	page, err := normalizeReportPage(ReportFilter{Limit: MaxReportListLimit + 50})
	if err != nil || page.Limit != MaxReportListLimit {
		t.Fatalf("limit clamp = %d, %v", page.Limit, err)
	}
	page, err = normalizeReportPage(ReportFilter{})
	if err != nil || page.Limit != DefaultReportListLimit {
		t.Fatalf("default limit = %d, %v", page.Limit, err)
	}
	if got := reportLike("50%_x\\y"); got != "%50\\%\\_x\\\\y%" {
		t.Fatalf("reportLike = %q", got)
	}

	where, args, err := reportWhere(ReportFilter{Kind: "technical", Q: "example", TaskID: ptrInt64(7)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(where, "kind=$1") || !strings.Contains(where, "ESCAPE") || !strings.Contains(where, "task_id=$3") {
		t.Fatalf("unexpected where clause: %s", where)
	}
	if len(args) != 3 {
		t.Fatalf("args = %v", args)
	}
}

func ptrInt64(v int64) *int64 { return &v }

func TestReportCRUD(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	// Registered first so it runs last, after the row cleanup below.
	t.Cleanup(func() { d.Close() })

	marker := fmt.Sprintf("exec assessment %d", time.Now().UnixNano())
	convID := int64(31)
	created, err := d.CreateReport(ReportInput{
		Title:          marker,
		Kind:           ReportKindExecutive,
		Target:         "example.com",
		Summary:        "short summary",
		Content:        "# Executive summary\n\nBody\n",
		SourcePath:     "sessions/conv-31/executive.md",
		ConversationID: &convID,
		AgentKey:       "pentest",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := d.DeleteReport(created.ID)
		cleanupErr(t, "report", err)
	})
	if created.ID <= 0 || created.CreatedAt.IsZero() || created.Kind != ReportKindExecutive {
		t.Fatalf("unexpected created report: %+v", created)
	}
	if created.ConversationID == nil || *created.ConversationID != convID || created.SourcePath != "sessions/conv-31/executive.md" {
		t.Fatalf("attribution lost: %+v", created)
	}
	exists, err := d.ReportExistsBySourcePath(created.SourcePath)
	if err != nil || !exists {
		t.Fatalf("ReportExistsBySourcePath = %v, %v", exists, err)
	}
	exists, err = d.ReportExistsBySourcePath("sessions/conv-31/other.md")
	if err != nil || exists {
		t.Fatalf("ReportExistsBySourcePath(other) = %v, %v", exists, err)
	}

	got, err := d.GetReport(created.ID)
	if err != nil || got == nil || got.Title != marker || got.Content != "# Executive summary\n\nBody\n" {
		t.Fatalf("GetReport = %+v, %v", got, err)
	}

	listed, err := d.ListReports(ReportFilter{Kind: ReportKindExecutive, Q: marker, ConversationID: &convID})
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("ListReports = %+v, %v", listed, err)
	}
	n, err := d.CountReports(ReportFilter{Kind: ReportKindExecutive, Q: marker})
	if err != nil || n != 1 {
		t.Fatalf("CountReports = %d, %v", n, err)
	}

	newTitle := marker + " revised"
	newContent := "# Revised\n"
	updated, err := d.UpdateReport(created.ID, ReportPatch{Title: &newTitle, Content: &newContent, Kind: ptrString(ReportKindTechnical)})
	if err != nil || updated.Title != newTitle || updated.Content != newContent || updated.Kind != ReportKindTechnical {
		t.Fatalf("UpdateReport = %+v, %v", updated, err)
	}
	if updated.SourcePath != created.SourcePath || updated.AgentKey != "pentest" {
		t.Fatalf("immutable provenance changed: %+v", updated)
	}

	if _, err := d.UpdateReport(created.ID, ReportPatch{}); !errors.Is(err, ErrReportInvalid) {
		t.Fatalf("empty patch error = %v", err)
	}
	if _, err := d.UpdateReport(0, ReportPatch{Title: &newTitle}); !errors.Is(err, ErrReportNotFound) {
		t.Fatalf("missing update error = %v", err)
	}

	deleted, err := d.DeleteReport(created.ID)
	if err != nil || !deleted {
		t.Fatalf("DeleteReport = %v, %v", deleted, err)
	}
	deleted, err = d.DeleteReport(created.ID)
	if err != nil || deleted {
		t.Fatalf("second DeleteReport = %v, %v", deleted, err)
	}
	got, err = d.GetReport(created.ID)
	if err != nil || got != nil {
		t.Fatalf("GetReport after delete = %+v, %v", got, err)
	}
	exists, err = d.ReportExistsBySourcePath(created.SourcePath)
	if err != nil || exists {
		t.Fatalf("ReportExistsBySourcePath after delete = %v, %v", exists, err)
	}
}

func ptrString(v string) *string { return &v }
