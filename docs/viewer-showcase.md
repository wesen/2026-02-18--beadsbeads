# Viewer Showcase: Realtime tmux Walkthrough

This walkthrough seeds a task DAG, starts a subagent worker pool, and runs the DAG viewer in tmux with live monitoring.

## 1. Build tools and initialize the coordination repo

Run from the workspace root:

```bash
go build -o dagctl ./cmd/dagctl
mkdir -p .dagctl/coord
(
  cd .dagctl/coord
  dolt init --name "Your Name" --email "you@example.com" 2>/dev/null || true
)
./dagctl --repo .dagctl/coord init
```

## 2. Seed DAG tasks

```bash
T1=$(./dagctl --repo .dagctl/coord task add \
  --title "Implement kanban columns" \
  --description "Add kanban columns to the viewer task list and keep existing filters working.")

T2=$(./dagctl --repo .dagctl/coord task add \
  --title "Render dependency graph" \
  --description "Render task DAG nodes/edges in the graph tab and show status color coding.")

T3=$(./dagctl --repo .dagctl/coord task add \
  --title "Polish viewer styles" \
  --description "Refine spacing, typography, and card styling across the viewer.")

./dagctl --repo .dagctl/coord dep add --task "$T3" --on "$T1"
./dagctl --repo .dagctl/coord dep add --task "$T3" --on "$T2"

./dagctl --repo .dagctl/coord task list
./dagctl --repo .dagctl/coord dep list
./dagctl --repo .dagctl/coord ready
```

## 3. Launch the subagent pool script

```bash
DAGCTL_BIN="$(pwd)/dagctl" CODEX_BIN=codex scripts/subagent_pool.sh pool \
  --repo .dagctl/coord \
  --workspace "$(pwd)" \
  --workers 3 \
  --logs-dir ./.dagctl/subagents \
  --session dag-workers \
  --replace
```

Optional: watch worker windows directly.

```bash
tmux attach -t dag-workers
```

## 4. Run viewer in tmux and monitor logs

Start a dedicated tmux session with viewer + monitoring panes:

```bash
tmux new-session -d -s dag-viewer -n viewer \
  "./dagctl --repo .dagctl/coord serve --addr :8080 --static-dir ./web 2>&1 | tee ./.dagctl/coord/viewer.log"

tmux split-window -t dag-viewer:viewer -v \
  "watch -n 2 './dagctl --repo .dagctl/coord ready; echo; ./dagctl --repo .dagctl/coord task list --status in_progress'"

tmux new-window -t dag-viewer -n logs \
  "find ./.dagctl/subagents -type f -name '*.log' -print0 | xargs -0 -r tail -F"

tmux attach -t dag-viewer
```

Open the UI in a browser:

```text
http://127.0.0.1:8080
```

Direct API checks while running:

```bash
curl -s http://127.0.0.1:8080/api/tasks | jq .
curl -s http://127.0.0.1:8080/api/deps | jq .
curl -s http://127.0.0.1:8080/api/agents | jq .
```
