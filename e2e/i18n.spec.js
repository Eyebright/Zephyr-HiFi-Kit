const { test, expect } = require('@playwright/test');
const { BASE_URL, openConsole, openSettings } = require('./lib/harness');

test.afterEach(async ({ request }) => {
  await request.get(`${BASE_URL}/api/v1/settings/session`, { headers: { Origin: BASE_URL } });
  const reset = await request.patch(`${BASE_URL}/api/v1/settings/language`, {
    headers: { Origin: BASE_URL },
    data: { default_language: 'zh-CN' },
  });
  expect(reset.ok()).toBeTruthy();
});

test('saving the server default language repaints the console and can be undone', async ({ page }) => {
  await openConsole(page);
  await openSettings(page);

  const overview = page.locator('#nav [data-act="nav"][data-view="overview"] span');
  const heading = page.locator('#settings-page h1');
  const devicesEntry = page.locator('#nav [data-act="xp-devices-toggle"] span');
  const settingsEntry = page.locator('#xp-settings-label');
  const language = page.locator('#server-default-language');

  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(overview).toHaveText('主页');
  await expect(heading).toHaveText('设置');
  await expect(settingsEntry).toHaveText('设置');
  await expect(language).toHaveValue('zh-CN');

  await language.selectOption('en');
  await page.locator('[data-act="xp-language-save"]').click();

  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await expect(heading).toHaveText('Settings');
  await expect(overview).toHaveText('Home');
  await expect(devicesEntry).toHaveText('Devices');
  await expect(settingsEntry).toHaveText('Settings');
  await expect(page.locator('#settings-page [data-anchor="devices"]')).toHaveCount(0);
  // 组件与软件包 returned to settings as a static section (the manageable
  // inventory still lives under 播放设备), so the anchor chip must render once.
  await expect(page.locator('#settings-page [data-anchor="packages"]')).toHaveCount(1);
  await expect(page).toHaveTitle(/Operations Console/);

  // The default is server state, so the spec puts it back before the next one runs.
  await language.selectOption('zh-CN');
  await page.locator('[data-act="xp-language-save"]').click();

  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(heading).toHaveText('设置');
  await expect(overview).toHaveText('主页');
  await expect(language).toHaveValue('zh-CN');
});

// The client preference must win at first paint, not after a flash: today the
// trilingual dictionaries are all inline and I18n.apply runs before app boot;
// once the dictionaries ship per-language, the bootstrap has to pick the same
// locale the engine would resolve, so these assertions are the migration gate.
test('a stored client preference paints the console in that language and survives reload', async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('#nav')).toBeVisible();
  await page.evaluate(() => localStorage.setItem('zephyr-ui-language', 'en'));

  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await expect(page.locator('#nav [data-act="nav"][data-view="overview"] span')).toHaveText('Home');
  // The label must be English in either legal shape: the boot dictionary pass
  // lands the base text, the composed "base · state" variant appears once a
  // locale/theme event rewrites it — the mount-vs-apply order is not a promise.
  await expect(page.locator('#top-theme')).toHaveAttribute('title', /^Appearance theme( · .+)?$/);
  expect(await page.evaluate(() => I18n.preference)).toBe('en');

  // A second reload proves the choice is read from storage, not left in memory.
  await page.reload();
  await expect(page.locator('#nav [data-act="nav"][data-view="overview"] span')).toHaveText('Home');

  await page.evaluate(() => localStorage.removeItem('zephyr-ui-language'));
});

// Switching must repaint the mounted view without navigation — including a
// locale whose chunk was never fetched at boot (the lazy path after D2a).
test('switching preference repaints the mounted console without reload', async ({ page }) => {
  await openConsole(page);
  const overview = page.locator('#nav [data-act="nav"][data-view="overview"] span');
  await expect(overview).toHaveText('主页');
  await expect(page.locator('#top-theme')).toHaveAttribute('title', /^外观主题( · .+)?$/);

  await page.evaluate(() => I18n.setPreference('zh-TW'));
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-TW');
  await expect(overview).toHaveText('主頁');
  // The language event re-composes the theme label with the live state suffix.
  await expect(page.locator('#top-theme')).toHaveAttribute('title', /跟隨系統/);

  await page.evaluate(() => I18n.setPreference('en'));
  await expect(overview).toHaveText('Home');
  await expect(page.locator('#top-theme')).toHaveAttribute('title', /Follow system/);

  // Back to the server default so the shared profile stays clean.
  await page.evaluate(() => I18n.setPreference('server'));
  await expect(overview).toHaveText('主页');
});

// 阶段 D2a (方案 §6): first paint must fetch exactly ONE locale chunk and none
// of the retired trilingual boot files; switching streams the new locale once.
test('first paint ships a single locale chunk; switching lazily fetches the other', async ({ page }) => {
  const dictRequests = [];
  page.on('request', request => {
    const url = new URL(request.url());
    if (url.pathname.startsWith('/i18n') && url.pathname.endsWith('.js')) dictRequests.push(url.pathname);
  });

  await openConsole(page);
  expect([...new Set(dictRequests.filter(p => p.startsWith('/i18n/')))], 'boot chunk').toEqual(['/i18n/zh-CN.js']);
  expect(dictRequests.filter(p => ['/i18n-app.js', '/i18n-features.js', '/i18n-errors.js'].includes(p)), 'retired trilingual boot files').toEqual([]);

  await page.evaluate(() => I18n.setPreference('en'));
  await expect(page.locator('#nav [data-act="nav"][data-view="overview"] span')).toHaveText('Home');
  expect(dictRequests).toContain('/i18n/en.js');
  expect(dictRequests.filter(p => p === '/i18n/en.js').length, 'one inject per locale').toBe(1);

  const before = dictRequests.length;
  await page.evaluate(() => I18n.setPreference('server'));
  await expect(page.locator('#nav [data-act="nav"][data-view="overview"] span')).toHaveText('主页');
  // zh-CN was the boot chunk; returning to it must not hit the network again.
  expect(dictRequests.length, 'switching back to a loaded locale fetches nothing').toBe(before);
});
