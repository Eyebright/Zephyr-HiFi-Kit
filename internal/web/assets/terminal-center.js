"use strict";

// F4: single implementation lives in app.js (featT). tcT stays as a binding so the
// many terminal-center/topology call sites and the `typeof` guards keep working.
const tcT = featT;
const TC = {
  tab: "nodes", epoch: 0, busy: null, admin: false, loading: true,
  errors: [], commands: [], nodeErrors: {}, taskNode: "", taskType: "all", taskState: "all", page: 1,
  detail: null, detailTab: "overview", fleetError: "", devEdit: null, expanded: new Set(),
  history: { id: "", loading: false, error: "", samples: null },
  aggregated: false, discovery: tcDiscoveryState(), network: tcNetworkState(), chain: tcChainState()
};
function tcDiscoveryState() {
  return { items: [], loaded: false, loading: false, error: "", pending: new Set(), errors: new Map(), request: null };
}
// The network outputs are the ones this server finds by itself — UPnP renderers and AirPlay
// speakers. They share one list because they are one product idea: found by the server, switched
// on by the operator, and unusable until that switch moves. A device that only answers searches
// lives here as long as it keeps answering, so the pass is worth re-running by hand.
function tcNetworkState() {
  return { dlna: false, airplay: false, devices: [], candidates: [], stream: "", airplayReason: "", airplayDetail: "", airplayVersion: "", loaded: false, loading: false, searching: false, error: "", pending: new Set(), errors: new Map() };
}
// A server started without either discovery loop has nothing for this card to say about the room.
const tcNetworkRuns = (d) => !!(d.dlna || d.airplay);
// Every write control in the device area gates on TC.admin, so the session read
// lives here instead of each module keeping its own copy of the same flag.
async function tcRefreshAdmin() {
  try {
    TC.admin = (await readSession())?.authenticated === true;
  } catch (e) {
    TC.admin = false;
  }
  return TC.admin;
}
function tcClearDiscovery() {
  TC.admin = false; TC.discovery = tcDiscoveryState(); TC.network = tcNetworkState(); TC.chain = tcChainState();
  paintTerminalDiscovery(); paintTerminalNetwork();
}
function tcTime(value) {
  // Intentionally distinct from app.js fmtTime: fmtTime is the audit-style fixed
  // y-m-d h:m:s stamp (with seconds), tcTime is the human "medium" locale format
  // without seconds. Both read ts(), so keep both.
  const time = ts(value);
  return time ? I18n.date(new Date(time * 1000), { dateStyle: "medium", timeStyle: "medium" }) : "—";
}
// F4: one relative-time implementation — app.js ago() (loaded first in index.html and
// in every feature-file test harness). tcAgo stays as an alias so the terminal-center
// and topology call sites read by their historical name.
function tcAgo(value) { return ago(value); }
function tcRolloutLabel(state) {
  const key = { done: "done", failed: "failed", running: "active", pending: "tcAwaitingAdvance" }[state];
  return key ? tcT(key) : state || tcT("tcStateUnknown");
}
function cleanupTerminalCenter() { TC.epoch++; TC.busy = null; TC.loading = true; tcClearDiscovery(); stopPoll("tc:upgrades"); }
// V12: experienceSessionChanged() calls this hook directly instead of this script reassigning
// the global at load time. The behavior is what the load-time wrapper did: every broadcast that
// finds no admin session behind it drops the terminal-center copy and repaints, and the call is
// ordered the same way (clear first, then the original body).
function terminalCenterSessionChanged() {
  if (!settingsAdmin()) { tcClearDiscovery(); paintTerminalCenter(); }
}
function shellNodes() {
  return `<section id="terminal-center">
    <div class="page-head"><div class="ph-actions"><button class="btn ghost sm" data-act="tc-advanced">${icon("sliders", 15)} ${esc(tcT("tcAdvanced"))}</button></div></div>
    <nav class="tc-tabs" aria-label="${esc(tcT("tcWorkspace"))}">${[["nodes", tcT("node")], ["tasks", tcT("taskRecords")]].map(([tab, name]) => `<button class="btn ghost ${TC.tab === tab ? "active" : ""}" data-act="tc-tab" data-tab="${tab}" aria-pressed="${TC.tab === tab}">${esc(name)}</button>`).join("")}</nav>
    <div id="tc-access"></div><div id="tc-errors" role="status"></div><div id="tc-discovery" aria-live="polite"></div><div id="tc-workspace">${tcWorkspace()}</div>
  </section>`;
}
function terminalCenterLanguageChanged() {
  const root = $("#terminal-center"); if (!root) return;
  const next = document.createElement("div"); next.innerHTML = shellNodes();
  for (const selector of [".page-head", ".tc-tabs"]) root.querySelector(selector)?.replaceWith(next.querySelector(selector));
  const add = root.querySelector("[data-act='wz-open']");
  if (add) add.innerHTML = icon("plus", 14) + " " + esc(tcT("tcAdd"));
  paintTerminalFilters(true);
  paintTerminalCenter();
  // The remote controller list is a card of this page, so it re-translates with the rest
  // of the workspace instead of waiting for its next read.
  if (typeof paintPlayAuth === "function") paintPlayAuth();
}
// The workspace is a page of its own now, so it repaints its chrome on locale change
// instead of relying on the settings section that used to host it.
document.addEventListener("language-changed", () => { if (tcActive()) terminalCenterLanguageChanged(); });
/* ---------- 软件包与源 (devices sub-page) ---------- */
// The package inventory used to sit in the settings page. It describes what can be pushed to
// terminals, so it now hangs off 播放设备 as its own view: one page-head and the catalog, without
// a single /nodes read behind it. The source card of its own page went too — sources are reached by
// the button beside 添加组件, which opens their modal.
function shellPackages() {
  return `<section id="packages-page">
    <div class="page-head"><div><h1>${icon("box", 20)} ${esc(tcT("tcPackagesTitle"))}</h1><p class="hint">${esc(tcT("tcPackagesIntro"))}</p></div><div class="ph-actions"><button class="btn ghost sm" data-act="refresh-view">${icon("refresh", 15)} ${esc(tcT("refresh"))}</button></div></div>
    <div id="packages-error" role="status"></div>
    <div id="packages-access"></div>
    ${shellPackagesChain()}
    ${shellCatalog()}
  </section>`;
}
async function refreshPackages() {
  const epoch = TC.epoch;
  const gone = () => TC.epoch !== epoch || S.view !== "packages";
  const wasAdmin = TC.admin;
  try {
    const session = await readSession();
    if (gone()) return;
    TC.admin = session?.authenticated === true;
  } catch (e) {
    if (gone()) return;
    TC.admin = false;
  }
  if (gone()) return;
  // setView renders the shell before the session is known, so write controls appear only once the
  // admin flag flips. Redrawing the static shell beats re-deriving every button in place.
  if (TC.admin !== wasAdmin) repaintPackagesShell();
  paintPackagesAccess();
  // The chain read comes before the catalog because it is the shorter answer: an operator
  // asking why a terminal did not take this version wants the link state even when the
  // library request fails, and a broken chain reports on its own card rather than as a
  // failed catalog.
  if (TC.admin) await refreshPackagesChain();
  if (gone()) return;
  try {
    await refreshCatalog();
    if (gone()) return;
    const err = $("#packages-error");
    if (err) err.innerHTML = "";
  } catch (e) {
    if (gone()) return;
    const err = $("#packages-error");
    if (err) err.innerHTML = `<div class="banner err"><div>${esc(e.message || String(e))}</div><button class="btn ghost xs" data-act="refresh-view">${esc(tcT("reload"))}</button></div>`;
  }
}
// The shell is rendered before the admin session is known, so a flip means the static chrome has
// to be drawn again; the catalog hosts are empty at that point and refresh right after.
function repaintPackagesShell() {
  const view = $("#view");
  if (!view || view.dataset.view !== "packages") return;
  view.innerHTML = shellPackages();
}
function paintPackagesAccess() {
  const el = $("#packages-access"); if (!el) return;
  el.innerHTML = TC.admin ? "" : `<div class="tc-readonly"><span>${icon("lock", 14)} ${esc(tcT("tcPackagesReadOnly"))}</span><button class="btn ghost xs" data-act="tc-login">${esc(tcT("tcLoginSettings"))}</button></div>`;
}
/* ---------- 更新链路: 上游 → 内网缓存 → 终端分布 ---------- */
// The catalog says what this server could push; the chain says whether a terminal could pull it.
// A release travels through three places and each one can be sound while the next is not — a
// signed upstream release can sit above a cache whose manifest was rewritten by hand, and a
// perfect cache cannot converge a terminal whose architecture it has no build for. So the card
// reports the three links separately instead of one merged "updates are fine".
function tcChainState() { return { loading: false, error: "", data: null }; }
// The server's four statuses are a vocabulary, not a colour list: unknown stays separate from
// warn because "nothing has been read yet" and "this link is broken" have different fixes.
const tcChainStatusKind = { ok: "ok", warn: "warn", err: "err", unknown: "muted" };
const tcChainStatusLabel = { ok: "tcChainOk", warn: "tcChainWarn", err: "tcChainErr", unknown: "tcChainUnknown" };
// The report is an admin-tier read, so a visitor gets no card at all rather than one whose
// numbers would have to be invented.
function shellPackagesChain() {
  if (!TC.admin) return "";
  return `<section class="card tc-chain" id="packages-chain"><div id="packages-chain-body" aria-live="polite"></div></section>`;
}
async function refreshPackagesChain() {
  const epoch = TC.epoch;
  const gone = () => TC.epoch !== epoch || S.view !== "packages";
  TC.chain.loading = true; TC.chain.error = "";
  paintPackagesChain();
  try {
    const rep = await api("GET", "/update/chain");
    TC.chain.data = rep || null;
    if (!rep) TC.chain.error = tcT("tcChainEmpty");
  } catch (e) {
    TC.chain.error = e.message || String(e);
  }
  // The read is over either way, so the spinner comes down before the view check: leaving the
  // page mid-read must not leave a card that paints itself as still working on its next visit.
  TC.chain.loading = false;
  if (gone()) return;
  paintPackagesChain();
}
function tcChainFact(label, value) {
  return `<span class="tc-chain-fact"><span>${esc(label)}</span><span class="mono">${esc(value)}</span></span>`;
}
// The upstream link has nothing to say until the release feed has been read, and this card is
// where an operator notices the gap, so it carries the read half of 检查更新. Applying a server
// update — the part that restarts the process and can disturb a live stream — stays on the
// settings update card, where the play gate and the restart are explained before anything runs.
async function tcChainCheck() {
  if (!TC.admin) return;
  TC.chain.loading = true;
  paintPackagesChain();
  // A feed read that fails is not kept as this button's error: the re-read below reports the
  // same fact on the link it belongs to, with the server's reason attached.
  try { await api("POST", "/update/check"); } catch (e) { /* reported by the chain re-read */ }
  await refreshPackagesChain();
}
function tcChainTrio(state, yes, no, none) {
  if (state === true) return yes;
  if (state === false) return no;
  return none;
}
function tcChainStage(title, stage, facts) {
  const status = tcChainStatusKind[stage?.status] ? stage.status : "unknown";
  const detail = String(stage?.detail || "");
  return `<div class="tc-chain-stage" data-status="${esc(status)}"><div class="tc-chain-line"><span class="tc-chain-name">${esc(title)}</span>${badge(tcT(tcChainStatusLabel[status]), tcChainStatusKind[status], detail)}</div><p class="tc-chain-detail">${esc(detail || tcT("tcChainNoDetail"))}</p>${facts ? `<p class="tc-chain-facts">${facts}</p>` : ""}</div>`;
}
function paintPackagesChain() {
  const el = $("#packages-chain-body"); if (!el) return;
  const c = TC.chain, d = c.data;
  const mode = d?.mode ? tcChainFact(tcT("tcChainMode"), d.mode) : "";
  const root = d?.trust_root
    ? tcChainFact(tcT("tcChainTrustRoot"), shortId(d.trust_root))
    : (d ? tcChainFact(tcT("tcChainTrustRoot"), tcT("tcChainTrustRootMissing")) : "");
  const head = `<div class="sec-head"><div class="sec-title">${icon("send", 15)} ${esc(tcT("tcChainTitle"))}</div><div class="spacer"></div><span class="hint">${esc(tcT("tcChainIntro"))}</span><button class="btn ghost xs" data-act="tc-chain-check" ${c.loading ? "disabled" : ""}>${esc(tcT("tcChainCheck"))}</button><button class="btn ghost xs" data-act="refresh-view" ${c.loading ? "disabled" : ""}>${esc(tcT("refresh"))}</button></div>`;
  if (c.error) {
    el.innerHTML = head + `<div class="banner err"><span>${esc(tcT("tcChainFailed", { message: c.error }))}</span><button class="btn ghost xs" data-act="refresh-view">${esc(tcT("retry"))}</button></div>`;
    return;
  }
  if (!d) {
    el.innerHTML = head + `<p class="hint">${esc(tcT(c.loading ? "tcChainLoading" : "tcChainUnknown"))}</p>`;
    return;
  }
  const up = d.upstream || {}, cache = d.cache || {}, fleet = d.fleet || {};
  const signed = tcChainTrio(up.manifest_signed, tcT("tcChainSigned"), tcT("tcChainUnsigned"), tcT("tcChainNotRead"));
  const stages = [
    tcChainStage(tcT("tcChainUpstream"), up, [
      tcChainFact(tcT("tcChainVersions"), `${up.current || "—"} → ${up.latest || "—"}`),
      tcChainFact(tcT("tcChainManifest"), signed)
    ].join("")),
    tcChainStage(tcT("tcChainCache"), cache, [
      tcChainFact(tcT("tcChainTarget"), cache.version || "—"),
      tcChainFact(tcT("tcChainPackages"), I18n.number(cache.packages || 0)),
      tcChainFact(tcT("tcChainManifest"), cache.manifest_signed ? tcT("tcChainSigned") : tcT("tcChainUnsigned")),
      tcChainFact(tcT("tcChainVerified"), cache.verified ? tcT("tcChainVerifiedYes") : tcT("tcChainVerifiedNo"))
    ].join("")),
    tcChainStage(tcT("tcChainFleet"), fleet, [
      tcChainFact(tcT("tcChainOutdated"), I18n.number(fleet.outdated || 0)),
      tcChainFact(tcT("tcChainConverged"), I18n.number(fleet.converged || 0)),
      fleet.unserved ? tcChainFact(tcT("tcChainUnserved"), I18n.number(fleet.unserved)) : "",
      fleet.unavailable ? tcChainFact(tcT("tcChainUnavailable"), I18n.number(fleet.unavailable)) : "",
      fleet.offline ? tcChainFact(tcT("tcChainOffline"), I18n.number(fleet.offline)) : ""
    ].filter(Boolean).join(""))
  ].join(`<span class="tc-chain-arrow" aria-hidden="true">→</span>`);
  el.innerHTML = head + `<div class="tc-chain-stages">${stages}</div><div class="tc-chain-foot">${mode}${root}</div>`;
}
// Locale changes must not replay the catalog reads, so only the static chrome is swapped and the
// cached application and BOM hosts are painted from state.
function packagesLanguageChanged() {
  const root = $("#packages-page"); if (!root) return;
  const next = document.createElement("div"); next.innerHTML = shellPackages();
  // The advanced BOM block keeps its open/closed state across a swap because only the summary
  // element is replaced, never the details wrapper around it.
  for (const selector of [".page-head", "details.settings-advanced summary"]) {
    const old = root.querySelector(selector), fresh = next.querySelector(selector);
    if (old && fresh) old.replaceWith(fresh);
  }
  for (const cid of ["cat-apps", "cat-boms"]) {
    const old = $("#" + cid)?.parentElement?.querySelector(".sec-head");
    const fresh = next.querySelector("#" + cid)?.parentElement?.querySelector(".sec-head");
    if (old && fresh) old.replaceWith(fresh);
  }
  paintPackagesAccess();
  // The chain card keeps its last read, so a locale change re-translates it from state; the
  // reason it is painted wholesale instead of swapped node-by-node is that its head is part of
  // the painted body, which keeps this hook out of the createElement-driven host swap above.
  paintPackagesChain();
  paintApps(); paintBoms();
}
document.addEventListener("language-changed", () => { if (S.view === "packages") packagesLanguageChanged(); });
function tcWorkspace() {
  if (TC.tab === "tasks") return `<section class="card tc-tasks"><div class="tc-task-filters toolbar" id="tc-task-filters"></div><div id="tc-task-list"></div><div id="tc-task-pages" class="tc-pages"></div></section>`;
  const upgradable = S.nodes.filter(n => !n.local && tcOutdated(n) && n.status === "online" && n.authorized !== false).length;
  // Network speakers are playback targets, so they sit directly under the device list; the
  // remote controller list belongs at the end of the workspace. Each host mounts here and the
  // play-access module paints its card into it.
  // V11: the seat line is a read-only summary here; activation, receipts and key management all
  // live on the settings authorization section, which this button jumps to.
  return `<section class="card"><div class="sec-head tc-node-head"><div class="chips" id="nd-chips"></div><div class="spacer"></div><span id="tc-seats" class="hint"></span><button class="btn ghost xs" data-act="tc-license-settings">${esc(tcT("tcLicenseSettings"))}</button>${TC.admin && upgradable ? `<button class="btn ghost sm" data-act="node-upgrade-all">${icon("refresh", 14)} ${esc(tcT("tcUpgradeAll"))} (${esc(I18n.number(upgradable))})</button>` : ""}<button class="btn primary sm" data-act="wz-open">${icon("plus", 14)} ${esc(tcT("tcAdd"))}</button></div><div id="nd-bulk"></div><div id="nd-table"></div></section>
    <div id="tc-network" aria-live="polite"></div>
    <div id="remote-auth-host">${typeof playAuthShell === "function" ? playAuthShell() : `<section class="card"><p class="hint">${esc(tcT("tcAuthHostMissing"))}</p></section>`}</div>`;
}
function tcActive() {
  return S.view === "devices";
}
function tcHere(root, epoch) {
  return $("#terminal-center") === root && TC.epoch === epoch && S.view === "devices";
}
// The diff fence paintNodeTable uses for the inventory: a JSON signature of everything a
// block renders decides whether the drawer may be rewritten at all, so heartbeat ticks
// and task polls can no longer tear down rows (and the caret) that never changed.
function tcFingerprint(el, key, value) {
  const signature = JSON.stringify(value);
  if (el.dataset[key] === signature) return false;
  el.dataset[key] = signature;
  return true;
}
// Same fence plus the caret: the block is only replaced when the data moved, and the
// focused control is found again by its data identity and re-focused after the write.
function tcRepaint(el, key, value, paint) {
  const active = document.activeElement;
  const mark = active && active.dataset && typeof el.contains === "function" && el.contains(active)
    ? { change: active.dataset.change || "", act: active.dataset.act || "", id: active.dataset.id || "", hw: active.dataset.hw || "", dir: active.dataset.dir || "", kind: active.dataset.kind || "" }
    : null;
  if (!tcFingerprint(el, key, value)) return false;
  paint();
  if (!mark || typeof el.querySelectorAll !== "function") return true;
  const next = Array.prototype.slice.call(el.querySelectorAll("button, input, select")).find(x => {
    const d = x.dataset || {};
    return d.id === mark.id && d.hw === mark.hw && d.dir === mark.dir && d.kind === mark.kind && (mark.change ? d.change === mark.change : d.act === mark.act);
  });
  if (next && typeof next.focus === "function") { try { next.focus({ preventScroll: true }); } catch (e) { /* focus unsupported on the fake DOM */ } }
  return true;
}
function paintTerminalDiscovery() {
  const el = $("#tc-discovery"); if (!el) return;
  if (!TC.admin || TC.tab !== "nodes") { if (tcFingerprint(el, "discovery", "")) el.innerHTML = ""; return; }
  const d = TC.discovery;
  const status = d.error
    ? `<div class="banner warn"><span>${esc(tcT("tcDiscoveryLoadFailed", { message: d.error }))}</span><button class="btn ghost xs" data-act="tc-discovery-refresh" ${d.loading ? "disabled" : ""}>${esc(tcT("retry"))}</button></div>`
    : d.loading ? `<p class="hint">${esc(tcT("tcDiscoveryLoading"))}</p>` : "";
  // Discovery rows carry no telemetry, so only the lease clocks are noise: a poll that
  // re-answers the same agents must not touch the DOM at all.
  const signature = [tcT("tcDiscoveryFound"), d.error, d.loading,
    d.items.map(a => [a.id, a.ip, a.port, a.protocol, a.arch, a.version, a.fingerprint]), [...d.pending], [...d.errors]];
  tcRepaint(el, "discovery", signature, () => {
  if (!d.items.length) { el.innerHTML = status; return; }
  el.innerHTML = `<section class="card tc-discovery"><h3>${esc(tcT("tcDiscoveryFound", { count: I18n.number(d.items.length) }))}</h3>${status}${d.items.map(a => {
    const fingerprint = String(a.fingerprint || ""), locked = d.pending.has(a.id);
    return `<div class="tc-discovery-row"><div class="tc-discovery-info"><span class="mono">${esc(a.ip || tcT("notReported"))}</span><span title="${esc(fingerprint)}">${esc(tcT("tcDiscoveryFingerprint"))}: <span class="mono">${esc(fingerprint.slice(0, 12) || tcT("notReported"))}</span></span><span>${esc(tcT("tcDiscoveryArch"))}: ${esc(a.arch || tcT("notReported"))}</span><span>${esc(tcT("tcVersion"))}: ${esc(a.version || tcT("notReported"))}</span>${d.errors.has(a.id) ? `<span class="tc-discovery-error" role="status">${esc(tcT("tcDiscoveryActionFailed", { message: d.errors.get(a.id) }))}</span>` : ""}</div><div class="acts"><button class="btn primary sm" data-act="tc-discovery-claim" data-id="${esc(a.id)}" ${locked ? "disabled" : ""}>${esc(tcT("tcDiscoveryAdd"))}</button><button class="btn ghost sm" data-act="tc-discovery-ignore" data-id="${esc(a.id)}" title="${esc(tcT("tcDiscoveryIgnoreHint"))}" ${locked ? "disabled" : ""}>${esc(tcT("tcDiscoveryIgnore"))}</button></div></div>`;
  }).join("")}</section>`;
  });
}
async function refreshTerminalDiscovery(root = $("#terminal-center"), epoch = TC.epoch) {
  if (!root || !tcHere(root, epoch) || !TC.admin) return;
  const d = TC.discovery, request = { handled: new Set() };
  d.request = request; d.loading = !d.loaded; d.error = "";
  if (d.loading) paintTerminalDiscovery();
  const current = () => tcHere(root, epoch) && TC.admin && TC.discovery === d && d.request === request;
  try {
    const agents = await api("GET", "/discovery/agents");
    if (!current()) return;
    if (!Array.isArray(agents)) throw new Error(tcT("tcDiscoveryInvalid"));
    d.items = agents.filter(a => !request.handled.has(a.id));
    for (const id of d.errors.keys()) if (!d.items.some(a => a.id === id)) d.errors.delete(id);
  } catch (e) {
    if (!current()) return;
    if (e.status === 401 || e.status === 403) { tcClearDiscovery(); paintTerminalCenter(); return; }
    d.error = e.message;
  } finally {
    if (current()) { d.loaded = true; d.loading = false; d.request = null; paintTerminalDiscovery(); }
  }
}
async function tcDiscoveryAction(id, action) {
  const root = $("#terminal-center"), epoch = TC.epoch, d = TC.discovery;
  if (!root || !tcHere(root, epoch) || !TC.admin || d.pending.has(id) || !d.items.some(a => a.id === id)) return;
  const current = () => tcHere(root, epoch) && TC.admin && TC.discovery === d;
  d.pending.add(id); d.errors.delete(id); paintTerminalDiscovery();
  let added = false;
  try {
    if (!await terminalRequireAdmin() || !current()) return;
    await api("POST", `/discovery/agents/${enc(id)}/${action}`, {});
    if (!current()) return;
    d.request?.handled.add(id);
    d.items = d.items.filter(a => a.id !== id);
    toast(tcT(action === "claim" ? "tcDiscoveryAdded" : "tcDiscoveryIgnored"), "ok");
    added = action === "claim";
  } catch (e) {
    if (!current()) return;
    if (e.status === 401 || e.status === 403) { tcClearDiscovery(); paintTerminalCenter(); return; }
    d.errors.set(id, e.message);
  } finally {
    if (current()) {
      d.pending.delete(id);
      paintTerminalDiscovery();
      // The map draws the same handles, so a write that drops one has to repaint both halves.
      if (typeof paintTopology === "function") paintTopology();
    }
  }
  if (added) {
    if (TC.busy) await TC.busy;
    if (current()) await (typeof refreshDevicesView === "function" ? refreshDevicesView() : refreshTerminalCenter());
  }
}
// The advertised format list is long on some firmwares, so the row reports the ceiling and the
// gapless flag rather than transcribing the device description.
function tcNetworkCaps(row) {
  const caps = row.caps || row;
  const bits = [];
  const formats = (Array.isArray(caps?.formats) ? caps.formats : []).slice(0, 4).join(" / ");
  if (formats) bits.push(`<span>${esc(formats)}</span>`);
  if (caps?.max_rate) bits.push(`<span>${esc(tcT("tcNetworkMaxRate", { rate: I18n.number(caps.max_rate) }))}</span>`);
  if (caps?.gapless) bits.push(`<span>${esc(tcT("tcNetworkGapless"))}</span>`);
  return bits;
}
// Two speakers can share a name and still be different machines; the kind is what makes a failure
// message mean something, so it is said out loud rather than left to the order of the list.
function tcNetworkKindBadge(kind) {
  const key = kind === "airplay" ? "tcNetworkKindAirPlay" : kind === "dlna" ? "tcNetworkKindDLNA" : "";
  return key ? badge(tcT(key), "info") : "";
}
// What a speaker needs before it can play, said on its row rather than discovered when a play
// refuses: "已配对" is the fact an operator looks for, and "需要密码" is the reason a first attempt
// failed. A renderer has neither — it is driven with a URL — so an empty answer is the norm there.
function tcAirPlayBadges(r) {
  if (r.kind !== "airplay") return [];
  const bits = [];
  if (r.has_credential) bits.push(badge(tcT(r.credential_kind === "secret" ? "tcAirPlayPairedLegacy" : "tcAirPlayPaired"), "ok"));
  if (r.secured) bits.push(badge(tcT(r.has_password ? "tcAirPlayPasswordSet" : "tcAirPlayPasswordNeeded"), r.has_password ? "ok" : "warn"));
  if (r.compat) bits.push(badge(tcT("tcAirPlayCompatOn"), "info"));
  return bits;
}
// The pairing controls sit on the row because they belong to one speaker: a passcode is typed at the
// receiver and a PIN is read off it, so the device has to be named in the control. They are offered
// only where the receiver is the kind that demands them — an AirPlay 2 speaker needs its HomeKit
// credential, a legacy receiver with pw=1 needs its passcode — because a plain legacy speaker (an
// SR11-class RAOP box) has no pairing to make, and a button that can never succeed is a dead end.
// The unpair button is deliberately not gated: it stays on a row that still holds a stored
// credential or password so the operator can clear one.
function tcAirPlayActions(r, locked) {
  if (r.kind !== "airplay") return "";
  const id = esc(r.id);
  const credUi = r.airplay2 || r.secured;
  const pair = credUi ? `<button class="btn ghost sm" data-act="tc-airplay-pair" data-id="${id}" ${locked ? "disabled" : ""}>${esc(tcT(r.has_credential ? "tcAirPlayRepair" : "tcAirPlayPair"))}</button>` : "";
  const pass = credUi ? `<button class="btn ghost sm" data-act="tc-airplay-password" data-id="${id}" ${locked ? "disabled" : ""}>${esc(tcT("tcAirPlayPassword"))}</button>` : "";
  // One click flips the stored choice; the badge above says which side it landed on, so the
  // button keeps a single label instead of pretending to know the next state. A native
  // AirPlay 2 speaker has no legacy handshake to rescue, so the switch is not offered there —
  // unless it was already on, which the operator must be able to undo.
  const compatLocked = locked || (r.airplay2 && !r.compat);
  const compat = `<button class="btn ghost sm" data-act="tc-airplay-compat" data-id="${id}" title="${esc(tcT(compatLocked ? "tcAirPlayCompatNative" : "tcAirPlayCompatHint"))}" ${compatLocked ? "disabled" : ""}>${esc(tcT("tcAirPlayCompat"))}</button>`;
  const unpair = (r.has_credential || r.has_password)
    ? `<button class="btn ghost sm" data-act="tc-airplay-unpair" data-id="${id}" ${locked ? "disabled" : ""}>${esc(tcT("tcAirPlayUnpair"))}</button>`
    : "";
  return pair + pass + compat + unpair;
}
// A candidate is a device that answered a search and could not be written as an output. Its row has
// no switch to offer, so the reason is the whole of what the console can tell the operator.
const tcNetworkReasons = { no_playback_control: "tcNetworkReasonUndrivable", no_stream: "tcNetworkReasonNoStream" };
// Why this machine cannot drive a speaker, in the operator's words. A missing binary and a platform
// that has none are different fixes, so the code is mapped rather than the detail printed.
const tcAirPlayReasons = {
  platform_unsupported: "tcAirPlayReasonPlatform", sidecar_missing: "tcAirPlayReasonMissing",
  sidecar_too_old: "tcAirPlayReasonOld", sidecar_unusable: "tcAirPlayReasonUnusable",
  disabled: "tcAirPlayReasonDisabled"
};
// A renderer's row is addressed by its own node; a speaker is a device of the host node, so its
// row's node_id names the machine rather than the speaker. The stable id is the one that survives an
// address change, and it is what the AirPlay routes take.
const tcNetworkForgetID = (r) => r && r.kind === "airplay" ? r.id : r?.node_id;
function paintTerminalNetwork() {
  const el = $("#tc-network");
  if (!el) return;
  // Network outputs are switched on by an operator and paired with nobody, so the list is
  // admin-only like the rest of the device area. Map mode owns its own surfaces, and a server
  // without either discovery loop shows no card rather than an empty section about a feature
  // nobody deployed.
  if (!TC.admin || TC.tab !== "nodes" || !tcNetworkRuns(TC.network)) { if (tcFingerprint(el, "network", "")) el.innerHTML = ""; return; }
  if (typeof tpActive === "function" && tpActive()) { if (tcFingerprint(el, "network", "")) el.innerHTML = ""; return; }
  const d = TC.network;
  const status = d.error
    ? `<div class="banner warn"><span>${esc(tcT("tcNetworkLoadFailed", { message: d.error }))}</span><button class="btn ghost xs" data-act="tc-network-refresh" ${d.loading ? "disabled" : ""}>${esc(tcT("retry"))}</button></div>`
    : "";
  const info = (parts) => `<div class="tc-discovery-info">${parts.filter(Boolean).join("")}</div>`;
  const name = (value) => `<span>${esc(value || tcT("notReported"))}</span>`;
  const addr = (value) => `<span class="mono">${esc(value || tcT("notReported"))}</span>`;
  const note = (key) => d.errors.has(key) ? `<span class="tc-discovery-error" role="status">${esc(tcT("tcNetworkActionFailed", { message: d.errors.get(key) }))}</span>` : "";
  const devices = d.devices.map(r => {
    const key = tcNetworkForgetID(r);
    const locked = d.pending.has(key);
    // The switch is the same control, and the same API call, that an ALSA card's row uses: one
    // entry point decides what may be pushed to, whatever the transport is.
    const toggle = `<label class="switch sm" title="${esc(tcT("tcDevActivate"))}"><input type="checkbox" data-change="tc-dev-act" data-id="${esc(r.node_id)}" data-hw="${esc(r.hw)}" ${r.enabled ? "checked" : ""} ${locked || !r.registered ? "disabled" : ""} aria-label="${esc(tcT("tcDevActivate"))} ${esc(r.name || r.node_id)}"><span class="track"></span></label>`;
    return `<div class="tc-discovery-row">${info([name(r.name), tcNetworkKindBadge(r.kind), addr(r.address), statusBadge(r.online ? "online" : "offline"), ...tcNetworkCaps(r), ...tcAirPlayBadges(r), note(key)])}<div class="acts">${toggle}${tcAirPlayActions(r, locked)}<button class="btn ghost sm" data-act="tc-network-forget" data-id="${esc(key)}" data-kind="${esc(r.kind)}" title="${esc(tcT("tcNetworkForgetHint"))}" ${locked ? "disabled" : ""}>${esc(tcT("tcNetworkForget"))}</button></div></div>`;
  }).join("");
  const candidates = d.candidates.map(c => {
    const locked = d.pending.has(c.id);
    const reason = tcNetworkReasons[c.reason] ? `<span class="tc-discovery-error">${esc(tcT(tcNetworkReasons[c.reason]))}</span>` : "";
    return `<div class="tc-discovery-row">${info([name(c.name), tcNetworkKindBadge(c.kind), addr(c.address), ...tcNetworkCaps(c), reason, note(c.id)])}<div class="acts"><button class="btn ghost sm" data-act="tc-network-ignore" data-id="${esc(c.id)}" data-kind="${esc(c.kind)}" title="${esc(tcT("tcNetworkIgnoreHint"))}" ${locked ? "disabled" : ""}>${esc(tcT("tcNetworkIgnore"))}</button></div></div>`;
  }).join("");
  const busy = d.searching || d.loading;
  const body = devices + candidates;
  // An unusable sidecar is not an empty room: the browse found speakers this server cannot feed, and
  // the only honest card says which of the two it is.
  const blocked = d.airplay && d.airplayReason && tcAirPlayReasons[d.airplayReason]
    ? `<p class="hint">${esc(tcT(tcAirPlayReasons[d.airplayReason]))}${d.airplayDetail ? ` <span class="tc-airplay-detail mono">${esc(d.airplayDetail)}</span>` : ""}</p>`
    : "";
  if (!body && !status && !busy && !blocked) { if (tcFingerprint(el, "network", "")) { el.innerHTML = ""; el.dataset.switches = ""; } return; }
  const title = d.candidates.length
    ? tcT("tcNetworkFound", { count: I18n.number(d.candidates.length) })
    : tcT("tcNetworkTitle");
  // One button for one card: the card merges two transports, and an operator who switched a speaker
  // on thirty seconds ago wants the answer now rather than at the next scheduled pass.
  const search = (d.dlna || d.airplay) ? `<button class="btn ghost sm" data-act="tc-network-search" ${busy ? "disabled" : ""}>${icon("refresh", 14)} ${esc(d.searching ? tcT("tcNetworkSearching") : tcT("tcNetworkSearch"))}</button>` : "";
  const stream = d.stream ? `<p class="hint">${esc(tcT("tcNetworkStream", { address: d.stream }))}</p>` : "";
  // The activation switch is the one control here an operator moves and a poll answers
  // seconds later. A repaint may restyle the card, but a checkbox the operator already
  // flipped keeps its live value until the server answer actually moves the stored row.
  const switches = tcSwitchSnapshot(el);
  const rendered = el.dataset.switches || "";
  const signature = [tcT("tcNetworkTitle"), tcT("tcNetworkFound"), d.error, d.loading, d.searching,
    d.devices, d.candidates, d.stream, d.dlna, d.airplay, d.airplayReason, d.airplayDetail, [...d.pending], [...d.errors]];
  tcRepaint(el, "network", signature, () => {
    el.innerHTML = `<section class="card tc-discovery tc-network"><div class="tc-network-head"><h3>${esc(title)}</h3>${search}</div>${status}${busy && !body ? `<p class="hint">${esc(tcT("tcNetworkLoading"))}</p>` : ""}${blocked}${body}${stream}</section>`;
    el.dataset.switches = JSON.stringify(tcSwitchSnapshot(el));
  });
  if (tcKeepTouchedSwitches(el, switches, rendered)) el.dataset.switches = JSON.stringify(tcSwitchSnapshot(el));
}
function tcSwitchSnapshot(el) {
  const out = {};
  const inputs = typeof el.querySelectorAll === "function" ? el.querySelectorAll('[data-change="tc-dev-act"]') : [];
  for (const input of Array.prototype.slice.call(inputs)) out[(input.dataset.id || "") + "\\u0000" + (input.dataset.hw || "")] = !!input.checked;
  return out;
}
// True when a hand-flipped switch was restored, so the caller can record the live
// values as the new painted baseline.
function tcKeepTouchedSwitches(el, before, rendered) {
  let prev;
  try { prev = rendered ? JSON.parse(rendered) : {}; } catch (e) { return false; }
  if (!prev || typeof prev !== "object") return false;
  let restored = false;
  const inputs = typeof el.querySelectorAll === "function" ? el.querySelectorAll('[data-change="tc-dev-act"]') : [];
  for (const input of Array.prototype.slice.call(inputs)) {
    const key = (input.dataset.id || "") + "\\u0000" + (input.dataset.hw || "");
    // The operator moved away from the last painted value and this frame still paints the
    // old one, so the write has not landed yet: keep the hand's choice, not the stale row.
    if (key in before && key in prev && before[key] !== prev[key] && !!input.checked === prev[key]) {
      input.checked = before[key];
      restored = true;
    }
  }
  return restored;
}
function applyTerminalNetwork(d, value) {
  d.dlna = value?.dlna === true;
  d.airplay = value?.airplay === true;
  d.devices = Array.isArray(value?.devices) ? value.devices : [];
  d.candidates = Array.isArray(value?.candidates) ? value.candidates : [];
  d.stream = value?.stream_addr || "";
  d.airplayReason = value?.airplay_reason || "";
  d.airplayDetail = value?.airplay_detail || "";
  d.airplayVersion = value?.airplay_version || "";
  for (const key of Array.from(d.errors.keys())) {
    if (!d.candidates.some(c => c.id === key) && !d.devices.some(r => r.id === key || r.node_id === key)) d.errors.delete(key);
  }
}
async function refreshTerminalNetwork(root = $("#terminal-center"), epoch = TC.epoch) {
  if (!root || !tcHere(root, epoch) || !TC.admin) return;
  const d = TC.network;
  d.loading = !d.loaded; d.error = "";
  if (d.loading) paintTerminalNetwork();
  try {
    const value = await api("GET", "/devices/network");
    if (!tcHere(root, epoch) || TC.network !== d) return;
    applyTerminalNetwork(d, value);
  } catch (e) {
    if (!tcHere(root, epoch) || TC.network !== d) return;
    if (e.status === 401 || e.status === 403) { tcClearDiscovery(); paintTerminalCenter(); return; }
    d.error = e.message;
  } finally {
    if (tcHere(root, epoch) && TC.network === d) { d.loaded = true; d.loading = false; paintTerminalNetwork(); }
  }
}
// The search is a real M-ROUND rather than a cache read, so it takes seconds. Its own answer covers
// one transport only, so the card is repainted from the merged list once it lands.
async function searchTerminalNetwork() {
  const root = $("#terminal-center"), epoch = TC.epoch, d = TC.network;
  if (!root || !tcHere(root, epoch) || !TC.admin || d.searching) return;
  d.searching = true; d.error = ""; paintTerminalNetwork();
  try {
    if (!await terminalRequireAdmin() || !tcHere(root, epoch) || TC.network !== d) return;
    // Both passes, because the card is one list: a speaker that woke up and a renderer that was
    // just plugged in should both answer the one button the operator pressed.
    if (d.dlna) await api("POST", "/dlna/search", {});
    if (!tcHere(root, epoch) || TC.network !== d) return;
    if (d.airplay) await api("POST", "/airplay/search", {});
    if (!tcHere(root, epoch) || TC.network !== d) return;
    await refreshTerminalNetwork(root, epoch);
  } catch (e) {
    if (!tcHere(root, epoch) || TC.network !== d) return;
    if (e.status === 401 || e.status === 403) { tcClearDiscovery(); paintTerminalCenter(); return; }
    d.error = e.message;
  } finally {
    if (tcHere(root, epoch) && TC.network === d) { d.searching = false; paintTerminalNetwork(); }
  }
}
// A pairing is a conversation with a process on the server: it prints a prompt, the operator reads a
// PIN at the speaker, types it here, and the job ends with a credential stored or a reason given.
// That is minutes, not a request, so the modal polls and the job outlives the tab being closed.
let tcPairing = null;
function tcPairStop() {
  if (tcPairing?.timer) clearInterval(tcPairing.timer);
  tcPairing = null;
}
function tcPairBody(id, snap, error) {
  const lines = Array.isArray(snap?.lines) ? snap.lines.slice(-12) : [];
  const running = snap?.state === "running";
  const log = lines.length
    ? `<pre class="tc-pair-log mono">${lines.map(l => esc(l)).join("\n")}</pre>`
    : "";
  const state = error
    ? `<p class="tc-discovery-error">${esc(error)}</p>`
    : snap
      ? `<p class="hint">${esc(snap.detail || tcT(running ? "tcAirPlayPairWaiting" : snap.state === "done" ? "tcAirPlayPairDone" : "tcAirPlayPairFailed"))}</p>`
      : `<p class="hint">${esc(tcT("tcAirPlayPairStarting"))}</p>`;
  const pin = running
    ? `<div class="field"><label>${esc(tcT("tcAirPlayPinLabel"))}</label><input class="inp mono tc-pair-pin" inputmode="numeric" autocomplete="off" placeholder="${esc(tcT("tcAirPlayPinHint"))}"></div>`
    : "";
  return `<div class="tc-pair">${state}${pin}${log}</div>`;
}
function tcPairFoot(id) {
  const close = `<button class="btn ghost" data-act="modal-close">${esc(tcT("close"))}</button>`;
  if (tcPairing?.state !== "running") return close;
  // Cancelling is offered while the job runs, and closing the modal is not: the process keeps
  // waiting for a PIN either way, and a tab that only closed leaves it there.
  return `${close}<button class="btn ghost" data-act="tc-airplay-cancel" data-id="${esc(id)}">${esc(tcT("tcAirPlayPairCancel"))}</button><button class="btn primary" data-act="tc-airplay-pin" data-id="${esc(id)}">${esc(tcT("tcAirPlayPinSend"))}</button>`;
}
function tcPairPaint(id, snap, error) {
  if (!tcPairing || tcPairing.id !== id) return;
  tcPairing.state = snap?.state || tcPairing.state;
  setModalBody(tcPairBody(id, snap, error));
  setModalFoot(tcPairFoot(id));
  const input = $(".tc-pair-pin");
  if (input && !tcPairing.touched && tcPairing.state === "running") { input.focus(); tcPairing.touched = true; }
}
async function tcAirPlayPair(id) {
  const row = tcNetworkRow(id);
  const title = tcT("tcAirPlayPairTitle", { name: row?.name || shortId(id) });
  tcPairStop();
  tcPairing = { id, timer: null, state: "running" };
  openModal(title, tcPairBody(id, null, ""), `<button class="btn ghost" data-act="modal-close">${esc(tcT("close"))}</button>`, {
    narrow: true, onClose: tcPairStop
  });
  try {
    const snap = await api("POST", `/airplay/devices/${enc(id)}/pair`, {});
    if (!tcPairing || tcPairing.id !== id) return;
    tcPairPaint(id, snap, "");
    // F9: the two second probe idles while the tab is hidden, the same rule the poll
    // manager applies; the first check below runs at once, and pairing state is
    // re-read on the first visible tick when the user comes back.
    tcPairing.timer = setInterval(() => { if (document.hidden) return; tcPairPoll(id); }, 2000);
    await tcPairPoll(id);
  } catch (e) {
    if (!tcPairing || tcPairing.id !== id) return;
    tcPairing.state = "failed";
    tcPairPaint(id, null, e.message);
  }
}
async function tcPairPoll(id) {
  if (!tcPairing || tcPairing.id !== id) return;
  let value;
  try {
    value = await api("GET", `/airplay/devices/${enc(id)}/pair`);
  } catch (e) {
    if (tcPairing && tcPairing.id === id) tcPairPaint(id, null, e.message);
    return;
  }
  if (!tcPairing || tcPairing.id !== id) return;
  const snap = value?.job;
  tcPairPaint(id, snap, "");
  if (snap && snap.state !== "running") {
    tcPairStop();
    if (snap.state === "done") toast(tcT("tcAirPlayPairDone"), "ok");
    await refreshTerminalNetwork();
    if (typeof refreshDevicesView === "function") await refreshDevicesView();
  }
}
async function tcAirPlaySendPIN(id) {
  const input = $(".tc-pair-pin");
  const pin = String(input?.value || "").trim();
  if (!pin) { toast(tcT("tcAirPlayPinRequired"), "warn"); return; }
  try {
    const snap = await api("POST", `/airplay/devices/${enc(id)}/pair/pin`, { pin });
    if (!tcPairing || tcPairing.id !== id) return;
    input.value = "";
    tcPairPaint(id, snap, "");
  } catch (e) {
    if (tcPairing && tcPairing.id === id) tcPairPaint(id, null, e.message);
  }
}
async function tcAirPlayCancelPair(id) {
  try { await api("POST", `/airplay/devices/${enc(id)}/pair/cancel`, {}); } catch (e) { /* the job may already be over */ }
  tcPairStop();
  closeModal();
  toast(tcT("tcAirPlayPairCancelled"), "ok");
}
// The passcode belongs to the receiver and this server only ever sends it back, so the box starts
// empty by design: a console that shows a stored secret is a secret in a response body.
async function tcAirPlayPassword(id) {
  const row = tcNetworkRow(id);
  openModal(tcT("tcAirPlayPasswordTitle", { name: row?.name || shortId(id) }), `
    <div class="field"><label>${esc(tcT("tcAirPlayPasswordLabel"))}</label>
    <input class="inp tc-ap-pass" type="password" autocomplete="off" placeholder="${esc(tcT("tcAirPlayPasswordHint"))}"></div>
    <p class="hint">${esc(tcT("tcAirPlayPasswordHelp"))}</p>`, `
    <button class="btn ghost" data-act="modal-close">${esc(tcT("close"))}</button>
    <button class="btn primary" data-act="tc-airplay-password-save" data-id="${esc(id)}">${esc(appT("m858"))}</button>`, { narrow: true });
}
async function tcAirPlaySavePassword(id) {
  const input = $(".tc-ap-pass");
  const password = String(input?.value || "");
  try {
    await api("POST", `/airplay/devices/${enc(id)}/password`, { password });
    closeModal();
    toast(password.trim() ? tcT("tcAirPlayPasswordSaved") : tcT("tcAirPlayPasswordCleared"), "ok");
    await refreshTerminalNetwork();
  } catch (e) {
    toast(e.message, "err");
  }
}
// Compatibility mode is flipped from the row because it answers one speaker's firmware, and it
// reads back through the list refresh rather than an optimistic write: the badge is the server's
// answer about the stored row, and the next play is built from that row too.
async function tcAirPlayCompat(id) {
  const row = tcNetworkRow(id);
  const enable = !row?.compat;
  try {
    await api("POST", `/airplay/devices/${enc(id)}/compat`, { enabled: enable });
    toast(enable ? tcT("tcAirPlayCompatEnabled") : tcT("tcAirPlayCompatDisabled"), "ok");
    await refreshTerminalNetwork();
  } catch (e) {
    toast(e.message, "err");
  }
}
async function tcAirPlayUnpair(id) {
  const row = tcNetworkRow(id);
  const ok = await confirmDlg({
    title: tcT("tcAirPlayUnpairTitle"),
    message: tcT("tcAirPlayUnpairMsg", { name: row?.name || shortId(id) }),
    okText: tcT("tcAirPlayUnpair")
  });
  if (!ok) return;
  try {
    // Both secrets go: a stored pairing and a stored passcode are the two things a receiver may
    // have been changed to reject, and clearing one while the other stays would leave a session
    // that fails for a reason nobody can see.
    await api("DELETE", `/airplay/devices/${enc(id)}/credential`);
    await api("POST", `/airplay/devices/${enc(id)}/password`, { password: "" });
    toast(tcT("tcAirPlayUnpaired"), "ok");
    await refreshTerminalNetwork();
    if (typeof refreshDevicesView === "function") await refreshDevicesView();
  } catch (e) {
    toast(e.message, "err");
  }
}
async function tcNetworkAction(row, action) {
  const root = $("#terminal-center"), epoch = TC.epoch, d = TC.network;
  const forget = action === "forget";
  const id = forget ? tcNetworkForgetID(row) : row?.id;
  if (!root || !tcHere(root, epoch) || !TC.admin || !id || d.pending.has(id)) return;
  const current = () => tcHere(root, epoch) && TC.admin && TC.network === d;
  const route = row.kind === "airplay" ? "/airplay" : "/dlna";
  d.pending.add(id); d.errors.delete(id); paintTerminalNetwork();
  let needsNodes = false;
  try {
    if (!await terminalRequireAdmin() || !current()) return;
    if (forget) await api("DELETE", `${route}/devices/${enc(id)}`);
    else await api("POST", `${route}/devices/${enc(id)}/ignore`, {});
    if (!current()) return;
    if (action === "ignore") {
      d.candidates = d.candidates.filter(c => c.id !== id);
      toast(tcT("tcNetworkIgnored"), "ok");
    } else {
      // Drop the one row that was removed. A speaker shares its node_id with every other output of
      // the host, so only the stable id can tell them apart.
      d.devices = d.devices.filter(r => tcNetworkForgetID(r) !== id);
      toast(tcT("tcNetworkForgotten"), "ok");
      needsNodes = true;
    }
  } catch (e) {
    if (!current()) return;
    if (e.status === 401 || e.status === 403) { tcClearDiscovery(); paintTerminalCenter(); return; }
    d.errors.set(id, e.message);
  } finally {
    if (current()) { d.pending.delete(id); paintTerminalNetwork(); }
  }
  if (needsNodes) {
    if (TC.busy) await TC.busy;
    if (current()) await (typeof refreshDevicesView === "function" ? refreshDevicesView() : refreshTerminalCenter());
  }
}
// Both halves of the card address the same rows, so an action looks a row up across them rather
// than being told which list a click came from.
function tcNetworkRow(id) {
  const d = TC.network;
  return d.devices.concat(d.candidates).find(r => r.node_id === id || r.id === id);
}
async function refreshTerminalCenter(aggregate) {
  const root = $("#terminal-center"), epoch = TC.epoch;
  if (!root || !tcHere(root, epoch)) return;
  if (TC.busy) return TC.busy;
  const work = (async () => {
    const access = TC.discovery;
    let discoveryWork, networkWork;
    TC.aggregated = false;
    const session = readSession().then(value => {
      if (tcHere(root, epoch) && TC.discovery === access) {
        TC.admin = value?.authenticated === true;
        // The map reads discovery on its own slow clock instead of once per repaint.
        if (TC.admin) {
          if (!aggregate) {
            discoveryWork = refreshTerminalDiscovery(root, epoch);
            networkWork = refreshTerminalNetwork(root, epoch);
          }
        } else tcClearDiscovery();
      }
      return value;
    }, error => {
      if (tcHere(root, epoch) && TC.discovery === access) tcClearDiscovery();
      throw error;
    });
    const nodesRead = aggregate && typeof tpNodesRead === "function" ? tpNodesRead(root, epoch) : readNodes();
    const responses = await Promise.allSettled([nodesRead, api("GET", "/jobs"), api("GET", "/rollouts"), readLicense(), session, api("GET", "/update/fleet")]);
    if (!tcHere(root, epoch)) return;
    TC.errors = [];
    if (responses[4].status === "rejected") TC.errors.push({ key: "tcSessionUnavailable" });
    if (responses[0].status === "rejected") {
      TC.loading = false; TC.errors.push({ key: "tcNodesRefreshFailed", params: { message: responses[0].reason.message } }); paintTerminalCenter(); await Promise.allSettled([discoveryWork, networkWork]); return;
    }
    S.nodes = responses[0].value || [];
    for (const id of S.sel) if (id === "local" || !S.nodes.some(n => n.node_id === id && !n.local)) S.sel.delete(id);
    for (const [i, key, nameKey] of [[1, "jobs", "jobType"], [2, "rollouts", "rolloutRecords"]]) {
      if (responses[i].status === "fulfilled") S[key] = responses[i].value || [];
      else TC.errors.push({ key: "tcRecordsRefreshFailed", params: { get name() { return tcT(nameKey); }, message: responses[i].reason.message } });
    }
    S.license = responses[3].status === "fulfilled" ? responses[3].value : null;
    TC.fleetError = responses[5].status === "rejected" ? responses[5].reason.message : "";
    S.upd.fleet = responses[5].status === "fulfilled" ? responses[5].value : null;
    let cursor = 0;
    const results = [];
    // The aggregate already carried each terminal's outputs; re-reading them per node would undo
    // the point of the single request.
    const deviceRead = id => (TC.aggregated ? Promise.resolve({ devices: S.nodeDevs[id] }) : api("GET", `/nodes/${enc(id)}/devices`));
    await Promise.all([discoveryWork, networkWork, ...Array.from({ length: Math.min(4, S.nodes.length) }, async () => {
      while (cursor < S.nodes.length && tcHere(root, epoch)) {
        const n = S.nodes[cursor++], id = n.node_id;
        const values = n.local ? await Promise.allSettled([
          Promise.resolve([]), Promise.resolve([]), Promise.resolve(null),
          deviceRead(id)
        ]) : await Promise.allSettled([
          api("GET", `/nodes/${enc(id)}/apps`), api("GET", `/nodes/${enc(id)}/commands`),
          n.status === "online" && TC.admin ? api("GET", `/nodes/${enc(id)}/local/api/status`) : Promise.resolve(null),
          deviceRead(id)
        ]);
        results.push({ id, values });
      }
    })]);
    if (!tcHere(root, epoch)) return;
    const previousCommands = TC.commands;
    TC.commands = []; TC.nodeErrors = {};
    for (const { id, values } of results) {
      const [apps, commands, live, devs] = values;
      if (apps.status === "fulfilled") S.nodeApps[id] = Array.isArray(apps.value) ? apps.value : apps.value?.apps || [];
      else { S.nodeApps[id] = null; TC.nodeErrors[id] = "tcAppsReadFailed"; }
      S.nodeSvc[id] = live.status === "fulfilled" && Array.isArray(live.value?.services) ? live.value.services : null;
      S.nodeDevs[id] = devs.status === "fulfilled" && Array.isArray(devs.value?.devices) ? devs.value.devices : null;
      if (commands.status === "fulfilled") TC.commands.push(...(commands.value || []));
      else {
        TC.commands.push(...previousCommands.filter(c => c.node_id === id));
        TC.errors.push({ key: "tcCommandsRefreshFailed", params: { name: tcNodeName(id) } });
      }
    }
    TC.loading = false;
    paintTerminalCenter();
  })();
  TC.busy = work;
  try { await work; } finally { if (TC.busy === work) TC.busy = null; }
}
function paintTerminalCenter() {
  if (!$("#terminal-center")) return;
  const access = $("#tc-access"), errors = $("#tc-errors");
  if (access) access.innerHTML = TC.admin ? "" : `<div class="tc-readonly"><span>${icon("lock", 14)} ${esc(tcT("tcReadOnly"))}</span><button class="btn ghost xs" data-act="tc-login">${esc(tcT("tcLoginSettings"))}</button></div>`;
  if (errors) errors.innerHTML = TC.errors.length ? `<div class="banner warn"><div>${TC.errors.map(e => esc(tcT(e.key, e.params))).join("<br>")}</div><button class="btn ghost xs" data-act="refresh-view">${esc(tcT("reload"))}</button></div>` : "";
  paintTerminalDiscovery();
  paintTerminalNetwork();
  if (TC.tab === "nodes") paintNodes(); else { paintTerminalFilters(); paintTerminalTasks(); }
  if (typeof paintTopology === "function") paintTopology();
}
function startTerminalTaskPolling() {
  stopPoll("view:tasks");
  if (S.view === "devices" && TC.tab === "tasks") poll("view:tasks", refreshTerminalTaskRecords, 4000, true);
}
async function refreshTerminalTaskRecords() {
  if (TC.taskBusy || TC.busy || !tcActive() || TC.tab !== "tasks") return;
  const epoch = TC.epoch;
  TC.taskBusy = true;
  try {
    const ids = S.nodes.filter(n => !n.local).map(n => n.node_id);
    const results = await Promise.allSettled([
      api("GET", "/jobs"), api("GET", "/rollouts"), api("GET", "/update/fleet"),
      ...ids.map(id => api("GET", `/nodes/${enc(id)}/commands`))
    ]);
    if (epoch !== TC.epoch || !tcActive() || TC.tab !== "tasks") return;
    if (results[0].status === "fulfilled") S.jobs = results[0].value || [];
    if (results[1].status === "fulfilled") S.rollouts = results[1].value || [];
    if (results[2].status === "fulfilled") S.upd.fleet = results[2].value;
    ids.forEach((id, i) => {
      if (results[i + 3].status === "fulfilled") TC.commands = TC.commands.filter(c => c.node_id !== id).concat(results[i + 3].value || []);
    });
    paintTerminalTasks();
  } finally { TC.taskBusy = false; }
}
function setTerminalTab(tab) {
  if (!["nodes", "tasks"].includes(tab)) return;
  TC.tab = tab;
  startTerminalTaskPolling();
  const workspace = $("#tc-workspace");
  if (!workspace) { setView("devices"); return; }
  workspace.innerHTML = tcWorkspace();
  $$("[data-act=tc-tab]").forEach(el => { el.classList.toggle("active", el.dataset.tab === tab); el.setAttribute("aria-pressed", String(el.dataset.tab === tab)); });
  paintTerminalCenter();
}
function showTerminalTasks(id = "") {
  closeModal(); closeDrawer(); TC.taskNode = id; TC.page = 1;
  if (!tcActive()) { TC.tab = "tasks"; setView("devices"); }
  else setTerminalTab("tasks");
  return refreshTerminalCenter();
}
function paintTerminalSearch() { TC.page = 1; if (TC.tab === "tasks") paintTerminalTasks(); else { paintBulkBar(); paintNodeTable(); } if (typeof paintTopology === "function") paintTopology(); }
function tcNodeName(id) { const n = S.nodes.find(n => n.node_id === id); return n?.alias || shortId(id); }
function tcFleetNode(n) { return S.upd.fleet?.nodes?.find(x => x.node_id === n.node_id); }
function tcTargetVersion() { return S.upd.fleet?.target || ""; }
function tcOutdated(n) { const target = tcTargetVersion(); return !n.local && !!(target && n.agent_version && n.agent_version !== target); }
function tcFlavorLabel(n) { return tcT(n.build_flavor === "audio" ? "tcFlavorAudio" : "tcFlavorManagement"); }
function tcUpgradeBlocked(n) { return !TC.admin || n.status !== "online" || n.authorized === false || (n.playing && n.play_protect); }
function tcUpgradeButton(n, cls = "primary sm") {
  if (!tcOutdated(n)) return "";
  const reason = !TC.admin ? tcT("tcReadOnly") : n.status !== "online" ? tcT("tcNodeNotOnline") : n.authorized === false ? tcT("unauthorized") : n.playing && n.play_protect ? tcT("tcUpgradePlaying") : "";
  return `<button class="btn ${cls}" data-act="node-upgrade" data-id="${esc(n.node_id)}" ${tcUpgradeBlocked(n) ? "disabled" : ""} title="${esc(reason)}">${icon("refresh", 13)} ${esc(tcT("tcUpgrade"))}</button>`;
}
function filteredNodes() {
  let nodes = S.nodes.filter(n => S.nodeFilter === "all" || (S.nodeFilter === "playing" ? n.status === "online" && n.playing : n.status === S.nodeFilter));
  nodes = nodes.filter(n => hit(n.alias, n.node_id, n.group, n.ip, n.arch, n.distro, ...(S.nodeApps[n.node_id] || []).map(a => a.app_id)));
  const { key, dir } = S.nodeSort;
  const local = nodes.filter(n => n.local);
  const rest = nodes.filter(n => !n.local).sort((a, b) => String(a[key] ?? "").localeCompare(String(b[key] ?? ""), "zh", { numeric: true }) * dir);
  return [...local, ...rest];
}
// Offline terminals hold no output, so the working list stays with the machines that can actually
// play; the 离线 chip remains the deliberate way to reach them for rename, upgrade or removal, and
// the topology tray keeps listing them through filteredNodes.
function listNodes() {
  const nodes = filteredNodes();
  return S.nodeFilter === "all" ? nodes.filter(n => n.local || n.status !== "offline") : nodes;
}
function paintNodes() { paintNodeChips(); paintBulkBar(); paintNodeTable(); }
function paintNodeChips() {
  const el = $("#nd-chips"); if (!el) return;
  // The 全部 count is the size of the working list, so it leaves out the offline machines listNodes() hides.
  const counts = { all: S.nodes.filter(n => n.local || n.status !== "offline").length, online: S.nodes.filter(n => n.status === "online").length, offline: S.nodes.filter(n => n.status === "offline").length, playing: S.nodes.filter(n => n.status === "online" && n.playing).length };
  el.innerHTML = ["all", "online", "offline", "playing"].map(f => `<button class="chip ${S.nodeFilter === f ? "active" : ""}" data-act="nd-filter" data-f="${f}" aria-pressed="${S.nodeFilter === f}">${esc(tcT(f))}<span class="cnt">${esc(I18n.number(counts[f]))}</span></button>`).join("");
  const seats = $("#tc-seats");
  if (seats) {
    // V11: one read-only line — seats in use, plus the expiry when the license carries one.
    // Non-admins cannot read /license at all, so their line stays the same unread notice as before.
    const license = S.license;
    if (!license) seats.textContent = tcT("tcLicenseUnread");
    else {
      const expiresAt = Number(license.expires_at) || 0;
      seats.textContent = tcT("tcSeats", { count: I18n.number(S.nodes.filter(n => n.authorized && !n.local).length), seats: I18n.number(license.effective_seats ?? license.seats ?? license.builtin_seats ?? 3) })
        + (license.status === "activated" && expiresAt ? tcT("tcSeatsExpires", { date: tcTime(expiresAt) }) : "");
    }
  }
}
function paintBulkBar() {
  const el = $("#nd-bulk"); if (!el) return;
  if (!S.sel.size) { el.innerHTML = ""; return; }
  const visible = listNodes().filter(n => S.sel.has(n.node_id)).length;
  const upgradable = S.nodes.filter(n => !n.local && S.sel.has(n.node_id) && tcOutdated(n) && n.status === "online" && n.authorized !== false).length;
  el.innerHTML = `<div class="bulk-bar tc-bulk"><span class="b-cnt">${esc(tcT(visible < S.sel.size ? "tcSelectedHidden" : "tcSelected", { count: I18n.number(S.sel.size), hidden: I18n.number(S.sel.size - visible) }))}</span>
    ${upgradable ? `<button class="btn primary xs" data-act="node-upgrade-selected">${icon("refresh", 13)} ${esc(tcT("tcUpgradeSelected"))}</button>` : ""}
    <button class="btn ${upgradable ? "ghost" : "primary"} xs" data-act="tc-install">${icon("download", 13)} ${esc(tcT("installUpdateServices"))}</button>
    <details class="tc-more"><summary>${esc(tcT("tcMore"))}</summary><div><button class="btn ghost xs" data-act="bulk-auth">${esc(tcT("tcBulkAuth"))}</button><button class="btn ghost xs" data-act="bulk-revoke">${esc(tcT("tcBulkRevoke"))}</button><button class="btn ghost danger xs" data-act="bulk-delete">${esc(tcT("tcBulkDelete"))}</button></div></details>
    <span class="spacer"></span><button class="btn xs ghost" data-act="nd-clear-sel">${esc(tcT("tcClearSelection"))}</button></div>`;
}
function tcServiceSummary(n) {
  if (n.local) return `<div>${esc(tcT("tcLocalPlayback"))}</div><div class="sub">${esc(tcT("tcLocalNote"))}</div>`;
  const live = S.nodeSvc[n.node_id], apps = S.nodeApps[n.node_id];
  if (n.status === "online" && Array.isArray(live)) {
    const installed = live.filter(s => s.installed);
    return `<div>${esc(installed.length ? installed.map(s => s.name).join(" / ") : tcT("tcNoServices"))}</div><div class="sub">${esc(tcT("tcServiceCounts", { installed: I18n.number(installed.length), running: I18n.number(installed.filter(s => s.running).length) }))}</div>`;
  }
  const status = tcT(n.status !== "online" ? "tcNodeNotOnline" : TC.nodeErrors[n.node_id] || (TC.admin ? "tcLiveNotLoaded" : "tcLiveLogin"));
  return `<div>${esc(apps?.length ? apps.map(a => a.app_id).join(" / ") : tcT("tcInstallUnknown"))}</div><div class="sub">${esc(apps?.length ? tcT("tcHistoryStatus", { status }) : status)}</div>`;
}
function tcNodeIndicator(n) {
  const fleet = S.upd.fleet?.nodes?.find(x => x.node_id === n.node_id);
  const latest = terminalTaskRecords().filter(t => t.nodes.includes(n.node_id) && t.kind !== "rollout")[0];
  if (latest?.group === "failed") return badge(tcT("tcLatestFailed"), "err");
  if (fleet && !["converged", "unsupported"].includes(fleet.state)) return fleetStateBadge(fleet.state) + fleetStageBadge(fleet.stage);
  if (latest && ["pending", "active", "waiting", "attention"].includes(latest.group)) return badge(latest.label, "info");
  return `<span class="sub">${esc(tcT(TC.errors.length ? "tcTasksNotSynced" : TC.fleetError ? "tcAgentNotLoaded" : "tcNoPending"))}</span>`;
}
/* zat_tls_mode is the transport the terminal's last HELLO completed over, so it keeps
   describing the terminal after the socket is gone. An empty value means the agent has
   never reported one, which is the pre-TLS build rather than a downgrade. */
