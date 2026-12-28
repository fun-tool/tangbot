"use strict";
const $ = (id) => document.getElementById(id);
const all = (selector) => [...document.querySelectorAll(selector)];
const svgNS = "http://www.w3.org/2000/svg";
const paths = {
  lock: "M6 10h12v11H6zM8 10V7a4 4 0 0 1 8 0v3M12 14v3",
  settings: "M3 6h4m4 0h10M3 12h10m4 0h4M3 18h4m4 0h10M7 4h4v4H7zM13 10h4v4h-4zM7 16h4v4H7z",
  refresh: "M20 10a8 8 0 0 0-14-4L3 9m0-5v5h5m-4 5a8 8 0 0 0 14 4l3-3m0 5v-5h-5",
  search: "M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0M15 15l6 6",
  list: "M3 4h18v16H3zM3 9h18M9 9v11m6-11v11",
  box: "M3 8h18v4H3zM5 12v9h14v-9M12 8v13M12 8C3 8 5 0 9 4l3 4c9 0 7-8 3-4z",
  play: "M6 4l14 8-14 8z",
  close: "M5 5l14 14M19 5L5 19",
  info: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0M12 11v5M12 7.5v.5",
  download: "M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5",
  up: "M6 15l6-6 6 6",
  down: "M6 9l6 6 6-6",
  flag: "M5 21V4q4-3 8 0t7 0v10q-3 3-7 0t-8 0",
};
function icon(key, size = 15) {
  const s = document.createElementNS(svgNS, "svg"),
    p = document.createElementNS(svgNS, "path");
  for (const [k, v] of Object.entries({
    width: size,
    height: size,
    viewBox: "0 0 24 24",
    fill: key === "play" ? "currentColor" : "none",
    stroke: "currentColor",
    "stroke-width": 1.8,
    "stroke-linecap": "round",
    "stroke-linejoin": "round",
    "aria-hidden": true,
  }))
    s.setAttribute(k, v);
  p.setAttribute("d", paths[key]);
  s.append(p);
  return s;
}
all("[data-icon]").forEach((n) => n.prepend(icon(n.dataset.icon)));
function el(tag, text, cl) {
  const n = document.createElement(tag);
  if (text != null) n.textContent = text;
  if (cl) n.className = cl;
  return n;
}
function btn(text, fn, cl = "") {
  const n = el("button", text, cl);
  n.onclick = fn;
  return n;
}
function text(id, t) {
  $(id).textContent = t ?? "—";
}
function show(id, on) {
  $(id).hidden = !on;
}
const low = (s) => (s || "").toLowerCase();
const short = (s) => (s ? s.slice(0, 6) + "…" + s.slice(-4) : "—");
const numberFormats = new Map();
function fmt(v, d = 2) {
  if (v == null || v === "" || v === "—") return "—";
  if (!numberFormats.has(d)) numberFormats.set(d, new Intl.NumberFormat("en-US", { maximumFractionDigits: d }));
  return numberFormats.get(d).format(v);
}
const time = (epoch, full = true) =>
  epoch
    ? new Date((epoch + 8 * 3600) * 1000)
        .toISOString()
        .slice(full ? 0 : 5, 19)
        .replace("T", " ")
    : "—";
const sects = SectPlanner.names;
const sect = (row) => sects[row.sect] || "—";
const rewards = { rewards: "擂台", mining: "日赏", lineage: "师承", stipend: "封赏", sectPrize: "宗门" };
const hasReward = (r) => Object.keys(rewards).some((k) => Number(r[k]) > 0);
let v,
  active = "play",
  filter = "all",
  sort = "no",
  direction = 1,
  drag = null,
  selected = new Set(),
  accounts = [],
  visible = [],
  rowPage = 0,
  polling = false,
  snapshotTag = "",
  historyData = [],
  historyPage = 0,
  historyLoaded = "",
  rowKey = "",
  lastFetch = 0,
  working = false;
