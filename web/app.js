(function () {
  "use strict";

  const state = {
    tasks: [],
    deps: [],
    ready: [],
    autoRefresh: true,
    intervalMs: 5000,
    timerId: null,
  };

  const el = {
    refreshBtn: document.getElementById("refresh-btn"),
    autoRefresh: document.getElementById("auto-refresh"),
    refreshInterval: document.getElementById("refresh-interval"),
    countTotal: document.getElementById("count-total"),
    countPending: document.getElementById("count-pending"),
    countInProgress: document.getElementById("count-in-progress"),
    countDone: document.getElementById("count-done"),
    countReady: document.getElementById("count-ready"),
    taskCountLabel: document.getElementById("task-count-label"),
    depCountLabel: document.getElementById("dep-count-label"),
    tasksBody: document.getElementById("tasks-body"),
    depsBody: document.getElementById("deps-body"),
    lastRefresh: document.getElementById("last-refresh"),
    errorState: document.getElementById("error-state"),
  };

  function init() {
    el.refreshBtn.addEventListener("click", refreshData);

    el.autoRefresh.addEventListener("change", () => {
      state.autoRefresh = el.autoRefresh.checked;
      resetTimer();
    });

    el.refreshInterval.addEventListener("change", () => {
      state.intervalMs = Number(el.refreshInterval.value);
      resetTimer();
    });

    refreshData();
    resetTimer();
  }

  function resetTimer() {
    if (state.timerId) {
      clearInterval(state.timerId);
      state.timerId = null;
    }
    if (state.autoRefresh) {
      state.timerId = setInterval(refreshData, state.intervalMs);
    }
  }

  async function fetchJSON(url) {
    const response = await fetch(url, {
      headers: {
        Accept: "application/json",
      },
    });

    if (!response.ok) {
      throw new Error(`${url} returned ${response.status}`);
    }

    return response.json();
  }

  function extractList(payload, preferredKeys) {
    if (Array.isArray(payload)) {
      return payload;
    }
    for (const key of preferredKeys) {
      if (Array.isArray(payload?.[key])) {
        return payload[key];
      }
    }
    return [];
  }

  async function refreshData() {
    try {
      const [tasksPayload, depsPayload, readyPayload] = await Promise.all([
        fetchJSON("/api/tasks"),
        fetchJSON("/api/deps"),
        fetchJSON("/api/ready"),
      ]);

      state.tasks = extractList(tasksPayload, ["tasks", "data", "items"]);
      state.deps = extractList(depsPayload, ["deps", "dependencies", "data", "items"]);
      state.ready = extractList(readyPayload, ["ready", "tasks", "data", "items"]);

      render();
      setErrorState("");
    } catch (err) {
      setErrorState(err instanceof Error ? err.message : "Unknown error");
    } finally {
      setRefreshState();
    }
  }

  function setRefreshState() {
    const now = new Date();
    el.lastRefresh.textContent = now.toLocaleString();
    el.lastRefresh.setAttribute("datetime", now.toISOString());
  }

  function setErrorState(message) {
    if (!message) {
      el.errorState.textContent = "No errors";
      el.errorState.classList.remove("status-err");
      el.errorState.classList.add("status-ok");
      return;
    }

    el.errorState.textContent = `Error: ${message}`;
    el.errorState.classList.remove("status-ok");
    el.errorState.classList.add("status-err");
  }

  function render() {
    const counts = countTasksByStatus(state.tasks);
    const readySet = new Set(state.ready.map((t) => t?.id ?? t?.ID).filter(Boolean));

    el.countTotal.textContent = String(state.tasks.length);
    el.countPending.textContent = String(counts.pending);
    el.countInProgress.textContent = String(counts.in_progress);
    el.countDone.textContent = String(counts.done);
    el.countReady.textContent = String(state.ready.length);

    el.taskCountLabel.textContent = `${state.tasks.length} task${state.tasks.length === 1 ? "" : "s"}`;
    el.depCountLabel.textContent = `${state.deps.length} dependenc${state.deps.length === 1 ? "y" : "ies"}`;

    renderTasks(state.tasks, readySet);
    renderDeps(state.deps);
  }

  function countTasksByStatus(tasks) {
    return tasks.reduce(
      (acc, task) => {
        const statusRaw = task?.status ?? task?.Status ?? "";
        const status = String(statusRaw).toLowerCase();
        if (status === "pending") acc.pending += 1;
        if (status === "in_progress") acc.in_progress += 1;
        if (status === "done") acc.done += 1;
        return acc;
      },
      { pending: 0, in_progress: 0, done: 0 }
    );
  }

  function renderTasks(tasks, readySet) {
    if (tasks.length === 0) {
      el.tasksBody.innerHTML = '<tr><td colspan="7" class="empty-cell">No tasks available</td></tr>';
      return;
    }

    const rows = tasks
      .map((task) => {
        const id = sanitize(task?.id ?? task?.ID);
        const title = sanitize(task?.title ?? task?.Title);
        const status = sanitize(task?.status ?? task?.Status);
        const claimedBy = sanitize(task?.claimed_by ?? task?.claimedBy ?? task?.ClaimedBy);
        const created = sanitize(task?.created_at ?? task?.createdAt ?? task?.CreatedAt);
        const updated = sanitize(task?.updated_at ?? task?.updatedAt ?? task?.UpdatedAt);
        const readyClass = readySet.has(id) ? "ready-yes" : "ready-no";
        const readyText = readySet.has(id) ? "Yes" : "No";

        return `<tr>
          <td><code>${id || "-"}</code></td>
          <td>${title || "-"}</td>
          <td><span class="badge ${status}">${status || "unknown"}</span></td>
          <td>${claimedBy || "-"}</td>
          <td>${created || "-"}</td>
          <td>${updated || "-"}</td>
          <td class="${readyClass}">${readyText}</td>
        </tr>`;
      })
      .join("");

    el.tasksBody.innerHTML = rows;
  }

  function renderDeps(deps) {
    if (deps.length === 0) {
      el.depsBody.innerHTML = '<tr><td colspan="2" class="empty-cell">No dependencies available</td></tr>';
      return;
    }

    const rows = deps
      .map((dep) => {
        const prereq = sanitize(dep?.prereq_id ?? dep?.prereqID ?? dep?.PrereqID);
        const task = sanitize(dep?.task_id ?? dep?.taskID ?? dep?.TaskID);
        return `<tr>
          <td><code>${prereq || "-"}</code></td>
          <td><code>${task || "-"}</code></td>
        </tr>`;
      })
      .join("");

    el.depsBody.innerHTML = rows;
  }

  function sanitize(value) {
    return String(value ?? "")
      .replaceAll("&", "&amp;")
      .replaceAll("<", "&lt;")
      .replaceAll(">", "&gt;")
      .replaceAll('"', "&quot;")
      .replaceAll("'", "&#39;");
  }

  init();
})();