function tcTransportBadge(n) {
  if (n.local) return "";
  const state = { tls: ["tcTransportTLS", "ok"], plain: ["tcTransportPlain", "warn"], unsupported: ["tcTransportLegacy", "muted"] }[n.zat_tls_mode];
  return state ? badge(tcT(state[0]), state[1]) : "";
}
function nodeRow(n) {
  const id = n.node_id;
  return `<tr class="${S.sel.has(id) ? "selected" : ""}"><td>${n.local ? icon("server", 14) : `<label class="check"><input type="checkbox" data-change="node-sel" data-id="${esc(id)}" aria-label="${esc(tcT("tcSelectNode", { name: n.alias || id }))}" ${S.sel.has(id) ? "checked" : ""}><span class="box"></span></label>`}</td>
    <td><button class="tc-name" data-act="node-open" data-id="${esc(id)}">${esc(n.local ? tcHostAlias(n) : n.alias || shortId(id))}</button><div class="sub mono">${esc(n.ip || (n.local ? "127.0.0.1" : tcT("tcIPNotReported")))}</div>${n.local ? "" : `<div class="sub">${esc(tcT("tcLastHeartbeat"))} · ${esc(n.last_seen ? tcAgo(n.last_seen) : tcT("notReported"))}</div>`}<div class="sub">${esc([n.distro, n.arch].filter(Boolean).join(" · "))}</div><button class="tc-dev-toggle" data-act="tc-dev-expand" data-id="${esc(id)}" aria-expanded="${TC.expanded.has(id)}">${icon("chevR", 12)} ${esc(tcT("tcPlayDevices"))}${Array.isArray(S.nodeDevs[id]) ? " · " + I18n.number(S.nodeDevs[id].length) : ""}</button></td>
    <td>${statusBadge(n.status)}<div class="sub">${n.status === "online" ? n.playing ? esc(tcT("playing")) + (n.active_proto ? " · " + esc(n.active_proto) : "") : esc(tcT("tcIdle")) : esc(tcT("tcPlaybackUnknown"))}</div>${tcTransportBadge(n) ? `<div class="sub tc-transport" title="${esc(tcT("tcTransportNote"))}">${tcTransportBadge(n)}</div>` : ""}</td>
    <td><div class="mono">${esc(n.local ? tcT("tcLocalPlayback") : n.agent_version || tcT("unknown"))}</div>${n.local ? "" : tcOutdated(n) ? `<div class="sub">→ ${esc(tcTargetVersion())}</div>` : `<div class="sub">${esc(tcT("tcUpToDate"))}</div>`}${n.local ? "" : `<div class="sub">${esc(tcFlavorLabel(n))}</div>`}</td>
    <td class="tc-service-cell">${tcServiceSummary(n)}</td><td>${tcNodeIndicator(n)}<div class="sub">${esc(n.local ? tcT("tcLocalPlayback") : tcT(n.authorized ? "authorized" : "unauthorized"))}</div></td>
    <td><div class="acts">${n.local ? "" : tcUpgradeButton(n, "xs") + `<button class="btn ghost xs" data-act="tc-install" data-id="${esc(id)}">${esc(tcT("installUpdate"))}</button>`}<button class="btn ghost xs" data-act="node-open" data-id="${esc(id)}">${esc(tcT("details"))}</button>${n.local ? "" : `<button class="btn ghost danger xs" data-act="node-delete" data-id="${esc(id)}" title="${esc(tcT("tcDelete"))}">${icon("trash", 12)} ${esc(tcT("tcDelete"))}</button>`}</div></td></tr>${TC.expanded.has(id) ? tcDevStrip(n) : ""}`;
}
function tcDeviceName(d) {
  return d.name || d.reported_name || (d.hw === "default" ? appT("m262") : d.hw || "—");
}
// EnsureLocalHost names the host row with a default alias, and rows written before the shorter
// wording still carry the old one. Either default is rendered through the dictionary so the host
// is labelled in the page language instead of a hardcoded Chinese row value; a name the operator
// typed stays exactly as it was written.
const tcHostDefaults = ["服务端本机音频", "本机音频"];
function tcHostAlias(n) {
  return !n.alias || tcHostDefaults.indexOf(n.alias) >= 0 ? tcT("tcLocalAudioNode") : n.alias;
}
// A network output is listed beside a sound card and looks the same until it fails, so the row
// says which protocol drives it. The kind is what tells an operator whether "not connected" means
// a cable or a speaker that left the Wi-Fi.
function tcKindBadge(d) {
  const key = d.transport === "airplay" ? "tcNetworkKindAirPlay" : d.transport === "dlna" ? "tcNetworkKindDLNA" : "";
  return key ? ` ${badge(tcT(key), "info")}` : "";
}
function tcDeviceTable(n, devices, opts = {}) {
  const id = n.node_id, editable = !!opts.editable;
  // The server's own outputs decode DSD to PCM, so that choice is not theirs to make.
  const showDSD = editable && TC.admin && !opts.local;
  const rows = devices.map(d => {
    const deviceKey = playbackDeviceKey(d) || id + "::" + d.hw;
    const label = tcDeviceName(d);
    const playable = n.status === "online" && !!d.enabled && !!d.present && !!d.online;
    const editing = editable && TC.devEdit && TC.devEdit.id === id && TC.devEdit.hw === d.hw;
    const states = [];
    if (d.dsp_enabled) states.push(badge(tcT("tcDevEQ"), "info"));
    if (playable) states.push(badge(tcT("tcDevReady"), "ok"));
    else {
      if (!d.enabled) states.push(badge(tcT("tcDevDisabled"), "muted"));
      if (!d.present) states.push(badge(tcT("tcDevAbsent"), "muted"));
      if (!d.online) states.push(badge(tcT("offline"), "muted"));
      if (n.status !== "online") states.push(badge(tcT("tcNodeNotOnline"), "muted"));
    }
    const nameCell = editing
      ? `<div class="tc-dev-edit"><input class="inp sm tc-dev-input" data-id="${esc(id)}" data-hw="${esc(d.hw)}" value="${esc(TC.devEdit.value)}" maxlength="40" aria-label="${esc(tcT("tcDevRename"))}"><button class="btn primary xs" data-act="tc-dev-rename-save" data-id="${esc(id)}" data-hw="${esc(d.hw)}" title="${esc(appT("m858"))}">${icon("check", 12)}</button><button class="btn ghost xs" data-act="tc-dev-rename-cancel" title="${esc(appT("m063"))}">${icon("x", 12)}</button></div>`
      : `<div class="tc-dev-name-line"><span class="tc-dev-name">${esc(tcDeviceName(d))}</span>${tcKindBadge(d)}${editable && TC.admin ? `<button class="btn ghost xs" data-act="tc-dev-rename" data-id="${esc(id)}" data-hw="${esc(d.hw)}" title="${esc(tcT("tcDevRename"))}">${icon("edit", 12)} ${esc(tcT("tcDevRename"))}</button>` : ""}</div>`;
    const activateCell = editable ? `<td><label class="switch sm" title="${esc(tcT("tcDevActivate"))}"><input type="checkbox" data-change="tc-dev-act" data-id="${esc(id)}" data-hw="${esc(d.hw)}" ${d.enabled ? "checked" : ""} ${TC.admin ? "" : "disabled"} aria-label="${esc(tcT("tcDevActivate"))} ${esc(label)}"><span class="track"></span></label></td>` : "";
    const playCell = editable ? "" : `<td>${playable ? terminalPlaySummary(opts.playStates?.[deviceKey]) : ""}</td>`;
    return `<tr class="tc-device-row ${d.enabled ? "on" : ""} ${d.present ? "" : "absent"}">${activateCell}<td>${nameCell}</td><td class="mono tc-dev-key">${esc(deviceKey.slice(deviceKey.indexOf("::") + 2))}</td><td><div class="tc-dev-states">${states.join("")}</div>${showDSD ? `<select class="inp xs tc-dev-dsd" data-change="tc-dev-dsd" data-id="${esc(id)}" data-hw="${esc(d.hw)}" aria-label="${esc(tcT("tcDsdMode"))}" title="${esc(tcT("tcDsdMode"))}"><option value="pcm" ${d.dsd_mode !== "dop" ? "selected" : ""}>${esc(tcT("tcDsdPcm"))}</option><option value="dop" ${d.dsd_mode === "dop" ? "selected" : ""}>${esc(tcT("tcDsdDop"))}</option></select>` : ""}</td>${playCell}</tr>`;
  }).join("");
  return `<div class="tc-device-table-wrap${opts.inline ? " inline" : ""}"><table class="tbl tc-device-table"><tbody>${rows}</tbody></table></div>`;
}
// The server machine's own outputs come from enumeration, so the drawer gives
// them the same activation and naming controls a terminal's DAC list has.
function tcLocalDeviceSection(n) {
  const devs = S.nodeDevs[n.node_id];
  if (!Array.isArray(devs)) return `<div class="tc-dev-empty"><span class="lbl">${esc(tcT("tcPlayDevices"))}</span><span class="sub">${esc(tcT("tcDevsNotLoaded"))}</span></div>`;
  if (!devs.length) return `<div class="tc-dev-empty"><span class="lbl">${esc(tcT("tcPlayDevices"))}</span><span class="sub">${esc(tcT("tcNoDevs"))}</span></div>`;
  return `<div class="lbl tc-dev-title">${esc(tcT("tcPlayDevices"))}</div>${tcDeviceTable(n, devs, { editable: true, local: true })}`;
}
function tcDevStrip(n) {
  const id = n.node_id, devs = S.nodeDevs[id];
  if (!Array.isArray(devs)) return `<tr class="tc-dev-row"><td colspan="7"><div class="tc-dev-empty"><span class="lbl">${esc(tcT("tcPlayDevices"))}</span><span class="sub">${esc(tcT("tcDevsNotLoaded"))}</span></div></td></tr>`;
  if (!devs.length) return `<tr class="tc-dev-row"><td colspan="7"><div class="tc-dev-empty"><span class="lbl">${esc(tcT("tcPlayDevices"))}</span><span class="sub">${esc(tcT("tcNoDevs"))}</span></div></td></tr>`;
  return `<tr class="tc-dev-row"><td colspan="7">${tcDeviceTable(n, devs, { editable: true, local: n.local, inline: true })}</td></tr>`;
}
function paintNodeTable() {
  const el = $("#nd-table"); if (!el) return;
  const active = document.activeElement;
  const focus = active && active.classList && active.classList.contains("tc-dev-input") && TC.devEdit ? {
    id: TC.devEdit.id, hw: TC.devEdit.hw, value: active.value,
    start: active.selectionStart, end: active.selectionEnd, direction: active.selectionDirection
  } : null;
  if (focus) TC.devEdit.value = focus.value;
  const signature = JSON.stringify([tcT("tcPlayDevices"), TC.loading, TC.admin, TC.errors, TC.nodeErrors, TC.fleetError,
    TC.devEdit, [...TC.expanded], [...S.sel], S.search, S.nodeFilter, S.nodeSort, S.nodes, S.nodeDevs,
    S.nodeSvc, S.nodeApps, S.upd.fleet, TC.commands, S.jobs, S.rollouts],
    (key, value) => ["last_seen", "cpu", "mem_mb", "temp_c"].includes(key) ? undefined : value);
  if (el.dataset.inventory === signature) return;
  el.dataset.inventory = signature;
  const list = listNodes(), selectable = list.filter(n => !n.local), all = selectable.length > 0 && selectable.every(n => S.sel.has(n.node_id));
  if (TC.loading) { el.innerHTML = empty("refresh", tcT("tcLoadingNodes"), "", true); return; }
  if (!list.length) { el.innerHTML = empty("server", tcT(S.nodes.length ? "tcNoMatches" : TC.errors.length ? "tcNodesUnavailable" : "tcNoNodes"), "", true); return; }
  el.innerHTML = `<div class="tbl-wrap"><table class="tbl tc-node-table"><thead><tr><th>${selectable.length ? `<label class="check"><input type="checkbox" data-change="node-sel-all" aria-label="${esc(tcT("tcSelectAll"))}" ${all ? "checked" : ""}><span class="box"></span></label>` : ""}</th><th><button class="tc-sort" data-act="nd-sort" data-key="alias">${esc(tcT("node"))} ${S.nodeSort.dir > 0 ? "↑" : "↓"}</button></th><th>${esc(tcT("tcConnectionPlayback"))}</th><th>${esc(tcT("tcAgentVersion"))}</th><th>${esc(tcT("installedServices"))}</th><th>${esc(tcT("tcTaskLicense"))}</th><th>${esc(tcT("tcActions"))}</th></tr></thead><tbody>${list.map(nodeRow).join("")}</tbody></table></div>`;
  const select = $("[data-change=node-sel-all]"); if (select) select.indeterminate = !all && selectable.some(n => S.sel.has(n.node_id));
  if (focus && TC.devEdit && TC.devEdit.id === focus.id && TC.devEdit.hw === focus.hw) {
    const next = Array.from(el.querySelectorAll(".tc-dev-input")).find(x => x.dataset.id === focus.id && x.dataset.hw === focus.hw);
    if (next) {
      next.value = TC.devEdit.value;
      next.focus({ preventScroll: true });
      if (typeof focus.start === "number" && typeof next.setSelectionRange === "function") {
        try { next.setSelectionRange(focus.start, focus.end, focus.direction); } catch { /* Unsupported input type. */ }
      }
    }
  }
}

