package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"dagctl/internal/dag"
	"dagctl/internal/doltcli"
	"github.com/spf13/cobra"
)

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	var repoDir string

	cmd := &cobra.Command{
		Use:   "dagctl",
		Short: "Manage a multi-agent task DAG backed by Dolt",
	}
	cmd.PersistentFlags().StringVar(&repoDir, "repo", ".", "Path to a Dolt repository")

	makeStore := func() *dag.Store {
		return dag.NewStore(doltcli.New(repoDir))
	}

	cmd.AddCommand(&cobra.Command{
		Use:   "init",
		Short: "Create required Dolt tables",
		RunE: func(cmd *cobra.Command, args []string) error {
			return makeStore().InitSchema(cmd.Context())
		},
	})
	cmd.AddCommand(newServeCmd(makeStore))

	taskCmd := &cobra.Command{
		Use:   "task",
		Short: "Task operations",
	}
	cmd.AddCommand(taskCmd)

	var title, description string
	taskAddCmd := &cobra.Command{
		Use:   "add",
		Short: "Create a new task",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(title) == "" {
				return fmt.Errorf("--title is required")
			}
			id, err := makeStore().AddTask(cmd.Context(), title, description)
			if err != nil {
				return err
			}
			fmt.Println(id)
			return nil
		},
	}
	taskAddCmd.Flags().StringVar(&title, "title", "", "Task title")
	taskAddCmd.Flags().StringVar(&description, "description", "", "Task description")
	taskCmd.AddCommand(taskAddCmd)

	var status string
	taskListCmd := &cobra.Command{
		Use:   "list",
		Short: "List tasks",
		RunE: func(cmd *cobra.Command, args []string) error {
			tasks, err := makeStore().ListTasks(cmd.Context(), status)
			if err != nil {
				return err
			}
			printTasks(tasks)
			return nil
		},
	}
	taskListCmd.Flags().StringVar(&status, "status", "", "Filter by status (pending|in_progress|done)")
	taskCmd.AddCommand(taskListCmd)

	var showTaskID, showField string
	taskShowCmd := &cobra.Command{
		Use:   "show",
		Short: "Show a single task",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(showTaskID) == "" {
				return fmt.Errorf("--task is required")
			}
			task, err := makeStore().GetTask(cmd.Context(), showTaskID)
			if err != nil {
				return err
			}
			switch strings.ToLower(strings.TrimSpace(showField)) {
			case "", "table":
				printTasks([]dag.Task{task})
			case "json":
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				return enc.Encode(task)
			case "title":
				fmt.Println(task.Title)
			case "description":
				fmt.Println(task.Description)
			case "status":
				fmt.Println(task.Status)
			case "claimed_by":
				fmt.Println(task.ClaimedBy)
			default:
				return fmt.Errorf("unsupported --field %q (use table|json|title|description|status|claimed_by)", showField)
			}
			return nil
		},
	}
	taskShowCmd.Flags().StringVar(&showTaskID, "task", "", "Task ID")
	taskShowCmd.Flags().StringVar(&showField, "field", "table", "Output field (table|json|title|description|status|claimed_by)")
	taskCmd.AddCommand(taskShowCmd)

	depCmd := &cobra.Command{
		Use:   "dep",
		Short: "Task dependency operations",
	}
	cmd.AddCommand(depCmd)

	var depTaskID, depOnID string
	depAddCmd := &cobra.Command{
		Use:   "add",
		Short: "Add dependency: --task depends on --on",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(depTaskID) == "" || strings.TrimSpace(depOnID) == "" {
				return fmt.Errorf("--task and --on are required")
			}
			err := makeStore().AddDependency(cmd.Context(), depTaskID, depOnID)
			if err != nil {
				if errors.Is(err, dag.ErrDepCycle) {
					return fmt.Errorf("%w (%s depends on %s)", err, depTaskID, depOnID)
				}
				return err
			}
			return nil
		},
	}
	depAddCmd.Flags().StringVar(&depTaskID, "task", "", "Task that depends on another task")
	depAddCmd.Flags().StringVar(&depOnID, "on", "", "Prerequisite task ID")
	depCmd.AddCommand(depAddCmd)

	var depListTaskID string
	depListCmd := &cobra.Command{
		Use:   "list",
		Short: "List dependencies",
		RunE: func(cmd *cobra.Command, args []string) error {
			deps, err := makeStore().ListDependencies(cmd.Context(), depListTaskID)
			if err != nil {
				return err
			}
			printDeps(deps)
			return nil
		},
	}
	depListCmd.Flags().StringVar(&depListTaskID, "task", "", "Only show dependencies for this task")
	depCmd.AddCommand(depListCmd)

	cmd.AddCommand(&cobra.Command{
		Use:   "ready",
		Short: "List tasks that can be claimed now",
		RunE: func(cmd *cobra.Command, args []string) error {
			tasks, err := makeStore().ListReadyTasks(cmd.Context())
			if err != nil {
				return err
			}
			printTasks(tasks)
			return nil
		},
	})

	var claimAgentID, claimTaskID string
	claimCmd := &cobra.Command{
		Use:   "claim",
		Short: "Claim a ready task for an agent",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(claimAgentID) == "" {
				return fmt.Errorf("--agent is required")
			}
			taskID, err := makeStore().ClaimTask(cmd.Context(), claimAgentID, claimTaskID)
			if err != nil {
				return err
			}
			fmt.Println(taskID)
			return nil
		},
		Args: cobra.NoArgs,
		Example: strings.Join([]string{
			"dagctl claim --agent agent-a",
			"dagctl claim --agent agent-a --task task_ab12cd34",
		}, "\n"),
	}
	claimCmd.Flags().StringVar(&claimAgentID, "agent", "", "Agent ID")
	claimCmd.Flags().StringVar(&claimTaskID, "task", "", "Specific task ID to claim")
	cmd.AddCommand(claimCmd)

	var completeAgentID, completeTaskID string
	completeCmd := &cobra.Command{
		Use:   "complete",
		Short: "Mark an in-progress task done",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(completeAgentID) == "" || strings.TrimSpace(completeTaskID) == "" {
				return fmt.Errorf("--agent and --task are required")
			}
			return makeStore().CompleteTask(cmd.Context(), completeAgentID, completeTaskID)
		},
		Args: cobra.NoArgs,
	}
	completeCmd.Flags().StringVar(&completeAgentID, "agent", "", "Agent ID")
	completeCmd.Flags().StringVar(&completeTaskID, "task", "", "Task ID")
	cmd.AddCommand(completeCmd)

	var releaseAgentID, releaseTaskID string
	releaseCmd := &cobra.Command{
		Use:   "release",
		Short: "Release an in-progress task back to pending",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(releaseAgentID) == "" || strings.TrimSpace(releaseTaskID) == "" {
				return fmt.Errorf("--agent and --task are required")
			}
			return makeStore().ReleaseTask(cmd.Context(), releaseAgentID, releaseTaskID)
		},
		Args: cobra.NoArgs,
	}
	releaseCmd.Flags().StringVar(&releaseAgentID, "agent", "", "Agent ID")
	releaseCmd.Flags().StringVar(&releaseTaskID, "task", "", "Task ID")
	cmd.AddCommand(releaseCmd)

	var heartbeatAgentID string
	heartbeatCmd := &cobra.Command{
		Use:   "heartbeat",
		Short: "Update an agent heartbeat timestamp",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(heartbeatAgentID) == "" {
				return fmt.Errorf("--agent is required")
			}
			return makeStore().HeartbeatAgent(cmd.Context(), heartbeatAgentID)
		},
		Args: cobra.NoArgs,
	}
	heartbeatCmd.Flags().StringVar(&heartbeatAgentID, "agent", "", "Agent ID")
	cmd.AddCommand(heartbeatCmd)

	cmd.SetContext(context.Background())
	return cmd
}

func printTasks(tasks []dag.Task) {
	if len(tasks) == 0 {
		fmt.Println("no tasks")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tTITLE\tSTATUS\tCLAIMED_BY\tCREATED_AT")
	for _, t := range tasks {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", t.ID, t.Title, t.Status, t.ClaimedBy, t.CreatedAt)
	}
	_ = w.Flush()
}

func printDeps(deps []dag.Dep) {
	if len(deps) == 0 {
		fmt.Println("no dependencies")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "PREREQ_ID\tTASK_ID")
	for _, d := range deps {
		_, _ = fmt.Fprintf(w, "%s\t%s\n", d.PrereqID, d.TaskID)
	}
	_ = w.Flush()
}
