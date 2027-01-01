"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");
const deferred = () => { let resolve; const promise = new Promise(r => { resolve = r; }); return { promise, resolve }; };
const response = data => ({ ok: true, status: 200, json: async () => data, text: async () => JSON.stringify(data) });
const errorResponse = (status, code) => ({ ok: false, status, json: async () => ({ code, error: { code, message: code } }), text: async () => JSON.stringify({ code, error: { code, message: code } }) });
const updateStatus = (server = {}) => response({ server: { state: "idle", current: "0.85", latest: "0.85", available: false, auto_apply: false, feed_url: "", ...server } });

// Isolated DOM and fetch doubles: never starts a browser or contacts a server.
function harness({ qr = false } = {}) {
  const elements = new Map();
  // A stub element carries a working classList because the settings cards hide and reveal
  // themselves through it (the discovered-USB card folds away when nothing is pending), and
  // an assertion that a block was hidden has to be able to run against something real.
  const element = (textContent = "", dataset = {}) => {
    const cls = new Set();
    return {
      textContent, innerHTML: "", dataset: { ...dataset }, style: {},
      classList: {
        add: (...names) => names.forEach(n => cls.add(n)),
        remove: (...names) => names.forEach(n => cls.delete(n)),
        toggle: (name, on) => { if (on === undefined) { if (cls.has(name)) cls.delete(name); else cls.add(name); } else if (on) cls.add(name); else cls.delete(name); return cls.has(name); },
        contains: name => cls.has(name)
      },
      querySelector: () => null, querySelectorAll: () => [], setAttribute() {}, removeAttribute() {}
    };
  };
  const h = { elements, calls: [], frames: [], scrolls: [] };
  const context = {
    console, URL, URLSearchParams, AbortController,
    requestAnimationFrame: fn => { h.frames.push(fn); return h.frames.length; },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    MutationObserver: class { observe() {} disconnect() {} },
    document: { hidden: false, addEventListener() {}, querySelector: s => elements.get(s) || null, querySelectorAll: () => [] },
    navigator: {}, location: { protocol: "http:", host: "localhost", origin: "http://localhost:8080" },
    fetch: async (route, opts = {}) => {
      h.calls.push({ method: opts.method || "GET", route });
      if (h.fetchHandler) return h.fetchHandler(route, opts);
      assert.equal(opts.method || "GET", "GET");
      if (route === "/api/v1/settings/session") return response({ configured: true, authenticated: false, can_setup: false, secure_context: true });
      if (route === "/api/v1/update/status") return updateStatus();
      if (route === "/api/v1/volumes/discoveries") return response({ pending: [], ignored: [] });
      throw new Error("Unexpected mock request: " + route);
    },
    __view: view => {
      vm.runInContext(`S.view=${JSON.stringify(view)}`, context);
      elements.clear();
      if (view !== "settings") return;
      h.html = vm.runInContext("shellSettings()", context);
      for (const match of h.html.matchAll(/<[^>]*\bid="([^"]+)"[^>]*>/g)) {
        const dataset = {};
        for (const attr of match[0].matchAll(/\bdata-([\w-]+)="([^"]*)"/g)) dataset[attr[1].replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = attr[2];
        // The id is carried like a real element's so code that maps a node back to the
        // block it belongs to (the intersection watcher) works here too.
        elements.set("#" + match[1], Object.assign(element("", dataset), { id: match[1] }));
      }
    }
  };
  context.window = context;
  vm.createContext(context);
  // The connect card only paints a code when the encoder is there, exactly as index.html
  // orders them; the default harness keeps it out so the guard stays covered.
  const files = ["i18n.js", "i18n-app.js", "i18n-settings.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "settings-kernel.js", "i18n-settings-admin.js", "admin-views.js", "settings.js"];
  if (qr) files.splice(files.indexOf("app.js"), 0, "qrcode.js");
  for (const file of files) vm.runInContext(assetSource(file), context, { filename: file });
  vm.runInContext("setView=__view", context);
  h.run = code => vm.runInContext(code, context);
  h.open = section => h.run(`openSettings(${JSON.stringify(section)})`);
  return h;
}

test("the settings page carries no audio-devices section: the sidebar entry is the only one", () => {
  const h = harness();
  assert.equal(h.run("SETTINGS_SECTIONS.some(s => s[0] === 'devices')"), false);
  const shell = h.run("shellSettings()");
  assert.doesNotMatch(shell, /settings-block-devices|settings-content-devices|data-anchor="devices"/);
  assert.doesNotMatch(shell, /settings-goto-devices/);
  assert.equal(h.run("ACT['settings-goto-devices'] === undefined"), true);
  h.open("devices");
  assert.equal(h.run("SETTINGS.section"), "profile");
});

test("settings render translated labels without changing section identifiers", () => {
  const h = harness();
  const ids = h.run("JSON.stringify(SETTINGS_SECTIONS.map(s => s[0]))");
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    h.run(`I18n.setPreference(${JSON.stringify(locale)}); SETTINGS.section='about'`);
    const html = h.run("shellSettings()");
    assert.equal(h.run("JSON.stringify(SETTINGS_SECTIONS.map(s => s[0]))"), ids);
    assert.doesNotMatch(html, /settings\.\w+|undefined/);
    if (locale === "en") assert.doesNotMatch(html, /[\u3400-\u9fff]/);
    if (locale === "zh-TW") assert.match(html, /設定|關於/);
  }
});

test("settings section jump is repeated after async layout and explicit anchors cancel it", async () => {
  const h = harness(); h.open("packages");
  assert.equal(h.run("SETTINGS.pendingJump"), "packages");
  h.elements.get("#settings-block-packages").scrollIntoView = options => h.scrolls.push({ id: "packages", options });
  h.run(`settingsRefreshSession=async()=>{SETTINGS.session={authenticated:false}};
    refreshKeys=async()=>{}; refreshCatalog=async()=>{}; settingsRefreshAptSources=async()=>{}; settingsRefreshAbout=async()=>{};
    settingsRefreshFolders=async()=>{}; settingsRefreshMaintenance=async()=>{};
    refreshUpdate=async()=>{}; refreshTerminalCenter=async()=>{};`);
  await h.run("refreshSettings()");
  assert.equal(h.run("SETTINGS.pendingJump"), "");
  assert.equal(h.scrolls.length, 1);
  assert.equal(h.scrolls[0].id, "packages");
  assert.equal(h.scrolls[0].options.behavior, "auto");
  assert.equal(h.scrolls[0].options.block, "start");
  h.frames.shift()();
  assert.equal(h.scrolls.length, 1, "the earlier smooth jump must not run after the completed jump");

  h.open("folders");
  h.elements.get("#settings-block-folders").scrollIntoView = options => h.scrolls.push({ id: "folders", options });
  h.elements.get("#settings-block-about").scrollIntoView = options => h.scrolls.push({ id: "about", options });
  h.run("ACT['settings-anchor']({anchor:'about'})");
  h.frames.shift()();
  assert.equal(h.run("SETTINGS.pendingJump"), "");
  assert.equal(h.scrolls.at(-1).id, "about");
  assert.equal(h.scrolls.at(-1).options.behavior, "smooth");
  assert.equal(h.scrolls.at(-1).options.block, "start");
  assert.equal(h.scrolls.some(x => x.id === "folders"), false);
});

test("the anchor chip follows the section that scrolled under the header", () => {
  const h = harness(); h.open("profile");
  const tops = { profile: 0, folders: 400, packages: 900, maintenance: 1500, about: 2500 };
  for (const id of Object.keys(tops)) h.elements.get("#settings-block-" + id).getBoundingClientRect = () => ({ top: tops[id] });
  h.run("settingsSyncSpy()");
  assert.equal(h.run("SETTINGS.section"), "profile");
  tops.folders = 100;
  h.run("settingsSyncSpy()");
  assert.equal(h.run("SETTINGS.section"), "folders");
});

test("metadata organization preview is read-only and allows an explicit unavailable-source skip", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true}");
  const preview = { count: 2, estimated_albums: 1, unidentified: 1, unavailable: 1, tag_errors: 1, preview_token: "unavailable-token", formats: { wav: 2 }, favorite_risks: [{ action: "keep" }], samples: [{ rel_path: "<script>bad</script>.wav", new_artist: "Artist", new_album: "Album" }] };
  h.fetchHandler = route => { assert.equal(route, "/api/v1/settings/maintenance/metadata-preview"); return response(preview); };
  h.run("toast=()=>{}");
  await h.run("ACT['metadata-preview']()");
  assert.deepEqual(h.calls, [{ method: "GET", route: "/api/v1/settings/maintenance/metadata-preview" }]);
  assert.equal(h.run("SETTINGS.metadataPreview.count"), 2);
  const note = h.elements.get("#metadata-organization-note").innerHTML;
  assert.match(note, /待补齐 2 首/);
  assert.match(note, /&lt;script&gt;bad&lt;\/script&gt;/);
  assert.doesNotMatch(note, /<script>bad/);
  assert.match(note, /1 首音乐源不可用/);
  assert.equal(h.elements.get("#metadata-apply").dataset.settingsBlocked, "false");
});

test("metadata organization apply requires a usable preview, confirmation and idle endpoints", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};refreshSettings=async()=>{}");
  await h.run("ACT['metadata-apply']()");
  assert.equal(h.calls.length, 0);
  h.run("SETTINGS.metadataPreview={count:2,estimated_albums:1,unavailable:1};var confirmed=false;confirmDlg=async()=>confirmed");
  await h.run("ACT['metadata-apply']()");
  assert.equal(h.calls.length, 0);
  h.run("SETTINGS.metadataPreview.preview_token='preview-token';confirmed=true");
  const posted = [];
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/nodes") return response([]);
    assert.equal(route, "/api/v1/settings/maintenance/metadata-organize");
    posted.push(JSON.parse(opts.body));
    return response({ updated: 2, skipped: 1, favorite_kept: 1 });
  };
  await h.run("ACT['metadata-apply']()");
  assert.deepEqual(posted, [{ confirm: "ORGANIZE", preview_token: "preview-token", skip_unavailable: true }]);
  assert.equal(h.run("SETTINGS.metadataPreview"), null);
  assert.equal(h.run("SETTINGS.busy.has('metadata-apply')"), false);
  assert.equal(h.elements.get("#metadata-organization-note").innerHTML, "", "the note clears with the preview");

  h.run("SETTINGS.metadataPreview={count:2,estimated_albums:1,unavailable:0,preview_token:'clean-token'}");
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/nodes") return response([]);
    assert.equal(route, "/api/v1/settings/maintenance/metadata-organize");
    posted.push(JSON.parse(opts.body));
    return response({ updated: 2, skipped: 0, favorite_kept: 1 });
  };
  await h.run("ACT['metadata-apply']()");
  assert.deepEqual(posted[1], { confirm: "ORGANIZE", preview_token: "clean-token", skip_unavailable: false });
});

test("metadata organization does not write while an endpoint is playing", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};SETTINGS.metadataPreview={count:2,estimated_albums:1,unavailable:0,preview_token:'preview-token'};toast=()=>{};confirmDlg=async()=>true;refreshSettings=async()=>{}");
  h.fetchHandler = route => { assert.equal(route, "/api/v1/nodes"); return response([{ playing: true }]); };
  await h.run("ACT['metadata-apply']()");
  assert.deepEqual(h.calls, [{ method: "GET", route: "/api/v1/nodes" }]);
  assert.equal(h.run("SETTINGS.metadataPreview.count"), 2);
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /正在播放/);
});

test("metadata organization rejects an incomplete preview token", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  h.fetchHandler = () => response({ count: 2, estimated_albums: 1, unavailable: 0 });
  await h.run("ACT['metadata-preview']()");
  assert.equal(h.run("SETTINGS.metadataPreview"), null);
  assert.equal(h.elements.get("#metadata-apply").dataset.settingsBlocked, "true");
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /补齐预览结果无效/);
});

test("the version card stays a locked note until the admin unlocks it", async () => {
  const h = harness(); h.open("maintenance");
  await h.run("settingsRefreshVersions()");
  assert.equal(h.calls.filter(c => c.route.endsWith("/settings/maintenance/versions")).length, 0);
  assert.match(h.elements.get("#settings-versions-body").innerHTML, /解锁管理员后读取版本体检/);
});

test("the maintenance version card paints the aggregate and points each gap at its acting section", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  const report = {
    server: { current: "0.9.0", latest: "0.9.1", available: true, state: "idle", checked_at: 100, auto_apply: false },
    manifest: { kind: "github", trust: "none", channel: "stable" },
    fleet: { target: "0.9.0", target_source: "server", counts: { converged: 2, suspended: 1, waiting_idle: 1 }, nodes: [] },
    android: { channel: "1.2.0", published: "1.1.0", ahead_nodes: 1 }
  };
  h.fetchHandler = route => { assert.equal(route, "/api/v1/settings/maintenance/versions"); return response(report); };
  await h.run("settingsRefreshVersions(() => true)");
  assert.deepEqual(h.calls.filter(c => c.route.endsWith("/versions")), [{ method: "GET", route: "/api/v1/settings/maintenance/versions" }]);
  const body = h.elements.get("#settings-versions-body").innerHTML;
  assert.match(body, /当前版本 0\.9\.0 · 发现新版本 0\.9\.1/);
  assert.match(body, /data-act="settings-goto-about"/);
  assert.match(body, /data-act="settings-goto-packages"/);
  assert.match(body, /等待空闲的终端正在播放/);
  assert.match(body, /渠道已发布 1\.2\.0，尚未复制到本机下载库/);
  assert.match(body, /1 台安卓终端正等待用户在设备上确认升级/);
  assert.match(body, /data-act="settings-versions-check"/);
  // 未签名渠道要如实报"未启用"，不能画成校验通过。
  assert.match(body, /未启用签名校验/);
});

test("the version check polls the feed once through /update/check and reloads the card", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  const report = { server: { current: "0.9.0", latest: "0.9.1", available: true, state: "idle", checked_at: 200 }, manifest: { kind: "github", trust: "none" }, fleet: { counts: {} }, android: {} };
  let checked = false;
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/update/check") { checked = true; assert.equal(opts.method, "POST"); return response({ current: "0.9.0", latest: "0.9.1", available: true, state: "idle", checked_at: 200 }); }
    assert.ok(checked, "the card only reloads after the check answered");
    assert.equal(route, "/api/v1/settings/maintenance/versions");
    return response(report);
  };
  h.calls.length = 0;
  await h.run("ACT['settings-versions-check']()");
  assert.deepEqual(h.calls.map(c => c.route), ["/api/v1/update/check", "/api/v1/settings/maintenance/versions"]);
  assert.equal(h.run("SETTINGS.busy.has('settings-versions-check')"), false);
  assert.match(h.elements.get("#settings-versions-body").innerHTML, /当前版本 0\.9\.0/);

  // 更新服务未接线时聚合读退化为卡内一句说明，不拖红整页。
  h.calls.length = 0;
  h.fetchHandler = () => errorResponse(503, "update_unavailable");
  await h.run("settingsRefreshVersions(() => true)");
  assert.match(h.elements.get("#settings-versions-body").innerHTML, /settings-note err/);
});

test("the scrub card stays a locked note until the admin unlocks it", async () => {
  const h = harness(); h.open("maintenance");
  await h.run("settingsRefreshScrub()");
  assert.equal(h.calls.filter(c => c.route.endsWith("/settings/maintenance/scrub-preview")).length, 0);
  assert.match(h.elements.get("#settings-scrub-body").innerHTML, /解锁管理员后读取清理预览/);
});

test("the scrub preview lists whitelisted rows and degrades a disabled one with its reason", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  const preview = {
    items: [
      { id: "stage", count: 3, bytes: 1234567, deletable: true },
      { id: "feed-cache", count: 0, bytes: 0, deletable: true },
      { id: "dist-packages", count: 2, bytes: 999, deletable: false, reason: "feed_unreachable" }
    ],
    preview_token: "tok-1"
  };
  h.fetchHandler = route => { assert.equal(route, "/api/v1/settings/maintenance/scrub-preview"); return response(preview); };
  await h.run("settingsRefreshScrub(() => true)");
  const body = h.elements.get("#settings-scrub-body").innerHTML;
  assert.match(body, /升级暂存目录/);
  assert.match(body, /3 项/);
  assert.match(body, /没有发现可清理的残留/);
  // 停用行要带着原因出现，且勾选框禁用。
  assert.match(body, /发布渠道暂不可达/);
  assert.match(body, /disabled[^>]*data-id="dist-packages"|data-id="dist-packages"[^>]*disabled/);
  assert.match(body, /data-act="settings-scrub-preview"/);
  assert.match(body, /data-act="settings-scrub-run"/);
  assert.match(body, /已选 0 项/);
});

test("the scrub run posts SCRUB with the preview token and reloads afterwards", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};confirmDlg=async()=>true");
  const preview = {
    items: [
      { id: "stage", count: 3, bytes: 1234567, deletable: true },
      { id: "feed-cache", count: 1, bytes: 512, deletable: true },
      { id: "dist-packages", count: 2, bytes: 999, deletable: true }
    ],
    preview_token: "tok-1"
  };
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/settings/maintenance/scrub-preview") return response(preview);
    assert.equal(route, "/api/v1/settings/maintenance/scrub");
    assert.equal(opts.method, "POST");
    const sent = JSON.parse(opts.body);
    assert.equal(sent.confirm, "SCRUB");
    assert.equal(sent.preview_token, "tok-1");
    assert.deepEqual(sent.items, ["stage"]);
    return response({ items: [{ id: "stage", deleted: 3, bytes: 1234567 }], freed_bytes: 1234567 });
  };
  await h.run("settingsRefreshScrub(() => true)");
  h.calls.length = 0;
  await h.run("CHG['settings-scrub-pick']({dataset:{id:'stage'},checked:true})");
  assert.equal(h.run("SETTINGS.scrubPicked.has('stage')"), true);
  await h.run("ACT['settings-scrub-run']()");
  assert.deepEqual(h.calls.map(c => c.route), [
    "/api/v1/settings/maintenance/scrub",
    "/api/v1/settings/maintenance/scrub-preview"
  ]);
  assert.equal(h.run("SETTINGS.busy.has('settings-scrub-run')"), false);
  // 新预览回到未勾选状态，勾选项不跨清单存活。
  assert.equal(h.run("SETTINGS.scrubPicked.has('stage')"), false);

  // 令牌过期按 409 如实回报，卡内留可重试说明。
  h.fetchHandler = (route, opts) => route === "/api/v1/settings/maintenance/scrub-preview"
    ? response(preview)
    : errorResponse(409, "scrub_preview_mismatch");
  await h.run("settingsRefreshScrub(() => true)");
  await h.run("CHG['settings-scrub-pick']({dataset:{id:'stage'},checked:true})");
  await h.run("ACT['settings-scrub-run']()");
  assert.match(h.elements.get("#settings-scrub-error").innerHTML, /settings-note err/);
});

test("the scrub card reports database rows and keeps the browse cache read-only", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toasts=[];toast=m=>toasts.push(m);confirmDlg=async o=>{lastConfirm=o;return true}");
  const preview = {
    items: [
      { id: "stage", count: 0, bytes: 0, deletable: true },
      { id: "feed-cache", count: 0, bytes: 0, deletable: true },
      { id: "dist-packages", count: 0, bytes: 0, deletable: true },
      { id: "update-nodes", count: 12, bytes: 0, deletable: true },
      { id: "volume-discoveries", count: 2, bytes: 0, deletable: true },
      { id: "browse-cache", count: 40, bytes: 524288, deletable: false, reason: "auto_prune" },
      { id: "command-history", count: 5, bytes: 20480, deletable: true },
      { id: "task-history", count: 3, bytes: 4096, deletable: true }
    ],
    preview_token: "tok-rows"
  };
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/settings/maintenance/scrub-preview") return response(preview);
    assert.equal(route, "/api/v1/settings/maintenance/scrub");
    const sent = JSON.parse(opts.body);
    assert.equal(sent.confirm, "SCRUB");
    assert.equal(sent.preview_token, "tok-rows");
    assert.deepEqual(sent.items, ["update-nodes", "volume-discoveries"]);
    return response({
      items: [{ id: "update-nodes", deleted: 12, bytes: 0 }, { id: "volume-discoveries", deleted: 2, bytes: 0 }],
      freed_bytes: 0
    });
  };
  await h.run("settingsRefreshScrub(() => true)");
  let body = h.elements.get("#settings-scrub-body").innerHTML;
  assert.match(body, /终端收敛残留记录/);
  assert.match(body, /12 行/);
  assert.match(body, /浏览缓存（仅报告）/);
  assert.match(body, /40 行 · /);
  assert.match(body, /随曲库代际自动收敛/);
  assert.match(body, /disabled[^>]*data-id="browse-cache"|data-id="browse-cache"[^>]*disabled/);
  assert.match(body, /超期命令历史/);
  assert.match(body, /5 行 · /);
  assert.match(body, /超期任务历史/);
  assert.match(body, /3 行 · /);

  await h.run("CHG['settings-scrub-pick']({dataset:{id:'update-nodes'},checked:true})");
  await h.run("CHG['settings-scrub-pick']({dataset:{id:'volume-discoveries'},checked:true})");
  body = h.elements.get("#settings-scrub-body").innerHTML;
  assert.match(body, /已选 2 项。/);
  await h.run("ACT['settings-scrub-run']()");
  assert.match(h.run("lastConfirm.message"), /将删除：终端收敛残留记录、超期未确认的 U 盘候选。/);
  assert.match(h.run("toasts.join('|')"), /已清理 14 项冗余记录/);
});

test("late metadata preview cannot restore data after logout, session loss or view changes", async () => {
  for (const change of ["logout", "session", "view"]) {
    const h = harness(); h.open("maintenance");
    h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
    const started = deferred(), pending = deferred();
    h.fetchHandler = route => {
      if (route === "/api/v1/settings/maintenance/metadata-preview") { started.resolve(); return pending.promise; }
      if (route === "/api/v1/settings/logout") return response({});
      if (route === "/api/v1/settings/session") return response({ configured: true, authenticated: false, can_setup: false, secure_context: true });
      throw new Error("Unexpected mock request: " + route);
    };
    const old = h.run("ACT['metadata-preview']()");
    await started.promise;
    if (change === "logout") await h.run("settingsLogout()");
    else if (change === "session") await h.run("settingsRefreshSession()");
    else { h.run("setView('overview')"); h.open("maintenance"); }
    pending.resolve(response({ count: 2, estimated_albums: 1, unavailable: 0, preview_token: "stale-token" }));
    await old;
    assert.equal(h.run("SETTINGS.metadataPreview"), null, change);
    assert.equal(h.run("SETTINGS.busy.has('metadata-preview')"), false, change);
  }
});

test("metadata preview mismatch clears the apply token and requires a new preview", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};SETTINGS.metadataPreview={count:2,estimated_albums:1,unavailable:0,preview_token:'old-token'};toast=()=>{};confirmDlg=async()=>true;refreshSettings=async()=>{}");
  h.fetchHandler = route => route === "/api/v1/nodes" ? response([]) : errorResponse(409, "metadata_preview_mismatch");
  await h.run("ACT['metadata-apply']()");
  assert.equal(h.run("SETTINGS.metadataPreview"), null);
  assert.equal(h.elements.get("#metadata-apply").dataset.settingsBlocked, "true");
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /请重新预览/);
});

// Album regrouping lost its own card in 0.97: the tag fill and the damaged-tag repair each regroup the
// rows they touch, and the console no longer offers a library-wide regroup button. These tests pin the
// merged card and the confirm/idle contract the repair apply now shares with the backend.
test("the maintenance shell offers one repair card with two fill/repair actions", () => {
  const h = harness(); h.open("maintenance");
  const shell = h.run("settingsMaintenanceShell()");
  assert.doesNotMatch(shell, /album-regroup/, "regrouping is folded into the actions that touch those rows");
  assert.equal(h.run("typeof ACT['album-regroup-preview']"), "undefined");
  assert.equal(h.run("typeof ACT['album-regroup-apply']"), "undefined");
  assert.match(shell, /曲库信息修复/, "one card covers both repairs");
  assert.match(shell, /补齐缺失标签/);
  assert.match(shell, /修复乱码标签/);
  assert.equal((shell.match(/先预览，确认后才写曲库/g) || []).length, 1, "the preview-then-write note is stated once");
  assert.equal(shell.split('<section class="card').length - 1, 9, "nine cards remain in the maintenance section");
  let at = -1;
  for (const title of ["音乐数据概况", "封面管理", "歌词管理", "曲库信息修复", "备份与恢复", "音乐数据备份", "从备份恢复", "数据清理", "播放记录清理", "版本迭代体检", "升级残留清理"]) {
    const found = shell.indexOf(title);
    assert.ok(found > at, title + " opens after the previous card");
    at = found;
  }
  assert.match(shell, /口味统计[^<]*不受影响/, "the clear card repeats the cosmetic-only promise");
  // S5: the restore preamble folds behind one conclusion line, full text intact inside.
  assert.match(shell, /<details class="settings-advanced settings-restore-note"><summary>会用备份覆盖当前曲库；恢复前请先读注意事项。<\/summary><p>会用备份覆盖当前曲库。先下载现有备份/);
  // 日期框定宽必须落在块级盒上：label 默认 inline，纯 width 会被浏览器整个无视（线上实测两框仍随按钮文案撑宽）。
  const maintCss = fs.readFileSync(path.join(assets, "settings.css"), "utf8");
  assert.match(maintCss, /\.settings-date-field \{ display: block; width: 220px; max-width: 100%; \}/, "the maintenance date fields sit on a block box so the pinned width actually applies");
});

test("clearing play history confirms first and only ever hides rows", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};refreshSettings=async()=>{};var confirmed=false;confirmDlg=async()=>confirmed");
  await h.run("ACT['settings-history-clear']()");
  assert.deepEqual(h.calls, [], "a declined dialog writes nothing");
  h.run("confirmed=true");
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/history" && opts?.method === "DELETE") return response({ ok: true, hidden: 12 });
    return response([]);
  };
  await h.run("ACT['settings-history-clear']()");
  assert.deepEqual(h.calls.filter(c => c.route === "/api/v1/history"), [{ method: "DELETE", route: "/api/v1/history" }], "the clear rides the admin DELETE, not a row delete");
  assert.equal(h.run("SETTINGS.busy.has('history-clear')"), false);
});

