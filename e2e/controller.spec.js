const { test, expect } = require('@playwright/test');
const {
  BASE_URL, REMOTE_URL, NODE_ALIAS, TRACK_TITLES,
  approvePairing, readPairingCode, openRemoteAuth, openSettings,
} = require('./lib/harness');

const VIEWPORTS = [
  { width: 320, height: 740 },
  { width: 390, height: 844 },
  { width: 1280, height: 900 },
];

// Every controller is really paired, not injected with a session or storage state.
// Pending codes must never enter traces, videos, automatic screenshots or failure
// DOM snapshots. Only explicitly approved views are captured below. Keep the
// repository's DEBUG/PWDEBUG guard and fixture authentication unchanged.
test.use({ baseURL: REMOTE_URL, trace: 'off', video: 'off', screenshot: 'off' });
test.afterEach(async ({ page }) => {
  // Close the page before context teardown can generate an error-context snapshot.
  await page.close();
});

function mobile(page) { return page.viewportSize().width <= 640; }
function nav(page, target) {
  return page.locator(`#controller-nav [data-act="controller-nav"][data-target="${target}"]`);
}

async function noHorizontalOverflow(page) {
  const widths = await page.evaluate(() => ({
    viewport: document.documentElement.clientWidth,
    document: document.documentElement.scrollWidth,
    body: document.body.scrollWidth,
  }));
  expect(widths.document, 'document must fit the viewport').toBeLessThanOrEqual(widths.viewport + 1);
  expect(widths.body, 'body must fit the viewport').toBeLessThanOrEqual(widths.viewport + 1);
}

async function reachable(page, locator, minimumWidth = 0) {
  await expect(locator).toBeVisible();
  await expect(locator).toBeEnabled();
  await locator.evaluate(el => el.scrollIntoView({ block: 'center', inline: 'nearest' }));
  await locator.click({ trial: true });
  const box = await locator.boundingBox();
  expect(box).not.toBeNull();
  const viewport = page.viewportSize();
  expect(box.x).toBeGreaterThanOrEqual(-1);
  expect(box.y).toBeGreaterThanOrEqual(-1);
  expect(box.x + box.width).toBeLessThanOrEqual(viewport.width + 1);
  expect(box.y + box.height).toBeLessThanOrEqual(viewport.height + 1);
  if (mobile(page)) {
    expect(box.height, 'mobile control needs a 44px-high touch target').toBeGreaterThanOrEqual(44);
    expect(box.width).toBeGreaterThanOrEqual(minimumWidth);
  }
}

async function controllerShell(page) {
  await expect(page.locator('#player-bar')).toBeVisible();
  if (mobile(page)) {
    for (const target of ['overview', 'library', 'devices', 'playlists']) await reachable(page, nav(page, target), 44);
    const bar = await page.locator('#player-bar').boundingBox();
    const bottom = await page.locator('#controller-nav').boundingBox();
    expect(bar.y + bar.height, 'player must sit above bottom navigation').toBeLessThanOrEqual(bottom.y);
    expect(bottom.y + bottom.height).toBeLessThanOrEqual(page.viewportSize().height + 1);
  } else {
    await expect(page.locator('#controller-nav')).toBeHidden();
    await expect(page.locator('#nav')).toBeVisible();
  }
  await noHorizontalOverflow(page);
}

async function requestPairing(page) {
  await page.goto('/');
  await expect(page.locator('.pair-gate')).toBeVisible();
  await page.locator('[data-act="pair-request"]').click();
  // Assert a boolean instead of including a sensitive code in matcher output.
  await expect.poll(() => page.locator('.pair-code').evaluateAll(els =>
    els.length === 1 && /^\d{6}$/.test(els[0].textContent.replace(/\s+/g, ''))
  )).toBe(true);
}

async function approveController(page, request) {
  const grant = await approvePairing(request, await readPairingCode(page));
  await expect(page.locator('.pair-gate')).toHaveCount(0);
  await expect(page.locator('body')).toHaveClass(/play-tier/);
  await expect(page.locator('body')).not.toHaveClass(/pair-gated/);
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
  return grant;
}

