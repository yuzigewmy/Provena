package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
)

const workspaceSchema = `
	CREATE TABLE workspace_versions (
		ordinal INTEGER PRIMARY KEY,
		version_id TEXT NOT NULL UNIQUE,
		project_id TEXT NOT NULL REFERENCES projects(project_id),
		path TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		size INTEGER NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX workspace_history ON workspace_versions(project_id, path, ordinal DESC);
	PRAGMA user_version = 7;
`

const workspaceFileColumns = `ordinal, path, version_id, sha256, size, created_at`

var errWorkspaceConflict = errors.New("workspace file version changed")

type WorkspaceFile struct {
	Path      string `json:"path"`
	VersionID string `json:"versionId"`
	SHA256    string `json:"sha256"`
	Size      int    `json:"size"`
	CreatedAt string `json:"createdAt"`
	ordinal   int64
}

type WorkspaceDocument struct {
	WorkspaceFile
	Content string `json:"content"`
}

func scanWorkspaceFile(row interface{ Scan(...any) error }) (WorkspaceFile, error) {
	var file WorkspaceFile
	err := row.Scan(&file.ordinal, &file.Path, &file.VersionID, &file.SHA256, &file.Size, &file.CreatedAt)
	return file, err
}

type workspaceQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) workspaceFile(ctx context.Context, projectID, name string) (WorkspaceFile, error) {
	return currentWorkspaceFile(ctx, s.db, projectID, name)
}

func currentWorkspaceFile(ctx context.Context, db workspaceQuery, projectID, name string) (WorkspaceFile, error) {
	return scanWorkspaceFile(db.QueryRowContext(ctx, `SELECT `+workspaceFileColumns+` FROM workspace_versions
		WHERE project_id = ? AND path = ? ORDER BY ordinal DESC LIMIT 1`, projectID, name))
}

func (s *Store) workspaceVersion(ctx context.Context, projectID, versionID string) (WorkspaceFile, error) {
	return lookupWorkspaceVersion(ctx, s.db, projectID, versionID)
}

func lookupWorkspaceVersion(ctx context.Context, db workspaceQuery, projectID, versionID string) (WorkspaceFile, error) {
	return scanWorkspaceFile(db.QueryRowContext(ctx, `SELECT `+workspaceFileColumns+` FROM workspace_versions
		WHERE project_id = ? AND version_id = ?`, projectID, versionID))
}

func (s *Store) readWorkspaceDocument(file WorkspaceFile) (WorkspaceDocument, error) {
	content, err := s.readObject(file.SHA256)
	return WorkspaceDocument{WorkspaceFile: file, Content: string(content)}, err
}