async function login() {
  const params = new URLSearchParams(location.hash.slice(1));
  const ticket = params.get("launch");
  let token = params.get("t");
  if (!ticket && !token) return sessionStorage.getItem("tangbot") || "";
  history.replaceState(null, "", location.pathname);
  sessionStorage.removeItem("tangbot");
  if (ticket) {
    const res = await fetch("/api/launch", {
      method: "POST",
      headers: { "X-Launch": ticket },
      cache: "no-store",
      redirect: "error",
    });
    if (!res.ok) throw Error("登录链接无效或已过期，请重新启动程序。");
    token = (await res.json()).token;
    if (!token) throw Error("未能登录，请重新启动程序。");
  }
  sessionStorage.setItem("tangbot", token);
  return token;
}
let token = "";
let timer;
function notify(message) {
  const n = $("toast");
  (document.querySelector("dialog[open]") || document.body).append(n);
  n.textContent = message;
  n.hidden = false;
  clearTimeout(timer);
  timer = setTimeout(() => (n.hidden = true), 4800);
}
async function copy(value) {
  try {
    await navigator.clipboard.writeText(value);
    notify("已复制");
  } catch {
    window.prompt("请手动复制", value);
  }
}
function copyButton(value, compact = false) {
  const n = btn(compact ? short(value) : value, () => copy(value), compact ? "link addr" : "cmd");
  n.title = "复制 " + value;
  return n;
}
async function api(route, payload) {
  const options = { headers: { "X-Token": token }, cache: "no-store" };
  if (payload !== undefined) {
    options.method = "POST";
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(payload);
  }
  if (route === "state" && snapshotTag) options.headers["If-None-Match"] = snapshotTag;
  if (route === "state" && v?.batch?.running && v.baseVersion) {
    options.headers["X-Progress-Base"] = [v.batch.runID, v.baseVersion, v.claimVersion].join("/");
    options.headers["X-Progress-Seq"] = String(v.progressSeq);
  }
  const res = await fetch("/api/" + route, options);
  if (res.status === 304) return null;
  const data = await res.json();
  if (!res.ok) throw Error(data.error || "请求失败");
  if (route === "state") snapshotTag = res.headers.get("ETag") || "";
  return data;
}
async function poll() {
  if (working || polling || drag) return;
  polling = true;
  const seq = ++lastFetch;
  try {
    const data = await api("state");
    if (seq !== lastFetch || drag) { snapshotTag = ""; return; }
    if (data === null) return;
    if (data.changes) {
      const { changes, ...progress } = data;
      const patch = new Map(changes.map((r) => [low(r.who), r]));
      const rows = changes.length ? v.rows.map((r) => patch.get(low(r.who)) || r) : v.rows;
      update({ ...v, ...progress, rows }, patch);
    } else update(data);
  } catch (e) {
    text("warning", e.message + "。请检查本机程序和启动链接。");
    show("warning", true);
  } finally {
    polling = false;
  }
}
async function post(route, data = {}, message = "") {
  if (working) return false;
  working = true;
  lastFetch++;
  snapshotTag = "";
  try {
    update(await api(route, data));
    if (message) notify(message);
    return true;
  } catch (e) {
    notify(e.message);
    return false;
  } finally {
    working = false;
  }
}
function confirmContent(body) {
  const parts = body.split(/(0x(?:[\da-f]{64}|[\da-f]{40})\b|绑定后无法更改。)/gi);
  return parts.map((part, i) => {
    if (i % 2 === 0) return part;
    if (part.startsWith("绑定")) return el("strong", part);
    const code = el("code");
    const mid = 2 + (part.length - 2) / 2;
    code.append(part.slice(0, mid), el("wbr"), part.slice(mid));
    return code;
  });
}
function ask(title, body, action = "确认", preview = null) {
  const detail = $("confirmSects");
  detail.replaceChildren();
  detail.hidden = !preview;
  if (preview) detail.append(preview);
  text("confirmTitle", title);
  $("confirmText").replaceChildren(...confirmContent(body));
  text("accept", action);
  const dialog = $("confirm");
  dialog.scrollTop = 0;
  return new Promise((resolve) => {
    dialog.onclose = () => resolve(dialog.returnValue === "yes");
    $("accept").onclick = () => dialog.close("yes");
    $("cancel").onclick = () => dialog.close("no");
    dialog.returnValue = "";
    dialog.showModal();
    $("confirmBody").scrollTop = 0;
    $("cancel").focus();
  });
}
const settingsOpen = () => $("drawer").open && $("drawer").classList.contains("settingsPanel");
let refreshSettings;
function drawer(title, view = "") {
  refreshSettings = null;
  const d = $("drawer");
  d.className = view;
  text("title", title);
  $("contents").replaceChildren();
  if (!d.open) d.showModal();
  d.scrollTop = 0;
  return $("contents");
}
$("close").onclick = () => $("drawer").close();
$("drawer").onclick = (e) => {
  if (settingsOpen()) return;
  if (e.target === $("drawer") && e.clientX < $("drawer").getBoundingClientRect().left) $("drawer").close();
};
function line(k, value) {
  const row = el("div", null, "line");
  row.append(el("span", k), value instanceof Node ? value : el("b", value ?? "—"));
  return row;
}
function actions(...buttons) {
  const n = el("div", null, "actions");
  n.append(...buttons);
  return n;
}
function field(label, input) {
  const n = el("label", label);
  n.append(input);
  return n;
}
function input(val = "", type = "text") {
  const n = el("input");
  n.type = type;
  n.value = val;
  n.autocomplete = "off";
  n.spellcheck = false;
  return n;
}
function select(opts, value) {
  const n = el("select");
  for (const [label, id] of opts) n.add(new Option(label, id));
  n.value = value;
  return n;
}
function pair(id, a, b) {
  const n = $(id);
  n.replaceChildren(fmt(a), el("small", "/ " + fmt(b)));
  n.classList.toggle("compact", n.textContent.length > 11);
  n.title = n.textContent;
}
function prepare(data) {
  const settings = data.settings;
  for (let i = 1; i <= 60; i++) $("rounds").add(new Option("打到 " + i + " 局", i));
  $("rounds").value = settings.rounds;
  $("wave").value = settings.wave;
  if (!$("wave").value) {
    $("wave").value = -1;
    $("custom").value = settings.wave;
    show("custom", true);
  }
  for (const k of ["keepDaily", "autoClaim"]) $(k).checked = settings[k];
  $("claimTo").value = settings.keepInSubs ? "rewards" : "all";
  selected = new Set((settings.all ? data.seats?.map((x) => x.address) : settings.selected) || []);
}
function update(data, patch) {
  const previous = v;
  if (!v) prepare(data);
  else if (!accounts.length && data.seats?.length && data.settings.all)
    selected = new Set(data.seats.map((r) => r.address));
  v = data;
  const t = v.totals || {},
    o = v.overview || {},
    p = v.batch || {};
  if (patch) {
    if (patch.size) accounts = accounts.map((r) => {
      const change = patch.get(low(r.who));
      return change ? { ...r, ...change, who: r.who } : r;
    });
  } else {
    const details = new Map((v.rows || []).map((r) => [low(r.who), r]));
    const seats = new Map((v.seatInfo || []).map((s) => [low(s.address), s]));
    accounts = (v.seats || []).map((a, i) => {
      const info = seats.get(low(a.address)) || {},
        r = details.get(low(a.address));
      return {
        ...a,
        ...info,
        ...r,
        no: i + 1,
        who: a.address,
        known: !!r,
        latest: v.latest?.[low(a.address)],
      };
    });
  }
  const remaining = new Set(accounts.map((r) => r.who));
  selected.forEach((a) => {
    if (!remaining.has(a)) selected.delete(a);
  });
  text("mode", "Anubis 主网");
  $("mode").classList.add("live");
  text("block", v.block ? "#" + fmt(v.block) : "");
  $("lock").replaceChildren(
    icon("lock"),
    v.locked
      ? (v.seats?.length ? "解锁" : "导入账号")
      : "上锁" + (v.lockIn ? " · " + Math.ceil(v.lockIn / 60) + " 分" : ""),
  );
  $("lock").disabled = !!v.busy;
  $("lock").title = !v.seats?.length ? "打开账号导入说明"
    : v.locked ? "在启动终端输入密码解锁"
    : v.busy ? "任务结束后开始计算空闲时间"
    : v.lockIn ? "点击立即上锁，查看数据不会延长解锁时间" : "点击立即上锁";
  pair("played", t.gamesToday, t.dayTotal);
  $("progress").max = t.dayTotal || 1;
  $("progress").value = t.gamesToday || 0;
  pair("waiting", o.waiting, 24);
  text("game", o.gameId != null ? "第 " + fmt(o.gameId + 1) + " 桌" : "");
  $("seats").replaceChildren(
    ...Array.from({ length: 24 }, (_, i) => el("i", null, i < o.waiting ? "full" : "")),
  );
  text("balance", fmt(t.totalFT));
  text("balanceSub", "主号 " + fmt(t.masterFT) + " FT");
  text(
    "collect",
    fmt(t.recoverable) + (v.rows?.some((r) => r.mining === "—" || r.stipend === "—") ? " *" : ""),
  );
  text("collectSub", t.flagsPending ? "未释放待补 · " + t.flagsPending + " 号" : "未释放 " + fmt(t.unreleased) + " FT");
  text("sectTotal", fmt(t.sectPrize));
  text("sectCount", t.sectPrize == null ? "等待快照" : fmt(t.sectWinners) + " 号待领");
  $("sectTotal").title = "全队待领宗门奖 · " + fmt(t.sectPrize) + " FT · " + (v.balancesUpdated || "等待快照");
  pair("flags", t.win, t.lose);
  text("flagSub", t.flagsPending ? "已统计 " + (t.accounts-t.flagsPending) + " / " + t.accounts + " 号" : "发放中 " + fmt(t.winLive) + " / " + fmt(t.loseLive));
  text("gas", fmt(v.masterGas, 4));
  $("gas").classList.toggle("bad", !!v.masterGas && Number(v.masterGas) === 0);
  text("gasSub", v.gasPrice ? fmt(Number(v.gasPrice) / 1e9, 4) + " Gwei · " + (p.gasLimit ? "限 " + fmt(p.gasLimit) : "按笔预演") : "等待节点");
  $("gasSub").setAttribute("aria-label", "Gas 单价与入场 Gas Limit");
  for (const id of ["balance", "collect", "gas", "balanceSub", "collectSub", "gasSub"])
    $(id).title = $(id).textContent;
  const warning = [
    v.historyError,
    v.pendingError,
    v.balanceError,
    accounts.length && !v.contract ? "尚未载入配套合约。可在设置中核验已有地址或部署新合约。" : "",
  ]
    .filter(Boolean)
    .join("  ");
  text("warning", warning);
  show("warning", !!warning);
  const busy = !!v.busy;
  const running = busy || !!p.running;
  $("logTab").classList.toggle("running", running);
  $("logTab").title = running ? "运行中 · " + (v.busy || "一键轮回") : "运行日志";
  show("logState", running);
  show("stop", busy);
  show("start", !busy);
  const status = [
    v.busy,
    p.running && v.progressBlock ? (v.progressSource || "进度") + " #" + fmt(v.progressBlock) + " · " + v.progressAt + " · FT 为上次快照" : "",
    p.running && p.gamesGoal
      ? "本轮目标 " +
        fmt(p.gamesDone) +
        " / " +
        fmt(p.gamesGoal) +
        " 局 · " +
        p.finished +
        " / " +
        p.accounts +
        " 号达标"
      : "",
    p.running ? p.step : p.reason,
    p.txs
      ? "入场 " +
        p.entered +
        " 号次 · " +
        p.txs +
        " 笔 · 均摊 " +
        fmt(p.gasPerEntry) +
        " Gas · 末笔 " +
        fmt(p.lastMs) +
        " ms · 主号转给子号 " +
        fmt(p.funded) +
        " FT"
      : "",
  ].filter(Boolean);
  show("task", status.length);
  text("task", status.join("　"));
  $("roster").title = v.masterReady ? "本地账号已入册 " + fmt(t.members || 0) + " / " + fmt(accounts.length) : "先委托主号，再读取链上名册";
  for (const id of ["roster", "scan", "claim", "rounds", "wave", "custom", "autoClaim", "keepDaily", "claimTo"])
    $(id).disabled = busy;
  text(
    "sync",
    "快照 " +
      (v.balancesUpdated || v.seatsUpdated || "—") +
      "  ·  " +
      (v.refreshMs ?? "—") +
      " ms  ·  帅旗 " +
      (v.flagsUpdated || "—"),
  );
  const reset = o.chainTime
    ? time((Math.floor(o.chainTime / 86400) + 1) * 86400, false).slice(0, 11)
    : "08:00";
  text("reset", "师承、封赏本期截止 " + reset + " · UTC（+8）");
  text("scanAt", v.claimScan || "日赏与封赏尚未扫描");
  text(
    "hint",
    "剩余体力 " +
      fmt(t.staminaLeft) +
      "  ·  排队押金 " +
      fmt(t.lockedInGame) +
      " FT  ·  擂台 " +
      fmt(t.rewards) +
      " FT",
  );
  if (!patch || patch.size) render();
  if (active === "claims") loadHistory();
  if (active === "logs") renderLog();
  if (settingsOpen() && !v.busy && (working || previous?.busy || previous?.locked !== v.locked))
    refreshSettings?.();
}
const playable = (r) => r.known && r.member && r.delegated && r.bound;
const rosterKnown = (r) => v.masterReady && r.known;
const rosterLabel = (r) => !rosterKnown(r) ? "未核对" : r.member ? "已入册" : "未入册";
function status(r) {
  if (!r.delegated || r.read === false) return ["setup", r.read === false ? "读取异常" : "未委托"];
  if (!rosterKnown(r)) return ["setup", "待核对"];
  if (!r.member || !r.bound) return ["setup", !r.member ? "未入册" : "未拜师"];
  if (r.inQueue) return ["queue", "排队中"];
  if (!r.stamina) return ["done", "已打满"];
  return ["ready", "可入场"];
}
function matches(r) {
  const q = low($("query").value.trim());
  if (q && !low([r.label, r.who, sect(r), r.master, r.source, r.no].join(" ")).includes(q)) return false;
  if (filter === "ready") return r.stamina > 0 && playable(r);
  if (filter === "claim") return hasReward(r);
  return filter === "all" || status(r)[0] === filter;
}
const columns = [
  ["no", "账号"],
  ["who", "钱包地址"],
  ["state", "状态"],
  ["sect", "宗门"],
  ["master", "师傅地址"],
  ["gamesToday", "今日 / 体力"],
  ["stamina", "剩余"],
  ["wallet", "钱包 FT"],
  ["rewards", "擂台"],
  ["win", "胜 / 败旗"],
  ["mining", "日赏"],
  ["lineage", "师承"],
  ["stipend", "封赏"],
  ["sectPrize", "宗门奖"],
  ["recoverable", "可归集"],
  ["latest", "最近领取"],
  ["unreleased", "未释放"],
  ["lineagePending", "待解锁师承"],
  ["live", "发放中旗"],
  ["gas", "Gas 余额"],
  ["source", "来源"],
  ["member", "链上名册"],
];
let shown = new Set(columns.slice(0, 16).map((c) => c[0]));
function value(r, k) {
  if (k === "state") return status(r)[1];
  if (k === "latest") return r.latest?.at || 0;
  if (k === "live") return r.winLive + r.loseLive;
  if (["who", "source", "master"].includes(k)) return r[k] || "";
  return Number(r[k]) || 0;
}
const accountsPerPage = 120;
function currentPageRows() {
  const start = rowPage * accountsPerPage;
  return visible.slice(start, start + accountsPerPage);
}
function render(force = false) {
  if (!v) return;
  visible = accounts.filter(matches).sort((a, b) => {
    const x = value(a, sort),
      y = value(b, sort);
    return direction * (typeof x === "string" ? x.localeCompare(y) : x - y);
  });
  text("selected", "已选 " + selected.size + " 号");
  text("count", visible.length + " / " + accounts.length);
  const pages = Math.max(1, Math.ceil(visible.length / accountsPerPage));
  rowPage = Math.min(rowPage, pages - 1);
  show("rowPager", pages > 1);
  text("rowPage", (rowPage + 1) + " / " + pages);
  $("rowPrev").disabled = rowPage === 0;
  $("rowNext").disabled = rowPage === pages - 1;
  const pageRows = currentPageRows();
  const key = JSON.stringify([pageRows, sort, direction, [...shown]]);
  if (!force && key === rowKey) return updateSelection();
  rowKey = key;
  const cols = columns.filter(([k]) => shown.has(k));
  const check = input("", "checkbox");
  check.setAttribute("aria-label", "全选筛选结果");
  check.title = "选择或取消全部筛选结果（含其他页）";
  check.disabled = !visible.length;
  check.onchange = () => toggleGroup(visible, check.checked);
  const head = el("tr"),
    first = el("th");
  first.append(check);
  head.append(first);
  const numeric = (k) => !["no", "who", "state", "sect", "source", "master", "latest"].includes(k);
  for (const [k, label] of cols) {
    const th = el("th", null, numeric(k) ? "num" : ""),
      b = btn(label, () => {
        direction = sort === k ? -direction : k === "no" ? 1 : -1;
        rowPage = 0;
        sort = k;
        render(true);
      });
    if (sort === k) {
      b.append(icon(direction === 1 ? "up" : "down", 12));
      th.setAttribute("aria-sort", direction === 1 ? "ascending" : "descending");
    }
    th.append(b);
    head.append(th);
  }
  $("heads").replaceChildren(head);
  const body = $("rows");
  const existing = new Map(Array.from(body.rows, (tr) => [tr.dataset.who, tr]));
  const nextRows = [];
  for (const r of pageRows) {
    const old = existing.get(r.who);
    const signature = JSON.stringify([r, [...shown]]);
    if (old && old.snapshot === signature) {
      nextRows.push(old);
      continue;
    }
    const tr = el("tr"),
      box = input("", "checkbox"),
      a = r.who;
    tr.dataset.who = a;
    tr.snapshot = signature;
    box.checked = selected.has(a);
    box.title = "按住鼠标上下拖选，从已选行开始可取消";
    box.setAttribute("aria-label", "选择 " + r.label);
    tr.classList.toggle("on", box.checked);
    box.onchange = () => {
      if (box.checked) selected.add(a);
      else selected.delete(a);
      tr.classList.toggle("on", box.checked);
      updateSelection();
    };
    const td = el("td");
    td.append(box);
    tr.append(td);
    for (const [k] of cols) {
      const cell = el("td", null, numeric(k) ? "num" : "");
      if (k === "no") {
        const name = btn(
          r.kind === "master" ? "主号" : r.label || "账号 " + r.no,
          () => detail(r),
          "link name",
        );
        name.title = r.label + " · " + a;
        cell.append(name);
      } else if (k === "who" || k === "master") cell.append(r[k] ? copyButton(r[k], true) : "—");
      else if (k === "member") cell.textContent = rosterLabel(r);
      else if (k === "source") cell.textContent = r.source || "—";
      else if (k === "state") {
        const [cl, s] = status(r);
        cell.append(el("span", s, "state " + cl));
      } else if (k === "sect") cell.textContent = sect(r);
      else if (k === "latest") {
        const e = r.latest;
        if (e) {
          const b = btn(
            time(e.at, false).slice(0, 11) + (e.observed ? " *" : ""),
            () => openHistory(a),
            "link last",
          );
          b.title = e.kind + " " + fmt(e.amount) + " FT · " + time(e.at) + (e.observed ? " 本机" : " 区块时间");
          cell.append(b);
        } else cell.textContent = "—";
      } else if (k === "gamesToday" && r.known)
        cell.append(String(r.gamesToday), el("span", "/", "divider"), String(r.dayTotal));
      else if (r.flagsPending && ["win","live","unreleased"].includes(k)) cell.textContent = "待补";
      else if (k === "win" && r.known) {
        const flag = el("span", null, "flag win");
        flag.append(icon("flag", 12), String(r.win));
        cell.append(flag, el("span", "/", "divider"), String(r.lose));
      } else {
        const n = k === "live" ? r.winLive + r.loseLive : r[k];
        cell.textContent = Number.isNaN(n) ? "—" : fmt(n, k === "gas" ? 4 : 2);
        if (n === "0" || n === 0 || n === "—") cell.classList.add("dim");
        if (k === "recoverable" && Number(n) > 0) cell.classList.add("jade");
        if (k === "mining" && [2, 3, 4].includes(r.miningStatus))
          cell.textContent = { 2: "需翻页", 3: "预算空", 4: fmt(n) + "*" }[r.miningStatus];
      }
      tr.append(cell);
    }
    nextRows.push(tr);
  }
  const keep = new Set(nextRows);
  for (const tr of existing.values()) if (!keep.has(tr)) tr.remove();
  nextRows.forEach((tr, i) => {
    if (body.rows[i] !== tr) body.insertBefore(tr, body.rows[i] || null);
  });
  updateSelection();
  show("empty", !visible.length);
  if (!visible.length) {
    const empty = $("empty");
    empty.replaceChildren();
    if (!accounts.length)
      empty.append(
        el("h2", "先导入一个主号"),
        el("p", "助记词、私钥和解锁密码只在本机终端输入。导入后重新读取账号，即可核对地址、委托、名册和拜师状态。"),
        btn("查看导入命令", setup, "primary"),
      );
    else
      empty.append(
        el("p", "没有符合当前条件的账号"),
        btn("清除筛选", () => {
          $("query").value = "";
          setFilter("all");
        }),
      );
  }
}
function updateSelection() {
  for (const tr of $("rows").rows) {
    const on = selected.has(tr.dataset.who);
    const box = tr.cells[0].firstChild;
    if (box.checked !== on) box.checked = on;
    tr.classList.toggle("on", on);
  }
  $("clear").disabled = !selected.size;
  const n = visible.filter((r) => selected.has(r.who)).length;
  const inPage = currentPageRows().filter((r) => selected.has(r.who)).length;
  const box = $("heads").querySelector("input");
  if (box) {
    box.checked = !!n && n === visible.length;
    box.indeterminate = n > 0 && n < visible.length;
  }
  text(
    "selected",
    "已选 " + selected.size + " 号" + (selected.size > inPage ? "（含隐藏 " + (selected.size - inPage) + "）" : ""),
  );
}
function idleAccount(r) {
  const target = Number($("rounds").value);
  return playable(r) && !r.inQueue && r.stamina > 0 &&
    (!target || r.gamesToday < target);
}
const payableAccount = (r) => r.known && r.delegated && hasReward(r);
function pick(predicate, label) {
  selected = new Set(visible.filter(predicate).map((r) => r.who));
  updateSelection();
  const unknown = label === "可领" && visible.some((r) => r.mining === "—" || r.stipend === "—");
  if (label) notify("当前筛选内已选" + label + " " + selected.size + " 号" +
    (unknown ? "，部分金额未知，可先刷新可领" : ""));
}
$("idle").onclick = () => pick(idleAccount, "空闲");
$("payable").onclick = () => pick(payableAccount, "可领");
$("clear").onclick = () => pick(() => false);