function terminalTaskRecords() {
  const jobs = S.jobs.map(j => {
    const state = jobState(j), phase = currentPhase(j);
    return { id: j.id, kind: "job", type: "job", nodes: jobNodes(j), title: tcT("tcJobTitle", { kind: JOB_ZH[j.kind] || j.kind || tcT("tcDeploy"), template: j.bom_id || tcT("tcTemplateUnrecorded"), version: j.bom_version ? "@" + j.bom_version : tcT("tcVersionUnrecorded") }), state, label: JOB_ZH[state] || state,
      group: state === "done" ? "done" : state.startsWith("failed") ? "failed" : state === "queued" ? "pending" : state === "waiting_idle" ? "waiting" : ["suspended", "interrupted"].includes(state) ? "attention" : "active", time: j.created_at, detail: j.reason ? I18n.detail(j, "features.tcJobReason") : JOB_ZH[phase.name] || phase.name || "", raw: j };
  });
  const commands = TC.commands.map(c => {
    const finished = c.status === "done", outcome = finished && ["ok", "err"].includes(c.result_status) ? c.result_status : "";
    return { id: c.id, kind: "command", type: c.type.startsWith("apt-") ? "apt" : c.type === "agent-upgrade" ? "agent" : "system", nodes: [c.node_id], title: CMD_ZH[c.type] || c.type,
      state: outcome || c.status, label: tcT(outcome === "ok" ? "done" : outcome === "err" ? "failed" : c.status === "pending" ? "tcAwaitingReport" : "tcResultUnknown"),
      group: outcome === "ok" ? "done" : outcome === "err" ? "failed" : c.status === "pending" ? "pending" : "attention", time: c.created_at,
      detail: c.params?.packages?.join(" / ") || c.params?.version || c.type, raw: c };
  });
  const rollouts = S.rollouts.map(r => ({ id: r.id, kind: "rollout", type: "rollout", nodes: [...new Set((r.rings || []).flatMap(x => x.nodes || []))], title: r.name || r.id, state: r.status,
    label: tcRolloutLabel(r.status), group: r.status === "done" ? "done" : r.status === "failed" ? "failed" : r.status === "pending" ? "pending" : r.status === "running" ? "active" : "attention", time: r.created_at, detail: tcT("tcRingCount", { template: `${r.bom_id}@${r.bom_version}`, count: I18n.number((r.rings || []).length) }), raw: r }));
  return [...jobs, ...commands, ...rollouts].sort((a, b) => ts(b.time) - ts(a.time) || a.id.localeCompare(b.id));
}
function filteredTerminalTasks() {
  return terminalTaskRecords().filter(t => (!TC.taskNode || t.nodes.includes(TC.taskNode)) && (TC.taskType === "all" || t.type === TC.taskType) && (TC.taskState === "all" || t.group === TC.taskState) && hit(t.id, t.title, t.detail, t.label, ...t.nodes.map(tcNodeName), ...t.nodes));
}
function paintTerminalFilters(force = false) {
  const el = $("#tc-task-filters"); if (!el || (!force && el.contains(document.activeElement))) return;
  const nodes = [["", tcT("tcAllNodes")], ...S.nodes.filter(n => !n.local).map(n => [n.node_id, n.alias || shortId(n.node_id)])];
  if (TC.taskNode && !nodes.some(([id]) => id === TC.taskNode)) nodes.push([TC.taskNode, tcNodeName(TC.taskNode)]);
  const fields = [["node", tcT("node"), TC.taskNode, nodes], ["type", tcT("tcType"), TC.taskType, [["all", tcT("tcAllTypes")], ["job", tcT("jobType")], ["apt", tcT("tcAPTType")], ["system", tcT("tcSystemType")], ["agent", tcT("tcAgentType")], ["rollout", tcT("tcRolloutType")]]], ["state", tcT("status"), TC.taskState, [["all", tcT("tcAllStates")], ["pending", tcT("tcPending")], ["active", tcT("active")], ["waiting", tcT("tcWaitingIdle")], ["done", tcT("done")], ["failed", tcT("failed")], ["attention", tcT("tcAttention")]]]];
  el.innerHTML = fields.map(([key, label, value, options]) => `<label class="field"><span>${esc(label)}</span><select class="inp" data-change="tc-task-filter" data-key="${key}" aria-label="${esc(tcT("tcTaskFilter", { field: label }))}">${options.map(([id, name]) => `<option value="${esc(id)}" ${id === value ? "selected" : ""}>${esc(name)}</option>`).join("")}</select></label>`).join("") + `<span class="hint">${esc(tcT("tcPersistentNote"))}</span>`;
}
function paintTerminalTasks() {
  const el = $("#tc-task-list"), pages = $("#tc-task-pages"); if (!el || !pages) return;
  const list = TC.loading ? null : filteredTerminalTasks();
  const count = list ? Math.max(1, Math.ceil(list.length / 25)) : 0;
  if (list) TC.page = Math.min(TC.page, count);
  const shown = list ? list.slice((TC.page - 1) * 25, TC.page * 25) : [];
  // The same fence as the inventory: the four-second task poll may only replace the
  // table when a record actually moved, otherwise the caret drops on every tick.
  const signature = [tcT("tcTask"), tcT("tcLoadingTasks"), tcT("tcNoTasks"), TC.loading, TC.errors.length, TC.page, count,
    shown.map(t => [t.id, t.kind, t.state, t.label, t.title, t.detail, t.time, t.nodes])];
  tcRepaint(el, "tasks", signature, () => {
  if (TC.loading) { el.innerHTML = empty("refresh", tcT("tcLoadingTasks"), "", true); pages.innerHTML = ""; return; }
  el.innerHTML = list.length ? `<div class="tbl-wrap"><table class="tbl tc-task-table"><thead><tr><th>${esc(tcT("tcTask"))}</th><th>${esc(tcT("node"))}</th><th>${esc(tcT("status"))}</th><th>${esc(tcT("createdAt"))}</th><th>${esc(tcT("tcRecord"))}</th></tr></thead><tbody>${shown.map(t => `<tr><td><div>${esc(t.title)}</div><div class="sub tc-task-detail">${esc(t.detail)}</div></td><td>${esc(t.nodes.map(tcNodeName).join(" / ") || tcT("unassigned"))}</td><td>${badge(t.label, t.group === "failed" ? "err" : t.group === "done" ? "ok" : "info")}<div class="sub mono">${esc(t.state || "unknown")}</div></td><td class="nowrap">${esc(tcTime(t.time))}</td><td><button class="btn ghost xs" data-act="tc-task-open" data-kind="${t.kind}" data-id="${esc(t.id)}">${esc(tcT("tcDetailsLogs"))}</button></td></tr>`).join("")}</tbody></table></div>` : empty("activity", tcT(TC.errors.length ? "tcNoTasksPartial" : "tcNoTasks"), "", true);
  pages.innerHTML = `<span class="hint">${esc(tcT("tcTaskPages", { count: I18n.number(list.length), page: I18n.number(TC.page), pages: I18n.number(count) }))}</span><span class="spacer"></span><button class="btn ghost sm" data-act="tc-page" data-dir="-1" ${TC.page <= 1 ? "disabled" : ""}>${esc(tcT("previousPage"))}</button><button class="btn ghost sm" data-act="tc-page" data-dir="1" ${TC.page >= count ? "disabled" : ""}>${esc(tcT("nextPage"))}</button>`;
  });
}
function terminalTaskBody(t) {
  let html = `<div class="kv">${kvRow(tcT("tcTaskID"), esc(t.id))}${kvRow(tcT("node"), esc(t.nodes.map(tcNodeName).join(" / ") || tcT("unassigned")))}${kvRow(tcT("status"), esc(`${t.label} · ${t.state || "unknown"}`))}${kvRow(tcT("createdAt"), esc(tcTime(t.time)))}</div>`;
  if (t.kind === "command") {
    const c = t.raw;
    if (c.status === "pending") html += `<div class="banner info mt12">${esc(tcT("tcPendingWarning"))}</div>`;
    if (c.finished_at) html += `<div class="kv mt12">${kvRow(tcT("tcFinishedAt"), esc(tcTime(c.finished_at)))}</div>`;
    html += `<div class="d-sec"><span class="lbl">${esc(tcT("tcParameters"))}</span><pre class="log-box">${esc(JSON.stringify(c.params || {}, null, 2))}</pre></div><div class="d-sec"><span class="lbl">${esc(tcT("tcExecutionLogs"))}</span><pre class="log-box">${esc(c.log || tcT("tcNoLogs"))}</pre></div>`;
    if (c.data) html += `<div class="d-sec"><span class="lbl">${esc(tcT("tcResultData"))}</span><pre class="log-box">${esc(typeof c.data === "string" ? c.data : JSON.stringify(c.data, null, 2))}</pre></div>`;
  } else {
    html += `<div class="d-sec"><span class="lbl">${esc(tcT("tcRingRecords", { detail: t.detail }))}</span>${(t.raw.rings || []).map(r => `<div class="tc-ring"><div>${esc(r.name)} · ${esc(I18n.number(Number(r.percent) / 100, { style: "percent", maximumFractionDigits: 2 }))} · ${esc(tcRolloutLabel(r.status))}</div><p class="hint">${esc(tcT("tcRingNodes", { nodes: (r.nodes || []).map(tcNodeName).join(" / ") || tcT("unassigned") }))}</p><div class="acts">${(r.jobs || []).map(id => `<button class="btn ghost xs" data-act="job-open" data-id="${esc(id)}">${esc(tcT("tcJobLink", { id: shortId(id) }))}</button>`).join("") || `<span class="hint">${esc(tcT("tcNoJobs"))}</span>`}</div></div>`).join("")}</div>`;
  }
  return html;
}
function openTerminalTask(kind, id) {
  if (kind === "job") return openJobDrawer(id);
  const t = terminalTaskRecords().find(x => x.kind === kind && x.id === id); if (!t) return;
  openDrawer(esc(t.title), esc(t.id), terminalTaskBody(t), `<button class="btn ghost" data-act="tc-tasks">${esc(tcT("tcBackTasks"))}</button>`, { ctx: { kind: "tc-task", id }, onClose: () => stopPoll("tc:task") });
  const context = drawerCtx;
  poll("tc:task", async () => {
    if (drawerCtx !== context) return;
    await refreshTerminalCenter();
    if (drawerCtx !== context) return;
    const latest = terminalTaskRecords().find(x => x.kind === kind && x.id === id);
    if (latest) setDrawerBody(terminalTaskBody(latest));
  }, 4000);
}

