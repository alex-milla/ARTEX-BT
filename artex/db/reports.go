package db

import (
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// Reports are operator-facing Markdown deliverables (executive summaries,
// technical assessments, remediation plans) published by an agent or imported
// from the workspace file manager. They live in PostgreSQL so the GUI can list
// and render them directly instead of digging through <data>/sessions/conv-<id>.
//
// A report is history: task_id / conversation_id carry no foreign key, so
// deleting the task or chat that produced one does not delete the deliverable.
// kind is validated by this whitelist (no SQL CHECK), like findings.status, so
// adding a kind later needs no schema change.
const (
	ReportKindGeneral     = "general"
	ReportKindExecutive   = "executive"
	ReportKindTechnical   = "technical"
	ReportKindRemediation = "remediation"

	MaxReportTitleRunes    = 200
	MaxReportTargetRunes   = 300
	MaxReportSummaryRunes  = 2000
	MaxReportFilePathRunes = 500
	MaxReportAgentKeyRunes = 120
	MaxReportContentBytes  = 4 << 20 // 4 MiB of Markdown; large enough for a full assessment
	DefaultReportListLimit = 50
	MaxReportListLimit     = 200
)

var (
	ErrReportInvalid   = errors.New("invalid report")
	ErrReportNotFound  = errors.New("report not found")
	validReportKindMap = map[string]bool{
		ReportKindGeneral:     true,
		ReportKindExecutive:   true,
		ReportKindTechnical:   true,
		ReportKindRemediation: true,
	}
)

// Report is one stored deliverable. Content is the full Markdown body; summary
// is the short line shown in the GUI list. file_path points at an optional
// clean copy under <data>/reports, source_path records where an imported
// document came from (e.g. sessions/conv-31/report.md). Both are relative to
// the data directory and never absolute.
type Report struct {
	ID             int64     `json:"id"`
	Title          string    `json:"title"`
	Kind           string    `json:"kind"`
	Target         string    `json:"target"`
	Summary        string    `json:"summary"`
	Content        string    `json:"content"`
	FilePath       string    `json:"file_path"`
	SourcePath     string    `json:"source_path"`
	TaskID         *int64    `json:"task_id"`
	ConversationID *int64    `json:"conversation_id"`
	AgentKey       string    `json:"agent_key"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ReportInput is the create payload, already normalized by normalizeReportInput
// before it reaches SQL. TaskID/ConversationID are attribution only; 0 and nil
// both mean "not tied to a task/chat".
type ReportInput struct {
	Title          string
	Kind           string
	Target         string
	Summary        string
	Content        string
	FilePath       string
	SourcePath     string
	TaskID         *int64
	ConversationID *int64
	AgentKey       string
}

// ReportPatch changes only the fields that are non-nil. Provenance fields
// (file_path, source_path, task/chat ids, agent_key) are immutable: they record
// where the deliverable came from, not what the operator edits later.
type ReportPatch struct {
	Title   *string
	Kind    *string
	Target  *string
	Summary *string
	Content *string
}

// ReportFilter selects reports for the GUI list. Q is a case-insensitive
// substring match on title/target/summary; Limit is clamped to 1..MaxReportListLimit.
type ReportFilter struct {
	Kind           string
	Q              string
	TaskID         *int64
	ConversationID *int64
	Limit          int
	Offset         int
}

const reportCols = `id, title, kind, target, summary, content, file_path, source_path, task_id, conversation_id, agent_key, created_at, updated_at`

func scanReport(row interface{ Scan(...any) error }) (Report, error) {
	var r Report
	err := row.Scan(&r.ID, &r.Title, &r.Kind, &r.Target, &r.Summary, &r.Content,
		&r.FilePath, &r.SourcePath, &r.TaskID, &r.ConversationID, &r.AgentKey,
		&r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// ---------- validation (no SQL, also used by the pure tests) ----------

func normalizeReportTitle(s string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "", fmt.Errorf("%w: title is required", ErrReportInvalid)
	}
	if utf8.RuneCountInString(s) > MaxReportTitleRunes {
		return "", fmt.Errorf("%w: title exceeds %d characters", ErrReportInvalid, MaxReportTitleRunes)
	}
	return s, nil
}

func normalizeReportKind(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		s = ReportKindGeneral
	}
	if !validReportKindMap[s] {
		return "", fmt.Errorf("%w: unknown report kind %q", ErrReportInvalid, s)
	}
	return s, nil
}

func normalizeReportShort(s string, max int, name string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("%w: %s exceeds %d characters", ErrReportInvalid, name, max)
	}
	return s, nil
}

func normalizeReportContent(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%w: content is required", ErrReportInvalid)
	}
	if len(s) > MaxReportContentBytes {
		return "", fmt.Errorf("%w: content exceeds %d bytes", ErrReportInvalid, MaxReportContentBytes)
	}
	return s, nil // keep the Markdown byte-for-byte, including leading/trailing blank lines
}

// normalizeReportPath keeps only relative, in-data-directory paths. An agent
// supplied absolute path or ".." escape is refused rather than silently stored
// as a misleading pointer. Backslashes are accepted as separators (the server
// may run on Windows) and normalized to forward slashes.
func normalizeReportPath(s, name string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("%w: %s contains a NUL byte", ErrReportInvalid, name)
	}
	clean := path.Clean(strings.ReplaceAll(s, "\\", "/"))
	if path.IsAbs(clean) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("%w: %s must be a relative path inside the data directory", ErrReportInvalid, name)
	}
	if utf8.RuneCountInString(clean) > MaxReportFilePathRunes {
		return "", fmt.Errorf("%w: %s exceeds %d characters", ErrReportInvalid, name, MaxReportFilePathRunes)
	}
	return clean, nil
}

func normalizeReportRef(id *int64) *int64 {
	if id == nil || *id <= 0 {
		return nil
	}
	v := *id
	return &v
}

func normalizeReportInput(in ReportInput) (ReportInput, error) {
	var err error
	if in.Title, err = normalizeReportTitle(in.Title); err != nil {
		return in, err
	}
	if in.Kind, err = normalizeReportKind(in.Kind); err != nil {
		return in, err
	}
	if in.Target, err = normalizeReportShort(in.Target, MaxReportTargetRunes, "target"); err != nil {
		return in, err
	}
	if in.Summary, err = normalizeReportShort(in.Summary, MaxReportSummaryRunes, "summary"); err != nil {
		return in, err
	}
	if in.Content, err = normalizeReportContent(in.Content); err != nil {
		return in, err
	}
	if in.FilePath, err = normalizeReportPath(in.FilePath, "file_path"); err != nil {
		return in, err
	}
	if in.SourcePath, err = normalizeReportPath(in.SourcePath, "source_path"); err != nil {
		return in, err
	}
	if in.AgentKey, err = normalizeReportShort(in.AgentKey, MaxReportAgentKeyRunes, "agent_key"); err != nil {
		return in, err
	}
	in.TaskID = normalizeReportRef(in.TaskID)
	in.ConversationID = normalizeReportRef(in.ConversationID)
	return in, nil
}

func normalizeReportPage(f ReportFilter) (ReportFilter, error) {
	if f.Offset < 0 {
		return f, fmt.Errorf("%w: offset must not be negative", ErrReportInvalid)
	}
	if f.Limit <= 0 {
		f.Limit = DefaultReportListLimit
	}
	if f.Limit > MaxReportListLimit {
		f.Limit = MaxReportListLimit
	}
	return f, nil
}

// reportLike turns a user search string into a literal ILIKE pattern: the
// wildcards the user typed are escaped so searching for "%" does not match
// every report.
func reportLike(q string) string {
	q = strings.TrimSpace(q)
	q = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
	return "%" + q + "%"
}

func reportWhere(f ReportFilter) (string, []any, error) {
	var (
		cond []string
		args []any
	)
	if f.Kind != "" {
		kind, err := normalizeReportKind(f.Kind)
		if err != nil {
			return "", nil, err
		}
		args = append(args, kind)
		cond = append(cond, fmt.Sprintf("kind=$%d", len(args)))
	}
	if f.Q != "" {
		args = append(args, reportLike(f.Q))
		n := len(args)
		cond = append(cond, fmt.Sprintf("(title ILIKE $%d ESCAPE '\\' OR target ILIKE $%d ESCAPE '\\' OR summary ILIKE $%d ESCAPE '\\')", n, n, n))
	}
	if f.TaskID != nil {
		args = append(args, *f.TaskID)
		cond = append(cond, fmt.Sprintf("task_id=$%d", len(args)))
	}
	if f.ConversationID != nil {
		args = append(args, *f.ConversationID)
		cond = append(cond, fmt.Sprintf("conversation_id=$%d", len(args)))
	}
	if len(cond) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(cond, " AND "), args, nil
}

// ---------- CRUD ----------

// CreateReport stores a new deliverable and returns the stored row.
func (d *DB) CreateReport(in ReportInput) (*Report, error) {
	in, err := normalizeReportInput(in)
	if err != nil {
		return nil, err
	}
	r, err := scanReport(d.QueryRow(`
INSERT INTO reports(title, kind, target, summary, content, file_path, source_path, task_id, conversation_id, agent_key)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
RETURNING `+reportCols,
		in.Title, in.Kind, in.Target, in.Summary, in.Content, in.FilePath, in.SourcePath,
		in.TaskID, in.ConversationID, in.AgentKey))
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// GetReport returns nil when the id does not exist.
func (d *DB) GetReport(id int64) (*Report, error) {
	r, err := scanReport(d.QueryRow(`SELECT `+reportCols+` FROM reports WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// UpdateReport atomically changes only the supplied fields; one UPDATE keeps
// concurrent disjoint PATCHes from overwriting each other.
func (d *DB) UpdateReport(id int64, patch ReportPatch) (*Report, error) {
	if patch.Title == nil && patch.Kind == nil && patch.Target == nil && patch.Summary == nil && patch.Content == nil {
		return nil, fmt.Errorf("%w: no fields supplied", ErrReportInvalid)
	}
	args := []any{id}
	var sets []string
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s=$%d", col, len(args)))
	}
	if patch.Title != nil {
		v, err := normalizeReportTitle(*patch.Title)
		if err != nil {
			return nil, err
		}
		add("title", v)
	}
	if patch.Kind != nil {
		v, err := normalizeReportKind(*patch.Kind)
		if err != nil {
			return nil, err
		}
		add("kind", v)
	}
	if patch.Target != nil {
		v, err := normalizeReportShort(*patch.Target, MaxReportTargetRunes, "target")
		if err != nil {
			return nil, err
		}
		add("target", v)
	}
	if patch.Summary != nil {
		v, err := normalizeReportShort(*patch.Summary, MaxReportSummaryRunes, "summary")
		if err != nil {
			return nil, err
		}
		add("summary", v)
	}
	if patch.Content != nil {
		v, err := normalizeReportContent(*patch.Content)
		if err != nil {
			return nil, err
		}
		add("content", v)
	}
	query := "UPDATE reports SET " + strings.Join(sets, ", ") + " WHERE id=$1 RETURNING " + reportCols
	r, err := scanReport(d.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrReportNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// ListReports returns one page, newest first.
func (d *DB) ListReports(filter ReportFilter) ([]*Report, error) {
	filter, err := normalizeReportPage(filter)
	if err != nil {
		return nil, err
	}
	where, args, err := reportWhere(filter)
	if err != nil {
		return nil, err
	}
	args = append(args, filter.Limit, filter.Offset)
	query := `SELECT ` + reportCols + ` FROM reports` + where +
		fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args))
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Report{}
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

// CountReports counts the same selection as ListReports (without paging).
func (d *DB) CountReports(filter ReportFilter) (int64, error) {
	where, args, err := reportWhere(filter)
	if err != nil {
		return 0, err
	}
	var n int64
	if err := d.QueryRow(`SELECT count(*) FROM reports`+where, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// ReportExistsBySourcePath reports whether a deliverable was already imported
// from this workspace path, so the GUI can mark imported files without reading
// their content again.
func (d *DB) ReportExistsBySourcePath(rel string) (bool, error) {
	var exists bool
	err := d.QueryRow(`SELECT EXISTS(SELECT 1 FROM reports WHERE source_path=$1)`, rel).Scan(&exists)
	return exists, err
}

// DeleteReport removes one deliverable and reports whether it existed.
func (d *DB) DeleteReport(id int64) (bool, error) {
	result, err := d.Exec(`DELETE FROM reports WHERE id=$1`, id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}