// Restore the initial selection when dragging back over rows.
const grid = $("accounts"), bodyRows = $("rows");
function dragTo(y) {
  const bounds = grid.getBoundingClientRect();
  const top = $("heads").getBoundingClientRect().bottom + 2;
  const node = document.elementFromPoint(bounds.left + 16, Math.max(top, Math.min(bounds.bottom - 8, y)));
  const tr = node?.closest("#rows tr");
  if (!tr || tr.sectionRowIndex === drag.end) return;
  drag.moved = true;
  drag.end = tr.sectionRowIndex;
  selected = new Set(drag.before);
  for (let i = Math.min(drag.start, drag.end); i <= Math.max(drag.start, drag.end); i++) {
    const address = bodyRows.rows[i].dataset.who;
    if (drag.add) selected.add(address);
    else selected.delete(address);
  }
  updateSelection();
}
function dragScroll() {
  if (!drag) return;
  const y = drag.y, edge = grid.getBoundingClientRect();
  const step = y < $("heads").getBoundingClientRect().bottom + 5 ? -12 : y > edge.bottom - 16 ? 12 : 0;
  if (step) {
    grid.scrollTop += step;
    dragTo(y);
  }
  drag.frame = requestAnimationFrame(dragScroll);
}
bodyRows.addEventListener("pointerdown", (e) => {
  blockClick = false;
  const tr = e.target.closest("tr");
  if (!tr || drag || e.button || e.pointerType !== "mouse" || !e.isPrimary) return;
  drag = { id: e.pointerId, start: tr.sectionRowIndex, end: tr.sectionRowIndex, y: e.clientY,
    before: selected, moved: false, add: !selected.has(tr.dataset.who) };
  grid.classList.add("dragging");
  drag.frame = requestAnimationFrame(dragScroll);
});
window.addEventListener("pointermove", (e) => {
  if (!drag || e.pointerId !== drag.id) return;
  if (!(e.buttons & 1)) return endDrag(true);
  drag.y = e.clientY;
  dragTo(e.clientY);
});
let blockClick = false;
function endDrag(cancel) {
  if (!drag) return;
  cancelAnimationFrame(drag.frame);
  grid.classList.remove("dragging");
  if (cancel) selected = drag.before;
  if (drag.moved) {
    blockClick = true;
    setTimeout(() => { blockClick = false; updateSelection(); }, 0);
  }
  drag = null;
  updateSelection();
}
window.addEventListener("pointerup", (e) => {
  if (drag?.id === e.pointerId) endDrag(false);
});
window.addEventListener("pointercancel", () => endDrag(true));
window.addEventListener("blur", () => endDrag(true));
grid.addEventListener("click", (e) => {
  if (blockClick) {
    e.preventDefault();
    e.stopImmediatePropagation();
    return;
  }
  const tr = e.target.closest("#rows tr");
  if (tr && !e.target.closest("button,input,a")) tr.cells[0].firstChild.click();
}, true);
function toggleGroup(group, add) {
  group.forEach((r) => {
    if (add) selected.add(r.who);
    else selected.delete(r.who);
  });
  render(true);
}
function setFilter(name) {
  rowPage = 0;
  filter = name;
  all("[data-filter]").forEach((n) => n.classList.toggle("chosen", n.dataset.filter === name));
  render(true);
}
all("[data-filter]").forEach((n) => (n.onclick = () => setFilter(n.dataset.filter)));
function movePage(n) {
  rowPage = Math.max(0, n);
  $("accounts").scrollTop = 0;
  render(true);
}
$("rowPrev").onclick = () => movePage(rowPage - 1);
$("rowNext").onclick = () => movePage(rowPage + 1);
$("query").oninput = () => movePage(0);
$("columns").onclick = () => {
  const d = drawer("显示列");
  d.append(el("p", "账号固定在左侧，按需调整同屏数据。"));
  for (const [k, title] of columns.slice(1)) {
    const check = input("", "checkbox");
    check.checked = shown.has(k);
    check.onchange = () => {
      if (check.checked) shown.add(k);
      else shown.delete(k);
      render(true);
    };
    d.append(field(title, check));
  }
};
$("choose").onclick = () => {
  const d = drawer("批量选择");
  const start = input(1, "number"),
    end = input(Math.min(24, accounts.length), "number");
  function choose(rows) {
    selected = new Set(rows.map((r) => r.who));
    render(true);
    $("drawer").close();
  }
  d.append(
    el("p", "按住鼠标上下拖动选中连续账号，从已选行开始拖动即可取消。快捷选择会替换已有选择，覆盖当前筛选的所有页。序号 1 为主号。"),
    actions(
      btn("全部账号", () => choose(accounts)),
      btn("当前筛选", () => choose(visible)),
      btn("仅本页", () => choose(currentPageRows())),
      btn("反选筛选结果", () => choose(visible.filter((r) => !selected.has(r.who)))),
      btn("已委托未入册", () => choose(visible.filter((r) => rosterKnown(r) && r.delegated && !r.member))),
      btn("已入册", () => choose(visible.filter((r) => rosterKnown(r) && r.member))),
      btn("可归集子号", () => choose(visible.filter((r) => r.kind !== "master" && r.delegated && Number(r.recoverable) > 0))),
      btn("仅子号", () => choose(accounts.filter((r) => r.kind !== "master"))),
      btn("清空", () => choose([])),
    ),
    el("h3", "按序号范围"),
    field("起始序号", start),
    field("结束序号", end),
    actions(
      btn("选择范围", () => {
        const a = Number(start.value),
          b = Number(end.value);
        if (!Number.isInteger(a) || !Number.isInteger(b) || a < 1 || b < a || b > accounts.length)
          return notify("请输入有效的范围");
        choose(accounts.slice(a - 1, b));
      }),
    ),
  );
  const groups = new Map();
  for (const r of accounts) {
    const k = (r.source || "未知").split(" · ")[0];
    if (!groups.has(k)) groups.set(k, []);
    groups.get(k).push(r);
  }
  d.append(el("h3", "按来源"));
  for (const [k, g] of groups)
    d.append(
      line(
        k,
        btn("选择 " + g.length + " 个号", () => choose(g)),
      ),
    );
};

