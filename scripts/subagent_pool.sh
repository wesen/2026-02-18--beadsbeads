#!/usr/bin/env bash
set -euo pipefail

usage() {
  cat <<'EOF'
Usage:
  scripts/subagent_pool.sh pool [options]
  scripts/subagent_pool.sh worker [options]

Modes:
  pool     Start a tmux worker pool (one worker per tmux window)
  worker   Run one polling worker that claims DAG tasks and executes codex

Options:
  --repo PATH         Dolt repo path used by dagctl (default: .)
  --workspace PATH    Workspace for codex exec (default: current dir)
  --poll SEC          Poll interval seconds (default: 4)
  --logs-dir PATH     Directory for worker logs (default: ./.dagctl/subagents)

Pool-only options:
  --workers N         Number of workers (default: 2)
  --session NAME      tmux session name (default: dagctl-subagents)
  --replace           Replace existing tmux session if present

Worker-only options:
  --agent ID          Agent ID (required in worker mode)
EOF
}

DAGCTL_BIN="${DAGCTL_BIN:-dagctl}"
CODEX_BIN="${CODEX_BIN:-codex}"

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "missing required command: $1" >&2
    exit 1
  fi
}

script_path() {
  local d
  d="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  printf "%s/%s" "$d" "$(basename "${BASH_SOURCE[0]}")"
}

build_worker_cmd() {
  local self="$1"
  local repo="$2"
  local workspace="$3"
  local poll="$4"
  local logs_dir="$5"
  local agent="$6"
  printf "%q " env "DAGCTL_BIN=$DAGCTL_BIN" "CODEX_BIN=$CODEX_BIN" "PATH=$PATH" "$self" worker --repo "$repo" --workspace "$workspace" --poll "$poll" --logs-dir "$logs_dir" --agent "$agent"
}

start_pool() {
  local repo="$1"
  local workspace="$2"
  local poll="$3"
  local logs_dir="$4"
  local workers="$5"
  local session="$6"
  local replace="$7"

  require_cmd tmux
  require_cmd "$DAGCTL_BIN"
  require_cmd "$CODEX_BIN"

  if tmux has-session -t "$session" 2>/dev/null; then
    if [[ "$replace" == "1" ]]; then
      tmux kill-session -t "$session"
    else
      echo "tmux session $session already exists (use --replace to recreate)" >&2
      exit 1
    fi
  fi

  mkdir -p "$logs_dir"
  local self
  self="$(script_path)"

  tmux new-session -d -s "$session" -c "$workspace"

  local i worker_cmd
  for (( i=1; i<=workers; i++ )); do
    if [[ "$i" -gt 1 ]]; then
      tmux new-window -t "$session" -c "$workspace"
    fi
    worker_cmd="$(build_worker_cmd "$self" "$repo" "$workspace" "$poll" "$logs_dir" "agent-${i}")"
    tmux send-keys -t "$session":$((i-1)) "$worker_cmd" C-m
  done

  echo "Started tmux session: $session"
  echo "Attach with: tmux attach -t $session"
}

worker_loop() {
  local repo="$1"
  local workspace="$2"
  local poll="$3"
  local logs_dir="$4"
  local agent="$5"

  require_cmd "$DAGCTL_BIN"
  require_cmd "$CODEX_BIN"

  mkdir -p "$logs_dir/$agent"
  echo "[$(date -Iseconds)] worker $agent started (repo=$repo, workspace=$workspace, poll=${poll}s)"

  while true; do
    "$DAGCTL_BIN" --repo "$repo" heartbeat --agent "$agent" >/dev/null 2>&1 || true

    local task_id claim_output
    claim_output="$("$DAGCTL_BIN" --repo "$repo" claim --agent "$agent" 2>&1)" || {
      local claim_err
      claim_err="$(printf "%s" "$claim_output" | tail -n 1)"
      if printf "%s" "$claim_output" | rg -qi "veto|vetoed"; then
        echo "[$(date -Iseconds)] $agent veto-skip: $claim_err"
      fi
      sleep "$poll"
      continue
    }

    task_id="$(printf "%s" "$claim_output" | tail -n 1 | tr -d '\r')"
    if [[ -z "$task_id" ]]; then
      sleep "$poll"
      continue
    fi

    local title prompt ts prompt_file run_log
    title="$("$DAGCTL_BIN" --repo "$repo" task show --task "$task_id" --field title 2>/dev/null || true)"
    prompt="$("$DAGCTL_BIN" --repo "$repo" task show --task "$task_id" --field description 2>/dev/null || true)"
    if [[ -z "${prompt//[[:space:]]/}" ]]; then
      prompt="$title"
    fi

    ts="$(date +%Y%m%d-%H%M%S)"
    prompt_file="$logs_dir/$agent/${ts}-${task_id}.prompt.txt"
    run_log="$logs_dir/$agent/${ts}-${task_id}.log"

    cat > "$prompt_file" <<EOF
You are a coding subagent.

Workspace: $workspace
Task ID: $task_id
Agent: $agent
Title: $title

Task instructions:
$prompt

Rules:
- Make concrete file changes in this workspace.
- Run relevant tests/checks.
- End with a concise summary including changed files and verification run.
EOF

    echo "[$(date -Iseconds)] $agent claimed $task_id :: $title"
    if "$CODEX_BIN" exec --dangerously-bypass-approvals-and-sandbox -C "$workspace" - < "$prompt_file" > "$run_log" 2>&1; then
      "$DAGCTL_BIN" --repo "$repo" complete --agent "$agent" --task "$task_id" >/dev/null
      echo "[$(date -Iseconds)] $agent completed $task_id"
    else
      "$DAGCTL_BIN" --repo "$repo" release --agent "$agent" --task "$task_id" >/dev/null 2>&1 || true
      echo "[$(date -Iseconds)] $agent failed $task_id (released)"
    fi
  done
}

mode="${1:-}"
if [[ -z "$mode" ]]; then
  usage
  exit 1
fi
shift

repo="."
workspace="$(pwd)"
poll="4"
logs_dir="./.dagctl/subagents"
workers="2"
session="dagctl-subagents"
replace="0"
agent=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --repo) repo="$2"; shift 2 ;;
    --workspace) workspace="$2"; shift 2 ;;
    --poll) poll="$2"; shift 2 ;;
    --logs-dir) logs_dir="$2"; shift 2 ;;
    --workers) workers="$2"; shift 2 ;;
    --session) session="$2"; shift 2 ;;
    --replace) replace="1"; shift 1 ;;
    --agent) agent="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown argument: $1" >&2; usage; exit 1 ;;
  esac
done

case "$mode" in
  pool)
    start_pool "$repo" "$workspace" "$poll" "$logs_dir" "$workers" "$session" "$replace"
    ;;
  worker)
    if [[ -z "$agent" ]]; then
      echo "--agent is required for worker mode" >&2
      exit 1
    fi
    worker_loop "$repo" "$workspace" "$poll" "$logs_dir" "$agent"
    ;;
  *)
    echo "unknown mode: $mode" >&2
    usage
    exit 1
    ;;
esac
