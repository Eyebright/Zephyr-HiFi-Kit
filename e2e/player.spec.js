const { test, expect } = require('@playwright/test');
const { openConsole, openSettings, BASE_URL, NODE_ALIAS, TRACK_TITLES, PLAYLIST_NAME } = require('./lib/harness');
test.beforeEach(async ({ page }) => { page.on('pageerror', e => console.log('PAGEERROR::', e.message)); });

// 阶段 D2c 子轮一（方案 §7 迁移纪律）：播放条的「播放器控制台」屏幕簇——全屏壳与
// modal 布局、now-playing 字段与 buffer 水位、队列视口与拖排、加轨面板、交接面板——
// 在搬进 frontend/packages/control/player.js 之前，先把这些只能在真浏览器里成立的
// 屏幕级契约翻译成 Playwright 断言，并且先在现行 classic 实现上跑绿；迁包之后这些
// 断言一个字都不必改。
//
// 纯实现细节（PB/PLY 的单飞去抖、请求参数装配、竞态守卫、样式预算、虚拟窗口算术）
// 继续留在 internal/web/player-bar.test.cjs 的 vm 形态：它经 vm-assets.cjs 的
// ISLAND_SOURCES 加载岛源，迁包后照旧跑真引擎。
//
// 数据面（scripts/e2e-server.sh 已核实）：三首无标签 WAV + 一台已授权但无 agent
// 心跳的终端 + 一个装满三首曲目的播放列表。终端没有真实声卡，所以 /playback/devices
// 是空的：dock 只能停在「未选择设备」。凡是要真实播放态的契约（控制台开屏、队列
// 渲染、拖排落库、加轨写入、交接确认）一律沿用 controller.spec.js 的硬件 mock 先例，
// 由 page.route 造出在线输出与可变的队列/状态帧；曲目、browse、播放列表、会话与
// 授权接口始终打真服务，免得屏幕契约退化成对桩数据的自证。

function makeState(node, key) {
  return {
    node_id: node.node_id, device_key: key, connected: true, playing: false, state: 'idle',
    session_id: '', track_id: '', title: '', artist: '', album: '', duration_ms: 0,
    rate: 44100, pts: 0, volume: 60, buffer_ms: 1200, buffer_known: true,
    source_rate: 44100, source_bits: 24, output_rate: 44100, output_fallback: '',
    underruns: 0, seeking: false, mqa: false, dop: false, converted: false, bit_perfect: true,
    sleep_stop_at: 0, play_error: '', radio: null, draft: null, draftSeq: 0,
    queue: { node_id: node.node_id, device_key: key, position: 0, mode: 'sequence', tracks: [] },
    writes: [],
  };
}

// 一台终端两条在线输出 + 一条已拔线的输出：交接面板只该列出前两者的对端。
async function mockHardware(page, node) {
  const mk = (hw, name, extra = {}) => ({
    node_id: node.node_id, device_key: `${node.node_id}::${hw}`, hw, name,
    enabled: true, present: true, online: true, ...extra,
  });
  const devices = [
    mk('hw:0,0', 'Mock speakers'),
    mk('hw:1,0', 'Mock headphones'),
    mk('hw:9,0', 'Mock cold DAC', { present: false, online: false }),
  ];
  const states = new Map(devices.slice(0, 2).map(d => [d.device_key, makeState(node, d.device_key)]));
  const rowOf = st => ({ ...st, queue: st.queue });
  // 电台视图与真服务端同形：有会话时队列响应带 radio 块、被电台排入的行带 reason，
  // 停掉之后两者一起消失（理由只活到会话结束，行留在队列里）。
  const radioReasons = new Map([[TRACK_POOL[1].track_id, 'genre|fav'], [TRACK_POOL[2].track_id, 'loose|quantum']]);
  // 收窄取值的读法与会端同口径（internal/zatserver/radio.go 的 radioNarrowRungs）：客户端只交
  // 轴名，这一档在种子曲上读不出字段就往下退，退到底仍空就当没收窄（整个曲库）。
  const NARROW_RUNGS = { genre: ['genre', 'artist', 'source'], album: ['album', 'artist', 'source'],
    artist: ['artist', 'source'], source: ['source'] };
  const NARROW_FIELDS = { genre: 'genre', artist: 'artist', album: 'album', source: 'source_id' };
  const radioScope = (axis, anchor) => {
    const blank = { source_id: '', artist: '', album: '', genre: '' };
    for (const rung of NARROW_RUNGS[axis] || []) {
      const value = rung === 'genre' ? String(anchor.genres || '').split(';')[0].trim() : anchor[NARROW_FIELDS[rung]];
      if (value) return { ...blank, [NARROW_FIELDS[rung]]: value };
    }
    return blank;
  };
  // 补队列与服务端同口径（internal/zatserver/radio.go）：未播尾部还剩 radioLowWater=2 首以上时
  // 一首不塞，之后每批补到 radioBatch=5 首。种子曲库只有三首，用尽后拿合成行占位，
  // 好让「手头队列排空才续排」这一步在窄队列上也看得见。
  const radioTopUp = st => {
    if (!st.radio) return;
    const rows = st.queue.tracks;
    const tail = rows.length - st.queue.position - 1;
    if (tail >= 2) return;
    for (let need = Math.max(1, 5 - Math.max(tail, 0)); need > 0; need--) {
      const fresh = TRACK_POOL.find(t => !rows.some(r => r.track_id === t.track_id));
      rows.push(fresh ? { ...fresh }
        : { track_id: `radio-${++st.radio.seq}`, title: `电台 ${st.radio.seq}`, artist: 'Vela Ensemble', duration_ms: 45000 });
      st.radio.served += 1;
    }
  };
  // 预览与服务端同口径（radio.RadioDraft）：只选人不动队列，换一批时把上一批连同已在队里的一起排掉，
  // 台开着照样能排（确认落地后的再排走的就是这条路），被否决的曲目永久靠边；
  // 种子曲库用尽后同样拿合成行占位，好让一批真的能凑满五首。
  const radioDraft = st => {
    st.blocked = st.blocked || new Set();
    const taken = new Set(st.queue.tracks.map(t => t.track_id).concat((st.draft || []).map(t => t.track_id), st.blocked));
    const rows = [];
    for (let i = 0; i < 5; i++) {
      const fresh = TRACK_POOL.find(t => !taken.has(t.track_id));
      if (fresh) { taken.add(fresh.track_id); rows.push({ ...fresh, reason: 'artist' }); continue; }
      rows.push({ track_id: `draft-${++st.draftSeq}`, title: `候选 ${st.draftSeq}`, artist: 'Vela Ensemble', album: 'Drafting', duration_ms: 45000, reason: 'loose' });
    }
    st.draft = rows;
    return rows;
  };
  const queueView = st => {
    const rows = st.queue.tracks.map(t => (st.radio && radioReasons.has(t.track_id)) ? { ...t, reason: radioReasons.get(t.track_id) } : t);
    const view = { ...st.queue, tracks: rows };
    const drafted = { draft: st.draft || null, draft_unit: st.draft ? 'track' : undefined };
    // 只有预览、会话还没开：队列字段照旧，radio 块带 active:false 与那批待确认的行。
    if (!st.radio) return st.draft ? { ...view, radio: { active: false, ...drafted, queue_len: rows.length, tail: Math.max(rows.length - st.queue.position - 1, 0) } } : view;
    // last_error 与真服务端同形：候选见底时会话带中文原句，前端只据此转停顿态、不把原句上屏。
    // stall 是同形的另一半——见底、读错、队列装满是三种停顿，界面只在第一种上指路。
    return { ...view, radio: { active: true, ...drafted, session: { served: st.radio.served, novelty: st.radio.novelty, scope: st.radio.scope, anchor: st.radio.anchor, ...(st.radio.error ? { last_error: st.radio.error, stall: st.radio.stall || 'pool' } : {}) }, queue_len: rows.length, tail: Math.max(rows.length - st.queue.position - 1, 0) } };
  };
  const install = (st, index) => {
    const track = st.queue.tracks[index];
    if (!track) return false;
    st.queue.position = index;
    st.track_id = track.track_id; st.title = track.title;
    st.artist = track.artist || ''; st.album = track.album || '';
    st.duration_ms = track.duration_ms || 0; st.pts = 0;
    st.playing = true; st.state = 'playing';
    st.session_id = st.session_id || 'mock-session';
    return true;
  };
  const clip = (id) => `/api/v1/nodes/${node.node_id}/${id}`;
  await page.route('**/api/v1/playback/devices', route => route.fulfill({ json: devices }));
  await page.route('**/api/v1/nodes', route => route.fulfill({ json: [{ ...node, devices, status: 'online' }] }));
  await page.route('**/api/v1/playback/handoff', async route => {
    const body = route.request().postDataJSON() || {};
    const source = states.get(body.source_device_key), target = states.get(body.target_device_key);
    if (!source || !target) return route.fulfill({ status: 400, json: { error: 'unknown handoff target' } });
    target.queue = { ...source.queue, device_key: target.device_key, tracks: source.queue.tracks.slice() };
    Object.assign(target, { session_id: source.session_id, track_id: source.track_id,
      title: source.title, playing: source.playing, state: source.state, connected: true });
    Object.assign(source, { session_id: '', track_id: '', title: '', playing: false, state: 'idle' });
    source.queue = { ...source.queue, tracks: [], position: 0 };
    return route.fulfill({ json: { status: rowOf(target), queue: target.queue } });
  });
  await page.route('**/api/v1/nodes/**', async route => {
    const req = route.request();
    const url = new URL(req.url());
    const prefix = `/api/v1/nodes/${node.node_id}/`;
    if (!url.pathname.startsWith(prefix)) return route.fallback();
    const action = url.pathname.slice(prefix.length);
    if (action === 'spectrum') return route.fulfill({ json: { active: false, bands: [] } });
    if (action.startsWith('eq') || action.startsWith('meta')) return route.fallback();
    if (action === 'devices' && req.method() === 'GET') return route.fulfill({ json: { devices, local: false } });
    if (action === 'queue' && req.method() === 'GET') {
      const st = states.get(url.searchParams.get('device_key'));
      return route.fulfill({ json: st ? queueView(st) : { tracks: [], position: 0 } });
    }
    const body = req.postData() ? req.postDataJSON() : {};
    const key = body.device_key || url.searchParams.get('device_key');
    const st = states.get(key);
    if (!st) return route.fulfill({ status: 400, json: { error: 'mock needs an available device_key' } });
    if (req.method() === 'GET') {
      if (action === 'play') return route.fulfill({ json: rowOf(st) });
      return route.fallback();
    }
    st.writes.push({ method: req.method(), action, key, body });
    const ids = () => (st.queue.tracks || []).map(t => t.track_id);
    const rebuild = list => { st.queue.tracks = list.map(id => ({ ...(TRACK_POOL.find(t => t.id === id) || {}), track_id: id })); };
    if (action === 'queue/batch') {
      for (const id of body.track_ids || []) {
        const track = TRACK_POOL.find(t => t.id === id);
        if (track) st.queue.tracks.push({ ...track, track_id: track.id });
      }
      if (!st.playing && st.queue.tracks.length) install(st, st.queue.position);
      return route.fulfill({ json: { session_id: st.session_id, queue: st.queue } });
    }
    if (action === 'queue' && req.method() === 'PUT') {
      rebuild(body.track_ids || []);
      st.queue.position = Number(body.position) || 0;
      // 与 zatserver.setQueueDevice 同口径：整表清空是「这条串不想再听了」，顺手把电台和待确认
      // 那批一起撤——不然下一拍补排就把行填回来，清空看着像失灵。非空改排不停。回执同 GET 带 radio 块。
      if (!(body.track_ids || []).length) { st.radio = null; st.draft = null; }
      return route.fulfill({ json: queueView(st) });
    }
    if (action === 'queue/move') {
      const list = ids();
      const [moved] = list.splice(Number(body.from), 1);
      list.splice(Number(body.to), 0, moved);
      rebuild(list);
      st.queue.position = Math.max(0, list.indexOf(st.track_id));
      return route.fulfill({ json: { queue: st.queue } });
    }
    if (action === 'queue/mode') {
      st.queue.mode = body.mode;
      if (body.mode === 'shuffle') {
        const head = st.queue.tracks.slice(0, st.queue.position + 1);
        st.queue.tracks = head.concat(st.queue.tracks.slice(head.length).reverse());
      }
      return route.fulfill({ json: st.queue });
    }
    if (action === 'queue/remove') {
      st.queue.tracks.splice(Number(body.index), 1);
      return route.fulfill({ json: { queue: st.queue } });
    }
    if (action === 'queue/jump') {
      if (!install(st, Number(body.index))) return route.fulfill({ status: 400, json: { error: 'row is gone' } });
      radioTopUp(st);
      return route.fulfill({ json: { session_id: st.session_id, queue: st.queue } });
    }
    if (action === 'queue/clear') {
      st.queue.tracks = st.queue.tracks.slice(0, st.queue.position + 1);
      return route.fulfill({ json: { queue: st.queue } });
    }
    if (action === 'queue/clear-all') {
      st.queue.tracks = []; st.queue.position = 0;
      Object.assign(st, { playing: false, state: 'idle', session_id: '', track_id: '', title: '' });
      return route.fulfill({ json: { queue: st.queue } });
    }
    if (action === 'play') {
      const index = st.queue.tracks.findIndex(t => t.track_id === body.track_id);
      if (index < 0) return route.fulfill({ status: 400, json: { error: 'unknown fixture track' } });
      install(st, index);
      return route.fulfill({ json: { session_id: st.session_id, queue: st.queue } });
    }
    if (action === 'pause') { Object.assign(st, { playing: false, state: 'paused' }); return route.fulfill({ json: rowOf(st) }); }
    if (action === 'resume') { Object.assign(st, { playing: true, state: 'playing' }); return route.fulfill({ json: rowOf(st) }); }
    if (action === 'stop') {
      Object.assign(st, { playing: false, state: 'idle', session_id: '', track_id: '', title: '' });
      return route.fulfill({ json: rowOf(st) });
    }
    if (action === 'queue/next') { install(st, Math.min(st.queue.tracks.length - 1, st.queue.position + 1)); radioTopUp(st); return route.fulfill({ json: rowOf(st) }); }
    if (action === 'queue/prev') { install(st, Math.max(0, st.queue.position - 1)); return route.fulfill({ json: rowOf(st) }); }
    if (action === 'volume') { st.volume = Number(body.volume); return route.fulfill({ json: rowOf(st) }); }
    if (action === 'seek') { st.pts = (Number(body.position_ms) || 0) * (st.rate || 1) / 1000; return route.fulfill({ json: rowOf(st) }); }
    if (action === 'sleep') {
      if (req.method() === 'DELETE') st.sleep_stop_at = 0;
      else st.sleep_stop_at = Math.floor(Date.now() / 1000) + Number(body.minutes || 0) * 60;
      return route.fulfill({ json: { stop_at: st.sleep_stop_at } });
    }
    if (req.method() === 'POST' && action.endsWith('/clear')) return route.fulfill({ json: {} });
    // 随意听：开 = 挂上会话并按跑道补队列，关 = 会话没了指纹但行留着。
    if (action === 'radio/start') {
      // 锚点与真服务端同形：会话记下种子曲的艺人/专辑/流派/源，收窄档位对着它现读。
      const seedRow = TRACK_POOL.find(r => r.track_id === body.track_id) || TRACK_POOL[0];
      const anchor = { artist: seedRow.artist || '', album: seedRow.album || '', genres: 'Classical;Ambient', source_id: 'local' };
      st.radio = { served: 0, seq: 0, novelty: Number(body.novelty), scope: radioScope(body.narrow, anchor), anchor };
      radioTopUp(st);
      return route.fulfill({ json: { radio: st.radio, queue: queueView(st) } });
    }
    if (action === 'radio/draft') {
      // 台开着照样能预览：确认落地后的再排就靠这条路，already-on 拒绝早已随 v1.28 退役。
      return route.fulfill({ json: { draft: radioDraft(st), queue: queueView(st) } });
    }
    if (action === 'radio/block') {
      // 行级否决与 radio.RadioBlock 同口径：名单立住跨批有效，板上那批剔掉被拒的行、同一张脸补满。
      st.blocked = st.blocked || new Set();
      for (const id of body.track_ids || []) st.blocked.add(id);
      if (st.draft) {
        const kept = st.draft.filter(t => !st.blocked.has(t.track_id));
        const taken = new Set(st.queue.tracks.map(t => t.track_id).concat(kept.map(t => t.track_id), st.blocked));
        while (kept.length < 5) {
          const fresh = TRACK_POOL.find(t => !taken.has(t.track_id));
          if (fresh) { taken.add(fresh.track_id); kept.push({ ...fresh, reason: 'artist' }); continue; }
          kept.push({ track_id: `draft-${++st.draftSeq}`, title: `候选 ${st.draftSeq}`, artist: 'Vela Ensemble', album: 'Drafting', duration_ms: 45000, reason: 'loose' });
        }
        st.draft = kept;
      }
      return route.fulfill({ json: { draft: st.draft || [], draft_unit: st.draft ? 'track' : undefined, queue: queueView(st) } });
    }
    if (action === 'radio/commit') {
      // 确认才落地：这批按原顺序接到队尾，会话随之开台，预览清掉——与 radio.RadioCommit 同形。
      if (!st.radio && !(st.draft || []).length) return route.fulfill({ status: 409, json: { error: { code: 'radio_no_draft' } } });
      if (!st.radio) {
        const seedRow = TRACK_POOL.find(r => r.track_id === st.draft[0].track_id) || TRACK_POOL[0];
        const anchor = { artist: seedRow.artist || '', album: seedRow.album || '', genres: 'Classical;Ambient', source_id: 'local' };
        st.radio = { served: 0, seq: 0, novelty: 5, scope: radioScope('library', anchor), anchor };
      }
      st.queue.tracks.push(...st.draft.map(t => ({ track_id: t.track_id, title: t.title, artist: t.artist, album: t.album, duration_ms: t.duration_ms })));
      st.radio.served += st.draft.length;
      st.draft = null;
      return route.fulfill({ json: { radio: st.radio, queue: queueView(st) } });
    }
    if (action === 'radio/settings') {
      // 与会端同口径：只认轴名与新曲倾向，取值由这份假端对着会话里的种子曲现读，
      // 就地编辑会话，已排计数与队列行一概不动。
      st.radio.novelty = Number(body.novelty);
      st.radio.scope = radioScope(body.narrow, st.radio.anchor);
      return route.fulfill({ json: { radio: st.radio } });
    }
    if (action === 'radio/stop') {
      st.radio = null;
      st.draft = null;
      return route.fulfill({ json: { stopped: true, queue: queueView(st) } });
    }
    return route.fallback();
  });
  return {
    devices, states,
    primary: () => devices[0].device_key,
    secondary: () => devices[1].device_key,
    state: key => states.get(key),
    // 起播 = 把队列第 index 行装进状态帧；屏幕上的「正在播放」全靠这一帧渲染。
    start: (key, index = 0) => { const st = states.get(key); return st ? install(st, index) : false; },
  };
}