function detail(r) {
  const d = drawer((r.kind === "master" ? "主号 · " : "") + r.label);
  d.append(
    copyButton(r.who),
    line("来源", r.source),
    line("状态", status(r)[1]),
    line("链上名册", rosterLabel(r)),
    line("宗门", sect(r)),
    line("师傅", r.master ? copyButton(r.master, true) : "未拜师"),
    line(
      "委托地址",
      r.delegated && v.contract
        ? copyButton(v.contract, true)
        : r.delegated
          ? "本组合约"
          : r.delegatedTo
            ? copyButton(r.delegatedTo, true)
            : "—",
    ),
    line("今日对局 / 总体力", fmt(r.gamesToday) + " / " + fmt(r.dayTotal)),
    line("钱包 FT", fmt(r.wallet)),
    line("Gas 余额", fmt(r.gas, 4)),
    line("帅旗总数", fmt(r.banners)),
    line("胜旗 / 败旗", r.flagsPending ? "待补" : fmt(r.win) + " / " + fmt(r.lose)),
    line("发放中胜旗 / 败旗", r.flagsPending ? "待补" : fmt(r.winLive) + " / " + fmt(r.loseLive)),
    btn("按此号帅旗测算 FT", () => openForecast(r)),
    el("h3", "领取明细"),
    el("p", "师承和封赏每日 08:00 UTC（+8）换日。下表显示可领金额，最近领取来自本地回执。"),
  );
  const notes = {};
  for (const [k, name] of Object.entries(rewards)) {
    const note = el("small", "");
    notes[name] = note;
    const val = el("b");
    val.append(note, fmt(r[k]) + " FT");
    d.append(line(name, val));
  }
  if (v.claimCount)
    api("claims")
      .then((entries) => {
        for (const e of entries || []) {
          if (low(e.account) !== low(r.who) || !Object.hasOwn(notes, e.kind) || notes[e.kind].textContent)
            continue;
          notes[e.kind].textContent = "上次 " + time(e.at, false) + (e.observed ? " 本机" : "") + "　";
        }
      })
      .catch((e) => notify(e.message));
  d.append(
    line("未释放（含待解锁师承）", fmt(r.unreleased) + " FT"),
    line("待解锁师承", fmt(r.lineagePending) + " FT"),
  );
  const e = r.latest;
  if (e)
    d.append(
      line("上次领取", e.kind + " · " + fmt(e.amount) + " FT"),
      line(e.observed ? "本机回执时间" : "区块时间", time(e.at)),
    );
  d.append(
    actions(
      btn("全部领取记录", () => openHistory(r.who), "primary"),
      btn("仅选择该账号", () => {
        selected = new Set([r.who]);
        render(true);
        $("drawer").close();
      }),
    ),
  );
}
function changeTab(tab) {
  if (!v) return;
  active = tab;
  all("[data-tab]").forEach((n) => {
    show(n.dataset.tab, n.dataset.tab === tab);
    n.classList.toggle("active", n.dataset.tab === tab);
  });
  if (tab === "claims") loadHistory(true);
  if (tab === "logs") renderLog();
}
all("[data-tab]").forEach((n) => (n.onclick = () => changeTab(n.dataset.tab)));
async function postWithLogs(route, data, message) {
  const fromSettings = settingsOpen();
  const ok = await post(route, data, message);
  if (ok && fromSettings && settingsOpen()) {
    if (active !== "logs") changeTab("logs");
    $("logRows").scrollTop = 0;
  }
}
function openHistory(address, kind = "") {
  $("drawer").close();
  $("historyQuery").value = address;
  $("rewardKind").value = kind;
  historyPage = 0;
  changeTab("claims");
}
function renderLog() {
  const rows = (v.log || []).map((l) => {
    const row = el("div", null, l.kind);
    row.append(el("small", l.at), el("span", l.text.replace(/\b\d+\.\d{3,}(?=\s*FT\b)/g, (n) => fmt(n))));
    return row;
  });
  $("logRows").replaceChildren(...(rows.length ? rows : [el("p", "暂无运行日志", "empty")]));
}
async function loadHistory(force = false) {
  const key = [v.claimCount, v.claimVersion, v.busy].join("|");
  if (!force && key === historyLoaded) return;
  try {
    historyData = (await api("claims")) || [];
    historyLoaded = key;
    renderHistory();
  } catch (e) {
    notify(e.message);
  }
}
function filteredHistory() {
  const q = low($("historyQuery").value.trim()),
    kind = $("rewardKind").value;
  const labels = new Map(accounts.map((r) => [low(r.who), r.label]));
  return historyData.filter(
    (e) =>
      (!kind || kind === e.kind) &&
      (!q || low(e.account + " " + e.hash + " " + labels.get(low(e.account))).includes(q)),
  );
}
function sourceDay(e) {
  if (e.observed || !["师承", "封赏"].includes(e.kind)) return "—";
  return new Date((e.at - 172800) * 1000).toISOString().slice(0, 10);
}
function renderHistory() {
  const list = filteredHistory(),
    max = Math.max(1, Math.ceil(list.length / 100));
  historyPage = Math.min(historyPage, max - 1);
  const labels = new Map(accounts.map((r) => [low(r.who), r.label]));
  const frag = document.createDocumentFragment();
  for (const e of list.slice(historyPage * 100, historyPage * 100 + 100)) {
    const tr = el("tr"),
      acct = el("td"),
      tx = el("td");
    acct.append((labels.get(low(e.account)) || "") + "  ", copyButton(e.account, true));
    tx.append(copyButton(e.hash, true));
    tr.append(
      el("td", time(e.at) + (e.observed ? " 本机" : "")),
      acct,
      el("td", e.kind),
      el("td", fmt(e.amount), "num jade"),
      el("td", sourceDay(e)),
      el("td", fmt(e.block)),
      tx,
    );
    frag.append(tr);
  }
  $("historyRows").replaceChildren(frag);
  text("historyCount", fmt(list.length) + " 条");
  text("historySize", "记录文件 " + fmt((v.claimBytes || 0) / 1e6, 3) + " MB");
  show("historyEmpty", !list.length);
  text("page", historyPage + 1 + " / " + max);
  $("prev").disabled = !historyPage;
  $("next").disabled = historyPage === max - 1;
  $("export").disabled = !list.length;
}
$("historyQuery").oninput = $("rewardKind").onchange = () => {
  historyPage = 0;
  renderHistory();
};
$("prev").onclick = () => {
  historyPage--;
  renderHistory();
};
$("next").onclick = () => {
  historyPage++;
  renderHistory();
};
$("export").onclick = () => {
  const safe = (x) => {
    let s = String(x);
    if (/^\s*[=+\-@]/.test(s)) s = "'" + s;
    return '"' + s.replaceAll('"', '""') + '"';
  };
  const rows = filteredHistory().map((e) =>
    [
      time(e.at),
      e.observed ? "本机" : "区块",
      e.account,
      e.kind,
      e.amount,
      sourceDay(e),
      e.block,
      e.hash,
      e.index,
    ]
      .map(safe)
      .join(","),
  );
  const href = URL.createObjectURL(
    new Blob(
      ["\ufeff时间 UTC（+8）,时间依据,地址,奖励,到账 FT,来源日,区块,交易,日志序号\r\n" + rows.join("\r\n")],
      { type: "text/csv;charset=utf-8" },
    ),
  );
  const a = el("a");
  a.href = href;
  a.download = "TangBot-领取记录.csv";
  a.click();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
};