test("damaged-tag repair confirms before it writes and posts the REPAIR token", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};refreshSettings=async()=>{};var confirmed=false;confirmDlg=async()=>confirmed");
  h.fetchHandler = route => route === "/api/v1/settings/maintenance/text-preview" ? response({ count: 4 }) : response([]);
  await h.run("ACT['text-repair-apply']()");
  assert.deepEqual(h.calls, [{ method: "GET", route: "/api/v1/settings/maintenance/text-preview" }], "a declined dialog writes nothing");
  h.run("confirmed=true");
  const posted = [];
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/nodes") return response([]);
    if (route === "/api/v1/settings/maintenance/text-preview") return response({ count: 4 });
    assert.equal(route, "/api/v1/settings/maintenance/text-repair");
    posted.push(JSON.parse(opts.body));
    return response({ updated: 4 });
  };
  await h.run("ACT['text-repair-apply']()");
  assert.deepEqual(posted, [{ confirm: "REPAIR" }]);
  assert.equal(h.run("SETTINGS.busy.has('text-repair-apply')"), false);
});

test("damaged-tag repair does not write while an endpoint is playing", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};confirmDlg=async()=>true;refreshSettings=async()=>{}");
  const routes = [];
  h.fetchHandler = route => {
    routes.push(route);
    return route === "/api/v1/nodes" ? response([{ playing: true }]) : response({ count: 4 });
  };
  await h.run("ACT['text-repair-apply']()");
  assert.ok(routes.includes("/api/v1/nodes"), routes.join(","));
  assert.equal(routes.includes("/api/v1/settings/maintenance/text-repair"), false, "the write waits for idle endpoints");
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /正在播放/);
});

test("about carries the licensing material and removed sections fall back safely", () => {
  const h = harness();
  const sections = JSON.parse(h.run("JSON.stringify(SETTINGS_SECTIONS.map(s => s[0]))"));
  assert.deepEqual(sections, ["profile", "folders", "packages", "maintenance", "about"], "授权信息并入关于我们后分区表以关于我们收尾");
  assert.equal(h.run("typeof settingsAccountsShell"), "undefined");
  assert.equal(h.run("typeof settingsProtocolsShell"), "undefined");
  for (const section of ["accounts", "protocols", "authorization"]) {
    h.open(section);
    assert.equal(h.run("SETTINGS.section"), "profile");
    assert.doesNotMatch(h.html, /音乐服务账号|协议说明/);
  }
  const shell = h.run("shellSettings()");
  assert.match(shell, /settings-block-packages/);
  assert.doesNotMatch(shell, /settings-(block|content)-authorization/, "the retired section leaves no anchor chip or block behind");
  h.open("about");
  assert.match(h.html, /关于我们/);
  assert.match(h.html, /id="upd-body"/);
  assert.doesNotMatch(h.html, /settings-about-version/);
  const aboutShell = h.run("settingsSectionShell('about')");
  // 「关于我们」的六段顺序：产品介绍在前（回答这是什么），怎么连接居中（回答怎么用
  // 上它），原「授权信息」分区的验签说明与许可证、公钥卡垫在免责声明之前。顺序由
  // settings.js 的 about 分支拼装，这里钉住它，免得下一次改版把材料卡又顶回最前或沉到声明之后。
  assert.match(aboutShell, /^<section class="card"><h3>/, "the product card leads the about section");
  const intro = aboutShell.indexOf("Zephyr HiFi Kit");
  const connect = aboutShell.indexOf('id="connect-card"');
  const keyNote = aboutShell.indexOf("公钥仅用于验签");
  const lic = aboutShell.indexOf('id="lic-card"');
  const gpg = aboutShell.indexOf('id="gpg-card"');
  const disclaimer = aboutShell.indexOf("settings-disclaimer");
  assert.ok(intro > -1 && connect > intro, "the connect card renders below the product intro");
  assert.ok(keyNote > connect && lic > keyNote && gpg > lic, "the licensing note and key cards render between the connect card and the disclaimer");
  assert.ok(disclaimer > gpg, "the disclaimer still closes the about section");
  h.open("playback");
  assert.equal(h.run("SETTINGS.section"), "profile", "the retired playback section falls back to profile");
  assert.doesNotMatch(h.run("settingsSectionShell('about')"), /play-auth-host|remote-auth-card/, "遥控设备列表 moved to the device list, so settings keeps no second entry");
  h.open("profile");
  assert.doesNotMatch(h.run("settingsSectionShell('profile')"), /id="connect-card"/, "the connect card left the profile section");
  assert.ok(h.html.indexOf('id="connect-card"') > h.html.indexOf('id="settings-content-profile"'), "the connect card renders after the profile block");
  assert.ok(h.html.indexOf('id="connect-card"') < h.html.indexOf("settings-disclaimer"), "the connect card renders before the disclaimer card");
  assert.equal(h.calls.length, 0);
});

test("the connect-info card reads the console TLS facts and offers one-click copy", async () => {
  const h = harness(); h.open("about");
  assert.match(h.html, /解锁管理员后查看服务端接入地址/, "a locked visit keeps the card but not the addresses");
  assert.equal(h.calls.length, 0, "the locked card reads nothing");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true}; window.toasts=[]; toast=m=>{window.toasts.push(m)}; copyText=async t=>{window.copied=t;return true}");
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/tls") return response({ enabled: true, https_addr: "0.0.0.0:8443", sans: ["hifi", "hifi.local", "10.0.0.5", "192.168.1.20", "169.254.9.9"] });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run("settingsRefreshConnect()");
  const body = h.elements.get("#connect-body").innerHTML;
  // 手机推荐入口排最前，私有网段 IP 取两条，link-local 不展示。
  assert.ok(body.indexOf("https://hifi.local:8443") < body.indexOf("https://10.0.0.5:8443"), body);
  assert.match(body, /https:\/\/192\.168\.1\.20:8443/);
  assert.doesNotMatch(body, /169\.254/);
  assert.match(body, /data-act="connect-copy"/);
  await h.run(`ACT["connect-copy"]({kind:"https://hifi.local:8443"})`);
  assert.equal(h.run("window.copied"), "https://hifi.local:8443");
  assert.equal(JSON.stringify(h.run("window.toasts")), JSON.stringify(["已复制接入地址。"]));
  assert.equal(h.run("SETTINGS_SECTION_LOADERS.profile.length"), 1, "profile keeps only its admin profile reader");
  assert.equal(h.run("SETTINGS_SECTION_LOADERS.about.length"), 4, "the about block reads connect addresses, agent tokens, license keys and update status");
});

test("a failing connect-address read stays inside the card", async () => {
  const h = harness(); h.open("about");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true};toast=()=>{}");
  h.fetchHandler = () => { throw new Error("network down"); };
  await h.run("settingsRefreshConnect()");
  assert.match(h.elements.get("#connect-body").innerHTML, /无法连接服务器/, "the failure is painted inside the card");
  assert.equal(h.run("CONNECT.busy"), false);
  assert.equal(h.run("CONNECT.error") !== "", true, "the card remembers why it is empty");
});

test("live listen addresses outrank the stale certificate SANs after an IP move", async () => {
  const h = harness(); h.open("about");
  h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true};toast=()=>{}");
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/tls") return response({
      enabled: true, https_addr: "0.0.0.0:443",
      sans: ["zephyr.local", "192.168.0.42"],
      live_urls: ["https://192.168.0.29", "https://[2409:8a2b::1]"]
    });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run("settingsRefreshConnect()");
  const body = h.elements.get("#connect-body").innerHTML;
  assert.match(body, /https:\/\/192\.168\.0\.29/, "the address the host answers on today is offered");
  assert.doesNotMatch(body, /192\.168\.0\.42/, "the retired SAN address is pushed out by the live one");
  assert.ok(body.indexOf("https://zephyr.local") < body.indexOf("https://192.168.0.29"), "the .local name keeps its slot before live IPs");
  assert.ok(body.indexOf("https://192.168.0.29") < body.indexOf("2409:8a2b"), "private IPv4 outranks the IPv6 side address");
});

// The gate code is only useful if a phone can reach the same console, so the leading
// address is printed as a QR right under the rows (Wave 1 P0-2, landed on P0-1 card).
const connectTLS = route => {
  if (route === "/api/v1/settings/tls") return response({ enabled: true, https_addr: "0.0.0.0:8443", sans: ["hifi", "hifi.local", "10.0.0.5", "192.168.1.20", "169.254.9.9"] });
  throw new Error("Unexpected mock request: " + route);
};
const connectAdmin = h => h.run("SETTINGS.session={configured:true,authenticated:true,secure_context:true};toast=()=>{}");

test("the connect-info card prints its leading address as a scan code", async () => {
  const h = harness({ qr: true }); h.open("about");
  connectAdmin(h);
  h.fetchHandler = connectTLS;
  await h.run("settingsRefreshConnect()");
  const body = h.elements.get("#connect-body").innerHTML;
  const frame = /<div class="connect-qr qr-frame" role="img" aria-label="([^"]*)">([\s\S]*?)<\/div>/.exec(body);
  assert.ok(frame, "the card carries a scannable copy of the address");
  assert.ok(frame[1].length > 4, "and says what scanning it does");
  assert.match(frame[2], /^<svg class="qr-svg" viewBox="-2 -2 (\d+) \1" shape-rendering="crispEdges"/);
  // https://hifi.local:8443 is 23 bytes: version 2 plus two quiet modules on each side.
  assert.equal(/viewBox="-2 -2 (\d+)/.exec(frame[2])[1], "29");
  assert.ok(body.indexOf("connect-list") < body.indexOf("connect-qr"), "the plate sits under the address rows");
  assert.equal((body.match(/class="connect-qr qr-frame"/g) || []).length, 1, "one code, for the first address");
  assert.equal(h.run('qrSVG("https://hifi.local:8443")').length, frame[2].length, "the plate holds the leading address itself");
});

test("the connect card drops the plate when it cannot encode the address", async () => {
  const bare = harness(); bare.open("about");
  connectAdmin(bare);
  bare.fetchHandler = connectTLS;
  await bare.run("settingsRefreshConnect()");
  const body = bare.elements.get("#connect-body").innerHTML;
  assert.match(body, /https:\/\/hifi\.local:8443/, "the addresses stay listed without the encoder");
  assert.doesNotMatch(body, /connect-qr|qr-frame/);

  const h = harness({ qr: true }); h.open("about");
  connectAdmin(h);
  // The address in use leads the list, so an oversized one has to come from there.
  h.run('location.hostname = "living-room-music-server-0123456789.lab.example.com";');
  h.fetchHandler = connectTLS;
  await h.run("settingsRefreshConnect()");
  const long = h.elements.get("#connect-body").innerHTML;
  assert.match(long, /living-room-music-server-0123456789/, "the row is still copyable");
  assert.doesNotMatch(long, /connect-qr/, "an oversized address leaves no empty plate behind");
});

test("the connect plate says what it does in every console language", async () => {
  const css = fs.readFileSync(path.join(assets, "settings.css"), "utf8");
  assert.match(css, /\.connect-qr \{[^}]*width: fit-content/, "the plate shrinks to the code, not to the row");
  assert.match(css, /\.connect-qr \.qr-svg \{[^}]*width: min\(/, "and stays inside a phone screen");
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    const h = harness({ qr: true }); h.open("about");
    connectAdmin(h);
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    h.fetchHandler = connectTLS;
    await h.run("settingsRefreshConnect()");
    const label = /class="connect-qr qr-frame" role="img" aria-label="([^"]*)"/.exec(h.elements.get("#connect-body").innerHTML);
    assert.ok(label, locale + " keeps the plate labelled");
    if (locale === "en") assert.match(label[1], /scan/i, locale + " labels the frame in English");
    if (locale === "zh-TW") assert.match(label[1], /掃/, locale);
  }
});

/* 服务端访问方式 从设备列表的遥控卡搬进设置：这三枚开关配的是服务端本身，与接入地址、二维码
   同属「怎么连接」这张卡，也共用同一次 /settings/tls 读取——卡片不能为了开关再发一次 GET。 */
const accessSnapshot = { enabled: true, https_addr: "0.0.0.0:8443", sans: ["hifi.local"], play_pairing: false, admin_http: true, redirect: false };
const accessBody = () => response({ ...accessSnapshot });

test("the connect card offers the access switches as two-state controls", async () => {
  const h = harness(); h.open("about");
  connectAdmin(h);
  h.fetchHandler = accessBody;
  await h.run("settingsRefreshConnect()");
  const body = h.elements.get("#connect-body").innerHTML;
  const at = body.indexOf("服务端访问方式");
  assert.ok(at > 0, "the switches ride below the addresses in the same card");
  const block = body.slice(at);
  assert.equal((block.match(/data-act="settings-access-set"/g) || []).length, 6, "three rows, two states each");
  for (const kind of ["play_pairing=1", "play_pairing=0", "admin_http=1", "admin_http=0", "redirect_https=1", "redirect_https=0"]) {
    assert.match(block, new RegExp(`data-kind="${kind}"`), `the rail offers ${kind}`);
    assert.match(block, new RegExp(`data-kind="${kind}"[^>]*data-settings-admin`), `${kind} is administrator-gated`);
  }
  // 服务端报的那个状态就是实心按钮，所以这一行不需要图例也能读出来。
  assert.match(block, /class="btn primary xs"[^>]*data-kind="admin_http=1"/, "cleartext management is the live state");
  assert.match(block, /class="btn ghost xs"[^>]*data-kind="admin_http=0"/);
  assert.match(block, /class="btn primary xs"[^>]*data-kind="play_pairing=0"/, "pairing off is the live state");
  assert.match(block, /class="btn primary xs"[^>]*data-kind="redirect_https=0"/, "direct access is the live state");
  assert.equal((block.match(/class="settings-access-acts" role="group"[^>]*><button[^>]*data-act="settings-access-set"/g) || []).length, 3, "each switch sits in its own labelled rail");
  assert.doesNotMatch(block, /settings-badge|class="badge/, "a switch row carries no leftover badge");
  assert.equal(h.run("ACT['settings-access-set'] !== undefined"), true, "the switch dispatches through the settings action map");
  const css = fs.readFileSync(path.join(assets, "settings.css"), "utf8");
  assert.match(css, /\.settings-access-acts \{[^}]*grid-template-columns: repeat\(2, 7\.5rem\)/, "the two-cell rail lines the rows up");
  assert.match(css, /@media \(max-width: 640px\)[\s\S]*?\.settings-access-acts \{[^}]*grid-column: 1 \/ -1/, "a narrow card lets the rail take the whole row and stack");
});

test("an access switch patches the one field and keeps the row honest", async () => {
  const h = harness(); h.open("about");
  connectAdmin(h);
  const writes = [];
  let tlsReads = 0;
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/settings/tls") { tlsReads++; return accessBody(); }
    if (route === "/api/v1/settings/access" && method === "PATCH") {
      const body = JSON.parse(opts.body);
      writes.push(body);
      return response({
        play_pairing: !!body.play_pairing, admin_http: body.admin_http !== false,
        redirect_https: !!body.redirect_https, https_enabled: false, stored: true,
      });
    }
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run("settingsRefreshConnect()");
  assert.equal(tlsReads, 1, "one read carries both the addresses and the switches");
  await h.run("settingsAccessSet('play_pairing=1')");
  assert.equal(writes.length, 1, "one click is one write");
  assert.deepEqual(writes[0], { play_pairing: true }, "only the clicked switch is sent");
  // 开关从 CONNECT.tls 取状态，PATCH 的结果必须写回去，否则这一行画回改动前的样子。
  assert.equal(h.run("CONNECT.tls.play_pairing"), true, "the write result lands in the painted snapshot");
  assert.equal(tlsReads, 1, "the repaint comes from the response, not a second GET");
  await h.run("settingsAccessSet('redirect_https=1')");
  assert.deepEqual(writes.at(-1), { redirect_https: true }, "the row sends the API field, not its own key");
  assert.equal(h.run("CONNECT.tls.redirect"), true, "the response key is folded back into the snapshot");
  await h.run("settingsAccessSet('https_enabled=1')");
  await h.run("settingsAccessSet('')");
  assert.equal(writes.length, 2, "only a field the card rendered may be written");
  // 被拒时状态不动：这一行继续报服务端改之前的值，并且说清为什么。
  h.fetchHandler = (route, opts = {}) => (opts.method || "GET") === "PATCH"
    ? errorResponse(409, "settings_access_redirect_unavailable")
    : accessBody();
  const before = h.run("JSON.stringify(CONNECT.tls)");
  await h.run("settingsAccessSet('admin_http=0')");
  assert.equal(h.run("JSON.stringify(CONNECT.tls)"), before, "a refused change does not repaint as if it landed");
  assert.match(h.elements.get("#connect-body").innerHTML, /本机未监听 HTTPS/, "the refusal explains itself inside the card");
  assert.equal(h.run("SETTINGS.busy.size"), 0, "a refusal still releases the row's lock");
  h.fetchHandler = accessBody;
  await h.run("settingsRefreshConnect()");
  assert.doesNotMatch(h.elements.get("#connect-body").innerHTML, /本机未监听 HTTPS/, "a fresh read clears the stale refusal");
});

// 这些短语原先写在 play-access.js 里，搬文件时最容易漏的就是目录条目：设置词典按作者写的
// 简体原句取键，少一条就给所有语言送出简体字。
test("the access switches stay authored in every catalog locale", async () => {
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    for (const snapshot of [{ play_pairing: false, admin_http: true, redirect: false }, { play_pairing: true, admin_http: false, redirect: true }]) {
      const h = harness(); h.open("about");
      connectAdmin(h);
      h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
      h.fetchHandler = () => response({ ...accessSnapshot, ...snapshot });
      await h.run("settingsRefreshConnect()");
      const body = h.elements.get("#connect-body").innerHTML;
      const at = body.indexOf("settings-access-title");
      assert.ok(at > 0, locale + " keeps the block");
      const block = body.slice(at);
      assert.doesNotMatch(block, /settings\.\w+|undefined|NaN/, locale);
      if (locale === "en") {
        assert.match(block, /How the server is reached/, "the block is titled in English");
        assert.doesNotMatch(block, /[\u3400-\u9fff]/, locale + " still shows untranslated text");
      }
      if (locale === "zh-TW") assert.match(block, /伺服器存取方式/, locale);
    }
  }
});
test("about includes product, existing links, copyleft license terms and qualified third-party sources", () => {
  const h = harness(); h.open("about");
  assert.match(h.html, /Zephyr HiFi Kit/);
  assert.match(h.html, /和风HiFi音乐播放套件/);
  assert.doesNotMatch(h.html, /让音乐回归聆听，让管理化繁为简/);
  assert.doesNotMatch(h.html, /本地 \/ NAS 音乐库、ZAT 音频推流与播放终端/);
  for (const url of ["https://www.zephyr.hk", "https://github.com/Eyebright/Zephyr-HiFi-Kit", "https://github.com/Eyebright/Zephyr-HiFi-Kit/blob/main/LICENSE"]) {
    assert.ok(h.html.includes(`href="${url}" target="_blank" rel="noopener noreferrer"`));
  }
  const license = fs.readFileSync(path.join(__dirname, "../../LICENSE"), "utf8");
  // LICENSE carries the unmodified FSF text, whose headings keep the official indentation.
  assert.match(license, /^\s*GNU AFFERO GENERAL PUBLIC LICENSE$/m);
  assert.match(license, /^\s*Version 3, 19 November 2007$/m);
  assert.match(license, /^\s*13\. Remote Network Interaction; Use with the GNU General Public License\.$/m);
  assert.match(license, /^\s*END OF TERMS AND CONDITIONS$/m);
  assert.match(license, /Copyright \(C\) 2007 Free Software Foundation/);
  assert.doesNotMatch(license, /Zephyr HiFi Kit/, "LICENSE must stay the pure FSF text");
  // Project copyright and the AGPL §7 required notice live in NOTICE.
  const notice = fs.readFileSync(path.join(__dirname, "../../NOTICE"), "utf8");
  assert.ok(notice.includes("Copyright (c) 2026 Zephyr HiFi Kit contributors"));
  assert.match(notice, /GNU Affero General Public License/);
  assert.match(notice, /services@zephyr\.hk/);
  // Third-party material is inventoried separately and names the runtime components.
  const thirdParty = fs.readFileSync(path.join(__dirname, "../../THIRD_PARTY_NOTICES.md"), "utf8");
  assert.match(thirdParty, /third_party\/bitio/);
  assert.match(thirdParty, /nqptp/);
  assert.match(thirdParty, /Apache-2\.0/);
  assert.match(h.html, /Copyright \(c\) 2026 Zephyr HiFi Kit contributors/);
  assert.match(h.html, /GNU AGPL-3\.0 许可/);
  assert.match(h.html, /允许商业使用，通过网络提供服务时须同时提供对应源码/);
  assert.match(h.html, /保留版权声明及许可声明/);
  assert.match(h.html, /按“原样”提供，不作任何明示或默示保证/);
  assert.match(h.html, /第三方组件遵循各自许可/);
  assert.match(h.html, /商标归各自权利人所有/);
  assert.match(h.html, /不表示获得 Apple、腾讯、Signalyst 或其他权利人的官方授权、认证、背书或合作/);
  assert.doesNotMatch(h.run("settingsAboutShell()"), /当前尚未提供 QPlay 组件|Music Player Daemon 开源项目/, "the component-source table lives in 组件与软件包 now");
  assert.match(h.html, /不表示任何服务已安装或正在运行/);
  assert.match(h.html, /公开可获取不等于开源或可自由再分发/);
  assert.match(h.html, /在适用法律允许的范围内/);
  assert.match(h.html, /仅使用合法授权的音源与服务/);
  assert.match(h.html, /仅使用合法授权的音源与服务/);
  const disclaimer = h.html.match(/<section class="card settings-disclaimer"[^>]+>[\s\S]*?<\/section>/)?.[0];
  assert.ok(disclaimer);
  assert.match(disclaimer, /<h3 id="settings-disclaimer-title">[^]*?免责声明<\/h3>/);
  // S5: the five statements fold behind a one-line summary; nothing is deleted.
  assert.match(disclaimer, /<details class="settings-advanced settings-disclaimer-fold"><summary>许可、关联、支持边界、担保与合法使用共 5 条声明<\/summary><ul class="settings-disclaimer-list">/);
  for (const heading of ["许可与归属", "非官方关联", "支持边界", "无担保与责任限制", "合法使用"]) {
    assert.ok(disclaimer.includes(`<strong>${heading}：</strong>`));
  }
  assert.doesNotMatch(h.run("settingsAboutShell()"), /<input|尚未接入|暂无可用授权入口|data-act="tc-goto"/);
});

test("组件与软件包 carries the catalog and the APT sources, no prose table", () => {
  const h = harness();
  const html = h.run("settingsComponentsShell()");
  assert.doesNotMatch(html, /组件来源与获取渠道/, "the static prose table is gone");
  // The inventory: catalog hosts, BOM block, and the apt source card.
  assert.match(html, /id="cat-apps"/);
  assert.match(html, /id="bom-report"/);
  assert.match(html, /settings-advanced/);
  assert.match(html, /settings-apt-host/);
  assert.match(html, /安装源（APT）/);
  assert.match(html, /正在读取安装源…/);
  h.run("SETTINGS.aptSources=[{name:'deb.debian.org',url:'http://deb.debian.org/debian',components:'main',distros:['bookworm']}]");
  const withSrc = h.run("settingsComponentsShell()");
  assert.match(withSrc, /deb\.debian\.org/);
  assert.match(withSrc, /bookworm/);
  assert.deepEqual(h.run("JSON.stringify((SETTINGS_SECTION_LOADERS.packages||[]).length)"), "2");
  const zhTw = h.run(`I18n.setPreference("zh-TW"); const s = SETTINGS_SECTIONS.find(x => x[0] === "packages")[1]; I18n.setPreference("zh-CN"); s`);
  assert.equal(zhTw, "元件與軟體套件");
});

test("the MCP block rides inside 怎么连接: config for this host, tools, assets", () => {
  const h = harness();
  const html = h.run("settingsConnectShell()");
  assert.match(html, /id="connect-card"/);
  assert.ok(html.indexOf("connect-body") < html.indexOf("settings-plugin-title"), "connection addresses come first, agent access second");
  const plugin = html.match(/<div class="settings-mcp-block">[\s\S]*<\/div>/)?.[0];
  assert.ok(plugin, "the agent access block is rendered");
  assert.match(plugin, /HIFIHUB_BASE_URL&quot;: &quot;http:\/\/localhost:8080&quot;/, "the example points at the host serving this console");
  assert.match(plugin, /hifihub-mcp\.exe/);
  assert.match(plugin, /data-act="settings-mcp-copy"/);
  assert.match(plugin, /HIFIHUB_SESSION_COOKIE/);
  assert.match(plugin, /list_playback_devices → play_track → player_status/);
  const dts = [...plugin.matchAll(/<dt>([^<]+)<\/dt>/g)].map(m => m[1]).filter(x => x.includes("amd64") || x.includes("arm64"));
  assert.deepEqual(dts, ["Windows amd64", "Linux amd64", "Linux arm64"]);
  assert.ok(plugin.includes("Zephyr-HiFi-Kit-mcp-plugin-&lt;server-version&gt;-windows-amd64.zip"));
  assert.ok(plugin.includes("Zephyr-HiFi-Kit-mcp-plugin-&lt;server-version&gt;-linux-arm64.zip"));
  assert.match(plugin, /scripts\/build-plugin\.sh/);
  assert.equal((plugin.match(/target="_blank"/g) || []).length, 2);
  // 关于我们 itself no longer carries the plugin card.
  assert.doesNotMatch(h.run("settingsAboutShell()"), /settings-plugin-title/);
});

