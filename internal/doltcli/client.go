package doltcli

import (
	"context"
	"encoding/csv"
	"fmt"
	"os/exec"
	"strings"
)

type Client struct {
	RepoDir string
	Bin     string
}

func New(repoDir string) *Client {
	return &Client{
		RepoDir: repoDir,
		Bin:     "dolt",
	}
}

func (c *Client) Exec(ctx context.Context, query string) error {
	_, err := c.run(ctx, "sql", "-q", query)
	if err != nil {
		return fmt.Errorf("dolt exec failed: %w", err)
	}
	return nil
}

func (c *Client) QueryCSV(ctx context.Context, query string) ([][]string, error) {
	out, err := c.run(ctx, "sql", "-r", "csv", "-q", query)
	if err != nil {
		return nil, fmt.Errorf("dolt query failed: %w", err)
	}

	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return [][]string{}, nil
	}

	r := csv.NewReader(strings.NewReader(trimmed))
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("failed to parse csv output: %w", err)
	}
	return records, nil
}

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Dir = c.RepoDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func QuoteLiteral(s string) string {
	escaped := strings.ReplaceAll(s, "\\", "\\\\")
	escaped = strings.ReplaceAll(escaped, "'", "''")
	return "'" + escaped + "'"
}
