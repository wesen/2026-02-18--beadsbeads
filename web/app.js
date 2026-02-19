(function () {
  "use strict";

  const VALID_VIEWS = new Set(["overview", "kanban", "graph"]);
  const VALID_STATUSES = new Set(["pending", "in_progress", "done"]);
  const GRAPH_ZOOM_STEP = 1.2;
  const GRAPH_ZOOM_MIN = 0.6;
  const GRAPH_ZOOM_MAX = 3.5;
  const GRAPH_EXPORT_STYLES = `
.graph-empty { fill: #5b6d6a; font-size: 14px; }
.graph-edge { fill: none; stroke: #91a8a4; stroke-width: 1.5; }
.graph-arrow { fill: #91a8a4; }
.graph-node { fill: #ffffff; stroke: #cfdad7; stroke-width: 1.25; }
.graph-node.pending { fill: #fff8ed; stroke: #e8c79e; }
.graph-node.in-progress { fill: #edf4ff; stroke: #b7cdf8; }
.graph-node.done { fill: #ebf7f3; stroke: #b4ddd2; }
.graph-node-title {
  fill: #102222;
  font-size: 12px;
  font-weight: 600;
  font-family: "Avenir Next", "Nunito Sans", "Segoe UI", sans-serif;
}
.graph-node-id {
  fill: #647976;
  font-size: 11px;
  font-family: "Avenir Next", "Nunito Sans", "Segoe UI", sans-serif;
}
`;

  const state = {
    tasks: [],
    deps: [],
    ready: [],
    agents: [],
    autoRefresh: true,
    intervalMs: 5000,
    timerId: null,
    activeView: "overview",
    filters: {
      query: "",
      status: "all",
      readyOnly: false,
    },
    graphZoom: 1,
    graphBaseViewBox: {
      x: 0,
      y: 0,
      width: 640,
      height: 120,
    },
    createTaskSubmitting: false,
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
    createTaskForm: document.getElementById("create-task-form"),
    createTaskTitle: document.getElementById("new-task-title"),
    createTaskDescription: document.getElementById("new-task-description"),
    createTaskTitleError: document.getElementById("new-task-title-error"),
    createTaskDescriptionError: document.getElementById("new-task-description-error"),
    createTaskStatus: document.getElementById("create-task-status"),
    createTaskSubmit: document.getElementById("create-task-submit"),
    filterQuery: document.getElementById("filter-query"),
    filterStatus: document.getElementById("filter-status"),
    filterReadyOnly: document.getElementById("filter-ready-only"),
    tasksBody: document.getElementById("tasks-body"),
    depsBody: document.getElementById("deps-body"),
    agentsCount: document.getElementById("agents-count"),
    agentsBody: document.getElementById("agents-body"),
    lastRefresh: document.getElementById("last-refresh"),
    errorState: document.getElementById("error-state"),
    tabButtons: Array.from(document.querySelectorAll("[data-view-tab]")),
    viewOverview: document.getElementById("view-overview"),
    viewKanban: document.getElementById("view-kanban"),
    viewGraph: document.getElementById("view-graph"),
    kanbanPendingCount: document.getElementById("kanban-pending-count"),
    kanbanInProgressCount: document.getElementById("kanban-in-progress-count"),
    kanbanDoneCount: document.getElementById("kanban-done-count"),
    kanbanPending: document.getElementById("kanban-pending"),
    kanbanInProgress: document.getElementById("kanban-in-progress"),
    kanbanDone: document.getElementById("kanban-done"),
    graphMeta: document.getElementById("graph-meta"),
    graphZoomIn: document.getElementById("graph-zoom-in"),
    graphZoomOut: document.getElementById("graph-zoom-out"),
    graphFit: document.getElementById("graph-fit"),
    graphExportSVG: document.getElementById("graph-export-svg"),
    graphWrap: document.querySelector(".graph-wrap"),
    graphSVG: document.getElementById("dag-graph"),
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

    el.tabButtons.forEach((btn) => {
      btn.addEventListener("click", () => {
        setActiveView(btn.dataset.viewTab || "overview");
      });
    });

    const onFilterChange = () => {
      syncFiltersFromControls();
      render();
    };

    el.filterQuery.addEventListener("input", onFilterChange);
    el.filterStatus.addEventListener("change", onFilterChange);
    el.filterReadyOnly.addEventListener("change", onFilterChange);

    if (hasCreateTaskControls()) {
      el.createTaskForm.addEventListener("submit", handleCreateTaskSubmit);
      el.createTaskTitle.addEventListener("blur", validateCreateTaskTitle);
      el.createTaskTitle.addEventListener("input", () => {
        if (el.createTaskTitle.classList.contains("is-invalid")) {
          validateCreateTaskTitle();
        }
        if (el.createTaskStatus.classList.contains("status-err")) {
          setCreateTaskStatus("");
        }
      });
      el.createTaskDescription.addEventListener("input", () => {
        clearFieldError(el.createTaskDescription, el.createTaskDescriptionError);
        if (el.createTaskStatus.classList.contains("status-err")) {
          setCreateTaskStatus("");
        }
      });
      syncCreateTaskSubmitState();
    }

    el.graphZoomIn.addEventListener("click", zoomGraphIn);
    el.graphZoomOut.addEventListener("click", zoomGraphOut);
    el.graphFit.addEventListener("click", fitGraph);
    el.graphExportSVG.addEventListener("click", downloadGraphSVG);

    window.addEventListener("hashchange", () => {
      setActiveView(parseViewFromHash(window.location.hash), { syncHash: false });
    });

    syncFiltersFromControls();
    setActiveView(parseViewFromHash(window.location.hash), { replaceHash: true });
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
    if (payload && typeof payload === "object") {
      for (const key of preferredKeys) {
        if (!Object.prototype.hasOwnProperty.call(payload, key)) {
          continue;
        }

        const value = payload[key];
        if (Array.isArray(value)) {
          return value;
        }

        if (value === null || value === undefined) {
          return [];
        }

        const mapped = toObjectList(value);
        if (mapped.length > 0) {
          return mapped;
        }
      }
    }

    const fallbackList = toObjectList(payload);
    if (fallbackList.length > 0) {
      return fallbackList;
    }

    return [];
  }

  async function refreshData() {
    try {
      const [tasksPayload, depsPayload, readyPayload, agentsPayload] = await Promise.all([
        fetchJSON("/api/tasks"),
        fetchJSON("/api/deps"),
        fetchJSON("/api/ready"),
        fetchJSON("/api/agents"),
      ]);

      state.tasks = extractList(tasksPayload, ["tasks", "data", "items"]).map(normalizeTask);
      state.deps = extractList(depsPayload, ["deps", "dependencies", "data", "items"]).map(normalizeDep);
      state.ready = extractList(readyPayload, ["ready", "tasks", "data", "items"]).map(normalizeTask);
      state.agents = extractList(agentsPayload, ["agents", "data", "items"]).map(normalizeAgent);

      render();
      setErrorState("");
    } catch (err) {
      setErrorState(err instanceof Error ? err.message : "Unknown error");
    } finally {
      setRefreshState();
    }
  }

  function hasCreateTaskControls() {
    return Boolean(
      el.createTaskForm &&
        el.createTaskTitle &&
        el.createTaskDescription &&
        el.createTaskTitleError &&
        el.createTaskDescriptionError &&
        el.createTaskStatus &&
        el.createTaskSubmit
    );
  }

  async function handleCreateTaskSubmit(event) {
    event.preventDefault();
    if (!hasCreateTaskControls() || state.createTaskSubmitting) {
      return;
    }

    const taskInput = validateCreateTaskForm();
    if (!taskInput.valid) {
      setCreateTaskStatus("Please fix the highlighted field.", "status-err");
      return;
    }

    state.createTaskSubmitting = true;
    syncCreateTaskSubmitState();
    setCreateTaskStatus("Creating task...", "status-busy");

    try {
      const response = await fetch("/api/tasks", {
        method: "POST",
        headers: {
          Accept: "application/json",
          "Content-Type": "application/json",
        },
        body: JSON.stringify({
          title: taskInput.title,
          description: taskInput.description,
        }),
      });

      if (!response.ok) {
        throw new Error(await readErrorResponse(response, `POST /api/tasks returned ${response.status}`));
      }

      await response.json().catch(() => null);
      el.createTaskForm.reset();
      clearCreateTaskValidation();
      setCreateTaskStatus("Task created.", "status-ok");
      await refreshData();
    } catch (err) {
      setCreateTaskStatus(err instanceof Error ? err.message : "Unable to create task.", "status-err");
    } finally {
      state.createTaskSubmitting = false;
      syncCreateTaskSubmitState();
    }
  }

  function validateCreateTaskForm() {
    const title = String(el.createTaskTitle.value || "").trim();
    const description = String(el.createTaskDescription.value || "").trim();
    const titleValid = validateCreateTaskTitle();
    clearFieldError(el.createTaskDescription, el.createTaskDescriptionError);

    return {
      valid: titleValid,
      title,
      description,
    };
  }

  function validateCreateTaskTitle() {
    const title = String(el.createTaskTitle.value || "").trim();
    if (!title) {
      setFieldError(el.createTaskTitle, el.createTaskTitleError, "Title is required.");
      return false;
    }

    clearFieldError(el.createTaskTitle, el.createTaskTitleError);
    return true;
  }

  function clearCreateTaskValidation() {
    clearFieldError(el.createTaskTitle, el.createTaskTitleError);
    clearFieldError(el.createTaskDescription, el.createTaskDescriptionError);
  }

  function setFieldError(field, messageEl, message) {
    if (!field || !messageEl) {
      return;
    }

    field.classList.add("is-invalid");
    field.setAttribute("aria-invalid", "true");
    messageEl.hidden = false;
    messageEl.textContent = message;
  }

  function clearFieldError(field, messageEl) {
    if (!field || !messageEl) {
      return;
    }

    field.classList.remove("is-invalid");
    field.removeAttribute("aria-invalid");
    messageEl.hidden = true;
    messageEl.textContent = "";
  }

  function setCreateTaskStatus(message, level) {
    if (!el.createTaskStatus) {
      return;
    }

    el.createTaskStatus.textContent = message;
    el.createTaskStatus.classList.remove("status-ok", "status-err", "status-busy");

    if (level) {
      el.createTaskStatus.classList.add(level);
    }
  }

  function syncCreateTaskSubmitState() {
    if (!el.createTaskSubmit) {
      return;
    }

    el.createTaskSubmit.disabled = state.createTaskSubmitting;
    el.createTaskSubmit.textContent = state.createTaskSubmitting ? "Creating..." : "Create task";
  }

  async function readErrorResponse(response, fallbackMessage) {
    try {
      const message = (await response.text()).trim();
      if (message) {
        return message;
      }
    } catch (err) {
      // Ignore body parsing errors and use fallback.
    }
    return fallbackMessage;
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
    const readySet = new Set(state.ready.map((t) => t.id).filter(Boolean));
    const filteredTasks = filterTasks(state.tasks, readySet);
    const visibleTaskIDs = new Set(filteredTasks.map((task) => task.id).filter(Boolean));
    const filteredDeps = state.deps.filter((dep) => visibleTaskIDs.has(dep.prereqID) && visibleTaskIDs.has(dep.taskID));

    el.countTotal.textContent = String(state.tasks.length);
    el.countPending.textContent = String(counts.pending);
    el.countInProgress.textContent = String(counts.in_progress);
    el.countDone.textContent = String(counts.done);
    el.countReady.textContent = String(state.ready.length);

    el.taskCountLabel.textContent = formatFilteredCount(filteredTasks.length, state.tasks.length, "task");
    el.depCountLabel.textContent = `${state.deps.length} dependenc${state.deps.length === 1 ? "y" : "ies"}`;

    renderTasks(filteredTasks, readySet);
    renderDeps(state.deps);
    renderKanban(filteredTasks, readySet);
    renderGraph(filteredTasks, filteredDeps);
    renderAgents(state.agents, state.tasks);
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
        const id = sanitize(task.id);
        const title = sanitize(task.title);
        const status = sanitize(task.status);
        const claimedBy = sanitize(task.claimedBy);
        const created = sanitize(task.createdAt);
        const updated = sanitize(task.updatedAt);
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
        const prereq = sanitize(dep.prereqID);
        const task = sanitize(dep.taskID);
        return `<tr>
          <td><code>${prereq || "-"}</code></td>
          <td><code>${task || "-"}</code></td>
        </tr>`;
      })
      .join("");

    el.depsBody.innerHTML = rows;
  }

  function renderKanban(tasks, readySet) {
    const pending = tasks.filter((t) => t.status === "pending");
    const inProgress = tasks.filter((t) => t.status === "in_progress");
    const done = tasks.filter((t) => t.status === "done");

    el.kanbanPendingCount.textContent = String(pending.length);
    el.kanbanInProgressCount.textContent = String(inProgress.length);
    el.kanbanDoneCount.textContent = String(done.length);

    el.kanbanPending.innerHTML = renderKanbanCards(pending, readySet);
    el.kanbanInProgress.innerHTML = renderKanbanCards(inProgress, readySet);
    el.kanbanDone.innerHTML = renderKanbanCards(done, readySet);
  }

  function renderKanbanCards(tasks, readySet) {
    if (tasks.length === 0) {
      return '<div class="empty-cell">No tasks</div>';
    }

    return tasks
      .map((task) => {
        const ready = task.status === "pending" && readySet.has(task.id);
        const readyChip = ready ? '<span class="kanban-chip ready">Ready</span>' : "";
        const claimed = task.claimedBy ? `<p class="kanban-meta">Claimed by ${sanitize(task.claimedBy)}</p>` : "";
        return `<article class="kanban-card">
          <p class="kanban-title">${sanitize(task.title || task.id)}</p>
          <p class="kanban-id"><code>${sanitize(task.id)}</code></p>
          <div class="kanban-tags">
            <span class="badge ${sanitize(task.status)}">${sanitize(task.status)}</span>
            ${readyChip}
          </div>
          ${claimed}
        </article>`;
      })
      .join("");
  }

  function renderGraph(tasks, deps) {
    const svg = el.graphSVG;
    const graphTasks = tasks.filter((task) => task.id);
    const graphTaskIDs = new Set(graphTasks.map((task) => task.id));
    const graphDeps = deps.filter((dep) => graphTaskIDs.has(dep.prereqID) && graphTaskIDs.has(dep.taskID));

    el.graphMeta.textContent = `${graphTasks.length} node${graphTasks.length === 1 ? "" : "s"}, ${graphDeps.length} edge${graphDeps.length === 1 ? "" : "s"}`;

    if (graphTasks.length === 0) {
      const message = state.tasks.length > 0 ? "No tasks match active filters" : "No tasks to render";
      setGraphBaseViewBox(0, 0, 640, 120);
      svg.innerHTML = `<text x="20" y="40" class="graph-empty">${sanitize(message)}</text>`;
      applyGraphZoom();
      return;
    }

    const { perLevel } = computeGraphLevels(graphTasks, graphDeps);
    const levelCount = Math.max(1, perLevel.length);
    const maxRows = Math.max(1, ...perLevel.map((col) => col.length));

    const nodeWidth = 220;
    const nodeHeight = 60;
    const colGap = 260;
    const rowGap = 92;
    const padX = 32;
    const padY = 28;
    const width = padX * 2 + (levelCount-1) * colGap + nodeWidth;
    const height = padY * 2 + Math.max(1, maxRows-1) * rowGap + nodeHeight;

    const pos = new Map();
    perLevel.forEach((col, level) => {
      col.forEach((task, row) => {
        pos.set(task.id, {
          x: padX + level * colGap,
          y: padY + row * rowGap,
        });
      });
    });

    const parts = [];
    parts.push(`<defs>
      <marker id="arrow-head" markerWidth="8" markerHeight="8" refX="7" refY="4" orient="auto">
        <path d="M0,0 L8,4 L0,8 z" class="graph-arrow" />
      </marker>
    </defs>`);

    graphDeps.forEach((dep) => {
      const from = pos.get(dep.prereqID);
      const to = pos.get(dep.taskID);
      if (!from || !to) return;

      const x1 = from.x + nodeWidth;
      const y1 = from.y + nodeHeight / 2;
      const x2 = to.x;
      const y2 = to.y + nodeHeight / 2;
      const c1 = x1 + 38;
      const c2 = x2 - 38;

      parts.push(
        `<path d="M ${x1} ${y1} C ${c1} ${y1}, ${c2} ${y2}, ${x2} ${y2}" class="graph-edge" marker-end="url(#arrow-head)" />`
      );
    });

    graphTasks.forEach((task) => {
      const p = pos.get(task.id);
      if (!p) return;
      const statusClass = task.status === "in_progress" ? "in-progress" : task.status;
      const title = sanitize(clip(task.title || task.id, 36));
      const tid = sanitize(clip(task.id, 24));

      parts.push(`<g transform="translate(${p.x}, ${p.y})">
        <rect width="${nodeWidth}" height="${nodeHeight}" rx="12" class="graph-node ${statusClass}" />
        <text x="12" y="24" class="graph-node-title">${title}</text>
        <text x="12" y="44" class="graph-node-id">${tid}</text>
      </g>`);
    });

    setGraphBaseViewBox(0, 0, width, height);
    svg.innerHTML = parts.join("");
    applyGraphZoom();
  }

  function renderAgents(agents, tasks) {
    const claimCounts = tasks.reduce((acc, task) => {
      if (!task.claimedBy) {
        return acc;
      }
      acc.set(task.claimedBy, (acc.get(task.claimedBy) || 0) + 1);
      return acc;
    }, new Map());

    const sortedAgents = [...agents].sort((a, b) => a.id.localeCompare(b.id));
    el.agentsCount.textContent = `${sortedAgents.length} agent${sortedAgents.length === 1 ? "" : "s"}`;

    if (sortedAgents.length === 0) {
      el.agentsBody.innerHTML = '<p class="agents-empty">No agent summary available</p>';
      return;
    }

    const rows = sortedAgents
      .map((agent) => {
        const id = sanitize(agent.id || "unknown");
        const heartbeat = sanitize(agent.lastHeartbeat || "-");
        const claimed = claimCounts.get(agent.id) || 0;
        return `<tr>
          <td><code>${id}</code></td>
          <td>${heartbeat}</td>
          <td>${claimed}</td>
        </tr>`;
      })
      .join("");

    el.agentsBody.innerHTML = `<div class="table-wrap">
      <table>
        <thead>
          <tr>
            <th>Agent</th>
            <th>Last Heartbeat</th>
            <th>Claimed Tasks</th>
          </tr>
        </thead>
        <tbody>${rows}</tbody>
      </table>
    </div>`;
  }

  function syncFiltersFromControls() {
    const query = String(el.filterQuery.value || "").trim().toLowerCase();
    const statusRaw = String(el.filterStatus.value || "all").trim().toLowerCase();

    state.filters.query = query;
    state.filters.status = VALID_STATUSES.has(statusRaw) ? statusRaw : "all";
    state.filters.readyOnly = Boolean(el.filterReadyOnly.checked);
  }

  function filterTasks(tasks, readySet) {
    return tasks.filter((task) => {
      if (state.filters.status !== "all" && task.status !== state.filters.status) {
        return false;
      }

      if (state.filters.readyOnly && !readySet.has(task.id)) {
        return false;
      }

      if (state.filters.query) {
        const searchable = `${task.id} ${task.title}`.toLowerCase();
        if (!searchable.includes(state.filters.query)) {
          return false;
        }
      }

      return true;
    });
  }

  function setGraphBaseViewBox(x, y, width, height) {
    state.graphBaseViewBox = { x, y, width, height };
  }

  function zoomGraphIn() {
    state.graphZoom = clamp(state.graphZoom * GRAPH_ZOOM_STEP, GRAPH_ZOOM_MIN, GRAPH_ZOOM_MAX);
    applyGraphZoom();
  }

  function zoomGraphOut() {
    state.graphZoom = clamp(state.graphZoom / GRAPH_ZOOM_STEP, GRAPH_ZOOM_MIN, GRAPH_ZOOM_MAX);
    applyGraphZoom();
  }

  function fitGraph() {
    state.graphZoom = 1;
    applyGraphZoom(true);
  }

  function downloadGraphSVG() {
    if (!el.graphSVG) {
      return;
    }

    const svgClone = el.graphSVG.cloneNode(true);
    const base = state.graphBaseViewBox;
    const viewBox = el.graphSVG.getAttribute("viewBox") || `${base.x} ${base.y} ${base.width} ${base.height}`;
    const width = Math.max(1, Math.round(base.width || 640));
    const height = Math.max(1, Math.round(base.height || 120));

    svgClone.setAttribute("xmlns", "http://www.w3.org/2000/svg");
    svgClone.setAttribute("version", "1.1");
    svgClone.setAttribute("viewBox", viewBox);
    svgClone.setAttribute("width", String(width));
    svgClone.setAttribute("height", String(height));

    const styleNode = document.createElementNS("http://www.w3.org/2000/svg", "style");
    styleNode.textContent = GRAPH_EXPORT_STYLES;
    svgClone.insertBefore(styleNode, svgClone.firstChild);

    const svgText = `<?xml version="1.0" encoding="UTF-8"?>\n${svgClone.outerHTML}`;
    const blob = new Blob([svgText], { type: "image/svg+xml;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `dag-graph-${formatTimestampForFilename(new Date())}.svg`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 0);
  }

  function applyGraphZoom(resetScroll) {
    const base = state.graphBaseViewBox;
    if (!base || base.width <= 0 || base.height <= 0) {
      return;
    }

    const zoom = clamp(state.graphZoom, GRAPH_ZOOM_MIN, GRAPH_ZOOM_MAX);
    state.graphZoom = zoom;

    const viewWidth = base.width / zoom;
    const viewHeight = base.height / zoom;
    const viewX = base.x + (base.width - viewWidth) / 2;
    const viewY = base.y + (base.height - viewHeight) / 2;

    el.graphSVG.setAttribute("viewBox", `${viewX} ${viewY} ${viewWidth} ${viewHeight}`);

    if (resetScroll) {
      el.graphWrap.scrollTop = 0;
      el.graphWrap.scrollLeft = 0;
    }
  }

  function clamp(value, min, max) {
    return Math.max(min, Math.min(max, value));
  }

  function formatFilteredCount(filtered, total, noun) {
    if (filtered === total) {
      return `${total} ${noun}${total === 1 ? "" : "s"}`;
    }
    return `${filtered} of ${total} ${noun}${total === 1 ? "" : "s"}`;
  }

  function formatTimestampForFilename(date) {
    const pad2 = (value) => String(value).padStart(2, "0");
    return [
      date.getFullYear(),
      pad2(date.getMonth() + 1),
      pad2(date.getDate()),
      "-",
      pad2(date.getHours()),
      pad2(date.getMinutes()),
      pad2(date.getSeconds()),
    ].join("");
  }

  function parseViewFromHash(hash) {
    const candidate = String(hash || "")
      .replace(/^#/, "")
      .trim()
      .toLowerCase();
    if (VALID_VIEWS.has(candidate)) {
      return candidate;
    }
    return "overview";
  }

  function toObjectList(value) {
    if (!value || typeof value !== "object" || Array.isArray(value)) {
      return [];
    }

    const values = Object.values(value);
    if (values.length === 0) {
      return [];
    }

    const looksLikeObjectMap = values.every((item) => item && typeof item === "object" && !Array.isArray(item));
    return looksLikeObjectMap ? values : [];
  }

  function pickString(...values) {
    for (const value of values) {
      if (value === null || value === undefined) {
        continue;
      }
      return String(value);
    }
    return "";
  }

  function computeGraphLevels(tasks, deps) {
    const taskByID = new Map(tasks.map((t) => [t.id, t]));
    const incoming = new Map();
    const outgoing = new Map();
    const indegree = new Map();
    const levels = new Map();

    tasks.forEach((task) => {
      incoming.set(task.id, []);
      outgoing.set(task.id, []);
      indegree.set(task.id, 0);
      levels.set(task.id, 0);
    });

    deps.forEach((dep) => {
      if (!taskByID.has(dep.prereqID) || !taskByID.has(dep.taskID)) return;
      outgoing.get(dep.prereqID).push(dep.taskID);
      incoming.get(dep.taskID).push(dep.prereqID);
      indegree.set(dep.taskID, (indegree.get(dep.taskID) || 0) + 1);
    });

    const queue = [];
    tasks.forEach((task) => {
      if ((indegree.get(task.id) || 0) === 0) queue.push(task.id);
    });
    queue.sort();

    const visited = new Set();
    while (queue.length > 0) {
      const id = queue.shift();
      visited.add(id);
      const baseLevel = levels.get(id) || 0;
      const neighbors = outgoing.get(id) || [];

      neighbors.forEach((next) => {
        levels.set(next, Math.max(levels.get(next) || 0, baseLevel + 1));
        indegree.set(next, (indegree.get(next) || 0) - 1);
        if ((indegree.get(next) || 0) === 0) queue.push(next);
      });
    }

    tasks.forEach((task) => {
      if (!visited.has(task.id)) levels.set(task.id, 0);
    });

    const maxLevel = Math.max(0, ...Array.from(levels.values()));
    const perLevel = Array.from({ length: maxLevel + 1 }, () => []);
    tasks.forEach((task) => {
      perLevel[levels.get(task.id) || 0].push(task);
    });
    perLevel.forEach((col) => col.sort((a, b) => a.id.localeCompare(b.id)));

    return { perLevel };
  }

  function normalizeTask(task) {
    return {
      id: pickString(task?.id, task?.ID, task?.task_id, task?.taskID),
      title: pickString(task?.title, task?.Title),
      description: pickString(task?.description, task?.Description),
      status: pickString(task?.status, task?.Status).toLowerCase(),
      claimedBy: pickString(task?.claimed_by, task?.claimedBy, task?.ClaimedBy, task?.agent_id, task?.agentID),
      createdAt: pickString(task?.created_at, task?.createdAt, task?.CreatedAt),
      updatedAt: pickString(task?.updated_at, task?.updatedAt, task?.UpdatedAt),
    };
  }

  function normalizeDep(dep) {
    return {
      prereqID: pickString(dep?.prereq_id, dep?.prereqID, dep?.PrereqID, dep?.from, dep?.source),
      taskID: pickString(dep?.task_id, dep?.taskID, dep?.TaskID, dep?.to, dep?.target),
    };
  }

  function normalizeAgent(agent) {
    return {
      id: pickString(agent?.id, agent?.ID, agent?.agent_id, agent?.agentID),
      lastHeartbeat: pickString(agent?.last_heartbeat, agent?.lastHeartbeat, agent?.LastHeartbeat, agent?.heartbeat),
    };
  }

  function setActiveView(view, options) {
    const settings = options || {};
    const normalizedView = VALID_VIEWS.has(view) ? view : "overview";
    state.activeView = normalizedView;

    el.tabButtons.forEach((btn) => {
      const active = btn.dataset.viewTab === normalizedView;
      btn.classList.toggle("is-active", active);
    });

    el.viewOverview.hidden = normalizedView !== "overview";
    el.viewKanban.hidden = normalizedView !== "kanban";
    el.viewGraph.hidden = normalizedView !== "graph";

    if (settings.syncHash === false) {
      return;
    }

    const nextHash = `#${normalizedView}`;
    if (window.location.hash === nextHash) {
      return;
    }

    if (settings.replaceHash) {
      window.history.replaceState(null, "", nextHash);
      return;
    }

    window.location.hash = normalizedView;
  }

  function clip(value, maxLen) {
    if (value.length <= maxLen) return value;
    return `${value.slice(0, maxLen - 1)}...`;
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
