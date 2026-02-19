package dag

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"dagctl/internal/doltcli"
)

const (
	StatusPending    = "pending"
	StatusInProgress = "in_progress"
	StatusDone       = "done"
)

var (
	ErrTaskNotFound  = errors.New("task not found")
	ErrDepCycle      = errors.New("dependency would introduce a cycle")
	ErrTaskNotReady  = errors.New("task is not ready")
	ErrClaimFailed   = errors.New("task claim failed")
	ErrCompleteAuth  = errors.New("task is not claimed by the provided agent")
	ErrTaskConflict  = errors.New("task update conflict")
	ErrTaskVetoed    = errors.New("task is vetoed")
	ErrBadStatus     = errors.New("invalid task status")
	ErrResolveTaskID = errors.New("resolve task id is required")
	ErrResolveReason = errors.New("resolve reason is required")
	ErrResolveClaim  = errors.New("claim is required when status is in_progress")
)

type Task struct {
	ID          string
	Title       string
	Description string
	Status      string
	ClaimedBy   string
	Revision    int64
	CreatedAt   string
	UpdatedAt   string
}

type Dep struct {
	PrereqID string
	TaskID   string
}

type Agent struct {
	ID            string
	LastHeartbeat string
}

type TaskLog struct {
	Timestamp string
	TaskID    string
	Agent     string
	Kind      string
	Message   string
	Metadata  string
	Reason    string
}

type TaskVeto struct {
	TaskID    string
	Actor     string
	Reason    string
	CreatedAt string
}

type Store struct {
	db *doltcli.Client
}

func NewStore(db *doltcli.Client) *Store {
	return &Store{db: db}
}

func (s *Store) InitSchema(ctx context.Context) error {
	queries := []string{
		`CREATE TABLE IF NOT EXISTS tasks (
			id VARCHAR(64) PRIMARY KEY,
			title VARCHAR(255) NOT NULL,
			description TEXT,
			status VARCHAR(24) NOT NULL DEFAULT 'pending',
			claimed_by VARCHAR(128),
			revision BIGINT NOT NULL DEFAULT 1,
			last_resolution_note TEXT NULL,
			last_resolution_at DATETIME NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME NULL,
			INDEX idx_tasks_status (status)
		);`,
		`CREATE TABLE IF NOT EXISTS task_deps (
			prereq_id VARCHAR(64) NOT NULL,
			task_id VARCHAR(64) NOT NULL,
			PRIMARY KEY (prereq_id, task_id),
			INDEX idx_deps_task (task_id)
		);`,
		`CREATE TABLE IF NOT EXISTS agents (
			id VARCHAR(128) PRIMARY KEY,
			last_heartbeat DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);`,
		`CREATE TABLE IF NOT EXISTS task_logs (
			id BIGINT AUTO_INCREMENT PRIMARY KEY,
			task_id VARCHAR(64) NOT NULL,
			log_ts DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			agent VARCHAR(128) NULL,
			kind VARCHAR(64) NOT NULL,
			message TEXT NOT NULL,
			metadata TEXT NULL,
			reason TEXT NULL,
			INDEX idx_task_logs_task_ts (task_id, log_ts, id)
		);`,
		`CREATE TABLE IF NOT EXISTS task_vetoes (
			task_id VARCHAR(64) PRIMARY KEY,
			actor VARCHAR(128) NOT NULL,
			reason TEXT NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			active BOOLEAN NOT NULL DEFAULT TRUE,
			cleared_at DATETIME NULL,
			cleared_by VARCHAR(128) NULL,
			INDEX idx_task_vetoes_active (active)
		);`,
	}

	for _, q := range queries {
		if err := s.db.Exec(ctx, q); err != nil {
			return err
		}
	}
	if err := s.ensureTaskColumn(ctx, "revision", "ALTER TABLE tasks ADD COLUMN revision BIGINT NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := s.ensureTaskColumn(ctx, "last_resolution_note", "ALTER TABLE tasks ADD COLUMN last_resolution_note TEXT NULL"); err != nil {
		return err
	}
	if err := s.ensureTaskColumn(ctx, "last_resolution_at", "ALTER TABLE tasks ADD COLUMN last_resolution_at DATETIME NULL"); err != nil {
		return err
	}
	return nil
}

