const { test, expect } = require('@playwright/test');

test('PWA installs a static shell, excludes private data and recovers after offline reload', async ({ page, context, request }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const manifestResponse = await request.get('/manifest.webmanifest');
  expect(manifestResponse.headers()['content-type']).toContain('application/manifest+json');
  const manifest = await manifestResponse.json();
  expect(manifest.display).toBe('standalone');
  for (const size of ['192x192', '512x512']) {
    const icon = manifest.icons.find(item => item.sizes === size);
    expect(icon).toBeTruthy();
    const image = await request.get(icon.src);
    expect(image.ok()).toBeTruthy();
    expect(image.headers()['content-type']).toContain('image/png');
  }
  await page.goto('/');
  await page.evaluate(() => navigator.serviceWorker.ready.then(() => true));
  await page.reload();
  await expect.poll(() => page.evaluate(() => !!navigator.serviceWorker.controller)).toBe(true);
  await page.locator('#controller-nav [data-target="library"]').click();
  await expect(page.locator('#lb-body')).toContainText('Aurora');
  const cached = await page.evaluate(async () => {
    const stores = await caches.keys();
    const urls = [];
    for (const name of stores) for (const entry of await (await caches.open(name)).keys()) urls.push(new URL(entry.url).pathname);
    return urls;
  });
  expect(cached).toContain('/app.js');
  expect(cached.some(url => /\/api\/|\/metrics\/|server-config|\.(wav|mp3|flac)$/.test(url))).toBe(false);
  await context.setOffline(true);
  await page.reload({ waitUntil: 'domcontentloaded' });
  await expect(page.locator('#controller-nav')).toBeVisible();
  // c548013 makes the debounced #conn-banner the live disconnect notice.
  await expect(page.locator('#conn-banner')).toBeVisible();
  await expect(page.locator('#conn-banner')).toContainText(/离线|连接|Offline|offline/);
  await expect(page.locator('#pb-pause')).toBeDisabled();
  await expect(page.locator('#pb-seek')).toBeDisabled();
  await page.screenshot({ path: testInfo.outputPath('offline-shell.png'), animations: 'disabled' });
  await context.setOffline(false);
  await page.reload();
  await expect(page.locator('#conn-banner')).toBeHidden();
  await page.locator('#controller-nav [data-target="library"]').click();
  await expect(page.locator('#lb-body')).toContainText('Aurora');
});

test('the install hint shows one path line above the player bar and stays dismissed', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/');
  const hint = page.locator('#controller-install-hint');
  const line = hint.locator('.controller-pwa-hint-text');
  await expect(line).toBeVisible();
  await expect(line).toContainText(/添加到主屏幕|加入主畫面|安装应用|Add to Home Screen|Install app/);
  await expect(line).not.toContainText(/[。；]/);
  await expect(hint.locator('.controller-pwa-actions, .controller-pwa-status')).toHaveCount(0);
  const box = await hint.boundingBox();
  const bar = await page.locator('#player-bar').boundingBox();
  expect(box).toBeTruthy();
  expect(bar).toBeTruthy();
  expect(box.y + box.height).toBeLessThanOrEqual(bar.y + 2);
  await page.keyboard.press('Escape');
  await expect(hint).toBeHidden();
  await page.reload();
  await expect(hint).toBeHidden();
  await page.evaluate(() => localStorage.removeItem('zephyr.pwa.installHint'));
  await page.reload();
  await expect(hint).toBeVisible();
  await hint.locator('.controller-pwa-hint-close').click();
  await expect(hint).toBeHidden();
  await page.locator('#controller-nav [data-target="library"]').click();
  await expect(page.locator('#lb-body')).toContainText('Aurora');
});