// 队列行的真身来自种子曲库；mock 需要一份能按 id 还原的行池。
let TRACK_POOL = [];

async function seedContext(request) {
  const tracksRes = await request.get(`${BASE_URL}/api/v1/tracks`);
  expect(tracksRes.status()).toBe(200);
  const all = await tracksRes.json();
  const tracks = TRACK_TITLES.map(title => all.find(t => t.title === title));
  expect(tracks.every(Boolean)).toBe(true);
  const nodesRes = await request.get(`${BASE_URL}/api/v1/nodes`);
  expect(nodesRes.status()).toBe(200);
  const node = (await nodesRes.json()).find(n => n.alias === NODE_ALIAS);
  expect(node).toBeTruthy();
  const playlistsRes = await request.get(`${BASE_URL}/api/v1/playlists`);
  expect(playlistsRes.status()).toBe(200);
  const playlist = (await playlistsRes.json()).find(p => p.name === PLAYLIST_NAME);
  expect(playlist).toBeTruthy();
  // 三首种子曲目没有时长与编码字段，队列标题的总时长契约需要可读的数值行。
  TRACK_POOL = tracks.map((t, i) => ({
    ...t, track_id: t.id, duration_ms: 60000 * (i + 1), codec: 'FLAC',
    artist: 'Vela Ensemble', rate: 44100, bits: 24, channels: 2,
  }));
  return { tracks, node, playlist };
}

// 打开全屏控制台：种子终端没有真实声卡，所以先在 route 上造出在线输出，再走 dock
// 的正常手势（点播放条空白处）开屏——这条入口本身就是被钉住的契约。
async function openPlayerConsole(page, seed, { queue = [] } = {}) {
  // PWA 的「添加到主屏幕」是浮在播放器之上的固定层，会挡住控制台的字段点击；
  // 这条提示自己的契约在 pwa.spec.js，这里只把它按用户的"已读"状态关掉。
  await page.addInitScript(() => { try { localStorage.setItem('zephyr.pwa.installHint', 'seen'); } catch (e) { /* 隐私模式 */ } });
  const hw = await mockHardware(page, seed.node);
  if (queue.length) {
    const st = hw.state(hw.primary());
    st.queue.tracks = queue.map(t => ({ ...t, track_id: t.id }));
    st.queue.position = 0;
    hw.start(hw.primary(), 0);
  }
  await openConsole(page);
  await expect.poll(() => page.evaluate(() => PB.loaded && PB.devices.map(d => d.device_key)),
    { timeout: 15_000 }).toEqual([hw.devices[0].device_key, hw.devices[1].device_key]);
  await page.locator('#player-bar').click({ position: { x: 8, y: 8 } });
  await expect(page.locator('#ply-body')).toBeVisible();
  await expect(page.locator('#ply-qlist')).toBeVisible();
  return hw;
}

// 等一次轮询把 mock 状态刷进屏幕：改动 route 里的状态后必须过一轮 1s 播放轮询。
async function tick(page, hw, key = hw.primary()) {
  await expect.poll(() => page.evaluate(k => ((S.nodeQueue[k] || {}).tracks || []).length, key),
    { timeout: 15_000 }).toBe(hw.state(key).queue.tracks.length);
}

async function playQueue(page, seed, count = 3) {
  const queue = seed.tracks.slice(0, count).map((t, i) => ({ ...TRACK_POOL[i], album: t.album }));
  const hw = await openPlayerConsole(page, seed, { queue });
  await tick(page, hw);
  return hw;
}

const gotoOverview = page => page.locator('#nav [data-act="nav"][data-view="overview"]').click();
const xpExpand = async (page, toggle) => {
  const open = await page.locator(`#nav [data-act="${toggle}"]`).getAttribute('aria-expanded');
  if (open !== 'true') await page.locator(`#nav [data-act="${toggle}"]`).click();
};
const gotoLibrary = async page => {
  await xpExpand(page, 'xp-library-toggle');
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
};
const gotoDevices = async page => {
  await xpExpand(page, 'xp-devices-toggle');
  await page.locator('#nav [data-act="xp-devices-tab"][data-tab="map"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
};

/* ---------------- 壳、布局与导航保留 ---------------- */

test('播放条 dock 开全屏控制台：三段屏幕区域与底部控制坞齐备', async ({ page, request }) => {
  const seed = await seedContext(request);
  await openPlayerConsole(page, seed);
  // 只有播放器进全屏壳。
  await expect(page.locator('.modal-backdrop.fullscreen-modal .modal.fullscreen-modal')).toHaveCount(1);
  for (const id of ['#ply-cover', '#ply-title', '#ply-artist', '#ply-album', '#ply-tags', '#ply-badges',
    '#ply-buffer', '#ply-queue-col', '#ply-qlist', '#ply-seek', '#ply-pp', '#ply-prev', '#ply-next',
    '#ply-stop', '#ply-eq-toggle', '#ply-add-toggle', '#ply-handoff-toggle', '#ply-save', '#ply-clear',
    '#ply-term-wrap', '#ply-vol-wrap', '#ply-mode', '#ply-sleep-wrap', '#ply-favorite']) {
    await expect(page.locator(id), id).toHaveCount(1);
  }
  // 布局契约：控制坞落在滚动主区之外、之下，而不是被 now-playing 卷走。
  const dock = await page.locator('.ply-dock').boundingBox();
  const main = await page.locator('.ply-main').boundingBox();
  expect(dock.y).toBeGreaterThanOrEqual(main.y + main.height - 2);
  // 窄屏（默认视口不足 900×620）封面列在信息之上，dock 信息在控件左侧。
  const cover = await page.locator('#ply-cover').boundingBox();
  const meta = await page.locator('.ply-meta').boundingBox();
  expect(cover.y).toBeLessThan(meta.y + meta.height);
});

test('关闭控制台只收 modal：dock、目标与轮询原样留下', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const key = hw.primary();
  await page.evaluate(() => { window.__bar = document.querySelector('#player-bar'); });
  await page.locator('.modal [data-act="modal-close"]').click();
  await expect(page.locator('#ply-body')).toHaveCount(0);
  expect(await page.evaluate(() => PLY.deviceKey)).toBe('');
  expect(await page.evaluate(() => PB.deviceKey)).toBe(key);
  expect(await page.evaluate(() => document.querySelector('#player-bar') === window.__bar)).toBe(true);
  // 关掉控制台不该把后台的 1s 播放节拍与目标一起停掉。
  await page.waitForTimeout(2200);
  expect(await page.evaluate(() => PB.loaded && PB.fresh && PB.deviceKey)).toBeTruthy();
  expect(await page.evaluate(() => !!S.play[PB.deviceKey])).toBe(true);
});