func (s *Store) AddTask(ctx context.Context, title, description string) (string, error) {
	taskID, err := newID("task")
	if err != nil {
		return "", err
	}

	query := fmt.Sprintf(
		"INSERT INTO tasks(id, title, description, status, claimed_by, revision, updated_at) VALUES(%s, %s, %s, %s, NULL, 1, NOW())",
		doltcli.QuoteLiteral(taskID),
		doltcli.QuoteLiteral(title),
		doltcli.QuoteLiteral(description),
		doltcli.QuoteLiteral(StatusPending),
	)
	if err := s.db.Exec(ctx, query); err != nil {
		return "", err
	}
	return taskID, nil
}

func (s *Store) ListTasks(ctx context.Context, status string) ([]Task, error) {
	base := `SELECT id, title, COALESCE(description, ''), status, COALESCE(claimed_by, ''), CAST(revision AS CHAR), CAST(created_at AS CHAR), CAST(updated_at AS CHAR)
		FROM tasks`
	if strings.TrimSpace(status) != "" {
		base += " WHERE status = " + doltcli.QuoteLiteral(status)
	}
	base += " ORDER BY created_at, id"

	rows, err := s.db.QueryCSV(ctx, base)
	if err != nil {
		return nil, err
	}
	if len(rows) <= 1 {
		return []Task{}, nil
	}

	tasks := make([]Task, 0, len(rows)-1)
	for i := 1; i < len(rows); i++ {
		task, ok := parseTaskRow(rows[i])
		if !ok {
			continue
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func (s *Store) GetTask(ctx context.Context, taskID string) (Task, error) {
	query := "SELECT id, title, COALESCE(description, ''), status, COALESCE(claimed_by, ''), CAST(revision AS CHAR), CAST(created_at AS CHAR), CAST(updated_at AS CHAR) FROM tasks WHERE id = " + doltcli.QuoteLiteral(taskID) + " LIMIT 1"
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return Task{}, err
	}
	if len(rows) <= 1 {
		return Task{}, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	task, ok := parseTaskRow(rows[1])
	if !ok {
		return Task{}, fmt.Errorf("failed to parse task row for %s", taskID)
	}
	return task, nil
}

func (s *Store) AddDependency(ctx context.Context, taskID, prereqID string) error {
	if taskID == prereqID {
		return ErrDepCycle
	}

	taskOK, err := s.taskExists(ctx, taskID)
	if err != nil {
		return err
	}
	if !taskOK {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	prereqOK, err := s.taskExists(ctx, prereqID)
	if err != nil {
		return err
	}
	if !prereqOK {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, prereqID)
	}

	hasPath, err := s.pathExists(ctx, taskID, prereqID)
	if err != nil {
		return err
	}
	if hasPath {
		return ErrDepCycle
	}

	query := fmt.Sprintf(
		"INSERT IGNORE INTO task_deps(prereq_id, task_id) VALUES(%s, %s)",
		doltcli.QuoteLiteral(prereqID),
		doltcli.QuoteLiteral(taskID),
	)
	return s.db.Exec(ctx, query)
}

func (s *Store) ListDependencies(ctx context.Context, taskID string) ([]Dep, error) {
	query := "SELECT prereq_id, task_id FROM task_deps"
	if strings.TrimSpace(taskID) != "" {
		query += " WHERE task_id = " + doltcli.QuoteLiteral(taskID)
	}
	query += " ORDER BY prereq_id, task_id"

	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(rows) <= 1 {
		return []Dep{}, nil
	}

	out := make([]Dep, 0, len(rows)-1)
	for i := 1; i < len(rows); i++ {
		if len(rows[i]) < 2 {
			continue
		}
		out = append(out, Dep{
			PrereqID: rows[i][0],
			TaskID:   rows[i][1],
		})
	}
	return out, nil
}

func (s *Store) ListReadyTasks(ctx context.Context) ([]Task, error) {
	query := `
SELECT t.id, t.title, COALESCE(t.description, ''), t.status, COALESCE(t.claimed_by, ''), CAST(t.revision AS CHAR), CAST(t.created_at AS CHAR), CAST(t.updated_at AS CHAR)
FROM tasks t
WHERE t.status = 'pending'
	AND t.claimed_by IS NULL
	AND NOT EXISTS (
		SELECT 1
		FROM task_vetoes v
		WHERE v.task_id = t.id
			AND v.active = TRUE
	)
	AND NOT EXISTS (
		SELECT 1
		FROM task_deps d
		JOIN tasks p ON p.id = d.prereq_id
		WHERE d.task_id = t.id
			AND p.status <> 'done'
	)
ORDER BY t.created_at, t.id`

	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(rows) <= 1 {
		return []Task{}, nil
	}

	out := make([]Task, 0, len(rows)-1)
	for i := 1; i < len(rows); i++ {
		task, ok := parseTaskRow(rows[i])
		if !ok {
			continue
		}
		out = append(out, task)
	}
	return out, nil
}

func (s *Store) ClaimTask(ctx context.Context, agentID, taskID string) (string, error) {
	if strings.TrimSpace(agentID) == "" {
		return "", fmt.Errorf("agent id is required")
	}

	if strings.TrimSpace(taskID) != "" {
		ok, err := s.tryClaim(ctx, agentID, taskID)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrClaimFailed
		}
		return taskID, nil
	}

	ready, err := s.ListReadyTasks(ctx)
	if err != nil {
		return "", err
	}
	for _, task := range ready {
		ok, err := s.tryClaim(ctx, agentID, task.ID)
		if err != nil {
			if errors.Is(err, ErrTaskConflict) {
				continue
			}
			return "", err
		}
		if ok {
			return task.ID, nil
		}
	}
	return "", ErrTaskNotReady
}

func (s *Store) CompleteTask(ctx context.Context, agentID, taskID string) error {
	before, err := s.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if before.Status != StatusInProgress || before.ClaimedBy != agentID {
		return ErrCompleteAuth
	}

	update := fmt.Sprintf(`
UPDATE tasks
SET status = 'done',
	claimed_by = NULL,
	completed_at = NOW(),
	updated_at = NOW(),
	revision = revision + 1
WHERE id = %s
	AND revision = %d
	AND status = 'in_progress'
	AND claimed_by = %s`,
		doltcli.QuoteLiteral(taskID),
		before.Revision,
		doltcli.QuoteLiteral(agentID),
	)
	if err := s.db.Exec(ctx, update); err != nil {
		return err
	}

	after, err := s.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if after.Revision == before.Revision+1 && after.Status == StatusDone && after.ClaimedBy == "" {
		return nil
	}
	if after.Revision != before.Revision {
		return staleWriteError(taskID, before.Revision, after.Revision)
	}
	if after.Status != StatusDone || after.ClaimedBy != "" {
		return ErrCompleteAuth
	}
	return nil
}

func (s *Store) ReleaseTask(ctx context.Context, agentID, taskID string) error {
	before, err := s.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if before.Status != StatusInProgress || before.ClaimedBy != agentID {
		return ErrCompleteAuth
	}

	update := fmt.Sprintf(`
UPDATE tasks
SET status = 'pending',
	claimed_by = NULL,
	completed_at = NULL,
	updated_at = NOW(),
	revision = revision + 1
WHERE id = %s
	AND revision = %d
	AND status = 'in_progress'
	AND claimed_by = %s`,
		doltcli.QuoteLiteral(taskID),
		before.Revision,
		doltcli.QuoteLiteral(agentID),
	)
	if err := s.db.Exec(ctx, update); err != nil {
		return err
	}

	after, err := s.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if after.Revision == before.Revision+1 && after.Status == StatusPending && after.ClaimedBy == "" {
		return nil
	}
	if after.Revision != before.Revision {
		return staleWriteError(taskID, before.Revision, after.Revision)
	}
	if after.Status != StatusPending || after.ClaimedBy != "" {
		return ErrCompleteAuth
	}
	return nil
}

func (s *Store) ResolveTaskConflict(ctx context.Context, taskID, status, claimedBy, reason string) (Task, error) {
	if strings.TrimSpace(taskID) == "" {
		return Task{}, ErrResolveTaskID
	}
	normalizedStatus, err := normalizeStatus(status)
	if err != nil {
		return Task{}, err
	}
	trimmedReason := strings.TrimSpace(reason)
	if trimmedReason == "" {
		return Task{}, ErrResolveReason
	}

	normalizedClaimedBy := strings.TrimSpace(claimedBy)
	claimValue := "NULL"
	switch normalizedStatus {
	case StatusInProgress:
		if normalizedClaimedBy == "" {
			return Task{}, ErrResolveClaim
		}
		claimValue = doltcli.QuoteLiteral(normalizedClaimedBy)
	case StatusPending, StatusDone:
		normalizedClaimedBy = ""
	}

	completedAt := "NULL"
	if normalizedStatus == StatusDone {
		completedAt = "NOW()"
	}

	update := fmt.Sprintf(`
UPDATE tasks
SET status = %s,
	claimed_by = %s,
	completed_at = %s,
	last_resolution_note = %s,
	last_resolution_at = NOW(),
	updated_at = NOW(),
	revision = revision + 1
WHERE id = %s`,
		doltcli.QuoteLiteral(normalizedStatus),
		claimValue,
		completedAt,
		doltcli.QuoteLiteral(trimmedReason),
		doltcli.QuoteLiteral(taskID),
	)
	if err := s.db.Exec(ctx, update); err != nil {
		return Task{}, err
	}

	task, err := s.GetTask(ctx, taskID)
	if err != nil {
		return Task{}, err
	}
	return task, nil
}

func (s *Store) HeartbeatAgent(ctx context.Context, agentID string) error {
	query := fmt.Sprintf(`
INSERT INTO agents(id, last_heartbeat)
VALUES(%s, NOW())
ON DUPLICATE KEY UPDATE last_heartbeat = NOW()`,
		doltcli.QuoteLiteral(agentID),
	)
	return s.db.Exec(ctx, query)
}

func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	query := `SELECT id, CAST(last_heartbeat AS CHAR)
FROM agents
ORDER BY id`

	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(rows) <= 1 {
		return []Agent{}, nil
	}

	out := make([]Agent, 0, len(rows)-1)
	for i := 1; i < len(rows); i++ {
		if len(rows[i]) < 2 {
			continue
		}
		out = append(out, Agent{
			ID:            rows[i][0],
			LastHeartbeat: rows[i][1],
		})
	}
	return out, nil
}

func (s *Store) AppendTaskLog(ctx context.Context, taskID, agent, kind, message, metadata, reason string) error {
	if strings.TrimSpace(taskID) == "" {
		return fmt.Errorf("task id is required")
	}
	if strings.TrimSpace(kind) == "" {
		return fmt.Errorf("kind is required")
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("message is required")
	}

	exists, err := s.taskExists(ctx, taskID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	agentVal := "NULL"
	if trimmed := strings.TrimSpace(agent); trimmed != "" {
		agentVal = doltcli.QuoteLiteral(trimmed)
	}
	metadataVal := "NULL"
	if trimmed := strings.TrimSpace(metadata); trimmed != "" {
		metadataVal = doltcli.QuoteLiteral(trimmed)
	}
	reasonVal := "NULL"
	if trimmed := strings.TrimSpace(reason); trimmed != "" {
		reasonVal = doltcli.QuoteLiteral(trimmed)
	}

	query := fmt.Sprintf(
		`INSERT INTO task_logs(task_id, log_ts, agent, kind, message, metadata, reason) VALUES(%s, NOW(), %s, %s, %s, %s, %s)`,
		doltcli.QuoteLiteral(taskID),
		agentVal,
		doltcli.QuoteLiteral(strings.TrimSpace(kind)),
		doltcli.QuoteLiteral(strings.TrimSpace(message)),
		metadataVal,
		reasonVal,
	)
	return s.db.Exec(ctx, query)
}

func (s *Store) ListTaskLogs(ctx context.Context, taskID string) ([]TaskLog, error) {
	if strings.TrimSpace(taskID) == "" {
		return nil, fmt.Errorf("task id is required")
	}

	exists, err := s.taskExists(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	query := "SELECT CAST(log_ts AS CHAR), task_id, COALESCE(agent, ''), kind, message, COALESCE(metadata, ''), COALESCE(reason, '') FROM task_logs WHERE task_id = " + doltcli.QuoteLiteral(taskID) + " ORDER BY log_ts, id"
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(rows) <= 1 {
		return []TaskLog{}, nil
	}

	out := make([]TaskLog, 0, len(rows)-1)
	for i := 1; i < len(rows); i++ {
		if len(rows[i]) < 7 {
			continue
		}
		out = append(out, TaskLog{
			Timestamp: rows[i][0],
			TaskID:    rows[i][1],
			Agent:     rows[i][2],
			Kind:      rows[i][3],
			Message:   rows[i][4],
			Metadata:  rows[i][5],
			Reason:    rows[i][6],
		})
	}
	return out, nil
}

func (s *Store) AddTaskVeto(ctx context.Context, taskID, actor, reason string) error {
	if strings.TrimSpace(taskID) == "" {
		return fmt.Errorf("task id is required")
	}
	if strings.TrimSpace(actor) == "" {
		return fmt.Errorf("actor is required")
	}
	if strings.TrimSpace(reason) == "" {
		return fmt.Errorf("reason is required")
	}

	exists, err := s.taskExists(ctx, taskID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}

	query := fmt.Sprintf(
		`INSERT INTO task_vetoes(task_id, actor, reason, created_at, active, cleared_at, cleared_by)
VALUES(%s, %s, %s, NOW(), TRUE, NULL, NULL)
ON DUPLICATE KEY UPDATE
	actor = VALUES(actor),
	reason = VALUES(reason),
	created_at = NOW(),
	active = TRUE,
	cleared_at = NULL,
	cleared_by = NULL`,
		doltcli.QuoteLiteral(taskID),
		doltcli.QuoteLiteral(strings.TrimSpace(actor)),
		doltcli.QuoteLiteral(strings.TrimSpace(reason)),
	)
	return s.db.Exec(ctx, query)
}

func (s *Store) RemoveTaskVeto(ctx context.Context, taskID, clearedBy string) error {
	if strings.TrimSpace(taskID) == "" {
		return fmt.Errorf("task id is required")
	}
	if strings.TrimSpace(clearedBy) == "" {
		return fmt.Errorf("cleared-by is required")
	}

	query := fmt.Sprintf(
		`UPDATE task_vetoes
SET active = FALSE,
	cleared_at = NOW(),
	cleared_by = %s
WHERE task_id = %s
	AND active = TRUE`,
		doltcli.QuoteLiteral(strings.TrimSpace(clearedBy)),
		doltcli.QuoteLiteral(taskID),
	)
	return s.db.Exec(ctx, query)
}

func (s *Store) ListActiveVetoes(ctx context.Context) ([]TaskVeto, error) {
	query := `SELECT task_id, actor, reason, CAST(created_at AS CHAR)
FROM task_vetoes
WHERE active = TRUE
ORDER BY created_at, task_id`
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return nil, err
	}
	if len(rows) <= 1 {
		return []TaskVeto{}, nil
	}

	out := make([]TaskVeto, 0, len(rows)-1)
	for i := 1; i < len(rows); i++ {
		if len(rows[i]) < 4 {
			continue
		}
		out = append(out, TaskVeto{
			TaskID:    rows[i][0],
			Actor:     rows[i][1],
			Reason:    rows[i][2],
			CreatedAt: rows[i][3],
		})
	}
	return out, nil
}

func (s *Store) tryClaim(ctx context.Context, agentID, taskID string) (bool, error) {
	vetoed, vetoReason, err := s.isTaskVetoed(ctx, taskID)
	if err != nil {
		return false, err
	}
	if vetoed {
		return false, fmt.Errorf("%w: %s (%s)", ErrTaskVetoed, taskID, vetoReason)
	}

	before, err := s.GetTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	if before.Status != StatusPending || before.ClaimedBy != "" {
		return false, nil
	}

	update := fmt.Sprintf(`
UPDATE tasks
SET status = 'in_progress',
	claimed_by = %s,
	updated_at = NOW(),
	revision = revision + 1
WHERE id = %s
	AND revision = %d
	AND status = 'pending'
	AND claimed_by IS NULL
	AND NOT EXISTS (
		SELECT 1
		FROM task_vetoes v
		WHERE v.task_id = %s
			AND v.active = TRUE
	)
	AND NOT EXISTS (
		SELECT 1
		FROM task_deps d
		JOIN tasks p ON p.id = d.prereq_id
		WHERE d.task_id = %s
			AND p.status <> 'done'
	)`,
		doltcli.QuoteLiteral(agentID),
		doltcli.QuoteLiteral(taskID),
		before.Revision,
		doltcli.QuoteLiteral(taskID),
		doltcli.QuoteLiteral(taskID),
	)
	if err := s.db.Exec(ctx, update); err != nil {
		return false, err
	}

	after, err := s.GetTask(ctx, taskID)
	if err != nil {
		return false, err
	}
	if after.Revision == before.Revision+1 && after.Status == StatusInProgress && after.ClaimedBy == agentID {
		return true, nil
	}
	if after.Revision != before.Revision {
		return false, staleWriteError(taskID, before.Revision, after.Revision)
	}
	return false, nil
}

func (s *Store) isReadyForClaim(ctx context.Context, taskID string) (bool, error) {
	query := fmt.Sprintf(`
SELECT t.id
FROM tasks t
WHERE t.id = %s
	AND t.status = 'pending'
	AND t.claimed_by IS NULL
	AND NOT EXISTS (
		SELECT 1
		FROM task_vetoes v
		WHERE v.task_id = t.id
			AND v.active = TRUE
	)
	AND NOT EXISTS (
		SELECT 1
		FROM task_deps d
		JOIN tasks p ON p.id = d.prereq_id
		WHERE d.task_id = t.id
			AND p.status <> 'done'
	)
LIMIT 1`,
		doltcli.QuoteLiteral(taskID),
	)
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return false, err
	}
	return len(rows) > 1, nil
}

func (s *Store) ensureTaskColumn(ctx context.Context, columnName, alterStmt string) error {
	query := "SHOW COLUMNS FROM tasks LIKE " + doltcli.QuoteLiteral(columnName)
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return err
	}
	if len(rows) > 1 {
		return nil
	}
	return s.db.Exec(ctx, alterStmt)
}