test("server self-update is merged into the about product card only", () => {
  const h = harness();
  const about = h.run("settingsAboutShell()");
  const maintenance = h.run("settingsMaintenanceShell()");
  const product = about.match(/<section class="card">[\s\S]*?<\/section>/)?.[0];
  assert.ok(product);
  assert.match(product, /Zephyr HiFi Kit/);
  assert.doesNotMatch(product, /settings-about-version/);
  assert.match(product, /class="settings-about-update" id="upd-body" data-update-scope="server"/);
  assert.equal((about.match(/id="upd-body"/g) || []).length, 1);
  assert.doesNotMatch(maintenance, /upd-body|upd-server|服务端自升级/);
  const shell = h.run("shellSettings()");
  assert.doesNotMatch(shell, /settings-block-stats|settings-content-stats/);
  assert.match(maintenance, /^<section class="card"><h3>音乐数据概况<\/h3><div id="settings-maintenance-counts"/);
  assert.equal((shell.match(/settings-maintenance-counts/g) || []).length, 1);
  assert.match(maintenance, /音乐数据备份/);
  assert.equal((about.match(/<section /g) || []).length, 2, "product and disclaimer: MCP moved into 怎么连接");
});

test("disabled self-update hides only its region and recovers without hiding product details", async () => {
  const h = harness(); h.open("about");
  h.fetchHandler = route => {
    assert.equal(route, "/api/v1/update/status");
    return errorResponse(503, "update_disabled");
  };
  await h.run("refreshUpdate()");
  const root = h.elements.get("#upd-body");
  assert.equal(root.style.display, "none");
  assert.equal(h.run("S.upd.disabled"), true);
  assert.match(h.html, /Zephyr HiFi Kit/);
  assert.match(h.html, /id="upd-body"/);
  assert.doesNotMatch(h.html, /settings-about-version/);

  h.fetchHandler = () => response({ server: { state: "idle", current: "0.83", latest: "0.85", available: true, auto_apply: false, feed_url: "" } });
  await h.run("refreshUpdate()");
  assert.equal(root.style.display, "");
  assert.equal(h.run("S.upd.disabled"), false);
  assert.match(h.elements.get("#upd-server").innerHTML, /0\.83/);
});

test("about refresh reads update status while locked, without metrics, terminal or music requests", async () => {
  const h = harness(); h.open("about");
  h.run("refreshKeys=async()=>{};refreshCatalog=async()=>{};settingsRefreshFolders=async()=>{};settingsRefreshMaintenance=async()=>{};settingsRefreshAllowedRoots=async()=>{}");
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/session") return response({ configured: true, authenticated: false, can_setup: false, secure_context: true });
    if (route === "/api/v1/update/status") return updateStatus({ current: "0.85" });
    throw new Error(`unexpected route ${route}`);
  };
  await h.run("refreshSettings()");
  assert.equal(h.run("settingsAdmin()"), false);
  const routes = h.calls.map(c => c.route);
  assert.deepEqual(routes, ["/api/v1/settings/session", "/api/v1/update/status"]);
  assert.ok(h.calls.every(c => c.method === "GET"));
  assert.match(h.elements.get("#upd-server").innerHTML, /v0\.85/);
  assert.match(h.html, /Zephyr HiFi Kit/);
  assert.doesNotMatch(h.html, /settings-about-version/);
});

test("invalid update status is unavailable without hiding product details and later recovers", async () => {
  for (const payload of [null, {}, { server: null }]) {
    const h = harness(); h.open("about");
    h.fetchHandler = route => {
      if (route === "/api/v1/update/status") return response(payload);
      throw new Error(`unexpected route ${route}`);
    };
    await h.run("refreshUpdate()");
    const root = h.elements.get("#upd-body");
    assert.equal(root.style.display, "");
    assert.equal(h.run("S.upd.disabled"), false);
    assert.match(root.innerHTML, /banner warn/);
    assert.match(h.html, /Zephyr HiFi Kit/);
    assert.doesNotMatch(h.html, /settings-about-version/);

    h.fetchHandler = () => updateStatus({ current: "0.85" });
    await h.run("refreshUpdate()");
    assert.equal(h.elements.get("#upd-body").style.display, "");
    assert.match(h.elements.get("#upd-server").innerHTML, /v0\.85/);
  }
});

test("server update version is inserted as text, not HTML", async () => {
  const h = harness(); h.open("about");
  h.fetchHandler = () => updateStatus({ current: '<img src=x onerror="bad">', latest: '<img src=x onerror="bad">' });
  await h.run("refreshUpdate()");
  const html = h.elements.get("#upd-server").innerHTML;
  assert.match(html, /&lt;img src=x onerror=&quot;bad&quot;&gt;/);
  assert.doesNotMatch(html, /<img src=x/);
});

test("the update panel names the source, channel, sync time and verification outcome", () => {
  const h = harness(); h.open("about");
  h.elements.set("#upd-server", { innerHTML: "" });
  const now = "Math.floor(Date.now()/1000)";
  h.run(`S.upd.server={state:'idle',current:'1.10',latest:'1.11',available:true,auto_apply:false,channel:'beta',checked_at:${now}-60};
    S.upd.manifest={kind:'manifest',channel:'beta',url:'https://mirror.internal/update/v1/beta.json',version:'1.11',sequence:7,trust:'verified',key_ids:['zephyr-update-2026a'],verified_at:${now}-60,expires_at:${now}+86400};
    paintUpdateServer()`);
  const html = h.elements.get("#upd-server").innerHTML;
  // What an operator on an isolated LAN needs to see without reading config files:
  // the document being followed, its channel, and whether it actually verified.
  assert.match(html, /mirror\.internal\/update\/v1\/beta\.json/);
  assert.match(html, /<span class="mono">beta<\/span>/);
  assert.match(html, /badge ok">已验签/);
  assert.match(html, /清单序列[\s\S]{0,60}>7</);
  assert.match(html, /上次验签/);
  assert.match(html, /清单有效期至/);
  assert.match(html, /zephyr-update-2026a/);
  h.run("I18n.setPreference('en'); paintUpdateServer()");
  assert.match(h.elements.get("#upd-server").innerHTML, /badge ok">Verified</);
});

test("a rejected manifest is announced as refused instead of looking like no update", () => {
  const h = harness(); h.open("about");
  h.elements.set("#upd-server", { innerHTML: "" });
  h.run(`S.upd.server={state:'idle',current:'1.10',latest:'1.10',available:false,auto_apply:false};
    S.upd.manifest={kind:'manifest',channel:'stable',url:'https://eyebright.github.io/Zephyr-HiFi-Kit/update/v1/stable.json',trust:'invalid',error:'清单序列回退：6 低于上次有效的 7'};
    paintUpdateServer()`);
  const html = h.elements.get("#upd-server").innerHTML;
  assert.match(html, /banner err/);
  assert.match(html, /签名清单校验未通过[^<]*清单序列回退/);
  assert.match(html, /badge err">验签失败/);
  // A fallback answer is a degraded but working state, so it warns rather than alarms.
  h.run(`S.upd.manifest={kind:'github',channel:'stable',trust:'fallback',error:'签名清单不可达（HTTP 404），已回退到 GitHub Releases 发布源'};
    paintUpdateServer()`);
  const fb = h.elements.get("#upd-server").innerHTML;
  assert.match(fb, /banner warn/);
  assert.match(fb, /badge warn">已回退旧源/);
  assert.doesNotMatch(fb, /banner err/);
  // Never checked is neither good nor bad.
  h.run("S.upd.manifest=null; paintUpdateServer()");
  assert.match(h.elements.get("#upd-server").innerHTML, /badge muted">尚未检查/);
});

test("manifest diagnostics stay text and a manual floor blocks the apply button", () => {
  const h = harness(); h.open("about");
  h.elements.set("#upd-server", { innerHTML: "" });
  h.run(`S.upd.server={state:'idle',current:'1.9',latest:'1.11',available:true,auto_apply:false,manual_from:'1.10'};
    S.upd.manifest={kind:'manifest',channel:'stable',url:'https://x/<img src=y>',trust:'invalid',error:'<img src=z onerror=bad>'};
    paintUpdateServer()`);
  const html = h.elements.get("#upd-server").innerHTML;
  assert.doesNotMatch(html, /<img src=y>|<img src=z/);
  assert.match(html, /&lt;img src=z onerror=bad&gt;/);
  // Below the published floor the unattended path is closed, so the console must not
  // invite a click the server would refuse.
  assert.match(html, /签名清单校验未通过/);
  assert.match(html, /当前版本低于 1\.10，请先手动升级/);
  const apply = html.match(/<button[^>]*data-act="upd-apply"[\s\S]*?<\/button>/);
  assert.ok(apply && /disabled/.test(apply[0]), `apply not disabled: ${html}`);
  assert.match(apply[0], /需手动升级/);
});

// v1.17 的事故：apply 同步挂住请求等下载，控制台 120 秒超时一 abort 就把服务端
// 下到一半的升级掐死（context canceled）。后台任务化之后：202 立刻返回、不再
// 设置长超时，409 也要分清"正在升级"与"播放门控"两条提示。
test("server upgrade is handed to the background instead of held open by the console", async () => {
  const h = harness();
  h.run(`S.upd={server:{available:true,latest:"1.18"}};confirmDlg=async()=>true;
    TOASTS=[];toast=(m,k)=>TOASTS.push([m,k]);paintUpdateServer=()=>{};
    TIMEOUTS=[];setTimeout=(fn,ms)=>{TIMEOUTS.push(ms);return 1};`);
  const seen = [];
  h.fetchHandler = (route, opts) => {
    if (route !== "/api/v1/update/apply") return response({});
    seen.push(opts);
    return response({ state: "applying", available: true, latest: "1.18" });
  };
  await h.run("updApply()");
  assert.equal(seen.length, 1, "apply sends exactly one request");
  assert.ok(seen[0].signal, "apply still runs under the default request budget");
  assert.equal(h.run("TIMEOUTS.includes(120000)"), false, "no per-request timeout override survives the detach");
  assert.equal(h.run("S.upd.server.state"), "applying", "the panel keeps tracking through the status poll");
  assert.match(h.run("TOASTS[0][0]"), /后台/, "the accepted upgrade says it continues in the background");
  h.fetchHandler = () => errorResponse(409, "update_apply_in_flight");
  await h.run("updApply()");
  const inflight = h.run("TOASTS[1]");
  assert.equal(inflight[1], "warn");
  assert.match(inflight[0], /正在进行中/, "a second click while running names the in-flight upgrade");
  h.fetchHandler = () => errorResponse(409, "update_busy");
  await h.run("updApply()");
  assert.match(h.run("TOASTS[2][0]"), /播放/, "the play-gate 409 keeps its own message");
});

test("the fleet header says whether targets came from the signed manifest", () => {
  const h = harness(); h.open("about");
  h.elements.set("#upd-fleet", { innerHTML: "" });
  h.run(`S.search=''; S.nodes=[{node_id:'n1',alias:'客厅'}];
    S.upd.fleet={target:'1.11',counts:{},policy:{},target_source:'manifest',android_channel:'1.11',nodes:[{node_id:'n1',current:'1.10',target:'1.11',state:'converged',attempts:0}]};
    paintUpdateFleet()`);
  const html = h.elements.get("#upd-fleet").innerHTML;
  assert.match(html, /目标来自签名清单/);
  assert.match(html, /安卓端渠道 1\.11/);
  h.run(`S.upd.fleet={target:'1.11',counts:{},policy:{},nodes:S.upd.fleet.nodes}; paintUpdateFleet()`);
  const legacy = h.elements.get("#upd-fleet").innerHTML;
  assert.doesNotMatch(legacy, /目标来自签名清单|安卓端渠道/);
});

test("the fleet table tags each in-flight row with its upgrade stage", () => {
  const h = harness(); h.open("about");
  h.elements.set("#upd-fleet", { innerHTML: "" });
  h.run(`S.search=''; S.nodes=[{node_id:'n1',alias:'客厅'},{node_id:'n2',alias:'书房'},{node_id:'n3',alias:'卧室'}];
    S.upd.fleet={target:'0.99',ring:1,ring_size:3,policy:{max_attempts:3},counts:{},nodes:[
      {node_id:'n1',current:'0.98',target:'0.99',state:'upgrading',stage:'download',attempts:1},
      {node_id:'n2',current:'0.98',target:'0.99',state:'upgrading',stage:'suspended_stage',attempts:1},
      {node_id:'n3',current:'0.99',target:'0.99',state:'converged',attempts:0}]};
    paintUpdateFleet()`);
  const html = h.elements.get("#upd-fleet").innerHTML;
  for (const [stage, label] of [["download", "下载中"], ["verify", "校验中"], ["dpkg", "安装中"], ["install", "安装中"], ["restart", "重启中"]]) {
    assert.equal(h.run(`fleetStageBadge(${JSON.stringify(stage)})`), `<span class="badge ${stage === "restart" ? "warn" : "info"}">${label}</span>`);
  }
  // An unrecognized stage is never leaked as a raw machine token; a converged row has none.
  assert.equal(h.run("fleetStageBadge('suspended_stage')"), "");
  assert.equal(h.run("fleetStageBadge('')"), "");
  assert.match(html, /badge info">下载中/);
  assert.equal((html.match(/badge (?:info|warn)">?(?:下载中|校验中|安装中|重启中)/g) || []).length, 1);
  h.run("I18n.setPreference('en'); paintUpdateFleet()");
  assert.match(h.elements.get("#upd-fleet").innerHTML, /badge info">Downloading/);
});

test("an android row points at the published version awaiting user confirmation", () => {
  const h = harness(); h.open("about");
  h.elements.set("#upd-fleet", { innerHTML: "" });
  h.run(`S.search=''; S.nodes=[{node_id:'a1',alias:'手机'}];
    S.upd.fleet={target:'0.99',counts:{},policy:{},nodes:[{node_id:'a1',current:'0.97',target:'0.99',state:'await_confirm',available_version:'0.99',attempts:0}]};
    paintUpdateFleet()`);
  const html = h.elements.get("#upd-fleet").innerHTML;
  assert.match(html, /badge gold">待用户确认/);
  assert.match(html, /已发布 0\.99，等待用户在终端确认/);
  assert.doesNotMatch(html, /await_confirm/);
  // Without a published package there is nothing to confirm, so no version line is invented.
  assert.equal(h.run(`fleetAwaitLine({state:'await_confirm',available_version:''})`), "");
  assert.equal(h.run(`fleetAwaitLine({state:'upgrading',available_version:'0.99'})`), "");
  h.run("I18n.setPreference('en'); paintUpdateFleet()");
  assert.match(h.elements.get("#upd-fleet").innerHTML, /Published 0\.99; waiting for the user/);
});

test("late update status cannot update a departed or newly rendered about page", async () => {
  for (const returnToAbout of [false, true]) {
    const h = harness(); h.open("about");
    const started = deferred(), pending = deferred();
    h.fetchHandler = route => {
      if (route === "/api/v1/update/status") { started.resolve(); return pending.promise; }
      throw new Error(`unexpected route ${route}`);
    };
    const old = h.run("refreshUpdate()"); await started.promise;
    h.run("setView('audit')");
    if (returnToAbout) h.open("about");
    pending.resolve(updateStatus({ current: "stale-test-version" })); await old;
    const html = h.elements.get("#upd-server")?.innerHTML || "";
    assert.doesNotMatch(html, /stale-test-version/);
    if (returnToAbout) assert.doesNotMatch(html, /v0\.85/);
  }
});

test("music sources show retained indexes and scan statistics with gated actions", () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.mounts = [
    {id:'active',kind:'local',target:'D:/Music',share:'Music',status:'mounted',last_scan:1700000000,scan_result:{added:1,updated:2,unchanged:3,removed:4,ignored:5}},
    {id:'saved',kind:'smb',target:'//nas/music',host:'nas',share:'music',status:'archived'},
    {id:'unsafe',kind:'local',target:'<img src=x>',share:'<script>bad</script>',status:'unmounted'}
  ]; SETTINGS.counts.set('active',6); settingsPaintSources()`);
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.equal(h.elements.get("#settings-source-count").textContent, "2 个已配置 · 1 个保留索引");
  assert.match(html, /新增 1 \/ 更新 2 \/ 未变 3 \/ 缺失 4/);
  // Rows the exclusion list dropped are counted apart from files that went missing, and the
  // segment stays out of the sentence until a scan actually reports one.
  assert.match(html, /排除 5/);
  assert.doesNotMatch(html, /排除 0/);
  assert.match(html, /上次成功扫描/);
  assert.match(html, /重新连接/);
  assert.match(html, /NAS 凭据已移除/);
  assert.match(html, /移除并保留索引/);
  assert.match(html, /删除该源及其索引/);
  assert.match(html, /data-legacy="lib-scan-full"/);
  assert.match(html, /&lt;script&gt;bad&lt;\/script&gt;/);
  assert.doesNotMatch(html, /<script>bad|<img src=x>/);
  for (const button of html.matchAll(/<button[^>]*>/g)) assert.match(button[0], / disabled/);
  h.run("SETTINGS.session={authenticated:true};settingsPaintSources()");
  const enabled = h.elements.get("#settings-sources").innerHTML;
  assert.doesNotMatch(enabled.match(/<button[^>]*data-id="active"[^>]*data-legacy="lib-scan"[^>]*>/)[0], / disabled/);
  assert.match(enabled.match(/<button[^>]*data-id="saved"[^>]*data-legacy="lib-scan"[^>]*>/)[0], / disabled/);
});

// S1: the action row shows 更新扫描 / 编辑源 / 更多… and nothing else; every folded
// action stays in the DOM (two clicks away) and both destructive ones keep the
// danger styling plus their own confirm dialogs (covered by the ACT tests below).
test("music source actions fold behind a more menu without losing the danger cluster", () => {
  const h = harness(); h.open("folders");
  h.run("SETTINGS.session={authenticated:true};SETTINGS.mounts=[{id:'a',kind:'local',target:'D:/Music',share:'Music',status:'mounted'}];settingsPaintSources()");
  const html = h.elements.get("#settings-sources").innerHTML;
  const region = html.split('class="settings-source-actions">')[1].split('id="scan-prog-')[0];
  const [inline, folded] = region.split('<details class="settings-source-more">');
  assert.ok(folded.includes("</details>"), "folded menu must stay closed by default");
  assert.ok((inline.match(/<button/g) || []).length <= 2, "常态可见按钮（含更多开关）≤3");
  assert.match(inline, /更新扫描/);
  assert.match(inline, /data-legacy="lib-scan"/);
  assert.match(inline, /settings-mount-edit/);
  assert.match(folded, /^<summary>更多…<\/summary>/);
  for (const label of ["重新读取全部文件", "停用目录", "连接检测", "移除并保留索引", "删除该源及其索引"]) {
    assert.match(folded, new RegExp(label));
    assert.doesNotMatch(inline, new RegExp(label));
  }
  assert.match(folded, /data-legacy="lib-scan-full"/);
  assert.match(folded, /data-legacy="lib-unmount"/);
  assert.equal((folded.match(/class="btn danger sm"/g) || []).length, 2);
  assert.match(folded, /<span class="settings-source-danger">/);
});

// Regression: an English comment block inside the template used to leak into the DOM,
// leaving an unmatched <details> that wrapped the action row.
test("music source markup leaks neither template comments nor an unexpected details menu", () => {
  const h = harness(); h.open("folders");
  h.run("SETTINGS.session={authenticated:true};SETTINGS.mounts=[{id:'a',kind:'local',target:'D:/Music',share:'Music',status:'mounted'}];settingsPaintSources()");
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.doesNotMatch(html, /\/\/\s*S1/);
  const region = html.split('class="settings-source-actions">')[1].split('id="scan-prog-')[0];
  const beforeMenu = region.split('<details class="settings-source-more">')[0];
  assert.doesNotMatch(beforeMenu, /<details/);
  assert.equal((beforeMenu.match(/<\/details>/g) || []).length, 0);
  assert.equal((region.match(/<details/g) || []).length, 1, "only the intentional more menu opens");
  assert.equal((region.match(/<\/details>/g) || []).length, 1);
});

// The row is a two-state switch with a required interval, rendered only once the
// console is unlocked: a locked page must not even receive controls a stray click
// could submit.
test("per-source scan controls appear only once the console is unlocked", () => {
  const h = harness(); h.open("folders");
  h.run("SETTINGS.mounts=[{id:'a',kind:'local',target:'D:/Music',share:'Music',status:'mounted',auto_scan:0,scan_interval_min:45}]");
  h.run("settingsPaintSources()");
  assert.doesNotMatch(h.elements.get("#settings-sources").innerHTML, /settings-source-scan|settings-scan-a-/);
  h.run("SETTINGS.session={authenticated:true};settingsPaintSources()");
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.match(html, /class="settings-source-scan" data-settings-form="settings-mount-scan-save" data-id="a"/);
  assert.match(html, /<fieldset data-settings-admin data-settings-task="scan:a">/);
  assert.match(html.split('id="settings-scan-a-enabled"')[1].split(">")[0], /data-change="settings-mount-scan"/);
  assert.doesNotMatch(html.split('id="settings-scan-a-enabled"')[1].split(">")[0], /checked/);
  // Off hides the interval and disables it instead of leaving an empty box to fill in.
  assert.match(html, /class="field hidden" id="settings-scan-a-interval-field"/);
  assert.match(html.split('id="settings-scan-a-interval"')[1].slice(0, 400), /min="1" max="43200" step="1" value="45" disabled/);
  assert.match(html, /<div class="f-hint">/);
  assert.match(html, /id="settings-scan-a-save"[^>]*data-settings-blocked="true"[^>]* disabled/);
  // Every authored label of the row is in the catalog, so an English console renders
  // no leftover simplified Chinese and keeps the server data (the path) intact.
  h.run("I18n.setPreference('en');settingsPaintSources()");
  const english = h.elements.get("#settings-sources").innerHTML;
  assert.doesNotMatch(english.split("settings-source-scan")[1].split("</form>")[0], /[\u3400-\u9fff]/);
  assert.match(english, /Auto-scan · Interval \(minutes\) · Save scan settings|Auto-scan[\s\S]*Interval \(minutes\)[\s\S]*Save scan settings/);
  assert.match(english, /D:\/Music/);
});

// The two stored columns are the whole state: a retired -1, a value the console could
// not have written, or a source that predates them all read as scheduled, and the 0
// interval shows the 120 minutes it stands for rather than an empty field.
test("the scan row reads the stored columns as two states", () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'legacy',kind:'local',target:'D:/a',status:'mounted',auto_scan:-1,scan_interval_min:0},
    {id:'never',kind:'local',target:'D:/b',status:'mounted',auto_scan:0,scan_interval_min:15},
    {id:'own',kind:'smb',host:'nas',share:'music',status:'mounted',auto_scan:1,scan_interval_min:45},
    {id:'broken',kind:'local',target:'D:/d',status:'mounted',auto_scan:7,scan_interval_min:-3},
    {id:'fresh',kind:'local',target:'D:/e',status:'mounted'}
  ];settingsPaintSources()`);
  const html = h.elements.get("#settings-sources").innerHTML;
  const on = id => html.split('id="settings-scan-' + id + '-enabled"')[1].split(">")[0].includes("checked");
  const shown = id => html.includes(`class="field" id="settings-scan-${id}-interval-field"`);
  const value = id => html.split('id="settings-scan-' + id + '-interval"')[1].slice(0, 400).match(/ value="([^"]*)"/)[1];
  assert.deepEqual([on("legacy"), on("never"), on("own"), on("broken"), on("fresh")], [true, false, true, true, true]);
  assert.deepEqual([shown("legacy"), shown("never"), shown("own"), shown("broken"), shown("fresh")], [true, false, true, true, true]);
  assert.deepEqual([value("legacy"), value("never"), value("own"), value("broken"), value("fresh")], ["120", "15", "45", "120", "120"]);
});

// Omitting the fields would mean "keep the stored value", so every save states both scan
// columns and the exclusion list, and the identity fields go back exactly as they were read.
test("saving a source schedule PATCHes the scan columns and the exclusion list", async () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'nas',kind:'smb',host:'NAS',share:'music',target:'/mnt/nas',username:'guest',domain:'WORK',version:'3.1.1',text_encoding:'utf-8',writable:true,status:'mounted',auto_scan:-1,scan_interval_min:0}
  ];settingsPaintSources();toast=()=>{}`);
  const bodies = [];
  h.fetchHandler = (route, opts) => {
    bodies.push({ route, method: opts.method, body: JSON.parse(opts.body) });
    return response({ id: 'nas', kind: 'smb', host: 'nas', share: 'music', status: 'mounted', auto_scan: 1, scan_interval_min: 45 });
  };
  h.elements.set("#settings-scan-nas-enabled", { checked: true });
  h.elements.set("#settings-scan-nas-interval", { value: "45" });
  await h.run("settingsSaveMountScan('nas')");
  assert.equal(bodies[0].method + " " + bodies[0].route, "PATCH /api/v1/mounts/nas");
  assert.deepEqual(bodies[0].body, {
    kind: "smb", host: "NAS", share: "music", username: "guest", password: "", domain: "WORK",
    version: "3.1.1", text_encoding: "utf-8", writable: true, auto_scan: 1, scan_interval_min: 45, ignore_dirs: ""
  });
  assert.equal(h.run("SETTINGS.mounts[0].auto_scan"), 1);
  assert.equal(h.run("SETTINGS.mounts[0].scan_interval_min"), 45);
  assert.deepEqual(h.calls.map(c => c.method), ["PATCH"], "the row updates from the response without re-reading the list");
  // Switching off is an explicit 0 — the retired -1 can never be written again — while
  // the now hidden interval keeps the stored value instead of the leftover number.
  h.elements.get("#settings-scan-nas-enabled").checked = false;
  await h.run("settingsSaveMountScan('nas')");
  assert.deepEqual(bodies[1].body.auto_scan, 0);
  assert.deepEqual(bodies[1].body.scan_interval_min, 45);
});

// A plain local source is the one kind whose physical location may be corrected
// in place: the editor leaves settings-edit-path writable, the hint explains the
// repair flow, and saving PATCHes the edited absolute path back to the server.
test("the local editor fixes the absolute path in place", async () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'loc',kind:'local',target:'/mnt/old/music',share:'music',status:'error',text_encoding:'auto'}
  ];settingsPaintSources();toast=()=>{};refreshSettings=async()=>{}`);
  const path = { value: "/mnt/old/music", innerHTML: "", focus() {} };
  for (const [id, el] of [["settings-edit-path", path], ["settings-edit-label", { value: "music" }], ["settings-edit-encoding", { value: "auto" }], ["settings-edit-error", { innerHTML: "" }]]) {
    h.elements.set("#" + id, el);
  }
  h.elements.get("#settings-folder-editor").scrollIntoView = () => {};
  h.run("settingsEditMount('loc')");
  assert.match(h.elements.get("#settings-folder-editor").innerHTML, /可就地修正绝对目录/, "the hint offers in-place repair, not a new source");
  assert.equal(path.readOnly, undefined, "the path field is no longer swept to read-only");
  const bodies = [];
  h.fetchHandler = (route, opts) => {
    bodies.push({ route, method: opts.method, body: JSON.parse(opts.body) });
    return response({ id: 'loc', kind: 'local', target: '/mnt/zephyr/music', share: 'music', status: 'unmounted' });
  };
  path.value = "/mnt/zephyr/music";
  await h.run("settingsSaveMount('loc')");
  assert.equal(bodies.length, 1);
  assert.equal(bodies[0].method + " " + bodies[0].route, "PATCH /api/v1/mounts/loc");
  assert.deepEqual(bodies[0].body, { kind: "local", path: "/mnt/zephyr/music", share: "music", text_encoding: "auto" });
  // A browser-local relative path is refused client-side before any request.
  path.value = "music/2020";
  await h.run("settingsSaveMount('loc')");
  assert.equal(bodies.length, 1, "no PATCH for an invalid path");
  assert.match(h.elements.get("#settings-edit-error").innerHTML, /请输入服务端绝对目录/);
});

// An SMB row riding on a system-managed mount (external=true) shows the mount
// point as its editable location: the hint drops the credential advice, the
// path travels in the PATCH, and an invalid path is refused client-side.
test("the editor fixes a system-mounted SMB source at its mount point", async () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'nas',kind:'smb',host:'192.168.0.138',share:'music',target:'/mnt/zephyr/music',status:'mounted',external:true,version:'3.0',username:'admin',text_encoding:'auto'}
  ];settingsPaintSources();toast=()=>{};refreshSettings=async()=>{}`);
  const path = { value: "/mnt/zephyr/music", focus() {} };
  for (const [id, el] of [["settings-edit-path", path], ["settings-edit-host", { value: "192.168.0.138" }], ["settings-edit-share", { value: "music" }],
    ["settings-edit-username", { value: "admin" }], ["settings-edit-password", { value: "" }], ["settings-edit-domain", { value: "" }],
    ["settings-edit-version", { value: "3.0" }], ["settings-edit-writable", { checked: false }], ["settings-edit-encoding", { value: "auto" }],
    ["settings-edit-error", { innerHTML: "" }]]) {
    h.elements.set("#" + id, el);
  }
  h.elements.get("#settings-folder-editor").scrollIntoView = () => {};
  h.run("settingsEditMount('nas')");
  const editor = h.elements.get("#settings-folder-editor").innerHTML;
  assert.match(editor, /settings-edit-path/, "the mount point field is present");
  assert.match(editor, /本机挂载点/, "the field is labelled as the system mount");
  assert.match(editor, /该源沿用系统挂载点/, "the hint explains the fstab ownership");
  assert.equal(path.readOnly, undefined);
  assert.equal(h.elements.get("#settings-edit-host").readOnly, true, "the share identity stays read-only");
  const bodies = [];
  h.fetchHandler = (route, opts) => {
    bodies.push({ route, method: opts.method, body: JSON.parse(opts.body) });
    return response({ id: 'nas', kind: 'smb', host: '192.168.0.138', share: 'music', target: '/mnt/zephyr-music', status: 'mounted', external: true });
  };
  path.value = "/mnt/zephyr-music";
  await h.run("settingsSaveMount('nas')");
  assert.equal(bodies.length, 1);
  assert.equal(bodies[0].method + " " + bodies[0].route, "PATCH /api/v1/mounts/nas");
  assert.deepEqual(bodies[0].body, { kind: "smb", host: "192.168.0.138", share: "music", username: "admin", password: "", domain: "", version: "3.0", text_encoding: "auto", writable: false, path: "/mnt/zephyr-music" });
  // A relative path never reaches the server for this kind either.
  path.value = "zephyr-music";
  await h.run("settingsSaveMount('nas')");
  assert.equal(bodies.length, 1, "no PATCH for an invalid mount point");
  assert.match(h.elements.get("#settings-edit-error").innerHTML, /请输入服务端绝对目录/);
});

test("an unusable interval is refused in the row before any request", async () => {
  for (const raw of ["0", "-5", "43201", "12.5", "abc", ""]) {
    const h = harness(); h.open("folders");
    h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
      {id:'a',kind:'local',target:'D:/M',share:'Music',status:'mounted',auto_scan:1,scan_interval_min:60}
    ];settingsPaintSources();toast=()=>{}`);
    h.fetchHandler = () => { throw new Error("must not reach the server"); };
    h.elements.set("#settings-scan-a-enabled", { checked: true });
    h.elements.set("#settings-scan-a-interval", { value: raw, focus() {} });
    h.elements.set("#settings-scan-error-a", { innerHTML: "" });
    await h.run("settingsSaveMountScan('a')");
    assert.deepEqual(h.calls, [], raw);
    assert.match(h.elements.get("#settings-scan-error-a").innerHTML, /扫描间隔须为 1 至 43,200 分钟的整数/, raw);
  }
});