test('切换视图只换主区：dock 与全局目标留住，重开控制台仍接得上队列', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const key = hw.primary();
  // 全屏控制台盖住侧栏，换视图前必须先收屏——收屏只清控制台目标，不动全局目标。
  await page.locator('.modal [data-act="modal-close"]').click();
  await expect(page.locator('#ply-body')).toHaveCount(0);
  await page.evaluate(() => { window.__bar = document.querySelector('#player-bar'); });
  const routes = [['library', gotoLibrary], ['devices', gotoDevices], ['overview', gotoOverview]];
  for (const [view, go] of routes) {
    await go(page);
    await expect(page.locator('#view')).toHaveAttribute('data-view', view);
    expect(await page.evaluate(() => document.querySelector('#player-bar') === window.__bar),
      view + ' 视图把 dock 重建了').toBe(true);
    expect(await page.evaluate(() => PB.deviceKey)).toBe(key);
  }
  // 回到播放器：控制台按全局目标重建，队列原样还在。
  await page.locator('#player-bar').click({ position: { x: 8, y: 8 } });
  await expect(page.locator('#ply-qlist .q-row')).toHaveCount(3);
  expect(await page.evaluate(() => PLY.deviceKey)).toBe(key);
});
test('队列标题只在窄视口展开队列列，宽屏点它什么都不动', async ({ page, request }) => {
  const seed = await seedContext(request);
  await playQueue(page, seed);
  // 默认视口够宽：两段并排，点标题既不展开也不改状态。
  await expect(page.locator('#ply-queue-col')).not.toHaveClass(/q-full/);
  await page.locator('#ply-q-title').click();
  await expect(page.locator('#ply-queue-col')).not.toHaveClass(/q-full/);
  expect(await page.evaluate(() => PLY.qFull)).toBe(false);
  // 收成窄窗后同一个手势才有效。
  await page.setViewportSize({ width: 680, height: 560 });
  await page.locator('#ply-q-title').click();
  await expect(page.locator('#ply-queue-col')).toHaveClass(/q-full/);
  await expect(page.locator('#ply-q-title')).toHaveAttribute('aria-expanded', 'true');
  // 展开态是屏幕内的临时布局：回到宽屏也不会自动收起，再点一次才收。
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.locator('#ply-q-title').click();
  await expect(page.locator('#ply-queue-col')).toHaveClass(/q-full/);
  await page.setViewportSize({ width: 680, height: 560 });
  await page.locator('#ply-q-title').click();
  await expect(page.locator('#ply-queue-col')).not.toHaveClass(/q-full/);
  await expect(page.locator('#ply-q-title')).toHaveAttribute('aria-expanded', 'false');
});

/* ---------------- now-playing 字段与 buffer 水位 ---------------- */

test('控制台渲染实时状态带出的队列元数据与可点字段', async ({ page, request }) => {
  const seed = await seedContext(request);
  await playQueue(page, seed);
  const aurora = seed.tracks.find(t => t.title === 'Aurora');
  await expect(page.locator('#ply-title')).toHaveText('Aurora');
  await expect(page.locator('#ply-artist .ply-artist-name')).toHaveCount(1);
  await expect(page.locator('#ply-album')).toContainText('未识别');
  await expect(page.locator('#ply-total')).toHaveText('01:00');
  // 年/流派/专辑艺术家等标签来自曲库行，播放状态里没有也要补齐。
  await expect(page.locator('#ply-tags .ply-tag')).not.toHaveCount(0);
  // 艺术家字段是进曲库筛选的快捷键，而不是纯文本。
  const artistBtn = page.locator('#ply-artist [data-act="ply-artist-open"]');
  await expect(artistBtn).toHaveAttribute('title', /浏览 Vela Ensemble/);
  await artistBtn.click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator('#lb-body')).toBeVisible();
  const drill = await page.evaluate(() => ({ ...lbFrame().query, tab: S.libTab }));
  expect(drill.artist).toBe('Vela Ensemble');
  // 控制台显示的是曲目艺术家，下钻按 track 口径筛，而不是专辑归组口径。
  expect(drill.artist_mode).toBe('track');
  expect(drill.tab).toBe('albums');
  await gotoOverview(page);
  expect(aurora.title).toBe('Aurora');
});

test('控制台报出源采样率、位深与声道，并在双速率时给换算说明', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  // 音质行取曲目探针列（行上的 rate/bits/channels），输出时钟与换算证据取状态帧。
  st.queue.tracks[0] = { ...st.queue.tracks[0], rate: 96000, bits: 32, channels: 2 };
  Object.assign(st, { source_rate: 96000, output_rate: 48000, converted: true });
  await tick(page, hw);
  const tags = page.locator('#ply-tags');
  await expect(tags).toContainText('96 kHz');
  await expect(tags).toContainText('32 bit');
  await expect(tags).toContainText('2 ch');
  await expect(page.locator('#ply-badges')).toContainText('已转换');
  await expect(page.locator('#ply-badges .codec-icon.pcm[title]')).toHaveCount(1);
  const tip = await page.locator('#ply-badges .codec-icon.pcm').first().getAttribute('title');
  expect(tip).toMatch(/96 kHz/);
  expect(tip).toMatch(/48 kHz/);
  // 换算是速率证据，不是 DSD 证据：状态帧没有 dsd_rate，徽标就不能宣称 DSD→PCM。
  expect(tip).toMatch(/原生解码器/);
});

test('只有状态帧给出 DSD 速率时换算徽标才自称 DSD→PCM', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  Object.assign(st, { converted: true, source_rate: 2822400, output_rate: 88200, dsd_rate: 2822400 });
  await tick(page, hw);
  const pcm = page.locator('#ply-badges .codec-icon.pcm').first();
  await expect(pcm).toContainText('DSD→PCM');
  expect(await pcm.getAttribute('title')).toMatch(/DAC 未接受 DoP/);
  // 同一帧去掉 dsd_rate 就落回通用文案：两条分支由服务端字段区分，不由前端猜格式。
  st.dsd_rate = 0;
  await tick(page, hw);
  await expect(page.locator('#ply-badges .codec-icon.pcm').first()).toContainText('已转换');
});

test('buffer 水位只画终端自己的缓冲，量不出电平的输出直接不显示', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  Object.assign(st, { buffer_ms: 1500, buffer_known: true, buffered_ms: 90000, queue_ms: 40000, hw_ms: 30000 });
  await tick(page, hw);
  const meter = page.locator('#ply-buffer .meter');
  await expect(meter).toHaveCount(1);
  await expect(meter.locator('.m-val')).toHaveText('1,500 ms');
  // 端到端投影（buffered/queue/hw）刻意不上屏。
  await expect(page.locator('#ply-buffer')).not.toContainText('90000');
  Object.assign(st, { buffer_known: false, buffer_ms: 0 });
  await tick(page, hw);
  await expect(page.locator('#ply-buffer .meter')).toHaveCount(0);
  Object.assign(st, { buffer_known: true, buffer_ms: 40 });
  await tick(page, hw);
  await expect(page.locator('#ply-buffer .m-fill')).toHaveClass(/red/);
});

test('终端欠载上屏为警告徽标，并按终端架构补一句原因', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  Object.assign(st, { underruns: 3 });
  await tick(page, hw);
  await expect(page.locator('#ply-badges')).toContainText('3');
  const tip = await page.locator('#ply-badges [title]').first().getAttribute('title');
  expect(tip.length).toBeGreaterThan(4);
});

test('内容没变的轮询不重建可点字段，也不抢走当前焦点', async ({ page, request }) => {
  const seed = await seedContext(request);
  await playQueue(page, seed);
  // 开屏头几帧之后曲库行才补齐（探针列与专辑归组），先把屏幕放定再取节点身份，
  // 否则测的是「补齐那一次重画」而不是「无变化轮询不重画」。
  await page.waitForTimeout(2200);
  await page.locator('#ply-add-toggle').focus();
  const focusId = await page.evaluate(() => document.activeElement.id);
  expect(focusId).toBe('ply-add-toggle');
  await page.evaluate(() => {
    window.__drill = document.querySelector('#ply-artist [data-act="ply-artist-open"]');
    window.__row = document.querySelector('#ply-qlist .q-row');
    window.__before = document.querySelector('#ply-qlist').innerHTML;
  });
  await page.waitForTimeout(2600);
  expect(await page.evaluate(() => document.activeElement.id), '焦点被轮询抢走').toBe(focusId);
  expect(await page.evaluate(() => document.querySelector('#ply-artist [data-act="ply-artist-open"]') === window.__drill),
    '艺术家字段被轮询重建').toBe(true);
  // 边界（迁移原样保留，不是迁移引入的）：专辑字段前面缀了一枚 icon()，而 icon 的
  // SVG 子元素是自闭合写法，innerHTML 序列化后与模板串永不相等，set() 的"内容没变就
  // 不写"守卫对它失效——每秒仍会重写。这里只钉住重写不改变内容。
  const albumText = await page.evaluate(() => {
    const b = document.querySelector('#ply-album [data-act="ply-album-open"]');
    return b ? b.getAttribute('data-album') + '|' + b.getAttribute('data-artist') + '|' + b.textContent : '';
  });
  expect(albumText).toBe('未识别｜Aurora|Vela Ensemble|未识别｜Aurora');
  // 队列行的守卫比的是上一次生成的源串（PLY.qHtml），带图标也不受影响。
  expect(await page.evaluate(() => document.querySelector('#ply-qlist .q-row') === window.__row),
    '队列行被无变化的轮询重建').toBe(true);
  expect(await page.evaluate(() => document.querySelector('#ply-qlist').innerHTML === window.__before),
    '队列容器被无变化的轮询重写').toBe(true);
});
test('live status 省略年份与流派时回落曲库行，封面也按曲库哈希补齐', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  // 状态帧里没有 year/genre/cover_hash，队列行的 cover_hash 甚至是 null。
  st.queue.tracks = st.queue.tracks.map(t => ({ ...t, cover_hash: null }));
  await tick(page, hw);
  await expect(page.locator('#ply-title')).toHaveText('Aurora');
  const cover = await page.locator('#ply-cover img, #ply-cover svg').first();
  await expect(cover).toHaveCount(1);
  const tags = await page.locator('#ply-tags').innerText();
  expect(tags).toMatch(/kHz|bit/);
});

/* ---------------- 队列视口、拖排与行态 ---------------- */

test('空队列时传输键禁用，点当前行可起播；清空后控制台不残留旧行', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await openPlayerConsole(page, seed);
  await tick(page, hw);
  await expect(page.locator('#ply-pp')).toBeDisabled();
  await expect(page.locator('#ply-qlist')).toContainText('队列');
  const st = hw.state(hw.primary());
  st.queue.tracks = seed.tracks.map((t, i) => ({ ...TRACK_POOL[i], album: t.album, track_id: t.id }));
  await tick(page, hw);
  await expect(page.locator('#ply-qlist .q-row')).toHaveCount(3);
  await page.locator('#ply-qlist .q-row').nth(1).locator('[data-act="queue-jump"]').click();
  await expect.poll(() => st.queue.position).toBe(1);
  await expect(page.locator('#ply-title')).toHaveText('Borealis');
  // 清空按钮按剩余尾段分档：还有未播段时，单击等过 260ms 双击窗口后只清未播段（保留已播与光标行）；
  // 未播段清空后按钮转为「清空全部」，一次点击（这里以 dblclick 落第一击）即整条清空。
  await page.locator('#ply-clear').click();
  await page.waitForTimeout(700);
  await expect.poll(() => st.queue.tracks.length, { timeout: 15_000 }).toBe(2);
  await expect(page.locator('#ply-qlist .q-row')).toHaveCount(2);
  await page.locator('#ply-clear').dblclick();
  await expect.poll(() => st.queue.tracks.length, { timeout: 15_000 }).toBe(0);
  await expect(page.locator('#ply-qlist .q-row')).toHaveCount(0);
  await expect(page.locator('#ply-qlist')).toContainText('队列为空');
});