function chosen() {
  return accounts.filter((r) => selected.has(r.who));
}
function checkLive() {
  if (!v) return false;
  if (v.busy) {
    notify("正在" + v.busy);
    return false;
  }
  if (v.locked) {
    notify(v.seats?.length ? "请先点解锁，再在终端输入密码" : "请先导入账号");
    return false;
  }
  if (v.pending || v.pendingError) {
    notify("请先到设置中核查在途交易");
    return false;
  }
  return true;
}
async function transaction(title, desc, route, data, rows = [], action = "确认发送", preview = null) {
  if (!checkLive()) return;
  if (data.addresses && !rows.length) return notify("请先选择操作账号");
  const scope = rows.length && !preview
    ? "\n\n所选 " + rows.length + " 个账号（含筛选后隐藏的账号）\n" + rows.map((r) => r.who).join("\n")
    : "";
  if (!(await ask(title, "Anubis 主网 · 主号\n" + v.master + "\n" + desc + scope, action, preview))) return;
  if (!settingsOpen()) $("drawer").close();
  await postWithLogs(route, data, "已提交本机任务，请查看运行日志");
}
const claimNote = (keep) => keep
  ? "子号奖励和原有 FT 留在各自钱包，不转给主号。"
  : "所选已委托子号的全部 FT（含原有余额和报名备用金）转入主号，即使没有奖励也会归集。Gas 币留在子号。";
async function chooseClaimTo(mode) {
  $("claimTo").value = mode;
  if (!(await post("settings", { keepInSubs: mode === "rewards" })))
    notify("领取去向未保存，当前页面仍按所选方式预览。请在确认前核对。");
}
$("claimTo").onchange = () => chooseClaimTo($("claimTo").value);
function playOptions() {
  const wave = Number($("wave").value) < 0 ? Number($("custom").value) : Number($("wave").value);
  return {
    wave,
    rounds: Number($("rounds").value),
    masterPlays: true,
    autoClaim: $("autoClaim").checked,
    keepInSubs: $("claimTo").value === "rewards",
    keepDaily: $("keepDaily").checked,
    all: false,
    selected: chosen().filter(playable).map((r) => r.who),
  };
}
function estimate(rows, p) {
  const ready = rows
    .filter(
      (r) => playable(r) && !r.inQueue && r.stamina && (!p.rounds || r.gamesToday < p.rounds),
    )
    .sort(
      (a, b) =>
        Math.min(p.rounds || Infinity, b.dayTotal) -
        b.gamesToday -
        (Math.min(p.rounds || Infinity, a.dayTotal) - a.gamesToday),
    );
  const fee = Number(v.overview?.fee || 90);
  const n = ready.length >= p.wave || ready.length < 24
    ? Math.min(p.wave, ready.length) : Math.floor(ready.length / 24) * 24;
  const sizes = [];
  for (let size = n; size > 0; size = Math.floor((size - 1) / 24) * 24) sizes.push(size);
  const gap = ready
    .slice(0, n)
    .reduce(
      (s, r) => s + Math.max(0, fee - Number(r.rewards) - (r.kind === "master" ? 0 : Number(r.wallet))),
      0,
    );
  return (
    (sizes.length > 1 ? "Gas 超限时依次预演 " + sizes.join(" → ") + " 号。\n" : "") +
    "首批按 " + n + " 号估算，报名费合计 " + fmt(n * fee) + " FT。\n" +
    (p.autoClaim && !p.keepInSubs
      ? "开局归集后，主号钱包最多支付 " + fmt(n * fee) + " FT。"
      : "抵扣擂台奖励和子号余额后，主号钱包预计支付 " + fmt(gap) + " FT。") +
    "主号 FT 不足时暂停本批，实际入场以回执为准。" +
    "\n今日剩余报名费上限 " + fmt(rows.reduce((sum, r) => {
      if (!playable(r)) return sum;
      return sum + fee * Math.max(0, Math.min(p.rounds || Infinity, r.dayTotal) - r.gamesToday);
    }, 0)) + " FT（已就绪账号，未扣钱包和擂台余额）。"
  );
}
$("wave").onchange = () => show("custom", $("wave").value === "-1");
$("start").onclick = async () => {
  const rows = chosen(),
    p = playOptions();
  if (!rows.length) return notify("请先勾选账号");
  const maxWave = Number($("custom").max);
  if (!(p.wave >= 1 && p.wave <= maxWave && Number.isInteger(p.wave)))
    return notify("每笔入场数量须为 1 至 " + maxWave + " 的整数");
  if (!p.selected.length) return notify("没有已委托、已入册并拜师的账号，请先核对名册");
  const body =
    (rows.length > p.selected.length ? "已跳过 " + (rows.length - p.selected.length) + " 个未就绪账号，" : "") +
    p.selected.length +
    " 个在册账号 · 每笔最多 " +
    p.wave +
    " 号 · " +
    (p.rounds ? "打到 " + p.rounds + " 局" : "打满体力") +
    "\n" +
    estimate(rows, p) +
    "\n\n每局 " +
    fmt(v.overview?.fee || 90) +
    " FT。子号先用自己的擂台奖励和余额，其余由主号支付。每笔先预演，含裁决预留超过 1,600 万 Gas 时按组缩批。可入场不足 24 号时按实际人数，仍超限则等待重试。确认回执后再发下一笔。" +
    (p.autoClaim ? "\n\n开局、换日和收尾时自动领取擂台、日赏、师承、封赏和宗门奖励。" + claimNote(p.keepInSubs) : "") +
    (p.keepDaily ? "\n已开启跨日，次日 08:00 UTC（+8）自动继续，期间持续解锁。" : "");
  if (!checkLive()) return;
  if (!v.masterReady) return notify("请先在设置中完成主号委托");
  if (
    !(await ask(
      "确认启动轮回",
      body +
        "\n\nAnubis 主网 · 主号 " +
        v.master +
        "\n所选账号（含筛选后隐藏的账号）\n" +
        p.selected.join("\n"),
      "启动轮回",
    ))
  )
    return;
  if (await post("settings", p))
    await post("play/start", { addresses: p.selected, claimMode: p.autoClaim ? (p.keepInSubs ? "rewards" : "all") : "" },
      "已启动，请在运行日志中核对进度");
};
$("stop").onclick = () => post("stop", {}, "已请求停止，若终端正在等待输入，请按回车取消");
$("scan").onclick = async () => {
  if (!v.seats?.length) return setup();
  await post("scan", {}, "已启动后台扫描，可查看进度或停止");
};
$("budget").onclick = () => openForecast();

