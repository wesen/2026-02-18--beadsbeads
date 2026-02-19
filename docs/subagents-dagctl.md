# Subagents With `dagctl`

This document describes how to use `dagctl` as a task queue and dependency coordinator for multiple coding subagents.

## 1. Initialize the task DB

Create a Dolt repo dedicated to coordination:

```bash
mkdir -p .dagctl/coord
cd .dagctl/coord
dolt init --name "Your Name" --email "you@example.com"
dagctl --repo . init
```

You can keep your code workspace elsewhere and pass this repo path with `--repo`.

## 2. Task schema for subagents

Use these conventions:

- `title`: short label (1 line)
- `description`: full executable instructions for the subagent
- dependencies: explicit blocking relationships

A task description should include:

- scope (files/directories allowed)
- acceptance criteria
- verification commands
- output format expectations

## 3. Create DAG tasks

```bash
T1=$(dagctl --repo . task add --title "Build kanban view" --description "Implement kanban columns in web viewer...")
T2=$(dagctl --repo . task add --title "Build graph view" --description "Render DAG nodes and edges in viewer...")
T3=$(dagctl --repo . task add --title "Polish styles" --description "Refine visual styling for tabs/cards/graph...")

# Example dependency: style polish waits on both feature tasks
dagctl --repo . dep add --task "$T3" --on "$T1"
dagctl --repo . dep add --task "$T3" --on "$T2"
```

Inspect the queue:

```bash
dagctl --repo . task list
dagctl --repo . dep list
dagctl --repo . ready
```

## 4. Run a polling worker pool (tmux + codex)

Use the provided script:

```bash
scripts/subagent_pool.sh pool \
  --repo .dagctl/coord \
  --workspace "$(pwd)" \
  --workers 3 \
  --session dag-workers \
  --replace
```

Attach:

```bash
tmux attach -t dag-workers
```

What workers do:

- heartbeat (`dagctl heartbeat`)
- claim ready work (`dagctl claim`)
- fetch task instructions (`dagctl task show --field description`)
- execute with `codex exec`
- mark success (`dagctl complete`)
- on failure: release back to queue (`dagctl release`)

## 5. Manual single-worker mode

```bash
scripts/subagent_pool.sh worker \
  --repo .dagctl/coord \
  --workspace "$(pwd)" \
  --agent agent-1
```

## 6. Recommended operating loop

1. Create small tasks with explicit outputs.
2. Add dependency edges aggressively to prevent sequencing errors.
3. Start worker pool.
4. Watch `dagctl ready` and viewer `/api/*`.
5. Review generated diffs and run final integration tests.

## 7. Useful commands

```bash
# Show one task (table/json/field output)
dagctl --repo . task show --task <task_id> --field json
dagctl --repo . task show --task <task_id> --field description

# Recover a stuck in-progress task owned by an agent
dagctl --repo . release --agent <agent_id> --task <task_id>
```