// The save button is the only writer in the row, so it doubles as the validator: it
// stays blocked while the row matches the stored value or cannot be stored.
test("the row switch owns the interval field and the save button", () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'a',kind:'local',target:'D:/M',share:'Music',status:'mounted',auto_scan:1,scan_interval_min:60}
  ];settingsPaintSources()`);
  const classes = new Set();
  const field = { classList: { toggle(name, on) { if (on) classes.add(name); else classes.delete(name); } } };
  const enabled = { checked: true }, interval = { value: "60", disabled: false }, save = { dataset: {}, disabled: true };
  for (const [selector, el] of [["interval-field", field], ["enabled", enabled], ["interval", interval], ["save", save]]) {
    h.elements.set("#settings-scan-a-" + selector, el);
  }
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, "true", "nothing has changed yet");
  assert.equal(interval.disabled, false);
  interval.value = "45";
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, undefined);
  assert.equal(save.disabled, false);
  enabled.checked = false;
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(classes.has("hidden"), true, "a source that never auto-scans has no interval to edit");
  assert.equal(interval.disabled, true);
  assert.equal(save.dataset.settingsBlocked, undefined, "switching the source off is itself a change");
  interval.value = "43201";
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, undefined, "a hidden field cannot make the row unsavable");
  enabled.checked = true;
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(classes.has("hidden"), false);
  assert.equal(save.dataset.settingsBlocked, "true", "the out-of-range number blocks again once the switch is back on");
});

// The count belongs to the last-scan sentence, so it travels with it in every language the
// console speaks. Both Chinese variants keep the same word, and English names it apart from
// "missing", which is the distinction the server makes too.
test("the excluded row count reads in every console language", () => {
  for (const [locale, phrase] of [["zh-CN", "排除 5"], ["zh-TW", "排除 5"], ["en", "excluded 5"]]) {
    const h = harness(); h.open("folders");
    h.run(`I18n.setPreference(${JSON.stringify(locale)});SETTINGS.mounts=[
      {id:'a',kind:'local',target:'D:/M',share:'Music',status:'mounted',last_scan:1700000000,scan_result:{added:1,updated:2,unchanged:3,removed:4,ignored:5}}
    ];settingsPaintSources()`);
    const html = h.elements.get("#settings-sources").innerHTML;
    assert.ok(html.includes(phrase), locale + " reports the excluded rows");
    if (locale === "en") assert.ok(!/缺失|未变|排除/.test(html), locale + " leaves the summary untranslated: " + html.slice(0, 400));
  }
});

// The directory exclusion list belongs to the same row as the schedule, because it is the
// other half of what a source indexes. The textarea carries the stored lines, the save
// button wakes only on a real difference, the body goes out normalized the way the server
// normalizes it, and the confirmation says the cleanup lands on the next scan.
test("the scan row edits the exclusion list and saves it normalized", async () => {
  const h = harness(); h.open("folders");
  const storedList = "Sample\n母带4 740G/24bit母带精品2";
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'a',kind:'local',target:'D:/M',share:'Music',status:'mounted',auto_scan:1,scan_interval_min:60,ignore_dirs:${JSON.stringify(storedList)}}
  ];settingsPaintSources()`);
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.match(html, new RegExp('id="settings-scan-a-ignore"[^>]*rows="2"[^>]*>' + storedList.replace("/", "\\/") + "<"), "the stored list is in the textarea");
  const save = { dataset: { settingsBlocked: "true" }, disabled: true };
  const ignore = { value: storedList };
  h.elements.set("#settings-scan-a-save", save);
  h.elements.set("#settings-scan-a-enabled", { checked: true });
  h.elements.set("#settings-scan-a-interval", { value: "60" });
  h.elements.set("#settings-scan-a-ignore", ignore);
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, "true", "an untouched list is not a change");
  ignore.value = "  Sample \n\nSample\n母带4 740G/24bit母带精品2/Stockfisch 老虎鱼合集";
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, undefined, "a deeper path is a change");
  const bodies = [];
  h.fetchHandler = (route, opts) => {
    bodies.push({ route, body: JSON.parse(opts.body) });
    return response({ id: 'a', kind: 'local', target: 'D:/M', share: 'Music', status: 'mounted', auto_scan: 1, scan_interval_min: 60, ignore_dirs: "Sample\n母带4 740G/24bit母带精品2/Stockfisch 老虎鱼合集" });
  };
  h.run("__toasts=[];toast=m=>__toasts.push(m)");
  await h.run("settingsSaveMountScan('a')");
  assert.equal(bodies[0].route, "/api/v1/mounts/a");
  // Blank lines and a repeated entry never reach the server as work, and the leading space
  // is not part of the folder name.
  assert.equal(bodies[0].body.ignore_dirs, "Sample\n母带4 740G/24bit母带精品2/Stockfisch 老虎鱼合集");
  assert.match(h.run("__toasts.join('|')"), /忽略目录已保存/, "the toast explains the deferred cleanup");
  assert.equal(h.run("SETTINGS.mounts[0].ignore_dirs"), "Sample\n母带4 740G/24bit母带精品2/Stockfisch 老虎鱼合集");
  // Emptying the list is itself a change and goes out as "", which the server reads as
  // "index everything" rather than as "no opinion".
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, "true", "the repaint starts from the saved list");
  ignore.value = "   ";
  h.run("CHG['settings-mount-scan']({dataset:{id:'a'}})");
  assert.equal(save.dataset.settingsBlocked, undefined);
  await h.run("settingsSaveMountScan('a')");
  assert.equal(bodies[1].body.ignore_dirs, "");
});

// The row is the only place the list is edited, so its labels are authored Chinese with a
// catalog entry behind them: an English console must show no leftover simplified Chinese and
// must leave the path data alone.
test("the exclusion list controls are translated like the rest of the row", () => {
  for (const [locale, label, hint] of [
    ["zh-CN", "忽略目录（每行一个）", "路径相对于该音乐源的根目录"],
    ["zh-TW", "忽略目錄（每行一個）", "路徑相對於此音樂來源的根目錄"],
    ["en", "Ignored directories (one per line)", "Paths are relative to the root of this source"],
  ]) {
    const h = harness(); h.open("folders");
    h.run(`I18n.setPreference(${JSON.stringify(locale)});SETTINGS.session={authenticated:true};SETTINGS.mounts=[
      {id:'a',kind:'local',target:'D:/M',share:'Music',status:'mounted',auto_scan:1,scan_interval_min:60,ignore_dirs:'Sample'}
    ];settingsPaintSources()`);
    const row = h.elements.get("#settings-sources").innerHTML.split('class="settings-source-scan"')[1].split("</form>")[0];
    assert.ok(row.includes(label), locale + " labels the field");
    assert.ok(row.includes(hint), locale + " explains the field");
    assert.ok(row.includes(">Sample<"), locale + " keeps the stored directory");
    if (locale === "en") assert.ok(!/[\u3400-\u9fff]/.test(row.replace("Sample", "")), locale + " leaves no untranslated text: " + row);
  }
});

