"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
const deferred = () => { let resolve; const promise = new Promise(r => { resolve = r; }); return { promise, resolve }; };
const response = data => ({ ok: true, status: 200, json: async () => data, text: async () => JSON.stringify(data) });
const errorResponse = (status, code) => ({ ok: false, status, json: async () => ({ code, error: { code, message: code } }), text: async () => JSON.stringify({ code, error: { code, message: code } }) });
const updateStatus = (server = {}) => response({ server: { state: "idle", current: "0.85", latest: "0.85", available: false, auto_apply: false, feed_url: "", ...server } });

// Isolated DOM and fetch doubles: never starts a browser or contacts a server.
function harness() {
  const elements = new Map();
  const element = (textContent = "", dataset = {}) => ({ textContent, innerHTML: "", dataset: { ...dataset }, style: {}, querySelector: () => null, querySelectorAll: () => [], setAttribute() {}, removeAttribute() {} });
  const h = { elements, calls: [], frames: [], scrolls: [] };
  const context = {
    console, URL, URLSearchParams, AbortController,
    requestAnimationFrame: fn => { h.frames.push(fn); return h.frames.length; },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    MutationObserver: class { observe() {} disconnect() {} },
    document: { hidden: false, addEventListener() {}, querySelector: s => elements.get(s) || null, querySelectorAll: () => [] },
    navigator: {}, location: { protocol: "http:", host: "localhost" },
    fetch: async (route, opts = {}) => {
      h.calls.push({ method: opts.method || "GET", route });
      if (h.fetchHandler) return h.fetchHandler(route, opts);
      assert.equal(opts.method || "GET", "GET");
      if (route === "/api/v1/settings/session") return response({ configured: true, authenticated: false, can_setup: false, secure_context: true });
      if (route === "/api/v1/update/status") return updateStatus();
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
        elements.set("#" + match[1], element("", dataset));
      }
    }
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-settings.js", "i18n-errors.js", "app.js", "settings.js"]) vm.runInContext(fs.readFileSync(path.join(assets, file), "utf8"), context, { filename: file });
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
  const h = harness(); h.open("authorization");
  assert.equal(h.run("SETTINGS.pendingJump"), "authorization");
  h.elements.get("#settings-block-authorization").scrollIntoView = options => h.scrolls.push({ id: "authorization", options });
  h.run(`settingsRefreshSession=async()=>{SETTINGS.session={authenticated:false}};
    refreshKeys=async()=>{}; refreshCatalog=async()=>{}; settingsRefreshAbout=async()=>{};
    settingsRefreshFolders=async()=>{}; settingsRefreshMaintenance=async()=>{};
    refreshUpdate=async()=>{}; refreshTerminalCenter=async()=>{};`);
  await h.run("refreshSettings()");
  assert.equal(h.run("SETTINGS.pendingJump"), "");
  assert.equal(h.scrolls.length, 1);
  assert.equal(h.scrolls[0].id, "authorization");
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
  const tops = { profile: 0, folders: 400, authorization: 900, maintenance: 1500, about: 2500 };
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
  assert.match(note, /待整理 2 首/);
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
  assert.equal(h.run("SETTINGS.busy.has('maintenance')"), false);
  assert.match(h.elements.get("#metadata-organization-note").innerHTML, /先预览，确认后才会修改曲库/);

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
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /分类预览结果无效/);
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
    assert.equal(h.run("SETTINGS.busy.has('maintenance')"), false, change);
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

test("album regroup preview is read-only and enables apply only for real changes", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{}");
  const preview = { updated: 12, albums_before: 9, albums_after: 6, favorite_migrated: 2, favorite_merged: 1 };
  h.fetchHandler = route => { assert.equal(route, "/api/v1/settings/maintenance/album-regroup-preview"); return response(preview); };
  await h.run("ACT['album-regroup-preview']()");
  assert.deepEqual(h.calls, [{ method: "GET", route: "/api/v1/settings/maintenance/album-regroup-preview" }]);
  assert.equal(h.run("SETTINGS.albumRegroupPreview.updated"), 12);
  assert.equal(h.elements.get("#album-regroup-apply").dataset.settingsBlocked, "false");
  assert.match(h.elements.get("#album-regroup-note").innerHTML, /卡片由 9 张合并为 6 张/);

  h.calls.length = 0;
  h.fetchHandler = route => { assert.equal(route, "/api/v1/settings/maintenance/album-regroup-preview"); return response({ ...preview, updated: 0, albums_before: 6, albums_after: 6 }); };
  await h.run("ACT['album-regroup-preview']()");
  assert.equal(h.elements.get("#album-regroup-apply").dataset.settingsBlocked, "true");
  assert.match(h.elements.get("#album-regroup-note").innerHTML, /没有需要重新分组/);
});

