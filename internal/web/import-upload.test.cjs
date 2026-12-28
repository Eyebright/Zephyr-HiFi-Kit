"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const assets = path.join(__dirname, "assets");
// 阶段 D2c 子轮二：spectrum.js 现在是岛源码（packages/core/spectrum.js），装载统一走 vm-assets.cjs 的映射。
const { assetSource } = require("./vm-assets.cjs");
const response = data => ({ ok: true, status: 200, text: async () => JSON.stringify(data) });
const errorResponse = (status, code) => ({
  ok: false, status,
  text: async () => JSON.stringify({ code, error: { code, message: code } })
});

class FormDataDouble {
  constructor() { this.fields = []; }
  append(name, value) { this.fields.push([name, value]); }
  get(name) { return this.fields.find(([key]) => key === name)?.[1]; }
  has(name) { return this.fields.some(([key]) => key === name); }
}

function harness() {
  const nodes = new Map(), values = new Map();
  const h = { nodes, values, calls: [], modal: null, opened: null, toasts: [] };
  const document = {
    addEventListener() {},
    querySelector: selector => nodes.get(selector) || null,
    querySelectorAll: () => [],
    getElementById: id => values.has(id) ? { value: values.get(id) } : null
  };
  const context = {
    console, URL, URLSearchParams, AbortController, FormData: FormDataDouble,
    document, navigator: {}, location: { protocol: "http:", host: "localhost" },
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {},
    fetch: async (route, opts = {}) => {
      h.calls.push({ method: opts.method || "GET", route, opts });
      if (h.fetchHandler) return h.fetchHandler(route, opts);
      throw new Error("Unexpected mock request: " + route);
    }
  };
  context.window = context;
  vm.createContext(context);
  for (const file of ["i18n.js", "i18n-app.js", "i18n-errors.js", "realtime.js", "api.js", "spectrum.js", "theme.js", "app.js", "admin-views.js"]) {
    vm.runInContext(assetSource(file), context, { filename: file });
  }
  vm.runInContext(`
    setConn=()=>{};
    toast=(message,kind)=>__toast(message,kind);
    openModal=(title,body,foot)=>{ __modal={title,body,foot}; };
    setModalBody=body=>{ __modal.body=body; __clearFiles(); };
    setModalFoot=foot=>{ __modal.foot=foot; };
    openAppModal=id=>{ __opened=id; };
  `, context);
  context.__modal = null;
  context.__values = values;
  context.__toast = (message, kind) => h.toasts.push({ message, kind });
  context.__clearFiles = () => { nodes.delete("#imp-file"); nodes.delete("#imp-sig-file"); };
  context.__opened = null;
  h.run = code => vm.runInContext(code, context);
  h.modal = () => context.__modal;
  h.file = (selector, name, size = 16) => nodes.set(selector, { files: [{ name, size }] });
  h.open = () => h.run('openImportLocal("demo")');
  h.submit = () => h.run('submitImportLocal("demo")');
  return h;
}

const analysis = {
  token: "stage-token", filename: "Demo_1.2.3_amd64.deb", size: 4096,
  sha256: "a".repeat(64), expires_at: 1893456000, signature_provided: false,
  signature_required: false, version: "1.2.3", arch: "amd64", format: "deb",
  units: ["demo.service"], deps_pkgs: ["good-pkg"], warnings: []
};

function reviewValues(h, overrides = {}) {
  const values = {
    "imp-ver": "9.8.7", "imp-arch": "arm64", "imp-fmt": "deb",
    "imp-units": "demo.service, worker.service",
    "imp-deps": "libfoo | libbar (>= 1), good-pkg", ...overrides
  };
  for (const [key, value] of Object.entries(values)) h.values.set(key, value);
}