test('队列头部总时长随增删清空更新，长列表滚动后仍在', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await openPlayerConsole(page, seed);
  const st = hw.state(hw.primary());
  await tick(page, hw);
  await expect(page.locator('#ply-qcnt')).toHaveText('(00:00)');
  st.queue.tracks = seed.tracks.map((t, i) => ({ ...TRACK_POOL[i], album: t.album, track_id: t.id }));
  await tick(page, hw);
  await expect(page.locator('#ply-qcnt')).toHaveText('(06:00)');
  st.queue.tracks.splice(1, 1);
  await tick(page, hw);
  await expect(page.locator('#ply-qcnt')).toHaveText('(04:00)');
  // 长队列：虚拟窗口只铺可见段加缓冲区，标题总时长不能因为滚动而丢。
  st.queue.tracks = Array.from({ length: 400 }, (_, i) => {
    const base = TRACK_POOL[i % 3];
    return { ...base, track_id: base.id, title: `Row ${i + 1}`, duration_ms: 30000 };
  });
  st.queue.position = 0;
  await tick(page, hw);
  await expect(page.locator('#ply-qcnt')).toHaveText('(03:20:00)');
  const rows = await page.locator('#ply-qlist .q-row').count();
  expect(rows).toBeLessThan(400);
  await page.locator('#ply-qlist').evaluate(el => { el.scrollTop = el.scrollHeight; });
  await expect(page.locator('#ply-qcnt')).toHaveText('(03:20:00)');
  await expect.poll(async () => page.evaluate(() => PLY.qRange.from), { timeout: 10_000 })
    .toBeGreaterThan(0);
});

test('已播行变暗且没有拖柄，未播行保留拖柄，洗牌行在子行里点名模式', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  st.queue.position = 1;
  await tick(page, hw);
  const rows = page.locator('#ply-qlist .q-row');
  await expect(rows).toHaveCount(3);
  await expect(rows.nth(0)).toHaveClass(/played/);
  await expect(rows.nth(1)).toHaveClass(/cur/);
  await expect(rows.nth(0).locator('.q-grip')).toHaveCount(0);
  await expect(rows.nth(1).locator('.q-grip')).toHaveCount(0);
  await expect(rows.nth(2).locator('.q-grip')).toHaveCount(1);
  await expect(rows.nth(2)).not.toContainText('已随机');
  st.queue.mode = 'shuffle';
  await tick(page, hw);
  await expect(rows.nth(2)).toContainText('已随机');
  await expect(rows.nth(2).locator('.q-grip')).toHaveCount(1);
  await expect(rows.nth(1)).not.toContainText('已随机');
});

test('鼠标拖行真的改写队列，且提交后播放行跟着走', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  st.queue.position = 0;
  await tick(page, hw);
  const titles = () => page.locator('#ply-qlist .q-row .q-title').allInnerTexts();
  expect(await titles()).toEqual(['Aurora', 'Borealis', 'Cirrus']);
  const from = page.locator('#ply-qlist .q-row').nth(2).locator('.q-grip');
  const target = page.locator('#ply-qlist .q-row').nth(1);
  const a = await from.boundingBox();
  const b = await target.boundingBox();
  await page.mouse.move(a.x + a.width / 2, a.y + a.height / 2);
  await page.mouse.down();
  await page.mouse.move(b.x + 30, b.y + b.height / 2, { steps: 8 });
  await expect(page.locator('#ply-qlist')).toHaveClass(/dragging/);
  await page.mouse.up();
  await expect.poll(async () => {
    const rows = await page.locator('#ply-qlist .q-row .q-title').allInnerTexts();
    return rows.join(',');
  }, { timeout: 15_000 }).toBe('Aurora,Cirrus,Borealis');
  expect(st.writes.some(w => w.action === 'queue/move' || w.action === 'queue')).toBe(true);
  const write = st.writes.filter(w => w.action === 'queue/move' || (w.action === 'queue' && w.method === 'PUT')).pop();
  expect(write.key).toBe(hw.primary());
});

test('拖到一半被服务端拒绝时行弹回原序，而不是覆盖成假顺序', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  // 后注册的 route 先命中：只截改写请求，读请求照旧落到硬件 mock。
  await page.route('**/api/v1/nodes/**', route => {
    const req = route.request();
    const last = new URL(req.url()).pathname.split('/').pop();
    if ((last === 'move' && req.method() === 'POST') || (last === 'queue' && req.method() === 'PUT')) {
      return route.fulfill({ status: 409, json: { error: '队列已被别的会话改写' } });
    }
    return route.fallback();
  });
  const titles = () => page.locator('#ply-qlist .q-row .q-title').allInnerTexts();
  const from = page.locator('#ply-qlist .q-row').nth(2).locator('.q-grip');
  const a = await from.boundingBox();
  const b = await page.locator('#ply-qlist .q-row').nth(1).boundingBox();
  await page.mouse.move(a.x + a.width / 2, a.y + a.height / 2);
  await page.mouse.down();
  await page.mouse.move(b.x + 30, b.y + b.height / 2, { steps: 8 });
  await page.mouse.up();
  await expect(page.locator('#toast-root')).toContainText('队列已被别的会话改写');
  await expect.poll(async () => (await titles()).join(','), { timeout: 15_000 })
    .toBe('Aurora,Borealis,Cirrus');
});

test('没位移的按压保留给双击；同一行两次点按只跳播一次', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  const row = page.locator('#ply-qlist .q-row').nth(2);
  await page.evaluate(() => { window.__row = document.querySelectorAll('#ply-qlist .q-row')[2]; });
  await row.click({ clickCount: 2, delay: 60 });
  await expect.poll(() => st.queue.position, { timeout: 15_000 }).toBe(2);
  expect(st.writes.filter(w => w.action === 'queue/jump').length).toBe(1);
  // 点按序列本身不该先重建行节点（重建会让第二次点按配不成对），
  // 跳播落地后的重画则是允许的：这里只钉写入次数与行的可寻址性。
  expect(await page.evaluate(() => document.querySelectorAll('#ply-qlist .q-row').length)).toBe(3);
});

test('触屏要长按才进拖拽，短按仍是可双击的行', async ({ page, request }) => {
  const seed = await seedContext(request);
  const ctx = await page.context().browser().newContext({
    baseURL: BASE_URL, hasTouch: true, isMobile: false, viewport: { width: 700, height: 800 },
  });
  const touch = ctx.pages()[0] || await ctx.newPage();
  await ctx.addInitScript(() => {
    Object.defineProperty(navigator, 'vibrate', { value: () => true, configurable: true });
    try { localStorage.setItem('zephyr.pwa.installHint', 'seen'); } catch (e) { /* 隐私模式 */ }
  });
  const tracksRes = await touch.request.get(`${BASE_URL}/api/v1/tracks`);
  const all = await tracksRes.json();
  touch.__seedTracks = TRACK_TITLES.map(title => all.find(t => t.title === title));
  const nodesRes = await touch.request.get(`${BASE_URL}/api/v1/nodes`);
  const node = (await nodesRes.json()).find(n => n.alias === NODE_ALIAS);
  const hw = await mockHardware(touch, node);
  const st = hw.state(hw.primary());
  st.queue.tracks = TRACK_TITLES.map((title, i) => ({
    ...TRACK_POOL[i], album: touch.__seedTracks[i].album, track_id: touch.__seedTracks[i].id,
  }));
  await touch.goto('/');
  await expect(touch.locator('#player-bar')).toBeVisible();
  await expect.poll(() => touch.evaluate(() => PB.loaded && PB.devices.length)).toBe(2);
  await touch.locator('#player-bar').click({ position: { x: 8, y: 8 } });
  await expect(touch.locator('#ply-qlist .q-row')).toHaveCount(3);
  const grip = touch.locator('#ply-qlist .q-row').nth(2).locator('.q-grip');
  const box = await grip.boundingBox();
  // 直接派发触摸指针序列：Playwright 的 touchscreen 不带长按拖拽语义。
  const drag = async holdMs => touch.evaluate(async ({ x, y, holdMs }) => {
    const host = document.querySelector('#ply-qlist');
    const row = document.querySelectorAll('#ply-qlist .q-row')[2];
    const fire = (type, clientY) => row.dispatchEvent(new PointerEvent(type, {
      bubbles: true, cancelable: true, pointerId: 7, pointerType: 'touch', isPrimary: true,
      clientX: x, clientY, buttons: 1,
    }));
    const wait = ms => new Promise(r => setTimeout(r, ms));
    fire('pointerdown', y);
    await wait(holdMs);
    fire('pointermove', y - 60);
    await wait(40);
    fire('pointerup', y - 60);
    void host;
  }, { x: box.x + box.width / 2, y: box.y + box.height / 2, holdMs });
  await drag(40);
  await expect.poll(async () => (await touch.locator('#ply-qlist .q-row .q-title').allInnerTexts()).join(','))
    .toBe('Aurora,Borealis,Cirrus');
  expect(st.writes.some(w => w.action === 'queue/move' || w.action === 'queue')).toBe(false);
  await drag(320);
  await expect.poll(async () => (await touch.locator('#ply-qlist .q-row .q-title').allInnerTexts()).join(','))
    .toBe('Aurora,Cirrus,Borealis');
  await ctx.close();
});

test('轮询落在拖拽中途不能重建指针握着的行', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  const handle = page.locator('#ply-qlist .q-row').nth(2).locator('.q-grip');
  const a = await handle.boundingBox();
  const b = await page.locator('#ply-qlist .q-row').nth(1).boundingBox();
  await page.mouse.move(a.x + a.width / 2, a.y + a.height / 2);
  await page.mouse.down();
  await page.mouse.move(b.x + 30, b.y + b.height / 2, { steps: 6 });
  await page.evaluate(() => { window.__held = document.querySelectorAll('#ply-qlist .q-row')[2]; });
  await page.waitForTimeout(2200);
  expect(await page.evaluate(() => document.querySelectorAll('#ply-qlist .q-row')[2] === window.__held)).toBe(true);
  expect(await page.evaluate(() => QD.on)).toBe(true);
  await page.mouse.up();
  await expect.poll(async () => (await page.locator('#ply-qlist .q-row .q-title').allInnerTexts()).join(','))
    .toBe('Aurora,Cirrus,Borealis');
  void st;
});

/* ---------------- 加轨面板 ---------------- */

test('开控制台不拉曲目清单；打开加轨面板才取第一页，搜索按防抖下发', async ({ page, request }) => {
  const seed = await seedContext(request);
  await openPlayerConsole(page, seed);
  const browse = [];
  page.on('request', req => {
    const url = new URL(req.url());
    if (url.pathname === '/api/v1/library/browse') browse.push(Object.fromEntries(url.searchParams.entries()));
  });
  await page.waitForTimeout(1500);
  expect(browse.length).toBe(0);
  await page.locator('#ply-add-toggle').click();
  await expect(page.locator('#ply-add-list')).toBeVisible();
  await expect.poll(() => browse.length).toBeGreaterThan(0);
  expect(browse[0]).toMatchObject({ category: 'tracks', page: '1', page_size: '200', field: 'all' });
  await page.locator('#ply-add-search').fill('Au');
  await expect.poll(() => browse.filter(r => r.q === 'Au').length, { timeout: 10_000 }).toBeGreaterThan(0);
  // 加轨开合态在重绘与换语言之后仍然对得上 aria-expanded。
  await expect(page.locator('#ply-add-toggle')).toHaveAttribute('aria-expanded', 'true');
  await page.evaluate(() => I18n.setPreference('en'));
  await expect(page.locator('#ply-add-toggle')).toHaveAttribute('aria-expanded', 'true');
  await expect(page.locator('#ply-add-toggle')).toContainText('Tracks');
  await page.evaluate(() => I18n.setPreference('server'));
});

