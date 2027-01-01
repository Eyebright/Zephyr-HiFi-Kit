const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 island-library 切块推广轮二（2027-01-01，计划第二批）：曲库引擎与屏幕壳退出
// /dist/islands.js 的 boot 同步面，改由 /dist/island-library.js 按需携带。与 player 的
// boot-kick 不同，这里钉的是「按需」本身的三条网络/时序契约：
//   ① boot 全程零抓取（曲库不上屏就不占带宽），islands.js 响应体也不再含引擎 ACT 探针；
//   ② 第一次进曲库视图恰好抓一次，占位等待文案在岛落地前可见、落地后被壳替换，
//      此后任何分区往返都不重取；
//   ③ 自定义元素随岛注册：<zephyr-library-browser> 升级后 #lb-header/#lb-body 在文档里。
// 曲库屏内行为不在这里重钉，library.spec.js 照常全跑，正是「切时序不切契约」的回归面。

const ISLANDS = '/dist/islands.js';
const LIBRARY = '/dist/island-library.js';

test('the library engine stays out of the boot surface and loads once on first visit', async ({ page }) => {
  const bodies = {};
  let libraryFetches = 0;
  page.on('response', async res => {
    const pathname = new URL(res.url()).pathname;
    if (pathname === LIBRARY) libraryFetches += 1;
    if (pathname === ISLANDS || pathname === LIBRARY) {
      bodies[pathname] = await res.text().catch(() => '');
    }
  });

  await openConsole(page);
  expect(libraryFetches, 'an on-demand island must not be fetched at boot').toBe(0);
  expect(bodies[ISLANDS], 'islands.js must no longer ship the library engine').not.toContain('"lb-artist-mode"');
  // 桥在位：主干 libraryGated 等的就是这个首次调用才发起抓取的 promise 工厂。
  expect(await page.evaluate(() => typeof islandLibraryReady)).toBe('function');

  // 首次进曲库：恰好一次抓取，屏幕照常铺出。
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator('#lb-header')).toHaveCount(1, { timeout: 15000 });
  expect(bodies[LIBRARY] || '', 'the island carries the engine').toContain('"lb-artist-mode"');
  expect(libraryFetches, 'the first library visit fetches the island exactly once').toBe(1);

  // 分区往返不重取。
  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#lb-header')).toHaveCount(1);
  await page.waitForTimeout(1200); // 跨过一轮 view:main 三秒轮询的前半，证明轮询不触发重取
  expect(libraryFetches, 'navigating and polling never re-fetch the island').toBe(1);
});

test('a held island shows the waiting placeholder, then hands the view over', async ({ page }) => {
  // 把第四岛按住 800ms：等待占位必须真实出现在视图里（不是白屏），岛落地后整壳重画。
  // 注意走 setView 直切（paintViewShell 门控）而非侧栏/底栏入口：后者在切屏前就
  // libraryGated 等岛，视图压根不切，本就不该出现占位——两条路径各钉各的契约。
  await page.route('**/dist/island-library.js', async route => {
    const resp = await route.fetch();
    await new Promise(r => setTimeout(r, 800));
    await route.fulfill({ response: resp });
  });
  await openConsole(page);
  await page.evaluate(() => setView('library'));
  await expect(page.locator('#view .waiting')).toHaveCount(1);
  await expect(page.locator('#lb-header')).toHaveCount(1, { timeout: 15000 });
  await expect(page.locator('#view .waiting')).toHaveCount(0);
  // 元素定义随岛注册：切块后升级时机移到岛求值，重画发生时必须已在位。
  expect(await page.evaluate(() => customElements.get('zephyr-library-browser') !== undefined)).toBe(true);
});

test('a failed island fetch reports and stays retryable on the next visit', async ({ page }) => {
  // islandLazy 的失败复位语义：首次抓取中断 → libraryGated 的 reject 支路弹 err toast、
  // 视图不切；promise 已置空，下一次点曲库重新发起并成功落地。不钉这条，
  // 「boot 期一次网络抖动把曲库永久锁死」的回归没有防线。
  let hits = 0;
  await page.route('**/dist/island-library.js', async route => {
    hits += 1;
    if (hits === 1) return route.abort();
    await route.continue();
  });
  await openConsole(page);
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#view .toast-root .toast.err, #toast-root .toast.err')).toHaveCount(1);
  expect(await page.evaluate(() => S.view)).toBe('overview');
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#lb-header')).toHaveCount(1, { timeout: 15000 });
  expect(hits, 'the retry must re-issue the fetch, not replay a cached rejection').toBe(2);
});