async function openNodeDrawer(id) {
  TC.detailTab = "overview"; TC.detail = null; TC.history = { id: "", loading: false, error: "", samples: null };
  openDrawer(esc(tcNodeName(id)), esc(id), empty("refresh", tcT("tcLoadingNodes"), "", true), "", { ctx: { kind: "node", id }, onClose: () => { stopPoll("node:poll"); TC.detail = null; TC.history = { id: "", loading: false, error: "", samples: null }; } });
  const context = drawerCtx;
  let busy = false;
  const refresh = async () => {
    if (busy || drawerCtx !== context) return;
    busy = true;
    try {
      const n = await api("GET", `/nodes/${enc(id)}`);
      const powerRead = TC.admin ? api("GET", `/nodes/${enc(id)}/power`) : Promise.resolve(null);
      // The host's 系统信息 card reads the admin-tier system endpoint, which samples
      // /proc in this process. A visitor gets no request at all: the endpoint is
      // administrator-only, so asking would only produce an error on every poll.
      const systemRead = TC.admin && n.local ? api("GET", `/nodes/${enc(id)}/system`) : Promise.resolve(null);
      const responses = n.local ? await Promise.allSettled([
        Promise.resolve({ devices: [] }), api("GET", `/nodes/${enc(id)}/devices`), Promise.resolve(null), powerRead, systemRead
      ]) : await Promise.allSettled([
        api("GET", `/nodes/${enc(id)}/apps`), api("GET", `/nodes/${enc(id)}/devices`),
        n.status === "online" && TC.admin ? api("GET", `/nodes/${enc(id)}/local/api/status`) : Promise.resolve(null), powerRead,
        Promise.resolve(null)
      ]);
      if (drawerCtx !== context) return;
      S.nodeApps[id] = responses[0].status === "fulfilled" ? (Array.isArray(responses[0].value) ? responses[0].value : responses[0].value?.apps || []) : null;
      const devices = responses[1].status === "fulfilled" && Array.isArray(responses[1].value?.devices)
        ? responses[1].value.devices.map(d => ({ ...d, node_id: id, device_key: playbackDeviceKey(d) || id + "::" + d.hw }))
        : null;
      S.nodeDevs[id] = devices;
      S.nodeSvc[id] = responses[2].status === "fulfilled" && Array.isArray(responses[2].value?.services) ? responses[2].value.services : null;
      S.nodePower[id] = responses[3].status === "fulfilled" && Array.isArray(responses[3].value?.actions) ? responses[3].value.actions : null;
      S.nodeSystem[id] = responses[4].status === "fulfilled" ? responses[4].value || null : null;
      const playable = (devices || []).filter(d => n.status === "online" && d.enabled && d.present && d.online);
      const statuses = await Promise.allSettled(playable.map(d => api("GET", `/nodes/${enc(id)}/play?device_key=${enc(playbackDeviceKey(d))}`)));
      if (drawerCtx !== context) return;
      const keys = new Set((devices || []).map(playbackDeviceKey));
      for (const key of Object.keys(S.nodePlay)) if (playbackNodeID(key) === id && !keys.has(key)) delete S.nodePlay[key];
      playable.forEach((d, i) => { S.nodePlay[playbackDeviceKey(d)] = statuses[i].status === "fulfilled" ? statuses[i].value : null; });
      TC.detail = n;
      setDrawerBody(nodeDrawerBody(n, S.nodeApps[id]));
      setDrawerTitle(esc(n.alias || shortId(id)), esc(id));
      setDrawerFoot(n.local ? "" : `<button class="btn ghost" data-act="tc-tasks" data-id="${esc(id)}">${esc(tcT("taskRecords"))}</button><div class="spacer"></div><button class="btn primary" data-act="tc-install" data-id="${esc(id)}">${esc(tcT("installUpdateServices"))}</button>`);
    } catch (e) {
      if (drawerCtx === context) setDrawerBody(`<div class="banner err">${esc(tcT("tcNodeDetailsFailed", { message: e.message }))}</div><button class="btn ghost" data-act="node-open" data-id="${esc(id)}">${esc(tcT("reload"))}</button>`);
    } finally { busy = false; }
  };
  await refresh();
  // One trend read per drawer, never from the 4s poll: the ring only moves every 5
  // minutes server-side, and the endpoint is admin-gated so a guest gets nothing to ask.
  if (drawerCtx === context && TC.admin && TC.detail && !TC.detail.local) tcLoadHistory(id);
  if (drawerCtx === context) poll("node:poll", refresh, 4000);
}
function nodeDrawerBody(n, apps) {
  const id = n.node_id;
  if (n.local) {
    return `<div class="d-sec"><span class="lbl">${esc(tcT("tcLocalPlayback"))}</span><div class="kv">${kvRow(tcT("tcConnection"), statusBadge(n.status))}${kvRow(tcT("tcSystemArch"), esc(n.arch || tcT("notReported")))}</div><p class="hint">${esc(tcT("tcLocalNote"))}</p>${tcLocalDeviceSection(n)}</div><div class="d-sec"><span class="lbl">${esc(tcT("tcPlayback"))}</span>${terminalPlaybackSection(n)}<div class="acts mt8">${tcPowerButtons(n)}</div></div>${tcHostSystemSection(n)}${tcHostMaintSection(n)}`;
  }
  let html = `<nav class="tc-tabs" aria-label="${esc(tcT("tcNodeDetails"))}">${[["overview", tcT("tcOverview")], ["services", tcT("installedServices")], ["maintenance", tcT("tcMaintenance")]].map(([key, name]) => `<button class="btn ghost sm ${TC.detailTab === key ? "active" : ""}" data-act="tc-detail-tab" data-tab="${key}" aria-pressed="${TC.detailTab === key}">${esc(name)}</button>`).join("")}</nav>`;
  if (n.status !== "online") html += `<div class="banner warn">${esc(tcT("tcOfflineWarning", { time: tcAgo(n.last_seen) }))}</div>`;
  if (TC.detailTab === "services") {
    const services = n.status === "online" && Array.isArray(S.nodeSvc[id]) ? S.nodeSvc[id].filter(s => s.installed) : null;
    html += `<p class="hint">${esc(tcT("tcInstalledNote"))}</p>`;
    if (services) return html + (services.length ? `<div class="tbl-wrap"><table class="tbl tc-services"><thead><tr><th>${esc(tcT("tcServiceVersion"))}</th><th>${esc(tcT("tcSource"))}</th><th>${esc(tcT("tcRuntimeStatus"))}</th></tr></thead><tbody>${services.map(s => `<tr><td>${esc(s.name)}<div class="sub">${esc(s.version || tcT("versionUnknown"))} · ${esc(s.protocol || tcT("tcProtocolNotReported"))}</div><div class="sub mono">${esc(s.unit || s.process || "")}</div></td><td>${tcSourceBadge(s.source)}</td><td>${s.running ? badge(tcT("tcRunning"), "ok") : badge(tcT("tcNotRunning"), "muted")}</td></tr>`).join("")}</tbody></table></div>` : empty("box", tcT("tcNoAudioServices"), "", true));
    html += `<div class="banner info">${esc(tcT(TC.admin ? "tcLiveUnavailable" : "tcLiveUnavailableLogin"))}</div>`;
    return html + (apps?.length ? `<div class="tbl-wrap"><table class="tbl tc-services"><thead><tr><th>${esc(tcT("tcReportedApp"))}</th><th>${esc(tcT("tcVersion"))}</th><th>${esc(tcT("tcSource"))}</th><th>${esc(tcT("tcCurrentStatus"))}</th></tr></thead><tbody>${apps.map(a => `<tr><td>${esc(a.app_id)}</td><td>${esc(a.version || tcT("unknown"))}</td><td>${tcSourceBadge(a.source)}</td><td>${esc(tcT("unknown"))}</td></tr>`).join("")}</tbody></table></div>` : empty("box", tcT(apps === null ? "tcHistoryFailed" : "tcNoHistory"), "", true));
  }
  if (TC.detailTab === "maintenance") {
    return html + `<div class="d-sec"><span class="lbl">${esc(tcT("tcDevicesProtection"))}</span><div class="kv">${kvRow(tcT("tcDACHolder"), n.dac_holder_pid ? esc([n.dac_holder_process, `PID ${Number(n.dac_holder_pid)}`].filter(Boolean).join(" · ")) : esc(tcT("tcNoHolder")))}${kvRow(tcT("tcProtection"), n.play_protect ? badge(tcT("tcEnabled"), "ok") : badge(tcT("tcDisabled"), "warn"))}</div><p class="hint">${esc(tcT("tcDevsManagedNote"))}</p><button class="btn ghost sm" data-act="node-config" data-id="${esc(id)}">${esc(tcT("tcEditConfig"))}</button></div>
      <div class="d-sec"><span class="lbl">${esc(tcT("tcSystemMaintenance"))}</span><div class="kv">${kvRow(tcT("tcAutoOSUpdate"), esc(tcT(n.auto_os_update ? "tcOn" : "tcOff")))}${kvRow(tcT("tcOSWindow"), esc(n.os_window || tcT("tcNotSet")))}${kvRow(tcT("tcAgentVersion"), esc(n.agent_version || tcT("unknown")))}${kvRow(tcT("tcTargetVersion"), esc(tcTargetVersion() || tcT("unknown")))}${kvRow(tcT("tcBuildFlavor"), esc(tcFlavorLabel(n)))}</div><p class="hint">${esc(tcT("tcUpdatesNote"))}</p><div class="acts">${tcUpgradeButton(n, "sm")}<button class="btn ghost sm" data-act="node-os" data-id="${esc(id)}">${esc(tcT("tcOSPackages"))}</button><button class="btn ghost sm" data-act="node-net" data-id="${esc(id)}">${esc(tcT("tcNetwork"))}</button><button class="btn ghost sm" data-act="node-logs" data-id="${esc(id)}">${esc(tcT("tcAgentLogs"))}</button>${tcPowerButtons(n)}</div></div>
      <details class="tc-advanced-details"><summary>${esc(tcT("tcAdvancedActions"))}</summary><p class="hint">${esc(tcT("tcNativeNote"))}</p><div class="acts"><button class="btn ghost sm" data-act="node-console" data-id="${esc(id)}">${esc(tcT("tcNativeConsole"))}</button><button class="btn ghost sm" data-act="${n.authorized ? "node-revoke" : "node-auth"}" data-id="${esc(id)}">${esc(tcT(n.authorized ? "tcRevoke" : "tcAuthorize"))}</button></div></details>`;
  }
  const fleet = tcFleetNode(n), target = tcTargetVersion(), outdated = tcOutdated(n);
  return html + `<div class="d-sec"><span class="lbl">${esc(tcT("tcAgentVersion"))}</span><div class="kv">${kvRow(tcT("tcAgentVersion"), esc(n.agent_version || tcT("unknown")))}${kvRow(tcT("tcTargetVersion"), esc(target || tcT("unknown")))}${kvRow(tcT("tcBuildFlavor"), esc(tcFlavorLabel(n)))}${kvRow(tcT("status"), fleet ? fleetStateBadge(fleet.state) + fleetStageBadge(fleet.stage) + fleetAwaitLine(fleet) : badge(tcT(outdated ? "tcUpgrade" : "tcUpToDate"), outdated ? "info" : "ok"))}</div>${outdated ? `<div class="acts mt8">${tcUpgradeButton(n)}</div>` : ""}<p class="hint">${esc(tcT("tcUpgradeAgentNote"))}</p></div><div class="kv">${kvRow(tcT("tcConnection"), statusBadge(n.status))}${kvRow(tcT("tcTransport"), tcTransportBadge(n) || `<span class="hint">${esc(tcT("tcTransportUnknown"))}</span>`)}${kvRow(tcT("tcAuthorization"), authBadge(n))}${kvRow("IP", esc(n.ip || tcT("notReported")))}${kvRow(tcT("tcSystemArch"), esc([n.distro, n.arch].filter(Boolean).join(" · ") || tcT("notReported")))}${kvRow(tcT("tcLastHeartbeat"), esc(tcTime(n.last_seen)))}${kvRow(tcT("tcDesiredTemplate"), n.bom_id ? esc(`${n.bom_id}@${n.bom_version}`) : esc(tcT("tcUnbound")))}${kvRow(tcT("tcGroup"), esc(n.group || tcT("tcUngrouped")))}${n.note ? kvRow(tcT("tcNote"), esc(n.note)) : ""}</div>
    <div class="d-sec"><span class="lbl">${esc(tcT("tcPlayback"))}</span><div id="tc-play-summary">${terminalPlaybackSection(n)}</div></div>
    <div class="d-sec"><span class="lbl">${esc(tcT("tcResources"))}</span>${tcResourceGrids(n)}</div>
    <div class="d-sec"><span class="lbl">${esc(tcT("tcTrend"))}</span>${tcHistorySection(n)}</div>`;
}
/* T21: the 7-day trend. The server samples the heartbeat numbers into a bounded ring, so
   the drawer reads it once per open — never from a table refresh, and never for a visitor
   who cannot call an admin-only endpoint. The curve is inline SVG (the console ships no
   chart library): one <polyline> per metric, coordinates mapped in plain JS. */
