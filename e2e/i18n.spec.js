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
