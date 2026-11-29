/* 图表与图片占位增强；模块替换后重新绑定头像失败回退，不参与网络请求或管理行为。 */
(() => {
  "use strict";
  const DAY = 86400000;
  function points(values) {
    return (Array.isArray(values) ? values : []).filter(point => Number.isFinite(point.at) && Number.isFinite(point.value) && point.value >= 0).sort((a, b) => a.at - b.at);
  }
  function segments(values) {
    const result = [];
    for (const point of values) {
      const last = result.at(-1);
      if (!last || point.at - last.at(-1).at > DAY) result.push([point]);
      else last.push(point);
    }
    return result;
  }
  if (typeof module !== "undefined") module.exports = { points, segments };
  if (typeof document === "undefined") return;
  const ns = "http://www.w3.org/2000/svg";
  const number = new Intl.NumberFormat("zh-CN", { notation: "compact", maximumFractionDigits: 1 });
  function node(tag, attrs, text) {
    const result = document.createElementNS(ns, tag);
    for (const [key, value] of Object.entries(attrs)) result.setAttribute(key, String(value));
    if (text !== undefined) result.textContent = text;
    return result;
  }
  function draw(container) {
    let series;
    try { series = JSON.parse(container.dataset.series); } catch { series = {}; }
    const data = points(series.points);
    if (!data.length) {
      const text = document.createElement("p"); text.className = "chart-empty"; text.textContent = "暂无记录，首次收录后会展示变化。"; container.replaceChildren(text); return;
    }
    const width = Math.max(230, container.clientWidth), height = container.clientHeight || 270;
    const left = 48, right = 18, top = 24, bottom = 32;
    const values = data.map(point => point.value);
    const span = Math.max(Math.max(...values) - Math.min(...values), Math.max(...values) * 0.04, 4);
    const low = Math.max(0, Math.floor(Math.min(...values) - span * 0.16));
    const high = Math.max(low + 4, Math.ceil(Math.max(...values) + span * 0.22));
    const start = data[0].at, end = data.at(-1).at;
    const x = point => end === start ? (left + width - right) / 2 : left + (point.at - start) / (end - start) * (width - left - right);
    const y = value => top + (1 - (value - low) / (high - low)) * (height - top - bottom);
    const svg = node("svg", { viewBox: `0 0 ${width} ${height}`, role: "img", "aria-label": `累计视频记录，${data.length} 个 UTC 日统计点` });
    svg.append(node("title", {}, "本站累计收录记录。统计缺口保留，不补造数据。"));
    for (let i = 0; i <= 4; i++) {
      const value = low + (high - low) * i / 4, py = y(value);
      svg.append(node("line", { x1: left, x2: width - right, y1: py, y2: py, stroke: "#e8eef9", "stroke-dasharray": "4 6" }));
      svg.append(node("text", { x: left - 9, y: py + 4, fill: "#92a1ba", "font-size": 12, "text-anchor": "end" }, number.format(Math.round(value))));
    }
    const tickIndexes = [...new Set([0, Math.round((data.length - 1) / 3), Math.round((data.length - 1) * 2 / 3), data.length - 1])];
    for (const index of tickIndexes) {
      const point = data[index];
      svg.append(node("text", { x: x(point), y: height - 8, fill: "#92a1ba", "font-size": 12, "text-anchor": "middle" }, new Date(point.at).toISOString().slice(5, 10)));
    }
    for (const group of segments(data)) {
      if (group.length > 1) {
        const path = group.map((point, index) => `${index ? "L" : "M"}${x(point)},${y(point.value)}`).join(" ");
        svg.append(node("path", { d: `${path} L${x(group.at(-1))},${height - bottom} L${x(group[0])},${height - bottom} Z`, fill: "#7194e8", opacity: .08 }));
        svg.append(node("path", { d: path, stroke: "#7294e5", "stroke-width": 2.8, fill: "none", "stroke-linejoin": "round" }));
      }
      for (const point of group) {
        const dot = node("circle", { cx: x(point), cy: y(point.value), r: 4, fill: "#7395e8", stroke: "#fff", "stroke-width": 2 });
        dot.append(node("title", {}, `${new Date(point.at).toISOString().slice(0, 10)} · ${new Intl.NumberFormat("zh-CN").format(point.value)} 条视频`)); svg.append(dot);
      }
    }
    container.replaceChildren(svg);
  }
  function images(root) {
    root.querySelectorAll(".avatar img").forEach(image => {
      image.addEventListener("error", () => { image.hidden = true; }, { once: true });
      if (image.complete && !image.naturalWidth) image.hidden = true;
    });
  }
  images(document);
  document.addEventListener("publicview:section", event => images(event.detail));
  const charts = [...document.querySelectorAll("[data-chart]")];
  charts.forEach(draw);
  if (typeof ResizeObserver !== "undefined") {
    const observer = new ResizeObserver(entries => entries.forEach(entry => draw(entry.target)));
    charts.forEach(chart => observer.observe(chart));
  }
})();
