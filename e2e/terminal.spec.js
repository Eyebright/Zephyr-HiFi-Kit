const { test, expect } = require('@playwright/test');
const { NODE_ALIAS, nodeRow, openConsole, openSettings } = require('./lib/harness');

test('the seeded terminal is listed as authorized and opens its detail drawer', async ({ page }) => {
  await openConsole(page);
  await openSettings(page, 'devices');

  // Loopback unlocks the administrator, so the read-only banner must be absent.
  await expect(page.locator('#tc-access .tc-readonly')).toHaveCount(0);

  const row = nodeRow(page, NODE_ALIAS);
  await expect(row).toBeVisible();
  await expect(row).toContainText('已授权');
  await expect(row).toContainText('Debian · amd64');

  await row.locator('button.tc-name').click();
  const drawer = page.locator('#drawer-root .drawer');
  await expect(drawer).toBeVisible();
  await expect(drawer.locator('.d-title')).toHaveText(NODE_ALIAS);
  await expect(drawer.locator('.drawer-body')).toContainText('Debian · amd64');

  // The detail tabs are part of the same drawer, so switching must not lose it.
  await drawer.locator('[data-act="tc-detail-tab"][data-tab="maintenance"]').click();
  await expect(drawer.locator('.drawer-body')).toContainText('系统维护');
  await drawer.locator('[data-act="drawer-close"]').click();
  await expect(page.locator('#drawer-root .drawer')).toHaveCount(0);
});
