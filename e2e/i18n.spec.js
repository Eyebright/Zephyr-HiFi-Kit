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
  const devicesChip = page.locator('[data-act="settings-anchor"][data-anchor="devices"]');
  const language = page.locator('#server-default-language');

  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(overview).toHaveText('主页');
  await expect(heading).toHaveText('设置');
  await expect(language).toHaveValue('zh-CN');

  await language.selectOption('en');
  await page.locator('[data-act="xp-language-save"]').click();

  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await expect(heading).toHaveText('Settings');
  await expect(overview).toHaveText('Home');
  await expect(devicesChip).toHaveText('Audio devices');
  await expect(page).toHaveTitle(/Operations Console/);

  // The default is server state, so the spec puts it back before the next one runs.
  await language.selectOption('zh-CN');
  await page.locator('[data-act="xp-language-save"]').click();

  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(heading).toHaveText('设置');
  await expect(overview).toHaveText('主页');
  await expect(language).toHaveValue('zh-CN');
});
