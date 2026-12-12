const { test, expect } = require('@playwright/test');
const fs = require('node:fs/promises');
const {
  ADMIN_PASSWORD, NODE_ALIAS, REMOTE_URL, approvePairing, nodeRow, openDeviceTable, openSettings, readPairingCode,
} = require('./lib/harness');

// The console unlocks the administrator by itself for a loopback Host, so the
// sign-in form only exists for a client the server reads as remote.
test.use({ baseURL: REMOTE_URL, trace: 'off' });
let tracingActive;
let beforeLoginTrace;

test.beforeEach(async ({ context }) => {
  tracingActive = false;
  beforeLoginTrace = undefined;
  await context.tracing.start({ screenshots: true, snapshots: true });
  tracingActive = true;
});

test.afterEach(async ({ context }, testInfo) => {
  const failed = testInfo.status !== testInfo.expectedStatus;
  if (tracingActive) {
    const path = failed ? testInfo.outputPath('trace.zip') : undefined;
    await context.tracing.stop({ path });
    if (path) await testInfo.attach('trace', { path, contentType: 'application/zip' });
  }
  if (beforeLoginTrace) {
    if (failed) {
      await testInfo.attach('trace-before-login', { path: beforeLoginTrace, contentType: 'application/zip' });
    } else {
      await fs.rm(beforeLoginTrace);
    }
  }
});

test('administrator unlock rejects a wrong password and accepts the right one', async ({ page, request, context }, testInfo) => {
  await page.goto('/');

  // A remote device holds no play grant, so the console answers with the pairing
  // gate rather than the sign-in form. Pair it the way an operator does — ask for
  // a code here, approve it on the server host — to reach the form under test.
  await expect(page.locator('.pair-gate')).toBeVisible();
  await page.locator('[data-act="pair-request"]').click();
  await approvePairing(request, await readPairingCode(page));
  await expect(page.locator('.pair-gate')).toHaveCount(0);
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');

  await openSettings(page);

  const admin = page.locator('#settings-admin');
  await expect(admin).toContainText('只读浏览');
  await expect(page.locator('form[data-settings-form="settings-auth-submit"]')).toBeVisible();
  await expect(page.locator('[data-act="settings-logout"]')).toHaveCount(0);

  // The play grant lets the terminal list render, but every management control
  // stays behind the administrator unlock.
  await openDeviceTable(page);
  await expect(page.locator('#tc-access .tc-readonly')).toBeVisible();
  await expect(nodeRow(page, NODE_ALIAS)).toBeVisible();

  await openSettings(page);
  await page.locator('#settings-password').fill('definitely-not-the-password');
  await page.locator('[data-act="settings-auth-submit"]').click();
  await expect(page.locator('#settings-auth-error')).toContainText('密码不正确或会话未获授权。');
  await expect(page.locator('[data-act="settings-logout"]')).toHaveCount(0);

  // A rejected attempt arms a one-second cooldown on the server.
  await page.waitForTimeout(2000);
  // Full stop also stops HAR capture; chunks alone still record the login body.
  const tracePath = testInfo.outputPath('before-login.zip');
  await context.tracing.stop({ path: tracePath });
  tracingActive = false;
  beforeLoginTrace = tracePath;

  const password = page.locator('#settings-password');
  await expect(password).toHaveAttribute('type', 'password');
  await password.clear();
  await password.focus();
  await expect(password).toBeFocused();
  const cdp = await context.newCDPSession(page);
  try {
    // Unlike fill(), CDP text insertion does not put its value in HTML step titles.
    await cdp.send('Input.insertText', { text: ADMIN_PASSWORD }, { timeout: 20_000 });
  } finally {
    await cdp.detach();
  }
  const [response] = await Promise.all([
    page.waitForResponse(r => r.url().endsWith('/api/v1/settings/login') && r.request().method() === 'POST'),
    page.locator('[data-act="settings-auth-submit"]').click(),
  ]);
  await response.finished();
  expect(response.status()).toBe(200);
  await expect(password).toHaveCount(0);
  await context.tracing.start({ screenshots: true, snapshots: true });
  tracingActive = true;

  // Unlocking collapses the admin card entirely: the session state, the note and the
  // lock entry now ride at the bottom of the profile card, so the empty hidden section
  // is the expected shape and the footer is where the unlocked text lives.
  await expect(admin).toBeHidden();
  await expect(admin).toBeEmpty();
  await expect(page.locator('#settings-session-footer')).toContainText('管理员已解锁');
  await expect(page.locator('[data-act="settings-logout"]')).toBeVisible();
  await expect(page.locator('form[data-settings-form="settings-auth-submit"]')).toHaveCount(0);

  await openDeviceTable(page);
  await expect(page.locator('#tc-access .tc-readonly')).toHaveCount(0);
  await expect(nodeRow(page, NODE_ALIAS)).toContainText('已授权');
});
