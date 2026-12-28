const { test, expect } = require('@playwright/test');
const { openConsole, nodeRow, BASE_URL, NODE_ALIAS } = require('./lib/harness');

// 浏览器端复核（方案 §7 已知留待项，阶段 D 后补账）：三条原本只能在真浏览器里成立的
// 验收——①ApiCore 条件 GET 的 304 复用（零 body、同对象返回）；②管理面节点抽屉在
// SSE live 下停掉定频轮询、降级后回落 4s 定频；③频谱引擎在真实合成数据下帧循环
// 成立且单帧耗时健康。绝对数值（请求数、字节、p50/p95）由一次性测量脚本按四组窗口
// 采得并写入方案落地记录，这里只钉方向性与健康度，避免把时序抖动钉成 flaky 门。

test.beforeEach(async ({ page }) => { page.on('pageerror', e => console.log('PAGEERROR::', e.message)); });

test('重复 GET 浏览端点带 If-None-Match 且 304 直接复用已解析对象', async ({ page }) => {
  const seen = [];
  page.on('response', async (res) => {
    let u; try { u = new URL(res.url()); } catch { return; }
    if (!u.pathname.endsWith('/api/v1/library/browse')) return;
    let bodyBytes = null, bodyUnavailable = false;
    try { bodyBytes = (await res.body()).length; } catch { bodyUnavailable = true; }
    seen.push({
      status: res.status(),
      inm: res.request().headers()['if-none-match'] || null,
      bodyBytes, bodyUnavailable,
      etag: res.headers()['etag'] || null,
    });
  });
  await openConsole(page);
  const probe = await page.evaluate(async () => {
    const url = '/library/browse?category=tracks&page_size=24';
    const first = await api('GET', url);
    await new Promise(r => setTimeout(r, 300));
    const second = await api('GET', url);
    return { same: first === second };
  });
  expect(probe.same).toBe(true);
  expect(seen.length).toBeGreaterThanOrEqual(2);
  expect(seen[0].status, '首读必须是 200 并携带弱 ETag').toBe(200);
  expect(seen[0].etag).toBeTruthy();
  expect(seen[1].inm, '复读必须带 If-None-Match').toBe(seen[0].etag);
  expect(seen[1].status).toBe(304);
  // 304 按 HTTP 语义无响应体（Playwright 取 body 直接抛「unavailable」）；首读则必须
  // 量到实打实的正文字节，证明采集在工作、零载荷不是采集失败。
  expect(seen[0].bodyBytes, '首读应量到响应正文字节').toBeGreaterThan(0);
  expect(seen[1].bodyUnavailable, '304 响应体应不可得（零载荷）').toBe(true);
});

