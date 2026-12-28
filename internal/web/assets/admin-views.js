"use strict";
/* 阶段 D2c (方案 §6): 管理视图簇从 app.js 迁入，随 admin 懒包
   （LAZY_BUNDLES.admin）在首次进入 设置 / 授权 / 审计 时注入，位置在
   i18n-settings-admin.js 之后、settings.js 之前，所以控制台读到的仍是本文件的
   全局。经典脚本共享全局契约见方案文档：本文件只声明 app.js 里已彻底删除的
   符号（重复的顶层 const/let 会是 SyntaxError），反向调用主干 helpers
   （api / appT / tile / openModal / drawer / S / canManage 等）在点击时才解析。
   覆盖 CATALOG（应用 / 导入 / 版本 / BOM / apt 源）、KEYS & LICENSE、
   AUDIT、ALERTS 四簇；例外留在主干：tcManage（终端侧也调用）、
   nodeAuth（终端瓦片与向导都要用）、jobs 与 update/fleet 簇。 */

function shellCatalog() {
  const manage = tcManage();
  return `<section class="card stagger" style="--i:0">
      ${secHead(`${icon("box", 17)} ${appH("m369")}`, manage ? `<button class="btn ghost sm" data-act="apt-sources">${icon("globe", 14)} ${appH("m532")}</button><button class="btn primary sm" data-act="app-create">${icon("plus", 14)} ${appH("m370")}</button>` : "")}
      <div id="cat-apps"></div>
    </section>
    <div id="bom-report"></div>
    <details class="settings-advanced mt16 stagger" style="--i:1">
      <summary>${icon("layers", 16)} ${appH("m956")}</summary>
      <section class="card mt12">
        ${secHead(`${icon("layers", 17)} ${appH("m371")}`, manage ? `<button class="btn ghost sm" data-act="bom-import">${icon("upload", 14)} ${appH("m372")}</button><button class="btn primary sm" data-act="bom-new">${icon("plus", 14)} ${appH("m373")}</button>` : "")}
        <div id="cat-boms"></div>
      </section>
    </details>`;
}
async function refreshCatalog() {
  const apps = await api("GET", "/apps");
  S.apps = Array.isArray(apps) ? apps : [];
  const boms = await api("GET", "/boms").catch(() => []);
  S.boms = Array.isArray(boms) ? boms : [];
  const pub = await api("GET", "/boms?status=published").catch(() => []);
  S.pubBoms = Array.isArray(pub) ? pub : [];
  paintApps(); paintBoms();
}
function appOriginBadge(origin) {
  const map = { distro: ["m934", "ok"], vendor: ["m935", "info"], self: ["m936", "warn"] };
  const m = map[origin] || map.self;
  return badge(appT(m[0]), m[1]);
}
function paintApps() {
  const el = $("#cat-apps"); if (!el) return;
  const list = S.apps.filter(a => hit(a.app_id, a.name, a.category, a.upstream, a.license, a.role, a.archs, a.notes));
  if (!list.length) {
    el.innerHTML = empty("box", S.apps.length ? appT("m374") : appT("m375"),
      S.apps.length || !tcManage() ? "" : `<button class="btn primary" data-act="app-create">${icon("plus", 15)} ${appH("m370")}</button>`);
    return;
  }
  const card = (a, i) => `
    <div class="card lift app-card stagger" style="--i:${i % 9}" data-act="app-open" data-id="${esc(a.app_id)}" role="button" tabindex="0">
      <div class="app-top"><span class="app-name">${esc(a.name || a.app_id)}</span>${catBadge(a.category)}</div>
      ${a.role ? `<div class="app-meta mt8">${esc(a.role)}</div>` : ""}
      <div class="app-meta"><span class="tag-mono">${esc(a.app_id)}</span>${appOriginBadge(a.origin)}${a.self_build_required ? badge(appT("m376"), "warn") : ""}${a.maintainer_state === "inactive" ? badge(appT("m377"), "err") : ""}</div>
      ${a.archs ? `<div class="app-meta mt8">${icon("cpu", 13)} <span class="mono">${esc(a.archs)}</span></div>` : ""}
      <div class="app-meta mt8">${icon("globe", 13)} ${esc(a.upstream || "—")} · ${esc(a.license || "—")}</div>
      ${a.notes ? `<div class="app-meta mt8 txt-faint">${esc(a.notes)}</div>` : ""}
      <div class="app-meta mt8">${appH("m378")} <span class="mono">${esc(a.default_channel || "stable")}</span><div class="spacer"></div><span class="txt-faint">${appH("m379")} ${icon("chevR", 13)}</span></div>
    </div>`;
  const pub = list.filter(a => a.origin === "distro" || a.origin === "vendor");
  const self = list.filter(a => !(a.origin === "distro" || a.origin === "vendor"));
  const group = (title, hint, items) => `<div class="settings-card-head mt16"><h3>${title} <span class="txt-faint">· ${appN(items.length)}</span></h3></div>
    <div class="f-hint mb12">${hint}</div>` +
    (items.length ? `<div class="grid cols-3">${items.map(card).join("")}</div>` : empty("box", appT("m941"), "", true));
  el.innerHTML = group(appH("m932"), appH("m938"), pub) + group(appH("m933"), appH("m939"), self);
}
const APPV = { id: "", app: null, versions: [], busy: false };
async function openAppModal(id) {
  APPV.id = id; APPV.app = null; APPV.versions = []; APPV.busy = false;
  openModal(`${icon("box", 18)} ${esc(shortId(id))}`, empty("refresh", appT("m380"), "", true), "");
  try {
    const [app, vs] = await Promise.all([api("GET", `/apps/${enc(id)}`), api("GET", `/apps/${enc(id)}/versions`).catch(() => [])]);
    APPV.app = app; APPV.versions = Array.isArray(vs) ? vs : [];
  } catch (e) { closeModal(); toast(e.message, "err"); return; }
  if (!$(".modal") || APPV.id !== id) return;
  setModalBody(appModalBody());
  // A read-only visitor gets no write affordance at all: every one of these calls would
  // come back 需要管理员登录, so the footer only carries the close button for them.
  const manage = tcManage();
  setModalFoot(`${manage ? `<button class="btn ghost" data-act="app-upload" data-id="${esc(id)}">${icon("upload", 15)} ${appH("m381")}</button><button class="btn ghost" data-act="app-import-local" data-id="${esc(id)}">${icon("download", 15)} ${appH("m382")}</button>` : ""}<div class="spacer"></div><button class="btn primary" data-act="modal-close">${appH("m040")}</button>`);
}
function lifecycleLabel(state) {
  return ({ available: appT("m049"), deprecated: appT("m050"), revoked: appT("m051") })[state] || state;
}
function appModalBody() {
  const a = APPV.app || {}, manage = tcManage();
  let h = `<div class="kv mb12">` +
    kvRow(appT("m383"), `<span class="mono">${esc(a.app_id || APPV.id)}</span>`) +
    kvRow(appT("m384"), esc(a.name || "—")) +
    kvRow(appT("m385"), catBadge(a.category)) +
    kvRow(appT("m937"), manage ? `<select class="inp sel-w150" data-change="app-origin" data-id="${esc(APPV.id)}">
      <option value="distro" ${a.origin === "distro" ? "selected" : ""}>${appH("m934")}</option>
      <option value="vendor" ${a.origin === "vendor" ? "selected" : ""}>${appH("m935")}</option>
      <option value="self" ${(a.origin || "self") === "self" ? "selected" : ""}>${appH("m936")}</option>
    </select>` : appOriginBadge(a.origin)) +
    kvRow(appT("m386"), esc(a.upstream || "—")) +
    kvRow(appT("m387"), esc(a.license || "—")) +
    kvRow(appT("m388"), `<span class="mono">${esc(a.default_channel || "stable")}</span>`) +
    kvRow(appT("m389"), a.maintainer_state === "inactive" ? badge(appT("m390"), "err") : badge(appT("m391"), "ok")) +
    `</div><div class="divider"></div><span class="lbl">${appH("m392", { count: appN(APPV.versions.length) })}</span>`;
  if (!APPV.versions.length) return h + empty("upload", appT("m393"), manage ? `<button class="btn primary sm" data-act="app-upload" data-id="${esc(APPV.id)}">${icon("upload", 14)} ${appH("m394")}</button>` : "", true);
  h += `<div class="tbl-wrap mt8"><table class="tbl"><thead><tr><th>${appH("m395")}</th><th>${appH("m223")}</th><th>${appH("m396")}</th><th>${appH("m397")}</th><th>SHA256</th><th>${appH("m398")}</th>${manage ? `<th class="u-right">${appH("m399")}</th>` : ""}</tr></thead><tbody>` +
    APPV.versions.map(v => `<tr>
      <td class="cell-mono">${esc(v.version)}<div class="sub">${esc(v.format || "")}</div></td>
      <td class="cell-mono">${esc(v.arch || "—")}</td>
      <td>${v.signed ? badge(appT("m400"), "ok") : badge(appT("m401"), "warn")}${v.banned ? " " + badge(appT("m402"), "err") : ""}</td>
      <td>${manage ? `<select class="inp sel-w104" data-change="ver-lc" data-id="${esc(APPV.id)}" data-ver="${esc(v.version)}" data-arch="${esc(v.arch)}">
        ${["available", "deprecated", "revoked"].map(s => `<option value="${s}" ${(v.lifecycle || "available") === s ? "selected" : ""}>${lifecycleLabel(s)}</option>`).join("")}
      </select>` : badge(lifecycleLabel(v.lifecycle || "available"), v.lifecycle === "revoked" ? "err" : v.lifecycle === "deprecated" ? "warn" : "ok")}</td>
      <td class="cell-mono sub" title="${esc(v.sha256 || "")}">${esc((v.sha256 || "—").slice(0, 10))}</td>
      <td class="cell-mono sub">${fmtBytes(v.size)}</td>
      ${manage ? `<td class="acts"><button class="btn ${v.banned ? "ghost" : "danger"} xs" data-act="ver-ban" data-id="${esc(APPV.id)}" data-ver="${esc(v.version)}" data-arch="${esc(v.arch)}" data-banned="${v.banned ? "0" : "1"}">${v.banned ? appH("m403") : appH("m404")}</button><button class="btn ghost xs" data-act="ver-del" data-id="${esc(APPV.id)}" data-ver="${esc(v.version)}" data-arch="${esc(v.arch)}" title="${appH("m1006")}" aria-label="${appH("m1006")}">${icon("trash", 14)}</button></td>` : ""}
    </tr>`).join("") + `</tbody></table></div>`;
  return h;
}

