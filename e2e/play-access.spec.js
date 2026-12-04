const { test, expect } = require('@playwright/test');
const { BASE_URL, REMOTE_URL, openSettings, readPairingCode } = require('./lib/harness');

// Pairing is what a device on the network sees, so this spec runs as a client the
// server reads as remote and keeps a second, on-host console for the operator.
test.use({ baseURL: REMOTE_URL });

test('an un-granted device is gated until the server host approves it, and again after a revoke', async ({ page, browser }) => {
  await page.goto('/');

  await expect(page.locator('.pair-gate')).toBeVisible();
  await expect(page.locator('.pair-gate h2')).toContainText('这台设备还没有播放授权');
  await expect(page.locator('.pair-gate [data-act="pair-request"]')).toBeVisible();
  await expect(page.locator('body')).toHaveClass(/pair-gated/);
  // The gate is not cosmetic: the playback tier itself refuses this device.
  expect(await page.evaluate(() => fetch('/api/v1/nodes').then(r => r.status))).toBe(401);

  await page.locator('[data-act="pair-request"]').click();
  const code = await readPairingCode(page);
  await expect(page.locator('[data-pair-count]')).toBeVisible();

  const host = await browser.newContext({ baseURL: BASE_URL });
  const admin = await host.newPage();
  await admin.goto('/');
  await expect(admin.locator('#view')).toHaveAttribute('data-view', 'overview');
  await openSettings(admin, 'authorization');

  const panel = admin.locator('#play-auth-host');
  await expect(panel.locator('#play-auth-card')).toBeVisible();
  await expect(panel).toContainText('等待批准');
  const before = await panel.locator('[data-act="play-grant-revoke"]').evaluateAll(els => els.map(el => el.dataset.id));

  await admin.locator('#play-pair-code').fill(code);
  await admin.locator('[data-act="settings-play-approve"]').click();
  await expect(panel).toContainText('已授权设备');

  let created;
  await expect.poll(async () => {
    const after = await panel.locator('[data-act="play-grant-revoke"]').evaluateAll(els => els.map(el => el.dataset.id));
    created = after.filter(id => !before.includes(id));
    return created.length;
  }).toBe(1);

  // The device notices on its own; nothing is reloaded here.
  await expect(page.locator('.pair-gate')).toHaveCount(0);
  await expect(page.locator('body')).not.toHaveClass(/pair-gated/);
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');

  // A grant is playback only: management stays locked and the alert bell is gone.
  await expect(page.locator('body')).toHaveClass(/play-tier/);
  await expect(page.locator('.topbar .bell')).toBeHidden();
  expect(await page.evaluate(() => fetch('/api/v1/play/grants').then(r => r.status))).toBe(401);

  await openSettings(page);
  await expect(page.locator('#settings-admin')).toContainText('只读浏览');
  await expect(page.locator('[data-act="settings-logout"]')).toHaveCount(0);

  await admin.locator(`#play-auth-host [data-act="play-grant-revoke"][data-id="${created[0]}"]`).click();
  await admin.locator('#confirm-root [data-act="confirm-ok"]').click();
  await expect(admin.locator(`#play-auth-host [data-act="play-grant-revoke"][data-id="${created[0]}"]`)).toHaveCount(0);

  await page.reload();
  await expect(page.locator('.pair-gate')).toBeVisible();
  await expect(page.locator('body')).toHaveClass(/pair-gated/);

  await host.close();
});