// A source the console just added comes back auto_scan 1 / scan_interval_min 0: the row
// must show it as scheduled on the default interval, and the first save states that
// interval explicitly so the source is unambiguously due on its own clock.
test("a new source reads as scheduled on the default interval and saves it explicitly", async () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.session={authenticated:true};SETTINGS.mounts=[
    {id:'new',kind:'local',target:'D:/new',share:'new',status:'mounted',auto_scan:1,scan_interval_min:0}
  ];settingsPaintSources();toast=()=>{}`);
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.match(html.split('id="settings-scan-new-enabled"')[1].split(">")[0], /checked/);
  assert.match(html.split('id="settings-scan-new-interval"')[1].slice(0, 400), / value="120"/);
  const bodies = [];
  h.fetchHandler = (route, opts) => {
    bodies.push(JSON.parse(opts.body));
    return response({ id: 'new', kind: 'local', target: 'D:/new', share: 'new', status: 'mounted', auto_scan: 1, scan_interval_min: 120 });
  };
  h.elements.set("#settings-scan-new-enabled", { checked: true });
  h.elements.set("#settings-scan-new-interval", { value: "120" });
  await h.run("settingsSaveMountScan('new')");
  assert.deepEqual(bodies, [{ kind: "local", path: "D:/new", share: "new", text_encoding: "auto", auto_scan: 1, scan_interval_min: 120, ignore_dirs: "" }]);
});

// The global card is gone, so nothing on the page may reference it: no markup, no state,
// no helper and no request to the retired write endpoint.
test("the folders page carries no global automatic scan card", () => {
  const h = harness(); h.open("folders");
  const shell = h.run("shellSettings()");
  assert.doesNotMatch(shell, /settings-autoscan|跟随全局|这里是自动增量扫描的总闸|data-settings-task="autoscan"/);
  assert.equal(h.run("SETTINGS.autoscan"), undefined);
  // typeof reads "undefined" for an identifier the script no longer declares at all.
  for (const name of ["settingsPaintAutoScan", "settingsRefreshAutoScan", "settingsSaveAutoScan",
    "settingsResetAutoScan", "settingsAutoScanState", "AUTO_SCAN_MODES", "AUTO_SCAN_FOLLOW"]) {
    assert.equal(h.run(`typeof ${name}`), "undefined", name);
  }
  assert.equal(h.run("ACT['settings-autoscan-save'] === undefined && ACT['settings-autoscan-reset'] === undefined"), true);
  // The row is still the only scan control, and the page refresh keeps going through it.
  h.run("SETTINGS.session={authenticated:true};SETTINGS.mounts=[{id:'a',kind:'local',target:'D:/a',status:'mounted',auto_scan:1,scan_interval_min:30}];settingsPaintSources()");
  assert.match(h.elements.get("#settings-sources").innerHTML, /class="settings-source-scan"/);
});

test("source scan actions use incremental by default and confirm full repair", async () => {
  const h = harness(); h.open("folders");
  h.fetchHandler = (route, opts) => {
    if ((opts.method || "GET") === "POST") return response({started:true});
    return response({mount_id:"x",running:false,phase:"done",walked:3,added:1,updated:1,unchanged:1,removed:0,covers_filled:0});
  };
  h.run(`var notices=[], confirmed=false;
    toast=message=>notices.push(message);refreshCurrent=async()=>{};confirmDlg=async()=>confirmed`);
  await h.run("ACT['lib-scan']({id:'source/id'})");
  await new Promise(r => process.nextTick(r));
  assert.deepEqual(h.calls.slice(0, 2), [{method:"POST",route:"/api/v1/mounts/source%2Fid/scan"},{method:"GET",route:"/api/v1/mounts/source%2Fid/scan/progress"}]);
  assert.match(h.run("notices[0]"), /后台开始/);
  assert.match(h.run("notices[1]"), /新增 1 \/ 更新 1 \/ 未变 1/);
  const before = h.calls.length;
  await h.run("ACT['lib-scan-full']({id:'a'})");
  assert.equal(h.calls.length, before);
  h.run("confirmed=true");
  await h.run("ACT['lib-scan-full']({id:'a'})");
  await new Promise(r => process.nextTick(r));
  assert.equal(h.calls[before].route, "/api/v1/mounts/a/scan?mode=full");
  assert.equal(h.calls[before+1].route, "/api/v1/mounts/a/scan/progress");
});

test("retaining an index and permanent deletion are separate confirmed requests", async () => {
  const h = harness(); h.open("folders");
  h.fetchHandler = () => response({});
  h.run(`var dialogs=[], confirmed=false;
    toast=()=>{};refreshCurrent=async()=>{};confirmDlg=async options=>{dialogs.push(options);return confirmed}`);
  await h.run("ACT['lib-archive']({id:'a'})");
  await h.run("ACT['lib-delete']({id:'a'})");
  assert.equal(h.calls.length, 0);
  h.run("confirmed=true");
  await h.run("ACT['lib-archive']({id:'a'})");
  await h.run("ACT['lib-delete']({id:'a'})");
  assert.deepEqual(h.calls, [
    {method:"POST",route:"/api/v1/mounts/a/archive"}, {method:"DELETE",route:"/api/v1/mounts/a"}
  ]);
  assert.match(h.run("dialogs[0].message"), /索引、封面、播放列表与历史仍保留/);
  assert.match(h.run("dialogs[1].message"), /同一地址下次添加要重新扫描/);
});

test("source management actions reject locked, duplicate and unknown operations", async () => {
  const h = harness(); h.open("folders");
  h.run(`var sourceActions=0;toast=()=>{};refreshSettings=async()=>{};
    ACT['lib-scan-full']=async()=>{sourceActions++}`);
  await h.run("settingsMountAction({id:'a',legacy:'lib-scan-full'})");
  assert.equal(h.run("sourceActions"), 0);
  h.run("SETTINGS.session={authenticated:true};SETTINGS.busy.add('mount:a')");
  await h.run("settingsMountAction({id:'a',legacy:'lib-scan-full'})");
  assert.equal(h.run("sourceActions"), 0);
  h.run("SETTINGS.busy.clear()");
  await h.run("settingsMountAction({id:'a',legacy:'unexpected'})");
  await h.run("settingsMountAction({id:'a',legacy:'lib-scan-full'})");
  assert.equal(h.run("sourceActions"), 1);
  assert.equal(h.run("SETTINGS.busy.size"), 0);
});

test("deleting a source during a scan marks the task busy and shows the busy sentence", async () => {
  const h = harness(); h.open("folders");
  const env = { code: "library_busy", message_code: "errors.library_busy", error: "library scan or source operation in progress" };
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  h.fetchHandler = (route, opts) => (opts.method === "DELETE"
    ? gate.then(() => ({ ok: false, status: 409, json: async () => env, text: async () => JSON.stringify(env) }))
    : response({}));
  h.run(`SETTINGS.session={authenticated:true};window.__t=[];toast=m=>window.__t.push(m);
    refreshCurrent=async()=>{};refreshSettings=async()=>{};confirmDlg=async()=>true`);
  const pending = h.run("settingsMountAction({id:'a',legacy:'lib-delete'})");
  await new Promise(r => process.nextTick(r));
  // The row's delete button renders disabled while the request is in flight.
  assert.equal(h.run("SETTINGS.busy.has('mount:a')"), true);
  release();
  await pending;
  assert.equal(h.run("SETTINGS.busy.size"), 0);
  assert.match(h.run("window.__t.join('|')"), /曲库正在扫描或更新来源/);
});

test("readding a local directory tells the user its index was reused", async () => {
  const h = harness(); h.open("folders");
  h.elements.get("#settings-local-path").value = "D:/Music";
  h.fetchHandler = () => response({id:'existing',reused:true});
  h.run(`SETTINGS.session={authenticated:true};var reuseNotice='';
    toast=m=>{reuseNotice=m};refreshSettings=async()=>{}`);
  await h.run("settingsLocalAdd()");
  assert.match(h.run("reuseNotice"), /复用同源索引/);
  assert.equal(h.elements.get("#settings-local-path").value, "");
  assert.equal(h.run("SETTINGS.busy.size"), 0);
});

test("settings refresh is settings-only for every route including removed ones", async () => {
  for (const section of ["profile", "accounts", "protocols"]) {
    const h = harness(); h.open(section); await h.run("refreshSettings()");
    const routes = h.calls.map(c => c.route);
    assert.ok(routes.includes("/api/v1/settings/session"));
    assert.ok(h.calls.every(c => c.method === "GET"));
    assert.ok(!routes.some(r => /\/play|\/queue|\/tracks/.test(r)));
  }
});

/* ---------- lazy blocks on one scrolling page ---------- */
// The observer double records which blocks the page asked to watch and lets the test report
// them as visible, so this covers the request timing rather than the browser's layout.
const drain = async () => { for (let i = 0; i < 30; i++) await Promise.resolve(); };

test("a settings block below the fold reads its data when it comes into view", async () => {
  const h = harness(); h.open("profile");
  h.run(`__blocks=[]; IntersectionObserver=class {
    constructor(cb){ this.cb=cb; this.targets=[]; __blocks.push(this); }
    observe(el){ this.targets.push(el); }
    unobserve(el){ this.targets=this.targets.filter(t=>t!==el); }
    disconnect(){ this.targets=[]; }
  };
  __reveal=id=>{ for (const o of __blocks) { const t=o.targets.find(e=>e.id==="settings-block-"+id); if(!t) continue; o.unobserve(t); o.cb([{target:t,isIntersecting:true}]); } };
  RAN=[]; __polls=[]; setInterval=(fn,ms)=>{ __polls.push(ms); return 1; }; clearInterval=()=>{}; toast=()=>{};
  settingsRefreshSession=async()=>{ SETTINGS.session={configured:true,authenticated:true,can_setup:false,secure_context:true}; };
  refreshExperienceProfile=async()=>{ RAN.push("profile"); };
  settingsRefreshFolders=async()=>{ RAN.push("folders"); };
  settingsRefreshAllowedRoots=async()=>{};
  refreshKeys=async()=>{ RAN.push("authorization"); };
  settingsRefreshMaintenance=async()=>{ RAN.push("maintenance"); };
  refreshUpdate=async()=>{ RAN.push("about"); };`);
  await h.run("refreshSettings()");
  assert.equal(JSON.stringify(h.run("RAN")), JSON.stringify(["profile"]), "only the block on screen reads: " + h.run("RAN"));
  assert.equal(h.run("__polls.length"), 0, "the update tick belongs to the card that shows it");
  assert.equal(h.run("SETTINGS.loaded.has('maintenance')"), false);
  assert.equal(h.run("SETTINGS.loaded.has('about')"), false);

  // The anchor chip is an explicit request for that block, so it loads with the jump.
  h.run("settingsAnchorsJump('maintenance')");
  await drain();
  assert.ok(h.run("RAN").includes("maintenance"), "jumping to a block must fill it");
  // Scrolling the update card into view starts its status tick; it never ran before.
  h.run("__reveal('about')");
  await drain();
  assert.ok(h.run("RAN").includes("about"), "revealing the about block must read it");
  assert.ok(h.run("__polls").includes(4000), "revealing the update card starts its status tick");
  assert.equal(h.run("SETTINGS.loaded.has('about')"), true);
  // Revealing the same block twice does not read it again, and losing the session
  // forgets every block so the next pass re-reads what is on screen.
  h.run("RAN=[]; __reveal('about'); settingsAnchorsJump('about')");
  await drain();
  assert.equal(JSON.stringify(h.run("RAN")), "[]", "a block already filled stays filled: " + h.run("RAN"));
  h.run("SETTINGS.session={configured:true,authenticated:false,can_setup:false,secure_context:true}; SETTINGS.sessionSeq++; settingsInvalidateMetadata(false); RAN=[]");
  await h.run("refreshSettings()");
  // Forgetting the blocks makes the ones the operator can see (the top of the page and the
  // section the anchors last landed on) read again, while a block that was never shown stays
  // unread.
  assert.equal(JSON.stringify(h.run("RAN").slice().sort()), JSON.stringify(["about", "authorization", "profile"]), "what is on screen reads again, keys cards riding the about block: " + h.run("RAN"));
  assert.equal(h.run("SETTINGS.loaded.has('about')"), true);
  assert.equal(h.run("SETTINGS.loaded.has('folders')"), false, "an unfilled block stays unfilled");
});

test("a page without intersection support reads every block, as before", async () => {
  const h = harness(); h.open("profile");
  h.run(`RAN=[]; toast=()=>{};
    settingsRefreshSession=async()=>{ SETTINGS.session={configured:true,authenticated:true,can_setup:false,secure_context:true}; };
    refreshExperienceProfile=async()=>{ RAN.push("profile"); };
    settingsRefreshFolders=async()=>{ RAN.push("folders"); }; settingsRefreshAllowedRoots=async()=>{};
    refreshKeys=async()=>{ RAN.push("authorization"); }; settingsRefreshMaintenance=async()=>{ RAN.push("maintenance"); };
    refreshUpdate=async()=>{ RAN.push("about"); };`);
  await h.run("refreshSettings()");
  assert.equal(h.run("RAN.length"), 5, "no observer means nothing is deferred: " + h.run("RAN"));
});

test("the licensing cards inside about share one terminal read across overlapping refreshes", async () => {
  const h = harness(); h.open("about");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  h.fetchHandler = route => {
    if (route === "/api/v1/license") return response(null);
    if (route === "/api/v1/keys") return response([]);
    if (route === "/api/v1/nodes") return response([{ node_id: "slow", alias: "Slow" }, { node_id: "fast", alias: "Fast" }]);
    throw new Error("Unexpected mock request: " + route);
  };
  // A loader, a language repaint and a session flip can all land in the same frame.
  const both = h.run("Promise.all([refreshKeys(), refreshKeys()])");
  await both;
  assert.equal(h.calls.filter(c => c.route === "/api/v1/nodes").length, 1, "the seat summary reads the terminals once");
  assert.equal(h.run("S.nodes.map(n => n.node_id).join(',')"), "slow,fast", "and keeps the server order the summary renders");
});

test("the source card counts from the materialized stats, never a folders browse", async () => {
  const h = harness(); h.open("folders");
  h.fetchHandler = route => {
    if (route === "/api/v1/mounts") return response([{ id: "active", kind: "local", target: "D:/Music", share: "Music", status: "mounted" }, { id: "quiet", kind: "local", target: "D:/Quiet", share: "Quiet", status: "unmounted" }]);
    if (route === "/api/v1/library/stats") return response({ tracks: 6, albums: 1, "source_tracks:active": 6 });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run("settingsRefreshFolders(() => true)");
  const routes = h.calls.map(c => c.route);
  assert.ok(routes.includes("/api/v1/library/stats"), routes.join(" "));
  assert.equal(routes.some(r => r.includes("category=folders")), false, "the whole-library grouping query must stay off this card");
  assert.equal(h.run("SETTINGS.counts.get('active')"), 6);
  assert.equal(h.run("SETTINGS.counts.has('quiet')"), false, "a source with no row is marked —, not counted as zero");
  assert.match(h.elements.get("#settings-sources").innerHTML, /6 首已索引/);
  assert.equal(h.elements.get("#settings-count-note").innerHTML, "");

  // A stats outage degrades to the note instead of falling back to the heavy browse.
  const h2 = harness(); h2.open("folders");
  h2.fetchHandler = route => route === "/api/v1/mounts"
    ? response([{ id: "active", kind: "local", target: "D:/Music", share: "Music", status: "mounted" }])
    : errorResponse(500, "server_error");
  await h2.run("settingsRefreshFolders(() => true)");
  assert.match(h2.elements.get("#settings-count-note").innerHTML, /计数暂不可用/);
  assert.equal(h2.run("SETTINGS.counts.size"), 0);
  assert.equal(h2.calls.filter(c => c.route.includes("category=folders")).length, 0);
});

// The discovered-USB card rides the same read as the source card, so it is painted from the
// same function: a pending volume has to surface with its confirm controls, and an empty list
// has to fold the card away instead of leaving an empty panel on the page.
test("a pending USB volume shows the confirmation card and an empty list folds it", async () => {
  const volume = { uuid: "ABCD-1234", label: "试音古璇", mount_point: "/run/music-usb/ABCD-1234", fs_type: "vfat", total_bytes: 34359738368, online: true };
  const h = harness(); h.open("folders");
  h.fetchHandler = route => {
    if (route === "/api/v1/mounts") return response([]);
    if (route === "/api/v1/library/stats") return response({});
    if (route === "/api/v1/volumes/discoveries") return response({ pending: [volume], ignored: [] });
    throw new Error("Unexpected mock request: " + route);
  };
  await h.run("settingsRefreshFolders(() => true)");
  assert.equal(h.run("SETTINGS.discoveries.pending.length"), 1);
  assert.equal(h.elements.get("#settings-discoveries").classList.contains("hidden"), false);
  const body = h.elements.get("#settings-discoveries-body").innerHTML;
  assert.match(body, /试音古璇/);
  assert.match(body, /挂载为音乐源/, "the card offers confirmation, not automatic ingestion");
  assert.match(body, /确认后才会挂载并扫描/);
  assert.match(h.elements.get("#settings-discoveries-count").textContent, /1 个待确认/);

  // Nothing pending and nothing ignored: the card is hidden, and a discovery failure leaves
  // source management working (the folders read above still throws only on its own failure).
  const h2 = harness(); h2.open("folders");
  h2.fetchHandler = route => route === "/api/v1/volumes/discoveries" ? errorResponse(404, "not_found") : response(route === "/api/v1/mounts" ? [] : {});
  await h2.run("settingsRefreshFolders(() => true)");
  assert.equal(h2.run("SETTINGS.discoveries.pending.length"), 0);
  assert.equal(h2.elements.get("#settings-discoveries").classList.contains("hidden"), true);
});

/* ---------- adding a WebDAV drive ---------- */
// The wizard renders into one modal whose body settings.js swaps step by step, so the
// sandbox registers the modal slots and every field a step reads back: an unregistered
// field reads as an empty value instead of throwing.
function davWizard(authenticated = true) {
  const h = harness();
  h.open("folders");
  const stub = extra => Object.assign({
    innerHTML: "", textContent: "", value: "", checked: false, dataset: {}, style: {},
    querySelector: () => null, querySelectorAll: () => [], setAttribute() {}, removeAttribute() {}, focus() {}
  }, extra || {});
  h.elements.set("#modal-root", stub({ firstElementChild: {} }));
  for (const slot of [".modal", ".modal-body", ".modal-foot"]) h.elements.set(slot, stub());
  // openModal writes the whole dialog into #modal-root at once; the sandbox has no parser,
  // so the two slots setModalBody/setModalFoot repaint later are filled from the same call.
  h.run(`openModal=(real=>(title,body,foot="",opts={})=>{real(title,body,foot,opts);const b=$(".modal-body"),f=$(".modal-foot");if(b)b.innerHTML=body;if(f)f.innerHTML=foot;})(openModal)`);
  for (const id of ["dav-err", "dav-provider", "dav-url", "dav-path", "dav-user", "dav-pass", "dav-tls", "dav-pin", "dav-name", "dav-encoding"]) h.elements.set("#" + id, stub());
  // settingsEditMount reaches for the editor card the shell only exposes as a bare node.
  h.elements.set("#settings-folder-editor", stub({ classList: { add() {}, remove() {} }, scrollIntoView() {} }));
  h.run(`SETTINGS.session={authenticated:${authenticated}};var notices=[];toast=m=>notices.push(m);refreshSettings=async()=>{}`);
  h.requests = [];
  h.serve = result => {
    h.fetchHandler = (route, opts) => {
      h.requests.push({ route, method: opts.method, headers: opts.headers, body: JSON.parse(opts.body) });
      return response(result);
    };
  };
  h.fill = values => { for (const [id, value] of Object.entries(values)) h.elements.get("#" + id).value = value; };
  h.body = () => h.elements.get(".modal-body").innerHTML;
  h.foot = () => h.elements.get(".modal-foot").innerHTML;
  h.footButton = act => (h.foot().match(new RegExp('<button[^>]*data-act="' + act + '"[^>]*>[\\s\\S]*?</button>')) || [""])[0];
  h.rowButton = (act, path) => (h.body().match(new RegExp('<button[^>]*data-act="' + act + '"[^>]*data-path="' + path + '"[^>]*>[\\s\\S]*?</button>')) || [""])[0];
  h.error = () => h.elements.get("#dav-err").innerHTML;
  h.connect = async () => {
    h.run("ACT['settings-webdav-add']()");
    h.serve(DAV_LISTING);
    h.fill({ "dav-url": "https://dav.example.com/dav", "dav-path": "/music", "dav-user": "reader", "dav-pass": "hunter2", "dav-tls": "verify" });
    await h.run("ACT['settings-dav-test']()");
  };
  return h;
}
const DAV_LISTING = {
  // Final contract: path is the listed folder mount-relative ("" = the mounted root),
  // root is the mounted folder as normalised (no leading slash), range_status is
  // three-state and entries carry no has_audio flag.
  ok: true, path: "", parent: "", root: "music", dav: ["1", "2"], range_status: "supported",
  entries: [
    { name: "Album A", path: "Album A", is_dir: true, mtime: 1700000000 },
    { name: "Scans", path: "Scans", is_dir: true, mtime: 1700000000 },
    { name: "note.txt", path: "note.txt", is_dir: false, size: 2097152, mtime: 1700000000 }
  ]
};
const DAV_FIELDS = { kind: "webdav", base_url: "https://dav.example.com/dav", username: "reader", password: "hunter2", tls_mode: "verify", cert_pin: "" };

// A webdav row used to fall through to the SMB template: it claimed "NAS / SMB" and
// printed an SMB protocol version the source never had.
test("a WebDAV source row reads as a drive and keeps remote text escaped", () => {
  const h = harness(); h.open("folders");
  h.run(`SETTINGS.mounts=[
    {id:'dav',kind:'webdav',base_url:'https://dav.example.com/dav',remote_path:'/音乐/Album A',share:'我的网盘',target:'/var/lib/zephyr/webdav/dav',tls_mode:'pin',has_credential:true,status:'mounted'},
    {id:'gone',kind:'webdav',base_url:'https://old.example.com',remote_path:'/',status:'archived',has_credential:false},
    {id:'evil',kind:'webdav',base_url:'https://x.example.com',remote_path:'/a<img src=x>',status:'error',detail:'listing failed: <script>bad</script>'}
  ];SETTINGS.counts.set('dav',12);settingsPaintSources()`);
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.match(html, /我的网盘 · dav\.example\.com\/音乐\/Album A/);
  assert.match(html, /WebDAV 网盘/);
  assert.match(html, /TLS 校验：钉扎证书指纹 · 凭据已保存/);
  assert.match(html, /未保存凭据/);
  assert.match(html, /重新添加同一地址即可复用索引；WebDAV 凭据已移除/);
  assert.match(html, /\/var\/lib\/zephyr\/webdav\/dav/);
  assert.doesNotMatch(html, /NAS \/ SMB/);
  assert.doesNotMatch(html, /SMB 3\.\d · (可写|只读)/);
  assert.match(html, /x\.example\.com\/a&lt;img src=x&gt;/);
  assert.doesNotMatch(html, /<img src=x>|<script>bad<\/script>/);
  for (const button of html.matchAll(/<button[^>]*>/g)) assert.match(button[0], / disabled/);
  h.run("I18n.setPreference('en');SETTINGS.mounts=[{id:'dav',kind:'webdav',base_url:'https://dav.example.com/dav',remote_path:'/music/AlbumA',share:'Drive',target:'/var/lib/zephyr/webdav/dav',tls_mode:'pin',has_credential:true,status:'mounted'},{id:'gone',kind:'webdav',base_url:'https://old.example.com',remote_path:'/music',tls_mode:'insecure',has_credential:false,status:'archived'}];SETTINGS.counts.clear();settingsPaintSources()");
  const english = h.elements.get("#settings-sources").innerHTML;
  assert.match(english, /WebDAV drive/);
  assert.match(english, /TLS verification: Pin certificate fingerprint · Credential stored/);
  assert.match(english, /TLS verification: Do not verify certificates \(dangerous\) · No credential stored/);
  assert.match(english, /Drive · dav\.example\.com\/music\/AlbumA/);
  assert.match(english, /Re-add the same address to reuse its index/);
  assert.doesNotMatch(english, /[\u3400-\u9fff]/, "the whole row is in the catalog");
});

test("the WebDAV entry point is admin-only and cannot reach the server while locked", async () => {
  const h = davWizard(false);
  const shell = h.run("shellSettings()");
  const button = (shell.match(/<button[^>]*data-act="settings-webdav-add"[^>]*>[\s\S]*?<\/button>/) || [""])[0];
  assert.match(button, /添加 WebDAV 网盘/);
  assert.match(button, /data-settings-admin/);
  assert.match(button, / disabled/);
  await h.run("ACT['settings-webdav-add']()");
  assert.deepEqual(h.calls, [], "a locked click must not contact any endpoint");
  assert.equal(h.elements.get(".modal-body").innerHTML, "", "the wizard does not open while locked");
  assert.equal(h.run("SETTINGS_DAV.seq"), 0);
  assert.match(h.run("notices.join('|')"), /请先在设置页解锁管理员/);
});

test("the connect step keeps the credential out of the address and gates the next step on a successful test", async () => {
  const h = davWizard();
  h.run("ACT['settings-webdav-add']()");
  assert.equal(h.run("SETTINGS_DAV.seq"), 1);
  const body = h.body();
  assert.match(body, /id="dav-url" class="inp mono"/);
  assert.match(body, /id="dav-path" class="inp mono"/);
  assert.match(body, /id="dav-user" class="inp mono"/);
  assert.match(body, /id="dav-pass" class="inp mono" type="password" maxlength="512" autocomplete="new-password"/);
  assert.match(body, /<select id="dav-tls"/);
  assert.match(body, /id="dav-pin"/);
  assert.match(h.footButton("settings-dav-test"), /测试连接/);
  assert.doesNotMatch(h.footButton("settings-dav-test"), / disabled/);
  assert.match(h.footButton("settings-dav-next"), / disabled/, "the next step is unreachable until a test succeeded");
  // An address that hides a credential, or is not an http(s) origin, is refused locally.
  h.serve(DAV_LISTING);
  h.fill({ "dav-url": "https://reader:hunter2@dav.example.com/dav", "dav-path": "/music" });
  await h.run("ACT['settings-dav-test']()");
  assert.deepEqual(h.requests, []);
  assert.match(h.error(), /不含账号密码/);
  assert.equal(h.run("SETTINGS_DAV.tested"), false);
  h.fill({ "dav-url": "ftp://dav.example.com" });
  await h.run("ACT['settings-dav-test']()");
  assert.deepEqual(h.requests, []);
  // A ../ start is refused too: no probe may escape the mount the operator named.
  h.fill({ "dav-url": "https://dav.example.com/dav", "dav-path": "/music/../secrets" });
  await h.run("ACT['settings-dav-test']()");
  assert.deepEqual(h.requests, []);
  assert.match(h.error(), /上级目录/);
  h.fill({ "dav-path": "/music", "dav-user": "reader", "dav-pass": "hunter2", "dav-tls": "pin", "dav-pin": "sha256/AAA" });
  await h.run("ACT['settings-dav-test']()");
  assert.deepEqual(h.requests.map(r => [r.route, r.method, r.body]), [
    ["/api/v1/mounts/remote/test", "POST", { ...DAV_FIELDS, remote_path: "/music", tls_mode: "pin", cert_pin: "sha256/AAA" }]
  ]);
  assert.equal(h.requests[0].headers["Content-Type"], "application/json");
  assert.ok(h.calls.every(c => !c.route.includes("?")), "the credential never travels in a query string");
  assert.equal(h.run("SETTINGS_DAV.step"), 2);
  assert.equal(h.run("SETTINGS_DAV.tested"), true);
  // The test lists the mounted root: dir is mount-relative "/" and the server's normalised
  // root becomes the join base for saving.
  assert.equal(h.run("SETTINGS_DAV.dir"), "/");
  assert.equal(h.run("SETTINGS_DAV.root"), "/music");
  assert.equal(h.run("SETTINGS_DAV.parent"), "");
  // Going back shows what the probe learned, including a server without range reads.
  await h.run("ACT['settings-dav-prev']()");
  assert.equal(h.run("SETTINGS_DAV.step"), 1);
  assert.match(h.body(), /连接成功 · DAV 1, 2 · 支持分段读取/);
  assert.doesNotMatch(h.body(), /banner warn/, "a probed server is not warned about");
  h.serve({ ...DAV_LISTING, range_status: "unsupported" });
  await h.run("ACT['settings-dav-test']()");
  await h.run("ACT['settings-dav-prev']()");
  assert.match(h.body(), /连接成功 · DAV 1, 2 · 不支持分段读取/);
  assert.match(h.body(), /不支持分段读取，扫描与播放可能不稳定/);
  // "unknown" (or an absent probe) says so without steering the operator away from the drive.
  h.serve({ ok: true, path: "", root: "music", entries: DAV_LISTING.entries });
  await h.run("ACT['settings-dav-test']()");
  await h.run("ACT['settings-dav-prev']()");
  assert.match(h.body(), /连接成功 · DAV — · 分段读取能力未探测/);
  assert.doesNotMatch(h.body(), /建议改用 SMB/, "an unprobed range must not warn the user away");
  assert.doesNotMatch(h.body(), /banner warn/);
  assert.match(h.body(), /未能探测该网盘是否支持分段读取/);
});

test("the browse step posts only contract keys and lets every folder be picked", async () => {
  const h = davWizard();
  await h.connect();
  const upButton = (h.body().match(/<button[^>]*data-act="settings-dav-up"[^>]*>/) || [""])[0];
  assert.match(upButton, / disabled/, "an empty parent means the mounted root");
  assert.match(upButton, /data-settings-blocked="true"/);
  assert.match(h.body(), /class="mono txt-faint">\/music</, "the header shows the listing joined onto the mount");
  // The contract has no has_audio flag: every directory row is pickable.
  assert.match(h.rowButton("settings-dav-pick", "Album A"), /选中此文件夹/);
  assert.doesNotMatch(h.rowButton("settings-dav-pick", "Album A"), / disabled/);
  assert.match(h.rowButton("settings-dav-pick", "Scans"), /选中此文件夹/);
  assert.doesNotMatch(h.rowButton("settings-dav-pick", "Scans"), /data-settings-blocked/);
  assert.match(h.body(), /note\.txt/);
  assert.equal(h.rowButton("settings-dav-pick", "note.txt"), "", "a file row offers no folder action");
  h.requests.length = 0;
  h.serve({ ok: true, path: "Album A", parent: "", truncated: true, entries: [{ name: "CD 1", path: "Album A/CD 1", is_dir: true, mtime: 1700000000 }] });
  await h.run("ACT['settings-dav-enter']({path:'Album A'})");
  assert.deepEqual(h.requests.map(r => [r.route, r.method, r.body]), [[
    "/api/v1/mounts/remote/browse", "POST", { ...DAV_FIELDS, remote_path: "/music", dir: "/Album A" }
  ]], "the browse body is the test contract plus dir, nothing else");
  assert.equal(h.requests[0].headers["Content-Type"], "application/json");
  assert.equal(Object.keys(h.requests[0].body).sort().join(","), "base_url,cert_pin,dir,kind,password,remote_path,tls_mode,username");
  assert.match(h.body(), /列表已截断/);
  assert.match(h.body(), /CD 1/);
  assert.equal(h.run("SETTINGS_DAV.dir"), "/Album A");
  assert.equal(h.run("SETTINGS_DAV.selected"), "");
  assert.match(h.footButton("settings-dav-next"), / disabled/);
  h.requests.length = 0;
  await h.run("ACT['settings-dav-enter']({path:'/music/../../etc'})");
  assert.deepEqual(h.requests, [], "a traversal path from the server is never requested");
  await h.run("ACT['settings-dav-pick']({path:'Album A/CD 1'})");
  assert.equal(h.run("SETTINGS_DAV.selected"), "/Album A/CD 1");
  assert.equal(h.run("SETTINGS_DAV.name"), "CD 1");
  assert.match(h.body(), /已选择：\/music\/Album A\/CD 1/, "the banner shows the joined server-side path");
  assert.doesNotMatch(h.footButton("settings-dav-next"), / disabled/);
  assert.match(h.rowButton("settings-dav-pick", "Album A/CD 1"), /已选中/);
  await h.run("ACT['settings-dav-pick']({path:'/'})");
  assert.equal(h.run("SETTINGS_DAV.selected"), "/Album A/CD 1", "the mounted root itself is picked through step 1, not the list");
  assert.match(h.error(), /请在第 1 步把它填为起始路径/);
});

test("the review step posts the mount contract and forgets the password when the modal closes", async () => {
  const h = davWizard();
  await h.connect();
  await h.run("ACT['settings-dav-pick']({path:'Album A'})");
  await h.run("ACT['settings-dav-next']()");
  assert.equal(h.run("SETTINGS_DAV.step"), 3);
  assert.match(h.body(), /id="dav-name" class="inp" maxlength="60" value="Album A"/);
  assert.match(h.body(), /<select id="dav-encoding"/);
  // The review shows the joined path: the step-1 mount plus the step-2 pick, so the
  // starting path is never silently dropped from the saved source.
  assert.match(h.body(), /<span class="lbl">远端目录<\/span><div class="mono">\/music\/Album A<\/div>/);
  h.fill({ "dav-name": "My drive", "dav-encoding": "gbk" });
  h.requests.length = 0;
  h.serve({ id: "m1", kind: "webdav", status: "unmounted", reused: false });
  await h.run("ACT['settings-dav-save']()");
  assert.deepEqual(h.requests.map(r => [r.route, r.method]), [["/api/v1/mounts", "POST"]]);
  assert.deepEqual(Object.keys(h.requests[0].body).sort(), ["auto_scan", "base_url", "cert_pin", "kind", "password", "remote_path", "scan_interval_min", "share", "text_encoding", "tls_mode", "username"]);
  assert.deepEqual(h.requests[0].body, { ...DAV_FIELDS, remote_path: "/music/Album A", text_encoding: "gbk", share: "My drive", auto_scan: 1, scan_interval_min: 0 });
  assert.equal(h.elements.get("#modal-root").innerHTML, "", "saving closes the wizard");
  assert.equal(h.run("SETTINGS_DAV.pass"), "", "closing the wizard drops the password");
  assert.equal(h.run("SETTINGS.busy.size"), 0);
  assert.match(h.run("notices.join('|')"), /请先挂载再更新扫描/);
  // The 201 body carries no password and the painted row renders none: the secret never
  // comes back out of the server or into the DOM.
  h.run("SETTINGS.mounts=[{id:'m1',kind:'webdav',base_url:'https://dav.example.com/dav',remote_path:'music/Album A',share:'My drive',tls_mode:'verify',has_credential:true,status:'unmounted'}];settingsPaintSources()");
  assert.doesNotMatch(h.elements.get("#settings-sources").innerHTML, /hunter2/);
  // The edit form likewise renders an empty password box for a stored WebDAV row.
  h.run("settingsEditMount('m1')");
  const editor = h.elements.get("#settings-folder-editor").innerHTML;
  assert.match(editor, /id="settings-edit-password" class="inp" type="password"[^>]*>/);
  assert.doesNotMatch(editor, /id="settings-edit-password"[^>]*value=/);
  assert.doesNotMatch(editor, /hunter2/);

  const reused = davWizard();
  await reused.connect();
  await reused.run("ACT['settings-dav-pick']({path:'Album A'})");
  await reused.run("ACT['settings-dav-next']()");
  reused.requests.length = 0;
  reused.serve({ id: "m1", kind: "webdav", reused: true });
  await reused.run("ACT['settings-dav-save']()");
  assert.deepEqual(reused.requests[0].body.remote_path, "/music/Album A");
  assert.match(reused.run("notices.join('|')"), /已复用现有音乐源与索引/);
});

test("a refused WebDAV credential is reported in place without leaving the connect step", async () => {
  const h = davWizard();
  const detail = "login rejected by dav.example.com";
  // The API shape is final: {code, message, message_code:"errors.<code>"}; settingsFailure
  // renders it through I18n.message, so the box shows the catalog sentence, not the raw one.
  const payload = { code: "remote_auth_failed", message: detail, message_code: "errors.remote_auth_failed" };
  const message = h.run("I18n.message(" + JSON.stringify(payload) + "," + JSON.stringify(detail) + ")");
  assert.ok(message.includes("网盘拒绝了账号或密码"), "the localized summary is what the page shows");
  h.fetchHandler = (route, opts) => {
    h.requests.push({ route, body: JSON.parse(opts.body) });
    return Promise.resolve({ ok: false, status: 400, json: async () => payload, text: async () => JSON.stringify(payload) });
  };
  h.fill({ "dav-url": "https://dav.example.com/dav", "dav-path": "/music", "dav-user": "reader", "dav-pass": "hunter2" });
  await h.run("ACT['settings-dav-test']()");
  assert.equal(h.requests.length, 1);
  assert.equal(h.run("SETTINGS_DAV.step"), 1);
  assert.equal(h.run("SETTINGS_DAV.tested"), false);
  assert.match(h.error(), new RegExp(message.split("\n")[0]));
  assert.match(h.error(), /原始诊断：/);
  assert.match(h.error(), new RegExp(detail));
  assert.match(h.run("notices.join('|')"), new RegExp(detail));
  assert.match(h.footButton("settings-dav-next"), / disabled/);
  assert.doesNotMatch(h.footButton("settings-dav-test"), / disabled/, "the test button recovers for a retry");
  assert.equal(h.run("SETTINGS.busy.size"), 0);
  // A second contract code surfaces too: an unreachable drive reads as its own localized
  // summary. It does not end in "_failed", so I18n keeps the raw transport line out.
  const unreachable = { code: "remote_unreachable", message: "dial tcp: no route to host", message_code: "errors.remote_unreachable" };
  h.fetchHandler = () => Promise.resolve({ ok: false, status: 502, json: async () => unreachable, text: async () => JSON.stringify(unreachable) });
  await h.run("ACT['settings-dav-test']()");
  assert.match(h.error(), /无法连接网盘地址/);
  assert.doesNotMatch(h.error(), /dial tcp/);
});

// settings.test.cjs:74 only sees the page shell, so the wizard needs its own English
// rendering: a leaked source string would otherwise ship simplified Chinese into a modal
// the operator reaches while unlocked.
test("the WebDAV wizard renders no leftover simplified Chinese in English", async () => {
  const h = davWizard();
  h.run("I18n.setPreference('en')");
  h.run("ACT['settings-webdav-add']()");
  const clean = label => {
    for (const html of [h.elements.get("#modal-root").innerHTML, h.body(), h.foot()]) {
      assert.doesNotMatch(html, /[\u3400-\u9fff]/, label);
    }
  };
  clean("connect step");
  assert.match(h.body(), /Drive address \(WebDAV URL\)/);
  assert.match(h.foot(), /Test connection/);
  // Provider names and their hints are part of the connect step, so they belong to the catalog.
  h.run("CHG['settings-dav-provider']({value:'jianguoyun'})");
  assert.match(h.body(), /Provider preset/);
  assert.match(h.body(), /<option value="jianguoyun"[^>]*>Jianguoyun</);
  assert.match(h.body(), /<option value="synology"[^>]*>Synology \(WebDAV Server\)</);
  assert.match(h.body(), /Use an app password generated in the web interface/);
  clean("preset hints in English");
  h.run("CHG['settings-dav-provider']({value:'custom'})");
  assert.match(h.body(), /Paste the full address your provider gave you/);
  clean("custom after a preset");
  h.serve(DAV_LISTING);
  h.fill({ "dav-url": "https://dav.example.com/dav", "dav-path": "/music", "dav-user": "reader", "dav-pass": "hunter2", "dav-tls": "insecure" });
  await h.run("ACT['settings-dav-test']()");
  clean("browse step");
  assert.match(h.body(), /Open<\/button>|Select this folder/);
  await h.run("ACT['settings-dav-pick']({path:'Album A'})");
  clean("selected row");
  assert.match(h.body(), /Selected: \/music\/Album A/);
  await h.run("ACT['settings-dav-next']()");
  clean("review step");
  assert.match(h.body(), /Drive address|Remote folder|TLS mode/);
  assert.match(h.body(), /\/music\/Album A/, "the review step carries the joined path in English too");
  assert.match(h.foot(), /Save to music sources/);
  // The three range states render their English copy without leaking source text.
  h.run("SETTINGS_DAV.step=1");
  h.run("settingsDavPaint()");
  assert.match(h.body(), /Connected · DAV 1, 2 · range reads supported/);
  h.run("SETTINGS_DAV.range='unknown';settingsDavPaint()");
  assert.match(h.body(), /range support was not probed/);
  clean("unknown range");
  // Both failure paths: the local validation copy and the server summary with its
  // diagnostic line must come out in English too.
  h.fill({ "dav-url": "ftp://nope" });
  h.run("SETTINGS_DAV.step=1");
  await h.run("ACT['settings-dav-test']()");
  assert.match(h.error(), /starts with http:\/\//);
  assert.doesNotMatch(h.error(), /[\u3400-\u9fff]/, "validation copy");
  const detail = "login rejected by dav.example.com";
  const payload = { code: "remote_auth_failed", message: detail, message_code: "errors.remote_auth_failed" };
  h.fill({ "dav-url": "https://dav.example.com/dav" });
  h.fetchHandler = () => Promise.resolve({ ok: false, status: 400, json: async () => payload, text: async () => JSON.stringify(payload) });
  await h.run("ACT['settings-dav-test']()");
  assert.match(h.error(), /The WebDAV server rejected the username or password\./);
  assert.match(h.error(), /Original diagnostic: login rejected by dav\.example\.com/);
  assert.doesNotMatch(h.error(), /[\u3400-\u9fff]/, "server failure copy");
});

/* ---------- provider presets ---------- */
// A preset is a template, not a mode. It fills the address the provider documents and swaps the
// wording around it, and nothing else: no field is locked, the credential stays empty, the TLS
// policy is never chosen for the operator, and the mount contract at the end is the same seven
// keys the hand-written form has always posted.
test("the WebDAV connect step offers provider presets that fill templates only", () => {
  const h = davWizard();
  h.run("ACT['settings-webdav-add']()");
  const select = (h.body().match(/<select id="dav-provider"[\s\S]*?<\/select>/) || [""])[0];
  assert.match(select, /data-change="settings-dav-provider"/);
  assert.deepEqual([...select.matchAll(/<option value="([^"]+)"([^>]*)>/g)].map(m => [m[1], m[2].includes("selected")]), [
    ["custom", true], ["jianguoyun", false], ["nextcloud", false], ["synology", false]
  ]);
  // 自定义 is the wizard as it shipped first: generic example, generic hints, no help banner.
  assert.match(h.body(), /placeholder="https:\/\/dav\.example\.com\/dav"/);
  assert.match(h.body(), /placeholder="\/music"/);
  assert.doesNotMatch(h.body(), /banner info/, "the default selection adds no help text");
  h.run("CHG['settings-dav-provider']({value:'jianguoyun'})");
  assert.equal(h.run("SETTINGS_DAV.provider"), "jianguoyun");
  assert.equal(h.run("SETTINGS_DAV.url"), "https://dav.jianguoyun.com/dav");
  assert.equal(h.run("SETTINGS_DAV.root"), "/");
  assert.match(h.body(), /id="dav-url" class="inp mono"[^>]*value="https:\/\/dav\.jianguoyun\.com\/dav"/);
  assert.match(h.body(), /坚果云的 WebDAV 地址固定为/);
  assert.match(h.body(), /id="dav-path" class="inp mono"[^>]*placeholder="\/Music"/);
  assert.match(h.body(), /placeholder="坚果云账号（邮箱）"/);
  assert.match(h.body(), /「账户信息 → 安全选项 → 添加应用」生成的应用密码/);
  assert.match(h.body(), /class="banner info mt8"[^>]*>[\s\S]*应用密码只在创建时显示一次/);
  // Nothing was decided for the operator: the credential is still blank and TLS is still verify.
  assert.equal(h.run("SETTINGS_DAV.user"), "");
  assert.equal(h.run("SETTINGS_DAV.pass"), "");
  assert.equal(h.run("SETTINGS_DAV.tls"), "verify");
  assert.equal(h.run("SETTINGS_DAV.pin"), "");
  for (const field of h.body().matchAll(/<(?:input|select)[^>]*>/g)) {
    assert.doesNotMatch(field[0], /disabled|readonly/, `${field[0].slice(0, 40)} must stay editable`);
  }
  // A template is a syntactically valid address, so the operator can test it straight away.
  assert.equal(h.run("settingsDavValidUrl('https://cloud.example.com/remote.php/dav/files/USERNAME')"), true);
});

test("a preset switch keeps hand-typed values and only drops untouched templates", () => {
  const h = davWizard();
  h.run("ACT['settings-webdav-add']()");
  // Nothing typed yet: the first preset fills both address and folder.
  h.run("CHG['settings-dav-provider']({value:'synology'})");
  assert.deepEqual([h.run("SETTINGS_DAV.url"), h.run("SETTINGS_DAV.root")], ["https://192.168.0.10:5006", "/Music"]);
  assert.match(h.body(), /填 DSM 共享文件夹的名字/);
  // A folder the operator chose outrives the preset that suggested the default one, while the
  // untouched template is still free to move to the next provider.
  h.fill({ "dav-path": "/Audiobooks" });
  h.run("CHG['settings-dav-provider']({value:'nextcloud'})");
  assert.deepEqual([h.run("SETTINGS_DAV.url"), h.run("SETTINGS_DAV.root")], ["https://cloud.example.com/remote.php/dav/files/USERNAME", "/Audiobooks"]);
  // 自定义 removes a template the operator never edited and keeps everything they typed.
  h.run("CHG['settings-dav-provider']({value:'custom'})");
  assert.deepEqual([h.run("SETTINGS_DAV.url"), h.run("SETTINGS_DAV.root")], ["", "/Audiobooks"]);
  assert.match(h.body(), /placeholder="\/music"/, "the generic path example is back");
  // The option list still names every provider, but no provider wording is left in the form.
  assert.doesNotMatch(h.body(), /应用密码|共享文件夹|设备密码/);
  assert.doesNotMatch(h.body(), /placeholder="坚果云账号|placeholder="DSM 账号|placeholder="Nextcloud 用户名"/);
  assert.doesNotMatch(h.body(), /banner info/);
  // A fully hand-written source is never rewritten by choosing a preset.
  h.fill({ "dav-url": "https://dav.example.com/dav", "dav-path": "/music" });
  h.run("CHG['settings-dav-provider']({value:'jianguoyun'})");
  assert.deepEqual([h.run("SETTINGS_DAV.url"), h.run("SETTINGS_DAV.root")], ["https://dav.example.com/dav", "/music"]);
  assert.match(h.body(), /id="dav-url" class="inp mono"[^>]*value="https:\/\/dav\.example\.com\/dav"/);
  // An unknown provider id renders the custom form rather than a half-filled template.
  h.run("SETTINGS_DAV.provider='who-knows';settingsDavPaint()");
  assert.match(h.body(), /placeholder="https:\/\/dav\.example\.com\/dav"/);
  assert.doesNotMatch(h.body(), /banner info/);
});

test("changing a preset invalidates a test made against another server", async () => {
  const h = davWizard();
  h.run("ACT['settings-webdav-add']()");
  h.run("CHG['settings-dav-provider']({value:'jianguoyun'})");
  h.fill({ "dav-user": "king@example.com", "dav-pass": "app-password", "dav-tls": "verify" });
  h.serve(DAV_LISTING);
  await h.run("ACT['settings-dav-test']()");
  assert.equal(h.run("SETTINGS_DAV.tested"), true);
  await h.run("ACT['settings-dav-prev']()");
  h.run("CHG['settings-dav-provider']({value:'nextcloud'})");
  assert.equal(h.run("SETTINGS_DAV.tested"), false, "the banner described a different drive");
  assert.equal(h.run("SETTINGS_DAV.dav").length, 0);
  assert.match(h.footButton("settings-dav-next"), / disabled/);
  assert.doesNotMatch(h.body(), /连接成功/, "the stale success banner is gone");
  // When the address does not move, the successful test still stands.
  h.fill({ "dav-url": "https://cloud.example.com/remote.php/dav/files/king", "dav-path": "/Music" });
  h.run("CHG['settings-dav-provider']({value:'synology'})");
  assert.equal(h.run("SETTINGS_DAV.url"), "https://cloud.example.com/remote.php/dav/files/king");
  assert.equal(h.run("SETTINGS_DAV.root"), "/Music");
  assert.equal(h.run("SETTINGS_DAV.tested"), false, "the preset switch above already cleared it");
  h.serve(DAV_LISTING);
  await h.run("ACT['settings-dav-test']()");
  assert.equal(h.run("SETTINGS_DAV.tested"), true);
  await h.run("ACT['settings-dav-prev']()");
  // With both fields written by the operator, a new preset only rewords the hints.
  h.fill({ "dav-path": "/Audiobooks" });
  h.run("CHG['settings-dav-provider']({value:'nextcloud'})");
  assert.equal(h.run("SETTINGS_DAV.url"), "https://cloud.example.com/remote.php/dav/files/king");
  assert.equal(h.run("SETTINGS_DAV.root"), "/Audiobooks");
  assert.equal(h.run("SETTINGS_DAV.tested"), true, "nothing the probe described changed");
  assert.match(h.body(), /连接成功/);
});

test("a WebDAV preset still submits the unchanged mount contract", async () => {
  const h = davWizard();
  h.run("ACT['settings-webdav-add']()");
  h.run("CHG['settings-dav-provider']({value:'jianguoyun'})");
  h.fill({ "dav-user": "king@example.com", "dav-pass": "app-password" });
  h.serve(DAV_LISTING);
  await h.run("ACT['settings-dav-test']()");
  assert.deepEqual(h.requests.map(r => r.body), [
    { kind: "webdav", base_url: "https://dav.jianguoyun.com/dav", remote_path: "/", username: "king@example.com", password: "app-password", tls_mode: "verify", cert_pin: "" }
  ]);
  await h.run("ACT['settings-dav-pick']({path:'Album A'})");
  await h.run("ACT['settings-dav-next']()");
  assert.doesNotMatch(h.body(), /坚果云|服务商预设|应用密码/, "the later steps describe the drive, not a vendor");
  h.fill({ "dav-name": "网盘音乐" });
  h.fetchHandler = (route, opts) => {
    h.requests.push({ route, method: opts.method, headers: opts.headers, body: JSON.parse(opts.body) });
    return response({ id: "dav-1", kind: "webdav", status: "mounted" });
  };
  await h.run("ACT['settings-dav-save']()");
  const save = h.requests[h.requests.length - 1];
  assert.equal(Object.keys(save.body).sort().join(","),
    "auto_scan,base_url,cert_pin,kind,password,remote_path,scan_interval_min,share,text_encoding,tls_mode,username",
    "the preset contributes no key to the save body");
  assert.equal(save.body.base_url, "https://dav.jianguoyun.com/dav");
  assert.equal(save.body.remote_path, "/music/Album A");
  assert.equal(save.body.share, "网盘音乐");
  assert.equal(save.body.text_encoding, "auto");
  assert.equal(h.run("SETTINGS_DAV.provider"), "jianguoyun", "the label is local state only");
});

test("provider presets are invisible and inert for a locked session", () => {
  const h = davWizard(false);
  const shell = h.run("shellSettings()");
  assert.doesNotMatch(shell, /dav-provider/, "the preset control only exists inside the admin wizard");
  h.run("CHG['settings-dav-provider']({value:'jianguoyun'})");
  assert.equal(h.run("SETTINGS_DAV.provider"), "custom");
  assert.equal(h.run("SETTINGS_DAV.url"), "");
  assert.equal(h.elements.get(".modal-body").innerHTML, "", "a locked change opens nothing");
  assert.deepEqual(h.calls, [], "a locked change contacts no endpoint");
});

// The cover fill card sits in the maintenance section and gives the operator two buttons: one to
// re-queue every album still missing a picture, and one to roll back the ones the server fetched
// online. The preview endpoint is the gate before the rollback, so an operator sees what will be
// cleared before confirming.
test("the cover fill card re-queues missing albums and rolls back online covers", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};confirmDlg=async()=>true");
  let coverFill = {
    online: true, auto_fill: true, deezer: false, min_score: 70, batch: 10,
    albums_missing: 42, queued: 5, running: 2, pending: 3, manual: 1, resolved: 30, disabled: 0, reviewed: 4, online_covers: 20
  };
  let preview = { albums: 15, images: 20, kept: 5, applied: false };
  let reset = { albums: 15, images: 20, kept: 5, applied: true };
  const posts = [];
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/settings/maintenance") return response({ counts: { mounts: 1, history: 100, covers: 50, audit: 200, covers_bytes: 1048576, covers_orphan: 3, covers_missing: 42, lyrics: 10, lyrics_bytes: 524288, lyrics_synced: 8 }, cover_fill: coverFill });
    if (route === "/api/v1/settings/maintenance/cover-fill" && method === "POST") {
      posts.push("fill");
      coverFill = { ...coverFill, queued: coverFill.queued + coverFill.albums_missing, albums_missing: 0 };
      return response({ enqueued: 42, status: coverFill });
    }
    if (route === "/api/v1/settings/maintenance/cover-fill-preview" && method === "GET") return response(preview);
    if (route === "/api/v1/settings/maintenance/cover-fill/reset" && method === "POST") {
      const body = JSON.parse(opts.body);
      if (body.confirm !== "RESET") throw new Error("reset without confirm");
      posts.push("reset");
      coverFill = { ...coverFill, online_covers: coverFill.online_covers - reset.images };
      return response(reset);
    }
    throw new Error("unexpected cover fill request " + method + " " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  const panel = () => h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(panel(), /补全进行中…/, "an active queue announces the live run");
  assert.match(panel(), /已补全 20 \/ 共 62 张/, "the bar line reports cumulative progress");
  assert.doesNotMatch(panel(), /在线补全已开启|扫描后自动补全|待补专辑|详情/, "the flag line and stat tiles are gone");
  assert.match(panel(), /立即补全封面/, "the fill button is present");
  assert.match(panel(), /回滚在线封面/, "the rollback button is present");

  // The fill button queues without a confirmation dialog; the rollback previews first.
  await h.run("ACT['settings-cover-fill-run']()");
  assert.deepEqual(posts, ["fill"], "the fill button posts once");
  assert.equal(h.run("SETTINGS.maintenance.cover_fill.albums_missing"), 0, "the missing count drops to zero after enqueue");
  assert.equal(h.run("SETTINGS.busy.has('cover-fill-run')"), false, "the busy flag is released after the fill");

  // The rollback previews, confirms, then posts; a cancelled confirm stops the write.
  h.run("confirmDlg=async()=>false");
  await h.run("ACT['settings-cover-fill-reset']()");
  assert.deepEqual(posts, ["fill"], "a cancelled confirm sends no reset");
  h.run("confirmDlg=async()=>true");
  await h.run("ACT['settings-cover-fill-reset']()");
  assert.deepEqual(posts, ["fill", "reset"], "a confirmed reset posts once");
  assert.equal(h.run("SETTINGS.maintenance.cover_fill.online_covers"), 0, "the online cover count refreshes from the server after rollback");
  assert.equal(h.calls.filter(c => c.route === "/api/v1/settings/maintenance").length, 2, "the rollback re-reads the full maintenance status");
  assert.equal(h.run("SETTINGS.busy.has('cover-fill-reset')"), false, "the busy flag is released after the reset");
});

// The card is one cumulative bar: 已补全 over 需补总数 (still bare + already filled). The
// bookkeeping tiles, the flag line and the per-round counters are gone from the surface.
test("the cover fill card shows only the cumulative progress bar", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/maintenance") return response({ counts: maintenanceCounts, cover_fill: coverFillStatus });
    throw new Error("unexpected request " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  const panel = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(panel, /<div class="scan-bar" role="progressbar" aria-label="封面补全进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="22"><span style="width:22%"><\/span><\/div>/, "the idle card draws one labelled bar at the cumulative share");
  assert.match(panel, /已补全 6 \/ 共 27 张/, "the line reads filled over total");
  assert.doesNotMatch(panel, /补全进行中…|补全完成|曲库没有缺封面/, "an idle partial fill carries no status word");
  assert.doesNotMatch(panel, /class="settings-count"|<details/, "no stat tiles and no folded row remain");
  // An English console translates the whole card.
  h.run("I18n.setPreference('en')");
  await h.run("settingsRefreshMaintenance(() => true)");
  const english = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(english, /Filled 6 of 27 albums/);
  assert.match(english, /aria-label="Cover fill progress"/);
  assert.doesNotMatch(english.replace(/\s+/g, " "), /[㐀-鿿]/, "no leftover simplified Chinese in the slimmed card");
});

// The cover fill card is authored in simplified Chinese and translated by literal, so an English
// console that still shows a sentence from the source means a missing dictionary entry.
test("the cover fill card speaks every console language", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};confirmDlg=async()=>true");
  const coverFill = {
    online: true, auto_fill: false, deezer: true, min_score: 70, batch: 10,
    albums_missing: 10, queued: 0, running: 0, pending: 0, manual: 0, resolved: 5, disabled: 0, reviewed: 2, online_covers: 8
  };
  h.fetchHandler = (route) => {
    if (route === "/api/v1/settings/maintenance") return response({ counts: { mounts: 1, history: 0, covers: 0, audit: 0, covers_bytes: 0, covers_orphan: 0, covers_missing: 10, lyrics: 0, lyrics_bytes: 0, lyrics_synced: 0 }, cover_fill: coverFill });
    throw new Error("unexpected locale request " + route);
  };
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    await h.run("settingsRefreshMaintenance(() => true)");
    const panel = h.elements.get("#settings-cover-fill-body").innerHTML;
    assert.match(panel, /立即补全封面|立即補全封面|Fill covers now/, locale + " renders the fill button");
    assert.match(panel, /回滚在线封面|復原線上封面|Roll back online covers/, locale + " renders the rollback button");
    if (locale === "en") {
      assert.doesNotMatch(panel, /[\u3400-\u9fff]/, "English still shows authored Chinese: " + panel.replace(/\s+/g, " ").slice(0, 400));
      assert.match(panel, /Filled 8 of 18 albums/, "the progress line is translated");
      assert.match(panel, /aria-label="Cover fill progress"/, "the bar label is translated");
    }
    if (locale === "zh-TW") assert.match(panel, /封面線上補全|已補全 8 \/ 共 18 張/);
  }
});

test("the cover fill card tracks the live pass and polls only while active", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};__intervals=[];setInterval=(fn,ms)=>{__intervals.push(ms);return 42;};clearInterval=()=>{};");
  const counts = { mounts: 1, history: 1, covers: 10, audit: 1, covers_bytes: 0, covers_orphan: 0, covers_missing: 10, lyrics: 0, lyrics_bytes: 0, lyrics_synced: 0 };
  let coverFill = {
    ...coverFillStatus, queued: 4, running: 1,
    pass: { running: true, total: 8, processed: 3, resolved: 2, local: 1, manual: 0, pending: 1, disabled: 0, started_at: 1700000000, finished_at: 0 }
  };
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/maintenance") return response({ counts, cover_fill: coverFill });
    throw new Error("unexpected progress request " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  let panel = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(panel, /<div class="scan-bar" role="progressbar" aria-label="封面补全进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="22"><span style="width:22%"><\/span><\/div>/, "a live pass renders the cumulative bar");
  assert.match(panel, /补全进行中… · 已补全 6 \/ 共 27 张/, "the line announces the run over the cumulative counts");
  assert.equal(h.run("polls.has('view:cover-fill')"), true, "an active queue keeps the status polling");
  assert.ok(h.run("__intervals").some(ms => ms >= 2000 && ms <= 3000), "polling runs every 2-3 seconds");

  // The finished pass stops the poll; a partial fill stays an ordinary idle reading.
  coverFill = { ...coverFill, queued: 0, running: 0, pass: { ...coverFill.pass, running: false, finished_at: 1700000010 } };
  await h.run("settingsRefreshMaintenance(() => true)");
  assert.equal(h.run("polls.has('view:cover-fill')"), false, "an idle queue stops the poll");
  panel = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.doesNotMatch(panel, /补全进行中…/, "the finished run drops the live label");
  assert.match(panel, /已补全 6 \/ 共 27 张/, "the cumulative share stays on screen");

  // A running pass is enough to keep polling even when the queue counts are still zero.
  coverFill = { ...coverFill, pass: { ...coverFill.pass, running: true } };
  await h.run("settingsRefreshMaintenance(() => true)");
  assert.equal(h.run("polls.has('view:cover-fill')"), true, "pass.running counts as active");
  h.run("SETTINGS.section='profile'; settingsSyncCoverFillPoll()");
  assert.equal(h.run("polls.has('view:cover-fill')"), false, "leaving the maintenance block stops the poll");

  // Nothing counted yet while a pass runs: the bar goes indeterminate and no zero-total line shows.
  h.run("SETTINGS.section='maintenance'; SETTINGS.maintenance.cover_fill={online:true,auto_fill:false,deezer:false,albums_missing:0,queued:0,running:0,pending:0,manual:0,resolved:0,disabled:0,reviewed:0,online_covers:0,pass:{running:true,total:0,processed:0,resolved:0,local:0,manual:0,pending:0,disabled:0,started_at:1,finished_at:0}}; settingsPaintCoverFill()");
  const indet = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(indet, /class="scan-bar indet" role="progressbar" aria-label="封面补全进度" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" aria-valuetext="补全进行中…"/, "an empty tally during a run renders as indeterminate");
  assert.doesNotMatch(indet, /已补全 0 \/ 共 0/, "the zero total is not spelled out");

  // An idle empty library reads as done: a full bar and the no-missing-cover message.
  h.run("SETTINGS.maintenance.cover_fill={...SETTINGS.maintenance.cover_fill, pass:{running:false,total:0,processed:0,resolved:0,local:0,manual:0,pending:0,disabled:0,started_at:0,finished_at:0}}; settingsPaintCoverFill()");
  const empty = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(empty, /aria-valuenow="100"><span style="width:100%"/, "nothing missing means a full bar");
  assert.match(empty, /曲库没有缺封面的专辑。/, "the idle empty library gets its own message");

  // An older server without the pass field still gets the cumulative bar.
  h.run("SETTINGS.maintenance.cover_fill={online:true,auto_fill:false,deezer:false,min_score:70,batch:10,albums_missing:21,queued:0,running:0,pending:0,manual:0,resolved:9,disabled:0,reviewed:3,online_covers:6}; settingsPaintCoverFill()");
  const legacy = h.elements.get("#settings-cover-fill-body").innerHTML;
  assert.match(legacy, /role="progressbar"/, "a missing pass keeps the card usable");
  assert.match(legacy, /已补全 6 \/ 共 27 张/, "the cumulative bar reads the counters alone");
});

test("maintenance actions track separate busy tasks and swap their labels", () => {
  const h = harness(); h.run("SETTINGS.session={authenticated:true}"); h.open("maintenance");
  h.run("SETTINGS.busy.add('metadata-preview')");
  let shell = h.run("settingsMaintenanceShell()");
  assert.match(shell, /data-act="metadata-preview"[^>]*data-settings-task="metadata-preview"[^>]*disabled>/, "the running preview locks itself");
  assert.match(shell, /data-act="metadata-preview"[\s\S]*?正在预览…/, "the running button shows its busy label");
  assert.match(shell, /data-act="settings-backup"[^>]*data-settings-task="settings-backup"[^>]*>/, "an unrelated action stays enabled");
  assert.doesNotMatch(shell, /data-act="settings-backup"[^>]*disabled/, "one task no longer greys every action");
  assert.match(shell, /data-act="text-repair-apply"[^>]*data-settings-task="text-repair-apply"[^>]*>/, "each repair action has its own task");

  h.run("SETTINGS.busy.add('settings-backup')");
  shell = h.run("settingsMaintenanceShell()");
  assert.match(shell, /data-act="settings-backup"[\s\S]*?正在备份…/, "the busy label replaces the idle one");
  assert.match(shell, /data-act="settings-backup"[^>]*data-settings-task="settings-backup"/);
  assert.match(h.run('settingsButton("x","立即补全封面",{task:"t",busyLabel:"正在入队…"})'), /data-idle="立即补全封面" data-busy="正在入队…"/, "busy labels travel on the button for later repaints");
  h.run("I18n.setPreference('en')");
  const en = h.run('settingsButton("x","立即补全封面",{task:"t",busyLabel:"正在入队…"})');
  assert.doesNotMatch(en, /[\u3400-\u9fff]/, "both labels are translated so an English console stays clean");
  assert.match(en, /data-idle="Fill covers now" data-busy="Enqueuing…"/, "the attributes carry the translated pair");
});

// The maintenance section used to mix three subjects into one grid. The overview now answers only
// "how big is the library"; covers and lyrics each own a card, and the orphan-cover cleanup row
// moved out of the danger zone with the numbers it acts on.
test("covers and lyrics get their own cards in the maintenance section", () => {
  const h = harness();
  const shell = h.run("settingsMaintenanceShell()");
  for (const id of ["settings-maintenance-counts", "settings-covers-body", "settings-cover-fill-body", "settings-lyrics-body", "settings-lyrics-error"]) {
    assert.equal((shell.split('id="' + id + '"').length) - 1, 1, id + " appears once in the shell");
  }
  assert.match(shell, /<h3>音乐数据概况<\/h3>/, "the overview keeps its own heading");
  assert.match(shell, /封面管理/, "the covers card is titled");
  assert.match(shell, /歌词管理/, "the lyrics card is titled");
  assert.ok(shell.indexOf('id="settings-cover-fill-body"') > shell.indexOf('id="settings-covers-body"'), "the fill block lives inside the covers card");
  assert.ok(shell.indexOf('id="settings-cover-fill-body"') < shell.indexOf('id="settings-lyrics-body"'), "the lyrics card opens after it");
  const danger = shell.slice(shell.indexOf("数据清理"));
  assert.match(danger, /曲目索引/, "the index reset still lives in the danger zone");
  assert.doesNotMatch(danger, /孤立封面/, "the orphan-cover row moved to the covers card");
  const overview = shell.slice(0, shell.indexOf("封面管理"));
  assert.doesNotMatch(overview, /封面|歌词/, "nothing cover or lyric related stays in the overview");
});

const maintenanceCounts = {
  tracks: 850, albums: 42, playlists: 6, mounts: 3, history: 120, audit: 30,
  covers: 95, cover_files: 88, covers_bytes: 3145728, covers_orphan: 7, covers_missing: 21,
  lyrics: 300, lyrics_bytes: 1572864, lyrics_synced: 120,
  lyrics_embedded: 180, lyrics_sidecar: 40, lyrics_online: 80, lyrics_none: 550, lyrics_pending: 12,
};
const coverFillStatus = {
  online: true, auto_fill: false, deezer: false, min_score: 70, batch: 10,
  albums_missing: 21, queued: 0, running: 0, pending: 0, manual: 0, resolved: 9, disabled: 0, reviewed: 3, online_covers: 6,
};

test("the cover card reports art usage and owns the orphan cleanup", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};confirmDlg=async()=>true");
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/maintenance") return response({ counts: maintenanceCounts, cover_fill: coverFillStatus });
    throw new Error("unexpected maintenance request " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  const overview = h.elements.get("#settings-maintenance-counts").innerHTML;
  assert.match(overview, /<span>曲目<\/span><strong>850<\/strong>/, "the overview starts with the track count");
  assert.match(overview, /<span>专辑<\/span><strong>42<\/strong>/, "albums join the overview from the same read");
  assert.doesNotMatch(overview, /封面|歌词/, "the overview no longer mixes art into the library size");
  assert.doesNotMatch(overview, /播放列表/, "playlist counts left the library headline for good");
  const covers = h.elements.get("#settings-covers-body").innerHTML;
  assert.match(covers, /<span>封面记录<\/span><strong>95<\/strong>/, "the record count is shown");
  assert.match(covers, /<span>封面文件<\/span><strong>88<\/strong>/, "the file count is shown");
  assert.match(covers, /<span>封面占用<\/span><strong>3\.0 MB<\/strong>/, "storage is reported in megabytes");
  assert.match(covers, /<span>孤立封面<\/span><strong>7<\/strong>/, "the orphan count stays with the cleaner");
  assert.match(covers, /<span>封面文件缺失<\/span><strong>21<\/strong>/, "missing files join the cover picture");
  assert.match(covers, /data-act="settings-cleanup" data-kind="orphan-covers"/, "the cleanup acts on orphan covers only");
  assert.match(h.elements.get("#settings-cover-fill-body").innerHTML, /<h4>封面在线补全<\/h4>/, "the fill block sits under its own heading");
});

test("the lyrics card splits cached sources and tolerates an older server", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  let payload = {
    tracks: 850, albums: 42, playlists: 6, mounts: 3, history: 120, audit: 30, lyrics: 300,
    lyrics_bytes: 1572864, lyrics_synced: 120, lyrics_embedded: 180, lyrics_sidecar: 40,
    lyrics_online: 80, lyrics_none: 550, lyrics_pending: 12, lyrics_online_enabled: true,
    cover_fill: coverFillStatus,
  };
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/maintenance") return response(payload);
    throw new Error("unexpected maintenance request " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  const lyrics = () => h.elements.get("#settings-lyrics-body").innerHTML;
  assert.match(lyrics(), /<span>歌词缓存<\/span><strong>300<\/strong>/, "the cache count is shown");
  assert.match(lyrics(), /<span>歌词占用<\/span><strong>1\.5 MB<\/strong>/, "storage is reported in megabytes");
  assert.match(lyrics(), /<span>同步歌词<\/span><strong>120<\/strong>/, "synced lyrics are counted");
  assert.match(lyrics(), /<span>内嵌歌词<\/span><strong>180<\/strong>/, "the embedded split is read");
  assert.match(lyrics(), /<span>侧车歌词<\/span><strong>40<\/strong>/, "the sidecar split is read");
  assert.match(lyrics(), /<span>在线歌词<\/span><strong>80<\/strong>/, "the online split is read");
  assert.match(lyrics(), /<span>无歌词<\/span><strong>550<\/strong>/, "tracks without lyrics are counted");
  assert.match(lyrics(), /<span>待补歌词<\/span><strong>12<\/strong>/, "pending lyric jobs are counted");
  assert.match(lyrics(), /<span>歌词覆盖<\/span><strong>35%<\/strong>/, "coverage is 300 of 850 tracks");
  assert.doesNotMatch(lyrics(), /曲库还没有歌词缓存/, "a populated cache does not show the empty state");

  // An older server answers without the source split: the card must still read what exists.
  payload = { tracks: 850, lyrics: 300, lyrics_bytes: 1572864, lyrics_synced: 120, lyrics_online_enabled: true };
  await h.run("settingsRefreshMaintenance(() => true)");
  assert.match(lyrics(), /<span>歌词缓存<\/span><strong>300<\/strong>/, "the basic counts still render");
  for (const label of ["内嵌歌词", "侧车歌词", "在线歌词", "无歌词", "待补歌词"]) {
    assert.doesNotMatch(lyrics(), new RegExp("<span>" + label + "</span>"), label + " is hidden until the server reports it");
  }
  assert.match(lyrics(), /<span>歌词覆盖<\/span><strong>35%<\/strong>/, "coverage only needs the two shared fields");
  assert.match(lyrics(), /在线抓取已开启/, "the switch is stated even without the split");

  // A closed switch explains a queue that will not drain by itself.
  payload = { tracks: 850, lyrics: 300, lyrics_bytes: 1572864, lyrics_synced: 120, lyrics_pending: 12 };
  await h.run("settingsRefreshMaintenance(() => true)");
  assert.match(lyrics(), /在线抓取已关闭/, "the switch reads as off");
  assert.match(lyrics(), /有待补歌词/, "and the pending queue is called out");

  // An empty library says so instead of showing a grid of zeros.
  payload = { tracks: 40, lyrics: 0, lyrics_bytes: 0, lyrics_synced: 0, lyrics_online_enabled: true };
  await h.run("settingsRefreshMaintenance(() => true)");
  assert.match(lyrics(), /曲库还没有歌词缓存/, "the empty state explains where records come from");
});

test("the cover and lyrics cards speak every console language", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  h.fetchHandler = route => {
    if (route === "/api/v1/settings/maintenance") return response({ counts: maintenanceCounts, cover_fill: coverFillStatus });
    throw new Error("unexpected locale request " + route);
  };
  for (const locale of ["zh-CN", "zh-TW", "en"]) {
    h.run(`I18n.setPreference(${JSON.stringify(locale)})`);
    await h.run("settingsRefreshMaintenance(() => true)");
    const covers = h.elements.get("#settings-covers-body").innerHTML;
    const lyrics = h.elements.get("#settings-lyrics-body").innerHTML;
    const t = key => h.run(`settingsT(${JSON.stringify(key)})`);
    assert.ok(covers.includes(t("孤立封面")), locale + " labels the orphan row");
    assert.ok(lyrics.includes(t("歌词缓存")), locale + " labels the lyrics cache");
    assert.ok(covers.includes(t("清理孤立封面…")), locale + " offers the cleanup");
    assert.ok(covers.includes(t("删除已无引用的封面记录与图片文件。")), locale + " explains the cleanup");
    assert.ok(lyrics.includes(t("歌词覆盖")), locale + " labels the coverage tile");
    if (locale === "en") {
      const joined = (covers + lyrics).replace(/\s+/g, " ");
      assert.doesNotMatch(joined, /[㐀-鿿]/, "English still shows authored Chinese: " + joined.slice(0, 300));
      assert.match(joined, /Cover records|Cover files|Cover storage|Missing cover files/, "the cover tiles are translated");
      assert.match(joined, /Embedded lyrics|Sidecar lyrics|Online lyrics|No lyrics|Lyrics to fill|Lyric coverage/, "the lyrics tiles are translated");
    }
    if (locale === "zh-TW") assert.match(lyrics, /內嵌歌詞|側車歌詞/);
  }
});

test("locked sessions keep the cover and lyrics cards as notes", () => {
  const h = harness(); h.open("maintenance");
  const shell = h.run("settingsMaintenanceShell()");
  assert.match(shell, /解锁管理员后读取封面统计。/, "the covers card opens with the unlock note");
  assert.match(shell, /解锁管理员后读取歌词统计。/, "the lyrics card opens with the unlock note");
  h.run("SETTINGS.session={authenticated:false};SETTINGS.maintenance={counts:{tracks:850,covers:95,lyrics:300}}");
  return h.run("settingsRefreshMaintenance(() => true)").then(() => {
    assert.equal(h.run("SETTINGS.maintenance"), null, "a locked refresh drops the cached stats");
    assert.deepEqual(h.calls, [], "and sends no maintenance request");
  });
});

// Clearing the lyric cache costs a re-lookup on the next listen, so the card previews first and only
// writes the scope the operator confirmed.
test("the lyrics card previews a clear and writes only the confirmed scope", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};confirmDlg=async()=>true;TOASTS=[];toast=(m,k)=>TOASTS.push(m+'|'+(k||''))");
  let preview = { scope: "online", rows: 3, bytes: 2048, applied: false };
  const posts = [];
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/settings/maintenance") return response({ tracks: 40, lyrics: 12, lyrics_bytes: 2048, lyrics_online_enabled: true });
    if (method === "GET" && route.startsWith("/api/v1/settings/maintenance/lyrics-preview")) {
      const scope = route.split("scope=")[1];
      if (scope !== "online" && scope !== "all") throw new Error("unknown preview scope " + scope);
      return response({ ...preview, scope });
    }
    if (method === "POST" && route === "/api/v1/settings/maintenance/lyrics/clear") {
      const body = JSON.parse(opts.body);
      if (body.confirm !== "RESET") throw new Error("clear accepted without a RESET confirm: " + opts.body);
      posts.push(body.scope);
      return response({ scope: body.scope, deleted: preview.rows, freed_bytes: preview.bytes, applied: true });
    }
    throw new Error("unexpected lyrics request " + method + " " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  const body = () => h.elements.get("#settings-lyrics-body").innerHTML;
  assert.match(body(), /data-act="settings-lyrics-clear" data-kind="online"/, "the online scope has its own button");
  assert.match(body(), /class="btn danger sm" data-act="settings-lyrics-clear" data-kind="all"/, "clearing everything is marked dangerous");

  // A cancelled dialog reads the preview and stops before the write.
  h.run("confirmDlg=async()=>false");
  await h.run("ACT['settings-lyrics-clear']({ kind: 'online' })");
  assert.deepEqual(posts, [], "a cancelled confirm sends no write");
  assert.ok(h.calls.some(c => c.route.startsWith("/api/v1/settings/maintenance/lyrics-preview")), "but it did ask for the preview");
  assert.equal(h.run("SETTINGS.busy.has('lyrics-clear-online')"), false, "the card is interactive again");

  h.run("confirmDlg=async()=>true");
  await h.run("ACT['settings-lyrics-clear']({ kind: 'online' })");
  assert.deepEqual(posts, ["online"], "a confirmed clear posts its own scope once");
  assert.equal(h.run("SETTINGS.busy.has('lyrics-clear-online')"), false, "and releases the card afterwards");
  assert.ok(h.run("TOASTS").some(t => t.startsWith("已清理")), "the toast reports the deleted rows");
  assert.equal(h.calls.filter(c => c.route === "/api/v1/settings/maintenance").length, 2, "the card re-reads the stats it changed");

  // The other scope travels unchanged.
  posts.length = 0;
  await h.run("ACT['settings-lyrics-clear']({ kind: 'all' })");
  assert.deepEqual(posts, ["all"], "the whole cache is a separate decision");

  // Nothing to delete is reported without a confirmation prompt at all.
  posts.length = 0;
  preview = { scope: "online", rows: 0, bytes: 0, applied: false };
  h.run("TOASTS=[]");
  await h.run("ACT['settings-lyrics-clear']({ kind: 'online' })");
  assert.deepEqual(posts, [], "an empty preview sends no write");
  assert.ok(h.run("TOASTS").some(t => t.includes("没有在线抓取的歌词可清理")), "and the card says so");
});

// A stale or failing write must not leave the card guessing: the numbers come from the server again
// and the error lands inside the lyrics card rather than the shared maintenance strip.
test("a failed lyrics clear reports itself inside the card", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};confirmDlg=async()=>true;toast=()=>{}");
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (route === "/api/v1/settings/maintenance") return response({ tracks: 40, lyrics: 12, lyrics_bytes: 2048 });
    if (method === "GET" && route.startsWith("/api/v1/settings/maintenance/lyrics-preview")) return response({ scope: "all", rows: 4, bytes: 4096, applied: false });
    if (method === "POST" && route === "/api/v1/settings/maintenance/lyrics/clear") return errorResponse(500, "lyrics_clear_failed");
    throw new Error("unexpected lyrics failure request " + method + " " + route);
  };
  await h.run("settingsRefreshMaintenance(() => true)");
  await h.run("ACT['settings-lyrics-clear']({ kind: 'all' })");
  assert.match(h.elements.get("#settings-lyrics-error").innerHTML, /歌词缓存清理失败/, "the card carries its own failure line");
  assert.equal(h.run("SETTINGS.busy.has('lyrics-clear-all')"), false, "the buttons come back for a retry");
  assert.match(h.elements.get("#settings-lyrics-body").innerHTML, /清空全部歌词缓存…/, "and the label is no longer the in-progress one");
});


// The confirm copy used to be assembled for every kind at once, which read the orphan preview
// of the kinds that never fetched it: clearing the activity log or the track index died on
// "Cannot read properties of null (reading 'rows')" before the dialog ever opened. All three
// kinds walk the full dialog→write→receipt path here, and the preview stays strictly orphan-only.
test("each maintenance cleanup confirms with its own numbers and posts its own kind", async () => {
  const stubs = `SETTINGS.session={authenticated:true};TOASTS=[];POSTS=[];PREVIEWS=0;IDLE=0;
    toast=(m,k)=>TOASTS.push(m+'|'+(k||''));confirmDlg=async o => { CONFIRM=o; return true; };
    settingsEnsureIdle=async()=>{IDLE++};refreshSettings=async()=>{};SETTINGS.maintenance={counts:{tracks:850}}`;
  const cleanupHandler = (h, deleted) => (route, opts = {}) => {
    const method = opts.method || "GET";
    if (method === "GET" && route === "/api/v1/settings/maintenance/orphan-covers-preview") { h.run("PREVIEWS++"); return response({ rows: 7, bytes: 123456 }); }
    assert.equal(method + " " + route, "POST /api/v1/settings/cleanup", "the cleanup card only posts the cleanup write");
    const body = JSON.parse(opts.body);
    h.run(`POSTS.push(${JSON.stringify(body)})`);
    return response({ kind: body.kind, deleted });
  };

  // Activity logs are cut at the operator's date and never touch the orphan preview.
  const audit = harness(); audit.open("maintenance");
  audit.run(stubs);
  audit.elements.get("#settings-audit-before").value = "2026-12-01";
  audit.fetchHandler = cleanupHandler(audit, 42);
  await audit.run("ACT['settings-cleanup']({ kind: 'audit' })");
  assert.equal(audit.run("PREVIEWS"), 0, "clearing activity logs never reads the orphan preview");
  assert.equal(audit.run("POSTS.length"), 1, "and it still reaches the write");
  const auditBody = audit.run("POSTS[0]");
  assert.equal(auditBody.kind, "audit");
  assert.equal(auditBody.confirm, "CLEAN");
  assert.equal(auditBody.before, Math.floor(new Date("2026-12-01T00:00:00").getTime() / 1000), "the cutoff travels as local epoch seconds");
  assert.match(audit.run("CONFIRM.title"), /清理操作日志/, "the dialog speaks of the activity log");
  assert.match(audit.run("CONFIRM.message"), /2026-12-01/, "and repeats the chosen date");
  assert.ok(audit.run("TOASTS.some(t => t.includes('删除 42 条记录') && t.endsWith('|ok'))"), "the toast reports the deleted rows");
  assert.equal(audit.run("IDLE"), 0, "deleting old rows is safe while something plays");
  assert.equal(audit.run("SETTINGS.busy.has('cleanup-audit')"), false, "the card is interactive again");

  // The index clear waits for an idle library and quotes the tile count back.
  const catalog = harness(); catalog.open("maintenance");
  catalog.run(stubs);
  catalog.fetchHandler = cleanupHandler(catalog, 1280);
  await catalog.run("ACT['settings-cleanup']({ kind: 'catalog' })");
  assert.equal(catalog.run("PREVIEWS"), 0, "the index clear never reads the orphan preview");
  assert.equal(catalog.run("IDLE"), 1, "the library-wide clear passes the idle gate first");
  const catBody = catalog.run("POSTS[0]");
  assert.equal(catBody.kind, "catalog");
  assert.equal(catBody.confirm, "CLEAN");
  assert.match(catalog.run("CONFIRM.message"), /850/, "the dialog repeats the number the tile showed");
  assert.ok(catalog.run("TOASTS.some(t => t.includes('删除 1,280 条记录') || t.includes('删除 1280 条记录'))"), "the receipt counts in thousands or not, but reports");

  // Orphan artwork is the one kind that does preview, and its numbers reach the dialog.
  const orphan = harness(); orphan.open("maintenance");
  orphan.run(stubs);
  orphan.fetchHandler = cleanupHandler(orphan, 7);
  await orphan.run("ACT['settings-cleanup']({ kind: 'orphan-covers' })");
  assert.equal(orphan.run("PREVIEWS"), 1, "the orphan card asks for its preview");
  assert.equal(orphan.run("IDLE"), 1, "and it is idle-gated like the index");
  assert.match(orphan.run("CONFIRM.message"), /7/, "the previewed row count reaches the confirmation");
  const orphanBody = orphan.run("POSTS[0]");
  assert.equal(orphanBody.kind, "orphan-covers");
  assert.equal(orphanBody.confirm, "CLEAN");

  // The message center ages by its own input and shares the audit's refusal of the idle gate.
  const alerts = harness(); alerts.open("maintenance");
  alerts.run(stubs);
  alerts.elements.get("#settings-msg-before").value = "2026-12-01";
  alerts.fetchHandler = cleanupHandler(alerts, 13);
  await alerts.run("ACT['settings-cleanup']({ kind: 'alerts' })");
  assert.equal(alerts.run("PREVIEWS"), 0, "cleaning the message center never reads the orphan preview");
  assert.equal(alerts.run("IDLE"), 0, "pruning old notices is safe while something plays");
  const alertBody = alerts.run("POSTS[0]");
  assert.equal(alertBody.kind, "alerts");
  assert.equal(alertBody.confirm, "CLEAN");
  assert.equal(alertBody.before, Math.floor(new Date("2026-12-01T00:00:00").getTime() / 1000), "the message cutoff travels as local epoch seconds too");
  assert.match(alerts.run("CONFIRM.title"), /清理消息中心/, "the dialog speaks of the message center");
  assert.match(alerts.run("CONFIRM.message"), /2026-12-01/, "and repeats the chosen date");
  assert.ok(alerts.run("TOASTS.some(t => t.includes('删除 13 条记录') && t.endsWith('|ok'))"), "the toast reports the deleted notices");
});

// An invalid cutoff never sends a request, a cancelled dialog never writes, and a receipt the
// server did not stamp is reported as the server's own sentence instead of a silent success.
test("the cleanup guard refuses invalid dates, cancelled dialogs and untrusted receipts", async () => {
  const h = harness(); h.open("maintenance");
  h.run(`SETTINGS.session={authenticated:true};TOASTS=[];toast=(m,k)=>TOASTS.push(m+'|'+(k||''));
    settingsEnsureIdle=async()=>{};refreshSettings=async()=>{}`);
  await h.run("ACT['settings-cleanup']({ kind: 'audit' })");
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /请选择早于今天的有效操作日志截止日期/);
  assert.equal(h.calls.filter(c => c.route.includes("cleanup") || c.route.includes("orphan-covers-preview")).length, 0, "an invalid cutoff sends no request at all");

  await h.run("ACT['settings-cleanup']({ kind: 'alerts' })");
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /请选择早于今天的有效消息截止日期/, "the message row refuses with its own sentence");
  assert.equal(h.calls.filter(c => c.route.includes("cleanup") || c.route.includes("orphan-covers-preview")).length, 0, "and it sends no request either");

  h.elements.get("#settings-audit-before").value = "2026-12-01";
  h.run("confirmDlg=async()=>false");
  h.fetchHandler = () => { throw new Error("cleanup reached the server after a cancelled dialog"); };
  await h.run("ACT['settings-cleanup']({ kind: 'audit' })");
  assert.equal(h.run("SETTINGS.busy.has('cleanup-audit')"), false, "the card is interactive again after the cancel");

  h.run(`confirmDlg=async()=>true;SETTINGS.busy=SETTINGS.busy;POSTS=[]`);
  h.fetchHandler = (route, opts = {}) => {
    if ((opts.method || "GET") === "POST") return response({ kind: "audit" });
    throw new Error("unexpected read " + route);
  };
  await h.run("ACT['settings-cleanup']({ kind: 'audit' })");
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /服务端未返回清理结果/, "an untrusted receipt is reported, not celebrated");
  assert.ok(h.run("TOASTS.some(t => t.includes('服务端未返回清理结果'))"), "and the operator hears it as an error toast");
});

// The Baidu popup lands on http://zephyr.local:18931/callback, which is cross-origin to the
// console and closes itself, so the code is normally unreadable here. Until 0.97 the flow
// treated that as "授权未完成" and never called the token endpoint, which left the server's
// own captured callback unused. These tests pin the new contract: polling always ends in a
// token request, and only that request can fail.
test("the baidu authorize flow hands the exchange to the server even without a readable popup", async () => {
  const popups = {
    "blocked by the browser": "null",
    "cross-origin and self-closing": '({ location: { get href() { throw new Error("cross-origin"); } }, close() {} })'
  };
  for (const [name, popupExpr] of Object.entries(popups)) {
    const h = harness();
    h.elements.set("#baidu-err", { innerHTML: "" });
    h.run(`SETTINGS.session={authenticated:true};toast=()=>{};window.open=()=>${popupExpr};
      setInterval=()=>1;clearInterval=()=>{};setTimeout=(fn,ms)=>{ if (ms === 120000) fn(); return 1; }`);
    const posted = [];
    h.fetchHandler = (route, opts) => {
      if (route === "/api/v1/mounts/baidu/auth") return response({ auth_url: "https://open.baidu.com/connect?", redirect_uri: "http://zephyr.local:18931/callback" });
      assert.equal(route, "/api/v1/mounts/baidu/token", name);
      posted.push(JSON.parse(opts.body));
      return response({ ok: true, access_token: "at", refresh_token: "rt", account: "music" });
    };
    await h.run("settingsBaiduAuth()");
    assert.deepEqual(posted, [{ code: "", redirect_uri: "http://zephyr.local:18931/callback" }], name);
    assert.equal(h.run("SETTINGS_BAUDU.access_token"), "at", name);
    assert.equal(h.run("SETTINGS_BAUDU.refresh_token"), "rt", name);
    assert.equal(h.run("SETTINGS.busy.has('baidu:auth')"), false, name);
    assert.equal(h.elements.get("#baidu-err").innerHTML, "", name);
  }
});

test("a baidu popup that does expose the code still sends it to the token endpoint", async () => {
  const h = harness();
  h.elements.set("#baidu-err", { innerHTML: "" });
  // The tick is deferred because the poller clears its own handle: calling it synchronously
  // reads `check` before setInterval returns, and the reference error lands in the same
  // catch block that swallows a cross-origin read. setTimeout stays silent so only the
  // popup-supplied code can finish the wait.
  h.run('SETTINGS.session={authenticated:true};toast=()=>{};window.open=()=>({location:{href:"http://zephyr.local:18931/callback?code=popup-code"},close(){}});' +
    "setInterval=(fn)=>{ Promise.resolve().then(fn); return 1 };clearInterval=()=>{};setTimeout=()=>1");
  const posted = [];
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/mounts/baidu/auth") return response({ auth_url: "https://open.baidu.com/connect?", redirect_uri: "http://zephyr.local:18931/callback" });
    assert.equal(route, "/api/v1/mounts/baidu/token");
    posted.push(JSON.parse(opts.body));
    return response({ ok: true, access_token: "at2", refresh_token: "rt2", account: "music" });
  };
  await h.run("settingsBaiduAuth()");
  assert.deepEqual(posted, [{ code: "popup-code", redirect_uri: "http://zephyr.local:18931/callback" }]);
  assert.equal(h.run("SETTINGS_BAUDU.access_token"), "at2");
});

test("a missing baidu callback outlives the server wait and names the listener", async () => {
  for (const [locale, expected] of [
    ["zh-CN", /未收到百度网盘的授权回调/],
    ["zh-TW", /未收到百度網盤的授權回呼/],
    ["en", /No authorization callback reached the server/]
  ]) {
    const h = harness();
    h.elements.set("#baidu-err", { innerHTML: "" });
    // A virtual clock instead of the inert harness timers, so the exchange is timed the way the
    // browser times it: the poller ticks every 500 ms, `req` arms one abort timer per request,
    // and the server answers only after baiduAuthTimeout (2 min) of holding the request.
    h.run(`I18n.setPreference(${JSON.stringify(locale)});SETTINGS.session={authenticated:true};toast=()=>{};window.open=()=>null;
      CLOCK={now:0,seq:0,timers:[]};
      setTimeout=(fn,ms)=>{CLOCK.timers.push({id:++CLOCK.seq,at:CLOCK.now+(ms||0),fn});return CLOCK.seq;};
      clearTimeout=id=>{const i=CLOCK.timers.findIndex(t=>t.id===id);if(i>=0)CLOCK.timers.splice(i,1);};
      setInterval=(fn,ms)=>{CLOCK.timers.push({id:++CLOCK.seq,at:CLOCK.now+(ms||0),fn,every:ms});return CLOCK.seq;};
      clearInterval=id=>{const i=CLOCK.timers.findIndex(t=>t.id===id);if(i>=0)CLOCK.timers.splice(i,1);};`);
    const clock = h.run("CLOCK");
    // Timers are armed as the awaited chain advances, so every step flushes the microtask
    // queue before looking for the next deadline.
    async function advanceTo(target) {
      for (let guard = 0; guard < 2000; guard++) {
        await new Promise(r => setImmediate(r));
        const due = clock.timers.filter(t => t.at <= target).sort((a, b) => a.at - b.at)[0];
        if (!due) { clock.now = target; return; }
        clock.timers.splice(clock.timers.indexOf(due), 1);
        clock.now = due.at;
        if (due.every) clock.timers.push({ id: due.id, at: due.at + due.every, fn: due.fn, every: due.every });
        due.fn();
      }
      throw new Error("the timer queue never drains: " + locale);
    }
    let pending = null;
    h.fetchHandler = (route, opts) => {
      if (route === "/api/v1/mounts/baidu/auth") return response({ auth_url: "https://open.baidu.com/connect?", redirect_uri: "http://192.168.0.6:18931/callback" });
      assert.equal(route, "/api/v1/mounts/baidu/token", locale);
      return new Promise((resolve, reject) => {
        pending = { resolve, aborted: () => opts.signal.aborted };
        opts.signal.addEventListener("abort", () => reject(Object.assign(new Error("aborted"), { name: "AbortError" })));
      });
    };
    const flow = h.run("settingsBaiduAuth()");
    await advanceTo(600);
    assert.ok(pending, locale + ": a blocked popup still puts the token request in flight");
    // The server gives up two minutes after the exchange started.
    await advanceTo(600 + 120000);
    assert.equal(pending.aborted(), false, locale + ": the console is still holding the request when the server gives up");
    pending.resolve(errorResponse(504, "oauth_callback_timeout"));
    await flow;
    const note = h.elements.get("#baidu-err").innerHTML;
    assert.match(note, expected, locale);
    assert.ok(note.includes("192.168.0.6:18931"), locale + " names the address from the redirect_uri");
    assert.doesNotMatch(note, /授权未完成|請求逾時|Request timed out|requestTimeout/, locale + " does not fall back to a generic timeout");
    assert.equal(h.run("SETTINGS_BAUDU.access_token"), "", locale + " keeps the account unauthorized");
    assert.equal(h.run("SETTINGS.busy.has('baidu:auth')"), false, locale);
  }
});

test("reauthorizing a baidu source updates its token and remounts without re-entering app details", async () => {
  const h = harness();
  h.elements.set("#baidu-err", { innerHTML: "" });
  h.run(`SETTINGS.session={authenticated:true};
    SETTINGS.mounts=[{id:"mnt-1",kind:"baidu",host:"acct",remote_path:"apps/Music",share:"MUSIC",text_encoding:"gbk",status:"error"}];
    CLOSED=0; REFRESHED=0; OPENED=null; TOASTS=[];
    toast=(m,k)=>TOASTS.push([m,k]);
    openModal=(title,body,foot)=>{ modalSeq++; OPENED={title,body,foot}; };
    setModalBody=()=>{}; setModalFoot=()=>{};
    closeModal=()=>{CLOSED++}; refreshSettings=async()=>{REFRESHED++};
    window.open=()=>null; setInterval=()=>1; clearInterval=()=>{}; setTimeout=(fn,ms)=>{ if(ms===120000) fn(); return 1; }`);
  h.run(`settingsBaiduOpenReauth("mnt-1")`);
  const opened = h.run("OPENED");
  assert.match(opened.title, /重新授权百度网盘/);
  assert.doesNotMatch(opened.body, /wz-steps/);
  assert.match(opened.foot, /更新授权并重新挂载/);
  assert.match(opened.foot, /data-act="settings-baidu-reauth-save"[^>]*data-settings-blocked="true"[^>]*disabled/);
  assert.equal(h.run("SETTINGS_BAUDU.reauthId"), "mnt-1");
  assert.equal(h.run("SETTINGS_BAUDU.selected"), "/apps/Music");
  assert.equal(h.run("SETTINGS_BAUDU.name"), "MUSIC");
  assert.equal(h.run("SETTINGS_BAUDU.encoding"), "gbk");

  const requested = [];
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    requested.push({ method, route, body: opts.body ? JSON.parse(opts.body) : null });
    if (route === "/api/v1/mounts/baidu/auth") return response({ auth_url: "https://open.baidu.com/connect?", redirect_uri: "http://zephyr.local:18931/callback" });
    if (route === "/api/v1/mounts/baidu/token") return response({ ok: true, access_token: "new-at", refresh_token: "new-rt", expires_at: 1234567890, account: "acct2" });
    if (method === "PATCH" && route === "/api/v1/mounts/mnt-1") return response({ id: "mnt-1" });
    if (method === "POST" && route === "/api/v1/mounts/mnt-1/mount") return response({ id: "mnt-1", status: "mounted" });
    throw new Error("unexpected request " + method + " " + route);
  };
  await h.run("settingsBaiduAuth()");
  assert.deepEqual(requested.map(r => r.method + " " + r.route), [
    "POST /api/v1/mounts/baidu/auth",
    "POST /api/v1/mounts/baidu/token",
    "PATCH /api/v1/mounts/mnt-1",
    "POST /api/v1/mounts/mnt-1/mount"
  ]);
  const patch = requested[2].body;
  assert.equal(patch.kind, "baidu");
  assert.equal(patch.host, "acct");
  assert.equal(patch.remote_path, "apps/Music");
  assert.equal(patch.share, "MUSIC");
  assert.equal(patch.text_encoding, "gbk");
  assert.deepEqual(JSON.parse(patch.password), { access_token: "new-at", refresh_token: "new-rt", expires_at: 1234567890 });
  assert.equal(h.run("SETTINGS_BAUDU.account"), "acct2");
  assert.equal(h.run("CLOSED"), 1);
  assert.equal(h.run("REFRESHED"), 1);
  assert.equal(h.elements.get("#baidu-err").innerHTML, "");
  assert.match(JSON.stringify(h.run("TOASTS")), /已重新挂载/);
});

test("a baidu browse response hands back a refreshed token and expiry", async () => {
  const h = harness();
  h.elements.set("#baidu-err", { innerHTML: "" });
  h.run(`SETTINGS.session={authenticated:true};
    setModalBody=()=>{}; setModalFoot=()=>{};
    Object.assign(SETTINGS_BAUDU,{access_token:"old-at",refresh_token:"old-rt",expires_at:111,step:2});`);
  let sent = null;
  h.fetchHandler = (route, opts = {}) => {
    assert.equal(route, "/api/v1/mounts/baidu/browse");
    sent = JSON.parse(opts.body);
    return response({ ok: true, access_token: "fresh-at", refresh_token: "fresh-rt", expires_at: 222333444, path: "/", parent: null, entries: [], truncated: false });
  };
  await h.run('settingsBaiduBrowse("")');
  assert.deepEqual(sent, { access_token: "old-at", refresh_token: "old-rt", expires_at: 111, dir: "/" });
  assert.equal(h.run("SETTINGS_BAUDU.access_token"), "fresh-at");
  assert.equal(h.run("SETTINGS_BAUDU.refresh_token"), "fresh-rt");
  assert.equal(h.run("SETTINGS_BAUDU.expires_at"), 222333444);
  assert.equal(h.run("SETTINGS_BAUDU.step"), 2);
});

test("duplicate-folder review splits unreviewed and reviewed groups into tabs", () => {
  const h = harness();
  h.run(`setView("settings"); SETTINGS.session = { authenticated: true };`);
  const review = {
    preview_token: "tok-batch", group_total: 3, generated_at: 0, truncated: false, group_limit: 500,
    groups: [
      { verdict: "full", drop_files: 12, drop_bytes: 34567890, members: [
        { source_id: "s1", dir: "/music/a", status: "pending", keep: true, files: 12, bytes: 34567890, overlap: 100 },
        { source_id: "s2", dir: "/netdisk/a", status: "pending", keep: false, files: 12, bytes: 34567890, overlap: 100 }
      ] },
      { verdict: "partial", drop_files: 3, drop_bytes: 1000, members: [
        { source_id: "s1", dir: "/music/b", status: "excluded", keep: false, files: 3, bytes: 1000, overlap: 40 },
        { source_id: "s3", dir: "/cloud/b", status: "dismissed", keep: false, files: 3, bytes: 1000, overlap: 40 }
      ] },
      // the suggested-keep row stays pending on the server forever; the group is still handled
      { verdict: "full", drop_files: 9, drop_bytes: 2000, members: [
        { source_id: "s1", dir: "/music/c", status: "pending", keep: true, files: 9, bytes: 2000, overlap: 100 },
        { source_id: "s2", dir: "/netdisk/c", status: "excluded", keep: false, files: 9, bytes: 2000, overlap: 100 }
      ] }
    ]
  };
  h.run(`settingsApplyDupReview(${JSON.stringify(review)})`);
  const html = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.match(html, /class="dup-tab on" data-act="settings-dup-tab" data-zone="pending">未复核 1 组/);
  assert.match(html, /data-zone="done">已复核 2 组/);
  assert.equal((html.match(/class="settings-dup-group"/g) || []).length, 1, "the pending tab is the default view and lists only unreviewed groups");
  assert.ok(!html.includes("/cloud/b"), "reviewed rows stay hidden while reviewing");
  assert.match(html, /data-act="settings-dup-pageapply"/, "the pending tab carries an explicit bulk action for the whole page");
  assert.match(html, /按建议忽略本页 1 组冗余/);
  assert.match(html, /data-act="settings-dup-group"/);
  assert.match(html, /data-act="settings-dup-all"/);
  assert.match(html, /data-act="settings-dup-none"/);
  assert.equal((html.match(/settings-dup-gexclude/g) || []).length, 1, "only the open group carries per-group actions");
  assert.equal((html.match(/settings-dup-gdismiss/g) || []).length, 1);
  assert.deepEqual(JSON.parse(h.run(`JSON.stringify(settingsDupGroupRedundant("0"))`)), [{ source_id: "s2", dir: "/netdisk/a" }],
    "the group action covers exactly the pending redundant copies, never the keep row");
  h.run('ACT["settings-dup-tab"]({ zone: "done" })');
  const doneHtml = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.equal((doneHtml.match(/class="settings-dup-group"/g) || []).length, 2, "a group whose only open row is the keep copy lands in the reviewed tab");
  assert.equal((doneHtml.match(/settings-dup-gundo/g) || []).length, 1, "only the group that holds dismissed rows offers an undo");
  assert.ok(!doneHtml.includes("/netdisk/a"), "unreviewed groups stay hidden on the reviewed tab");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(SETTINGS.dupDone.map(d => d.dismissed))")),
    [[{ source_id: "s3", dir: "/cloud/b" }], []], "undo carries exactly the dismissed rows of its own group");
  h.run('ACT["settings-dup-tab"]({ zone: "pending" })');
  assert.equal(h.run("SETTINGS.dupPicked.size"), 1, "a fresh read pre-selects the non-keep copy only");
  h.run('ACT["settings-dup-none"]()');
  assert.equal(h.run("SETTINGS.dupPicked.size"), 0);
  h.run('ACT["settings-dup-group"]({ id: "0" })');
  assert.equal(h.run("SETTINGS.dupPicked.size"), 2, "the group button ticks every pending member it holds");
  assert.equal(h.run("SETTINGS.dupGroups.length"), 1, "fully handled groups get no selection button");
  h.run('ACT["settings-dup-group"]({ id: "0" })');
  assert.equal(h.run("SETTINGS.dupPicked.size"), 0, "the same button clears the group again");
  h.run('ACT["settings-dup-all"]()');
  assert.equal(h.run("SETTINGS.dupPicked.size"), 3, "page-level select-all covers exactly the pending rows, the still-pending keep row included");
  h.run('settingsDupMarkHandled([{ source_id: "s2", dir: "/netdisk/a" }], "excluded"); settingsPaintDupDirs();');
  const after = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.match(after, /data-zone="pending">未复核 0 组/);
  assert.match(after, /data-zone="done">已复核 3 组/);
  assert.equal((after.match(/class="settings-dup-group"/g) || []).length, 0, "an accepted write empties the pending tab without waiting for the re-read");
  assert.match(after, /没有未复核的组/);
});

test("bulk folder exclusion submits a deep-folder page that would overflow the old byte cap", async () => {
  const h = harness();
  h.run(`setView("settings"); SETTINGS.session = { authenticated: true };`);
  // 61 CJK folder paths cost ~10.4 KB merged — the exact shape of a full 母带 review page
  // that the old 8 KB column cap refused outright. The 32 KB cap takes it in one submit.
  const dirs = [];
  for (let i = 0; i < 61; i++) dirs.push("归档/古典/" + "母带".repeat(26) + i);
  const members = [{ source_id: "s1", dir: "keep/one", status: "pending", keep: true, files: 1, bytes: 1, overlap: 100 }];
  for (const d of dirs) members.push({ source_id: "s2", dir: d, status: "pending", keep: false, files: 1, bytes: 1, overlap: 100 });
  const review = { preview_token: "tok-1", group_total: 1, generated_at: 0, truncated: false, group_limit: 500, groups: [{ verdict: "full", drop_files: 61, drop_bytes: 1, members }] };
  h.run(`SETTINGS.mounts = [
    { id: "s1", kind: "smb", label: "NAS", ignore_dirs: "" },
    { id: "s2", kind: "baidu", label: "网盘归档", ignore_dirs: "" }
  ];`);
  h.run(`settingsApplyDupReview(${JSON.stringify(review)});`);
  const posts = [];
  h.fetchHandler = (route, opts = {}) => {
    if ((opts.method || "GET") === "POST" && route === "/api/v1/settings/maintenance/dup-dirs/exclude") {
      const body = JSON.parse(opts.body);
      posts.push(body);
      return response({ excluded: body.items.length, sources: [{ source_id: "s2", added: body.items.length, entries: body.items.length }] });
    }
    if ((opts.method || "GET") === "POST" && route === "/api/v1/mounts/s2/scan") return response({ ok: true });
    throw new Error("Unexpected mock request: " + (opts.method || "GET") + " " + route);
  };
  h.run(`var notices = [], dialogs = []; toast = m => notices.push(m); refreshSettings = async () => {}; confirmDlg = async o => { dialogs.push(o); return true; };`);
  await h.run(`settingsDupExclude(${JSON.stringify(dirs.map(d => ({ source_id: "s2", dir: d })))})`);
  const notices = JSON.parse(h.run("JSON.stringify(notices)"));
  const dialogs = JSON.parse(h.run("JSON.stringify(dialogs)"));
  assert.equal(posts.length, 1, "the page fits the list now, so one write carries all of it");
  assert.equal(posts[0].items.length, 61);
  assert.doesNotMatch(dialogs[0].message, /字节上限/, "the pressure warning no longer fires under the cap");
  assert.ok(notices.some(m => m.includes("已把 61 个目录加入忽略清单")), notices.join("|"));
});

test("a refused duplicate-folder exclusion surfaces the server's refusal reason", async () => {
  const h = harness();
  h.run(`setView("settings"); SETTINGS.session = { authenticated: true };`);
  const members = [
    { source_id: "s1", dir: "keep/one", status: "pending", keep: true, files: 1, bytes: 1, overlap: 100 },
    { source_id: "s2", dir: "netdisk/two", status: "pending", keep: false, files: 1, bytes: 1, overlap: 100 }
  ];
  const review = { preview_token: "tok-1", group_total: 1, generated_at: 0, truncated: false, group_limit: 500, groups: [{ verdict: "full", drop_files: 1, drop_bytes: 1, members }] };
  h.run(`SETTINGS.mounts = [
    { id: "s1", kind: "smb", label: "NAS", ignore_dirs: "" },
    { id: "s2", kind: "baidu", label: "网盘归档", ignore_dirs: "" }
  ];`);
  h.run(`settingsApplyDupReview(${JSON.stringify(review)});`);
  const reason = "网盘归档：忽略目录清单不合法：清单过长（最多 32000 字符）";
  const payload = { code: "ignore_dirs_invalid", message: reason, message_code: "errors.ignore_dirs_invalid", detail: reason };
  h.fetchHandler = (route, opts = {}) => {
    const method = opts.method || "GET";
    if (method === "POST" && route === "/api/v1/settings/maintenance/dup-dirs/exclude") {
      return Promise.resolve({ ok: false, status: 400, json: async () => payload, text: async () => JSON.stringify(payload) });
    }
    if (method === "GET" && route === "/api/v1/settings/maintenance/dup-dirs") return response(review);
    throw new Error("Unexpected mock request: " + method + " " + route);
  };
  h.run(`var notices = []; toast = m => notices.push(m); confirmDlg = async () => true; settingsDupRead = async () => {};`);
  await h.run(`settingsDupExclude([{ source_id: "s2", dir: "netdisk/two" }])`);
  const shown = h.elements.get("#settings-dup-error").innerHTML;
  assert.match(shown, /忽略目录无效/, "the catalog sentence still leads");
  assert.match(shown, /清单过长/, "and the actual refusal reason follows instead of hiding behind it");
});

test("duplicate-folder review counts the whole backlog and lists every reviewed group", () => {
  const h = harness();
  h.run(`setView("settings"); SETTINGS.session = { authenticated: true };`);
  const groups = [
    { verdict: "full", drop_files: 900, drop_bytes: 900000000, members: [
      { source_id: "s1", dir: "/music/open", status: "pending", keep: true, files: 900, bytes: 900000000, overlap: 100 },
      { source_id: "s2", dir: "/netdisk/open", status: "pending", keep: false, files: 900, bytes: 900000000, overlap: 100 }
    ] },
    // ranked past the read cap, yet decided: it has to stay visible so its undo stays reachable
    { verdict: "full", drop_files: 0, drop_bytes: 0, members: [
      { source_id: "s1", dir: "/music/deep", status: "pending", keep: true, files: 4, bytes: 4000, overlap: 100 },
      { source_id: "s3", dir: "/cloud/deep", status: "dismissed", keep: false, files: 4, bytes: 4000, overlap: 100 }
    ] }
  ];
  h.run(`settingsApplyDupReview(${JSON.stringify({
    preview_token: "tok-cap", group_total: 500, group_limit: 200, pending_total: 499, reviewed_total: 1,
    generated_at: 0, truncated: true, groups
  })})`);
  const html = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.match(html, /未复核 499 组/, "the pending tab counts the backlog, not the returned window");
  assert.match(html, /data-zone="done">已复核 1 组/);
  assert.match(html, /已复核的组全部显示/, "the warning says the cap covers unreviewed groups only");
  h.run('ACT["settings-dup-tab"]({ zone: "done" })');
  const done = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.ok(done.includes("/cloud/deep"), "a reviewed group beyond the read cap still reaches the panel");
  assert.match(done, /settings-dup-gundo/, "and it carries its undo button");
});

test("duplicate-folder review paginates twenty groups per zone", () => {
  const h = harness();
  h.run(`setView("settings"); SETTINGS.session = { authenticated: true };`);
  const groups = [];
  for (let i = 1; i <= 25; i++) groups.push({ verdict: "full", drop_files: i, drop_bytes: 1000 * i, members: [
    { source_id: "s1", dir: "/music/p" + i, status: "pending", keep: true, files: i, bytes: 1000 * i, overlap: 100 },
    { source_id: "s2", dir: "/netdisk/p" + i, status: "pending", keep: false, files: i, bytes: 1000 * i, overlap: 100 }
  ] });
  h.run(`settingsApplyDupReview(${JSON.stringify({ preview_token: "tok-page", group_total: 25, generated_at: 0, truncated: false, group_limit: 500, groups })})`);
  const html = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.match(html, /未复核 25 组/);
  assert.match(html, /按建议忽略本页 20 组冗余/);
  assert.equal((html.match(/class="settings-dup-group"/g) || []).length, 20, "a page shows twenty groups");
  assert.match(html, /第 1 \/ 2 页/);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(SETTINGS.dupPageGids)")), ["0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11", "12", "13", "14", "15", "16", "17", "18", "19"]);
  h.run('ACT["settings-dup-page"]({ zone: "pending", dir: "next" })');
  const page2 = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.equal((page2.match(/class="settings-dup-group"/g) || []).length, 5);
  assert.match(page2, /按建议忽略本页 5 组冗余/);
  assert.match(page2, /第 2 \/ 2 页/);
  assert.ok(page2.includes('data-dir="next" disabled'), "the last page stops advancing");
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(SETTINGS.dupPageGids)")), ["20", "21", "22", "23", "24"], "page two addresses the last five global groups");
  assert.deepEqual(JSON.parse(h.run('JSON.stringify(settingsDupGroupRedundant("24"))')), [{ source_id: "s2", dir: "/netdisk/p25" }], "group ids stay aligned across pages");
  h.run('ACT["settings-dup-page"]({ zone: "pending", dir: "prev" })');
  assert.match(h.elements.get("#settings-dup-dirs-list").innerHTML, /第 1 \/ 2 页/);
});

// A widened stored table means the read can carry every reviewed group at once, so the paint must
// build one page of cards and nothing more, and the footer's undo must stay a batch the server
// accepts. Without this, the panel goes back to stringifying thousands of groups per page turn.
test("duplicate-folder review paints only the visible page of a wide table", () => {
  const h = harness();
  h.run(`setView("settings"); SETTINGS.session = { authenticated: true };`);
  const groups = [];
  for (let i = 1; i <= 600; i++) {
    const pending = i <= 30;
    groups.push({
      id: i, verdict: "full", album: "夜曲全集 " + i, artist: "鲁宾斯坦 " + i, drop_files: 24, drop_bytes: 9_000_000 - i * 100,
      members: [
        { source_id: "s1", dir: "鲁宾斯坦 " + i + "/夜曲全集 " + i, album: "夜曲全集 " + i, artist: "鲁宾斯坦 " + i, files: 12, bytes: 400_000, matched: 12, overlap: 100, keep: true, status: pending ? "pending" : "dismissed" },
        { source_id: "s2", dir: "归档/鲁宾斯坦 " + i + " - 夜曲全集 " + i, album: "夜曲全集 " + i, artist: "鲁宾斯坦 " + i, files: 12, bytes: 400_000, matched: 12, overlap: 100, keep: false, status: pending ? "pending" : "dismissed" }
      ]
    });
  }
  const review = { preview_token: "tok-wide", group_total: 600, group_limit: 200, pending_total: 30, reviewed_total: 570, member_total: 1200, dismissed: 1140, truncated: true, generated_at: 0, groups };
  h.run(`settingsApplyDupReview(${JSON.stringify(review)})`);
  const first = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.equal((first.match(/class="settings-dup-group"/g) || []).length, 20, "the pending page builds twenty cards");
  assert.match(first, /未复核 30 组/);
  assert.match(first, /已复核 570 组/, "the reviewed tally is the server's total, not the returned window");
  assert.match(first, /id="settings-dup-0"/);
  assert.match(first, /恢复 40 个已标记目录/, "undo counts the reviewed page, not all 570 reviewed groups");
  h.run('ACT["settings-dup-page"]({ zone: "pending", dir: "next" })');
  const page2 = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.equal((page2.match(/class="settings-dup-group"/g) || []).length, 10);
  assert.match(page2, /id="settings-dup-40"/, "checkbox rows keep their index in the full pending list across pages");
  assert.match(page2, /data-act="settings-dup-gexclude" data-id="20"/, "per-group actions address the global pending index");
  h.run('ACT["settings-dup-tab"]({ zone: "done" })');
  const done = h.elements.get("#settings-dup-dirs-list").innerHTML;
  assert.equal((done.match(/class="settings-dup-group"/g) || []).length, 20, "the reviewed tab is paginated too");
  assert.equal((done.match(/data-act="settings-dup-gundo"/g) || []).length, 20);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(SETTINGS.dupUndo.length)")), 40);
  assert.deepEqual(JSON.parse(h.run("JSON.stringify(SETTINGS.dupUndo[0])")), { source_id: "s1", dir: "鲁宾斯坦 31/夜曲全集 31" });
  assert.equal((JSON.parse(h.run("JSON.stringify(SETTINGS.dupDone)")) || []).length, 570, "every reviewed group keeps its own undo entry");
});


test("settings click handlers match the dataset-first dispatch signature", () => {
  const src = fs.readFileSync(path.join(assets, "settings.js"), "utf8");
  const block = src.match(/Object\.assign\(ACT, \{[\s\S]*?\n\}\);/);
  assert.ok(block, "the settings ACT block must exist");
  const offenders = block[0].split("\n").filter(line => /\w+\.dataset\./.test(line));
  assert.deepEqual(offenders, [], "onClick hands handlers the dataset object first; reading .dataset off that argument silently breaks the button");
});
