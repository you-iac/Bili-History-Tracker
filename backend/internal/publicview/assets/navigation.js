/* 公开页模块导航：只请求白名单 GET 片段，保留原链接回退、独立列表状态和浏览历史。 */
(() => {
  "use strict";
  const keys = { creators: ["q", "rank", "creators_page"], updates: ["updates_page"], availability: ["issue", "issues_page"] };
  const defaults = { q: "", rank: "popular", issue: "unavailable", creators_page: "1", updates_page: "1", issues_page: "1" };
  function scopeForParam(param) { return Object.keys(keys).find(scope => keys[scope].includes(param)); }
  function stateKey(url, scope) { return JSON.stringify(keys[scope].map(key => url.searchParams.get(key) || defaults[key])); }
  function canonical(url) {
    const result = new URL(url);
    result.search = "";
    for (const [key, fallback] of Object.entries(defaults)) {
      const value = url.searchParams.get(key) || fallback;
      if (value !== fallback) result.searchParams.set(key, value);
    }
    return result;
  }
  // 旧模块中的 href/隐藏字段可能滞后；只取本次操作的一个参数，其余从当前地址合并。
  function changeURL(current, href, param) {
    const target = new URL(href, current), scope = scopeForParam(param);
    if (!scope || target.origin !== current.origin || target.pathname !== "/") return null;
    const next = canonical(current);
    next.searchParams.set(param, target.searchParams.get(param) || defaults[param]);
    if (param === "rank" || param === "q") next.searchParams.delete("creators_page");
    if (param === "issue") next.searchParams.delete("issues_page");
    next.hash = scope;
    return canonical(next);
  }
  function searchURL(current, value) {
    const target = new URL(current);
    target.searchParams.set("q", value.trim());
    return changeURL(current, target, "q");
  }
  function createRequests() {
    const active = new Map();
    return {
      start(scope) { this.cancel(scope); const token = { controller: new AbortController() }; active.set(scope, token); return token; },
      current(scope, token) { return active.get(scope) === token; },
      get(scope) { return active.get(scope); },
      finish(scope, token) { if (this.current(scope, token)) active.delete(scope); },
      cancel(scope) { const token = active.get(scope); if (token) { active.delete(scope); token.controller.abort(); } },
    };
  }
  async function fetchSection(scope, url, signal, fetcher = fetch) {
    const endpoint = new URL(`/public/sections/${scope}`, url);
    endpoint.search = url.search;
    const response = await fetcher(endpoint, { method: "GET", headers: { Accept: "text/html" }, credentials: "same-origin", cache: "no-store", signal });
    const type = response.headers.get("Content-Type") || "";
    if (type.includes("application/json")) {
      const body = await response.json();
      if (body.code === "RATE_LIMITED") throw new Error("访问较频繁，请稍后重试。");
      throw new Error("模块暂时无法读取，请重试。");
    }
    if (!response.ok || !type.startsWith("text/html") || response.headers.get("X-Public-Section") !== scope) throw new Error("模块暂时无法读取，请重试。");
    return response.text();
  }
  // 独立的截止时间结束UI等待，不能只依赖网络实现响应 abort。
  function withDeadline(work, controller, ms = 8000) {
    let timer, onAbort;
    const deadline = new Promise((resolve, reject) => {
      onAbort = () => reject(new Error("请求已取消。"));
      controller.signal.addEventListener("abort", onAbort, { once: true });
      if (controller.signal.aborted) onAbort();
      timer = setTimeout(() => { reject(new Error("读取超时，请重试。")); controller.abort(); }, ms);
    });
    return Promise.race([Promise.resolve().then(work), deadline]).finally(() => { clearTimeout(timer); controller.signal.removeEventListener("abort", onAbort); });
  }
  if (typeof module !== "undefined") module.exports = { scopeForParam, stateKey, changeURL, searchURL, createRequests, fetchSection, withDeadline };
  if (typeof document === "undefined") return;
  const scopes = Object.keys(keys).filter(scope => document.getElementById(scope)?.dataset.publicSection === scope);
  if (!scopes.length || !window.fetch || !window.AbortController || !history.pushState) return;
  const requests = createRequests(), mounted = new Map(scopes.map(scope => [scope, stateKey(new URL(location.href), scope)]));
  let historyGeneration = 0, restoringHistory = false, scrollTimer = 0;
  history.scrollRestoration = "manual";
  function saveScroll() {
    // 浏览器可限制高频History操作；记录失败不能中断页面请求或留下加载态。
    try { history.replaceState({ ...history.state, publicOverview: true, scroll: { x: scrollX, y: scrollY } }, "", location.href); } catch {}
  }
  saveScroll();
  function syncLinks() {
    const url = new URL(location.href);
    document.querySelectorAll("a[data-public-param]").forEach(link => {
      const next = changeURL(url, link.href, link.dataset.publicParam);
      if (next) link.href = next.href;
    });
    document.querySelectorAll("#creators input[type=hidden]").forEach(input => {
      if (Object.hasOwn(defaults, input.name)) input.value = url.searchParams.get(input.name) || defaults[input.name];
    });
    document.querySelectorAll("[data-section-fallback]").forEach(link => { link.href = url.href; });
    document.querySelectorAll("a[data-public-detail]").forEach(link => {
      const target = new URL(link.href); target.searchParams.set("from", url.pathname + url.search + url.hash); link.href = target.href;
    });
  }
  window.addEventListener("scroll", () => {
    if (restoringHistory || scrollTimer) return;
    scrollTimer = setTimeout(() => { scrollTimer = 0; if (!restoringHistory) saveScroll(); }, 500);
  }, { passive: true });
  function feedback(panel, message, retry = false) {
    panel.querySelector("[data-status-text]").textContent = message;
    panel.querySelector("[data-section-retry]").hidden = !retry;
    const fallback = panel.querySelector("[data-section-fallback]");
    fallback.hidden = !retry; fallback.href = location.href;
    panel.classList.toggle("section-failed", retry);
  }
  function replace(scope, html) {
    const parsed = new DOMParser().parseFromString(html, "text/html"), next = parsed.body.firstElementChild;
    if (parsed.body.children.length !== 1 || next?.id !== scope || !next.matches("section[data-public-section]") || next.dataset.publicSection !== scope || !next.querySelector("[data-status-text]") || !next.querySelector("[data-section-retry]") || !next.querySelector("[data-section-fallback]") || next.querySelector("script,iframe,object,embed,base")) throw new Error("模块响应无效，请重试。");
    const old = document.getElementById(scope), active = document.activeElement;
    const focused = old.contains(active), input = focused && active.matches("input[type=search]");
    const param = focused ? active.dataset.publicParam : "", label = focused ? active.textContent : "";
    const scroll = { x: scrollX, y: scrollY };
    old.replaceWith(next);
    syncLinks();
    if (focused) {
      const target = input ? next.querySelector("input[type=search]") : [...next.querySelectorAll("[data-public-param]")].find(link => link.dataset.publicParam === param && link.textContent === label);
      const focus = target || next.querySelector("h2");
      if (focus) { if (!target) focus.tabIndex = -1; focus.focus({ preventScroll: true }); }
    }
    document.dispatchEvent(new CustomEvent("publicview:section", { detail: next }));
    window.scrollTo({ left: scroll.x, top: scroll.y, behavior: "instant" });
    return next;
  }
  function load(scope, url, jump = false, force = false) {
    const wanted = stateKey(url, scope), pending = requests.get(scope);
    if (!force && pending?.wanted === wanted) return pending.promise;
    if (!force && !pending && mounted.get(scope) === wanted) {
      if (jump) document.getElementById(scope).scrollIntoView({ behavior: "smooth", block: "start" });
      return Promise.resolve();
    }
    const token = requests.start(scope), panel = document.getElementById(scope);
    token.wanted = wanted;
    panel.setAttribute("aria-busy", "true"); feedback(panel, "正在加载…");
    token.promise = (async () => {
    try {
      const html = await withDeadline(() => fetchSection(scope, url, token.controller.signal), token.controller);
      if (!requests.current(scope, token) || wanted !== stateKey(new URL(location.href), scope)) return;
      const next = replace(scope, html); mounted.set(scope, wanted);
      if (jump) next.scrollIntoView({ behavior: "smooth", block: "start" });
    } catch (error) {
      if (!requests.current(scope, token)) return;
      // 保留旧列表，重试使用当前 URL；限流虽为 HTTP200，也不能被插入为 HTML。
      const message = error.message === "访问较频繁，请稍后重试。" ? error.message : "加载失败，仍显示原内容。";
      feedback(document.getElementById(scope), message, true);
    } finally {
      if (requests.current(scope, token)) { document.getElementById(scope).removeAttribute("aria-busy"); requests.finish(scope, token); }
    }
    })();
    return token.promise;
  }
  function navigate(scope, url, jump = false) {
    if (!requests.get(scope) && mounted.get(scope) === stateKey(url, scope)) {
      if (jump) document.getElementById(scope).scrollIntoView({ behavior: "smooth", block: "start" });
      return Promise.resolve();
    }
    historyGeneration++;
    restoringHistory = false;
    if (url.href !== location.href) {
      saveScroll();
      try { history.pushState({ publicOverview: true, scroll: { x: scrollX, y: scrollY } }, "", url); }
      catch { location.assign(url.href); return Promise.resolve(); }
    }
    syncLinks();
    return load(scope, url, jump);
  }
  document.addEventListener("click", event => {
    const retry = event.target.closest("[data-section-retry]");
    if (retry) { const scope = retry.closest("[data-public-section]").dataset.publicSection; load(scope, new URL(location.href), false, true); return; }
    const link = event.target.closest("a[data-public-param]");
    if (!link || event.defaultPrevented || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || link.target || link.hasAttribute("download")) return;
    const scope = scopeForParam(link.dataset.publicParam);
    if (!scopes.includes(scope)) return;
    const next = changeURL(new URL(location.href), link.href, link.dataset.publicParam);
    if (!next) return;
    event.preventDefault(); navigate(scope, next, !!link.dataset.publicTarget);
  });
  document.addEventListener("submit", event => {
    const form = event.target;
    if (!form.matches("#creators form.search") || event.defaultPrevented) return;
    event.preventDefault(); navigate("creators", searchURL(new URL(location.href), new FormData(form).get("q") || ""));
  });
  window.addEventListener("popstate", async event => {
    const generation = ++historyGeneration, url = new URL(location.href), position = event.state?.scroll;
    restoringHistory = true;
    syncLinks();
    const pending = [];
    for (const scope of scopes) {
      requests.cancel(scope);
      const panel = document.getElementById(scope); panel.removeAttribute("aria-busy"); feedback(panel, "");
      if (mounted.get(scope) !== stateKey(url, scope)) pending.push(load(scope, url));
    }
    await Promise.allSettled(pending);
    if (generation === historyGeneration) {
      if (position) window.scrollTo({ left: position.x, top: position.y, behavior: "instant" });
      requestAnimationFrame(() => { if (generation === historyGeneration) restoringHistory = false; });
    }
  });
})();
