/* 调度控制页面只读取状态；应用临时设置时校验版本，轮询不会覆盖正在编辑的表单。 */
(() => {
  "use strict";
  const panel = document.querySelector("[data-scheduler]");
  if (!panel) return;
  const form = panel.querySelector("form");
  const button = form.querySelector("button");
  const message = panel.querySelector("[data-scheduler-message]");
  const stateText = panel.querySelector("[data-scheduler-state]");
  const clock = new Intl.DateTimeFormat("zh-CN", { timeZone: "Asia/Shanghai", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" });
  const labels = { initial: "初始状态", settings: "管理员应用设置", manual: "手动固定配额", hold: "保持配额", increase: "向需求配额增加", decrease: "向需求配额减少", capacity_limited: "达到最大配额，容量不足", rate_limited: "明确限流，配额减半", cooldown_extended: "延长平台冷却", cooldown: "平台冷却中", unhealthy: "查询异常，暂停自动调整", persistent_failure: "连续异常，配额减半并冷却" };
  const modes = { auto: "自动", manual: "手动" };
  let version, loaded = false, dirty = false, saving = false, controller;
  const field = name => form.elements.namedItem(name);
  const modeChanged = () => { field("quota").disabled = field("mode").value === "auto"; };
  form.addEventListener("input", () => { dirty = true; });
  field("mode").addEventListener("change", () => { dirty = true; modeChanged(); });

  function render(data, reset) {
    const { snapshot, history, now } = data;
    const { config, state } = snapshot;
    for (const key of ["quota", "needed", "base"]) panel.querySelector(`[data-scheduler-${key}]`).textContent = state.evaluated_at || key === "quota" ? state[key].toLocaleString("zh-CN") : "—";
    panel.querySelector("[data-scheduler-backlog]").textContent = state.evaluated_at ? state.demand.backlog.toLocaleString("zh-CN") : "—";
    panel.querySelector("[data-scheduler-mode]").textContent = `${modes[config.mode]}模式 · 每 ${config.decision_seconds} 秒决策`;
    const parts = [labels[state.reason] || state.reason, `追赶目标 ${(config.catchup_seconds || config.default_seconds) / 3600} 小时`];
    if (state.cooldown_until > now) parts.push(`平台冷却至 ${clock.format(state.cooldown_until)}`);
    if (state.next_decision > now) parts.push(`下次决策 ${clock.format(state.next_decision)}`);
    if (state.catchup_until) parts.push(`${state.catchup_until <= now ? "积压追赶已逾期，目标为" : "本轮追赶目标"} ${clock.format(state.catchup_until)}`);
    if (state.needed > config.max_quota) parts.push("计算需求超过最大配额");
    if (state.needed > config.http_quota) parts.push("上游请求预算可能不足，实际吞吐还取决于每个目标的请求次数");
    if (state.evaluated_at && now - state.evaluated_at > config.decision_seconds * 1000 + 60000) parts.push("控制状态更新已延迟");
    stateText.textContent = parts.join(" · ");
    if (reset || !loaded || !dirty) {
      version = snapshot.version;
      for (const key of ["mode", "quota", "min_quota", "max_quota", "decision_seconds", "http_quota"]) field(key).value = config[key];
      field("default_hours").value = config.default_seconds / 3600;
      field("catchup_hours").value = config.catchup_seconds / 3600;
      dirty = false; loaded = true; modeChanged();
    }
    const rows = history.map(entry => {
      const row = document.createElement("tr"), record = entry.record;
      for (const value of [clock.format(entry.at), modes[record.config.mode], record.state.quota, record.state.needed, record.state.demand.backlog, labels[entry.reason] || entry.reason]) {
        const cell = document.createElement("td"); cell.textContent = String(value); row.append(cell);
      }
      return row;
    });
    panel.querySelector("[data-scheduler-history]").replaceChildren(...rows);
    button.disabled = saving || !loaded;
  }

  async function refresh() {
    if (saving) return;
    controller?.abort();
    const request = new AbortController(); controller = request;
    try {
      const response = await fetch("/manage/scheduler", { signal: request.signal });
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (request === controller) render(data, false);
    } catch (error) { if (error.name !== "AbortError") stateText.textContent = "调度状态更新失败，请稍后重试。"; }
  }
  form.addEventListener("submit", async event => {
    event.preventDefault(); if (!loaded || saving) return;
    saving = true; button.disabled = true; controller?.abort(); message.textContent = "正在应用…";
    const config = { mode: field("mode").value };
    for (const key of ["quota", "min_quota", "max_quota", "decision_seconds", "http_quota"]) config[key] = Number(field(key).value);
    config.default_seconds = Math.round(Number(field("default_hours").value) * 3600);
    config.catchup_seconds = Math.round(Number(field("catchup_hours").value) * 3600);
    try {
      const response = await fetch("/manage/scheduler", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ version, config }) });
      const data = await response.json();
      if (!response.ok) throw new Error(data.error || "应用失败");
      render(data, true); message.textContent = "已应用，本次运行有效。";
    } catch (error) { message.textContent = error.message || "应用失败，请检查连接后重试。"; }
    finally { saving = false; button.disabled = false; }
  });
  setInterval(() => { if (!document.hidden) refresh(); }, 30000);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
  refresh();
})();