func (s *Store) listWorkspaceFiles(ctx context.Context, projectID, name, kind, search string, cursor int64, limit int) ([]WorkspaceFile, error) {
	query := `SELECT ` + workspaceFileColumns + ` FROM workspace_versions WHERE project_id = ?`
	args := []any{projectID}
	if name == "" {
		latest := `SELECT MAX(ordinal) FROM workspace_versions WHERE project_id = ?`
		args = append(args, projectID)
		if search != "" {
			latest += ` AND instr(lower(path), lower(?)) > 0`
			args = append(args, search)
		}
		query += ` AND ordinal IN (` + latest + ` GROUP BY path)`
	} else {
		query += ` AND path = ?`
		args = append(args, name)
	}
	switch kind {
	case "diagram":
		query += ` AND path GLOB 'diagrams/?*.flow.json' AND path NOT GLOB 'diagrams/*/*'`
	case "markdown":
		query += ` AND (LOWER(path) LIKE '%.md' OR LOWER(path) LIKE '%.markdown')`
	case "html":
		query += ` AND (LOWER(path) LIKE '%.html' OR LOWER(path) LIKE '%.htm')`
	case "csv":
		query += ` AND LOWER(path) LIKE '%.csv'`
	}
	if cursor > 0 {
		query += ` AND ordinal < ?`
		args = append(args, cursor)
	}
	rows, err := s.db.QueryContext(ctx, query+` ORDER BY ordinal DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]WorkspaceFile, 0, limit)
	for rows.Next() {
		file, err := scanWorkspaceFile(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, file)
	}
	return items, rows.Err()
}

func (s *Store) saveWorkspaceDocument(ctx context.Context, projectID, name, baseSHA256, content string) (WorkspaceDocument, error) {
	if err := validateDiagramDocument(name, content); err != nil {
		return WorkspaceDocument{}, err
	}
	file := workspaceTextFile(name, content)
	// The object is written only if the current version can be advanced.
	file, err := s.publishWorkspaceVersion(ctx, projectID, baseSHA256, file, &content)
	return WorkspaceDocument{WorkspaceFile: file, Content: content}, err
}

func (s *Store) restoreWorkspaceVersion(ctx context.Context, projectID, versionID, baseSHA256 string) (WorkspaceDocument, error) {
	file, err := s.workspaceVersion(ctx, projectID, versionID)
	if err != nil {
		return WorkspaceDocument{}, err
	}
	original, err := s.readWorkspaceDocument(file)
	if err != nil {
		return WorkspaceDocument{}, err
	}
	if err := validateDiagramDocument(file.Path, original.Content); err != nil {
		return WorkspaceDocument{}, err
	}
	file, err = s.publishWorkspaceVersion(ctx, projectID, baseSHA256, file, nil)
	return WorkspaceDocument{WorkspaceFile: file, Content: original.Content}, err
}

func (s *Store) publishWorkspaceVersion(ctx context.Context, projectID, baseSHA256 string, file WorkspaceFile, content *string) (WorkspaceFile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkspaceFile{}, err
	}
	defer tx.Rollback()
	latest, err := currentWorkspaceFile(ctx, tx, projectID, file.Path)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return WorkspaceFile{}, err
	}
	if latest.SHA256 == file.SHA256 {
		return latest, nil
	}
	if latest.SHA256 != baseSHA256 {
		return WorkspaceFile{}, errWorkspaceConflict
	}
	file, err = s.insertWorkspaceVersion(ctx, tx, projectID, file, content)
	if err != nil {
		return WorkspaceFile{}, err
	}
	return file, tx.Commit()
}

func workspaceTextFile(name, content string) WorkspaceFile {
	return WorkspaceFile{Path: name, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), Size: len(content)}
}

func (s *Store) insertWorkspaceVersion(ctx context.Context, tx *sql.Tx, projectID string, file WorkspaceFile, content *string) (WorkspaceFile, error) {
	if content != nil {
		if err := s.saveTextObject(file.SHA256, *content); err != nil {
			return WorkspaceFile{}, err
		}
	}
	saved, err := scanWorkspaceFile(tx.QueryRowContext(ctx, `INSERT INTO workspace_versions
		(version_id, project_id, path, sha256, size, created_at) VALUES (?, ?, ?, ?, ?, ?) RETURNING `+workspaceFileColumns,
		rand.Text(), projectID, file.Path, file.SHA256, file.Size, time.Now().UTC().Format(createdAtLayout)))
	if err != nil {
		return WorkspaceFile{}, err
	}
	if err := appendProjectEvent(ctx, tx, projectID, projectEventFileSaved, saved.VersionID,
		fmt.Sprintf("已保存文件 %s", saved.Path), map[string]any{
			"path":         saved.Path,
			"versionId":    saved.VersionID,
			"sha256Prefix": sha256Prefix(saved.SHA256),
			"size":         saved.Size,
		}); err != nil {
		return WorkspaceFile{}, err
	}
	return saved, nil
}

func (s *Store) saveTextObject(digest, content string) error {
	staged, err := os.CreateTemp(s.objectsDir, ".text-")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	defer staged.Close()
	if _, err := staged.WriteString(content); err != nil {
		return err
	}
	return s.publishObject(staged, digest)
}

var errWorkspaceFileBusy = errors.New("workspace file is referenced by an active task")

func (s *Store) deleteWorkspaceFile(ctx context.Context, projectID, filePath string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := currentWorkspaceFile(ctx, tx, projectID, filePath); err != nil {
		return err
	}

	verSubquery := `SELECT version_id FROM workspace_versions WHERE project_id = ? AND path = ?`
	var activeCount int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tasks t
		WHERE t.project_id = ? AND t.status IN ('QUEUED', 'RUNNING', 'CANCELLING')
		  AND (
			t.review_version_id IN (`+verSubquery+`)
			OR t.workflow_source_version_id IN (`+verSubquery+`)
			OR EXISTS (
				SELECT 1 FROM automatic_reviews a
				WHERE a.project_id = t.project_id AND a.task_id = t.task_id
				  AND (a.source_version_id IN (`+verSubquery+`)
				    OR a.working_version_id IN (`+verSubquery+`))
			)
			OR EXISTS (
				SELECT 1 FROM selection_edits se
				WHERE se.project_id = t.project_id AND se.task_id = t.task_id
				  AND (se.source_version_id IN (`+verSubquery+`)
				    OR se.applied_version_id IN (`+verSubquery+`))
			)
			OR EXISTS (
				SELECT 1 FROM batch_selection_edits bse
				WHERE bse.project_id = t.project_id AND bse.task_id = t.task_id
				  AND (bse.source_version_id IN (`+verSubquery+`)
				    OR bse.applied_version_id IN (`+verSubquery+`))
			)
			OR EXISTS (
				SELECT 1 FROM finding_rechecks fr
				WHERE fr.project_id = t.project_id AND fr.task_id = t.task_id
				  AND fr.applied_version_id IN (`+verSubquery+`)
			)
			OR (
				json_valid(t.inputs_json)
				AND EXISTS (
					SELECT 1 FROM json_each(t.inputs_json) AS inp
					WHERE json_extract(inp.value, '$.versionId') IN (`+verSubquery+`)
				)
			)
		  )`,
		projectID,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
		projectID, filePath,
	).Scan(&activeCount); err != nil {
		return err
	}
	if activeCount > 0 {
		return errWorkspaceFileBusy
	}

	var activeScripts int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM script_runs
		WHERE project_id = ? AND status IN ('QUEUED', 'RUNNING', 'CANCELLING')
		  AND (script_version_id IN (`+verSubquery+`) OR input_version_id IN (`+verSubquery+`))`,
		projectID, projectID, filePath, projectID, filePath,
	).Scan(&activeScripts); err != nil {
		return err
	}
	if activeScripts > 0 {
		return errWorkspaceFileBusy
	}

	var activeRemote int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM remote_comparisons rc
		JOIN tasks t ON t.project_id = rc.project_id AND t.task_id = rc.task_id
		WHERE rc.project_id = ? AND rc.status IN ('PENDING', 'RUNNING', 'CANCELLING')
		  AND json_valid(t.inputs_json)
		  AND EXISTS (
			SELECT 1 FROM json_each(t.inputs_json) AS inp
			WHERE json_extract(inp.value, '$.versionId') IN (`+verSubquery+`)
		  )`,
		projectID, projectID, filePath,
	).Scan(&activeRemote); err != nil {
		return err
	}
	if activeRemote > 0 {
		return errWorkspaceFileBusy
	}

	linksForFile := `SELECT link_id FROM manuscript_comparison_links WHERE project_id = ? AND (manuscript_version_id IN (` + verSubquery + `) OR input_version_id IN (` + verSubquery + `))`
	cleanup := []struct {
		query string
		args  []any
	}{
		{`DELETE FROM manuscript_pdf_citations WHERE project_id = ? AND link_id IN (SELECT link_id FROM manuscript_pdf_links WHERE project_id = ? AND manuscript_version_id IN (` + verSubquery + `))`, []any{projectID, projectID, projectID, filePath}},
		{`DELETE FROM manuscript_pdf_links WHERE project_id = ? AND manuscript_version_id IN (` + verSubquery + `)`, []any{projectID, projectID, filePath}},
		{`DELETE FROM manuscript_evidence_reviews WHERE project_id = ? AND (target_version_id IN (` + verSubquery + `) OR observed_input_version_id IN (` + verSubquery + `) OR source_link_id IN (` + linksForFile + `) OR result_link_id IN (` + linksForFile + `))`,
			[]any{projectID, projectID, filePath, projectID, filePath, projectID, projectID, filePath, projectID, filePath, projectID, projectID, filePath, projectID, filePath}},
		{`DELETE FROM manuscript_comparison_links WHERE project_id = ? AND (manuscript_version_id IN (` + verSubquery + `) OR input_version_id IN (` + verSubquery + `))`, []any{projectID, projectID, filePath, projectID, filePath}},
		{`DELETE FROM finding_rechecks WHERE project_id = ? AND (applied_version_id IN (` + verSubquery + `) OR edit_id IN (SELECT task_id FROM selection_edits WHERE project_id = ? AND (source_version_id IN (` + verSubquery + `) OR applied_version_id IN (` + verSubquery + `))))`, []any{projectID, projectID, filePath, projectID, projectID, filePath, projectID, filePath}},
		{`DELETE FROM batch_selection_edits WHERE project_id = ? AND (source_version_id IN (` + verSubquery + `) OR applied_version_id IN (` + verSubquery + `))`, []any{projectID, projectID, filePath, projectID, filePath}},
		{`DELETE FROM selection_edits WHERE project_id = ? AND (source_version_id IN (` + verSubquery + `) OR applied_version_id IN (` + verSubquery + `))`, []any{projectID, projectID, filePath, projectID, filePath}},
		{`DELETE FROM automatic_reviews WHERE project_id = ? AND (source_version_id IN (` + verSubquery + `) OR working_version_id IN (` + verSubquery + `))`, []any{projectID, projectID, filePath, projectID, filePath}},
		{`UPDATE tasks SET review_version_id = NULL WHERE project_id = ? AND review_version_id IN (` + verSubquery + `)`, []any{projectID, projectID, filePath}},
		{`UPDATE tasks SET workflow_source_version_id = NULL WHERE project_id = ? AND workflow_source_version_id IN (` + verSubquery + `)`, []any{projectID, projectID, filePath}},
		{`DELETE FROM engineering_previews WHERE project_id = ? AND version_id IN (` + verSubquery + `)`, []any{projectID, projectID, filePath}},
		{`DELETE FROM word_exports WHERE version_id IN (` + verSubquery + `)`, []any{projectID, filePath}},
		{`DELETE FROM latex_pdf_artifacts WHERE project_id = ? AND source_path = ?`, []any{projectID, filePath}},
		{`DELETE FROM workspace_versions WHERE project_id = ? AND path = ?`, []any{projectID, filePath}},
	}
	for _, stmt := range cleanup {
		if _, err := tx.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