async function openDrawerWaitSettle(page, settleMs) {
  // 与 terminal.spec 的差异是刻意的：harness 的 openDeviceTable 直接切「离线」芯片，
  // 但这里的窗口要在状态沉降之后开始——种子终端刚心跳过，若窗内发生 在线→离线 迁移，
  // devices 事件会带来合法的抽屉刷新，把「事件驱动 vs 定频」的对照污染成噪声。
  await page.locator('#nav [data-act="xp-devices-tab"][data-tab="map"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
  await page.locator('[data-act="tp-mode"][data-mode="list"]').click();
  await expect(page.locator('#terminal-center')).toBeVisible();
  await expect.poll(() => page.evaluate(alias => {
    const n = (typeof S !== 'undefined' && S.nodes || []).find(x => x.alias === alias);
    return n ? n.status : 'missing';
  }, NODE_ALIAS), { timeout: 180_000, intervals: [2000] }).toBe('offline');
  // 设备表默认隐藏离线行（既有产品口径），沉降后切「离线」筛选芯片把行找回来。
  await page.locator('[data-act="nd-filter"][data-f="offline"]').click();
  await expect(page.locator('#nd-chips [data-f="offline"]')).toHaveAttribute('aria-pressed', 'true');
  await page.waitForTimeout(6000); // 迁移触发的表格/抽屉刷新全部落定
  const row = nodeRow(page, NODE_ALIAS);
  await expect(row).toBeVisible();
  await row.locator('button.tc-name').click();
  await expect(page.locator('#drawer-root .drawer')).toBeVisible();
  await page.waitForTimeout(settleMs);
}

function nodePathCount(log) {
  return log.filter(p => p.startsWith('/api/v1/nodes/')).length;
}

test('SSE live 窗口内节点抽屉不再产生定频轮询', async ({ page }) => {
  test.setTimeout(300_000);
  const paths = [];
  page.on('request', req => { try { paths.push(new URL(req.url()).pathname); } catch { /* noop */ } });
  await openConsole(page);
  await openDrawerWaitSettle(page, 8000); // 首帧装载与 SSE 建线都落定后才开窗
  const before = nodePathCount(paths);
  await page.waitForTimeout(20000);
  const live = nodePathCount(paths) - before;
  expect(live, `live 窗口 20s 内 ${paths.length ? '节点子路径' : ''} 轮询请求应近零，实得 ${live}`).toBeLessThanOrEqual(5);
});

test('事件流被掐断降级后节点抽屉回落 4s 定频', async ({ page }) => {
  test.setTimeout(300_000);
  await page.route('**/api/v1/devices/events', route => route.abort());
  const paths = [];
  page.on('request', req => { try { paths.push(new URL(req.url()).pathname); } catch { /* noop */ } });
  await openConsole(page);
  await openDrawerWaitSettle(page, 10000); // 退避三连败转 degraded 后才开窗
  const before = nodePathCount(paths);
  await page.waitForTimeout(20000);
  const degraded = nodePathCount(paths) - before;
  expect(degraded, `degraded 窗口 20s 应回到 ~4s 定频（≥10 次子路径请求），实得 ${degraded}`).toBeGreaterThanOrEqual(10);
});

// —— 频谱帧耗时：合成播放态 + active 快照，包装 PLY.fx.frame 计每帧回调 ——
function makeBands(seq) {
  return Array.from({ length: 24 }, (_, i) =>
    +Math.max(0.02, Math.min(1, 0.5 + 0.42 * Math.sin(i * 0.7 + seq * 0.35) * Math.cos(i * 0.13))).toFixed(3));
}

test('频谱引擎真浏览器帧循环成立且单帧耗时健康', async ({ page }) => {
  test.setTimeout(120_000);
  const nodesRes = await (await page.request.get(`${BASE_URL}/api/v1/nodes`)).json();
  const node = nodesRes.find(n => n.alias === NODE_ALIAS);
  expect(node).toBeTruthy();
  const tracks = await (await page.request.get(`${BASE_URL}/api/v1/tracks`)).json();
  const trk = tracks.find(x => x.title === 'Aurora') || tracks[0];
  const devices = ['hw:0,0', 'hw:1,0'].map(hw => ({
    node_id: node.node_id, device_key: `${node.node_id}::${hw}`, hw, name: `Mock ${hw}`,
    enabled: true, present: true, online: true,
  }));
  const state = {
    node_id: node.node_id, device_key: devices[0].device_key, connected: true, playing: true, state: 'playing',
    session_id: 'mock-session', track_id: trk.id, title: trk.title, duration_ms: 240000, rate: 44100,
    pts: 120000, volume: 60, buffer_ms: 2600, buffer_known: true, source_rate: 44100, source_bits: 24,
    output_rate: 44100, output_fallback: '', underruns: 0, seeking: false, mqa: false, dop: false,
    converted: false, bit_perfect: true, sleep_stop_at: 0, play_error: '',
    queue: { node_id: node.node_id, device_key: devices[0].device_key, position: 0, mode: 'sequence',
      tracks: [{ ...trk, track_id: trk.id, duration_ms: 240000 }] },
  };
  let seq = 0;
  const rowOf = ({ queue, ...rest }) => rest;
  await page.route('**/api/v1/playback/devices', route => route.fulfill({ json: devices }));
  await page.route('**/api/v1/nodes', route => route.fulfill({ json: [{ ...node, devices, status: 'online' }] }));
  await page.route('**/api/v1/nodes/**', async route => {
    const req = route.request();
    const url = new URL(req.url());
    const prefix = `/api/v1/nodes/${node.node_id}/`;
    if (!url.pathname.startsWith(prefix)) return route.fallback();
    const action = url.pathname.slice(prefix.length);
    if (action === 'spectrum') {
      return route.fulfill({ json: {
        active: true, bands: makeBands(++seq), session_id: state.session_id, track_id: state.track_id,
        playing: true, paused: false, level: 0.55, seq,
      } });
    }
    if (action === 'devices' && req.method() === 'GET') return route.fulfill({ json: { devices, local: false } });
    if (action === 'queue' && req.method() === 'GET') return route.fulfill({ json: state.queue });
    if (action === 'play' && req.method() === 'GET') return route.fulfill({ json: rowOf(state) });
    if (action.startsWith('eq') || action.startsWith('meta')) return route.fallback();
    return route.fulfill({ json: rowOf(state) });
  });
  await page.addInitScript(() => { try { localStorage.setItem('zephyr.pwa.installHint', 'seen'); } catch (e) { /* 隐私模式 */ } });
  await page.goto('/');
  await expect(page.locator('#nav')).toBeVisible();
  await expect.poll(() => page.evaluate(() => typeof PB !== 'undefined' && PB.loaded), { timeout: 15_000 }).toBe(true);
  await page.locator('#player-bar').click({ position: { x: 8, y: 8 } });
  await expect(page.locator('#ply-body')).toBeVisible();
  await page.waitForFunction(() => typeof PLY !== 'undefined' && PLY.fx, null, { timeout: 10_000 });
  const wrapped = await page.evaluate(() => {
    const fx = PLY.fx;
    if (typeof fx.frame !== 'function') return false;
    const orig = fx.frame;
    window.__fxs = [];
    fx.frame = function (ts) {
      const start = performance.now();
      try { return orig.call(fx, ts); } finally { window.__fxs.push(performance.now() - start); }
    };
    return true;
  });
  expect(wrapped, 'PLY.fx.frame 必须是可包装的帧属性（引擎不变量）').toBe(true);
  await page.waitForFunction(() => typeof PLY !== 'undefined' && PLY.fx && PLY.fx.hasData === true, null, { timeout: 10_000 });
  await page.waitForTimeout(4000);
  const samples = await page.evaluate(() => window.__fxs.slice());
  expect(samples.length, '4s 窗口至少 60 帧（≥15fps 的动画下限）').toBeGreaterThanOrEqual(60);
  const sorted = samples.slice().sort((a, b) => a - b);
  const p95 = sorted[Math.floor(sorted.length * 0.95)];
  // 只钉健康度上限，不钉 ±10%（A/B 数值在落地记录里以测量脚本四窗口采样为准）。
  expect(p95, `单帧回调 p95=${p95.toFixed(2)}ms 应 < 50ms`).toBeLessThan(50);
});
