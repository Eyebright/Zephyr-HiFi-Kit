const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 D2b (方案 §6): the terminal workspace is a lazy bundle. Boot must not pay
// for it; the first 播放设备 visit streams it exactly once and sub-tab intent
// clicked before the modules land still applies. 阶段 D2b-2 extends the promise to
// the settings console, which rides the "admin" bundle behind its eager kernel.
const BUNDLE = ['/terminal-center.css', '/terminal-center.js', '/topology.css', '/topology.js', '/terminal-install.js'];
// 阶段 D2b-2b: the admin bundle carries the console plus its remainder dictionary.
const ADMIN_BUNDLE = ['/i18n-settings-admin.js', '/settings.js'];

test('the terminal bundle is absent at boot and loads once on the first visit', async ({ page }) => {
  const fetched = [];
  page.on('request', request => {
    const pathname = new URL(request.url()).pathname;
    if (BUNDLE.includes(pathname)) fetched.push(pathname);
  });

  await openConsole(page);
  // The sidebar reaches the library through the always-visible 我喜欢的 auxiliary
  // tab, so browsing never depends on the collapsible category group.
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="favorites"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  expect(fetched, 'boot and library browsing never request the terminal bundle').toEqual([]);

  await page.locator('#nav [data-act="xp-devices-tab"][data-tab="map"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
  await expect(page.locator('.tp-root')).toBeVisible();
  expect([...new Set(fetched)].sort(), 'all five assets load when the view opens').toEqual([...BUNDLE].sort());
  for (const pathname of BUNDLE) {
    expect(fetched.filter(p => p === pathname).length, pathname + ' loads exactly once').toBe(1);
  }

  // Re-entering the view must not refetch anything.
  const before = fetched.length;
  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  await page.locator('#nav [data-act="xp-devices-tab"][data-tab="list"]').click();
  await expect(page.locator('#terminal-center')).toBeVisible();
  expect(fetched.length, 're-entering never re-fetches the bundle').toBe(before);
});

test('a sub-tab chosen before the bundle lands still wins after it loads', async ({ page }) => {
  await openConsole(page);
  await page.locator('#nav [data-act="xp-devices-tab"][data-tab="list"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
  // The list intent was recorded before topology.js existed; the ready hook must
  // have applied it, so the workspace renders straight into list mode.
  await expect(page.locator('#terminal-center')).toBeVisible();
});

test('the settings console is absent at boot and loads once on the first visit', async ({ page }) => {
  const fetched = [];
  page.on('request', request => {
    const pathname = new URL(request.url()).pathname;
    if (ADMIN_BUNDLE.includes(pathname)) fetched.push(pathname);
  });

  await openConsole(page);
  // The eager half must actually be there: the kernel carries the session probe and
  // the auth plumbing the shell renders (设置 button, footer 锁定管理员) against.
  await expect(page.locator('#xp-settings')).toBeVisible();
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="favorites"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  expect(fetched, 'boot and browsing never request the settings console').toEqual([]);

  await page.locator('#xp-settings').click();
  await expect(page.locator('#settings-page')).toBeVisible();
  expect([...new Set(fetched)], 'the console and its dictionary load with the first 设置 visit').toEqual(ADMIN_BUNDLE);
  for (const pathname of ADMIN_BUNDLE) {
    expect(fetched.filter(p => p === pathname).length, pathname + ' loads exactly once').toBe(1);
  }

  // Re-entering the view must not refetch it.
  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  await page.locator('#xp-settings').click();
  await expect(page.locator('#settings-page')).toBeVisible();
  expect(fetched.length, 're-entering never re-fetches the console').toBe(ADMIN_BUNDLE.length);
});