async function openApprovedController(page, request) {
  await requestPairing(page);
  return approveController(page, request);
}

async function openView(page, target) {
  if (mobile(page)) await nav(page, target).click();
  else if (target === 'library') {
    await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  } else if (target === 'playlists') {
    // Desktop reaches the playlist page through the sidebar group: a collapsed
    // group expands and opens the page, so normalize by toggling twice.
    const toggle = page.locator('#nav [data-act="xp-playlists-toggle"]');
    await toggle.click();
    await toggle.click();
  } else if (target === 'devices') {
    await page.locator('#nav [data-act="xp-devices-tab"][data-tab="map"]').click();
  } else await page.locator(`#nav [data-act="nav"][data-view="${target}"]`).click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', target === 'library' || target === 'playlists' ? 'library' : target);
  if (mobile(page)) await expect(nav(page, target)).toHaveAttribute('aria-current', 'page');
}

async function openTracks(page) {
  if (mobile(page)) await page.locator('#mobile-nav-toggle').click();
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="tracks"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
}

async function approvedScreenshot(page, testInfo, name) {
  // The assertion precedes every capture, including on future test refactors.
  await expect(page.locator('.pair-gate')).toHaveCount(0);
  await expect(page.locator('.pair-code')).toHaveCount(0);
  await expect(page.locator('#toast-root .toast')).toHaveCount(0);
  const path = testInfo.outputPath(`${name}.png`);
  // Viewport captures preserve the actual fixed player/bottom-nav relationship.
  await page.screenshot({ path, fullPage: false, animations: 'disabled' });
  await testInfo.attach(name, { path, contentType: 'image/png' });
}

function browseResponse(page, category, query = '') {
  return page.waitForResponse(response => {
    const url = new URL(response.url());
    return response.request().method() === 'GET' && url.pathname === '/api/v1/library/browse' &&
      url.searchParams.get('category') === category && (url.searchParams.get('q') || '') === query;
  });
}

async function searchTracks(page, query) {
  // On phone viewports the search collapses behind the magnifier; the toggle is
  // display:none on desktop, so the click is attempted only when it is visible.
  const toggle = page.locator('.lb-search-toggle');
  if (await toggle.isVisible().catch(() => false)) await toggle.click();
  await reachable(page, page.locator('#lb-search'));
  await page.locator('#lb-search').fill(query);
  const response = browseResponse(page, 'tracks', query);
  await page.locator('#lb-search').press('Enter');
  const result = await response;
  expect(result.status()).toBe(200);
  return result.json();
}

