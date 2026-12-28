const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 D 迁移纪律（方案 §7"先翻译测试再动代码"）：本 spec 固化顶栏三态主题开关
// 的行为契约——auto→light→dark→auto 循环、localStorage 持久化与 bootstrap 复原、
// data-theme/data-theme-pref 双属性、theme-color meta 联动、zephyr-theme-changed
// 事件形状（preference/effective/reason）、auto 态才跟随系统、以及画布引擎在主题
// 事件上的稳定全局面。Svelte island 替换原生按钮前后，此 spec 都必须全绿。

test('the theme button cycles auto→light→dark→auto, announces and persists across reload', async ({ page }) => {
  await openConsole(page);
  const html = page.locator('html');
  // Fresh context: no stored preference, and Desktop Chrome reports a light system palette.
  await expect(html).toHaveAttribute('data-theme-pref', 'auto');
  await expect(html).toHaveAttribute('data-theme', 'light');
  const btn = page.locator('#top-theme');
  await expect(btn).toBeVisible();

  await page.evaluate(() => {
    window.__themeEvents = [];
    document.addEventListener('zephyr-theme-changed', e => window.__themeEvents.push(e.detail));
  });

  await btn.click();
  await expect(html).toHaveAttribute('data-theme-pref', 'light');
  await expect(html).toHaveAttribute('data-theme', 'light');
  await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#f6f4ef');

  await btn.click();
  await expect(html).toHaveAttribute('data-theme-pref', 'dark');
  await expect(html).toHaveAttribute('data-theme', 'dark');
  await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#080a0e');
  const detail = await page.evaluate(() => window.__themeEvents[window.__themeEvents.length - 1]);
  expect(detail).toMatchObject({ preference: 'dark', effective: 'dark', reason: 'user' });

  await btn.click();
  await expect(html).toHaveAttribute('data-theme-pref', 'auto');
  expect(await page.evaluate(() => localStorage.getItem('zephyr-theme'))).toBe('auto');

  // Leave an explicit preference and reload: the <head> bootstrap must resolve it
  // before first paint, without waiting for the app scripts.
  await btn.click(); // auto -> light
  await page.reload();
  await expect(html).toHaveAttribute('data-theme-pref', 'light');
  await expect(html).toHaveAttribute('data-theme', 'light');
  await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#f6f4ef');
});

test('the system palette steers only the auto preference', async ({ page }) => {
  await openConsole(page);
  const html = page.locator('html');
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect(html).toHaveAttribute('data-theme', 'dark', 'auto follows the system');
  await page.locator('#top-theme').click(); // auto -> light (explicit)
  await page.emulateMedia({ colorScheme: 'dark' });
  await expect(html).toHaveAttribute('data-theme', 'light', 'an explicit choice is never overridden by the system');
});

test('the canvas engine surface the theme rebuild rides on is stable and callable', async ({ page }) => {
  await openConsole(page);
  const shape = await page.evaluate(() => ({
    retheme: typeof window.SpectrumFx === 'object' && typeof window.SpectrumFx.retheme === 'function',
    api: typeof window.ApiCore === 'object' && typeof window.ApiCore.req === 'function',
    realtime: typeof window.Realtime === 'object' && typeof window.Realtime.start === 'function'
  }));
  expect(shape).toEqual({ retheme: true, api: true, realtime: true });
  // retheme() with no live console instance is a no-op, not a throw.
  expect(await page.evaluate(() => window.SpectrumFx.retheme() === false)).toBe(true);
});