test("album regroup apply requires confirmation and idle endpoints before posting", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};toast=()=>{};refreshSettings=async()=>{}");
  await h.run("ACT['album-regroup-apply']()");
  assert.equal(h.calls.length, 0);
  h.run("SETTINGS.albumRegroupPreview={updated:12,albums_before:9,albums_after:6,favorite_migrated:2,favorite_merged:1};var confirmed=false;confirmDlg=async()=>confirmed");
  await h.run("ACT['album-regroup-apply']()");
  assert.equal(h.calls.length, 0);
  h.run("confirmed=true");
  const posted = [];
  h.fetchHandler = (route, opts) => {
    if (route === "/api/v1/nodes") return response([]);
    assert.equal(route, "/api/v1/settings/maintenance/album-regroup");
    posted.push(JSON.parse(opts.body));
    return response({ updated: 12, albums: 6, favorite_migrated: 2, favorite_merged: 1 });
  };
  await h.run("ACT['album-regroup-apply']()");
  assert.deepEqual(posted, [{ confirm: "REGROUP" }]);
  assert.equal(h.run("SETTINGS.albumRegroupPreview"), null);
  assert.equal(h.run("SETTINGS.busy.has('maintenance')"), false);
  assert.equal(h.elements.get("#album-regroup-apply").dataset.settingsBlocked, "true");
});

test("album regroup apply does not write while an endpoint is playing", async () => {
  const h = harness(); h.open("maintenance");
  h.run("SETTINGS.session={authenticated:true};SETTINGS.albumRegroupPreview={updated:12,albums_before:9,albums_after:6,favorite_migrated:2,favorite_merged:1};toast=()=>{};confirmDlg=async()=>true;refreshSettings=async()=>{}");
  h.fetchHandler = route => { assert.equal(route, "/api/v1/nodes"); return response([{ playing: true }]); };
  await h.run("ACT['album-regroup-apply']()");
  assert.deepEqual(h.calls, [{ method: "GET", route: "/api/v1/nodes" }]);
  assert.equal(h.run("SETTINGS.albumRegroupPreview.updated"), 12);
  assert.match(h.elements.get("#settings-maintenance-error").innerHTML, /正在播放/);
});