func parseTaskRow(row []string) (Task, bool) {
	if len(row) < 8 {
		return Task{}, false
	}
	revision, err := strconv.ParseInt(strings.TrimSpace(row[5]), 10, 64)
	if err != nil {
		return Task{}, false
	}
	return Task{
		ID:          row[0],
		Title:       row[1],
		Description: row[2],
		Status:      row[3],
		ClaimedBy:   row[4],
		Revision:    revision,
		CreatedAt:   row[6],
		UpdatedAt:   row[7],
	}, true
}

func normalizeStatus(status string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case StatusPending:
		return StatusPending, nil
	case StatusInProgress:
		return StatusInProgress, nil
	case StatusDone:
		return StatusDone, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrBadStatus, status)
	}
}

func staleWriteError(taskID string, expectedRevision, actualRevision int64) error {
	return fmt.Errorf("%w: task=%s expected_revision=%d actual_revision=%d", ErrTaskConflict, taskID, expectedRevision, actualRevision)
}

func (s *Store) isTaskVetoed(ctx context.Context, taskID string) (bool, string, error) {
	query := "SELECT reason FROM task_vetoes WHERE task_id = " + doltcli.QuoteLiteral(taskID) + " AND active = TRUE LIMIT 1"
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return false, "", err
	}
	if len(rows) <= 1 || len(rows[1]) < 1 {
		return false, "", nil
	}
	return true, rows[1][0], nil
}

func (s *Store) taskExists(ctx context.Context, id string) (bool, error) {
	query := "SELECT id FROM tasks WHERE id = " + doltcli.QuoteLiteral(id) + " LIMIT 1"
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return false, err
	}
	return len(rows) > 1, nil
}

func (s *Store) pathExists(ctx context.Context, fromTaskID, toTaskID string) (bool, error) {
	query := fmt.Sprintf(`
WITH RECURSIVE walk AS (
	SELECT task_id AS id
	FROM task_deps
	WHERE prereq_id = %s
	UNION ALL
	SELECT d.task_id
	FROM task_deps d
	INNER JOIN walk w ON d.prereq_id = w.id
)
SELECT id FROM walk WHERE id = %s LIMIT 1`,
		doltcli.QuoteLiteral(fromTaskID),
		doltcli.QuoteLiteral(toTaskID),
	)
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return false, err
	}
	return len(rows) > 1, nil
}

func newID(prefix string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}
