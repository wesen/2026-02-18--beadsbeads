# dagctl

`dagctl` is a Go CLI for managing cooperative-agent task execution as a DAG, with state stored in a local Dolt repository.

## What it supports

- Add tasks
- Add dependency edges (`task` depends on `prereq`)
- Prevent cycle creation (DAG safety)
- List ready tasks (all prerequisites complete)
- Claim tasks for agents
- Complete claimed tasks
- Track agent heartbeat timestamps

## Requirements

- Go 1.22+
- [Dolt](https://www.dolthub.com/) installed and available in `PATH`
- A Dolt repo (`dolt init`) in your working directory (or pass `--repo`)

## Build

```bash
go build -o dagctl ./cmd/dagctl
```

## Initialize schema

```bash
./dagctl init
```

## Usage

Create tasks:

```bash
./dagctl task add --title "Design schema" --description "Create tables and indexes"
./dagctl task add --title "Implement worker loop"
```

List tasks:

```bash
./dagctl task list
./dagctl task list --status pending
```

Add dependencies (`task` depends on `on`):

```bash
./dagctl dep add --task task_aaaa --on task_bbbb
./dagctl dep list
```

Ready queue:

```bash
./dagctl ready
```

Agent task flow:

```bash
./dagctl heartbeat --agent agent-a
./dagctl claim --agent agent-a
./dagctl claim --agent agent-a --task task_aaaa
./dagctl complete --agent agent-a --task task_aaaa
```

## Notes on multi-agent behavior

- Claiming is optimistic and safe under contention:
  - an update succeeds only if the task is still `pending`, unclaimed, and ready.
  - if two agents race for the same task, only one update can satisfy conditions.
- `complete` requires the same agent that claimed the task.