// No live audio agent exists in the fixture. Only device discovery and the
// existing node playback APIs are replaced, after real remote pairing succeeds.
// Tracks, browse/search, session, pairing and grant APIs always hit the server.
async function mockPlaybackHardware(page, request) {
  const tracksResponse = await request.get(`${BASE_URL}/api/v1/tracks`);
  expect(tracksResponse.status()).toBe(200);
  const allTracks = await tracksResponse.json();
  const tracks = TRACK_TITLES.map(title => allTracks.find(track => track.title === title));
  expect(tracks.every(Boolean)).toBe(true);
  const nodesResponse = await request.get(`${BASE_URL}/api/v1/nodes`);
  expect(nodesResponse.status()).toBe(200);
  const node = (await nodesResponse.json()).find(item => item.alias === NODE_ALIAS);
  expect(node).toBeTruthy();
  const makeDevice = (hw, name, present = true) => ({
    node_id: node.node_id, device_key: `${node.node_id}::${hw}`, hw, name,
    enabled: true, present, online: true,
  });
  const devices = [
    makeDevice('hw:0,0', 'Mock speakers'),
    makeDevice('hw:1,0', 'Mock headphones'),
    makeDevice('hw:2,0', 'Mock disconnected DAC', false),
  ];
  const states = new Map(devices.slice(0, 2).map(device => [device.device_key, {
    node_id: node.node_id, device_key: device.device_key, connected: true,
    session_id: 'mock-controller-session', playing: false, state: 'idle',
    track_id: '', title: '', duration_ms: 120000, rate: 8000, pts: 0, volume: 60,
    position: 0,
  }]));
  const commands = [];
  const reads = [];
  const start = (state, position) => {
    const track = tracks[position];
    Object.assign(state, { position, track_id: track.id, title: track.title,
      playing: true, state: 'playing', pts: 0 });
  };
  await page.route('**/api/v1/playback/devices', route => route.fulfill({ json: devices }));
  // The map lists the outputs on the aggregate row, falling back to the per-node read below;
  // neither is the /playback/devices read the player bar uses, so both carry the mock list.
  await page.route('**/api/v1/nodes', route => route.fulfill({ json: [{ ...node, devices, status: 'online' }] }));
  await page.route('**/api/v1/nodes/**', async route => {
    const req = route.request();
    const url = new URL(req.url());
    const prefix = `/api/v1/nodes/${node.node_id}/`;
    if (!url.pathname.startsWith(prefix)) return route.fallback();
    const action = url.pathname.slice(prefix.length);
    // A paired session that holds no play-side admin grant is refused the aggregate, and the map
    // then reads this list per terminal, so the mocked outputs have to answer here as well.
    if (action === 'devices' && req.method() === 'GET') return route.fulfill({ json: { devices, local: false } });
    if (!['play', 'queue', 'pause', 'resume', 'queue/next', 'queue/prev', 'volume', 'seek'].includes(action)) {
      return route.fallback();
    }
    const body = req.postData() ? req.postDataJSON() : null;
    const key = body?.device_key || url.searchParams.get('device_key');
    const state = states.get(key);
    if (req.method() === 'GET') reads.push({ action, key });
    else commands.push({ method: req.method(), action, key, body });
    if (!state) return route.fulfill({ status: 400, json: { error: 'mock requires an available device_key' } });
    if (req.method() === 'GET' && action === 'play') return route.fulfill({ json: state });
    if (req.method() === 'GET' && action === 'queue') return route.fulfill({ json: {
      node_id: node.node_id, device_key: key, position: state.position, mode: 'sequence',
      tracks: tracks.map(track => ({ ...track, track_id: track.id })),
    } });
    if (req.method() !== 'POST') return route.fulfill({ status: 405, json: {} });
    if (action === 'play') {
      const position = tracks.findIndex(track => track.id === body?.track_id);
      if (position < 0) return route.fulfill({ status: 400, json: { error: 'unknown fixture track' } });
      start(state, position);
    } else if (action === 'pause') Object.assign(state, { playing: false, state: 'paused' });
    else if (action === 'resume') Object.assign(state, { playing: true, state: 'playing' });
    else if (action === 'queue/next') start(state, Math.min(tracks.length - 1, state.position + 1));
    else if (action === 'queue/prev') start(state, Math.max(0, state.position - 1));
    else if (action === 'volume') state.volume = body.volume;
    else if (action === 'seek') state.pts = body.position_ms * state.rate / 1000;
    else return route.fulfill({ status: 405, json: {} });
    await route.fulfill({ json: { session_id: state.session_id } });
  });
  return { node, tracks, devices, commands, reads };
}

async function playbackPost(page, hardware, action, key, trigger, bodyFields) {
  const waiting = page.waitForRequest(req => req.method() === 'POST' &&
    new URL(req.url()).pathname === `/api/v1/nodes/${hardware.node.node_id}/${action}`);
  await trigger();
  const req = await waiting;
  // Check the existing contract: transport uses query parameters, ranges/play JSON.
  if (bodyFields) expect(req.postDataJSON()).toEqual({ ...bodyFields, device_key: key });
  else expect(new URL(req.url()).searchParams.get('device_key')).toBe(key);
  await expect.poll(() => hardware.commands.filter(command => command.action === action).length).toBe(1);
}