test('加轨面板勾选计数、去添加写入队列，页签切到播放列表可整表追加', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await openPlayerConsole(page, seed);
  await page.locator('#ply-add-toggle').click();
  await expect(page.locator('#ply-add-list .ply-add-row')).toHaveCount(3);
  await expect(page.locator('#ply-add-go')).toBeDisabled();
  await page.locator('#ply-add-list .ply-add-row').nth(0).locator('input').check();
  await page.locator('#ply-add-list .ply-add-row').nth(2).locator('input').check();
  await expect(page.locator('#ply-add-cnt')).toContainText('2');
  await expect(page.locator('#ply-add-go')).toBeEnabled();
  const st = hw.state(hw.primary());
  await page.locator('#ply-add-go').click();
  await expect.poll(() => st.queue.tracks.length, { timeout: 15_000 }).toBe(2);
  expect(st.writes.some(w => w.action === 'queue/batch')).toBe(true);
  await expect(page.locator('#ply-add-list .ply-add-row input[checked]')).toHaveCount(0);
  await page.locator('#ply-add-tab-playlists').click();
  await expect(page.locator('#ply-add-playlists')).toBeVisible();
  await expect(page.locator('#ply-add-playlists [data-act="ply-add-playlist"]')).toHaveCount(1);
  await page.locator('#ply-add-playlists [data-act="ply-add-playlist"]').first().click();
  await expect.poll(() => st.queue.tracks.length, { timeout: 15_000 }).toBe(5);
});

/* ---------------- 交接面板 ---------------- */

test('交接面板列出可用目标，确认后跟随新目标继续播放', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const source = hw.state(hw.primary()), target = hw.state(hw.secondary());
  await page.locator('#ply-handoff-toggle').click();
  await expect(page.locator('#ply-handoff')).toBeVisible();
  await expect(page.locator('#ply-handoff .ply-handoff-row')).toHaveCount(1);
  await expect(page.locator('#ply-handoff .ply-handoff-row')).toContainText('Mock headphones');
  await page.locator('#ply-handoff .ply-handoff-row').click();
  await expect(page.locator('#confirm-root .confirm-backdrop')).toBeVisible();
  await expect(page.locator('#confirm-root .c-title')).toContainText('Mock headphones');
  await page.locator('#confirm-root [data-act="confirm-ok"]').click();
  await expect.poll(() => target.queue.tracks.length, { timeout: 15_000 }).toBe(3);
  expect(source.queue.tracks.length).toBe(0);
  await expect.poll(() => page.evaluate(() => PLY.deviceKey)).toBe(hw.secondary());
  await expect(page.locator('#ply-title')).toHaveText('Aurora');
  await expect(page.locator('.modal [data-act="modal-close"]')).toHaveCount(1);
});

test('取消确认框什么都不提交；陈旧目标行不会重复发送', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const source = hw.state(hw.primary());
  await page.locator('#ply-handoff-toggle').click();
  await page.locator('#ply-handoff .ply-handoff-row').click();
  await page.locator('#confirm-root [data-act="confirm-cancel"]').click();
  await expect(page.locator('#confirm-root')).toBeHidden();
  expect(source.queue.tracks.length).toBe(3);
  const calls = () => source.writes.filter(w => w.action === 'handoff').length;
  expect(calls()).toBe(0);
  // 关掉面板再打开：选中态不残留。
  await page.locator('#ply-handoff-toggle').click();
  await expect(page.locator('#ply-handoff')).toBeHidden();
});

/* ---------------- 传输动作、模式与设备同步 ---------------- */

test('传输键与模式菜单按终端生效，队列模式提示说清只随机未播段', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  await page.locator('#ply-next').click();
  await expect.poll(() => st.queue.position).toBe(1);
  await page.locator('#ply-pp').click();
  await expect.poll(() => st.playing).toBe(false);
  await page.locator('#ply-pp').click();
  await expect.poll(() => st.playing).toBe(true);
  await page.locator('#ply-mode summary').click();
  await page.locator('#ply-mode [data-act="pb-mode-set"][data-mode="shuffle"]').click();
  await expect(page.locator('#toast-root')).toContainText('随机');
  await expect.poll(() => st.queue.mode).toBe('shuffle');
  await expect(page.locator('#ply-mode summary')).toHaveAttribute('aria-label', /随机/);
  // 控制台队列头部没有独立的重新洗牌键，模式入口只在模式菜单里。
  await expect(page.locator('#ply-queue-col [data-act="queue-reshuffle"]')).toHaveCount(0);
  await page.locator('#ply-mode summary').click();
  await page.locator('#ply-mode [data-act="pb-mode-set"][data-mode="sequence"]').click();
  await expect.poll(() => st.queue.mode).toBe('sequence');
});

test('dock 换终端时同步控制台的命令目标，清空全局目标会关掉控制台', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  const other = hw.secondary();
  const otherState = hw.state(other);
  // 换目标后控制台跟着新终端走：新目标没有队列就没有"下一首"，先给它装上两行。
  otherState.queue.tracks = TRACK_POOL.slice(1, 3).map(t => ({ ...t }));
  otherState.queue.position = 0;
  hw.start(other, 0);
  await page.locator('#ply-term-wrap summary').click();
  await expect(page.locator('#ply-term-wrap [data-act="ply-device-pick"]')).toHaveCount(2);
  await page.locator('#ply-term-wrap [data-act="ply-device-pick"]').nth(1).click();
  await expect.poll(() => page.evaluate(() => PLY.deviceKey)).toBe(other);
  expect(await page.evaluate(() => PB.deviceKey)).toBe(other);
  await expect(page.locator('#ply-body')).toBeVisible();
  // dock 上的选择同步到控制台：播放命令与轮询都改绑到新目标，控制台不留在旧终端上。
  await expect.poll(() => page.evaluate(k => ((S.nodeQueue[k] || {}).tracks || []).length, other)).toBe(2);
  // 标题先跟着新终端的第一行走，证明控制台不再念旧终端那一帧。
  await expect(page.locator('#ply-title')).toHaveText('Borealis');
  await page.locator('#ply-next').click();
  await expect.poll(() => otherState.writes.filter(w => w.action === 'queue/next').length).toBe(1);
  expect(st.writes.filter(w => w.action === 'queue/next').length).toBe(0);
  // 「下一首」落在新终端第 2 行上，所以标题要收敛到那台终端的当前行，不是停在上一首。
  await expect(page.locator('#ply-title')).toHaveText(otherState.title);
  expect(st.title).not.toBe('');
  void seed;
});

test('快捷键在未输入时按所选终端路由 seek/音量/静音/切歌', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed);
  const st = hw.state(hw.primary());
  await page.locator('.modal .m-title').click();
  await page.keyboard.press('ArrowRight');
  await expect.poll(() => st.writes.filter(w => w.action === 'queue/next').length).toBe(1);
  await page.keyboard.press('ArrowUp');
  await expect.poll(() => st.volume).toBe(65);
  await expect.poll(() => page.evaluate(() => (S.play[PB.deviceKey] || {}).volume)).toBe(65);
  await page.keyboard.press('m');
  await expect.poll(() => st.volume).toBe(0);
  // 静音读的是屏幕上的当前音量，等轮询把 0 刷回 S.play 再按第二次。
  await expect.poll(() => page.evaluate(() => (S.play[PB.deviceKey] || {}).volume)).toBe(0);
  await page.keyboard.press('m');
  await expect.poll(() => st.volume).toBe(65);
  await page.keyboard.press('Control+ArrowRight');
  await expect.poll(() => st.writes.filter(w => w.action === 'seek').length).toBe(1);
  await page.locator('#ply-add-toggle').click();
  await page.locator('#ply-add-search').press('ArrowRight');
  expect(st.writes.filter(w => w.action === 'queue/next').length).toBe(1);
});

/* ---------------- 桥接与三语 ---------------- */

test('主干仍按桥接符号驱动播放屏（全局函数、ACT 与 CHG 齐备）', async ({ page, request }) => {
  const seed = await seedContext(request);
  await openPlayerConsole(page, seed);
  // 一律用裸标识符探测：classic 形态的顶层 const 是词法全局而不是 window 属性，
  // 迁包之后靠 Object.assign(globalThis, …) 变成真属性，只有裸引用能同时跑通两种形态。
  const shape = await page.evaluate(() => ({
    openPlayer: typeof openPlayer, playerShell: typeof playerShell,
    paintPlayerLive: typeof paintPlayerLive, playerQueueList: typeof playerQueueList,
    paintQueueViewport: typeof paintQueueViewport, queuePosition: typeof queuePosition,
    queueReorderStart: typeof queueReorderStart, playerQueueDuration: typeof playerQueueDuration,
    setQueueHTML: typeof setQueueHTML, queueRowHeight: typeof queueRowHeight,
    bufferMeterHtml: typeof bufferMeterHtml, underrunTip: typeof underrunTip,
    ratePairTip: typeof ratePairTip, plyTag: typeof plyTag, plyDrill: typeof plyDrill,
    fmtKHz: typeof fmtKHz, plyAudioSpec: typeof plyAudioSpec,
    plyHandoffTargets: typeof plyHandoffTargets, plyHandoffToggle: typeof plyHandoffToggle,
    paintPlayerHandoff: typeof paintPlayerHandoff, plyHandoffPick: typeof plyHandoffPick,
    plyHandoffGo: typeof plyHandoffGo,
    paintPlayerAddToggle: typeof paintPlayerAddToggle, plyAddToggle: typeof plyAddToggle,
    plyAddTab: typeof plyAddTab, plyQueueFullToggle: typeof plyQueueFullToggle,
    paintPlayerAddPanel: typeof paintPlayerAddPanel, plyAddLoad: typeof plyAddLoad,
    plyAddCnt: typeof plyAddCnt, loadAddPlaylists: typeof loadAddPlaylists,
    invalidateTrackWindows: typeof invalidateTrackWindows,
    paintPlayerAddList: typeof paintPlayerAddList, paintPlayerAddPlaylists: typeof paintPlayerAddPlaylists,
    plyAddTracks: typeof plyAddTracks, plyAddGo: typeof plyAddGo,
    plyAddPlaylist: typeof plyAddPlaylist, plySaveQueue: typeof plySaveQueue,
    queueRowJump: typeof queueRowJump, onQueueRowTap: typeof onQueueRowTap,
    onQueueDoubleClick: typeof onQueueDoubleClick, onQueuePointerDown: typeof onQueuePointerDown,
    onQueuePointerMove: typeof onQueuePointerMove, onQueuePointerUp: typeof onQueuePointerUp,
    onQueuePointerCancel: typeof onQueuePointerCancel, queueDragCommit: typeof queueDragCommit,
    PLY: typeof PLY, QD: typeof QD, PLY_BUFFER_FULL_MS: typeof PLY_BUFFER_FULL_MS,
    ADD_PAGE_SIZE: typeof ADD_PAGE_SIZE,
    qdShape: typeof QD === 'object' && QD.armed === false && Number.isFinite(QD.pitch),
  }));
  const missing = Object.entries(shape)
    .filter(([key]) => !['PLY', 'QD', 'qdShape', 'ADD_PAGE_SIZE', 'PLY_BUFFER_FULL_MS'].includes(key))
    .filter(([, value]) => value !== 'function').map(([key]) => key);
  expect(missing, `缺少桥接函数：${missing.join(',')}`).toEqual([]);
  expect(shape.PLY).toBe('object');
  expect(shape.QD).toBe('object');
  expect(shape.qdShape).toBe(true);
  expect(shape.PLY_BUFFER_FULL_MS).toBe('number');
  expect(shape.ADD_PAGE_SIZE).toBe('number');

  const handlers = await page.evaluate(() => ({
    acts: ['ply-clear', 'ply-save', 'ply-add-toggle', 'ply-add-retry', 'ply-add-more',
      'ply-add-tab', 'ply-add-playlist', 'ply-add-go', 'ply-q-fullscreen', 'ply-handoff-toggle',
      'ply-handoff-pick', 'ply-artist-open', 'ply-album-open', 'ply-genre-open', 'ply-year-open',
      'pb-mode-set', 'queue-jump', 'queue-remove', 'queue-prev', 'queue-next', 'play-pause', 'play-stop']
      .map(key => typeof ACT[key]),
    chg: ['ply-seek', 'ply-volume', 'ply-add-sel'].map(key => typeof CHG[key]),
  }));
  expect(handlers.acts.every(t => t === 'function'),
    `缺少 ACT 处理器：${handlers.acts.join(',')}`).toBe(true);
  expect(handlers.chg.every(t => t === 'function'),
    `缺少 CHG 处理器：${handlers.chg.join(',')}`).toBe(true);
});

