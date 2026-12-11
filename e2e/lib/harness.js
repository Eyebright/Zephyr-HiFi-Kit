const { expect } = require('@playwright/test');

const PORT = Number(process.env.E2E_PORT || 18080);
const BASE_URL = `http://127.0.0.1:${PORT}`;
// The server treats a request as "on the server host" only when both the peer
// address and the Host authority are loopback. Reaching 127.0.0.1 under this
// name keeps the connection on this machine while the server sees a remote
// client, which is what makes the login form and the pairing gate reachable.
const REMOTE_HOST = 'zephyr-e2e.test';
const REMOTE_URL = `http://${REMOTE_HOST}:${PORT}`;

const ADMIN_NAME = process.env.E2E_ADMIN_NAME || 'E2E Admin';
const ADMIN_PASSWORD = process.env.E2E_ADMIN_PASSWORD;
const NODE_ALIAS = process.env.E2E_NODE_ALIAS || 'E2E Terminal';
const PLAYLIST_NAME = process.env.E2E_PLAYLIST_NAME || 'E2E Mix';
const TRACK_TITLES = ['Aurora', 'Borealis', 'Cirrus'];

// The console is a single-page app with no URL routing: the view lives in memory
// and is mirrored onto #view[data-view], so every spec drives it through the
// sidebar the way an operator does.
async function openConsole(page) {
  await page.goto('/');
  await expect(page.locator('#nav')).toBeVisible();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
}

async function openSettings(page, section = 'profile') {
  await page.locator('#xp-account > summary').click();
  await page.locator('#xp-account [data-act="settings-open"]').click();
  await expect(page.locator('#settings-page')).toBeVisible();
  if (section !== 'profile') {
    await page.locator(`[data-act="settings-anchor"][data-anchor="${section}"]`).click();
  }
  await expect(page.locator(`#settings-block-${section}`)).toBeVisible();
}

function nodeRow(page, alias) {
  return page.locator('#nd-table tr', { has: page.locator('button.tc-name', { hasText: alias }) });
}

// The playback-device page is the only device entry, and it keeps the node table in its list
// mode, so a spec that needs the table opens the page from the sidebar and switches mode.
// The seeded terminal has no agent heartbeat, so it is offline: the working list only surfaces
// it once the 离线 chip is chosen, which is the route the product intends for offline machines.
async function openDeviceTable(page) {
  await page.locator('#nav [data-act="xp-devices-open"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
  await page.locator('[data-act="tp-mode"][data-mode="list"]').click();
  await expect(page.locator('#terminal-center')).toBeVisible();
  await page.locator('[data-act="nd-filter"][data-f="offline"]').click();
  await expect(page.locator('#nd-chips [data-f="offline"]')).toHaveAttribute('aria-pressed', 'true');
}

// Approving and revoking pairing happens on the playback-device page now: the remote controller
// list sits under the node list, so a spec that manages grants opens that page in list mode.
async function openRemoteAuth(page) {
  await page.locator('#nav [data-act="xp-devices-open"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
  await page.locator('[data-act="tp-mode"][data-mode="list"]').click();
  const card = page.locator('#remote-auth-host #remote-auth-card');
  await expect(card).toBeVisible();
  return card;
}

// A grant can only be minted by an administrator on the server host, so the
// approval goes through the loopback origin where the console issues its own
// session. The APIRequestContext reaches 127.0.0.1 directly; the browser-only
// host alias is not resolvable outside Chromium.
async function approvePairing(request, code) {
  const session = await request.get(`${BASE_URL}/api/v1/settings/session`, { headers: { Origin: BASE_URL } });
  expect(session.status(), await session.text()).toBe(200);
  const approved = await request.post(`${BASE_URL}/api/v1/play/grants/approve`, {
    headers: { Origin: BASE_URL },
    data: { code },
  });
  expect(approved.status(), await approved.text()).toBe(201);
  return approved.json();
}

// The gate prints the code as spaced digits so it can be read aloud.
async function readPairingCode(page) {
  const shown = await page.locator('.pair-code').textContent();
  const code = shown.replace(/\s+/g, '');
  expect(code).toMatch(/^\d{6}$/);
  return code;
}

module.exports = {
  ADMIN_NAME,
  ADMIN_PASSWORD,
  BASE_URL,
  NODE_ALIAS,
  PLAYLIST_NAME,
  PORT,
  REMOTE_HOST,
  REMOTE_URL,
  TRACK_TITLES,
  approvePairing,
  nodeRow,
  openConsole,
  openDeviceTable,
  openRemoteAuth,
  openSettings,
  readPairingCode,
};