const TC_HISTORY_LIMIT = 2016;
const TC_HISTORY_SERIES = [
  { key: "temp_c", cls: "tc-spark-temp", label: () => tcT("tcTemperature"), digits: 1, suffix: " °C" },
  { key: "cpu", cls: "tc-spark-cpu", label: () => "CPU", digits: 1, suffix: " %" },
  { key: "mem_mb", cls: "tc-spark-mem", label: () => tcT("tcMemory"), digits: 0, suffix: " MB" }
];
// viewBox is 100×28 so the geometry stays locale-free; 2 units of headroom keep the
// stroke inside the box at both ends. A single sample has no shape to draw.
function tcSparkPoints(values) {
  if (values.length < 2) return "";
  const min = Math.min(...values), max = Math.max(...values), span = (max - min) || 1;
  return values.map((v, i) =>
    ((i / (values.length - 1)) * 100).toFixed(1) + "," + (26 - ((v - min) / span) * 24).toFixed(1)).join(" ");
}
function tcHistorySection(n) {
  if (n.local) return "";
  if (!TC.admin) return `<p class="hint">${esc(tcT("tcTrendLogin"))}</p>`;
  const h = TC.history;
  if (h.id !== n.node_id || h.loading) return `<p class="hint">${esc(tcT("tcTrendLoading"))}</p>`;
  if (h.error) return `<div class="banner err">${icon("alert", 15)}<div class="u-flex1x"><span>${esc(tcT("tcTrendFailed", { message: h.error }))}</span></div><button class="btn ghost sm" data-act="tc-history-retry" data-id="${esc(n.node_id)}">${esc(tcT("retry"))}</button></div>`;
  const samples = Array.isArray(h.samples) ? h.samples : [];
  if (!samples.length) return empty("gauge", tcT("tcTrendEmpty"), "", true);
  const last = samples[samples.length - 1];
  const rows = TC_HISTORY_SERIES.map(s => {
    const values = samples.map(x => Number(x[s.key]) || 0);
    const points = tcSparkPoints(values);
    const value = I18n.number(Number(last[s.key]) || 0, { minimumFractionDigits: s.digits, maximumFractionDigits: s.digits }) + s.suffix;
    return `<div class="tc-hist"><span class="tc-hist-lbl">${esc(s.label())}</span><strong class="tc-hist-val">${esc(value)}</strong>${points ? `<svg class="tc-spark ${s.cls}" viewBox="0 0 100 28" preserveAspectRatio="none" aria-hidden="true"><polyline points="${points}"/></svg>` : ""}</div>`;
  }).join("");
  return `<div class="tc-history">${rows}</div><p class="hint">${esc(tcT("tcTrendNote", {
    count: I18n.number(samples.length), from: tcTime(samples[0].ts), to: tcTime(last.ts)
  }))}</p>`;
}
async function tcLoadHistory(id) {
  const context = drawerCtx;
  const paint = () => { if (drawerCtx === context && TC.detail && TC.detail.node_id === id) setDrawerBody(nodeDrawerBody(TC.detail, S.nodeApps[id])); };
  TC.history = { id, loading: true, error: "", samples: null };
  try {
    const samples = await api("GET", `/nodes/${enc(id)}/metrics/history?limit=${TC_HISTORY_LIMIT}`);
    if (drawerCtx !== context) return;
    TC.history = { id, loading: false, error: "", samples: Array.isArray(samples) ? samples : [] };
  } catch (e) {
    if (drawerCtx !== context) return;
    TC.history = { id, loading: false, error: e.message || String(e), samples: null };
  }
  paint();
}
// V3/T20: heartbeats now carry the agent process's own share (agent_cpu/agent_mem_mb)
// next to the whole-system numbers. Older agents never report them and the server
// defaults them to 0, so a zero pair means "nothing to show" and the system-wide
// group stays the only group — the previous single-grid layout.
function tcResourceGrids(n, processCaption = tcT("tcAgentLoad")) {
  const box = (label, value) => `<div><span>${esc(label)}</span><strong>${esc(value)}</strong></div>`;
  const pct = v => v == null ? tcT("unknown") : I18n.number(Number(v) / 100, { style: "percent", minimumFractionDigits: 1, maximumFractionDigits: 1 });
  const mem = v => v == null ? tcT("unknown") : I18n.number(Number(v), { maximumFractionDigits: 0 }) + " MB";
  const systemGrid = `<div class="tc-resources">${box("CPU", pct(n.cpu))}${box(tcT("tcMemory"), mem(n.mem_mb))}${box(tcT("tcTemperature"), n.temp_c ? I18n.number(Number(n.temp_c), { minimumFractionDigits: 1, maximumFractionDigits: 1 }) + " °C" : tcT("notReported"))}</div>`;
  const hasAgent = Number(n.agent_cpu) > 0 || Number(n.agent_mem_mb) > 0;
  if (!hasAgent) return systemGrid;
  return `<div class="tc-res-cap">${esc(tcT("tcSystemLoad"))}</div>${systemGrid}` +
    `<div class="tc-res-cap">${esc(processCaption)}</div><div class="tc-resources">${box("CPU", pct(n.agent_cpu))}${box(tcT("tcMemory"), mem(n.agent_mem_mb))}</div>`;
}
// The 系统信息 card. The host answers it live from this very process; a terminal
// answers the same shape from its last heartbeat, and the source row is what keeps
// those two claims apart.
//
// Administrators only, because the payload is a fingerprint: a hostname, a kernel
// string and a volume layout. GET /metrics/server is public and says none of it.
//
// Zero renders as 未检测到 rather than as a measurement. A Windows or Android server
// has no /proc, so its load, uptime and temperature are claims the machine never
// made; printing "0.00" would present an unknown as an idle box.
function tcHostSystemSection(n) {
  const sys = S.nodeSystem[n.node_id];
  if (!sys) return "";
  const none = tcT("tcHostNotDetected");
  const said = v => Number(v) > 0;
  const mb = v => I18n.number(Number(v), { maximumFractionDigits: 0 }) + " MB";
  const live = sys.source === "live";
  const load = (Array.isArray(sys.load) ? sys.load : []).some(x => Number(x) > 0)
    ? (sys.load || []).map(x => appFixed(Number(x), 2)).join(" · ") : none;
  const memory = said(sys.mem_total_mb)
    ? `${mb(sys.mem_used_mb)} / ${mb(sys.mem_total_mb)} · ${I18n.number(Number(sys.mem_percent) / 100, { style: "percent", maximumFractionDigits: 1 })}`
    : (said(sys.mem_used_mb) ? mb(sys.mem_used_mb) : none);
  const version = sys.server_version || sys.agent_version || "";
  const rows =
    kvRow(tcT("tcHostHostname"), sys.hostname ? esc(sys.hostname) : esc(none)) +
    kvRow(tcT("tcSystemArch"), esc([sys.distro, sys.arch].filter(Boolean).join(" · ") || none)) +
    kvRow(tcT("tcHostKernel"), sys.kernel ? `<span class="mono">${esc(sys.kernel)}</span>` : esc(none)) +
    kvRow(tcT("tcHostCores"), said(sys.cores) ? esc(appN(sys.cores)) : esc(none)) +
    kvRow(tcT("tcHostLoad"), esc(load)) +
    kvRow(tcT("tcMemory"), `<span class="mono">${memory}</span>`) +
    kvRow(tcT("tcTemperature"), said(sys.temp_c) ? `<span class="mono">${esc(I18n.number(Number(sys.temp_c), { minimumFractionDigits: 1, maximumFractionDigits: 1 }) + " °C")}</span>` : esc(none)) +
    kvRow(tcT("tcHostUptime"), said(sys.uptime_sec) ? `<span class="mono">${esc(fmtUp(sys.uptime_sec))}</span>` : esc(none)) +
    kvRow(live ? tcT("tcHostVersion") : tcT("tcHostAgentVersion"), version ? `<span class="mono">${esc(version)}</span>` : esc(none)) +
    kvRow(tcT("tcHostSampled"), `${live ? badge(tcT("tcHostSourceLive"), "ok") : badge(tcT("tcHostSourceHeartbeat"), "muted")} <span class="mono">${esc(tcTime(sys.collected_at))}</span> <span class="txt-faint">${esc(tcAgo(sys.collected_at))}</span>`);
  const disks = Array.isArray(sys.disks) ? sys.disks : [];
  const volumes = disks.length ? `<div class="tc-res-cap">${esc(tcT("tcHostVolumes"))}</div>` +
    `<div class="tbl-wrap"><table class="tbl min0"><thead><tr><th>${esc(tcT("tcHostMount"))}</th><th>${esc(tcT("tcHostUsage"))}</th><th>${esc(tcT("tcHostPercent"))}</th></tr></thead><tbody>` +
    disks.map(d => `<tr><td class="cell-mono sub">${esc(d.path || "—")}</td><td class="cell-mono">${esc(sysDiskSpan(d.used_bytes, d.total_bytes))}</td><td class="cell-mono">${esc(appFixed(Number(d.percent) || 0, 0) + " %")}</td></tr>`).join("") +
    `</tbody></table></div>` : "";
  return `<div class="d-sec"><span class="lbl">${esc(tcT("tcHostSystem"))}</span>${tcResourceGrids(n, tcT("tcHostProcessLoad"))}<div class="kv mt12">${rows}</div>${volumes}</div>`;
}
// The host's maintenance block. Package numbers are whatever the last stored check found,
// never a fresh apt run: this drawer polls, and a read that takes seconds belongs to a
// command the operator started on purpose. Before any check the block says 尚未检查 —
// showing "0" would present an unasked question as an answered one.
//
// The upgrade command is copyable text, not a button: the server is unprivileged by design
// and would be replacing the libraries under a playing stream if it ran it.
function tcHostMaintSection(n) {
  if (!TC.admin) return "";
  const sys = S.nodeSystem[n.node_id] || {};
  const pkg = sys.packages || null;
  const checked = pkg && Number(pkg.checked_at) > 0;
  const notChecked = tcT("tcHostNotChecked");
  const rows =
    kvRow(tcT("tcHostPackages"), checked ? `<span class="mono">${esc(appN(pkg.upgradable || 0))}</span>` : esc(notChecked)) +
    kvRow(tcT("tcHostLastCheck"), checked ? `${esc(tcTime(pkg.checked_at))} <span class="txt-faint">${esc(tcAgo(pkg.checked_at))}</span>` : esc(notChecked)) +
    kvRow(tcT("tcHostReboot"), checked ? (pkg.reboot_required ? badge(tcT("tcHostRebootYes"), "warn") : badge(tcT("tcHostRebootNo"), "muted")) : esc(notChecked));
  const cmd = (pkg && pkg.upgrade_command) || "";
  const copy = cmd ? `<div class="log-box mono mt12">${esc(cmd)}</div>` +
    `<div class="acts mt8"><button class="btn ghost sm" data-act="tc-copy-apt" data-id="${esc(n.node_id)}">${icon("copy", 14)} ${esc(tcT("tcHostCopyCmd"))}</button></div>` : "";
  return `<div class="d-sec"><span class="lbl">${esc(tcT("tcHostMaint"))}</span><div class="kv">${rows}</div>` +
    `<p class="hint">${esc(tcT("tcHostMaintNote"))}</p>${copy}` +
    `<div class="acts mt8"><button class="btn ghost sm" data-act="node-os" data-id="${esc(n.node_id)}">${esc(tcT("tcOSPackages"))}</button>` +
    `<button class="btn ghost sm" data-act="node-net" data-id="${esc(n.node_id)}">${esc(tcT("tcNetwork"))}</button></div></div>`;
}
function tcSourceBadge(source) { return source === "system" ? badge(tcT("sourceSystem"), "info") : ["server", "managed"].includes(source) ? badge(tcT("sourceServer"), "ok") : badge(source || tcT("sourceUnknown"), "muted"); }
// Each surface passes its own admin flag: the terminal centre caches the session read on
// TC.admin, while the overview gates on canManage() and may paint before this view has
// ever mounted. Both come from GET /settings/session, and the route is adminScope anyway.
function tcPowerButtons(n, admin = TC.admin) {
  if (!admin || n.status !== "online") return "";
  const acts = Array.isArray(S.nodePower[n.node_id]) ? S.nodePower[n.node_id] : [];
  // An empty list is the honest answer for a machine that is offline, an agent that
  // predates HOST_ACTION and a host whose logind policy says no — all three get no
  // buttons rather than a button that errors after the confirmation.
  return [["reboot", "node-reboot", "tcReboot", "ghost sm"], ["shutdown", "node-shutdown", "tcShutdown", "danger sm"], ["suspend", "node-suspend", "tcSuspend", "ghost sm"]]
    .filter(([verb]) => acts.includes(verb))
    .map(([, act, key, cls]) => `<button class="btn ${cls}" data-act="${act}" data-id="${esc(n.node_id)}">${esc(tcT(key))}</button>`).join("");
}
const POWER_CONFIRM = {
  reboot: ["tcReboot", "tcRebootConfirm", false],
  shutdown: ["tcShutdown", "tcShutdownConfirm", true],
  suspend: ["tcSuspend", "tcSuspendConfirm", false],
};
async function nodePower(id, action) {
  if (!await terminalRequireAdmin()) return;
  const target = S.nodes.find(x => x.node_id === id) || TC.detail;
  const name = target?.alias || shortId(id);
  const [titleKey, messageKey, danger] = POWER_CONFIRM[action] || POWER_CONFIRM.reboot;
  if (!await confirmDlg({
    title: tcT(titleKey), message: tcT(messageKey, { name }), okText: tcT(titleKey), danger
  })) return;
  try {
    await api("POST", `/nodes/${enc(id)}/power`, { action });
    toast(tcT("tcPowerSent", { name, action: tcT(titleKey) }), "ok");
  } catch (e) {
    toast(tcT("tcPowerFailed", { message: e.message }), "err");
  }
  // The machine is going away, so its capabilities are the first thing to forget:
  // a rebooted terminal comes back with whatever its policy allows at that point.
  delete S.nodePower[id];
  if (S.view === "overview") refreshOverview(); else await refreshTerminalCenter();
}
// Power actions live where the machine they act on is described: the host's detail
// panel in the topology view and the device/terminal tables. The home page used to carry
// a card of its own for the server host, which put a reboot button one scroll away from
// the now-playing strip; the drawer answers the same need with the node named in it.
function terminalPlaySummary(p) {
  if (!p) return `<span class="hint">${esc(tcT("tcPlaybackFailed"))}</span>`;
  return `<span>${esc(p.connected ? p.title ? p.title : tcT(p.state === "paused" ? "tcPaused" : "tcZATNoTrack") : tcT("tcZATDisconnected"))}</span><span class="hint">${esc([p.artist, p.album].filter(Boolean).join(" · "))}</span>`;
}
function terminalPlaybackSection(n) {
  const id = n.node_id, devices = S.nodeDevs[id];
  if (!Array.isArray(devices)) return empty("box", tcT("tcDevsNotLoaded"), "", true);
  if (!devices.length) return empty("box", tcT("tcNoDevs"), "", true);
  return tcDeviceTable(n, devices, { playStates: S.nodePlay }) + (n.active_proto ? `<p class="hint">${esc(tcT("tcActiveProtocol", { protocol: n.active_proto }))}</p>` : "");
}
async function openTerminalAdvanced() {
  closeDrawer();
  openModal(tcT("tcAdvancedTitle"), `<div id="tc-advanced"><p class="hint">${esc(tcT("tcGlobalMaintenanceNote"))}</p><div class="d-sec"><span class="lbl">${esc(tcT("tcAgentPolicy"))}</span><div id="upd-body" data-update-scope="fleet"><div id="upd-policy"></div><div id="upd-fleet" class="mt16"></div></div></div><div class="d-sec"><span class="lbl">${esc(tcT("tcPackagesSection"))}</span><div class="acts"><button class="btn ghost sm" data-act="tc-packages">${esc(tcT("tcManagePackages"))}</button></div></div></div>`, `<button class="btn ghost" data-act="modal-close">${esc(tcT("close"))}</button>`, { onClose: () => stopPoll("tc:advanced") });
  const root = $("#tc-advanced");
  await refreshUpdate();
  if ($("#tc-advanced") !== root) return;
  // Staged rollouts stay on the backend — the batches they created are still part of task
  // history — but this build offers no way to start or advance one from here, so the modal
  // reads only what it can act on. The packages view loads the BOM catalog itself.
  poll("tc:advanced", refreshUpdateLive, 4000);
}
async function upgradeTerminalNodes(ids) {
  if (!await terminalRequireAdmin()) return;
  const target = tcTargetVersion();
  const list = (ids || []).map(id => S.nodes.find(n => n.node_id === id)).filter(n => n && !n.local && tcOutdated(n));
  if (!list.length) { toast(tcT("tcUpToDate"), "info"); return; }
  const names = list.map(n => n.alias || shortId(n.node_id)).join(" / ");
  const flavors = [...new Set(list.map(tcFlavorLabel))].join(" / ");
  const ok = await confirmDlg({
    title: tcT("tcUpgrade"),
    message: tcT("tcUpgradeConfirm", { name: names, current: list[0].agent_version || tcT("unknown"), target, flavor: flavors }),
    okText: tcT("tcUpgrade"), danger: false
  });
  if (!ok) return;
  for (const n of list) {
    try {
      await api("POST", `/nodes/${enc(n.node_id)}/upgrade`);
      toast(tcT("tcUpgradeStarted", { name: n.alias || shortId(n.node_id), version: target }), "ok");
    } catch (e) {
      toast(tcT("tcUpgradeFailed", { message: e.message }), "err");
    }
  }
  await refreshTerminalCenter();
  tcWatchUpgrades();
}
function tcWatchUpgrades() {
  stopPoll("tc:upgrades");
  const pending = () => (S.upd.fleet?.nodes || []).some(r => ["upgrading", "pending"].includes(r.state));
  if (!pending()) return;
  poll("tc:upgrades", async () => {
    await refreshTerminalCenter();
    if (!pending()) stopPoll("tc:upgrades");
  }, 4000);
}
async function terminalRequireAdmin() {
  const root = $("#terminal-center"), epoch = TC.epoch, access = TC.discovery;
  const current = () => TC.epoch === epoch && TC.discovery === access && (!root || tcHere(root, epoch));
  try {
    const session = await readSession();
    if (!current()) return false;
    TC.admin = session?.authenticated === true;
  } catch (e) {
    if (!current()) return false;
    tcClearDiscovery(); toast(tcT("tcSessionFailed", { message: e.message }), "err"); paintTerminalCenter(); return false;
  }
  if (!TC.admin) { tcClearDiscovery(); toast(tcT("tcAdminRequired"), "warn"); paintTerminalCenter(); }
  return TC.admin;
}
async function tcOpenTerminalPlayer(id, preferredKey = "") {
  if (!preferredKey || playbackNodeID(preferredKey) !== id) { toast(tcT("tcNoPlayableDevices"), "warn"); return; }
  let device = availablePlaybackDevice(preferredKey);
  if (!device && typeof refreshPlayerBar === "function") {
    try { await refreshPlayerBar(); }
    catch (e) { toast(tcT("tcNoPlayableDevices"), "warn"); return; }
  }
  device = availablePlaybackDevice(preferredKey);
  if (!device || device.node_id !== id) { toast(tcT("tcNoPlayableDevices"), "warn"); return; }
  closeDrawer();
  await openPlayer(preferredKey);
}
// V9/T22: the agent-logs drawer tails the terminal systemd journal through the
// existing command channel. It follows the OS drawer pattern: POST a command,
// poll the node command list, and render the returned log into the drawer body.
// Old agents reject the unknown command type; that refusal is surfaced as a
// friendly unsupported note instead of the raw error text.
const LOGC = { id: "", busy: false, cmdId: "", tries: 0, err: "", result: "", log: "", unsupported: false };
async function openLogsDrawer(id) {
  LOGC.id = id; LOGC.busy = false; LOGC.cmdId = ""; LOGC.tries = 0; LOGC.err = ""; LOGC.result = ""; LOGC.log = ""; LOGC.unsupported = false;
  openDrawer(tcT("tcAgentLogsTitle"), esc(id), logsBody(), "", { ctx: { kind: "logs", id }, back: { act: "node-open", id }, onClose: () => stopPoll("tc:logs") });
  await runAgentLogs();
}
function logsGuard() { return drawerCtx && drawerCtx.kind === "logs" && drawerCtx.id === LOGC.id; }
function repaintLogs() { if (!logsGuard()) return; setDrawerBody(logsBody()); setDrawerFoot(logsFoot()); }
function logsBody() {
  let h = `<p class="hint">${esc(tcT("tcLogsIntro"))}</p>`;
  if (LOGC.err) h += `<div class="banner err">${icon("alert", 15)}<span>${esc(LOGC.err)}</span></div>`;
  if (LOGC.busy) h += `<div class="waiting"><span class="w-pulse"></span><div><div class="w-txt">${esc(tcT("tcLogsRunning"))}</div></div><span class="spin">${icon("refresh", 16)}</span></div>`;
  if (!LOGC.busy && LOGC.result) {
    if (LOGC.unsupported) h += `<div class="banner warn">${icon("alert", 15)}<span>${esc(tcT("tcLogsUnsupported"))}</span></div>`;
    else {
      h += `<div class="banner ${LOGC.result === "ok" ? "ok" : "err"}">${icon(LOGC.result === "ok" ? "check" : "alert", 15)}<span>${esc(tcT(LOGC.result === "ok" ? "tcLogsOk" : "tcLogsErr"))}</span></div>`;
      if (LOGC.log) h += `<div class="log-box mb12">${esc(LOGC.log)}</div><p class="hint">${esc(tcT("tcLogsRedacted"))}</p>`;
      else if (LOGC.result === "ok") h += empty("activity", tcT("tcLogsEmpty"), "", true);
    }
  }
  return h;
}
function logsFoot() {
  return `<button class="btn ghost" data-act="node-open" data-id="${esc(LOGC.id)}">${esc(tcT("details"))}</button><div class="spacer"></div>` +
    `<button class="btn primary" data-act="tc-logs-refresh" ${LOGC.busy ? "disabled" : ""}>${icon("refresh", 15)} ${esc(tcT("tcLogsFetch"))}</button>`;
}
async function runAgentLogs() {
  if (LOGC.busy) return;
  LOGC.busy = true; LOGC.result = ""; LOGC.log = ""; LOGC.err = ""; LOGC.unsupported = false; LOGC.tries = 0; LOGC.cmdId = "";
  repaintLogs();
  try {
    const c = await api("POST", `/nodes/${enc(LOGC.id)}/commands`, { type: "agent-logs", params: {} });
    LOGC.cmdId = (c && c.id) || "";
    poll("tc:logs", logsPollCmd, 1500);
  } catch (e) {
    LOGC.busy = false; LOGC.err = e.message; repaintLogs(); toast(LOGC.err, "err");
  }
}
async function logsPollCmd() {
  if (!logsGuard() || !LOGC.busy) { stopPoll("tc:logs"); return; }
  LOGC.tries++;
  try {
    const cs = await api("GET", `/nodes/${enc(LOGC.id)}/commands`);
    const list = Array.isArray(cs) ? cs : [];
    const c = list.find(x => x.id === LOGC.cmdId) ||
      list.filter(x => x.type === "agent-logs").sort((a, b) => ts(b.created_at) - ts(a.created_at))[0];
    const st = cmdStatus(c);
    if (st === "ok" || st === "err") {
      stopPoll("tc:logs");
      LOGC.busy = false; LOGC.result = st;
      LOGC.log = (c && c.log) || "";
      // An agent that predates agent-logs answers with a bare refusal log; show
      // the unsupported note and drop the raw text.
      LOGC.unsupported = st === "err" && /unknown command type/i.test(LOGC.log);
      if (LOGC.unsupported) LOGC.log = "";
      repaintLogs();
      toast(tcT(LOGC.unsupported ? "tcLogsUnsupported" : st === "ok" ? "tcLogsOk" : "tcLogsErr"), LOGC.unsupported ? "warn" : st === "ok" ? "ok" : "err");
    } else if (LOGC.tries > 80) {
      stopPoll("tc:logs"); LOGC.busy = false;
      LOGC.err = tcT("tcLogsTimeout"); repaintLogs();
    }
  } catch (e) { /* transient poll errors keep the loop alive */ }
}
Object.assign(ACT, {
  "tc-dev-expand": ds => { const id = ds.id; if (TC.expanded.has(id)) TC.expanded.delete(id); else TC.expanded.add(id); paintNodeTable(); },
  "tc-history-retry": ds => tcLoadHistory(ds.id),
  "tc-goto": () => { TC.tab = "nodes"; setView("devices"); },
  "tc-login": () => openSettings("authorization"),
  "tc-license-settings": () => openSettings("authorization"),
  "tc-discovery-refresh": () => refreshTerminalCenter(),
  "tc-discovery-claim": ds => tcDiscoveryAction(ds.id, "claim"),
  "tc-discovery-ignore": ds => tcDiscoveryAction(ds.id, "ignore"),
  "tc-network-search": () => searchTerminalNetwork(),
  "tc-network-refresh": () => refreshTerminalNetwork(),
  "tc-network-ignore": ds => tcNetworkAction(tcNetworkRow(ds.id), "ignore"),
  "tc-airplay-pair": ds => tcAirPlayPair(ds.id),
  "tc-airplay-pin": ds => tcAirPlaySendPIN(ds.id),
  "tc-airplay-cancel": ds => tcAirPlayCancelPair(ds.id),
  "tc-airplay-password": ds => tcAirPlayPassword(ds.id),
  "tc-airplay-password-save": ds => tcAirPlaySavePassword(ds.id),
  "tc-airplay-compat": ds => tcAirPlayCompat(ds.id),
  "tc-airplay-unpair": ds => tcAirPlayUnpair(ds.id),
  "tc-network-forget": async ds => {
    const r = tcNetworkRow(ds.id);
    const ok = await confirmDlg({
      title: tcT("tcNetworkForgetTitle"),
      message: tcT("tcNetworkForgetMsg", { name: r?.name || shortId(ds.id) }),
      okText: tcT("tcNetworkForget"),
    });
    if (ok) await tcNetworkAction(r, "forget");
  },
  "tc-packages": () => { closeModal(); setView("packages"); },
  "tc-chain-check": () => tcChainCheck(),
  "tc-tab": ds => setTerminalTab(ds.tab),
  "tc-install": ds => openTerminalInstall((ds.id ? [ds.id] : Array.from(S.sel)).filter(id => id !== "local" && S.nodes.some(n => n.node_id === id && !n.local))),
  "node-upgrade": ds => upgradeTerminalNodes([ds.id]),
  "node-reboot": ds => nodePower(ds.id, "reboot"),
  "node-logs": ds => openLogsDrawer(ds.id),
  "tc-logs-refresh": () => runAgentLogs(),
  "node-shutdown": ds => nodePower(ds.id, "shutdown"),
  "node-suspend": ds => nodePower(ds.id, "suspend"),
  "node-upgrade-selected": () => upgradeTerminalNodes(Array.from(S.sel)),
  "node-upgrade-all": () => upgradeTerminalNodes(S.nodes.filter(n => !n.local && tcOutdated(n) && n.status === "online" && n.authorized !== false).map(n => n.node_id)),
  "node-delete": async ds => {
    if (ds.id === "local" || S.nodes.find(x => x.node_id === ds.id)?.local) return;
    const n = S.nodes.find(x => x.node_id === ds.id);
    const okc = await confirmDlg({ title: tcT("tcDeleteTitle"), message: tcT("tcDeleteMsg", { name: n?.alias || shortId(ds.id) }), okText: tcT("tcDelete") });
    if (okc) await deleteNodes([ds.id]);
  },
  "tc-tasks": ds => showTerminalTasks(ds.id || ""),
  "tc-page": ds => { TC.page = Math.max(1, TC.page + Number(ds.dir)); paintTerminalTasks(); },
  "tc-task-open": ds => openTerminalTask(ds.kind, ds.id),
  "tc-advanced": () => openTerminalAdvanced(),
  "tc-detail-tab": ds => { if (TC.detail && ["overview", "services", "maintenance"].includes(ds.tab)) { TC.detailTab = ds.tab; setDrawerBody(nodeDrawerBody(TC.detail, S.nodeApps[TC.detail.node_id])); } },
  "tc-dev-rename": ds => {
    const d = (S.nodeDevs[ds.id] || []).find(x => x.hw === ds.hw);
    TC.devEdit = { id: ds.id, hw: ds.hw, value: d?.name || "" };
    paintNodeTable();
    const input = Array.from($("#nd-table")?.querySelectorAll(".tc-dev-input") || []).find(x => x.dataset.id === ds.id && x.dataset.hw === ds.hw);
    if (input) input.focus({ preventScroll: true });
  },
  "tc-dev-rename-cancel": () => { TC.devEdit = null; paintNodeTable(); },
  "tc-dev-rename-save": async (ds, el) => {
    const input = el.closest("tr")?.querySelector(".tc-dev-input");
    const name = String(input ? input.value : TC.devEdit?.value || "").trim();
    await api("PATCH", `/nodes/${enc(ds.id)}/devices/${enc(ds.hw)}`, { name });
    TC.devEdit = null;
    toast(tcT("tcDevRenamed"), "ok");
    await refreshTerminalCenter();
  }
});
CHG["tc-dev-dsd"] = async (el, ds) => {
  await api("PATCH", `/nodes/${enc(ds.id)}/devices/${enc(ds.hw)}/dsd`, { mode: el.value });
  const d = (S.nodeDevs[ds.id] || []).find(x => x.hw === ds.hw);
  if (d) d.dsd_mode = el.value;
  toast(tcT("tcDsdMode") + ": " + tcT(el.value === "dop" ? "tcDsdDop" : "tcDsdPcm"), "ok");
};
CHG["tc-task-filter"] = (el, ds) => { const key = { node: "taskNode", type: "taskType", state: "taskState" }[ds.key]; if (key) { TC[key] = el.value; TC.page = 1; paintTerminalTasks(); } };
for (const action of ["wz-open", "wz-next", "wz-reissue", "wz-auth", "node-console", "node-auth", "node-revoke", "node-delete", "bulk-auth", "bulk-revoke", "bulk-delete", "cfg-save", "cfg-delete", "cfg-auth", "cfg-revoke", "os-check", "os-upgrade", "net-run", "node-logs", "tc-logs-refresh", "job-advance", "job-rb-complete", "upd-converge", "upd-retry"]) {
  const run = ACT[action];
  ACT[action] = async (...args) => {
    if (tcActive()) {
      const root = $("#terminal-center"), epoch = TC.epoch;
      if (!await terminalRequireAdmin() || !tcHere(root, epoch)) return;
    }
    return run(...args);
  };
}
for (const change of ["upd-policy"]) {
  const run = CHG[change];
  CHG[change] = async (el, ds) => {
    if (tcActive()) {
      const root = $("#terminal-center"), epoch = TC.epoch;
      const allowed = await terminalRequireAdmin();
      if (!tcHere(root, epoch) || !el.isConnected) return;
      if (!allowed) { paintUpdatePolicy(true); return; }
    }
    return run(el, ds);
  };
}
