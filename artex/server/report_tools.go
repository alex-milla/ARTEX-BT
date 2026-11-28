package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/google/uuid"
)

// Report tools are a platform-wide capability, not a per-agent domain tool.
// They are deliberately NOT seeded into the tools table: ToolResolve passes
// tools without a row through to every agent, so a report requested in any chat
// (custom agents included) can always be published. The matching code-owned
// instruction is agent/report_rule.go.
func (s *Server) reportTools() []actool.CoreTool {
	return []actool.CoreTool{s.toolPublishReport(), s.toolListReports()}
}

func (s *Server) toolPublishReport() actool.CoreTool {
	return wrTool("publish_report",
		"Publish a Markdown deliverable (executive summary, technical assessment, remediation plan, etc.) so the operator can read, copy and download it from the GUI's Reports page. This is the delivery path for reports: do NOT deliver a report by only writing a .md file into the working directory. Set kind to executive / technical / remediation / general and pass the complete document as content. To revise a report you already published, pass its report_id.",
		objSchema(map[string]any{
			"title":     strParam("required: short report title"),
			"content":   strParam("required: the complete Markdown document"),
			"kind":      strParam("report type: executive | technical | remediation | general (default general)"),
			"target":    strParam("optional: target web/host/domain the report is about"),
			"summary":   strParam("optional: one or two lines shown in the GUI report list"),
			"report_id": map[string]any{"type": "integer", "description": "optional: id returned by a previous publish_report call; updates that report instead of creating a new one"},
		}, "title", "content"),
		func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Title    string          `json:"title"`
				Content  string          `json:"content"`
				Kind     string          `json:"kind"`
				Target   string          `json:"target"`
				Summary  string          `json:"summary"`
				ReportID json.RawMessage `json:"report_id"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf("invalid publish_report input: " + err.Error()), nil
			}
			// Attribution is taken from the run context, never from model input:
			// the agent cannot claim a different conversation or task.
			ri := agent.RunInfoFrom(ctx)
			taskID, conversationID := reportScope(ri)
			input := db.ReportInput{
				Title: a.Title, Kind: a.Kind, Target: a.Target, Summary: a.Summary,
				Content: a.Content, TaskID: taskID, ConversationID: conversationID,
				AgentKey: ri.AgentKey,
			}

			if id := parseProfileID(a.ReportID); id > 0 {
				existing, err := s.m.pg.GetReport(id)
				if err != nil {
					return actool.Errorf("read report: " + err.Error()), nil
				}
				if existing == nil {
					return actool.Errorf(fmt.Sprintf("report %d not found", id)), nil
				}
				updated, err := s.m.pg.UpdateReport(id, db.ReportPatch{
					Title: &input.Title, Kind: &input.Kind, Target: &input.Target,
					Summary: &input.Summary, Content: &input.Content,
				})
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				// Keep the clean copy in sync when one was written on publish.
				if err := s.writeReportCopy(updated.FilePath, updated.Content); err != nil {
					log.Printf("[reports] refresh copy of %d: %v", id, err)
				}
				return reportToolResult("updated", updated)
			}

			// Write the copy first so file_path can be stored with the row. A
			// failure here is not fatal: PostgreSQL remains the source of truth.
			filePath := s.writeNewReportCopy(input.Title, input.Content)
			input.FilePath = filePath
			created, err := s.m.pg.CreateReport(input)
			if err != nil {
				if filePath != "" {
					_ = s.removeReportCopy(filePath)
				}
				return actool.Errorf(err.Error()), nil
			}
			return reportToolResult("created", created)
		})
}

func (s *Server) toolListReports() actool.CoreTool {
	return roTool("list_reports",
		"List reports already published in ARTEX (id, title, kind, target, date). Use it before publishing a follow-up report so an existing document is updated with report_id instead of duplicated.",
		objSchema(map[string]any{
			"kind":  strParam("optional filter: executive | technical | remediation | general"),
			"q":     strParam("optional case-insensitive substring search in title, target and summary"),
			"limit": map[string]any{"type": "integer", "description": "maximum items to return (default 10, cap 20)"},
		}),
		func(_ context.Context, in json.RawMessage) (actool.Result, error) {
			var a struct {
				Kind  string `json:"kind"`
				Q     string `json:"q"`
				Limit int    `json:"limit"`
			}
			_ = json.Unmarshal(in, &a)
			if a.Limit <= 0 || a.Limit > 20 {
				a.Limit = 10
			}
			rows, err := s.m.pg.ListReports(db.ReportFilter{Kind: a.Kind, Q: a.Q, Limit: a.Limit})
			if err != nil {
				return actool.Errorf(err.Error()), nil
			}
			out := make([]map[string]any, 0, len(rows))
			for _, r := range rows {
				out = append(out, map[string]any{
					"id": r.ID, "title": r.Title, "kind": r.Kind, "target": r.Target,
					"created_at": r.CreatedAt.UTC().Format(time.RFC3339),
				})
			}
			return jsonResult(map[string]any{
				"reports": out,
				"note":    "Pass an id as report_id to publish_report to update that report.",
			})
		})
}

func reportToolResult(action string, r *db.Report) (actool.Result, error) {
	return jsonResult(map[string]any{
		"action":    action,
		"report_id": r.ID,
		"title":     r.Title,
		"kind":      r.Kind,
		"target":    r.Target,
		"file_path": r.FilePath,
		"message":   fmt.Sprintf("Report published to the ARTEX Reports section (id=%d); the operator can open, copy and download it from the GUI.", r.ID),
	})
}

// reportScope maps the run's attribution to report columns. "conv-31" becomes
// conversation_id 31; a task run contributes task_id. Both are optional.
func reportScope(ri agent.RunInfo) (taskID, conversationID *int64) {
	if ri.TaskID > 0 {
		id := ri.TaskID
		taskID = &id
	}
	if strings.HasPrefix(ri.SessionID, "conv-") {
		if id, err := strconv.ParseInt(strings.TrimPrefix(ri.SessionID, "conv-"), 10, 64); err == nil && id > 0 {
			conversationID = &id
		}
	}
	return taskID, conversationID
}

// reportSlug builds the safe filename fragment of a published report. The
// server generates the rest of the name, so no model-supplied character ever
// reaches the filesystem path.
func reportSlug(title string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_':
			if s := b.String(); s != "" && !strings.HasSuffix(s, "-") {
				b.WriteByte('-')
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "report"
	}
	return slug
}

// writeNewReportCopy stores a clean .md copy under <data>/reports and returns
// its data-relative path. resolveWithinRoot keeps the write inside the data
// directory even if the reports directory was replaced by a symlink.
func (s *Server) writeNewReportCopy(title, content string) string {
	name := fmt.Sprintf("%s-%s-%s.md", time.Now().Format("20060102-150405"), reportSlug(title), strings.ReplaceAll(uuid.NewString(), "-", "")[:12])
	rel := "reports/" + name
	cp, err := resolveWithinRoot(s.m.dir, rel, false)
	if err != nil {
		log.Printf("[reports] resolve copy path: %v", err)
		return ""
	}
	if err := os.MkdirAll(filepath.Dir(cp.realPath), 0o755); err != nil {
		log.Printf("[reports] create copy directory: %v", err)
		return ""
	}
	if err := os.WriteFile(cp.realPath, []byte(content), 0o644); err != nil {
		log.Printf("[reports] write copy: %v", err)
		return ""
	}
	return rel
}

func (s *Server) writeReportCopy(rel, content string) error {
	if rel == "" {
		return nil
	}
	cp, err := resolveWithinRoot(s.m.dir, rel, false)
	if err != nil {
		return err
	}
	return os.WriteFile(cp.realPath, []byte(content), 0o644)
}

func (s *Server) removeReportCopy(rel string) error {
	if rel == "" {
		return nil
	}
	cp, err := resolveWithinRoot(s.m.dir, rel, false)
	if err != nil {
		return err
	}
	return os.Remove(cp.realPath)
}
