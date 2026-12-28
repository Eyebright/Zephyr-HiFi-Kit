const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 D3（方案 §7 迁移纪律）：手机端播放导航（controller.js）岛化之前，先把它的
// 行为钉成浏览器级契约。下面每一条都对应 internal/web/controller.test.cjs 里的一条
// vm 断言或 experience.js 的跨资产桥接，必须先在现行 classic 实现上跑绿，
// 再迁移到 frontend/packages/control/ControllerNav.svelte，断言一字不改。
const NAV_TARGETS = ['overview', 'library', 'devices', 'playlists'];

const navButton = (page, target) =>
  page.locator(`#controller-nav [data-act="controller-nav"][data-target="${target}"]`);

// 底栏按钮的 data-target 顺序，等价于旧 vm 测试对 innerHTML 的 matchAll 扫描。
const navTargets = page =>
  page.locator('#controller-nav [data-act="controller-nav"]').evaluateAll(els => els.map(el => el.dataset.target));

// aria-current="page" 的按钮集合 —— 「只镜像当前页签」这条不变量的落点。
const currentTargets = page =>
  page.locator('#controller-nav [data-act="controller-nav"][aria-current="page"]').evaluateAll(els => els.map(el => el.dataset.target));

const navTexts = page =>
  page.locator('#controller-nav [data-act="controller-nav"] span').evaluateAll(els => els.map(el => el.textContent));

const viewOf = page => page.locator('#view').getAttribute('data-view');

// 手机视口下底栏才可见可点；侧栏此时是抽屉，所以不能复用 openConsole 的 #nav 断言。
async function openPhone(page) {
  await page.goto('/');
  await expect(page.locator('#controller-nav')).toBeVisible();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
}

test('底栏渲染四个目标、无障碍标签与图标，且投送页签已下线', async ({ page }) => {
  await openConsole(page);
  await expect.poll(() => navTargets(page)).toEqual(NAV_TARGETS);
  await expect(page.locator('#controller-nav')).toHaveAttribute('aria-label', '手机播放导航');
  for (const target of NAV_TARGETS) {
    await expect(navButton(page, target)).toHaveCount(1);
    // 图标来自主干 icon()：每个按钮一个 aria-hidden 的 svg，文字在 span 里。
    await expect(navButton(page, target).locator('svg.ic[aria-hidden="true"]')).toHaveCount(1);
    await expect(navButton(page, target).locator('span')).toContainText(/\S/);
  }
  // 旧 vm 测试的两条「必须不存在」断言：投送页签连同它的 ACT 处理器一起消失了。
  await expect(page.locator('#controller-nav [data-target="cast"]')).toHaveCount(0);
  expect(await page.evaluate(() => typeof ACT['controller-cast'])).toBe('undefined');
});

test('激活态只镜像当前视图与当前曲库页签', async ({ page }) => {
  await openConsole(page);
  expect(await currentTargets(page)).toEqual(['overview']);

  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  expect(await currentTargets(page)).toEqual(['library']);

  // 播放列表是曲库里的独立页签：它激活时「曲库」必须让位，两个不能同时亮。
  const playlists = page.locator('#nav [data-act="xp-playlists-toggle"]');
  await playlists.click();
  await playlists.click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  expect(await currentTargets(page)).toEqual(['playlists']);
  await expect(navButton(page, 'library')).not.toHaveAttribute('aria-current', 'page');
  await expect(navButton(page, 'playlists').locator('span')).toHaveText('播放列表');

  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  expect(await currentTargets(page)).toEqual(['overview']);
});

test('标签文案转义主干字典，语言切换后即时更新', async ({ page }) => {
  await openConsole(page);
  expect(await navTexts(page)).toEqual(['主页', '曲库', '播放设备', '播放列表']);
  await page.evaluate(() => I18n.setPreference('en'));
  await expect.poll(() => navTexts(page), { timeout: 15000 }).toEqual(['Home', 'Library', 'Devices', 'Playlists']);
  await expect(page.locator('#controller-nav')).toHaveAttribute('aria-label', 'Playback navigation');
});

test('侧栏设备组文案走 controllerT 桥，主干缺桥时整组让位', async ({ page }) => {
  await openConsole(page);
  const devicesEntry = page.locator('#nav [data-act="xp-devices-toggle"] span').first();
  await expect(devicesEntry).toHaveText('播放设备');
  // 主干只按名字探测桥接函数存在性（experience.js 的 typeof controllerT === "function"
  // 守卫），不感知实现位置：岛化前后都必须解析到函数。
  expect(await page.evaluate(() => [typeof controllerT, typeof controllerNav]))
    .toEqual(['function', 'function']);
  await page.evaluate(() => I18n.setPreference('en'));
  await expect(devicesEntry).toHaveText('Devices', { timeout: 15000 });
});

test.describe('手机视口', () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test('点击底栏路由到主页/曲库/播放列表/播放设备', async ({ page }) => {
    await openPhone(page);

    await navButton(page, 'library').click();
    await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
    expect(await page.evaluate(() => S.libTab)).toBe('albums');
    expect(await currentTargets(page)).toEqual(['library']);

    await navButton(page, 'playlists').click();
    await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
    expect(await page.evaluate(() => S.libTab)).toBe('playlists');
    expect(await currentTargets(page)).toEqual(['playlists']);

    await navButton(page, 'devices').click();
    await expect(page.locator('#view')).toHaveAttribute('data-view', 'devices');
    expect(await currentTargets(page)).toEqual(['devices']);

    await navButton(page, 'overview').click();
    await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
    expect(await currentTargets(page)).toEqual(['overview']);
  });

  test('底栏点击经 ACT 派发并收起移动抽屉', async ({ page }) => {
    await openPhone(page);
    await page.locator('#mobile-nav-toggle').click();
    await expect(page.locator('body')).toHaveClass(/xp-nav-open/);
    // 抽屉打开时 .main 处于 inert，真实点击被浏览器挡下；这里按主干既有契约直接
    // 派发 ACT 键，验证「路由前先关抽屉」这一步仍然成立。
    await page.evaluate(() => ACT['controller-nav']({ target: 'library' }));
    await expect(page.locator('body')).not.toHaveClass(/xp-nav-open/);
    await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  });

  test('侧栏重绘后焦点留在原来的底栏按钮上', async ({ page }) => {
    await openPhone(page);
    await navButton(page, 'devices').focus();
    await page.evaluate(() => renderSidebarNav());
    expect(await page.evaluate(() => document.activeElement?.dataset.target)).toBe('devices');
    // 焦点不在底栏内时，重绘不得抢焦点。
    await page.evaluate(() => document.getElementById('global-search').focus());
    await page.evaluate(() => renderSidebarNav());
    expect(await page.evaluate(() => document.activeElement?.id)).toBe('global-search');
  });

  test('实时轮询重绘不会让底栏退化成空壳', async ({ page }) => {
    await openPhone(page);
    await expect.poll(() => navTargets(page)).toEqual(NAV_TARGETS);
    await page.evaluate(() => renderSidebarNav(true));
    expect(await navTargets(page)).toEqual(NAV_TARGETS);
    expect(await currentTargets(page)).toEqual(['overview']);
  });
});