test("local import uploads once, reviews detected metadata and commits edited JSON", async () => {
  const h = harness();
  h.file("#imp-file", "Demo_1.2.3_amd64.deb");
  h.file("#imp-sig-file", "Demo_1.2.3_amd64.deb.asc");
  h.fetchHandler = route => {
    if (route.endsWith("/import-upload")) return response(analysis);
    assert.equal(route, "/api/v1/apps/demo/versions/import-upload/commit");
    return response({ version: "9.8.7", arch: "arm64" });
  };

  h.open();
  assert.match(h.modal().body, /id="imp-file"/);
  await h.submit();
  assert.equal(h.calls.length, 1);
  const upload = h.calls[0].opts.body;
  assert.ok(upload instanceof FormDataDouble);
  assert.deepEqual(upload.fields.map(([name]) => name), ["artifact", "signature"]);
  assert.equal(upload.get("artifact").name, "Demo_1.2.3_amd64.deb");
  assert.match(h.modal().body, /id="imp-ver"/);
  assert.match(h.modal().body, /id="imp-deps"/);
  assert.match(h.modal().body, /id="imp-fmt"[^>]*disabled/);
  assert.equal(h.run("IMP.analysis.token"), "stage-token");

  reviewValues(h);
  await h.submit();
  assert.equal(h.calls.length, 2);
  assert.equal(h.calls[1].method, "POST");
  const commitBody = h.calls[1].opts.body;
  assert.equal(typeof commitBody, "string", "commit body: " + JSON.stringify(commitBody));
  const commit = JSON.parse(commitBody);
  assert.deepEqual(commit, {
    token: "stage-token", version: "9.8.7", arch: "arm64", format: "deb",
    lifecycle: "available", capabilities: [], units: ["demo.service", "worker.service"],
    deps_pkgs: ["libfoo | libbar (>= 1)", "good-pkg"], occupies_dac: false, airplay2_enabled: false
  });
  assert.equal(h.calls.filter(call => call.opts.body instanceof FormDataDouble).length, 1);
  assert.equal(contextOpened(h), "demo");
});

function contextOpened(h) {
  return JSON.parse(h.run("JSON.stringify(__opened)"));
}

test("missing signature can be supplemented at commit without uploading the artifact again", async () => {
  const h = harness();
  h.file("#imp-file", "Demo_1.2.3_amd64.deb");
  h.fetchHandler = route => {
    if (route.endsWith("/import-upload")) return response({ ...analysis, signature_required: true });
    assert.equal(route, "/api/v1/apps/demo/versions/import-upload/commit");
    return response({ version: "1.2.3", arch: "amd64" });
  };
  h.open();
  await h.submit();
  assert.match(h.modal().body, /确认入库前必须提供有效签名/);

  reviewValues(h, { "imp-ver": "1.2.3", "imp-arch": "amd64" });
  h.file("#imp-sig-file", "Demo_1.2.3_amd64.deb.asc");
  await h.submit();
  const commit = h.calls[1].opts.body;
  assert.ok(commit instanceof FormDataDouble);
  assert.deepEqual(commit.fields.map(([name]) => name), ["meta", "signature"]);
  assert.equal(commit.has("artifact"), false);
  assert.equal(commit.get("signature").name, "Demo_1.2.3_amd64.deb.asc");
  assert.equal(JSON.parse(commit.get("meta")).token, "stage-token");
  assert.equal(h.calls.filter(call => call.opts.body instanceof FormDataDouble).length, 2);
});

test("closing the modal invalidates an in-flight upload and disables navigation while busy", async () => {
  const h = harness();
  h.file("#imp-file", "Demo_1.2.3_amd64.deb");
  let resolveUpload;
  h.fetchHandler = () => new Promise(resolve => { resolveUpload = resolve; });
  h.open();
  const pending = h.submit();
  assert.match(h.modal().foot, /data-act="app-open"[^>]*disabled/);
  assert.match(h.modal().foot, /id="imp-btn"[^>]*disabled/);
  h.run("closeModal()");
  resolveUpload(response(analysis));
  await pending;
  assert.equal(h.run("IMP.analysis"), null);
  assert.equal(contextOpened(h), null);
  assert.equal(h.toasts.length, 0);
});

test("expired staging token returns to the picker without keeping stale review state", async () => {
  const h = harness();
  h.file("#imp-file", "Demo_1.2.3_amd64.deb");
  h.fetchHandler = route => route.endsWith("/import-upload")
    ? response(analysis)
    : errorResponse(400, "import_upload_expired");
  h.open();
  await h.submit();
  reviewValues(h);
  await h.submit();
  assert.equal(h.run("IMP.analysis"), null);
  assert.match(h.modal().body, /id="imp-file"/);
  assert.doesNotMatch(h.modal().body, /id="imp-ver"/);
  assert.match(h.modal().body, /上传暂存已过期/);
});
