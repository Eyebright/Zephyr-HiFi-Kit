const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// P2-2 视图 URL 路由（评审 2027-01-01 已批：query 式、单栈、栈底 back 放行默认退出）。
// 这里钉的是评审 §三 的契约清单：冷链落地、刷新恢复、退层不退壳、层尽即出、
// pair 优先。层栈自身的对账语义仍由 pwa/nav/history-stack 全量持有，本文件只
// 新增「视图 ↔ URL」这一薄层的端到端证据。

test('a cold link lands on the view and tab it names', async ({ page }) => {
  await page.goto('/?view=library&tab=artists');
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library', { timeout: 15000 });
  await expect(page.locator('#lb-header')).toHaveCount(1, { timeout: 15000 });
  await expect.poll(() => page.evaluate(() => S.libTab), { timeout: 15000 }).toBe('artists');
  // URL 与屏面对齐：还原不是看一眼就丢，tab 落地后仍在位。
  await expect.poll(() => new URL(page.url()).search, { timeout: 15000 }).toBe('?view=library&tab=artists');
});

test('a reload keeps the view the URL names', async ({ page }) => {
  await openConsole(page);
  await page.locator('#xp-settings').click();
  await expect(page.locator('#settings-page')).toBeVisible();
  await expect.poll(() => new URL(page.url()).search).toBe('?view=settings');
  await page.reload();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'settings', { timeout: 15000 });
  await expect(page.locator('#settings-page')).toBeVisible();
});

test('browser back unwinds layers before it unwinds the console', async ({ page }) => {
  await page.goto('about:blank');
  await openConsole(page);
  await page.evaluate(() => setView('library'));
  await expect(page.locator('#lb-header')).toHaveCount(1, { timeout: 15000 });
  expect(new URL(page.url()).search).toBe('?view=library');
  // 叠一层抽屉再退：只关抽屉，视图与 URL 纹丝不动——退层不退壳。
  await page.evaluate(() => openDrawer('t', 's', 'body'));
  await expect(page.locator('#drawer-root').locator('div')).not.toHaveCount(0);
  await page.goBack();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  expect(new URL(page.url()).search).toBe('?view=library');
  // 层退尽后再按返回：栈底是视图镜像（replace 从不加深度），浏览器默认直接放行出控制台。
  await page.goBack();
  await expect.poll(() => page.evaluate(() => document.getElementById('view') === null)).toBe(true);
  expect(page.url()).toBe('about:blank');
});

test('unknown views and pair deep links keep the boot face', async ({ page }) => {
  await page.goto('/?view=bogus');
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview', { timeout: 15000 });
  // 非法视图不弹错、且 overview 归一会把脏参数洗干净。
  await expect.poll(() => new URL(page.url()).search).toBe('');
  await page.goto('/?pair=000000&view=settings');
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview', { timeout: 15000 });
  await expect(page.locator('#settings-page')).toHaveCount(0);
});
