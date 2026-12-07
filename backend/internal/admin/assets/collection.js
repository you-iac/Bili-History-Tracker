/* 调度统计图保持真实时间间隔，区分零采集、未采样和半小时部分覆盖。 */
(() => {
  "use strict";
  function timeline(data) {
    const points = new Map(data.points.map(point => [point.at, point]));
    const count = Math.floor((data.now - data.from) / data.bucket_ms) + 1;
    return Array.from({ length: count }, (_, index) => points.get(data.from + index * data.bucket_ms) || null);
  }
  function backlogPath(points, x, y) {
    let previous = false;
    return points.map((point, index) => {
      if (point?.backlog == null) { previous = false; return ""; }
      const command = previous ? "L" : "M";
      previous = true;
      return `${command}${x(index)} ${y(point.backlog)}`;
    }).join(" ");
  }
  function formatDuration(ms) {
    if (!Number.isFinite(ms) || ms < 0) return "—";
    if (ms < 1000) return `${Math.round(ms)} 毫秒`;
    if (ms < 60000) return `${(ms / 1000).toFixed(1)} 秒`;
    const minutes = Math.floor(ms / 60000), seconds = Math.round((ms % 60000) / 1000);
    return seconds ? `${minutes} 分 ${seconds} 秒` : `${minutes} 分钟`;
  }
  if (typeof module !== "undefined") module.exports = { timeline, backlogPath, formatDuration };
  if (typeof document === "undefined") return;
  const panel = document.querySelector("[data-collection]");
  if (!panel) return;

  const range = panel.querySelector("[data-collection-range]");
  const status = panel.querySelector("[data-collection-status]");
  const detail = panel.querySelector("[data-collection-detail]");
  const charts = panel.querySelectorAll("[data-collection-chart]");
  const number = new Intl.NumberFormat("zh-CN");
  const percent = new Intl.NumberFormat("zh-CN", { style: "percent", maximumFractionDigits: 1 });
  const clock = new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });
  const date = new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
  const svg = (tag, attrs, text) => {
    const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, value);
    if (text !== undefined) node.textContent = text;
    return node;
  };
  let data, slots, controller, selected, resizeFrame;

  function describe(index) {
    selected = Math.max(0, Math.min(slots.length - 1, index));
    const at = data.from + selected * data.bucket_ms;
    const point = slots[selected], live = range.value === "live";
    const parts = [`${live ? clock.format(at) : date.format(at)} 起`];
    if (!point) parts.push("无记录");
    else {
      parts.push(`成功 ${number.format(point.success)} · 失败 ${number.format(point.failure)}`);
      if (point.success) parts.push(`平均成功耗时 ${formatDuration(point.success_duration_ms / point.success)}`);
      parts.push(point.backlog == null ? "积压未采样" : `积压 ${number.format(point.backlog)}`);
      if (point.backlog_peak != null) parts.push(`期间峰值 ${number.format(point.backlog_peak)}`);
      if (live && selected === slots.length - 1) parts.push("统计中");
      if (!live && point.observed_ms < data.bucket_ms) parts.push("部分覆盖");
    }
    detail.textContent = parts.join("　");
    detail.hidden = false;
  }

  function draw(container) {
    const restoreFocus = container.contains(document.activeElement);
    const queries = container.dataset.collectionChart === "queries";
    const width = Math.max(230, container.clientWidth), height = 155;
    const left = 50, right = width - 12, top = 9, bottom = height - 25;
    const max = Math.max(1, ...slots.map(point => !point ? 0 : queries ? point.success + point.failure : point.backlog ?? 0));
    const step = (right - left) / slots.length;
    const x = index => left + step * (index + 0.5);
    const y = value => bottom - (bottom - top) * value / max;
    const chart = svg("svg", { viewBox: `0 0 ${width} ${height}`, tabindex: 0, role: "img",
      "aria-label": `${queries ? "调度采集次数" : "待采集视频数"}，用左右方向键查看每个时间段` });
    for (const value of new Set([0, Math.round(max / 2), max])) {
      chart.append(svg("line", { x1: left, x2: right, y1: y(value), y2: y(value), class: "collection-grid" }),
        svg("text", { x: left - 7, y: y(value) + 4, "text-anchor": "end" }, number.format(value)));
    }
    const label = range.value === "live" ? clock : date;
    for (const [fraction, align] of [[0, "start"], [0.5, "middle"], [1, "end"]]) {
      const index = Math.round((slots.length - 1) * fraction);
      chart.append(svg("text", { x: x(index), y: height - 4, "text-anchor": align }, label.format(data.from + index * data.bucket_ms)));
    }
    if (queries) {
      const bar = (index, base, size) => `M${x(index) - step * 0.42} ${y(base)}v${y(size) - bottom}h${step * 0.84}v${bottom - y(size)}Z`;
      for (const series of ["success", "failure"]) {
        const path = slots.map((point, index) => point?.[series] ? bar(index, series === "success" ? 0 : point.success, point[series]) : "").join(" ");
        chart.append(svg("path", { d: path, class: `collection-bar-${series}` }));
      }
    } else {
      chart.append(svg("path", { d: backlogPath(slots, x, y), class: "collection-line" }));
      slots.forEach((point, index) => {
        if (point?.backlog != null && slots[index - 1]?.backlog == null && slots[index + 1]?.backlog == null) {
          chart.append(svg("circle", { cx: x(index), cy: y(point.backlog), r: 3, class: "collection-dot" }));
        }
      });
    }
    const guideX = selected == null ? 0 : x(selected);
    const guide = svg("line", { x1: guideX, x2: guideX, y1: top, y2: bottom, class: "collection-guide", visibility: selected == null ? "hidden" : "visible" });
    chart.append(guide);
    const show = index => {
      describe(index);
      for (const line of panel.querySelectorAll(".collection-guide")) {
        const cx = Number(line.getAttribute("data-left")) + Number(line.getAttribute("data-step")) * (selected + 0.5);
        line.setAttribute("x1", cx);
        line.setAttribute("x2", cx);
        line.setAttribute("visibility", "visible");
      }
    };
    guide.setAttribute("data-left", left);
    guide.setAttribute("data-step", step);
    chart.addEventListener("pointermove", event => {
      const rect = chart.getBoundingClientRect();
      show(Math.floor(((event.clientX - rect.left) * width / rect.width - left) / step));
    });
    chart.addEventListener("focus", () => show(selected ?? slots.length - 1));
    chart.addEventListener("keydown", event => {
      if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
      event.preventDefault();
      show(selected + (event.key === "ArrowLeft" ? -1 : 1));
    });
    container.replaceChildren(chart);
    if (restoreFocus) chart.focus({ preventScroll: true });
  }

  function display() {
    const success = data.points.reduce((sum, point) => sum + point.success, 0);
    const failure = data.points.reduce((sum, point) => sum + point.failure, 0);
    const total = success + failure;
    panel.querySelector("[data-collection-total]").textContent = data.points.length ? number.format(total) : "—";
    panel.querySelector("[data-collection-success]").textContent = data.points.length ? number.format(success) : "—";
    panel.querySelector("[data-collection-failure]").textContent = data.points.length ? number.format(failure) : "—";
    panel.querySelector("[data-collection-rate]").textContent = total ? percent.format(success / total) : "—";
    const successMs = data.points.reduce((sum, point) => sum + (point.success_duration_ms || 0), 0);
    panel.querySelector("[data-collection-avg]").textContent = success ? formatDuration(successMs / success) : "—";
    const sample = data.backlog;
    panel.querySelector("[data-collection-count]").textContent = sample ? number.format(sample.count) : "—";
    const mins = sample?.oldest_due == null ? null : Math.floor((sample.at - sample.oldest_due) / 60000);
    panel.querySelector("[data-collection-delay]").textContent = mins == null ? "—" :
      mins < 1 ? "不足 1 分钟" : mins < 60 ? `${mins} 分钟` : `${Math.floor(mins / 60)} 小时 ${mins % 60} 分钟`;
    panel.querySelector("[data-collection-sample]").textContent = sample ?
      `积压采样于 ${clock.format(sample.at)}（北京时间）${data.now - sample.at >= 90000 ? " · 采样已延迟" : ""}` : "暂无积压采样";
    status.textContent = data.points.length ? "北京时间 · 仅统计自动调度 · 缺失时段留空" : "所选时段暂无采集历史。";
    status.textContent += range.value === "live" ? " · 当前 30 秒窗口统计中" : " · 每半小时更新历史，当前窗口结束后入库";
    charts.forEach(draw);
  }

  async function refresh() {
    controller?.abort();
    const request = new AbortController();
    controller = request;
    try {
      const response = await fetch(`/logs/collection?range=${range.value}`, { signal: request.signal });
      if (!response.ok) throw new Error();
      const next = await response.json();
      if (request !== controller) return;
      data = next;
      slots = timeline(data);
      display();
      if (!detail.hidden) describe(selected);
    } catch (error) {
      if (request === controller && error.name !== "AbortError") {
        status.textContent = data ? "更新失败，保留上次统计。" : "暂时无法读取采集统计。";
      }
    }
  }

  range.addEventListener("change", () => {
    data = null;
    selected = undefined;
    detail.hidden = true;
    for (const name of ["total", "success", "failure", "rate", "avg"]) {
      panel.querySelector(`[data-collection-${name}]`).textContent = "—";
    }
    charts.forEach(chart => chart.replaceChildren());
    status.textContent = "正在读取采集统计…";
    refresh();
  });
  const resize = new ResizeObserver(() => {
    cancelAnimationFrame(resizeFrame);
    if (data) resizeFrame = requestAnimationFrame(() => charts.forEach(draw));
  });
  charts.forEach(chart => resize.observe(chart));
  setInterval(() => { if (!document.hidden) refresh(); }, 30000);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
  refresh();
})();