async function openForecast(account = null) {
  const d = drawer("FT 测算");
  let profile = [], source = "从零旗开局。";
  if (account) {
    if (!account.known) return d.append(el("p", "还没有此号的链上快照。"));
    const loading = el("p", "正在读取该号帅旗剩余有效日…");
    d.append(loading);
    try {
      const info = await api("flag-ages?who=" + encodeURIComponent(account.who));
      profile = info.profile;
      source = "按区块 #" + fmt(info.block) + " 的剩余有效日作为开局存量。";
    } catch (e) {
      if (loading.isConnected) loading.textContent = e.message + "。未用零旗替代。";
      return;
    }
    if (!loading.isConnected || !$("drawer").open) return;
    loading.remove();
  }
  const role = select([
    ["普通账号", "member"], ["主号 · 23 个直属子号", "master"],
    ...(!account ? [["整队预算 · 24 号一组", "team"]] : []),
  ], !account ? "team" : account.kind === "master" ? "master" : "member");
  const strategy = select([["固定每天 12 局", "fixed"], ["每天打满体力", "full"]], "full");
  const total = input(100000, "number"), sizing = el("section", null, "ftPlan");
  total.min = 0;
  total.step = 1;
  total.id = "totalFT";
  const sizeField = field("主号总 FT", total);
  sizeField.hidden = !!account;
  const gap = input(0, "number"), other = input(0, "number"), family = input("", "checkbox");
  for (const n of [gap, other]) { n.min = 0; n.step = "any"; }
  family.checked = true;
  const report = el("section", null, "ftReport"), details = el("details");
  const win = profile.reduce((a, g) => a + g.win, 0), lose = profile.reduce((a, g) => a + g.lose, 0);
  d.append(
    el("h3", account ? (account.label || short(account.who)) + " · 存量胜旗 " + win + " / 败旗 " + lose : "新号测算 · 主号也参赛"),
    el("p", source + "只算 FT，默认不计宗门和封赏。"),
    field("计算对象", role), field("每日玩法", strategy),
  );
  if (account) {
    d.append(line("存量旗未释放", fmt(profile.reduce((s, g) => s + (3 * g.win + 1.5 * g.lose) * g.remaining, 0)) + " FT"),
      field("已亏待补 FT", gap), el("small", "历史损益需自行填写。填 0 只计算从本次开局起的净额。"));
  }
  details.append(el("summary", "奖励假设与调整"), field("师承按期领满", family),
    field("每日额外 FT", other),
    el("p", "额外收入默认 0，可填预估的每日人均宗门和封赏。主号模型假设 23 个子号均拜它为师，且每天局数相同。师承延后两日计入。"),
    el("p", "每桌胜帅和败帅各 1 人，即时返 13 和 3 FT。其余两阵各 11 人，分别返 91.4 和 90.4 FT。胜旗每天 3 FT，败旗每天 1.5 FT，各 60 个有效日。新旗次日开始累计，第三天首次可领。"),
    el("p", "模型按锁定参数、均匀席位和日赏预算充足估算。存量旗从首日计活跃，已解锁的金额不重复加入。满体力按预计在发旗数近似计算。实际结果受抽签、裁决延迟、漏领及同桌人数影响。"));
  d.append(sizeField, sizing, report, details);
  const signed = (n) => (n > 0.0001 ? "+" : "") + fmt(n, 2);
  const days = (n) => n === null ? "365 天内未转正" : "第 " + n + " 天";
  function repaint() {
    report.replaceChildren();
    sizing.replaceChildren();
    const teamMode = role.value === "team";
    sizeField.hidden = !teamMode;
    if ([gap, other].some((el) => !el.validity.valid || el.value === "" || !Number.isFinite(el.valueAsNumber))) {
      report.append(el("p", "请输入有效的非负 FT 数量。")); return;
    }
    const full = strategy.value === "full";
    const options = { full, lineage: family.checked, extra: other.valueAsNumber };
    let f, groups = 1;
    if (teamMode) {
      const cash = total.valueAsNumber;
      if (!total.validity.valid || !Number.isSafeInteger(cash) || cash < 0) {
        sizing.append(el("p", "请用非负整数填写主号总 FT。"));
        return;
      }
      const n = TangMath.capacity(cash, options);
      const plan = n.plan || n.next;
      f = plan.team;
      groups = n.groups || 1;
      const summary = el("div", null, "ftCapacity");
      summary.append(el("strong", fmt(n.groups) + " 组 · " + fmt(n.accounts) + " 号"),
        el("span", n.groups ? "1 主号 + " + fmt(n.subs) + " 直属子号" : "预算未满一组"));
      sizing.append(summary,
        line((n.groups ? "全队" : "单组") + "预计峰值 · 第 " + plan.day + " 天", fmt(plan.amount, 2) + " FT"),
        line("此前累计缺口 + 当天周转", fmt(plan.deficit, 2) + " + " + fmt(plan.working) + " FT"));
      if (n.groups) sizing.append(line("预算余量", fmt(n.left, 2) + " FT"));
      sizing.append(line("开 " + fmt(n.groups + 1) + " 组还差", fmt(n.next.amount - cash, 2) + " FT"),
        el("small", "按每笔 24 号、每号 90 FT、隔两桌裁决和每天领取并归集估算。未额外预留，裁决延迟或留在子号会增加占用。"));
      report.append(el("h3", n.groups ? "全队收支 · " + fmt(n.accounts) + " 号人均值" : "单组收支 · 24 号人均值"));
    } else {
      f = TangMath.forecast({ ...options, profile, role: role.value, gap: gap.valueAsNumber });
    }
    const hero = el("div", null, "ftHero");
    for (const [title, day] of [["单日净额首次为正", f.daily], ["累计净额首次为正", f.cumulative]]) {
      const cell = el("div");
      cell.append(el("small", title), el("strong", days(day)));
      hero.append(cell);
    }
    const row = f.result[(f.cumulative || 365) - 1];
    const table = el("table", null, "ftTable");
    const head = table.createTHead().insertRow(), body = table.createTBody();
    for (const name of ["天", "局", "在发旗", "日赏", "当日净额", "累计净额"]) head.append(el("th", name));
    const milestones = new Set([1, 3, 12, 30, f.daily, 60, f.cumulative && f.cumulative - 1, f.cumulative, 90]);
    for (const index of [...milestones].filter(Boolean).sort((a, b) => a - b)) {
      const x = f.result[index - 1], tr = body.insertRow();
      if (index === f.cumulative) tr.className = "on";
      for (const value of [x.day, x.games, fmt(x.win + x.lose, 1), fmt(x.mining, 2), signed(x.net), signed(x.total)])
        tr.insertCell().textContent = value;
    }
    report.append(hero, line(teamMode ? "人均累计缺口峰值" : "累计缺口峰值", fmt(-f.low, 2) + " FT · 第 " + f.lowDay + " 天"),
      line("第 " + row.day + " 天" + (teamMode ? "人均" : "") + "累计新旗", "胜 " + fmt(row.added / 2, 2) + " / 败 " + fmt(row.added / 2, 2)),
      table, el("small", "在发旗为当日开局数量。结果是均值推算，单号可能更早或更晚。"));
    if (!account && !full && family.checked && !other.valueAsNumber && role.value === "member") {
      report.append(el("p", "10 万次单号模拟中，第 64 天累计为正占 53.7%。中间 80% 的结果约为 −497 至 +574 FT。"));
    }
    const budget = TangMath.capital(f.result[0].games, groups);
    report.append(el("h3", "首日备款 · 每号 " + f.result[0].games + " 局"),
      line("每号报名费合计", fmt(budget.independent) + " FT"));
    if (teamMode) {
      report.append(line(fmt(groups * 24) + " 号报名费合计", fmt(groups * budget.table) + " FT"),
        line("主号首日周转", fmt(budget.pooled) + " FT"),
        el("p", "只需给主号备款。每号先抵扣可用擂台奖励，再用该号钱包余额，余款由主号支付。按空桌开始、逐笔入块和及时裁决估算。遇到延误或漏领，可能需要更多 FT。"));
    }
  }
  for (const item of [role, strategy, family, gap, other, total]) item.oninput = repaint;
  repaint();
}