/* ---- local vendor package import ---- */
const IMP = { id: "", analysis: null, busy: false, seq: 0 };
function importArchOptions(selected) {
  const archs = ["", "amd64", "arm64", "armhf", "armv7hf", "all"];
  return archs.map(v => `<option value="${v}" ${v === selected ? "selected" : ""}>${v ? v : appH("m990")}</option>`).join("");
}
function importSignatureBadge(a) {
  if (a.signature_provided) return badge(appT("m980"), "info");
  if (a.signature_auto_sign) return badge(appT("m999"), "info");
  if (!a.signature_required) return badge(appT("m1000"), "info");
  return badge(appT("m981"), "warn");
}
function signatureDrawer(id, hint) {
  return `<details class="settings-advanced"><summary>${appH("m998")}</summary>` +
    `<div class="field mt8"><label>${appH("m414")}</label><input id="${id}" type="file" class="inp" accept=".asc,.sig,.gpg"><div class="f-hint">${hint}</div></div>` +
    `</details>`;
}
function importWarning(key) {
  let text;
  switch (key) {
    case "version_unrecognized": text = appT("m984"); break;
    case "arch_unrecognized": text = appT("m985"); break;
    case "archive_scan_truncated": text = appT("m986"); break;
    case "data_archive_missing": text = appT("m987"); break;
    default: text = appT("m993");
  }
  return `<div class="banner warn">${icon("alert", 15)}<span>${esc(text)}</span></div>`;
}
function importFoot(id) {
  const review = !!IMP.analysis;
  const label = IMP.busy ? appH(review ? "m991" : "m973") : appH(review ? "m975" : "m420");
  const disabled = IMP.busy ? "disabled" : "";
  return `<button class="btn ghost" data-act="app-open" data-id="${esc(id)}" ${disabled}>${icon("chevL", 14)} ${appH("m064")}</button>` +
    (review ? `<button class="btn ghost" data-act="app-import-local" data-id="${esc(id)}" ${disabled}>${appH("m976")}</button>` : "") +
    `<div class="spacer"></div><button class="btn primary" id="imp-btn" data-act="app-import-local-submit" data-id="${esc(id)}" ${disabled}>${icon(review ? "check" : "upload", 15)} ${label}</button>`;
}
function importPickerBody(error = "") {
  return `
    <div id="imp-err">${error ? `<div class="banner err">${icon("alert", 15)}<span>${esc(error)}</span></div>` : ""}</div>
    <div class="field"><label>${appH("m406")}</label><input id="imp-file" type="file" class="inp" accept=".deb,.tar.bz2,.tbz2"><div class="f-hint">${appH("m407")} ${appH("m408")}</div></div>
    ${signatureDrawer("imp-sig-file", appH("m415"))}
    <div class="banner info">${icon("shield", 15)}<span>${appH("m419")}</span></div>`;
}
function importReviewBody() {
  const a = IMP.analysis;
  const warnings = (Array.isArray(a.warnings) ? a.warnings : []).map(importWarning).join("");
  const units = Array.isArray(a.units) ? a.units.join(", ") : "";
  const deps = Array.isArray(a.deps_pkgs) ? a.deps_pkgs.join(", ") : "";
  const sigNote = a.signature_required && !a.signature_provided
    ? `<div class="banner ${a.signature_auto_sign ? "info" : "warn"} mb12">${icon(a.signature_auto_sign ? "shield" : "alert", 15)}<span>${appH(a.signature_auto_sign ? "m996" : "m982")}</span></div>`
    : "";
  return `
    <div id="imp-err"></div>
    <div class="banner info mb12">${icon("check", 15)}<span>${appH("m974")}</span></div>
    <div class="kv mb12">
      ${kvRow(appT("m977"), `<span class="mono">${esc(a.filename || "—")}</span>`)}
      ${kvRow(appT("m398"), `<span class="mono">${fmtBytes(a.size)}</span>`)}
      ${kvRow("SHA256", `<span class="mono sub">${esc(a.sha256 || "—")}</span>`)}
      ${kvRow(appT("m978"), esc(fmtTime(a.expires_at)))}
      ${kvRow(appT("m979"), importSignatureBadge(a))}
    </div>
    ${warnings}
    ${sigNote}
    <div class="divider"></div>
    <span class="lbl">${appH("m992")}</span>
    <div class="f-row mt8">
      <div class="field"><label>${appH("m409")}</label><input id="imp-ver" class="inp mono" value="${esc(a.version || "")}" placeholder="${appH("m410")}" maxlength="128"></div>
      <div class="field"><label>${appH("m411")}</label><select id="imp-arch" class="inp">${importArchOptions(a.arch)}</select></div>
    </div>
    <div class="field"><label>${appH("m412")}</label><select id="imp-fmt" class="inp" disabled><option value="tar.bz2" ${a.format === "tar.bz2" ? "selected" : ""}>tar.bz2</option><option value="deb" ${a.format === "deb" ? "selected" : ""}>${appH("m413")}</option></select></div>
    ${signatureDrawer("imp-sig-file", appH("m983"))}
    <div class="field"><label>systemd units</label><input id="imp-units" class="inp mono" value="${esc(units)}" placeholder="${appH("m416")}"></div>
    <div class="field"><label>${appH("m417")}</label><input id="imp-deps" class="inp mono" value="${esc(deps)}" placeholder="${appH("m418")}"></div>`;
}
function setImportBusy(busy) {
  IMP.busy = busy;
  setModalFoot(importFoot(IMP.id));
  const btn = $("#imp-btn");
  if (!btn) return;
  btn.disabled = busy;
  const review = !!IMP.analysis;
  btn.innerHTML = `${icon(review ? "check" : "upload", 15)} ${appH(busy ? (review ? "m991" : "m973") : (review ? "m975" : "m420"))}`;
}
function openImportLocal(id) {
  IMP.id = id; IMP.analysis = null; IMP.busy = false; IMP.seq++;
  openModal(`${icon("download", 18)} ${appH("m405", { id: shortId(id) })}`, importPickerBody(), importFoot(id), { narrow: true });
}
async function submitImportLocal(id) {
  if (IMP.busy || IMP.id !== id) return;
  const seq = IMP.seq, modal = modalSeq;
  const fail = m => { const err = $("#imp-err"); if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  if (!IMP.analysis) {
    const input = $("#imp-file"), file = input && input.files && input.files[0];
    if (!file) return fail(appT("m421"));
    if (file.size > 512 * 1024 * 1024) return fail(appT("m988"));
    const sigInput = $("#imp-sig-file"), sig = sigInput && sigInput.files && sigInput.files[0];
    if (sig && sig.size > 1024 * 1024) return fail(appT("m989"));
    const fd = new FormData();
    fd.append("artifact", file);
    if (sig) fd.append("signature", sig);
    setImportBusy(true);
    try {
      const analysis = await apiForm(`/apps/${enc(id)}/versions/import-upload`, fd, { timeout: 600000 });
      if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
      IMP.analysis = analysis;
      setModalBody(importReviewBody());
      setModalFoot(importFoot(id));
      setImportBusy(false);
    } catch (e) {
      if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
      setImportBusy(false);
      fail(e.message);
    }
    return;
  }

  const version = val("imp-ver").trim(), arch = val("imp-arch"), format = IMP.analysis.format;
  if (!version) return fail(appT("m422"));
  if (!arch) return fail(appT("m990"));
  const sigInput = $("#imp-sig-file"), sig = sigInput && sigInput.files && sigInput.files[0];
  if (sig && sig.size > 1024 * 1024) return fail(appT("m989"));
  const meta = {
    token: IMP.analysis.token, version, arch, format, lifecycle: "available", capabilities: [],
    units: splitList(val("imp-units")),
    deps_pkgs: val("imp-deps").split(/[,，]/).map(x => x.trim()).filter(Boolean),
    occupies_dac: false, airplay2_enabled: false
  };
  setImportBusy(true);
  try {
    let v;
    if (sig) {
      const fd = new FormData();
      fd.append("meta", JSON.stringify(meta));
      fd.append("signature", sig);
      v = await apiForm(`/apps/${enc(id)}/versions/import-upload/commit`, fd, { timeout: 120000 });
    } else {
      v = await api("POST", `/apps/${enc(id)}/versions/import-upload/commit`, meta, { timeout: 120000 });
    }
    if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
    toast(appT("m423", { version: v.version, value: v.arch }), "ok");
    IMP.analysis = null; IMP.busy = false;
    openAppModal(id);
  } catch (e) {
    if (seq !== IMP.seq || modal !== modalSeq || IMP.id !== id) return;
    setImportBusy(false);
    if (e.code === "import_upload_expired" || e.code === "import_upload_token_invalid") {
      IMP.analysis = null;
      setModalBody(importPickerBody(e.message));
      setModalFoot(importFoot(id));
      return;
    }
    fail(e.message);
  }
}

/* ---- app create / upload ---- */
function openCreateApp() {
  openModal(`${icon("plus", 18)} ${appH("m370")}`, `
    <div id="ap-err"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m424")}</label><input id="ap-id" class="inp mono" placeholder="${appH("m425")}" maxlength="64"><div class="f-hint">${appH("m426")}</div></div>
      <div class="field"><label>${appH("m427")}</label><input id="ap-name" class="inp" placeholder="${appH("m428")}" maxlength="80"></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m385")}</label><select id="ap-cat" class="inp"><option value="renderer">${appH("m041")}</option><option value="dependency">${appH("m042")}</option><option value="tool">${appH("m043")}</option></select></div>
      <div class="field"><label>${appH("m937")}</label><select id="ap-origin" class="inp"><option value="self">${appH("m936")}</option><option value="distro">${appH("m934")}</option><option value="vendor">${appH("m935")}</option></select></div>
      <div class="field"><label>${appH("m388")}</label><select id="ap-channel" class="inp"><option value="stable">stable</option><option value="beta">beta</option><option value="nightly">nightly</option></select></div>
    </div>
    <div class="field"><label>${appH("m429")}</label><input id="ap-up" class="inp mono" placeholder="https://…"></div>
    <div class="field"><label>${appH("m430")}</label><input id="ap-lic" class="inp" placeholder="${appH("m431")}"></div>
    <div class="field"><label>${appH("compRole")}</label><input id="ap-role" class="inp" maxlength="120" placeholder="${appH("compRole")}"></div>
    <div class="field"><label>${appH("compArchs")}</label><input id="ap-archs" class="inp mono" maxlength="120" placeholder="x86_64 / arm64 / armhf"></div>
    <div class="field"><label>${appH("compNotes")}</label><input id="ap-notes" class="inp" maxlength="200"></div>
    <div class="divider"></div>
    <div class="field"><label>${appH("m1009")}</label><input id="ap-pkg" class="inp mono" maxlength="80" placeholder="${appH("m1010")}"><div class="f-hint">${appH("m1011")}</div><div class="f-hint">${appH("m1012")}</div><div class="f-hint" id="ap-src-note">${aptDistroNote()}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="app-create-submit">${icon("check", 15)} ${appH("m432")}</button>`, { narrow: true });
  preloadAptSources();
}
// Installer sources keep their own modal, opened from the button next to 添加组件. The create form
// only borrows their codenames, so it reads the list once to make its hint true.
function aptSourceDistros() {
  const out = [];
  for (const s of S.aptSources || []) {
    for (const d of s.distros || []) {
      const v = String(d).toLowerCase();
      if (!out.includes(v)) out.push(v);
    }
  }
  return out;
}
function aptDistroNote() {
  const distros = aptSourceDistros();
  return distros.length ? appH("m1014", { list: distros.join(" · ") }) : appH("m1015");
}
async function preloadAptSources() {
  const note = () => { const el = $("#ap-src-note"); if (el) el.innerHTML = aptDistroNote(); };
  if (!tcManage()) return;
  if (Array.isArray(S.aptSources)) return note();
  try {
    const sources = await api("GET", "/apt-sources");
    if (!Array.isArray(sources)) throw new Error(appT("m534"));
    S.aptSources = sources;
  } catch (e) {
    return;
  }
  note();
}
async function submitCreateApp() {
  const err = $("#ap-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const id = val("ap-id").trim(), name = val("ap-name").trim(), pkg = val("ap-pkg").trim();
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(id)) return fail(appT("m433"));
  if (!name) return fail(appT("m434"));
  try {
    await api("POST", "/apps", { app_id: id, name, category: val("ap-cat"), origin: val("ap-origin"), upstream: val("ap-up").trim(), license: val("ap-lic").trim(), default_channel: val("ap-channel"), maintainer_state: "active", role: val("ap-role").trim(), archs: val("ap-archs").trim(), notes: val("ap-notes").trim() });
    toast(appT("m435", { id: id }), "ok");
    if (pkg) {
      const distros = aptSourceDistros();
      try {
        await api("POST", `/apps/${enc(id)}/versions`, {
          version: "apt", arch: "all", format: "apt", apt_package: pkg,
          distro_support: distros.length ? distros : ["bookworm", "trixie", "bullseye"], signed: true
        });
        toast(appT("m1013", { name: pkg }), "ok");
      } catch (e2) { toast(appT("m1016", { msg: e2.message }), "err"); }
    }
    await refreshCatalog(); openAppModal(id);
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
const UP = { id: "", busy: false };
function openUpload(id) {
  UP.id = id; UP.busy = false;
  openModal(`${icon("upload", 18)} ${appH("m436", { id: shortId(id) })}`, `
    <div id="up-err"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m437")}</label><input id="up-ver" class="inp mono" placeholder="${appH("m438")}" maxlength="40"></div>
      <div class="field"><label>${appH("m411")}</label><select id="up-arch" class="inp"><option>amd64</option><option>arm64</option><option>armhf</option><option>armv7hf</option></select></div>
    </div>
    <div class="f-row">
      <div class="field"><label>${appH("m439")}</label><select id="up-format" class="inp"><option value="deb">deb</option><option value="rpm">rpm</option><option value="tar">${appH("m440")}</option><option value="binary">${appH("m441")}</option></select></div>
      <div class="field"><label>${appH("m397")}</label><select id="up-lc" class="inp"><option value="available">${appH("m049")}</option><option value="deprecated">${appH("m050")}</option></select></div>
    </div>
    <div class="field"><label>${appH("m442")}</label><input id="up-file" type="file" class="inp"></div>
    ${signatureDrawer("up-sig", appH("m1001"))}
    <div class="field"><label>${appH("m444")}</label><input id="up-caps" class="inp mono" placeholder="airplay, raop"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m445")}</label><input id="up-units" class="inp mono" placeholder="shairport-sync.service"></div>
      <div class="field"><label>${appH("m446")}</label><input id="up-deps" class="inp mono" placeholder="libasound2, avahi-daemon"></div>
    </div>
    <div class="f-row mb12">
      <label class="switch"><input type="checkbox" id="up-dac"><span class="track"></span><span class="sw-lbl">${appH("m447")}</span></label>
      <label class="switch"><input type="checkbox" id="up-ap2"><span class="track"></span><span class="sw-lbl">${appH("m448")}</span></label>
    </div>
    <div class="banner info">${icon("shield", 15)}<span>${appH("m449")}</span></div>`,
    `<button class="btn ghost" data-act="app-open" data-id="${esc(id)}">${icon("chevL", 14)} ${appH("m064")}</button><div class="spacer"></div><button class="btn primary" data-act="up-submit" id="up-btn">${icon("upload", 15)} ${appH("m450")}</button>`, { narrow: true });
}
async function submitVersion() {
  if (UP.busy) return;
  const err = $("#up-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const version = val("up-ver").trim(), arch = val("up-arch");
  const f = $("#up-file"), file = f && f.files && f.files[0];
  if (!version) return fail(appT("m451"));
  if (!file) return fail(appT("m452"));
  const meta = {
    version, arch, format: val("up-format"), lifecycle: val("up-lc") || "available",
    capabilities: splitList(val("up-caps")), units: splitList(val("up-units")), deps_pkgs: splitList(val("up-deps")),
    occupies_dac: checked("up-dac"), airplay2_enabled: checked("up-ap2")
  };
  const fd = new FormData();
  fd.append("meta", JSON.stringify(meta));
  fd.append("artifact", file, file.name);
  const sf = $("#up-sig"), sig = sf && sf.files && sf.files[0];
  if (sig) fd.append("signature", sig, sig.name);
  UP.busy = true;
  const btn = $("#up-btn"); if (btn) { btn.disabled = true; btn.innerHTML = `<span class="spin">${icon("refresh", 15)}</span> ${appH("m453")}`; }
  try {
    await apiForm(`/apps/${enc(UP.id)}/versions`, fd, { timeout: 120000 });
    toast(appT("m454", { version: version, value: arch }), "ok");
    const id = UP.id; UP.busy = false;
    await refreshCatalog(); openAppModal(id);
  } catch (e) {
    UP.busy = false; fail(e.message); toast(e.message, "err");
    if (btn) { btn.disabled = false; btn.innerHTML = `${icon("upload", 15)} ${appH("m450")}`; }
  }
}
async function verBan(ds) {
  if (!tcManage()) return;
  const id = ds.id, ver = ds.ver, arch = ds.arch, banned = ds.banned === "1";
  if (banned) {
    const ok = await confirmDlg({ title: appT("m455"), message: appT("m456", { id: id, version: ver, value: arch }), okText: appT("m404") });
    if (!ok) return;
  }
  try {
    await api("POST", `/apps/${enc(id)}/versions/${enc(ver)}/${enc(arch)}/ban`, { banned });
    const v = APPV.versions.find(x => x.version === ver && x.arch === arch); if (v) v.banned = banned;
    if ($(".modal") && APPV.id === id) setModalBody(appModalBody());
    toast(banned ? appT("m457") : appT("m458"), "ok");
  } catch (e) { toast(e.message, "err"); }
}
async function verDel(ds) {
  if (!tcManage()) return;
  const id = ds.id, ver = ds.ver, arch = ds.arch;
  const ok = await confirmDlg({ title: appT("m1006", { version: ver, arch: arch }), message: appT("m1007"), okText: appT("m531") });
  if (!ok) return;
  try {
    await api("DELETE", `/apps/${enc(id)}/versions/${enc(ver)}/${enc(arch)}`);
    APPV.versions = APPV.versions.filter(v => !(v.version === ver && v.arch === arch));
    if ($(".modal") && APPV.id === id) setModalBody(appModalBody());
    toast(appT("m1008", { version: ver, arch: arch }), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); }
}
async function verLifecycle(ds, lc) {
  if (!tcManage()) return;
  const id = ds.id, ver = ds.ver, arch = ds.arch;
  try {
    await api("POST", `/apps/${enc(id)}/versions/${enc(ver)}/${enc(arch)}/lifecycle`, { lifecycle: lc });
    const v = APPV.versions.find(x => x.version === ver && x.arch === arch); if (v) v.lifecycle = lc;
    toast(appT("m459", { value: ({ available: appT("m049"), deprecated: appT("m050"), revoked: appT("m051") })[lc] || lc }), "ok");
  } catch (e) { toast(e.message, "err"); if ($(".modal") && APPV.id === id) setModalBody(appModalBody()); }
}
async function setAppOrigin(id, origin) {
  if (!tcManage()) return;
  try {
    const app = await api("PATCH", `/apps/${enc(id)}`, { origin });
    if (APPV.app) APPV.app = app;
    toast(appT("m940"), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); if ($(".modal") && APPV.id === id) setModalBody(appModalBody()); }
}

/* ================= BOM ================= */
function paintBoms() {
  const el = $("#cat-boms"); if (!el) return;
  const list = S.boms.filter(b => hit(b.bom_id, b.role, b.status)).sort((a, b) => a.bom_id === b.bom_id ? b.version - a.version : String(a.bom_id).localeCompare(String(b.bom_id)));
  if (!list.length) {
    el.innerHTML = empty("layers", S.boms.length ? appT("m460") : appT("m461"),
      S.boms.length || !tcManage() ? "" : `<button class="btn primary" data-act="bom-new">${icon("plus", 15)} ${appH("m373")}</button>`);
    return;
  }
  const manage = tcManage();
  el.innerHTML = `<div class="tbl-wrap"><table class="tbl"><thead><tr><th>BOM</th><th>${appH("m462")}</th><th>${appH("m048")}</th><th>${appH("m463")}</th><th>${appH("m464")}</th>${manage ? `<th>${appH("m399")}</th>` : ""}</tr></thead><tbody>` +
    list.map(b => `<tr>
      <td class="cell-mono">${esc(b.bom_id)}<span class="txt-faint">@</span><span class="txt-info">${b.version}</span></td>
      <td>${esc(b.role || "—")}</td>
      <td class="cell-mono sub">${appH("m468", { count: appN((b.apps || []).length) })}</td>
      <td>${b.status === "published" ? badge(appT("m465"), "ok") : badge(appT("m466"), "warn")}</td>
      <td class="sub nowrap">${ago(b.updated_at || b.created_at)}</td>
      ${manage ? `<td class="acts">
        <button class="btn ghost xs" data-act="bom-edit" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${icon("edit", 12)} ${appH("m469")}</button>
        <button class="btn ghost xs" data-act="bom-validate" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m470")}</button>
        ${b.status !== "published" ? `<button class="btn primary xs" data-act="bom-publish" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m467")}</button>` : ""}
        <button class="btn ghost xs" data-act="bom-history" data-id="${esc(b.bom_id)}" title="${appH("m471")}">${icon("audit", 12)} ${appH("m472")}</button>
        <button class="btn ghost xs" data-act="bom-export" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m473")}">${icon("download", 12)}</button>
        <button class="btn ghost xs" data-act="bom-rollback" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m474")}">${icon("undo", 12)}</button>
        <button class="btn danger xs" data-act="bom-delete" data-id="${esc(b.bom_id)}" title="${appH("m1017")}" aria-label="${appH("m1017")}">${icon("trash", 12)}</button>
      </td>` : ""}</tr>`).join("") + `</tbody></table></div>`;
}
const BOMH = { id: "", versions: [] };
async function openBomHistory(id) {
  BOMH.id = id; BOMH.versions = [];
  openModal(`${icon("audit", 18)} ${appH("m475", { id: id })}`, empty("refresh", appT("m476"), "", true),
    `<div class="spacer"></div><button class="btn primary" data-act="modal-close">${appH("m040")}</button>`);
  try {
    const vs = await api("GET", `/boms/${enc(id)}/versions`);
    BOMH.versions = Array.isArray(vs) ? vs : [];
  } catch (e) { closeModal(); toast(e.message, "err"); return; }
  if (!$(".modal") || BOMH.id !== id) return;
  setModalBody(bomHistoryHtml());
}
function bomHistoryHtml() {
  const vs = BOMH.versions;
  if (!vs.length) return empty("layers", appT("m477"));
  return `<div class="tbl-wrap"><table class="tbl"><thead><tr><th>${appH("m395")}</th><th>${appH("m463")}</th><th>${appH("m048")}</th><th>${appH("m464")}</th><th class="u-right">${appH("m399")}</th></tr></thead><tbody>` +
    vs.map(b => `<tr>
      <td class="cell-mono">v<span class="txt-info">${b.version}</span></td>
      <td>${b.status === "published" ? badge(appT("m465"), "ok") : badge(appT("m466"), "warn")}</td>
      <td class="cell-mono sub">${appH("m468", { count: appN((b.apps || []).length) })}</td>
      <td class="sub nowrap">${ago(b.updated_at || b.created_at)}</td>
      <td class="acts">
        <button class="btn ghost xs" data-act="bom-hist" data-do="edit" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${icon("edit", 12)} ${appH("m469")}</button>
        <button class="btn ghost xs" data-act="bom-hist" data-do="validate" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m470")}</button>
        ${b.status !== "published" ? `<button class="btn primary xs" data-act="bom-hist" data-do="publish" data-id="${esc(b.bom_id)}" data-ver="${b.version}">${appH("m467")}</button>` : ""}
        <button class="btn ghost xs" data-act="bom-hist" data-do="export" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m473")}">${icon("download", 12)}</button>
        <button class="btn ghost xs" data-act="bom-hist" data-do="rollback" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m474")}">${icon("undo", 12)} ${appH("m478")}</button>
        <button class="btn danger xs" data-act="bom-ver-delete" data-id="${esc(b.bom_id)}" data-ver="${b.version}" title="${appH("m1020", { version: b.version })}" aria-label="${appH("m1020", { version: b.version })}">${icon("trash", 12)}</button>
      </td></tr>`).join("") + `</tbody></table></div>`;
}
function bomHistAct(ds) {
  closeModal();
  const d = { id: ds.id, ver: ds.ver };
  if (ds.do === "edit") return openBomEditor(ds.id, ds.ver);
  if (ds.do === "validate") return bomValidate(d);
  if (ds.do === "publish") return bomPublish(d);
  if (ds.do === "export") return bomExport(d);
  if (ds.do === "rollback") return bomRollback(d);
}
function reportHtml(rep) {
  const errs = (rep && rep.errors) || [], warns = (rep && rep.warnings) || [];
  let h = `<div class="report">`;
  if (!errs.length && !warns.length) h += `<div class="line ok">${icon("check", 14)}<span>${appH("m479")}</span></div>`;
  errs.forEach(x => h += `<div class="line err">${icon("alert", 14)}<span>${esc(x)}</span></div>`);
  warns.forEach(x => h += `<div class="line warn">${icon("info", 14)}<span>${esc(x)}</span></div>`);
  return h + `</div>`;
}
function showBomReport(title, rep) {
  const el = $("#bom-report");
  if (el) el.innerHTML = `<section class="card mt16"><div class="sec-head"><div class="sec-title">${icon("shield", 16)} ${esc(title)}</div><div class="spacer"></div><button class="icon-btn" data-act="bom-report-close" aria-label="${appH("m040")}">${icon("x", 16)}</button></div>${reportHtml(rep)}</section>`;
  else openModal(`${icon("shield", 18)} ${esc(title)}`, reportHtml(rep), `<div class="spacer"></div><button class="btn primary" data-act="modal-close">${appH("m040")}</button>`, { narrow: true });
}
async function bomValidate(ds) {
  try {
    const rep = await api("POST", `/boms/${enc(ds.id)}/versions/${enc(ds.ver)}/validate?arch=amd64`);
    showBomReport(appT("m480", { id: ds.id, version: ds.ver }), rep);
    toast((rep && rep.errors && rep.errors.length) ? appT("m481") : appT("m482"), (rep && rep.errors && rep.errors.length) ? "warn" : "ok");
  } catch (e) { toast(e.message, "err"); }
}
async function bomPublish(ds) {
  const ok = await confirmDlg({ title: appT("m483"), message: appT("m484", { id: ds.id, version: ds.ver }), okText: appT("m467"), danger: false });
  if (!ok) return;
  try {
    const r = await api("POST", `/boms/${enc(ds.id)}/versions/${enc(ds.ver)}/publish?arch=amd64`);
    toast(appT("m485", { id: ds.id, version: ds.ver }), "ok");
    showBomReport(appT("m486", { id: ds.id, version: ds.ver }), r && r.report);
    await refreshCatalog();
  } catch (e) {
    toast(e.message, "err");
    if (e.data && e.data.report) showBomReport(appT("m487", { id: ds.id, version: ds.ver }), e.data.report);
  }
}
function openBomImport() {
  openModal(`${icon("upload", 18)} ${appH("m488")}`, `
    <div id="bi-err"></div>
    <div class="field"><label>${appH("m489")}</label><input id="bi-file" type="file" class="inp" data-change="bi-file" accept=".json,application/json"></div>
    <div class="field"><label>BOM JSON *</label><textarea id="bi-json" class="inp" rows="12" placeholder='{"bom_id":"hifi-default","role":"renderer","apps":[{"app_id":"shairport-sync","version":"4.3.2"}]}'></textarea><div class="f-hint">${appH("m490")}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn primary" data-act="bom-import-submit">${icon("upload", 15)} ${appH("m372")}</button>`, { narrow: true });
}
async function submitBomImport() {
  const err = $("#bi-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  let obj;
  try { obj = JSON.parse(val("bi-json")); } catch (e) { return fail(appT("m491") + e.message); }
  const bom = obj && obj.bom && typeof obj.bom === "object" ? obj.bom : obj;
  if (!bom || !bom.bom_id) return fail(appT("m492"));
  try {
    const b = await api("POST", "/boms/import", { bom });
    toast(appT("m493", { id: b.bom_id, version: b.version }), "ok");
    closeModal(); await refreshCatalog();
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
async function bomExport(ds) { await download(`/boms/${enc(ds.id)}/versions/${enc(ds.ver)}/export`, `${ds.id}@${ds.ver}.json`); }
async function bomRollback(ds) {
  const ok = await confirmDlg({ title: appT("m495"), message: appT("m496", { id: ds.id, version: ds.ver }), okText: appT("m497"), danger: false });
  if (!ok) return;
  try {
    const b = await api("POST", `/boms/${enc(ds.id)}/rollback`, { version: Number(ds.ver) });
    toast(appT("m498", { id: ds.id, version: ds.ver, version2: b && b.version }), "ok");
    await refreshCatalog();
  } catch (e) { toast(e.message, "err"); }
}
// bomDelete removes a whole template. The server refuses while a terminal, an
// unfinished job or an open rollout still references it, and that refusal is what
// the toast reports, so nothing here tries to predict it.
async function bomDelete(ds) {
  if (!tcManage()) return;
  const ok = await confirmDlg({ title: appT("m1017"), message: appT("m1018", { id: ds.id }), okText: appT("m531"), danger: true });
  if (!ok) return;
  try {
    await api("DELETE", `/boms/${enc(ds.id)}`);
    if ($(".modal") && BOMH.id === ds.id) closeModal();
    toast(appT("m1019", { id: ds.id }), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); }
}
// bomDeleteVersion drops one entry from the history. The version the fleet is
// bound to is refused server-side, so the row simply stays when that happens.
async function bomDeleteVersion(ds) {
  if (!tcManage()) return;
  const ok = await confirmDlg({ title: appT("m1020", { version: ds.ver }), message: appT("m1021", { id: ds.id, version: ds.ver }), okText: appT("m531"), danger: true });
  if (!ok) return;
  try {
    await api("DELETE", `/boms/${enc(ds.id)}/versions/${enc(ds.ver)}`);
    if (BOMH.id === ds.id) {
      BOMH.versions = BOMH.versions.filter(v => String(v.version) !== String(ds.ver));
      if ($(".modal")) {
        if (BOMH.versions.length) setModalBody(bomHistoryHtml());
        else closeModal();
      }
    }
    toast(appT("m1022", { id: ds.id, version: ds.ver }), "ok");
    refreshCatalog().catch(() => {});
  } catch (e) { toast(e.message, "err"); }
}

/* ---- BOM editor ---- */
const BOMD = { id: "", isNew: true, version: 0, busy: false };
async function openBomEditor(id, ver) {
  Object.assign(BOMD, { id: id || "", isNew: !id, version: 0, busy: false });
  let b = null;
  if (id) {
    openModal(`${icon("layers", 18)} ${appH("m499", { id: shortId(id) })}`, empty("refresh", appT("m500"), "", true), "");
    try { b = await api("GET", `/boms/${enc(id)}/versions/${enc(ver)}`); } catch (e) { closeModal(); toast(e.message, "err"); return; }
    if (!$(".modal")) return;
    BOMD.version = b.version;
  }
  const rows = b && (b.apps || []).length ? b.apps.map(a => ({ app_id: a.app_id || "", version: a.version || "", channel: a.channel || "" })) : [{ app_id: "", version: "", channel: "" }];
  const vars = b && b.variables ? JSON.stringify(b.variables, null, 2) : "{}";
  const units = b ? (b.units_enabled || []).join(", ") : "";
  const body = `
    <div id="bom-ed-err"></div>
    <div class="f-row">
      <div class="field"><label>BOM ID *</label><input id="b-id" class="inp mono" maxlength="64" placeholder="${appH("m503")}" value="${esc(b ? b.bom_id : "")}" ${b ? "disabled" : ""}></div>
      <div class="field"><label>${appH("m462")}</label><input id="b-role" class="inp" maxlength="40" placeholder="${appH("m504")}" value="${esc(b ? b.role || "" : "")}"></div>
    </div>
    <div class="banner violet">${icon("info", 15)}<span>${appH("m505")}${b ? appH("m501", { version: b.version, version2: b.version + 1 }) : appH("m502")}${appH("m506")}</span></div>
    <div class="m-sec"><span class="lbl">${appH("m507")}</span>
      <datalist id="app-ids">${S.apps.map(a => `<option value="${esc(a.app_id)}">${esc(a.name || "")}</option>`).join("")}</datalist>
      <div id="bom-rows">${bomRowsHtml(rows)}</div>
      <button class="btn ghost sm" data-act="bom-row-add">${icon("plus", 13)} ${appH("m508")}</button>
    </div>
    <div class="m-sec"><span class="lbl">${appH("m509")}</span>
      <div class="field"><textarea id="b-vars" class="inp" rows="5">${esc(vars)}</textarea><div class="f-hint">${appH("m510")}</div></div>
    </div>
    <div class="m-sec"><span class="lbl">${appH("m511")}</span>
      <div class="field"><input id="b-units" class="inp mono" placeholder="shairport-sync.service, upmpdcli.service" value="${esc(units)}"></div>
    </div>
    <div id="bom-ed-report"></div>`;
  const foot = `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div>` +
    `<button class="btn ghost" data-act="bom-validate-ed">${icon("shield", 14)} ${appH("m512")}</button>` +
    `<button class="btn ghost" data-act="bom-save-ed">${icon("check", 14)} ${appH("m513")}</button>` +
    `<button class="btn primary" data-act="bom-publish-ed">${icon("send", 14)} ${appH("m514")}</button>`;
  if (b) { setModalBody(body); setModalFoot(foot); }
  else openModal(`${icon("plus", 18)} ${appH("m373")}`, body, foot);
}
function bomRowsHtml(rows) {
  return rows.map((r, i) => `<div class="bom-row" data-i="${i}">
    <div class="bom-src-row">
      <input class="inp mono b-app bom-src-app" list="app-ids" placeholder="${appH("m383")}" value="${esc(r.app_id)}">
      <select class="inp b-ch bom-src-ch">
        ${["", "stable", "beta", "nightly"].map(c => `<option value="${c}" ${r.channel === c ? "selected" : ""}>${c || appH("m378")}</option>`).join("")}
      </select>
    </div>
    <input class="inp mono b-ver" placeholder="${appH("m515")}" value="${esc(r.version)}">
    <button class="row-del" data-act="bom-row-del" data-i="${i}" title="${appH("m516")}" aria-label="${appH("m516")}">${icon("x", 14)}</button>
  </div>`).join("");
}
function readBomRows() {
  return $$("#bom-rows .bom-row").map(row => ({
    app_id: ($(".b-app", row) || {}).value || "",
    version: ($(".b-ver", row) || {}).value || "",
    channel: ($(".b-ch", row) || {}).value || ""
  }));
}
function collectBomRows() {
  return readBomRows().filter(r => r.app_id.trim()).map(r => {
    const o = { app_id: r.app_id.trim() };
    if (r.version.trim()) o.version = r.version.trim();
    if (r.channel) o.channel = r.channel;
    return o;
  });
}
function bomRowAdd() { const rows = readBomRows(); rows.push({ app_id: "", version: "", channel: "" }); const el = $("#bom-rows"); if (el) el.innerHTML = bomRowsHtml(rows); }
function bomRowDel(i) { const rows = readBomRows(); rows.splice(i, 1); if (!rows.length) rows.push({ app_id: "", version: "", channel: "" }); const el = $("#bom-rows"); if (el) el.innerHTML = bomRowsHtml(rows); }
async function bomSave(silent) {
  const err = $("#bom-ed-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; throw new Error(m); };
  const id = BOMD.isNew ? val("b-id").trim() : BOMD.id;
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(id)) fail(appT("m517"));
  const apps = collectBomRows();
  if (!apps.length) fail(appT("m518"));
  let variables = {};
  const rawVars = val("b-vars").trim();
  if (rawVars) {
    let obj; try { obj = JSON.parse(rawVars); } catch (e) { fail(appT("m519") + e.message); }
    if (!obj || typeof obj !== "object" || Array.isArray(obj)) fail(appT("m520"));
    for (const k of Object.keys(obj)) variables[k] = String(obj[k] ?? "");
  }
  const payload = { bom_id: id, role: val("b-role").trim(), apps, variables, units_enabled: splitList(val("b-units")) };
  const b = await api("POST", "/boms", payload);
  BOMD.id = b.bom_id; BOMD.version = b.version; BOMD.isNew = false;
  const idEl = $("#b-id"); if (idEl) { idEl.value = b.bom_id; idEl.disabled = true; }
  if (!silent) { toast(appT("m521", { id: b.bom_id, version: b.version }), "ok"); closeModal(); await refreshCatalog(); }
  return b;
}
async function bomValidateEd() {
  if (BOMD.busy) return; BOMD.busy = true;
  try {
    const b = await bomSave(true);
    const rep = await api("POST", `/boms/${enc(b.bom_id)}/versions/${b.version}/validate?arch=amd64`);
    const el = $("#bom-ed-report"); if (el) el.innerHTML = `<span class="lbl">${appH("m522", { version: b.version })}</span>` + reportHtml(rep);
    toast((rep && rep.errors && rep.errors.length) ? appT("m523", { version: b.version }) : appT("m524", { version: b.version }), (rep && rep.errors && rep.errors.length) ? "warn" : "ok");
    await refreshCatalog();
  } catch (e) { toast(e.message, "err"); }
  finally { BOMD.busy = false; }
}
async function bomPublishEd() {
  if (BOMD.busy) return; BOMD.busy = true;
  try {
    const b = await bomSave(true);
    try {
      const r = await api("POST", `/boms/${enc(b.bom_id)}/versions/${b.version}/publish?arch=amd64`);
      toast(appT("m525", { id: b.bom_id, version: b.version }), "ok");
      closeModal(); await refreshCatalog();
      showBomReport(appT("m486", { id: b.bom_id, version: b.version }), r && r.report);
    } catch (e) {
      toast(e.message, "err");
      const el = $("#bom-ed-report");
      if (el) el.innerHTML = `<span class="lbl">${appH("m526", { version: b.version })}</span>` + reportHtml(e.data && e.data.report);
      await refreshCatalog();
    }
  } catch (e) { toast(e.message, "err"); }
  finally { BOMD.busy = false; }
}

/* ================= APT SOURCE MANAGEMENT ================= */
// Sources are a sibling entry next to 添加组件, not a card of their own: they only matter when a
// component is added, so the page keeps one small button and the modal keeps the whole form.
function aptSourceRows() {
  const list = S.aptSources || [];
  if (!list.length) return empty("globe", appT("m527"), "", true);
  return list.map(s => `<div class="key-row">
    <div class="key-ic">${icon("globe", 16)}</div>
    <div class="key-info">
      <div class="key-name">${esc(s.name)} ${(s.distros || []).length ? s.distros.map(d => badge(d, "info")).join(" ") : badge(appT("m528"), "info")}</div>
      <div class="key-fp">${esc(s.url)} · ${esc(s.components || "main")}</div>
      <div class="key-meta">${s.key_url ? appH("m529") + esc(s.key_url) : appH("m530")}</div>
    </div>${tcManage() ? `<button class="row-del" data-act="apt-src-del" data-id="${esc(s.id)}" title="${appH("m531")}">${icon("trash", 15)}</button>` : ""}
  </div>`).join("");
}
async function openAptSources() {
  openModal(`${icon("globe", 18)} ${appH("m532")}`, empty("refresh", appT("m533"), "", true),
    `<button class="btn ghost" data-act="modal-close">${appH("m040")}</button>`,
    // The settings 组件与软件包 card lists the same registry inline; refresh it
    // once the editor closes so the two views never disagree.
    { onClose: () => { if (typeof settingsRefreshAptSources === "function" && typeof settingsHere === "function" && settingsHere()) void settingsRefreshAptSources(); } });
  const root = $("#modal-root .modal");
  try {
    const sources = await api("GET", "/apt-sources");
    if ($("#modal-root .modal") !== root) return;
    if (!Array.isArray(sources)) throw new Error(appT("m534"));
    S.aptSources = sources;
    const manage = tcManage();
    setModalBody(`
    <div id="apt-src-err"></div>
    <div id="apt-src-list">${aptSourceRows()}</div>
    ${manage ? `
    <div class="f-row mt12">
      <div class="field"><label>${appH("m427")}</label><input id="apt-src-name" class="inp" maxlength="80" placeholder="${appH("m535")}"></div>
      <div class="field"><label>${appH("m536")}</label><input id="apt-src-distros" class="inp mono" placeholder="${appH("m537")}"></div>
    </div>
    <div class="field"><label>${appH("m538")}</label><input id="apt-src-url" class="inp mono" placeholder="https://…/debian/"></div>
    <div class="f-row">
      <div class="field"><label>${appH("m539")}</label><input id="apt-src-comp" class="inp mono" placeholder="${appH("m540")}"></div>
      <div class="field"><label>${appH("m541")}</label><input id="apt-src-key" class="inp mono" placeholder="${appH("m542")}"></div>
    </div>` : ""}
    <div class="banner info">${icon("info", 15)}<span>${appH("m543")}</span></div>`);
    setModalFoot(`<button class="btn ghost" data-act="modal-close">${appH("m040")}</button>${manage ? `<div class="spacer"></div><button class="btn primary" data-act="apt-src-add">${icon("plus", 15)} ${appH("m544")}</button>` : ""}`);
  } catch (e) {
    if ($("#modal-root .modal") !== root) return;
    setModalBody(empty("alert", appT("m545") + e.message, `<button class="btn" data-act="apt-sources">${appH("m546")}</button>`, true));
  }
}
async function reloadAptSources() {
  const list = $("#apt-src-list"); if (!list) return;
  const sources = await api("GET", "/apt-sources");
  if (!Array.isArray(sources)) throw new Error(appT("m534"));
  S.aptSources = sources;
  if ($("#apt-src-list") === list) list.innerHTML = aptSourceRows();
}
async function submitAptSource() {
  if (!tcManage()) return;
  const err = $("#apt-src-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const name = val("apt-src-name").trim(), url = val("apt-src-url").trim();
  if (!name) return fail(appT("m547"));
  if (!/^https?:\/\//.test(url)) return fail(appT("m548"));
  try {
    await api("POST", "/apt-sources", {
      name, url, components: val("apt-src-comp").trim(), key_url: val("apt-src-key").trim(),
      distros: splitList(val("apt-src-distros")).map(d => d.toLowerCase())
    });
    toast(appT("m549", { name: name }), "ok");
    for (const id of ["apt-src-name", "apt-src-url", "apt-src-comp", "apt-src-key", "apt-src-distros"]) {
      const el = $("#" + id); if (el) el.value = "";
    }
    await reloadAptSources();
  } catch (e) { fail(e.message); }
}
async function aptSrcDel(id) {
  if (!tcManage()) return;
  const root = $("#modal-root .modal"), list = $("#apt-src-list");
  const s = (S.aptSources || []).find(x => x.id === id);
  const ok = await confirmDlg({ title: appT("m550"), message: appT("m551", { name: s ? s.name : id }), okText: appT("m531") });
  if (!ok) return;
  try {
    await api("DELETE", `/apt-sources/${enc(id)}`);
    toast(appT("m552"), "ok");
    if ($("#modal-root .modal") !== root || $("#apt-src-list") !== list) return;
    await reloadAptSources();
  } catch (e) { toast(e.message, "err"); }
}
/* ================= KEYS & LICENSE ================= */
function shellKeys() {
  return `<div class="grid cols-2">
      <section class="card stagger" style="--i:0" id="lic-card"></section>
      <section class="card stagger" style="--i:1" id="gpg-card"></section>
    </div>
    <div class="banner info mt16">${icon("server", 16)}<span>${appH("m682")}</span><button class="btn ghost sm" data-act="tc-goto">${appH("m683")}</button></div>`;
}
async function refreshKeys() {
  // The seat summary rides the console-wide single-flight /nodes reader so a repaint and the
  // loader cannot send the same request twice.
  const [lic, keys, nodes] = await Promise.all([
    readLicense().catch(() => null),
    api("GET", "/keys").catch(() => []),
    readNodes().catch(() => [])
  ]);
  S.license = lic; S.keys = Array.isArray(keys) ? keys : []; S.nodes = Array.isArray(nodes) ? nodes : [];
  paintLicense(); paintKeys();
}
function seatsHtml(used, seats) {
  const pct = seats > 0 ? clamp(used / seats * 100, 0, 100) : 0;
  return `<div class="seats"><div class="s-top"><span>${appH("m358")}</span><span class="mono">${esc(typeof (used) === "number" ? appN(used) : (used))} / ${esc(typeof (seats || "∞") === "number" ? appN(seats || "∞") : (seats || "∞"))}</span></div><div class="seat-bar"><div class="seat-fill ${seats && used > seats ? "over" : ""}" style="width:${pct}%"></div></div></div>`;
}
function paintLicense() {
  const el = $("#lic-card"); if (!el) return;
  const lic = S.license;
  const used = S.nodes.filter(n => n.authorized && !n.local).length;
  const builtin = Number(lic && lic.builtin_seats) || 3;
  const activated = !!(lic && lic.status === "activated");
  const expired = !!(lic && lic.status === "expired");
  const seats = activated ? (Number(lic.effective_seats) || builtin) : builtin;
  let h = secHead(`${icon("shield", 17)} ${appH("m430")}`);
  h += `<div class="mb12">${activated ? badge(appT("m694"), "ok") : expired ? badge(appT("m695"), "err") : badge(appT("m687"), "ok")}</div>`;
  h += seatsHtml(used, seats);
  if (expired) h += `<div class="banner warn mt16">${icon("alert", 15)}<span>${appH("m702", { count: builtin })}</span></div>`;
  else if (activated) h += `<div class="banner info mt16">${icon("shield", 15)}<span>${appH("m957", { count: seats })}</span></div>`;
  else h += `<div class="banner info mt16">${icon("shield", 15)}<span>${appH("m693", { count: builtin })}</span></div>`;
  if (activated || expired) {
    h += `<div class="kv mt16">` +
      kvRow(appT("m696"), `<span class="mono">${esc(lic.key || "—")}</span>`) +
      kvRow(appT("m697"), esc(lic.account || "—")) +
      kvRow(appT("m698"), `<span class="mono">${esc(typeof (lic.seats || "∞") === "number" ? appN(lic.seats || "∞") : (lic.seats || "∞"))}</span>`) +
      kvRow(appT("m699"), fmtTime(lic.activated_at)) +
      kvRow(appT("m700"), lic.expires_at ? fmtTime(lic.expires_at) : appH("m701")) +
      `</div>`;
  }
  h += `<details class="settings-advanced mt16"><summary>${appH("m954")}</summary>
    <div class="f-hint">${appH("m955")}</div>
    <div class="acts mt8">${activated ? `<button class="btn ghost sm" data-act="lic-receipt">${icon("download", 14)} ${appH("m684")}</button>` : ""}<button class="btn violet sm" data-act="lic-open">${icon("key", 14)} ${activated ? appH("m685") : appH("m686")}</button></div>
  </details>`;
  el.innerHTML = h;
}
function paintKeys() {
  const el = $("#gpg-card"); if (!el) return;
  let h = secHead(`${icon("key", 17)} ${appH("m704")}`, `<button class="btn violet sm" data-act="key-import">${icon("upload", 14)} ${appH("m706")}</button>`);
  if (!S.keys.length) {
    h += empty("key", appT("m707"), `<button class="btn violet" data-act="key-import">${icon("upload", 15)} ${appH("m706")}</button>`);
    h += `<div class="banner info mt16">${icon("shield", 15)}<span>${appH("m708")}</span></div>`;
  } else {
    h += S.keys.map(k => `<div class="key-row">
      <span class="key-ic">${icon("key", 17)}</span>
      <div class="key-info">
        <div class="key-name">${esc(k.name || appT("m709"))}</div>
        <div class="key-fp">${esc(k.fingerprint || "—")}</div>
        <div class="key-meta">${esc(k.email || "—")} · ${esc(k.algo || "—")} · ${fmtTime(k.created_at)}</div>
      </div>
    </div>`).join("");
  }
  el.innerHTML = h;
}
/* ---- license activation & GPG ---- */
function fileToText(input, cb) {
  const f = input && input.files && input.files[0]; if (!f) return;
  const r = new FileReader();
  r.onload = () => cb(String(r.result || ""));
  r.onerror = () => toast(appT("m713"), "err");
  r.readAsText(f);
}
function openLicenseActivate() {
  openModal(`${icon("key", 18)} ${appH("m686")}`, `
    <div id="lic-err"></div>
    <div class="banner violet">${icon("shield", 15)}<span>${appH("m714")}</span></div>
    <div class="field"><label>${appH("m715")}</label><input id="lic-pfile" type="file" class="inp" data-change="lic-pfile" accept=".json,application/json"></div>
    <div class="field"><label>${appH("m716")}</label><textarea id="lic-payload" class="inp" rows="7" placeholder='{"key":"ZEP-XXXX-XXXX","account":"studio@zephyr.hk","seats":8,"expires_at":1893456000}'></textarea></div>
    <div class="field"><label>${appH("m717")}</label><input id="lic-sfile" type="file" class="inp" data-change="lic-sfile" accept=".asc,.sig,.gpg,.txt"></div>
    <div class="field"><label>${appH("m718")}</label><textarea id="lic-sig" class="inp" rows="6" placeholder="-----BEGIN PGP SIGNATURE-----&#10;…&#10;-----END PGP SIGNATURE-----"></textarea><div class="f-hint">${appH("m719")}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn violet" data-act="lic-submit">${icon("check", 15)} ${appH("m720")}</button>`, { narrow: true });
}
async function licSubmit() {
  const err = $("#lic-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const payloadText = val("lic-payload").trim(), sigText = val("lic-sig").trim();
  if (!payloadText) return fail(appT("m721"));
  let p; try { p = JSON.parse(payloadText); } catch (e) { return fail(appT("m722") + e.message); }
  if (!p || !p.key) return fail(appT("m723"));
  if (!(Number(p.seats) >= 1)) return fail(appT("m724"));
  try {
    await api("POST", "/license/activate", { payload_b64: b64utf8(payloadText), sig_b64: b64utf8(sigText) });
    toast(appT("m725"), "ok");
    closeModal();
    // The activation changed the license, so the shared read must not serve the pre-activation body.
    invalidateLicenseRead();
    if (S.view === "keys") await refreshKeys(); else await refreshCurrent();
    globalTick();
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
function openKeyImport() {
  openModal(`${icon("upload", 18)} ${appH("m726")}`, `
    <div id="gpg-err"></div>
    <div class="field"><label>${appH("m727")}</label><input id="gpg-file" type="file" class="inp" data-change="gpg-file" accept=".asc,.gpg,.pub,.txt"></div>
    <div class="field"><label>${appH("m728")}</label><textarea id="gpg-armored" class="inp" rows="10" placeholder="-----BEGIN PGP PUBLIC KEY BLOCK-----&#10;…&#10;-----END PGP PUBLIC KEY BLOCK-----"></textarea><div class="f-hint">${appH("m729")}</div></div>`,
    `<button class="btn ghost" data-act="modal-close">${appH("m063")}</button><div class="spacer"></div><button class="btn violet" data-act="key-import-submit">${icon("upload", 15)} ${appH("m372")}</button>`, { narrow: true });
}
async function keyImportSubmit() {
  const err = $("#gpg-err");
  const fail = m => { if (err) err.innerHTML = `<div class="banner err">${icon("alert", 15)}<span>${esc(m)}</span></div>`; };
  const armored = val("gpg-armored").trim();
  if (!armored.includes("BEGIN PGP PUBLIC KEY BLOCK")) return fail(appT("m730"));
  try {
    const r = await api("POST", "/keys/import", { armored });
    const n = r && Array.isArray(r.imported) ? r.imported.length : 0;
    toast(n ? appT("m731", { count: n }) : appT("m732"), "ok");
    closeModal(); await refreshKeys();
  } catch (e) { fail(e.message); toast(e.message, "err"); }
}
async function keyTrust(id) {
  const ok = await confirmDlg({ title: appT("m711"), message: appT("m733"), okText: appT("m711"), danger: false });
  if (!ok) return;
  try {
    await api("POST", `/keys/${enc(id)}/trust-root`);
    toast(appT("m734"), "ok");
    await refreshKeys();
  } catch (e) { toast(e.message, "err"); }
}

/* ================= AUDIT ================= */
function shellAudit() {
  return `<section class="card stagger" style="--i:0">
      ${secHead(`${icon("audit", 17)} ${appH("m068")}`, `<button class="btn ghost sm" data-act="audit-export" data-fmt="csv">${icon("download", 14)} CSV</button><button class="btn ghost sm" data-act="audit-export" data-fmt="json">${icon("download", 14)} JSON</button>`)}
      <div class="chips mb12" id="au-chips"></div>
      <div id="au-table"></div>
    </section>`;
}
async function refreshAudit() {
  const rows = await api("GET", "/audit?limit=200");
  S.audit = Array.isArray(rows) ? rows : [];
  paintAudit();
}
function auditActionBadge(a) {
  const s = String(a || "");
  const k = /delete|revoke|ban|rollback|fail|deny/.test(s) ? "err" : /create|import|activate|authorize|publish|add|register|advance/.test(s) ? "ok" : /update|patch|config|set|trust/.test(s) ? "violet" : "info";
  return badge(s || "—", k);
}
function auditChipsHTML() {
  const counts = {};
  S.audit.forEach(r => { counts[r.action] = (counts[r.action] || 0) + 1; });
  const top = Object.keys(counts).sort((a, b) => counts[b] - counts[a]).slice(0, 10);
  return `<button class="chip ${S.auditFilter === "all" ? "active" : ""}" data-act="audit-filter" data-f="all">${appH("m738")} <span class="cnt">${esc(typeof (S.audit.length) === "number" ? appN(S.audit.length) : (S.audit.length))}</span></button>` +
    top.map(a => `<button class="chip ${S.auditFilter === a ? "active" : ""}" data-act="audit-filter" data-f="${esc(a)}">${esc(a)} <span class="cnt">${esc(typeof (counts[a]) === "number" ? appN(counts[a]) : (counts[a]))}</span></button>`).join("");
}
function auditTableHTML() {
  let list = S.audit.slice();
  if (S.auditFilter !== "all") list = list.filter(r => r.action === S.auditFilter);
  list = list.filter(r => hit(r.actor, r.action, r.target, r.detail, r.ip, r.result));
  list.sort((a, b) => ts(b.at) - ts(a.at));
  if (!list.length) return empty("audit", S.audit.length ? appT("m739") : appT("m740"), "", true);
  return `<div class="tbl-wrap audit-tbl"><table class="tbl"><thead><tr><th>${appH("m741")}</th><th>${appH("m742")}</th><th>${appH("m743")}</th><th>${appH("m744")}</th><th>${appH("m299")}</th><th>${appH("m300")}</th></tr></thead><tbody>` +
    list.map(r => `<tr>
      <td class="sub nowrap">${fmtTime(r.at)}</td>
      <td>${esc(r.actor || "—")}<div class="sub mono">${esc(r.ip || "")}</div></td>
      <td>${auditActionBadge(r.action)}</td>
      <td><span class="mono audit-target">${esc(r.target || "—")}</span>${r.detail ? `<div class="sub audit-detail">${esc(r.detail)}</div>` : ""}</td>
      <td>${resultBadge(r.result)}</td>
      <td class="cell-mono sub">${r.duration_ms != null ? r.duration_ms + " ms" : "—"}</td>
    </tr>`).join("") + `</tbody></table></div>`;
}
function paintAudit() {
  const chips = $("#au-chips"), tbl = $("#au-table");
  if (!chips || !tbl) return;
  chips.innerHTML = auditChipsHTML();
  tbl.innerHTML = auditTableHTML();
}
/* ---- the drawer's own reading of the same log ----
   The table above stores what the middleware saw: an HTTP verb and a request path.
   The drawer is the entry an operator actually opens, so it answers what was done,
   to which device, and how much machine chatter was folded out of the window. */
const AUD = { rows: [], total: 0, telemetry: 0, filter: "all", loading: false, done: false };
const AUD_PAGE = 200;
const AUD_GROUPS = {
  play: "auditGroupPlay", queue: "auditGroupQueue", device: "auditGroupDevice",
  library: "auditGroupLibrary", deploy: "auditGroupDeploy", terminal: "auditGroupTerminal",
  access: "auditGroupAccess", settings: "auditGroupSettings", auth: "auditGroupAuth", other: "auditGroupOther"
};
// First match wins, so the specific paths sit above the general ones: without this,
// a queue skip and a BOM build are both just "POST".
const AUD_OPS = [
  [/\/queue\/(next|prev)$/, "queue", "auditOpQueueSkip"],
  [/\/queue\/jump$/, "queue", "auditOpQueueJump"],
  [/\/queue\/(enqueue|batch)$/, "queue", "auditOpQueueAdd"],
  [/\/queue\/remove$/, "queue", "auditOpQueueRemove"],
  [/\/queue\/move$/, "queue", "auditOpQueueMove"],
  [/\/queue\/mode$/, "queue", "auditOpQueueSet"],
  [/\/queue$/, "queue", "auditOpQueueSet"],
  [/\/play$/, "play", "auditOpPlay"],
  [/\/(pause|resume|stop|seek)$/, "play", "auditOpPlayControl"],
  [/\/volume$/, "play", "auditOpVolume"],
  [/\/sleep$/, "play", "auditOpSleep"],
  [/\/handoff$/, "play", "auditOpHandoff"],
  [/\/devices?\/[^/]+\/(activate)$/, "device", "auditOpDeviceActivate"],
  [/\/devices?\/[^/]+\/(dsp|dsd)$/, "device", "auditOpDeviceSound"],
  [/\/devices?\//, "device", "auditGroupDevice"],
  [/\/device$/, "device", "auditOpDeviceSwitch"],
  [/\/server-endpoint$/, "device", "auditOpEndpoint"],
  [/\/apt-sources\/apply$/, "terminal", "auditOpPackage"],
  [/\/play\/pair/, "access", "auditOpPair"],
  [/\/play\/grants/, "access", "auditOpGrant"],
  [/\/upgrade$/, "deploy", "auditOpUpgrade"],
  [/\/(boms|apps|apt-apps|apt-sources|repo)\b/, "deploy", "auditOpPackage"],
  [/\/(rollouts|jobs|update)\b/, "deploy", "auditOpRollout"],
  [/\/(mounts|library|tracks|playlists|favorites|covers)\b/, "library", "auditGroupLibrary"],
  [/\/(keys|license)\b/, "settings", "auditOpKeys"],
  [/\/alerts\b/, "settings", "auditOpAlerts"],
  [/\/settings\b/, "settings", "auditGroupSettings"],
  [/\/ssh\b/, "terminal", "auditOpSSH"],
  [/\/commands\/[^/]+\/result$/, "terminal", "auditOpCommandResult"],
  [/\/(discovery|commands)\b/, "terminal", "auditOpNode"],
  [/\/nodes\/token\b/, "terminal", "auditOpToken"],
  [/\/(authorize|revoke|restore)$/, "terminal", "auditOpNode"],
  [/\/nodes\b/, "terminal", "auditOpNode"]
];
const AUD_ACTS = { node_auth: ["auth", "auditGroupAuth"], agent_claim: ["terminal", "auditOpNode"], reset: ["settings", "auditOpReset"] };
function auditPath(r) {
  const m = String(r && r.detail || "").match(/(\/api\/v\d+\/[^\s]+)/);
  return m ? m[1].replace(/^\/api\/v\d+/, "") : String(r && r.target || "");
}
function auditIsTelemetry(r) {
  const p = auditPath(r);
  return /\/(heartbeat|snapshot)$/.test(p) || /^(heartbeat|snapshot)$/.test(String(r && r.action));
}
// Rows the drawer folds by default. The server already drops heartbeats and snapshots
// out of an operations page; what is left here is a terminal retrying with a stale
// secret, which repeats thousands of times without being an operation either.
function auditFolded(r) { return AUD.filter !== "telemetry" && (auditIsTelemetry(r) || String(r && r.action) === "node_auth"); }
function auditKind(r) {
  const named = AUD_ACTS[String(r && r.action)];
  if (named) return named;
  if (auditIsTelemetry(r)) return ["other", "auditTelemetry"];
  const p = auditPath(r);
  for (const [re, g, key] of AUD_OPS) if (re.test(p)) return [g, key];
  return ["other", "auditGroupOther"];
}
function auditObject(r) {
  const t = String(r && r.target || "");
  const n = t ? S.nodes.find(x => x.node_id === t) : null;
  if (n) return n.alias || shortId(t);
  if (/^n-/.test(t) || t === "local") return t === "local" ? appT("auditLocalNode") : shortId(t);
  const segs = (t.startsWith("/") ? t : auditPath(r)).split("/").filter(Boolean);
  return segs.length ? segs[segs.length - 1] : "—";
}
function auditDrawerChipsHTML() {
  const counts = {};
  let visible = 0;
  AUD.rows.forEach(r => { if (auditFolded(r)) return; const g = auditKind(r)[0]; counts[g] = (counts[g] || 0) + 1; visible++; });
  const keys = Object.keys(counts).sort((a, b) => counts[b] - counts[a]);
  const chip = (f, label, n) => `<button class="chip ${AUD.filter === f ? "active" : ""}" data-act="audit-filter" data-f="${esc(f)}">${label}${n === undefined ? "" : ` <span class="cnt">${appN(n)}</span>`}</button>`;
  return chip("all", appH("m738"), visible) +
    keys.map(g => chip(g, appH(AUD_GROUPS[g]), counts[g])).join("") +
    chip("telemetry", appH("auditTelemetry"), AUD.telemetry);
}
function auditDrawerRow(r) {
  const [g, key] = auditKind(r);
  const tone = g === "auth" ? "warn" : /delete|remove|revoke|ban|rollback/.test(String(r.action || "") + auditPath(r)) ? "err"
    : g === "deploy" || g === "settings" || g === "access" ? "violet" : "info";
  const raw = `<details class="a-meta"><summary>${appH("auditRaw")}</summary><div>${esc(r.detail || r.action || "")}</div><div class="mono">${esc(r.actor || "—")}${r.ip ? ` · ${esc(r.ip)}` : ""}</div></details>`;
  return `<tr>
      <td class="sub nowrap">${fmtTime(r.at)}</td>
      <td>${badge(appT(key), tone)}</td>
      <td><span class="audit-target">${esc(auditObject(r))}</span>${raw}</td>
      <td>${resultBadge(r.result)}</td>
      <td class="cell-mono sub">${r.duration_ms != null ? r.duration_ms + " ms" : "—"}</td>
    </tr>`;
}
function auditDrawerTableHTML() {
  let list = AUD.rows.filter(r => !auditFolded(r));
  if (AUD.filter !== "all" && AUD.filter !== "telemetry") list = list.filter(r => auditKind(r)[0] === AUD.filter);
  if (AUD.filter === "telemetry") list = AUD.rows.filter(auditIsTelemetry);
  if (S.search.trim()) list = list.filter(r => hit(r.actor, r.action, r.target, r.detail, r.ip, r.result, appT(auditKind(r)[1]), auditObject(r)));
  list.sort((a, b) => ts(b.at) - ts(a.at));
  let h = "";
  if (AUD.filter === "telemetry") h += `<div class="banner info">${icon("info", 15)}<span>${appH("auditTelemetryNote")}</span></div>`;
  else {
    const kept = AUD.rows.filter(r => !auditFolded(r)).length;
    h += `<div class="banner info">${icon("audit", 15)}<span>${appT("auditFolded", { count: AUD.telemetry + AUD.rows.length - kept })}</span><button class="btn ghost sm" data-act="audit-filter" data-f="telemetry">${appH("auditShowTelemetry")}</button></div>`;
  }
  if (!list.length) { h += empty("audit", AUD.rows.length ? appT("m739") : appT("m740"), "", true); return h; }
  h += `<div class="tbl-wrap audit-tbl"><table class="tbl"><thead><tr><th>${appH("m741")}</th><th>${appH("auditColAction")}</th><th>${appH("auditColObject")}</th><th>${appH("m299")}</th><th>${appH("m300")}</th></tr></thead><tbody>` +
    list.map(auditDrawerRow).join("") + `</tbody></table></div>`;
  if (AUD.loading) h += `<div class="f-hint">${appH("auditLoading")}</div>`;
  else if (!AUD.done) h += `<div class="chips mt12"><button class="btn ghost sm" data-act="audit-more">${icon("arrowDown", 14)} ${appH("auditMore")}</button><span class="sub">${esc(appT("auditShownOf", { shown: AUD.rows.length, total: AUD.total }))}</span></div>`;
  return h;
}
function auditScope() { return AUD.filter === "telemetry" ? "telemetry" : "ops"; }
async function auditLoad(more) {
  if (AUD.loading) return;
  AUD.loading = true;
  paintAuditDrawer();
  const offset = more ? AUD.rows.length : 0;
  try {
    const r = await api("GET", `/audit?scope=${auditScope()}&limit=${AUD_PAGE}&offset=${offset}&totals=1`);
    const rows = r && Array.isArray(r.rows) ? r.rows : [];
    AUD.rows = more ? AUD.rows.concat(rows) : rows;
    AUD.total = Number(r && r.total) || AUD.rows.length;
    AUD.telemetry = Number(r && r.telemetry) || 0;
    AUD.done = rows.length < AUD_PAGE;
  } catch (e) {
    AUD.done = true;
    toast(e.message, "err");
  }
  AUD.loading = false;
  paintAuditDrawer();
}
function paintAuditDrawer() {
  if (!drawerCtx || drawerCtx.kind !== "audit") return;
  const chips = $("#au-d-chips"), tbl = $("#au-d-table");
  if (!chips || !tbl) return;
  setDrawerTitle(`${icon("audit", 18)} ${appH("m068")}`, appT("auditShownOf", { shown: AUD.rows.length, total: AUD.total }));
  chips.innerHTML = auditDrawerChipsHTML();
  tbl.innerHTML = auditDrawerTableHTML();
}
async function openAuditDrawer() {
  AUD.rows = []; AUD.total = 0; AUD.telemetry = 0; AUD.filter = "all"; AUD.done = false; AUD.loading = false;
  openDrawer(`${icon("audit", 18)} ${appH("m068")}`, appT("auditDrawerSub"), `<div class="chips mb12" id="au-d-chips"></div><div id="au-d-table"></div>`,
    `<button class="btn ghost sm" data-act="audit-export" data-fmt="csv">${icon("download", 14)} CSV</button><button class="btn ghost sm" data-act="audit-export" data-fmt="json">${icon("download", 14)} JSON</button>`,
    { ctx: { kind: "audit" }, wide: true });
  await auditLoad(false);
}
function auditMore() {
  if (AUD.done || AUD.loading) return;
  auditLoad(true);
}
async function auditExport(fmt) {
  await download(`/audit/export?format=${fmt === "json" ? "json" : "csv"}`, "audit." + (fmt === "json" ? "json" : "csv"));
}

/* ================= ALERTS ================= */
function openAlerts() {
  openDrawer(`${icon("bell", 18)} ${appH("m746")}`, appH("m747"), alertsHtml(), "", { ctx: { kind: "alerts" } });
}
function paintAlerts() {
  if (!drawerCtx || drawerCtx.kind !== "alerts") return;
  setDrawerBody(alertsHtml());
}
function alertsHtml() {
  const counts = { open: 0, ack: 0, resolved: 0 };
  S.alerts.forEach(a => { const s = a.status === "acked" ? "ack" : a.status; if (counts[s] != null) counts[s]++; });
  let h = `<div class="btn-row mb12">
      <button class="btn cyan sm" data-act="alert-scan">${icon("refresh", 14)} ${appH("m748")}</button>
      <button class="btn ghost sm" data-act="alert-ack-all" ${counts.open ? "" : "disabled"}>${icon("check", 14)} ${appH("m749")}</button>
    </div>
    <div class="chips mb12">` +
    [["open", appT("m053"), counts.open], ["ack", appT("m054"), counts.ack], ["resolved", appT("m055"), counts.resolved], ["all", appT("m738"), S.alerts.length]]
      .map(x => `<button class="chip ${S.alertFilter === x[0] ? "active" : ""}" data-act="alert-filter" data-f="${x[0]}">${esc(x[1])} <span class="cnt">${esc(appN(x[2]))}</span></button>`).join("") +
    `</div>`;
  let list = S.alerts.slice();
  if (S.alertFilter !== "all") list = list.filter(a => (a.status === "acked" ? "ack" : a.status) === S.alertFilter);
  list = list.filter(a => hit(a.message, a.kind, a.node_id, a.severity));
  list.sort((a, b) => ts(b.at) - ts(a.at));
  if (!list.length) return h + empty("bell", S.alerts.length ? appT("m750") : appT("m751"), "", true);
  h += list.map(a => {
    const st = a.status === "acked" ? "ack" : a.status;
    return `<div class="alert-item sev-${esc(a.severity || "info")}">
      <div class="a-top">${sevBadge(a.severity)}${alertStatusBadge(a)}<span class="badge muted">${esc(a.kind || "alert")}</span><span class="spacer"></span><span class="txt-faint u-fs11">${ago(a.at)}</span></div>
      <div class="a-msg">${esc(I18n.has("app.alert_" + a.kind) ? appT("alert_" + a.kind) : a.message || "—")}</div>
      ${a.message && I18n.has("app.alert_" + a.kind) ? `<details class="a-meta"><summary>${appH("originalDiagnostic")}</summary><div>${esc(a.message)}</div></details>` : ""}
      <div class="a-meta">${a.node_id ? `<button class="btn ghost xs" data-act="node-open" data-id="${esc(a.node_id)}">${icon("server", 12)} ${esc(shortId(a.node_id))}</button>` : ""}<span class="txt-faint">${fmtTime(a.at)}</span></div>
      <div class="a-btns">
        ${st === "open" ? `<button class="btn ghost xs" data-act="alert-ack" data-id="${esc(a.id)}">${icon("eye", 12)} ${appH("m062")}</button>` : ""}
        ${st !== "resolved" ? `<button class="btn primary xs" data-act="alert-resolve" data-id="${esc(a.id)}">${icon("check", 12)} ${appH("m752")}</button>` : ""}
      </div>
    </div>`;
  }).join("");
  return h;
}
async function refetchAlerts() {
  const seq = ++alertsSeq;
  try {
    adoptAlerts(await api("GET", "/alerts"), seq);
  } catch (e) { /* 连接状态由 api 层处理 */ }
}
async function alertAct(id, act) {
  try {
    await api("POST", `/alerts/${enc(id)}/${act}`);
    toast(act === "ack" ? appT("m753") : appT("m754"), "ok");
    await refetchAlerts();
  } catch (e) { toast(e.message, "err"); }
}
async function alertAckAll() {
  try { await api("POST", "/alerts/ack-all"); toast(appT("m755"), "ok"); await refetchAlerts(); }
  catch (e) { toast(e.message, "err"); }
}
async function alertScan() {
  try { await api("POST", "/alerts/scan"); toast(appT("m756"), "ok"); await refetchAlerts(); }
  catch (e) { toast(e.message, "err"); }
}