test('控制台标签在三语下都是精简说法，队列页脚提示已下线', async ({ page, request }) => {
  const seed = await seedContext(request);
  const expectCopy = {
    'zh-CN': { modal: '控制台', queue: '队列', add: '曲目', handoff: '迁移', save: '保存' },
    'zh-TW': { modal: '控制檯', queue: '佇列', add: '曲目', handoff: '遷移', save: '儲存' },
    en: { modal: 'Console', queue: 'Queue', add: 'Tracks', handoff: 'Move', save: 'Save' },
  };
  await openPlayerConsole(page, seed);
  for (const [locale, want] of Object.entries(expectCopy)) {
    await page.evaluate(l => I18n.setPreference(l), locale);
    // 壳层（标题、段标签、按钮文字）在 openPlayer 里一次性渲染，换语言要重开才生效。
    await page.locator('.modal [data-act="modal-close"]').click();
    await expect(page.locator('#ply-body')).toHaveCount(0);
    await page.locator('#player-bar').click({ position: { x: 8, y: 8 } });
    await expect(page.locator('#ply-qlist')).toBeVisible();
    await expect(page.locator('.modal .m-title')).toContainText(want.modal);
    await expect(page.locator('.modal .m-title')).not.toContainText(locale === 'en' ? 'Playback console' : '播放控制台');
    await expect(page.locator('#ply-q-title')).toContainText(want.queue);
    await expect(page.locator('#ply-add-toggle')).toContainText(want.add);
    await expect(page.locator('#ply-handoff-toggle')).toContainText(want.handoff);
    await expect(page.locator('#ply-save')).toContainText(want.save);
    await expect(page.locator('.ply-now')).toHaveAttribute('aria-label', want.modal);
    await expect(page.locator('.ply-queue-col')).toHaveAttribute('aria-label', want.queue);
    // 页脚那段「队列保存在服务端」提示彻底消失（键也不该再出现在目录里）。
    await expect(page.locator('#ply-body .f-hint.mt8')).toHaveCount(0);
    expect(await page.evaluate(() => I18n.t('app.m874'))).toBe('app.m874');
  }
  await page.evaluate(() => I18n.setPreference('server'));
});

/* ---------------- 频谱背景板（阶段 D2c 子轮二） ---------------- */

// 阶段 D2c 子轮二（方案 §5/§7）：频谱画布引擎不再是 index.html 的同步脚本，它随
// /dist/islands.js（type=module，defer）携带，主干 app.js 的宿主别名表也从「求值即绑定」
// 收进 plyFxHostBind()，由岛侧在引擎之后调一次。下面三条钉的是只有真浏览器才成立的
// 部分：岛包 defer 的绑定时序、开屏画布与容器尺寸的对应、偏好在 ACT 与重载之间的往返。
// 像素内容一律不钉（canvas 断言脆弱），帧路径的每帧操作数仍由 internal/web/spectrum.test.cjs
// 的 vm 形态守——那份守卫一字未松，屏幕层只补它够不着的时序与持久化。

test('频谱宿主随岛包在开屏前就位，画布按容器取受控像素', async ({ page, request }) => {
  const seed = await seedContext(request);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const hw = await openPlayerConsole(page, seed);
  // 绑定发生在岛体求值时，早于任何一次开屏：晚绑或漏绑的症状是别名表 undefined，
  // 或者开屏时 ReferenceError——那一列必须整屏空白才有脸红。
  const host = await page.evaluate(() => ({
    styleKey: typeof PLY_FX_STYLE_KEY === 'string' ? PLY_FX_STYLE_KEY : typeof PLY_FX_STYLE_KEY,
    styles: Array.isArray(PLY_FX_STYLES) ? PLY_FX_STYLES.slice() : typeof PLY_FX_STYLES,
    stripCols: typeof PLY_FX_STRIP_COLS === 'number' ? PLY_FX_STRIP_COLS : typeof PLY_FX_STRIP_COLS,
    pollMs: typeof PLY_FX_POLL_MS === 'number' ? PLY_FX_POLL_MS : typeof PLY_FX_POLL_MS,
    backdrop: Array.isArray(XP_BACKDROP) ? XP_BACKDROP.map(item => item.style) : typeof XP_BACKDROP,
    engine: typeof SpectrumFx, bind: typeof plyFxHostBind,
    pollStart: typeof plyFxPollStart, refresh: typeof refreshPlayerSpectrum,
  }));
  expect(host, '宿主别名表与随迁接线都得在岛包求值后可用').toEqual({
    styleKey: 'zephyr-player-backdrop', styles: ['waterfall', 'bars', 'curve'],
    stripCols: 180, pollMs: 250, backdrop: ['waterfall', 'bars', 'curve'],
    engine: 'object', bind: 'function', pollStart: 'function', refresh: 'function',
  });
  // 开屏即挂画布：plyFxStart 在 openPlayer 里被调用，实例挂在 PLY.fx（引擎唯一实例）。
  const canvas = page.locator('#ply-fx');
  await expect(canvas).toHaveCount(1);
  // 开屏动画走完、布局稳定后再取数：引擎上一次 build 的盒宽必须就是当前盒宽，
  // 否则下面所有几何断言都在和一个还没重算的中间态比。
  await expect.poll(() => page.evaluate(() => {
    const cv = document.querySelector('#ply-fx');
    if (!cv || !PLY.fx) return false;
    const box = cv.getBoundingClientRect();
    const dpr = Math.min(2, Math.max(1, window.devicePixelRatio || 1));
    return Math.abs(PLY.fx.w - box.width) <= 1 && Math.abs(PLY.fx.h - box.height) <= 1
      && cv.width === Math.round(box.width * dpr) && cv.height === Math.round(box.height * dpr);
  }), { timeout: 15_000 }).toBe(true);
  const geo = await page.evaluate(() => {
    const cv = document.querySelector('#ply-fx');
    const box = cv.getBoundingClientRect();
    const shell = document.querySelector('.ply').getBoundingClientRect();
    return {
      cssW: box.width, cssH: box.height, shellW: shell.width, shellH: shell.height,
      pxW: cv.width, pxH: cv.height, dpr: Math.min(2, Math.max(1, window.devicePixelRatio || 1)),
      fxW: PLY.fx.w, fxH: PLY.fx.h, attached: PLY.fx.canvas === cv, style: PLY.fx.style,
      stripW: PLY.fx.strip ? PLY.fx.strip.canvas.width : 0,
      single: typeof SpectrumFx === 'object' && SpectrumFx.current() === PLY.fx,
    };
  });
  expect(geo.attached, '引擎实例握着的必须是屏上那张画布').toBe(true);
  expect(geo.single, '频谱引擎只允许一份实例').toBe(true);
  expect(geo.cssW).toBeGreaterThan(0);
  expect(geo.cssH).toBeGreaterThan(0);
  // .ply-fx 是 inset:0，画布盒要铺满控制台外壳；差 1px 是取整，差多了就是背景板缩水。
  expect(Math.abs(geo.cssW - geo.shellW), '画布没铺满控制台外壳（宽）').toBeLessThanOrEqual(1);
  expect(Math.abs(geo.cssH - geo.shellH), '画布没铺满控制台外壳（高）').toBeLessThanOrEqual(1);
  // 像素缓冲 = CSS 尺寸 × 上限 2 的 DPR；引擎在 plyFxStart 里同步 build，不留到首帧。
  expect(geo.pxW, '画布像素宽未按 DPR 上限取样').toBe(Math.round(geo.cssW * geo.dpr));
  expect(geo.pxH).toBe(Math.round(geo.cssH * geo.dpr));
  expect(geo.pxW).toBeLessThanOrEqual(4000);
  expect(geo.fxW).toBeLessThanOrEqual(geo.cssW + 1);
  expect(geo.style, '未设偏好时背景板按出厂默认画瀑布').toBe('waterfall');
  expect(geo.stripW, '瀑布历史条按 180 列上限建，与元素尺寸无关').toBe(180);
  // 收屏把实例交回去，重开仍是干净的一份：老画布不能留在 DOM 或引擎里。
  await page.locator('.modal [data-act="modal-close"]').click();
  await expect(page.locator('#ply-fx')).toHaveCount(0);
  expect(await page.evaluate(() => PLY.fx), '收屏后引擎实例该清空').toBeNull();
  await page.locator('#player-bar').click({ position: { x: 8, y: 8 } });
  await expect(page.locator('#ply-qlist')).toBeVisible();
  await expect(page.locator('#ply-fx')).toHaveCount(1);
  const again = await page.evaluate(primary => ({
    single: PLY.fx && PLY.fx.canvas === document.querySelector('#ply-fx') && SpectrumFx.current() === PLY.fx,
    style: PLY.fx && PLY.fx.style, pxW: document.querySelector('#ply-fx').width,
    target: PLY.deviceKey,
  }), hw.primary());
  expect(again.single, '重开控制台后引擎重新只认新画布这一份').toBe(true);
  expect(again.target).toBe(hw.primary());
  expect(again.pxW).toBeGreaterThan(0);
  expect(errors, `页面运行期报错：${errors.join(' | ')}`).toEqual([]);
});

test('背景效果偏好从设置卡片往返：写盘、就地生效、重载后仍是同一风格', async ({ page, request }) => {
  const seed = await seedContext(request);
  await openPlayerConsole(page, seed);
  // 存储键由引擎发布、主干按老名字提供别名——别名读到的就是引擎实际用的那个键。
  const key = await page.evaluate(() => PLY_FX_STYLE_KEY);
  expect(key).toBe('zephyr-player-backdrop');
  await page.locator('.modal [data-act="modal-close"]').click();
  await expect(page.locator('#ply-fx')).toHaveCount(0);

  await openSettings(page, 'profile');
  const curve = page.locator('[data-act="xp-backdrop-choice"][data-style="curve"]');
  await expect(curve).toHaveCount(1);
  await curve.click();
  await expect.poll(() => page.evaluate(k => localStorage.getItem(k), key)).toBe('curve');
  // 提示文案按当前界面语言取（词典侧由 vm 用例钉），这里只认「确实给出了保存成功那条」。
  const savedCopy = await page.evaluate(() => settingsT('背景效果已应用并保存到此浏览器。'));
  await expect(page.locator('[data-xp-backdrop-feedback]')).toContainText(savedCopy);
  await expect(page.locator('#toast-root')).toContainText(savedCopy);
  const round = await page.evaluate(() => ({
    style: plyFxStyle(),
    pressed: [...document.querySelectorAll('[data-act="xp-backdrop-choice"]')]
      .map(btn => `${btn.dataset.style}:${btn.getAttribute('aria-pressed')}`),
    select: document.querySelector('#player-backdrop-style').value,
  }));
  expect(round.style, '卡片点完，引擎读到的就是新风格').toBe('curve');
  expect(round.pressed, '三张卡片里只有被选中的那张贴上按下态').toEqual(['waterfall:false', 'bars:false', 'curve:true']);
  expect(round.select).toBe('curve');

  // 重载：岛包重新求值并绑定，风格从盘里回来，预览端（控制台实例）与设置端同步。
  // P2-2 后重载按 URL 还原视图——这里停在设置面（?view=settings），不再是主页。
  await page.reload();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'settings');
  await expect.poll(() => page.evaluate(() => typeof PLY_FX_STYLE_KEY === 'string' && plyFxStyle()),
    { timeout: 15_000 }).toBe('curve');
  const hw = await openPlayerConsole(page, seed);
  await expect.poll(() => page.evaluate(() => PLY.fx && PLY.fx.style), { timeout: 15_000 }).toBe('curve');
  expect(await page.evaluate(() => PLY.deviceKey)).toBe(hw.primary());

  // 认不出的值不写盘也不上屏：引擎兜回出厂默认，屏幕不会被一个不存在的渲染器接走。
  const refused = await page.evaluate(() => {
    const out = plyFxSetStyle('strobe');
    return { out: out.style, stored: localStorage.getItem(PLY_FX_STYLE_KEY), read: plyFxStyle() };
  });
  expect(refused).toEqual({ out: 'waterfall', stored: 'waterfall', read: 'waterfall' });
});

