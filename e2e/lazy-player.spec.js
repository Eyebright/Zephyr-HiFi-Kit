const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 island-player 切块先行件（2027-01-01，计划第二批）：播放器控制台引擎退出
// /dist/islands.js 的 boot 同步面，改由 islands.js 模块体求值即动态导入的
// /dist/island-player.js 携带。这里钉住切块本身的三条网络/时序契约：
//   ① islands.js 的响应体里不再有引擎 ACT 探针（切块不是换注释的空话）；
//   ② 第二岛每次页面加载恰好抓一次，此后任何分区往返都不重取（boot-kick 是一次性的）；
//   ③ 引擎落地后播放条的 .pb-sleep-slot 占位槽被补成真实睡眠浮层 #pb-sleep-wrap，
//      主干 islandPlayerReady() 就位可等。
// 开屏行为本身（#ply-body 渲染、传输键、拖排）不在这里重钉，player.spec.js 的
// 27 例照常全跑，正是「切时序不切契约」的回归面。

const ISLANDS = '/dist/islands.js';
const PLAYER = '/dist/island-player.js';

test('the player engine rides its own island, fetched once by the boot kick', async ({ page }) => {
  const bodies = {};
  let playerFetches = 0;
  page.on('response', async res => {
    const pathname = new URL(res.url()).pathname;
    if (pathname === PLAYER) playerFetches += 1;
    if (pathname === ISLANDS || pathname === PLAYER) {
      bodies[pathname] = await res.text().catch(() => '');
    }
  });

  await openConsole(page);
  expect(bodies[ISLANDS], 'islands.js must no longer ship the player console engine').not.toContain('"sleep-set"');
  expect(bodies[PLAYER], 'the second island carries the engine').toContain('"sleep-set"');
  expect(playerFetches, 'the boot kick fetches the second island exactly once').toBe(1);

  // 桥在位：主干 openPlayerLazy 等的就是这个 promise 工厂。
  expect(await page.evaluate(() => typeof islandPlayerReady)).toBe('function');

  // 占位槽补挂：引擎求值后播放条拿到真实睡眠浮层，槽位清零。
  await expect(page.locator('#pb-sleep-wrap')).toHaveCount(1);
  await expect(page.locator('.pb-sleep-slot')).toHaveCount(0);

  // 分区往返不重取第二岛（LAZY_BUNDLES 的 memo 语义与它无关，这里钉的是岛自身的单次抓取）。
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="favorites"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
  await page.waitForTimeout(1500); // 跨过至少一轮 playback 秒轮询，证明轮询链也不触发重取
  expect(playerFetches, 'navigating and polling never re-fetch the island').toBe(1);
});

test('the eager script chain stays free of the split island and the sleep control works', async ({ page }) => {
  // 第二岛不许进 index.html 的静态标签——进了就等于把切片请回关键路径，bootsize
  // 门只扫静态引用，这一半必须靠本用例兜住。注释里出现文件名是刻意的事后说明，
  // 所以只钉 script/link 形态。
  const html = await page.goto('/').then(res => res.text());
  expect(html).not.toMatch(/<(?:script[^>]+src|link[^>]+href)="\/dist\/island-player/);

  await openConsole(page);
  await expect(page.locator('#pb-sleep-wrap')).toHaveCount(1);
  // 种子环境未必有在连设备，浮层可能是禁用态；这里验的是引擎握手三件套：
  // sleep-set/sleep-cancel ACT 键随第二岛注册、菜单铺出四个时长项、
  // 每秒的 paintSleepPopover 已按连接态回写过 data-disabled。
  await page.evaluate(() => islandPlayerReady());
  const probes = await page.evaluate(() => {
    const wrap = document.getElementById("pb-sleep-wrap");
    return {
      act: typeof ACT["sleep-set"] === "function" && typeof ACT["sleep-cancel"] === "function",
      items: document.querySelectorAll("#pb-sleep-wrap [data-act=\"sleep-set\"]").length,
      disabled: wrap ? wrap.dataset.disabled : ""
    };
  });
  expect(probes.act, "the sleep ACT keys register when the island lands").toBe(true);
  expect(probes.items, "the backfilled popover carries the four timer entries").toBe(4);
  expect(["0", "1"], "the engine repaint writes the connection state").toContain(probes.disabled);
});
