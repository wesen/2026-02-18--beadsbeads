package dag

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"dagctl/internal/doltcli"
)

const (
	StatusPending    = "pending"
	StatusInProgress = "in_progress"
	StatusDone       = "done"
)

var (
	ErrTaskNotFound = errors.New("task not found")
	ErrDepCycle     = errors.New("dependency would introduce a cycle")
	ErrTaskNotReady = errors.New("task is not ready")
	ErrClaimFailed  = errors.New("task claim failed")
	ErrCompleteAuth = errors.New("task is not claimed by the provided agent")
)

type Task struct {
	ID          string
	Title       string
	Description string
	Status      string
	ClaimedBy   string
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
	}

	for _, q := range queries {
		if err := s.db.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) AddTask(ctx context.Context, title, description string) (string, error) {
	taskID, err := newID("task")
	if err != nil {
		return "", err
	}

	query := fmt.Sprintf(
		"INSERT INTO tasks(id, title, description, status, claimed_by, updated_at) VALUES(%s, %s, %s, %s, NULL, NOW())",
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
	base := `SELECT id, title, COALESCE(description, ''), status, COALESCE(claimed_by, ''), CAST(created_at AS CHAR), CAST(updated_at AS CHAR)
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
		if len(rows[i]) < 7 {
			continue
		}
		tasks = append(tasks, Task{
			ID:          rows[i][0],
			Title:       rows[i][1],
			Description: rows[i][2],
			Status:      rows[i][3],
			ClaimedBy:   rows[i][4],
			CreatedAt:   rows[i][5],
			UpdatedAt:   rows[i][6],
		})
	}
	return tasks, nil
}

func (s *Store) GetTask(ctx context.Context, taskID string) (Task, error) {
	query := "SELECT id, title, COALESCE(description, ''), status, COALESCE(claimed_by, ''), CAST(created_at AS CHAR), CAST(updated_at AS CHAR) FROM tasks WHERE id = " + doltcli.QuoteLiteral(taskID) + " LIMIT 1"
	rows, err := s.db.QueryCSV(ctx, query)
	if err != nil {
		return Task{}, err
	}
	if len(rows) <= 1 || len(rows[1]) < 7 {
		return Task{}, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	return Task{
		ID:          rows[1][0],
		Title:       rows[1][1],
		Description: rows[1][2],
		Status:      rows[1][3],
		ClaimedBy:   rows[1][4],
		CreatedAt:   rows[1][5],
		UpdatedAt:   rows[1][6],
	}, nil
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
SELECT t.id, t.title, COALESCE(t.description, ''), t.status, COALESCE(t.claimed_by, ''), CAST(t.created_at AS CHAR), CAST(t.updated_at AS CHAR)
FROM tasks t
WHERE t.status = 'pending'
	AND t.claimed_by IS NULL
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
		if len(rows[i]) < 7 {
			continue
		}
		out = append(out, Task{
			ID:          rows[i][0],
			Title:       rows[i][1],
			Description: rows[i][2],
			Status:      rows[i][3],
			ClaimedBy:   rows[i][4],
			CreatedAt:   rows[i][5],
			UpdatedAt:   rows[i][6],
		})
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
			return "", err
		}
		if ok {
			return task.ID, nil
		}
	}
	return "", ErrTaskNotReady
}

func (s *Store) CompleteTask(ctx context.Context, agentID, taskID string) error {
	query := fmt.Sprintf(`
UPDATE tasks
SET status = 'done',
	claimed_by = NULL,
	completed_at = NOW(),
	updated_at = NOW()
WHERE id = %s
	AND status = 'in_progress'
	AND claimed_by = %s`,
		doltcli.QuoteLiteral(taskID),
		doltcli.QuoteLiteral(agentID),
	)
	if err := s.db.Exec(ctx, query); err != nil {
		return err
	}

	rows, err := s.db.QueryCSV(ctx, "SELECT status FROM tasks WHERE id = "+doltcli.QuoteLiteral(taskID))
	if err != nil {
		return err
	}
	if len(rows) <= 1 || len(rows[1]) < 1 {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	if rows[1][0] != StatusDone {
		return ErrCompleteAuth
	}
	return nil
}

func (s *Store) ReleaseTask(ctx context.Context, agentID, taskID string) error {
	query := fmt.Sprintf(`
UPDATE tasks
SET status = 'pending',
	claimed_by = NULL,
	updated_at = NOW()
WHERE id = %s
	AND status = 'in_progress'
	AND claimed_by = %s`,
		doltcli.QuoteLiteral(taskID),
		doltcli.QuoteLiteral(agentID),
	)
	if err := s.db.Exec(ctx, query); err != nil {
		return err
	}

	rows, err := s.db.QueryCSV(ctx, "SELECT status FROM tasks WHERE id = "+doltcli.QuoteLiteral(taskID))
	if err != nil {
		return err
	}
	if len(rows) <= 1 || len(rows[1]) < 1 {
		return fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	if rows[1][0] != StatusPending {
		return ErrCompleteAuth
	}
	return nil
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

func (s *Store) tryClaim(ctx context.Context, agentID, taskID string) (bool, error) {
	ready, err := s.isReadyForClaim(ctx, taskID)
	if err != nil {
		return false, err
	}
	if !ready {
		return false, nil
	}

	update := fmt.Sprintf(`
UPDATE tasks
SET status = 'in_progress',
	claimed_by = %s,
	updated_at = NOW()
WHERE id = %s
	AND status = 'pending'
	AND claimed_by IS NULL`,
		doltcli.QuoteLiteral(agentID),
		doltcli.QuoteLiteral(taskID),
	)
	if err := s.db.Exec(ctx, update); err != nil {
		return false, err
	}

	check := "SELECT status, COALESCE(claimed_by, '') FROM tasks WHERE id = " + doltcli.QuoteLiteral(taskID)
	rows, err := s.db.QueryCSV(ctx, check)
	if err != nil {
		return false, err
	}
	if len(rows) <= 1 || len(rows[1]) < 2 {
		return false, fmt.Errorf("%w: %s", ErrTaskNotFound, taskID)
	}
	return rows[1][0] == StatusInProgress && rows[1][1] == agentID, nil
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