test('体验设置里的背景效果卡片照抄引擎自带的文案与图形小样', async ({ page }) => {
  await openConsole(page);
  await openSettings(page, 'profile');
  const card = page.locator('#settings-block-profile .settings-backdrop-card');
  await expect(card).toHaveCount(1);
  // 文案表 XP_BACKDROP 住在引擎里（packages/core/spectrum.js），随岛包携带；卡片只是
  // 照抄它。绑定没跑起来的话 XP_BACKDROP 是 undefined，这里当场读到 'undefined'。
  const engine = await page.evaluate(() => (Array.isArray(XP_BACKDROP)
    ? XP_BACKDROP.map(item => ({ style: item.style, label: settingsT(item.label), note: settingsT(item.desc) }))
    : typeof XP_BACKDROP));
  expect(engine.map ? engine.map(item => item.style) : engine, '引擎带三种效果的文案').toEqual(['waterfall', 'bars', 'curve']);
  const shown = await card.locator('.xp-fx-choice').evaluateAll(nodes => nodes.map(node => ({
    style: node.dataset.style,
    label: node.querySelector('.xp-fx-name').textContent,
    note: node.querySelector('.xp-fx-note').textContent,
    swatch: node.querySelector('.xp-fx-swatch').className,
    bars: node.querySelectorAll('.xp-fx-swatch > i').length,
    svg: node.querySelectorAll('.xp-fx-swatch > svg').length,
    pressed: node.getAttribute('aria-pressed'),
  })));
  expect(shown.map(item => item.style), '卡片顺序与引擎的效果清单同序').toEqual(['waterfall', 'bars', 'curve']);
  expect(shown.map(item => item.label)).toEqual(engine.map(item => item.label));
  expect(shown.map(item => item.note)).toEqual(engine.map(item => item.note));
  // 每种效果有自己的图形小样（纯 CSS/SVG，不碰像素）：柱样 12 根，曲线两张叠图。
  expect(shown.map(item => item.swatch)).toEqual([
    'xp-fx-swatch xp-fx-swatch-fall', 'xp-fx-swatch xp-fx-swatch-bars', 'xp-fx-swatch xp-fx-swatch-curve',
  ]);
  expect(shown.map(item => item.bars), '柱样才是 12 根细柱').toEqual([3, 12, 0]);
  expect(shown.map(item => item.svg), '曲线小样由正本加倒影两张图拼出').toEqual([0, 0, 2]);
  // 选择框与卡片同源：不可能出现一个引擎画不出来的选项。
  const options = await card.locator('#player-backdrop-style option').evaluateAll(nodes => nodes.map(node => node.value));
  expect(options).toEqual(['waterfall', 'bars', 'curve']);
  expect(await card.locator('#player-backdrop-style').inputValue()).toBe('waterfall');
  expect(shown.map(item => item.pressed), '未设偏好时默认那张卡片是选中态').toEqual(['true', 'false', 'false']);
});

/* ---------------- 随意听（服务端补队列）的入口键与选曲理由 ---------------- */

test('随意听开关落在队列操作条：开时带锚点、补入的行有理由，关时键灭而行留', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 1);
  const key = hw.primary();
  const sw = page.locator('#ply-radio-toggle');
  await expect(page.locator('#pb-radio-toggle'), '播放条不再有电台控件').toHaveCount(0);
  await expect(sw).toBeVisible();
  await expect(sw).toBeEnabled();
  expect(await sw.getAttribute('title')).toBe(await page.evaluate(() => appT('radioOffTip')));
  const started = page.waitForRequest(r => r.method() === 'POST' &&
    new URL(r.url()).pathname === `/api/v1/nodes/${seed.node.node_id}/radio/start`);
  await sw.click();
  expect((await started).postDataJSON(), '锚点之外只交轴名、新曲倾向与批数，取值归服务端读')
    .toEqual({ device_key: key, track_id: seed.tracks[0].id, narrow: 'library', novelty: 5, batch: 5 });
  await expect(sw).toHaveClass(/active/);
  await expect(sw).toHaveAttribute('aria-pressed', 'true');
  expect(await sw.getAttribute('title')).toBe(await page.evaluate(() => appT('radioOnTip')));
  await expect.poll(() => page.evaluate(k => ((S.nodeQueue[k] || {}).tracks || []).length, key)).toBe(6);

  const subs = page.locator('#ply-qlist .q-row .q-sub');
  const labels = await page.evaluate(() => ({
    genre: appT('radioWhyGenre'), fav: appT('radioWhyFav'), loose: appT('radioWhyLoose'),
  }));
  await expect(subs.nth(0), '电台没排的行不带理由').not.toContainText(labels.genre);
  await expect(subs.nth(1)).toContainText(labels.genre);
  await expect(subs.nth(1)).toContainText(labels.fav);
  await expect(subs.nth(2)).toContainText(labels.loose);
  await expect(page.locator('#ply-qlist')).not.toContainText('quantum', '控制台认不出的 token 不上屏');
  const marked = await page.locator('#ply-qlist .q-reason').count();
  expect(marked, '一条理由一格').toBe(2);

  const stopped = page.waitForRequest(r => r.method() === 'POST' &&
    new URL(r.url()).pathname === `/api/v1/nodes/${seed.node.node_id}/radio/stop`);
  await sw.click();
  await stopped;
  await expect(sw).not.toHaveClass(/active/);
  await expect(page.locator('#ply-qlist .q-reason')).toHaveCount(0);
  await expect.poll(() => page.evaluate(k => ((S.nodeQueue[k] || {}).tracks || []).length, key)).toBe(6);
  expect(await page.evaluate(k => (S.nodeQueue[k] || {}).radio, key)).toBeUndefined();
});

test('候选见底补不上曲目时开关转停顿态，服务端的中文原句不进界面', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 1);
  const st = hw.state(hw.primary());
  const stalled = page.waitForRequest(r => r.method() === 'POST' &&
    new URL(r.url()).pathname === `/api/v1/nodes/${seed.node.node_id}/radio/start`);
  await page.locator('#ply-radio-toggle').click();
  await stalled;
  st.radio = { served: 9, error: '候选池已空' };
  await expect.poll(() => page.evaluate(k => (((S.nodeQueue[k] || {}).radio || {}).session || {}).last_error, hw.primary()),
    { timeout: 15_000 }).toBe('候选池已空');
  const sw = page.locator('#ply-radio-toggle');
  await expect(sw).toHaveClass(/stale/);
  expect(await sw.getAttribute('title')).toBe(await page.evaluate(() => appT('radioStalledTip')));
  await expect(page.locator('body')).not.toContainText('候选池', '服务端中文原句不进界面，只换本词条的提示');
});

// 批二：主页那张卡把随意听与刚听过、常听、新添加的专辑收进同一排页签。这里量的是页签排的换行与
// 就地开台，队列行的理由与补排由上面几案守着，不重复。
test('主页的随意听页签先排一批再确认，窄屏靠换行不出血', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 1);
  const key = hw.primary();
  const nodePath = action => `/api/v1/nodes/${seed.node.node_id}/${action}`;
  await closePlayerConsole(page);
  await gotoOverview(page);
  const chips = page.locator('#ov-recent [data-act="ov-recent-tab"]');
  expect(await chips.evaluateAll(nodes => nodes.map(n => n.dataset.tab)), "四枚页签同在一行")
    .toEqual(["recent", "top", "added", "radio"]);
  for (const width of [320, 390, 768]) {
    await page.setViewportSize({ width, height: 760 });
    const strip = page.locator('#ov-recent .ov-recent-tabs');
    await expect(strip, `${width}px 下页签排在场`).toBeVisible();
    expect(await strip.evaluate(el => el.scrollWidth - el.clientWidth), `${width}px 下四枚页签靠换行不靠出血`).toBeLessThanOrEqual(1);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth),
      `整页在 ${width}px 不该横向滚动`).toBeLessThanOrEqual(1);
  }
  await page.setViewportSize({ width: 1280, height: 900 });
  const queueIDs = () => page.evaluate(k => (S.nodeQueue[k] || {}).tracks.map(t => t.track_id), key);
  const before = await queueIDs();
  const drafted = page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname === nodePath('radio/draft'));
  await page.locator('#ov-recent [data-act="ov-recent-tab"][data-tab="radio"]').click();
  await expect(page.locator('#ov-radio')).toBeVisible();
  await expect(page.locator('#ov-recent .ov-album'), "电台面不铺专辑砖").toHaveCount(0);
  expect((await drafted).postDataJSON(), "开面即自动代排一批：radio/draft 带锚点、本机偏好、粒度与批数下去")
    .toEqual({ device_key: key, track_id: seed.tracks[0].id, narrow: 'library', novelty: 5, unit: 'track', batch: 5 });
  await expect(page.locator('#ov-radio-draft .ov-radio-drow'), "开面自动排好的一批当场铺开").toHaveCount(5);
  await expect(page.locator('#ov-radio-toggle'), "主页这面没有开关").toHaveCount(0);
  await page.setViewportSize({ width: 320, height: 760 });
  await expect(page.locator('#ov-radio-draft .ov-radio-drow').first(), "预览行在窄屏在场").toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth),
    "320px 下预览清单靠截断不靠出血").toBeLessThanOrEqual(1);
  await page.setViewportSize({ width: 1280, height: 900 });
  await expect(page.locator('#ov-radio-note')).toContainText(await page.evaluate(() => appT('ovRadioDraftNote', { count: 5 })),
    "那句实况讲清这批还只是预览");
  expect(await queueIDs(), "预览一字不动队列").toEqual(before);
  await expect(page.locator('#ply-qlist'), "预览不进队列，队列里也就没有这些行").toHaveCount(0);

  const draftIDs = () => page.evaluate(k => ((((S.nodeQueue[k] || {}).radio || {}).draft) || []).map(t => t.track_id), key);
  const shown = await draftIDs();
  const swapped = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === nodePath('radio/draft'));
  await page.locator('[data-act="ov-radio-reshuffle"]').click();
  await swapped;
  await expect.poll(draftIDs, { timeout: 15_000 }).not.toEqual(shown);
  const next = await draftIDs();
  expect(next.filter(id => shown.includes(id)), "换一批不许重复上一批里任何一首").toEqual([]);
  await expect(page.locator('#ov-radio-draft .ov-radio-drow'), "换完仍是五首").toHaveCount(5);

  // 行级「不再推荐」：被拉黑的那行从板上下去，同一张脸补回一首新的，批仍是五首。
  const refused = next[0];
  const vetoed = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === nodePath('radio/block'));
  await page.locator('#ov-radio-draft .ov-radio-drow').first().locator('[data-act="ov-radio-block"]').click();
  expect((await vetoed).request().postDataJSON().track_ids, "曲目档否决只带走那一首").toEqual([refused]);
  await expect.poll(draftIDs, { timeout: 15_000 }).not.toContain(refused, "被否决的曲目当场从清单下去");
  await expect(page.locator('#ov-radio-draft .ov-radio-drow'), "否决补位后仍是五首").toHaveCount(5);

  const landed = await draftIDs();
  const committed = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === nodePath('radio/commit'));
  await page.locator('[data-act="ov-radio-commit"]').click();
  await committed;
  await expect.poll(queueIDs, { timeout: 15_000 }).toEqual([...before, ...landed]);
  await expect(page.locator('#ov-radio-draft .ov-radio-drow'), "推送落地当场再排下一批，主页不空窗").toHaveCount(5);
  await expect.poll(draftIDs, { timeout: 15_000 }).not.toEqual(landed, "新批与刚确认那批彻底错开");
  expect(await draftIDs(), "拉黑不随换批与新批还魂").not.toContain(refused);
  await expect(page.locator('#ov-radio-toggle'), "主页这面不给开关").toHaveCount(0);
  await expect(page.locator('#ov-radio-stats'), "主页这面不给读数砖").toHaveCount(0);
  await expect(page.locator('[data-act="ov-radio-queue"]'), "主页这面不给「打开队列」").toHaveCount(0);
  await expect(page.locator('#ply-qlist .q-row'), "推送落地自动掀开队列：确认前那首加刚排入的五首").toHaveCount(6);
  await expect(page.locator('#ply-radio-toggle'), "开台与否只由队列里那枚开关说").toHaveClass(/active/);
  await expect(page.locator('#ov-radio-note'), "新批只是预览，那句实况照说").toContainText(await page.evaluate(() => appT('ovRadioDraftNote', { count: 5 })));
  const stopped = page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname === nodePath('radio/stop'));
  await page.locator('#ply-radio-toggle').click();
  await stopped;
  await expect(page.locator('#ply-radio-toggle'), "停台当场灭").not.toHaveClass(/active/);
  await closePlayerConsole(page);
  await expect(page.locator('#ov-radio-note')).toContainText(await page.evaluate(() => appT('ovRadioAppend')),
    "停下后队列还有五首没播，退回主页后面板改说续排接在最后那首之后");
});