$("sectClaim").onclick = () => {
  if (!v) return;
  const d = drawer("宗门奖");
  const panel = el("div", null, "sectReport");
  const winners = accounts.filter((r) => r.known && Number(r.sectPrize) > 0);
  const targets = winners.filter((r) => r.delegated && selected.has(r.who));
  const amount = targets.reduce((sum, r) => sum + Number(r.sectPrize), 0);
  const master = v.master, contract = v.contract;
  const t = v.totals || {};
  panel.append(line("全队待领", fmt(t.sectPrize) + " FT"),
    line("有奖账号", fmt(t.sectWinners) + " 号"),
    el("p", "已记入个人账本的宗门奖可累积，换日不清零。金额已计入可归集。快照 " + (v.balancesUpdated || "待读取") + "。"));
  const destination = $("claimTo").cloneNode(true);
  destination.id = "sectDestination";
  destination.value = $("claimTo").value;
  const note = el("p");
  const take = btn(null, () => {
    if (master !== v.master || contract !== v.contract) return notify("主号或合约已变，请重新核对宗门奖");
    const keep = destination.value === "rewards";
    const desc = "仅领取宗门奖，快照合计 " + fmt(amount) + " FT。领取前逐号核对，按 Gas 自动拆批。\n" + note.textContent;
    return transaction(take.textContent, desc, "harvest", {
      mode: keep ? "sect" : "sectSweep", addresses: targets.map((r) => r.who),
    }, targets);
  }, "primary");
  destination.onchange = () => {
    const keep = destination.value === "rewards";
    take.textContent = keep ? "只领宗门奖" : "领宗门奖并归集";
    note.textContent = keep ? "宗门奖留在各自账号，其他奖励和余额不动。" :
      "本次领奖子号的全部 FT（含原有余额）会转入主号。其他账号和其他奖励不动。";
  };
  destination.onchange();
  take.disabled = !targets.length || !!v.busy;
  panel.append(line("已选且可领", targets.length + " 号 · " + fmt(amount) + " FT"),
    field("本次领取后", destination), note, actions(take));
  if (v.busy) panel.append(el("p", "任务进行中，请在结束后重新打开核对最新金额。"));
  else if (!targets.length) panel.append(el("p", winners.length ? "请在总览勾选已委托的有奖账号。" : "当前快照没有待领宗门奖。"));
  if (winners.length) {
    const list = el("div", null, "sectPrizes");
    for (const r of winners) {
      const item = line((r.label || "账号 " + r.no) + " · " + sect(r), fmt(r.sectPrize) + " FT");
      item.firstChild.append(copyButton(r.who, true));
      item.append(el("small", !r.delegated ? "未委托" : selected.has(r.who) ? "已选" : "未选"));
      list.append(item);
    }
    panel.append(el("h3", "待领明细"), list);
  }
  const stats = el("div");
  panel.append(el("h3", "本机领取统计"), stats,
    btn("查看宗门领取记录", () => openHistory("", "宗门"), "link"));
  d.append(panel);
  if (v.historyError) return stats.append(el("p", v.historyError));
  if (!v.claimCount) return stats.append(el("p", "暂无本机领取记录"));
  stats.textContent = "读取本机记录…";
  api("claims").then((entries) => {
    const paid = (entries || []).filter((e) => e.kind === "宗门");
    const last = paid.reduce((a, e) => (!a || e.at > a.at ? e : a), null);
    stats.replaceChildren(line("已领合计", fmt(paid.reduce((sum, e) => sum + Number(e.amount), 0)) + " FT"),
      line("最近领取", last ? time(last.at) + (last.observed ? " 本机" : " 区块") : "—"),
      el("small", "按本机保留的 " + fmt(entries?.length || 0) + " 条记录统计，其中宗门奖 " + fmt(paid.length) + " 条。时间为 UTC（+8）。"));
  }).catch((e) => { stats.textContent = e.message; });
};
$("claim").onclick = () => {
  const rows = chosen(), valid = rows.filter((r) => r.delegated && r.known);
  const subs = valid.filter((r) => r.kind !== "master");
  const sum = (list, key) => list.reduce((s, r) => s + (Number(r[key]) || 0), 0);
  const keys = Object.keys(rewards);
  const wallet = sum(subs, "wallet");
  const total = wallet + keys.reduce((s, k) => s + sum(subs, k), 0);
  const scope = "所选已委托账号一起领取擂台、日赏、师承、封赏和宗门奖。";
  const d = drawer("领取奖励");
  const send = (mode, title, note) => {
    if (!rows.length) return notify("请先选择账号");
    return transaction(title, note, "harvest", { mode, addresses: rows.map((r) => r.who) }, rows);
  };
  const top = el("div", null, "sweepTop");
  const destination = $("claimTo").cloneNode(true);
  destination.id = "claimToDrawer";
  destination.value = $("claimTo").value;
  const preview = el("div");
  const action = btn("", () => {
    const keep = destination.value === "rewards";
    return send(destination.value, action.textContent, scope + claimNote(keep));
  }, "primary");
  const renderDestination = () => {
    const keep = destination.value === "rewards";
    action.textContent = keep ? "领取并留在子号" : "领取并归集";
    preview.replaceChildren(
      el("p", claimNote(keep)),
      line("主号", v.master ? copyButton(v.master, true) : "未导入"),
      line("子号原有钱包余额", fmt(wallet) + " FT"),
      line(keep ? "子号预计保留 · 含奖励" : "子号预计转入 · 含奖励", fmt(total) + " FT"),
    );
  };
  destination.onchange = async () => {
    renderDestination();
    destination.disabled = action.disabled = true;
    await chooseClaimTo(destination.value);
    destination.disabled = action.disabled = false;
  };
  renderDestination();
  top.append(field("领取后", destination), action, preview);
  d.append(top, el("p", "手动和自动领取共用此选项。自动领取需在总览中勾选。"),
    el("h3", "奖励明细 · 已选 " + rows.length + " 号"),
    el("p", "按快照统计 " + valid.length + " 个已委托账号，含 " + subs.length + " 个子号。领取前重新核对，按 Gas 自动拆批。"),
  );
  for (const [k, label] of Object.entries(rewards))
    d.append(line(label, fmt(sum(valid, k)) + " FT" + (valid.some((r) => !r[k] || r[k] === "—") ? "（部分未知）" : "")));
  d.append(
    el("h3", "其他操作"),
    btn("推进日赏空页", () => send("next", "推进日赏空页", "仅处理需翻页的账号，每号推进一页，可能触发裁决并消耗 Gas，可能没有到账。")),
    el("p", "仅在日赏显示需翻页时使用，推进一次可能消耗 Gas 且无到账。"),
  );
};
$("rules").onclick = () => {
  const d = drawer("规则与组数");
  d.append(
    el("h3", "每组 24 个不同账号"),
    el("p", "每组 24 号，组数按可入场账号计算，不扣除当前桌已有人数。可入场不足 24 号时按实际人数发起，未满桌可能需要等待。"),
    line("1 组 · 24 号", "默认，每笔最多 24 号"),
    line("2 组 · 48 号", "可选，每笔最多 48 号"),
    line("3 组 · 72 号", "Gas 超限依次试 48、24 号"),
    line("自定义", "每笔 1 至 72 号"),
    el(
      "p",
      "自定义人数充足时先按填写的上限预演。Gas Limit 含裁决预留，最多 1,600 万。最小批次仍超限时不发交易，等待重试。运行日志会显示缩批原因。均摊 Gas 按回执实际用量除以入场次数计算。",
    ),
    el("h3", "什么时候能领"),
    el("p", "每日 08:00 UTC（+8）换日。师承和封赏只在记账或获旗后的第 2 个游戏日开放，下一次换日前领取。"),
    line("本期来源日", v.overview?.chainTime ? sourceDay({ kind: "师承", at: v.overview.chainTime }) : "—"),
    line(
      "本期截止（不含）",
      v.overview?.chainTime ? time((Math.floor(v.overview.chainTime / 86400) + 1) * 86400) : "—",
    ),
    el(
      "p",
      "师承按次日局数解锁，10 局全额。封赏需要获旗日和次日各打满 12 局。日赏从获旗次日起按活跃天数释放。擂台和宗门以结算后的账本为准。",
    ),
    el("h3", "数据口径"),
    el(
      "p",
      "总余额为主号、子号钱包和擂台余额之和。可归集包含子号钱包和全队已知可领奖励，含主号待领。帅旗独立分页，待补的账号暂不计入胜败旗。星号表示部分日赏或封赏尚未成功扫描。未释放为剩余旗面额扣除可领日赏，再加待解锁师承。",
    ),
    el(
      "p",
      "体力列显示已打与当天总量。打满按体力计算，目标局数是当天累计。最近领取按到账事件记录，星号为本机回执时间。FT 最多显示两位小数，CSV 导出保留原始金额。",
    ),
  );
};
const requestUnlock = () => post("unlock", {}, "请回到启动终端输入密码，回车取消。");
$("lock").onclick = async () => {
  if (!v.seats?.length) return setup();
  if (v.locked) await requestUnlock();
  else await post("lock", {}, "已上锁");
};
function rosterPanel(rows) {
  const controller = v.master, contract = v.contract;
  const block = el("section", null, "rosterPanel");
  const ready = rows.filter(rosterKnown);
  const add = ready.filter((r) => !r.member && r.delegated);
  const remove = ready.filter((r) => r.member);
  const pending = rows.filter((r) => !r.delegated);
  const master = accounts.find((r) => r.kind === "master");
  const delegate = master && !rows.includes(master) ? [master, ...rows] : rows;
  const batch = (title, note, route, list) => {
    if (!list.length) return notify("当前选择中没有需要处理的账号");
    const data = { addresses: list.map((r) => r.who) };
    if (route === "delegate") {
      if (!contract || !controller) return notify("请先载入主号和委托合约");
      if (contract !== v.contract || controller !== v.master) return notify("主号或合约已变化，请重新打开名册核对");
      Object.assign(data, { controller, contract });
    }
    return transaction(title, note, route, data, list);
  };
  const addBtn = btn("加入名册 · " + fmt(add.length), () =>
    batch("加入名册", "允许所选账号参赛，主号可为在册子号支付报名费。按 Gas 自动拆分，每笔确认后核对名册。", "roster/add", add), "primary");
  const removeBtn = btn("移出名册 · " + fmt(remove.length), () =>
    batch("移出名册", "移出后，所选账号停止参赛，主号不再为其支付报名费。已有委托仍有效，仍可领取并归集。", "roster/remove", remove), "danger");
  addBtn.disabled = !add.length;
  removeBtn.disabled = !remove.length;
  block.append(
    line("本地账号已入册", v.masterReady ? fmt(v.totals?.members || 0) + " / " + fmt(accounts.length) : "待主号委托"),
    line("当前选择", fmt(rows.length) + " 号 · " + fmt(pending.length) + " 号未委托"),
    el("h3", "① 委托"),
    actions(
      btn("委托所选及主号", () =>
        batch("委托所选及主号", "委托到 " + (contract || "当前合约") + "，会覆盖已有的其他委托。主号可归集子号 FT 和 Gas 币。自动跳过已委托账号并拆批。", "delegate", delegate)),
      btn("撤销所选委托", () =>
        batch("撤销所选委托", "撤销所选账号的 7702 委托，名册记录仍保留。要一并移出名册，请先移出再撤销。", "delegate/revoke", rows), "danger"),
    ),
    el("h3", "② 链上名册"),
    el("p", "主号参赛也要入册。主号只为已委托且在册的子号支付报名费。子号无需预存 FT 或 Gas。"),
    actions(addBtn, removeBtn),
    el("small", v.masterReady ? "已入册自动跳过，按 Gas 拆批并逐笔核对。移出名册不会撤销委托。" : "主号完成委托后，即可核对名册。"),
  );
  return block;
}
$("roster").onclick = () => {
  const d = drawer("账号名册");
  d.append(rosterPanel(chosen()), el("h3", "③ 子号拜师"),
    el("p", "在设置中选择平均分配、指定宗门或随机分配。已有师承的账号无需重复拜师。"),
    btn("打开账号设置", setup));
};
function sectPreview(plan, targets) {
  const panel = el("div", null, "sectPreview");
  const rows = el("div", null, "sectRows");
  const pageLabel = el("span");
  const items = plan.assignments;
  const size = 24;
  let page = 0;
  const prev = btn("上一页", () => render(page - 1));
  const next = btn("下一页", () => render(page + 1));
  const pager = actions(prev, pageLabel, next);
  pager.hidden = items.length <= size;
  function render(index) {
    page = index;
    const start = page * size;
    const end = Math.min(start + size, items.length);
    const fragment = document.createDocumentFragment();
    for (let i = start; i < end; i++) {
      const item = items[i], target = targets[i];
      const row = el("div", null, "sectRow");
      row.append(el("b", "#" + target.no + "  " + (target.label || "子号")),
        el("strong", sects[item.sect]), el("code", item.address));
      fragment.append(row);
    }
    rows.replaceChildren(fragment);
    rows.scrollTop = 0;
    pageLabel.textContent = (start + 1) + "–" + end + " / " + items.length;
    prev.disabled = start === 0;
    next.disabled = end === items.length;
  }
  render(0);
  panel.append(rows, pager);
  return panel;
}

function sectPicker(candidates, saved) {
  const area = el("div", null, "sectPicker");
  const modes = el("div", null, "sectModes");
  modes.setAttribute("role", "group");
  modes.setAttribute("aria-label", "宗门分配");
  const fixed = select([["请选择宗门", ""], ...sects.map((s, i) => [s, i])], saved?.fixed ?? "");
  const fixedField = field("统一宗门", fixed);
  const note = el("small");
  note.setAttribute("aria-live", "polite");
  let current;
  const reroll = btn("重新随机", () => change("random"), "link");
  const header = el("div", null, "sectHeader");
  header.append(el("b", "宗门分配"), reroll);
  const choices = Object.entries(SectPlanner.modes).map(([id, name]) => {
    const option = btn(name, () => {
      if (option.getAttribute("aria-pressed") !== "true") change(id);
    });
    option.dataset.mode = id;
    modes.append(option);
    return option;
  });
  function change(mode, previous) {
    if ($("toast").textContent === "请先指定宗门") $("toast").hidden = true;
    for (const option of choices) option.setAttribute("aria-pressed", String(option.dataset.mode === mode));
    fixedField.hidden = mode !== "fixed";
    reroll.hidden = mode !== "random" || !candidates.length;
    current = null;
    if (mode === "fixed" && fixed.value === "") {
      note.textContent = "本次所有待拜师子号将加入同一宗门。";
      return;
    }
    current = mode === "random" && previous?.assignments.length === candidates.length &&
      candidates.every((r, i) => r.who === previous.assignments[i].address)
      ? previous : SectPlanner.plan(mode, candidates, accounts, Number(fixed.value));
    const count = new Set(current.assignments.map((x) => x.sect)).size;
    const detail = mode === "balanced" ? "每 24 号各入一宗，优先补本地人数少的宗门。" :
      mode === "fixed" ? "统一加入" + sects[fixed.value] + "宗。" : "每号独立抽取，允许重复。确认后不再重抽。";
    note.textContent = (count ? "本次覆盖 " + count + " 宗 · " : "") + detail;
  }
  fixed.onchange = () => change("fixed");
  area.append(header, modes, fixedField, note);
  change(saved?.mode || "balanced", saved?.plan);
  return { area, value: () => current, save: () => ({ mode: current?.mode || "fixed", fixed: fixed.value, plan: current }) };
}

