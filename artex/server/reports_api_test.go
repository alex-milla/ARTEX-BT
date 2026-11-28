package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

func TestReportScopeFromWorkspacePath(t *testing.T) {
	taskID, convID := reportScopeFromWorkspacePath("sessions/conv-31/technical_report.md")
	if taskID != nil || convID == nil || *convID != 31 {
		t.Fatalf("session path scope = %v, %v", taskID, convID)
	}
	taskID, convID = reportScopeFromWorkspacePath("tasks/12/main/report.md")
	if taskID == nil || *taskID != 12 || convID != nil {
		t.Fatalf("task path scope = %v, %v", taskID, convID)
	}
	taskID, convID = reportScopeFromWorkspacePath("drafts/abc/report.md")
	if taskID != nil || convID != nil {
		t.Fatalf("unattributed path scope = %v, %v", taskID, convID)
	}
}

func TestReportsAPI(t *testing.T) {
	skipWithoutDSN(t)
	dataDir := t.TempDir()
	m, err := NewManager(dataDir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // no background loops needed for HTTP handler tests
	s := New(ctx, m, t.TempDir(), dataDir, t.TempDir())
	t.Cleanup(func() { agent.SetToolResolve(nil) })

	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	cleanupReport := func(r *db.Report) {
		_, _ = s.m.pg.DeleteReport(r.ID)
		if r.FilePath != "" {
			_ = s.removeReportCopy(r.FilePath)
		}
	}

	if rec := do(http.MethodGet, "/api/reports", "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list = %d, want 401", rec.Code)
	}

	title := fmt.Sprintf("API report %d", time.Now().UnixNano())
	content := "# API report\n\nBody\n"
	body, _ := json.Marshal(map[string]any{
		"title": title, "kind": "technical", "target": "example.com",
		"summary": "short", "content": content,
	})
	rec := do(http.MethodPost, "/api/reports", string(body), true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var created db.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupReport(&created) })
	if created.Kind != "technical" || created.Content != content || created.ID <= 0 {
		t.Fatalf("created report = %+v", created)
	}

	// The list carries metadata but never the document body.
	listPath := "/api/reports?kind=technical&q=" + url.QueryEscape(title)
	listRec := do(http.MethodGet, listPath, "", true)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", listRec.Code, listRec.Body.String())
	}
	var list struct {
		Reports []map[string]any `json:"reports"`
		Total   int64            `json:"total"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total < 1 || len(list.Reports) == 0 {
		t.Fatalf("list = %+v", list)
	}
	found := false
	for _, item := range list.Reports {
		if n, ok := item["id"].(float64); ok && int64(n) == created.ID {
			found = true
			if _, hasContent := item["content"]; hasContent {
				t.Fatalf("list leaked content: %v", item)
			}
		}
	}
	if !found {
		t.Fatalf("created report missing from list: %s", listRec.Body.String())
	}

	detail := do(http.MethodGet, fmt.Sprintf("/api/reports/%d", created.ID), "", true)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail = %d: %s", detail.Code, detail.Body.String())
	}
	var detailRow db.Report
	if err := json.Unmarshal(detail.Body.Bytes(), &detailRow); err != nil {
		t.Fatal(err)
	}
	if detailRow.Content != content {
		t.Fatalf("detail content = %q", detailRow.Content)
	}

	patchBody, _ := json.Marshal(map[string]any{"kind": "executive", "content": "# Revised\n"})
	patched := do(http.MethodPatch, fmt.Sprintf("/api/reports/%d", created.ID), string(patchBody), true)
	if patched.Code != http.StatusOK || !strings.Contains(patched.Body.String(), "# Revised") {
		t.Fatalf("patch = %d: %s", patched.Code, patched.Body.String())
	}
	row, err := s.m.pg.GetReport(created.ID)
	if err != nil || row.Kind != "executive" || row.Content != "# Revised\n" {
		t.Fatalf("patched row = %+v, %v", row, err)
	}
	if created.FilePath != "" {
		data, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(created.FilePath)))
		if err != nil || string(data) != "# Revised\n" {
			t.Fatalf("clean copy after patch = %q, %v", data, err)
		}
	}

	download := do(http.MethodGet, fmt.Sprintf("/api/reports/%d/download", created.ID), "", true)
	if download.Code != http.StatusOK || !strings.Contains(download.Header().Get("Content-Disposition"), "attachment") ||
		download.Body.String() != "# Revised\n" {
		t.Fatalf("download = %d %s %q", download.Code, download.Header().Get("Content-Disposition"), download.Body.String())
	}

	// Import a report that an agent left in a chat session's working directory.
	conv, err := s.m.pg.CreateConversationGated("pentest", "Chat with report", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteConversation(conv.ID) })
	sessionRel := fmt.Sprintf("sessions/conv-%d", conv.ID)
	sessionDir := filepath.Join(dataDir, filepath.FromSlash(sessionRel))
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(sessionDir, "executive-summary.md")
	if err := os.WriteFile(sourcePath, []byte("# Imported\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	importBody, _ := json.Marshal(map[string]any{"path": sessionRel + "/executive-summary.md", "target": "example.org"})
	importedRec := do(http.MethodPost, "/api/reports/import-workspace", string(importBody), true)
	if importedRec.Code != http.StatusCreated {
		t.Fatalf("import = %d: %s", importedRec.Code, importedRec.Body.String())
	}
	var imported db.Report
	if err := json.Unmarshal(importedRec.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupReport(&imported) })
	if imported.Kind != db.ReportKindExecutive || imported.Content != "# Imported\n" ||
		imported.SourcePath != sessionRel+"/executive-summary.md" {
		t.Fatalf("imported report = %+v", imported)
	}
	if imported.ConversationID == nil || *imported.ConversationID != conv.ID || imported.AgentKey != "pentest" {
		t.Fatalf("imported attribution = conv %v agent %q, want %d / pentest", imported.ConversationID, imported.AgentKey, conv.ID)
	}

	// The import dialog can discover the file and sees it as already imported.
	discover := do(http.MethodGet, "/api/reports/importable", "", true)
	if discover.Code != http.StatusOK {
		t.Fatalf("importable = %d: %s", discover.Code, discover.Body.String())
	}
	var discovered struct {
		Files []importableReportFile `json:"files"`
	}
	if err := json.Unmarshal(discover.Body.Bytes(), &discovered); err != nil {
		t.Fatal(err)
	}
	seen := false
	for _, f := range discovered.Files {
		if f.Path == sessionRel+"/executive-summary.md" {
			seen = true
			if f.ConversationID == nil || *f.ConversationID != conv.ID || !f.Imported {
				t.Fatalf("discovered file = %+v", f)
			}
		}
	}
	if !seen {
		t.Fatalf("imported file missing from discovery: %s", discover.Body.String())
	}

	// A task work directory is attributed to its task even before importing.
	taskDir := filepath.Join(dataDir, "tasks", "777", "main")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "technical.md"), []byte("# Task report\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	taskImportBody, _ := json.Marshal(map[string]any{"path": "tasks/777/main/technical.md"})
	taskRec := do(http.MethodPost, "/api/reports/import-workspace", string(taskImportBody), true)
	if taskRec.Code != http.StatusCreated {
		t.Fatalf("task import = %d: %s", taskRec.Code, taskRec.Body.String())
	}
	var taskReport db.Report
	if err := json.Unmarshal(taskRec.Body.Bytes(), &taskReport); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupReport(&taskReport) })
	if taskReport.TaskID == nil || *taskReport.TaskID != 777 || taskReport.ConversationID != nil {
		t.Fatalf("task import attribution = %+v", taskReport)
	}

	// Workspace confinement still applies to the import path.
	bad := do(http.MethodPost, "/api/reports/import-workspace", `{"path":"../../etc/passwd"}`, true)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("escaping import path = %d: %s", bad.Code, bad.Body.String())
	}

	deleted := do(http.MethodDelete, fmt.Sprintf("/api/reports/%d", created.ID), "", true)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete = %d: %s", deleted.Code, deleted.Body.String())
	}
	if gone := do(http.MethodGet, fmt.Sprintf("/api/reports/%d", created.ID), "", true); gone.Code != http.StatusNotFound {
		t.Fatalf("get after delete = %d", gone.Code)
	}
}
