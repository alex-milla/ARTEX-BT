package server

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

// HTTP API for published reports. The agent path is publish_report (see
// report_tools.go); these routes let the GUI list, read, edit, download and
// import the same rows without touching <data>/sessions/conv-<id> by hand.

const (
	maxReportRequestBytes    = 8 << 20 // headroom over the 4 MiB document cap in db/reports.go
	defaultReportPageSize    = 50
	maxImportableReportFiles = 200
)

var (
	reportSessionPathRE = regexp.MustCompile(`^sessions/conv-([0-9]+)(?:/|$)`)
	reportTaskPathRE    = regexp.MustCompile(`^tasks/([0-9]+)(?:/|$)`)
)

// reportScopeFromWorkspacePath reads the attribution a file already carries in
// its path: sessions/conv-31/... was produced by chat 31, tasks/12/... by task 12.
func reportScopeFromWorkspacePath(rel string) (taskID, conversationID *int64) {
	if m := reportSessionPathRE.FindStringSubmatch(rel); m != nil {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil && id > 0 {
			conversationID = &id
		}
	}
	if m := reportTaskPathRE.FindStringSubmatch(rel); m != nil {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil && id > 0 {
			taskID = &id
		}
	}
	return taskID, conversationID
}

// reportListItem is the list payload: content is deliberately left out so a
// page of reports does not materialise every document.
type reportListItem struct {
	ID             int64     `json:"id"`
	Title          string    `json:"title"`
	Kind           string    `json:"kind"`
	Target         string    `json:"target"`
	Summary        string    `json:"summary"`
	FilePath       string    `json:"file_path"`
	SourcePath     string    `json:"source_path"`
	TaskID         *int64    `json:"task_id"`
	ConversationID *int64    `json:"conversation_id"`
	AgentKey       string    `json:"agent_key"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func reportListItemOf(r *db.Report) reportListItem {
	return reportListItem{
		ID: r.ID, Title: r.Title, Kind: r.Kind, Target: r.Target,
		Summary: r.Summary, FilePath: r.FilePath, SourcePath: r.SourcePath,
		TaskID: r.TaskID, ConversationID: r.ConversationID, AgentKey: r.AgentKey,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func decodeReportRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxReportRequestBytes)
	if err := decode(w, r, value); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return false
	}
	return true
}

func writeReportError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrReportInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, db.ErrReportNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, err.Error())
	}
}

func optionalReportID(w http.ResponseWriter, raw string, name string) (*int64, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid "+name)
		return nil, false
	}
	return &id, true
}

// GET /api/reports — newest first, with optional type/text/attribution filters.
func (s *Server) listReports(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	q := r.URL.Query()
	taskID, ok := optionalReportID(w, q.Get("task_id"), "task_id")
	if !ok {
		return
	}
	conversationID, ok := optionalReportID(w, q.Get("conversation_id"), "conversation_id")
	if !ok {
		return
	}
	limit := atoiDefault(q.Get("limit"), defaultReportPageSize)
	if limit <= 0 || limit > db.MaxReportListLimit {
		limit = defaultReportPageSize
	}
	offset := atoiDefault(q.Get("offset"), 0)
	if offset < 0 {
		writeErr(w, http.StatusBadRequest, "invalid offset")
		return
	}
	filter := db.ReportFilter{
		Kind: q.Get("kind"), Q: q.Get("q"), TaskID: taskID,
		ConversationID: conversationID, Limit: limit, Offset: offset,
	}
	rows, err := pg.ListReports(filter)
	if err != nil {
		writeReportError(w, err)
		return
	}
	total, err := pg.CountReports(filter)
	if err != nil {
		writeReportError(w, err)
		return
	}
	items := make([]reportListItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, reportListItemOf(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reports": items, "total": total, "limit": limit, "offset": offset,
	})
}

// GET /api/reports/{id} — full document (including Markdown content).
func (s *Server) getReportDoc(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad report id")
		return
	}
	row, err := pg.GetReport(id)
	if err != nil {
		writeReportError(w, err)
		return
	}
	if row == nil {
		writeErr(w, http.StatusNotFound, "report not found")
		return
	}
	writeJSON(w, http.StatusOK, row)
}

// POST /api/reports — create a report manually from the GUI.
func (s *Server) createReportDoc(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Title   string `json:"title"`
		Kind    string `json:"kind"`
		Target  string `json:"target"`
		Summary string `json:"summary"`
		Content string `json:"content"`
	}
	if !decodeReportRequest(w, r, &req) {
		return
	}
	in := db.ReportInput{
		Title: req.Title, Kind: req.Kind, Target: req.Target,
		Summary: req.Summary, Content: req.Content,
	}
	in.FilePath = s.writeNewReportCopy(in.Title, in.Content)
	row, err := pg.CreateReport(in)
	if err != nil {
		if in.FilePath != "" {
			_ = s.removeReportCopy(in.FilePath)
		}
		writeReportError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, row)
}

// PATCH /api/reports/{id} — only the supplied fields are changed.
func (s *Server) updateReportDoc(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad report id")
		return
	}
	var req struct {
		Title   *string `json:"title"`
		Kind    *string `json:"kind"`
		Target  *string `json:"target"`
		Summary *string `json:"summary"`
		Content *string `json:"content"`
	}
	if !decodeReportRequest(w, r, &req) {
		return
	}
	row, err := pg.UpdateReport(id, db.ReportPatch{
		Title: req.Title, Kind: req.Kind, Target: req.Target,
		Summary: req.Summary, Content: req.Content,
	})
	if err != nil {
		writeReportError(w, err)
		return
	}
	if req.Content != nil {
		if err := s.writeReportCopy(row.FilePath, row.Content); err != nil {
			log.Printf("[reports] refresh copy of %d: %v", id, err)
		}
	}
	writeJSON(w, http.StatusOK, row)
}

// DELETE /api/reports/{id} — removes the row and its clean copy.
func (s *Server) deleteReportDoc(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad report id")
		return
	}
	row, err := pg.GetReport(id)
	if err != nil {
		writeReportError(w, err)
		return
	}
	deleted, err := pg.DeleteReport(id)
	if err != nil {
		writeReportError(w, err)
		return
	}
	if !deleted {
		writeErr(w, http.StatusNotFound, "report not found")
		return
	}
	if row != nil && row.FilePath != "" {
		if err := s.removeReportCopy(row.FilePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("[reports] remove copy of %d: %v", id, err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

// GET /api/reports/{id}/download — stream the Markdown as a .md attachment.
func (s *Server) downloadReportDoc(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad report id")
		return
	}
	row, err := pg.GetReport(id)
	if err != nil {
		writeReportError(w, err)
		return
	}
	if row == nil {
		writeErr(w, http.StatusNotFound, "report not found")
		return
	}
	name := reportSlug(row.Title) + ".md"
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeFilename(name)+"\"; filename*=UTF-8''"+url.PathEscape(name))
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, row.Content)
}

// importableReportFile is one candidate shown by the GUI's import dialog.
type importableReportFile struct {
	Path           string `json:"path"`
	Name           string `json:"name"`
	ConversationID *int64 `json:"conversation_id,omitempty"`
	TaskID         *int64 `json:"task_id,omitempty"`
	Size           int64  `json:"size"`
	MTime          int64  `json:"mtime"`
	Imported       bool   `json:"imported"`
}

// GET /api/reports/importable — list .md files the agents left under sessions/
// and tasks/, newest first, so the operator can pick one instead of typing a
// workspace path. Symlinks are not followed (WalkDir uses Lstat), and files
// over the report size cap are skipped.
func (s *Server) listImportableReports(w http.ResponseWriter, _ *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	out := []importableReportFile{}
	seen := map[string]bool{}
	for _, rootName := range []string{"sessions", "tasks"} {
		root := filepath.Join(s.m.dir, rootName)
		if _, err := os.Stat(root); err != nil {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entry: skip it, keep scanning the rest
			}
			if d.IsDir() {
				name := d.Name()
				if strings.HasPrefix(name, ".") || name == "uploads" || name == "cmd-output" {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".md") {
				return nil
			}
			fi, err := d.Info()
			if err != nil || !fi.Mode().IsRegular() || fi.Size() > int64(db.MaxReportContentBytes) {
				return nil
			}
			rel := s.wsRel(path)
			if rel == "" || seen[rel] {
				return nil
			}
			taskID, conversationID := reportScopeFromWorkspacePath(rel)
			imported, err := pg.ReportExistsBySourcePath(rel)
			if err != nil {
				log.Printf("[reports] check imported source %s: %v", rel, err)
			}
			seen[rel] = true
			out = append(out, importableReportFile{
				Path: rel, Name: d.Name(), TaskID: taskID, ConversationID: conversationID,
				Size: fi.Size(), MTime: fi.ModTime().UnixMilli(), Imported: imported,
			})
			if len(out) >= maxImportableReportFiles {
				return fs.SkipAll
			}
			return nil
		})
		if len(out) >= maxImportableReportFiles {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MTime > out[j].MTime })
	writeJSON(w, http.StatusOK, map[string]any{"files": out})
}

// POST /api/reports/import-workspace — rescue a .md that an agent left in the
// workspace (e.g. sessions/conv-31/report.md) into the Reports section. The
// path goes through the same confinement as the workspace file manager.
func (s *Server) importWorkspaceReport(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		Path   string `json:"path"`
		Title  string `json:"title"`
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}
	if !decodeReportRequest(w, r, &req) {
		return
	}
	cp, ok := s.wsResolveConfined(req.Path)
	if !ok || cp.realPath == cp.realRoot {
		writeErr(w, http.StatusBadRequest, "invalid path")
		return
	}
	fi, err := os.Stat(cp.realPath)
	if err != nil || fi.IsDir() {
		writeErr(w, http.StatusNotFound, "file does not exist")
		return
	}
	if fi.Size() > int64(db.MaxReportContentBytes) {
		writeErr(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("file exceeds the %d byte report limit", db.MaxReportContentBytes))
		return
	}
	data, err := os.ReadFile(cp.realPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, safeFSErr(err))
		return
	}
	if !utf8.Valid(data) {
		writeErr(w, http.StatusBadRequest, "file is not valid UTF-8 text")
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(cp.entryPath), filepath.Ext(cp.entryPath))
	}
	sourceRel := s.wsRel(cp.realPath)
	in := db.ReportInput{
		Title: title, Kind: req.Kind, Target: req.Target,
		Content: string(data), SourcePath: sourceRel,
	}
	// A file under sessions/conv-31/ or tasks/12/ already carries its origin.
	// Recover it so the imported deliverable is attributed to the same chat or
	// task as the one that wrote it, without trusting model-supplied input.
	taskID, conversationID := reportScopeFromWorkspacePath(sourceRel)
	in.TaskID, in.ConversationID = taskID, conversationID
	if conversationID != nil {
		if conv, err := pg.GetConversation(*conversationID); err != nil {
			log.Printf("[reports] conversation %d: %v", *conversationID, err)
		} else if conv != nil {
			in.AgentKey = conv.AgentKey
		}
	}
	if strings.TrimSpace(in.Kind) == "" {
		in.Kind = inferReportKind(title + " " + filepath.Base(cp.entryPath))
	}
	in.FilePath = s.writeNewReportCopy(in.Title, in.Content)
	row, err := pg.CreateReport(in)
	if err != nil {
		if in.FilePath != "" {
			_ = s.removeReportCopy(in.FilePath)
		}
		writeReportError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, row)
}

// inferReportKind makes an imported file's type obvious from its name without
// guessing at its contents. Explicit input always wins.
func inferReportKind(name string) string {
	s := strings.ToLower(name)
	switch {
	case strings.Contains(s, "executive"):
		return db.ReportKindExecutive
	case strings.Contains(s, "technical"):
		return db.ReportKindTechnical
	case strings.Contains(s, "remediation"):
		return db.ReportKindRemediation
	default:
		return db.ReportKindGeneral
	}
}