function setup() {
  renderSettings();
}
function renderSettings(saved = {}) {
  if (!v) return;
  const d = drawer("设置与账号", "settingsPanel");
  const rows = chosen(),
    subs = rows.filter((r) => r.kind !== "master");
  const summary = el("div", null, "settingsSummary");
  summary.append(
    line("运行模式", "主网签名模式"),
    line("已选择", rows.length + " 个账号"),
    line("主号", v.master ? copyButton(v.master, true) : "未导入"),
  );
  d.append(summary);
  if (v.pending || v.pendingError) {
    d.append(
      el("h3", "在途交易"),
      el("p", v.pendingError || v.pending?.hash),
    );
    if (v.pending) {
      const hash = v.pending.hash;
      d.append(
        el("p", "同步只核查回执与 Nonce。节点状态冲突或交易仍可能上链时保留记录。"),
        btn("同步 Nonce 并核查回执", () => postWithLogs("transaction/recover", { hash, replay: false }, "已同步，结果见运行日志")),
        btn("核查并重发原交易", async () => {
          if (v.locked) return notify("请先解锁原交易对应的主号");
          if (await ask("重发原交易", "仅在节点未找到原交易且 Nonce 空闲时，重发同一笔已签名交易。\n" + hash))
            await postWithLogs("transaction/recover", { hash, replay: true }, "核查结果见运行日志");
        }),
      );
    }
  }
  d.append(el("h3", "1　终端导入"));
  for (const [kind, label] of [["master", "导入主号"], ["member", "导入子号"]]) {
    const command = v.importCommands?.[kind];
    const action = btn(null, () => copy(command), "importCmd");
    action.append(el("code", "-add " + kind), el("span", "复制"));
    action.setAttribute("aria-label", "复制" + label + "命令");
    action.disabled = !command;
    action.title = command || "";
    d.append(line(label, action));
  }
  const reload = actions(btn("重新读取账号并上锁", () => post("vault/reload", {}, "已重新读取账号并上锁")));
  if (v.locked && accounts.length) reload.append(btn("解锁", requestUnlock, "primary"));
  d.append(el("small", "复制完整命令到另一个终端，导入后重新读取账号。", "importNote"),
    reload);
  let saveRange;
  if (v.mnemonicSources?.length) {
    const sources = v.mnemonicSources;
    const source = sources.find((s) => s.id === saved.range?.source) || sources[0];
    const src = select(
      sources.map((s, i) => ["助记词 " + (i + 1) + " · " + short(s.id), s.id]),
      source.id,
    );
    const sameRange = saved.range?.source === source.id && saved.range.nextIndex === source.nextIndex;
    const start = input(sameRange ? saved.range.start : source.nextIndex, "number"),
      count = input(saved.range?.count ?? 24, "number");
    saveRange = () => ({ source: src.value, start: start.value, count: count.value,
      nextIndex: sources.find((s) => s.id === src.value).nextIndex });
    src.onchange = () => (start.value = sources.find((s) => s.id === src.value).nextIndex);
    start.min = 0;
    count.min = 1;
    count.max = 500;
    const range = el("div", null, "deriveRange");
    range.append(field("起始序号", start), field("数量", count),
      btn("派生子号", async () => {
        if (!Number.isSafeInteger(start.valueAsNumber) || !start.reportValidity()) return notify("请输入非负整数起始序号");
        if (!Number.isSafeInteger(count.valueAsNumber) || !count.reportValidity()) return notify("派生数量须为 1 到 500 的整数");
        const data = { source: src.value, start: start.valueAsNumber, count: count.valueAsNumber, label: "队员" };
        await post("derive", data, "请在启动终端输入钱包密码确认派生");
      }, "primary"),
    );
    d.append(el("h3", "批量派生子号"), field("来源", src), range);
  }
  const contract = input(saved.contract ?? v.contract ?? "");
  contract.placeholder = "0x…";
  d.append(
    el("h3", "2　配套合约"),
    el("p", "每个主号独立部署。只载入与本版字节码、主号和游戏地址完全相符的合约。"),
    field("合约地址", contract),
    actions(
      btn("核验并载入", () => post("attach", { address: contract.value.trim() }, "已核验并载入合约")),
      btn("部署新合约", () =>
        transaction("部署新合约", "使用主号支付部署费用，部署后需要重新委托。", "deploy", {}),
      ),
    ),
  );
  const controller = v.master, implementation = v.contract;
  const addressInput = () => {
    const n = el("textarea", null, "mentorInput");
    n.rows = 2;
    n.spellcheck = false;
    n.autocomplete = "off";
    n.autocapitalize = "none";
    n.placeholder = "0x… 已入宗的师傅";
    return n;
  };
  const up = addressInput(),
    sectId = select(
      sects.map((s, i) => [s, i]),
      v.masterBound ? v.masterSect : saved.sect ?? v.settings.masterSect,
    );
  up.value = saved.mentor || "";
  const readMentor = (n) => {
    const a = n.value.trim();
    if (!/^0x[0-9a-f]{40}$/i.test(a) || /^0x0{40}$/i.test(a)) {
      n.focus();
      notify("请填写完整的 0x 师傅地址，不能使用零地址");
      return "";
    }
    return a;
  };
  const confirmBinding = (title, desc, route, data, targets = []) => {
    if (controller !== v.master || (targets.length && implementation !== v.contract))
      return notify("主号或委托合约已变，请重新打开设置");
    const preview = data.plan ? sectPreview(data.plan, targets) : null;
    return transaction(title, desc, route, { ...data, controller }, targets, "确认永久拜师", preview);
  };
  d.append(el("h3", "3　主号拜师"));
  if (v.masterBound) {
    d.append(line("已绑定师傅", copyButton(v.masterUpline, true)), line("宗门", sects[v.masterSect] || "已绑定"));
  } else {
    const randomSect = btn("随机选择", () => {
      sectId.value = String(SectPlanner.draw(1)[0]);
    });
    const masterSect = el("div", null, "masterSect");
    masterSect.append(field("宗门", sectId), randomSect);
    d.append(field("师傅地址", up), masterSect, btn("主号拜师", () => {
      const mentor = readMentor(up);
      if (!mentor) return;
      if (low(mentor) === low(controller)) return notify("主号不能拜自己为师");
      return confirmBinding("主号永久拜师", "师傅地址\n" + mentor + "\n宗门 · " + sects[sectId.value] +
        "\n绑定后无法更改。师傅没有控制账号的权限。", "bind/master", { upline: mentor, sect: +sectId.value });
    }));
  }
  const mode = select([["本组主号（默认）", "own"], ["指定其他地址", "custom"]], saved.mode || "own");
  const custom = addressInput();
  custom.value = saved.custom || "";
  const targetField = field("师傅地址", custom);
  const mentorAddress = el("div", controller || "未导入主号", "mentorAddress");
  targetField.hidden = mode.value !== "custom";
  mentorAddress.hidden = !targetField.hidden;
  mode.onchange = () => {
    targetField.hidden = mode.value !== "custom";
    mentorAddress.hidden = !targetField.hidden;
    if (!targetField.hidden) custom.focus();
  };
  const candidates = subs.filter((r) => r.delegated && !r.bound && r.known);
  const picker = sectPicker(candidates, saved.picker);
  d.append(
    el("h3", "4　参赛准备"),
    rosterPanel(rows),
    el("h3", "③ 子号拜师"),
    field("子号师傅", mode), targetField, mentorAddress,
    picker.area,
    el("p", "已选 " + fmt(subs.length) + " 个子号，其中 " + fmt(candidates.length) +
      " 个已委托且未拜师。绑定后无法更改。"),
    btn("预览子号拜师", () => {
      const mentor = mode.value === "custom" ? readMentor(custom) : controller;
      if (!mentor) return;
      if (!candidates.length) return notify("请先选择已委托且未拜师的子号");
      if (candidates.some((r) => low(r.who) === low(mentor))) return notify("所选子号不能拜自己为师，请核对师傅地址");
      const plan = picker.value();
      if (!plan) return notify("请先指定宗门");
      const distribution = plan.mode === "fixed" ? "统一加入" + sects[plan.assignments[0].sect] + "宗" :
        SectPlanner.modes[plan.mode] + " · " + new Set(plan.assignments.map((x) => x.sect)).size + " 宗";
      const onPage = new Set(currentPageRows().map((r) => r.who));
      const hidden = candidates.filter((r) => !onPage.has(r.who)).length;
      return confirmBinding("子号永久拜师",
        (low(mentor) === low(controller) ? "师傅 · 本组主号" : "师傅 · 指定的其他地址") + "\n" + mentor +
        "\n" + fmt(candidates.length) + " 个子号" + (hidden ? "（跨页或隐藏 " + fmt(hidden) + "）" : "") + " · " + distribution +
        "\n请逐号核对，绑定后无法更改。师傅不会获得控制权。",
        "bind/subs", { contract: implementation, master: mentor, plan }, candidates);
    }, "primary"),
  );
  refreshSettings = () => {
    const top = $("drawer").scrollTop;
    renderSettings(controller === v.master ? {
      range: saveRange?.(), contract: implementation === v.contract ? contract.value : undefined,
      mentor: up.value, sect: sectId.value, mode: mode.value, custom: custom.value, picker: picker.save(),
    } : {});
    $("drawer").scrollTop = top;
  };
}
async function refreshLoop() {
  if (!document.hidden) await poll();
  setTimeout(refreshLoop, v?.batch?.running ? 650 : 1800);
}
login().then((value) => {
  token = value;
  $("settings").onclick = setup;
  poll();
  setTimeout(refreshLoop, 1800);
}).catch((err) => {
  text("warning", err.message);
  show("warning", true);
});