for (const viewport of VIEWPORTS) {
  test.describe(`controller ${viewport.width}x${viewport.height}`, () => {
    test.use({ viewport });

    test('golden browse and search use the real seeded library after remote approval', async ({ page, request }, testInfo) => {
      await openApprovedController(page, request);
      await controllerShell(page);
      const albums = browseResponse(page, 'albums');
      await openView(page, 'library');
      const albumResponse = await albums;
      expect(albumResponse.status()).toBe(200);
      expect((await albumResponse.json()).total_tracks).toBe(3);
      await controllerShell(page);

      const tracks = browseResponse(page, 'tracks');
      await openTracks(page);
      expect((await tracks).status()).toBe(200);
      await expect(page.locator('#lb-body .q-row .q-title')).toHaveText(TRACK_TITLES);
      await controllerShell(page);
      const filtered = await searchTracks(page, 'Borealis');
      expect(filtered.items.map(item => item.track.title)).toEqual(['Borealis']);
      await expect(page.locator('#lb-body .q-row .q-title')).toHaveText(['Borealis']);
      await noHorizontalOverflow(page);
      const missing = await searchTracks(page, 'controller-no-such-track');
      expect(missing.total).toBe(0);
      await expect(page.locator('#lb-body .q-row')).toHaveCount(0);
      await searchTracks(page, '');
      await expect(page.locator('#lb-body .q-row .q-title')).toHaveText(TRACK_TITLES);
      // Existing library rows use lb-pick/data-mode=play (not a new cast API).
      for (const button of await page.locator('#lb-body [data-act="lb-pick"][data-mode="play"]').all()) {
        await reachable(page, button, 40);
      }
      if (mobile(page)) await page.locator('#lb-body .q-row').first().evaluate(el => el.scrollIntoView({ block: 'center' }));
      await approvedScreenshot(page, testInfo, 'approved-library');
      await openView(page, 'overview');
      await controllerShell(page);
    });

    test.describe('explicitly mocked playback hardware', () => {
      test.use({ serviceWorkers: 'block' });

      test('cast picker, selected output and pause/resume/next/prev/volume/seek POST device_key (hardware mocked)', async ({ page, request }, testInfo) => {
        await openApprovedController(page, request);
        const hardware = await mockPlaybackHardware(page, request);
        const [speakers, headphones, unavailable] = hardware.devices;
        const key = headphones.device_key;
        await openView(page, 'devices');
        const mode = name => page.locator(`[data-act="tp-mode"][data-mode="${name}"]`);
        await reachable(page, mode('map'));
        await mode('list').click();
        await expect(page.locator('#view .tp-root')).toHaveAttribute('data-tp-mode', 'list');
        await mode('map').click();
        await page.locator('[data-act="tp-refresh"]').click();
        const cards = page.locator('#view .tp-root .tp-node');
        await expect(cards).toHaveCount(1);
        await expect(cards.locator('.tp-node-title')).toContainText(NODE_ALIAS);
        await expect(cards).toContainText('已授权');
        await expect(cards).not.toContainText('未授权');
        // Online DLNA/AirPlay outputs render as their own card kind; the fixture environment
        // guarantees none, so this pins the selector contract for the machines that do have them.
        const netdevs = page.locator('#view .tp-root [data-tp-kind="netdev"]');
        for (let i = 0; i < await netdevs.count(); i++) {
          await expect(netdevs.nth(i)).toHaveAttribute('data-net-kind', /^(dlna|airplay)$/);
          await expect(netdevs.nth(i)).toHaveAttribute('data-device-key', /.+::.+/);
        }
        const devRow = device => cards.locator(`.tp-dev[data-device-key="${device.device_key}"]`);
        const output = device => devRow(device).locator('[data-act="pb-device-pick"]');
        // A phone folds the outputs under the card, so open it the way a user would.
        if (mobile(page)) {
          await cards.locator('.tp-node-title').click();
          await expect(cards).toHaveAttribute('data-open', 'yes');
        }
        await expect(output(unavailable)).toHaveCount(0);
        await expect(devRow(unavailable)).toHaveAttribute('data-state', 'absent');
        await output(speakers).click();
        await expect(output(speakers)).toHaveAttribute('aria-pressed', 'true');
        await expect(devRow(speakers)).toHaveAttribute('data-state', 'current');
        await reachable(page, devRow(headphones).locator('.tp-dev-body'), 40);
        await expect(output(headphones)).toHaveAttribute('aria-pressed', 'false');
        await output(headphones).click();
        await expect(output(headphones)).toHaveAttribute('aria-pressed', 'true');
        await expect(output(speakers)).toHaveAttribute('aria-pressed', 'false');
        await expect(page.locator('#pb-node-label')).toHaveText(headphones.name);
        await controllerShell(page);
        await page.evaluate(() => window.scrollTo(0, 0));
        await approvedScreenshot(page, testInfo, 'approved-devices');

        await reachable(page, page.locator('#pb-term-wrap > summary'), 40);
        await page.locator('#pb-term-wrap > summary').click();
        const choices = page.locator('#pb-term-menu [data-act="pb-device-pick"]');
        await expect(choices).toHaveCount(2);
        // Use the menu's actual radio semantics and switch between two outputs on
        // the same node, so a node-only POST cannot accidentally satisfy the test.
        const speakerChoice = page.locator(`#pb-term-menu [data-device-key="${speakers.device_key}"]`);
        await reachable(page, speakerChoice);
        await speakerChoice.click();
        await expect(output(speakers)).toHaveAttribute('aria-pressed', 'true');
        await page.locator('#pb-term-wrap > summary').click();
        const headphoneChoice = page.locator(`#pb-term-menu [data-device-key="${key}"]`);
        await expect(headphoneChoice).toHaveAttribute('aria-checked', 'false');
        await headphoneChoice.click();
        await expect(output(headphones)).toHaveAttribute('aria-pressed', 'true');
        expect(hardware.commands, 'read-only device selection must not mutate terminal configuration').toEqual([]);

        await openTracks(page);
        await expect(page.locator('#lb-body .q-row .q-title')).toHaveText(TRACK_TITLES);
        const row = page.locator('#lb-body .q-row', { has: page.locator('.q-title', { hasText: 'Aurora' }) });
        const cast = row.locator('[data-act="lb-pick"][data-mode="play"]');
        await reachable(page, cast, 40);
        await cast.click();
        await expect(page.locator('#tp-body')).toBeVisible();
        await expect(page.locator('#tp-body .pp-title')).toHaveText('Aurora');
        await expect(page.locator('#tp-body .pp-row')).toHaveCount(2);
        const target = page.locator(`#tp-body [data-act="pp-pick"][data-id="${key}"]`);
        await expect(target).toHaveClass(/sel/);
        await page.locator(`#tp-body [data-act="pp-pick"][data-id="${speakers.device_key}"]`).click();
        await expect(target).not.toHaveClass(/sel/);
        await reachable(page, target);
        await target.click();
        await expect(target).toHaveClass(/sel/);
        await reachable(page, page.locator('#tp-go'), 40);
        await noHorizontalOverflow(page);
        await playbackPost(page, hardware, 'play', key, () => page.locator('#tp-go').click(), { track_id: hardware.tracks[0].id });
        await expect(page.locator('#tp-body')).toHaveCount(0);
        await expect(page.locator('#pb-title')).toHaveText('Aurora');
        await expect(page.locator('#player-bar')).toHaveClass(/is-playing/);
        for (const selector of ['#pb-prev', '#pb-pause', '#pb-next', '#pb-seek']) {
          await reachable(page, page.locator(selector), 44);
        }
        await controllerShell(page);

        await playbackPost(page, hardware, 'pause', key, () => page.locator('#pb-pause').click());
        await expect(page.locator('#player-bar')).not.toHaveClass(/is-playing/);
        await expect(page.locator('#pb-term')).toHaveAttribute('title', /暂停/);
        await playbackPost(page, hardware, 'resume', key, () => page.locator('#pb-pause').click());
        await expect(page.locator('#player-bar')).toHaveClass(/is-playing/);
        await playbackPost(page, hardware, 'queue/next', key, () => page.locator('#pb-next').click());
        await expect(page.locator('#pb-title')).toHaveText('Borealis');
        await playbackPost(page, hardware, 'queue/prev', key, () => page.locator('#pb-prev').click());
        await expect(page.locator('#pb-title')).toHaveText('Aurora');

        await reachable(page, page.locator('#pb-vol-wrap > summary'), 40);
        await page.locator('#pb-vol-wrap > summary').click();
        await reachable(page, page.locator('#pb-volume'), 44);
        await expect(page.locator('#pb-volume')).toHaveValue('60');
        await playbackPost(page, hardware, 'volume', key, () => page.locator('#pb-volume').press('ArrowLeft'), { volume: 59 });
        await expect(page.locator('#pb-volume-value')).toHaveText('59');
        await noHorizontalOverflow(page);
        await page.locator('#pb-vol-wrap > summary').click();
        await playbackPost(page, hardware, 'seek', key, () => page.locator('#pb-seek').press('ArrowRight'), { position_ms: 500 });
        await expect(page.locator('#pb-seek')).toHaveValue('500');
        expect(hardware.commands.map(command => command.action)).toEqual(['play', 'pause', 'resume', 'queue/next', 'queue/prev', 'volume', 'seek']);
        expect(hardware.commands.every(command => command.method === 'POST' && command.key === key)).toBe(true);
        expect(hardware.reads.some(read => read.action === 'play' && read.key === key)).toBe(true);
        expect(hardware.reads.some(read => read.action === 'queue' && read.key === key)).toBe(true);
        await openView(page, 'devices');
        if (mobile(page) && await cards.getAttribute('data-open') !== 'yes') {
          await cards.locator('.tp-node-title').click();
        }
        await expect(output(headphones)).toHaveAttribute('aria-pressed', 'true');
        await expect(devRow(headphones)).toHaveAttribute('data-state', 'current');
        await expect(page.locator('#pb-node-label')).toHaveText(headphones.name);
        await controllerShell(page);
        await page.evaluate(() => window.scrollTo(0, 0));
        await approvedScreenshot(page, testInfo, 'approved-player');
      });
    });

    if (viewport.width <= 640) {
      test('portrait pending six-digit pairing waits for real host approval and is gated again after revoke', async ({ page, request, browser }) => {
        await requestPairing(page);
        await expect(page.locator('body')).toHaveClass(/pair-gated/);
        await expect(page.locator('.pair-gate [role="status"]')).toContainText('正在等待');
        await expect(page.locator('[data-pair-count]')).toBeVisible();
        await reachable(page, page.locator('[data-act="pair-cancel"]'));
        await reachable(page, page.locator('[data-act="pair-recheck"]'));
        await noHorizontalOverflow(page);
        expect(await page.evaluate(() => fetch('/api/v1/nodes').then(response => response.status))).toBe(401);
        const grant = await approveController(page, request);
        await controllerShell(page);
        expect(await page.evaluate(() => fetch('/api/v1/nodes').then(response => response.status))).toBe(200);
        expect(await page.evaluate(() => fetch('/api/v1/play/grants').then(response => response.status))).toBe(401);

        const host = await browser.newContext({ baseURL: BASE_URL, viewport: { width: 1280, height: 900 } });
        try {
          const admin = await host.newPage();
          await admin.goto('/');
          await expect(admin.locator('#view')).toHaveAttribute('data-view', 'overview');
          await openRemoteAuth(admin);
          const revoke = admin.locator(`#remote-auth-host [data-act="play-grant-revoke"][data-id="${grant.id}"]`);
          await revoke.click();
          await admin.locator('#confirm-root [data-act="confirm-ok"]').click();
          await expect(revoke).toHaveCount(0);
          await page.reload();
          await expect(page.locator('.pair-gate')).toBeVisible();
          await expect(page.locator('body')).toHaveClass(/pair-gated/);
          await expect(page.locator('.pair-code')).toHaveCount(0);
          expect(await page.evaluate(() => fetch('/api/v1/nodes').then(response => response.status))).toBe(401);
          await noHorizontalOverflow(page);
        } finally {
          await host.close();
        }
      });
    }
  });
}
