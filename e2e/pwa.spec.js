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
  await expect(page.locator('#controller-offline')).toBeVisible();
  await expect(page.locator('#controller-offline')).toContainText(/离线|连接|Offline|offline/);
  await expect(page.locator('#pb-pause')).toBeDisabled();
  await expect(page.locator('#pb-seek')).toBeDisabled();
  await page.screenshot({ path: testInfo.outputPath('offline-shell.png'), animations: 'disabled' });
  await context.setOffline(false);
  await page.reload();
  await expect(page.locator('#controller-offline')).toBeHidden();
  await page.locator('#controller-nav [data-target="library"]').click();
  await expect(page.locator('#lb-body')).toContainText('Aurora');
});