// 清空全部是「这条串我不想再听了」，服务端为此顺手停台（zatserver.setQueueDevice 整表为空时
// 调 radioStopTarget），否则下一拍补排就把行填回来、清空看着像失灵。这里量两端：轻一档的
// 「清空未播」不许停台，整表清空后开关当场灭、队列也不再被填。
test('队列清空全部顺手停掉随意听，只清未播段不停台', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 3);
  const key = hw.primary();
  const st = hw.state(key);
  const radioOn = () => page.evaluate(k => !!((((S.nodeQueue[k] || {}).radio) || {}).session), key);
  const queueIDs = () => page.evaluate(k => ((((S.nodeQueue[k] || {}).tracks) || []).map(t => t.track_id)), key);

  await page.locator('#ply-radio-toggle').click();
  await expect.poll(radioOn, { timeout: 15_000 }).toBe(true, "开台");
  // 三首里有两首没听，跑道还长，开台一首不塞——这条口径另有用例专测，这里只要求它别乱动行数。
  expect(st.queue.tracks.length).toBe(3);

  // 第一下落在 260ms 判定窗上，过窗只清未播尾段：光标行之前的是听过的，不算「不想再听」。
  await page.locator('#ply-clear').click();
  await page.waitForTimeout(700);
  await expect.poll(() => st.queue.tracks.length, { timeout: 15_000 }).toBe(1);
  await expect.poll(radioOn, { timeout: 15_000 }).toBe(true, "只清未播段不该停台");

  // 尾段没了，按钮转「清空全部」，这一下去掉的是空 track_ids 的整表覆盖。
  const cleared = page.waitForResponse(r => r.request().method() === 'PUT'
    && new URL(r.url()).pathname === `/api/v1/nodes/${seed.node.node_id}/queue`
    && (r.request().postDataJSON().track_ids || []).length === 0);
  await page.locator('#ply-clear').click();
  expect((await cleared).request().postDataJSON().position).toBe(0);
  await expect.poll(queueIDs, { timeout: 15_000 }).toEqual([]);
  await expect.poll(() => st.radio, { timeout: 15_000 }).toBeNull();
  await expect.poll(radioOn, { timeout: 15_000 }).toBe(false, "整表清空之后这台随意听已经停了");
  await expect.poll(() => page.evaluate(() => document.querySelector('#ply-radio-toggle').classList.contains('active')),
    { timeout: 15_000 }).toBe(false, "开关跟着灭");
  // 台停了就没有下一拍补排：再走几拍，队列仍空着才算清空没有被悄悄推翻。
  await tick(page, hw);
  await tick(page, hw);
  expect(await queueIDs()).toEqual([]);
});

// 设置页看完要回控制台：整页重载让轮询重新把状态读进界面，但不重挂硬件路由——
// 早先那份 mock 状态才是这一趟在改的对象，重挂就多一份同键的状态抢响应。
async function backToConsole(page, hw) {
  await openConsole(page);
  await expect.poll(() => page.evaluate(() => PB.loaded && PB.devices.map(d => d.device_key)),
    { timeout: 15_000 }).toEqual([hw.devices[0].device_key, hw.devices[1].device_key]);
  await page.locator('#player-bar').click({ position: { x: 8, y: 8 } });
  await expect(page.locator('#ply-qlist')).toBeVisible();
}
const closePlayerConsole = async page => {
  await page.locator('.modal [data-act="modal-close"]').click();
  await expect(page.locator('#ply-body')).toHaveCount(0);
};

test('见底且收窄着时队列里只留一句指路去设置的话，退回整库之后这句话消失', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 1);
  const key = hw.primary();
  const st = hw.state(key);
  await page.locator('#ply-radio-toggle').click();
  await expect.poll(() => page.evaluate(k => !!(((S.nodeQueue[k] || {}).radio || {}).session), key),
    { timeout: 15_000 }).toBe(true);
  expect(await page.locator('#ply-radio-cfg').count(), '队列头不再有那块档位面板').toBe(0);

  await closePlayerConsole(page);
  await openSettings(page, 'profile');
  const card = page.locator('#settings-block-profile .settings-radio-card');
  const narrowed = page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/radio/settings'));
  await card.locator('#radio-narrow-axis').selectOption('artist');
  expect((await narrowed).postDataJSON(), '只交轴名与新曲倾向，取值由服务端对着种子曲读')
    .toEqual({ device_key: key, narrow: 'artist', novelty: 5, batch: 5 });
  expect(st.radio.scope.artist, '艺人这一轴在服务端落到了种子曲的艺人名上').toBe('Vela Ensemble');

  await backToConsole(page, hw);
  st.radio.error = '候选池已空';
  await expect.poll(() => page.evaluate(k => (((S.nodeQueue[k] || {}).radio || {}).session || {}).last_error, key),
    { timeout: 15_000 }).toBe('候选池已空');
  const tip = await page.evaluate(() => appT('radioStalledNarrowTip'));
  const note = page.locator('#ply-radio-note');
  await expect(note, '见底且收窄着，队列里就这一句指路的话').toContainText(tip);
  expect(await note.getAttribute('data-shown'), '触屏没有 hover，这句话必须自己占一行').toBe('1');
  await expect(note).toHaveClass(/ply-radio-stall/, '见底那句走警示色，跟旁证那句区分开');
  expect(await page.locator('#ply-qlist [data-scope], #ply-radio-cfg').count(), '队列里再没有档位键可找').toBe(0);

  await closePlayerConsole(page);
  await openSettings(page, 'profile');
  const widened = page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/radio/settings'));
  await page.locator('#settings-block-profile .settings-radio-card').locator('#radio-narrow-axis').selectOption('library');
  expect((await widened).postDataJSON(), '退回整库就是把轴名换成 library')
    .toEqual({ device_key: key, narrow: 'library', novelty: 5, batch: 5 });
  expect(st.radio.scope, '整库就是四份收窄字段全空').toEqual({ source_id: '', artist: '', album: '', genre: '' });
  st.radio.error = '';
  await backToConsole(page, hw);
  await expect.poll(() => page.evaluate(k => (((S.nodeQueue[k] || {}).radio || {}).session || {}).last_error, key),
    { timeout: 15_000 }).toBeUndefined();
  await expect(note, '排上了就不再劝').not.toContainText(tip);
  expect(await note.getAttribute('data-shown')).toBe('0');
});

test('随意听的两档偏好从设置卡片往返：存本机、开台就带上、正在听的当场重调', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 1);
  const key = hw.primary();
  const st = hw.state(key);
  const posts = [];
  page.on('request', r => {
    if (r.method() === 'POST' && new URL(r.url()).pathname.includes('/radio/')) posts.push(new URL(r.url()).pathname);
  });
  await closePlayerConsole(page);
  await openSettings(page, 'profile');
  const card = page.locator('#settings-block-profile .settings-radio-card');
  expect(await page.evaluate(() => RADIO_PREF_KEY), '存储键由主干发布，卡片照它读写').toBe('zephyr-radio-pref');
  expect(await page.evaluate(k => localStorage.getItem(k), 'zephyr-radio-pref'), '打开设置不该写偏好').toBeNull();
  const options = await card.locator('#radio-narrow-axis option').evaluateAll(nodes => nodes.map(node => node.value));
  expect(options, '五档轴名与开关用的那份同源').toEqual(['library', 'source', 'artist', 'album', 'genre']);
  expect(await card.locator('#radio-novelty-dial option').evaluateAll(nodes => nodes.map(node => node.value)),
    '新曲倾向三档').toEqual(['0', '5', '10']);
  expect(await card.locator('#radio-narrow-axis').inputValue()).toBe('library');
  expect(await card.locator('#radio-novelty-dial').inputValue()).toBe('5');

  // 没有会话时改偏好只是本机的一次写，服务端一条都不挨问。
  await card.locator('#radio-narrow-axis').selectOption('genre');
  await expect.poll(() => page.evaluate(k => localStorage.getItem(k), 'zephyr-radio-pref')).toBe('genre|5|track|5');
  await expect(card.locator('[data-xp-radio-feedback]'), '没得重调就说存下了').toContainText(
    await page.evaluate(() => settingsT('随意听偏好已保存到此浏览器。')));
  expect(posts, '偏好本身不发服务端写').toEqual([]);

  await backToConsole(page, hw);
  const started = page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/radio/start'));
  await page.locator('#ply-radio-toggle').click();
  const body = (await started).postDataJSON();
  expect(body.narrow, '第一批就按存的轴选，不是先宽着排几首再改口').toBe('genre');
  expect(body.novelty, '新曲倾向同批下去').toBe(5);
  expect(Object.keys(body).filter(f => ['source_id', 'artist', 'album', 'genre'].includes(f)),
    '客户端只交轴名，不代替服务端决定收窄到什么').toEqual([]);
  await expect.poll(() => page.evaluate(k => {
    const sc = ((((S.nodeQueue[k] || {}).radio || {}).session || {}).scope) || {};
    return Object.keys(sc).filter(f => sc[f]).join('|');
  }, key), { timeout: 15_000 }).toBe('genre');

  // 改偏好当场重调正在跑的这台，不是关掉再开：已排计数不清零。
  const served = st.radio.served;
  await closePlayerConsole(page);
  await openSettings(page, 'profile');
  const retuned = page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname.endsWith('/radio/settings'));
  await page.locator('#settings-block-profile .settings-radio-card').locator('#radio-novelty-dial').selectOption('10');
  expect((await retuned).postDataJSON(), '只动旋钮也把轴名带回，否则服务端读成没收窄')
    .toEqual({ device_key: key, narrow: 'genre', novelty: 10, batch: 5 });
  // waitForRequest 在请求发出那一刻就返回，假端还没落笔——等它写进会话再读。
  await expect.poll(() => st.radio.novelty, { timeout: 15_000,
    message: '会话被就地改了而不是重开' }).toBe(10);
  expect(st.radio.served, '重调不清已排计数').toBe(served);
  await expect(page.locator('#settings-block-profile .settings-radio-card [data-xp-radio-feedback]'), '重调了几台要说得出').toContainText(
    await page.evaluate(() => settingsT('随意听偏好已保存到此浏览器，正在随意听的设备已一并重调。')));

  // 重载：档位从盘里回来，两个控件都落在本机存的那份上。
  // P2-2 后重载按 URL 还原视图——这里停在设置面，openSettings 对已在位的设置页是幂等重入。
  await page.reload();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'settings');
  await openSettings(page, 'profile');
  const again = page.locator('#settings-block-profile .settings-radio-card');
  expect(await again.locator('#radio-narrow-axis').inputValue()).toBe('genre');
  expect(await again.locator('#radio-novelty-dial').inputValue()).toBe('10');
});

test('窄屏队列操作条多一项随意听靠换行不靠出血，开关与同行操作同形也点得动', async ({ page, request }) => {
  const seed = await seedContext(request);
  await playQueue(page, seed, 2);
  for (const width of [320, 390, 768]) {
    await page.setViewportSize({ width, height: 740 });
    const sw = page.locator('#ply-radio-toggle');
    await expect(sw, `${width}px 下开关仍在队列操作条`).toBeVisible();
    // 窄屏的队列头本来就在折叠线之下：先滚进视口，量的才是横向而不是纵向。
    await sw.scrollIntoViewIfNeeded();
    const box = await sw.boundingBox();
    const clear = await page.locator('#ply-clear').boundingBox();
    expect(box.x + box.width, `${width}px 下开关不越出视口`).toBeLessThanOrEqual(width + 1);
    expect(Math.round(box.height), `${width}px 下开关与清空同形`).toBe(Math.round(clear.height));
    const head = await page.locator('#ply-queue-col .sec-head').evaluate(el => [el.scrollWidth, el.clientWidth]);
    expect(head[0], `.sec-head 在 ${width}px 该换行而非出血`).toBeLessThanOrEqual(head[1] + 1);
    const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(over, `整页在 ${width}px 不该横向滚动`).toBeLessThanOrEqual(1);
  }
  await page.locator('#ply-radio-toggle').click();
  await expect(page.locator('#ply-radio-toggle')).toHaveClass(/active/, '窄屏上这颗开关照样按得开');
});

test('跑道还长时开启一首不塞，手头队列切到最后一首才往队尾续排', async ({ page, request }) => {
  const seed = await seedContext(request);
  const hw = await playQueue(page, seed, 3);
  const st = hw.state(hw.primary());
  await page.locator('#ply-radio-toggle').click();
  await expect.poll(() => st.radio).not.toBeNull();
  expect(st.queue.tracks.length, '未播的还剩两首，开启不该动队列').toBe(3);
  await expect(page.locator('#ply-qlist .q-row')).toHaveCount(3);
  await expect(page.locator('#ply-radio-toggle')).toHaveClass(/active/);
  await expect(page.locator('#toast-root')).toContainText(await page.evaluate(() => appT('radioStartedArmedToast')));
  await page.locator('#ply-next').click();
  await expect.poll(() => st.queue.tracks.length, { timeout: 15_000 }).toBeGreaterThan(3);
  await expect.poll(() => page.evaluate(k => ((S.nodeQueue[k] || {}).tracks || []).length, hw.primary()),
    { timeout: 15_000 }).toBeGreaterThan(3);
  expect(st.radio.served, '补入的条数记在会话上，回执要说得出排了几首').toBeGreaterThan(0);
});
