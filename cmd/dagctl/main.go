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
			case "revision":
				fmt.Println(task.Revision)
			default:
				return fmt.Errorf("unsupported --field %q (use table|json|title|description|status|claimed_by|revision)", showField)
			}
			return nil
		},
	}
	taskShowCmd.Flags().StringVar(&showTaskID, "task", "", "Task ID")
	taskShowCmd.Flags().StringVar(&showField, "field", "table", "Output field (table|json|title|description|status|claimed_by|revision)")
	taskCmd.AddCommand(taskShowCmd)

	taskLogCmd := &cobra.Command{
		Use:   "log",
		Short: "Task log operations",
	}
	taskCmd.AddCommand(taskLogCmd)

	var taskLogTaskID, taskLogAgent, taskLogKind, taskLogMessage, taskLogMetadata, taskLogReason string
	taskLogAddCmd := &cobra.Command{
		Use:   "add",
		Short: "Append a structured log entry to a task",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(taskLogTaskID) == "" {
				return fmt.Errorf("--task is required")
			}
			if strings.TrimSpace(taskLogKind) == "" {
				return fmt.Errorf("--kind is required")
			}
			if strings.TrimSpace(taskLogMessage) == "" {
				return fmt.Errorf("--message is required")
			}
			return makeStore().AppendTaskLog(cmd.Context(), taskLogTaskID, taskLogAgent, taskLogKind, taskLogMessage, taskLogMetadata, taskLogReason)
		},
	}
	taskLogAddCmd.Flags().StringVar(&taskLogTaskID, "task", "", "Task ID")
	taskLogAddCmd.Flags().StringVar(&taskLogAgent, "agent", "", "Agent ID associated with this log")
	taskLogAddCmd.Flags().StringVar(&taskLogKind, "kind", "", "Log kind/category")
	taskLogAddCmd.Flags().StringVar(&taskLogMessage, "message", "", "Log message")
	taskLogAddCmd.Flags().StringVar(&taskLogMetadata, "metadata", "", "Structured metadata (for example JSON)")
	taskLogAddCmd.Flags().StringVar(&taskLogReason, "reason", "", "Optional reason")
	taskLogCmd.AddCommand(taskLogAddCmd)

	var taskLogListTaskID string
	taskLogListCmd := &cobra.Command{
		Use:   "list",
		Short: "List logs for a task",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(taskLogListTaskID) == "" {
				return fmt.Errorf("--task is required")
			}
			logs, err := makeStore().ListTaskLogs(cmd.Context(), taskLogListTaskID)
			if err != nil {
				return err
			}
			printTaskLogs(logs)
			return nil
		},
	}
	taskLogListCmd.Flags().StringVar(&taskLogListTaskID, "task", "", "Task ID")
	taskLogCmd.AddCommand(taskLogListCmd)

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

	var resolveTaskID, resolveStatus, resolveClaimedBy, resolveReason string
	resolveCmd := &cobra.Command{
		Use:   "resolve",
		Short: "Force-set task status/claim to resolve a conflict",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(resolveTaskID) == "" || strings.TrimSpace(resolveStatus) == "" || strings.TrimSpace(resolveReason) == "" {
				return fmt.Errorf("--task, --status, and --reason are required")
			}
			task, err := makeStore().ResolveTaskConflict(cmd.Context(), resolveTaskID, resolveStatus, resolveClaimedBy, resolveReason)
			if err != nil {
				return err
			}
			fmt.Printf("%s\t%d\n", task.ID, task.Revision)
			return nil
		},
		Args: cobra.NoArgs,
	}
	resolveCmd.Flags().StringVar(&resolveTaskID, "task", "", "Task ID")
	resolveCmd.Flags().StringVar(&resolveStatus, "status", "", "Target status (pending|in_progress|done)")
	resolveCmd.Flags().StringVar(&resolveClaimedBy, "claim", "", "Claimed-by agent when --status=in_progress")
	resolveCmd.Flags().StringVar(&resolveReason, "reason", "", "Reason note for the forced resolution")
	cmd.AddCommand(resolveCmd)

	vetoCmd := &cobra.Command{
		Use:   "veto",
		Short: "Manage worker-pool vetoes on tasks",
	}
	cmd.AddCommand(vetoCmd)

	var vetoTaskID, vetoActor, vetoReason string
	vetoAddCmd := &cobra.Command{
		Use:   "add",
		Short: "Add or update an active veto on a task",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(vetoTaskID) == "" || strings.TrimSpace(vetoActor) == "" || strings.TrimSpace(vetoReason) == "" {
				return fmt.Errorf("--task, --actor, and --reason are required")
			}
			return makeStore().AddTaskVeto(cmd.Context(), vetoTaskID, vetoActor, vetoReason)
		},
	}
	vetoAddCmd.Flags().StringVar(&vetoTaskID, "task", "", "Task ID")
	vetoAddCmd.Flags().StringVar(&vetoActor, "actor", "", "Actor creating the veto")
	vetoAddCmd.Flags().StringVar(&vetoReason, "reason", "", "Reason for veto")
	vetoCmd.AddCommand(vetoAddCmd)

	var vetoRemoveTaskID, vetoRemoveActor string
	vetoRemoveCmd := &cobra.Command{
		Use:   "remove",
		Short: "Clear an active veto on a task",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(vetoRemoveTaskID) == "" || strings.TrimSpace(vetoRemoveActor) == "" {
				return fmt.Errorf("--task and --actor are required")
			}
			return makeStore().RemoveTaskVeto(cmd.Context(), vetoRemoveTaskID, vetoRemoveActor)
		},
	}
	vetoRemoveCmd.Flags().StringVar(&vetoRemoveTaskID, "task", "", "Task ID")
	vetoRemoveCmd.Flags().StringVar(&vetoRemoveActor, "actor", "", "Actor clearing the veto")
	vetoCmd.AddCommand(vetoRemoveCmd)

	vetoListCmd := &cobra.Command{
		Use:   "list",
		Short: "List active vetoes",
		RunE: func(cmd *cobra.Command, args []string) error {
			vetoes, err := makeStore().ListActiveVetoes(cmd.Context())
			if err != nil {
				return err
			}
			printVetoes(vetoes)
			return nil
		},
	}
	vetoCmd.AddCommand(vetoListCmd)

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
	_, _ = fmt.Fprintln(w, "ID\tTITLE\tSTATUS\tCLAIMED_BY\tREVISION\tCREATED_AT")
	for _, t := range tasks {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\n", t.ID, t.Title, t.Status, t.ClaimedBy, t.Revision, t.CreatedAt)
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

func printTaskLogs(logs []dag.TaskLog) {
	if len(logs) == 0 {
		fmt.Println("no task logs")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "TIMESTAMP\tTASK_ID\tAGENT\tKIND\tMESSAGE\tMETADATA\tREASON")
	for _, l := range logs {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", l.Timestamp, l.TaskID, l.Agent, l.Kind, l.Message, l.Metadata, l.Reason)
	}
	_ = w.Flush()
}

func printVetoes(vetoes []dag.TaskVeto) {
	if len(vetoes) == 0 {
		fmt.Println("no active vetoes")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "TASK_ID\tACTOR\tREASON\tCREATED_AT")
	for _, v := range vetoes {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", v.TaskID, v.Actor, v.Reason, v.CreatedAt)
	}
	_ = w.Flush()
}