test("about is last and removed account/protocol sections fall back safely", () => {
  const h = harness();
  const sections = JSON.parse(h.run("JSON.stringify(SETTINGS_SECTIONS.map(s => s[0]))"));
  assert.deepEqual(sections, ["profile", "folders", "authorization", "maintenance", "about"]);
  assert.equal(h.run("typeof settingsAccountsShell"), "undefined");
  assert.equal(h.run("typeof settingsProtocolsShell"), "undefined");
  for (const section of ["accounts", "protocols"]) {
    h.open(section);
    assert.equal(h.run("SETTINGS.section"), "profile");
    assert.doesNotMatch(h.html, /音乐服务账号|协议说明/);
  }
  const shell = h.run("shellSettings()");
  assert.doesNotMatch(shell, /settings-block-packages|settings-content-packages|data-anchor="packages"/);
  h.open("packages");
  assert.equal(h.run("SETTINGS.section"), "profile", "软件包与源 moved to the devices sub-menu and falls back");

  h.open("about");
  assert.match(h.html, /关于我们/);
  assert.match(h.html, /id="upd-body"/);
  assert.doesNotMatch(h.html, /settings-about-version/);
  h.open("playback");
  assert.equal(h.run("SETTINGS.section"), "profile", "the retired playback section falls back to profile");
  h.open("authorization");
  assert.match(h.html, /id="play-auth-host"/);
  assert.match(h.html, /播放授权界面尚未加载/, "the play authorization card degrades safely when its module is missing");
  assert.equal(h.calls.length, 0);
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
  assert.match(license, /^GNU AFFERO GENERAL PUBLIC LICENSE$/m);
  assert.match(license, /^Version 3, 19 November 2007$/m);
  assert.match(license, /^13\. Remote Network Interaction; Use with the GNU General Public License\.$/m);
  assert.match(license, /^END OF TERMS AND CONDITIONS$/m);
  assert.match(license, /gnu\.org\/licenses\/agpl-3\.0/);
  assert.ok(license.includes("Copyright (c) 2026 Zephyr HiFi Kit contributors"));
  assert.match(h.html, /Copyright \(c\) 2026 Zephyr HiFi Kit contributors/);
  assert.match(h.html, /GNU AGPL-3\.0 许可/);
  assert.match(h.html, /允许商业使用，通过网络提供服务时须同时提供对应源码/);
  assert.match(h.html, /保留版权声明及许可声明/);
  assert.match(h.html, /按“原样”提供，不作任何明示或默示保证/);
  assert.match(h.html, /第三方组件遵循各自许可/);
  assert.match(h.html, /商标归各自权利人所有/);
  assert.match(h.html, /不表示获得 Apple、腾讯、Signalyst 或其他权利人的官方授权、认证、背书或合作/);
  assert.match(h.html, /当前尚未提供 QPlay 组件/);
  assert.match(h.html, /Music Player Daemon 开源项目/);
  assert.match(h.html, /shairport-sync \/ nqptp 开源项目/);
  assert.match(h.html, /upmpdcli、MPD 开源项目/);
  assert.match(h.html, /gmrender-resurrect 开源项目/);
  assert.match(h.html, /需自备预编译包或源码构建/);
  assert.match(h.html, /Signalyst networkaudiod 厂商组件，公开获取渠道为厂商官方发布；非开源/);
  assert.match(h.html, /随本项目源代码公开，采用 AGPL-3.0 许可/);
  assert.match(h.html, /不表示任何服务已安装或正在运行/);
  assert.match(h.html, /公开可获取不等于开源或可自由再分发/);
  assert.match(h.html, /在适用法律允许的范围内/);
  assert.match(h.html, /仅使用合法授权的音源与服务/);
  assert.doesNotMatch(h.run("settingsAboutShell()"), /<input|尚未接入|暂无可用授权入口|data-act="tc-goto"/);
});

test("about groups all twelve component sources in one list and makes the disclaimer explicit", () => {
  const h = harness();
  const html = h.run("settingsAboutShell()");
  const sources = html.match(/<section[^>]+aria-labelledby="settings-component-title">[\s\S]*?<\/section>/)?.[0];
  assert.ok(sources);
  assert.deepEqual([...sources.matchAll(/<dt>([^<]+)<\/dt>/g)].map(m => m[1]), ["QPlay", "MPD", "AirPlay", "UPnP / OpenHome", "UPnP/DLNA 渲染", "Roon Bridge", "HQPlayer NAA", "Spotify Connect", "LMS / Squeezebox", "多房间同步", "Qobuz Connect", "ZAT"]);
  assert.equal((sources.match(/<dd>/g) || []).length, 12);
  assert.equal((html.match(/<section /g) || []).length, 4);
  assert.doesNotMatch(html, /<article|settings-capability|协议能力与来源|前往终端中心/);
  const plugin = html.match(/<section class="card" aria-labelledby="settings-plugin-title">[\s\S]*?<\/section>/)?.[0];
  assert.ok(plugin, "the agent plugin card is rendered");
  assert.deepEqual([...plugin.matchAll(/<dt>([^<]+)<\/dt>/g)].map(m => m[1]), ["Windows amd64", "Linux amd64", "Linux arm64"]);
  assert.deepEqual([...plugin.matchAll(/<dd class="mono">([^<]+)<\/dd>/g)].map(m => m[1]), [
    "Zephyr-HiFi-Kit-mcp-plugin-&lt;server-version&gt;-windows-amd64.zip",
    "Zephyr-HiFi-Kit-mcp-plugin-&lt;server-version&gt;-linux-amd64.zip",
    "Zephyr-HiFi-Kit-mcp-plugin-&lt;server-version&gt;-linux-arm64.zip"
  ]);
  assert.match(plugin, /scripts\/build-plugin\.sh/);
  assert.equal((plugin.match(/target="_blank"/g) || []).length, 2);
  const disclaimer = html.match(/<section class="card settings-disclaimer"[^>]+>[\s\S]*?<\/section>/)?.[0];
  assert.ok(disclaimer);
  assert.match(disclaimer, /<h3 id="settings-disclaimer-title">[^]*?免责声明<\/h3>/);
  for (const heading of ["许可与归属", "非官方关联", "支持边界", "无担保与责任限制", "合法使用"]) {
    assert.ok(disclaimer.includes(`<strong>${heading}：</strong>`));
  }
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
  assert.equal((about.match(/<section /g) || []).length, 4);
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
  h.run("refreshKeys=async()=>{};refreshCatalog=async()=>{};settingsRefreshFolders=async()=>{};settingsRefreshMaintenance=async()=>{}");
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
    {id:'active',kind:'local',target:'D:/Music',share:'Music',status:'mounted',last_scan:1700000000,scan_result:{added:1,updated:2,unchanged:3,removed:4}},
    {id:'saved',kind:'smb',target:'//nas/music',host:'nas',share:'music',status:'archived'},
    {id:'unsafe',kind:'local',target:'<img src=x>',share:'<script>bad</script>',status:'unmounted'}
  ]; SETTINGS.counts.set('active',6); settingsPaintSources()`);
  const html = h.elements.get("#settings-sources").innerHTML;
  assert.equal(h.elements.get("#settings-source-count").textContent, "2 个已配置 · 1 个保留索引");
  assert.match(html, /新增 1 \/ 更新 2 \/ 未变 3 \/ 缺失 4/);
  assert.match(html, /上次成功扫描/);
  assert.match(html, /重新连接/);
  assert.match(html, /NAS 凭据已移除/);
  assert.match(html, /移除并保留索引/);
  assert.match(html, /彻底删除索引/);
  assert.match(html, /data-legacy="lib-scan-full"/);
  assert.match(html, /&lt;script&gt;bad&lt;\/script&gt;/);
  assert.doesNotMatch(html, /<script>bad|<img src=x>/);
  for (const button of html.matchAll(/<button[^>]*>/g)) assert.match(button[0], / disabled/);
  h.run("SETTINGS.session={authenticated:true};settingsPaintSources()");
  const enabled = h.elements.get("#settings-sources").innerHTML;
  assert.doesNotMatch(enabled.match(/<button[^>]*data-id="active"[^>]*data-legacy="lib-scan"[^>]*>/)[0], / disabled/);
  assert.match(enabled.match(/<button[^>]*data-id="saved"[^>]*data-legacy="lib-scan"[^>]*>/)[0], / disabled/);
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
// interval shows the 30 minutes it stands for rather than an empty field.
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
  assert.deepEqual([value("legacy"), value("never"), value("own"), value("broken"), value("fresh")], ["30", "15", "45", "30", "30"]);
});

// Omitting the fields would mean "keep the stored value", so every save states both
// columns, and the identity fields go back exactly as they were read.
test("saving a source schedule PATCHes both scan columns over the whole record", async () => {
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
    version: "3.1.1", text_encoding: "utf-8", writable: true, auto_scan: 1, scan_interval_min: 45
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
  assert.match(html.split('id="settings-scan-new-interval"')[1].slice(0, 400), / value="30"/);
  const bodies = [];
  h.fetchHandler = (route, opts) => {
    bodies.push(JSON.parse(opts.body));
    return response({ id: 'new', kind: 'local', target: 'D:/new', share: 'new', status: 'mounted', auto_scan: 1, scan_interval_min: 30 });
  };
  h.elements.set("#settings-scan-new-enabled", { checked: true });
  h.elements.set("#settings-scan-new-interval", { value: "30" });
  await h.run("settingsSaveMountScan('new')");
  assert.deepEqual(bodies, [{ kind: "local", path: "D:/new", share: "new", text_encoding: "auto", auto_scan: 1, scan_interval_min: 30 }]);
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
  assert.match(h.run("dialogs[1].message"), /同地址下次需重新建立索引/);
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
