const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 D2c（方案 §7 迁移纪律）：曲库浏览屏的 classic 资产 internal/web/assets/library-browser.js
// （分类网格 / 服务端与本地分页 / 目录下钻 / 搜索耦合 / 批量条 / 嵌套 zephyr-voice-field 接缝）
// 岛化之前，先把它的「屏幕级」契约翻译成浏览器断言，并且先在现行 classic 实现上跑绿。
// 迁入 frontend/packages/library 之后只改了一处：屏幕壳的接缝形状
// （#view > .lb-browser → #view > zephyr-library-browser > .lb-browser，并钉住宿主
// display:contents 以保证布局不变）；其余断言的类名、结构、文案与请求序列一字未改。
// 纯实现细节（lbFrame 栈形状、请求参数装配、云端 live 目录、历史层与网格对齐的算法）
// 留在 vm 测试里——它们现在经 internal/web/vm-assets.cjs 加载岛源，仍旧跑真引擎。
//
// 数据面（scripts/e2e-server.sh 已核实）：一个本地音乐源（共享名 E2E）+ 根目录三首无标签 WAV，
// 因此专辑墙是 3 张「未识别｜X」卡、艺术家索引只有 1 位「未知艺术家」（首字母 #）、
// 作曲家与风格索引为空、年份只有一行「未知年份」；没有 cloud/webdav 源，live 目录契约不在此复现。

const LIB_TABS = ['albums', 'artists', 'tracks', 'genres', 'years', 'composers', 'folders'];
// 面包屑首段取自 LIB_CATEGORIES 的第二项（folders 是 libFolders「文件目录」，与侧栏页签的
// libTabFolders「文件夹」不是同一串），这是岛的 DOM 文案契约之一。
const CRUMBS = {
  albums: '专辑', artists: '艺术家', tracks: '曲目', genres: '风格',
  years: '年份', composers: '作曲家', folders: '文件目录',
};
// albums 是专辑墙网格；artists/composers/genres 共用艺术家索引网格；其余是单列清单。
const GRID = {
  albums: '#lb-body .lb-albums',
  artists: '#lb-body .lb-artist-grid',
  composers: '#lb-body .lb-artist-grid',
  genres: '#lb-body .lb-artist-grid',
  tracks: '#lb-body .lb-list.q-list',
  years: '#lb-body .lb-list.q-list',
  folders: '#lb-body .lb-list.q-list',
};
// 一次重绘「落定」的屏幕级信号：岛把内容铺进 #lb-body 的某个容器（或空态）。
const PAINTED = [
  '#lb-body .lb-albums .lb-album', '#lb-body .lb-artist-grid .lb-artist-tile',
  '#lb-body .lb-list.q-list .q-row', '#lb-body .empty',
].join(', ');

const libTab = (page, tab) => page.locator(`#nav [data-act="xp-lib-tab"][data-tab="${tab}"]`);
const crumbs = page => page.locator('#lb-header .lb-title-crumbs > .lb-crumbs > :is(button, .current)');
const currentCrumb = page => page.locator('#lb-header .lb-crumbs > .current');

// 网格页签的 page_size 由实测列数决定（lbAlignGrid 会对同一帧重发一次），所以「最后一次
// browse 请求」才是当前屏真正兑现的那一次；录制器必须在导航之前挂上。
function watchBrowse(page) {
  if (page.__browse) return page.__browse;
  const log = [];
  page.on('request', request => {
    const url = new URL(request.url());
    if (url.pathname !== '/api/v1/library/browse') return;
    log.push(Object.fromEntries(url.searchParams.entries()));
  });
  page.__browse = log;
  return log;
}

async function lastBrowseParams(page) {
  const log = watchBrowse(page);
  await expect.poll(() => log.length, { timeout: 15_000 }).toBeGreaterThan(0);
  return log[log.length - 1];
}

async function untilBrowse(page, before, match) {
  const log = watchBrowse(page);
  await expect.poll(() => log.slice(before).filter(match).length, { timeout: 15_000 }).toBeGreaterThan(0);
  const fresh = log.slice(before).filter(match);
  return fresh[fresh.length - 1];
}

async function openLibrary(page, tab = 'albums') {
  const log = watchBrowse(page);
  await openConsole(page);
  const before = log.length;
  await libTab(page, tab).click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator(PAINTED).first()).toBeVisible();
  await expect(page.locator('#lb-total')).not.toBeEmpty();
  return { before, params: log[log.length - 1] };
}

// 等一次分类切换落定（页签之间切换复用 openLibrary 的等待语义）。
async function switchTab(page, tab) {
  const log = watchBrowse(page);
  const before = log.length;
  await libTab(page, tab).click();
  await expect(page.locator(PAINTED).first()).toBeVisible();
  return before;
}

// 网格对齐的补发请求（lbAlignGrid）在首屏之后才到达，所以要静置一会儿再断言
// 「没有新增取数」；返回静置后的请求条数作为基线。
async function settle(page, ms = 800) {
  await page.waitForTimeout(ms);
  return watchBrowse(page).length;
}

test('曲库首屏渲染岛骨架、面包屑标题与总数文案', async ({ page }) => {
  const { params } = await openLibrary(page, 'albums');
  expect(params.category).toBe('albums');

  // 接缝换了形状：app.js 的 shellLibrary 只产出岛宿主 <zephyr-library-browser>，
  // .card.lb-browser 与三个区域由 LibraryBrowser.svelte 在宿主里铺出来。宿主本身
  // display:contents（岛包 islands.css 的唯一曲库规则），布局上等于不存在。
  await expect(page.locator('#view > zephyr-library-browser')).toHaveCount(1);
  await expect(page.locator('zephyr-library-browser > .lb-browser')).toHaveCount(1);
  expect(await page.locator('#view > zephyr-library-browser').evaluate(el => getComputedStyle(el).display)).toBe('contents');
  for (const region of ['#lb-header', '#lb-body', '#lb-pages']) {
    await expect(page.locator(`.lb-browser > ${region}`)).toHaveCount(1);
  }
  // 面包屑即标题：只有一段，当前段是 aria-current 文本而非可点按钮（b4dc73f 起）。
  await expect(crumbs(page)).toHaveCount(1);
  await expect(currentCrumb(page)).toHaveText(CRUMBS.albums);
  await expect(currentCrumb(page)).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#lb-header .page-head > h1')).toHaveClass(/lb-title-crumbs/);
  await expect(page.locator('#lb-header nav.lb-crumbs')).toHaveAttribute('aria-label', '浏览路径');
  await expect(page.locator('#lb-total')).toHaveText('3 项 · 3 首曲目（批量操作包含全部页，仅选择可解码曲目）');
  await expect(page.locator('.lb-album')).toHaveCount(3);
});

test('专辑墙卡片保持封面、勾选与批量条的类名契约', async ({ page }) => {
  await openLibrary(page, 'albums');
  const card = page.locator('.lb-album').first();
  // album-cover-bleed 的两条文本断言在 DOM 上的对应物：封面容器与画布槽位。
  await expect(card.locator('.lb-album-cover .cover.lb-art')).toHaveCount(1);
  await expect(card.locator('.lb-album-cover .al-cnt')).toHaveCount(1);
  await expect(card.locator('button.lb-album-open[data-act="lb-open"]')).toHaveCount(1);
  await expect(card.locator('.lb-album-check input[data-change="lb-album-select"]')).toHaveCount(1);
  await expect(card.locator('.lb-album-meta-row .lb-album-meta')).toHaveCount(1);
  await expect(card.locator('.lb-item-acts [data-act="lb-pick"][data-mode="play"]')).toHaveCount(1);
  // 种子库没有专辑艺术家：卡片退化成「未知艺术家」提示而不是可点链接。
  await expect(card.locator('.lb-album-line .hint')).toHaveText('未知艺术家');
  await expect(card.locator('.lb-artist-link')).toHaveCount(0);

  // 批量条排在网格之前（DOM 顺序契约），且提示指向播放设备口径。
  const order = await page.locator('#lb-body > *').evaluateAll(els => els.map(el => el.className));
  expect(order[0]).toBe('lb-bulk');
  await expect(page.locator('.lb-bulk .b-cnt')).toHaveText('已选 0 首');
  await expect(page.locator('.lb-bulk [data-act="lb-bulk-page"]')).toHaveText('全选本页');

  // 网格页签的列数必须整除请求页大小（lbAlignGrid 的不变量）。
  const params = await lastBrowseParams(page);
  const columns = await page.locator('.lb-albums').evaluate(el =>
    getComputedStyle(el).gridTemplateColumns.split(' ').filter(Boolean).length);
  expect(columns).toBeGreaterThan(0);
  expect(Number(params.page_size) % columns).toBe(0);
});

test('分页条报出区间、跳页输入与首末态禁用', async ({ page }) => {
  await openLibrary(page, 'albums');
  const pager = page.locator('#lb-pages .lb-pagination');
  await expect(pager).toHaveCount(1);
  await expect(pager.locator('.lb-range')).toHaveText('第 1–3 条 / 共 3 条');
  await expect(pager.locator('#lb-page-num')).toHaveValue('1');
  await expect(pager.locator('#lb-page-num')).toHaveAttribute('max', '1');
  await expect(pager.locator('#lb-page-num')).toHaveAttribute('aria-label', '跳转');
  // 单页库：首/上/下/末四个按钮全禁。
  const disabled = await pager.locator('[data-act="lb-page"]').evaluateAll(els => els.map(el => el.disabled));
  expect(disabled).toEqual([true, true, true, true]);

  // 跳页输入走同一条 lb-page-jump：请求重新落到 offset 0。
  const before = watchBrowse(page).length;
  await page.fill('#lb-page-num', '1');
  await page.locator('[data-act="lb-page-jump"]').click();
  const params = await untilBrowse(page, before, p => p.offset === '0');
  expect(params.category).toBe('albums');
  await expect(page.locator('.lb-album')).toHaveCount(3);
});

test('回车在跳页输入与搜索输入上各自触发对应 ACT', async ({ page }) => {
  await openLibrary(page, 'albums');
  const before = watchBrowse(page).length;
  await page.fill('#lb-page-num', '1');
  await page.press('#lb-page-num', 'Enter');
  await untilBrowse(page, before, p => p.offset === '0');

  await page.fill('#lb-search', 'Borealis');
  await page.press('#lb-search', 'Enter');
  const params = await lastBrowseParams(page);
  expect(params.q).toBe('Borealis');
  expect(params.offset).toBe('0');
});

test('七个分类页签各自切换容器、面包屑与请求口径', async ({ page }) => {
  await openLibrary(page, 'albums');
  for (const tab of LIB_TABS) {
    const before = await switchTab(page, tab);
    await expect(currentCrumb(page)).toHaveText(CRUMBS[tab]);
    // 有结果才铺容器；没结果退化成空态，容器一个都不该留下（避免半屏骨架）。
    // 期望形态按播种结果写死，不现读 `.empty` 当前条数：genres 与 composers 是空态，
    // 紧随其后的 years 与 folders 切过去时，switchTab 等的是「四选一里首个可见」，
    // 上一屏那个还没撤干净的旧空态就能让它放行，现读到的 1 会把期望误判成「容器该是 0」，
    // 而新容器随后才铺上——整条用例因此 4 次里红 1 次。两条断言各自重试到落定。
    const blankTab = tab === 'genres' || tab === 'composers';
    await expect(page.locator(GRID[tab])).toHaveCount(blankTab ? 0 : 1);
    await expect(page.locator('#lb-body .empty')).toHaveCount(blankTab ? 1 : 0);
    if (tab === 'albums' || tab === 'tracks' || tab === 'years' || tab === 'folders') {
      const params = await untilBrowse(page, before, p => p.category === tab);
      expect(params.page_size).toBeTruthy();
    }
    if (tab === 'tracks') {
      await expect(page.locator('#lb-body .q-row')).toHaveCount(3);
      const titles = (await page.locator('#lb-body .q-row .q-title').allInnerTexts()).join('|');
      expect(titles).toMatch(/Aurora/);
      expect(titles).toMatch(/Cirrus/);
      // 曲目行的批量勾选挂在 lb-select 上。
      await expect(page.locator('#lb-body .q-row input[data-change="lb-select"]')).toHaveCount(3);
    }
    if (tab === 'years') await expect(page.locator('#lb-body .lb-name')).toHaveText('未知年份');
    if (tab === 'folders') await expect(page.locator('#lb-body .lb-name')).toHaveText('E2E');
    if (tab === 'artists') {
      await expect(page.locator('#lb-body .lb-artist-tile')).toHaveCount(1);
      await expect(page.locator('#lb-total')).toHaveText('1 位艺术家 · 匹配 1 位');
    }
    if (tab === 'genres') await expect(page.locator('#lb-total')).toHaveText('0 个风格 · 匹配 0 个');
    if (tab === 'composers') await expect(page.locator('#lb-total')).toHaveText('0 位作曲家 · 匹配 0 位');
  }
});

test('工具栏随页签给出各自的排序、范围与口径选择器', async ({ page }) => {
  await openLibrary(page, 'albums');
  const sorts = page.locator('#lb-header select[data-change="lb-sort"] option');
  const fields = page.locator('#lb-header select[data-change="lb-field"] option');
  await expect(sorts).toHaveCount(7);
  await expect(sorts.first()).toHaveText('添加时间');
  await expect(fields).toHaveCount(3);
  await expect(fields.first()).toHaveText('专辑 / 艺术家');
  await expect(page.locator('#lb-header select[data-change="lb-sort"]')).toHaveValue('added');
  await expect(page.locator('#lb-header select[data-change="lb-field"]')).toHaveValue('all');
  await expect(page.locator('#lb-header select[data-change="lb-artist-mode"]')).toHaveCount(0);
  // 专辑墙刻意不给「全部结果」两键（整库口径由批量条承担），曲目页签才有。
  await expect(page.locator('#lb-header .lb-summary [data-act="lb-all"]')).toHaveCount(0);

  await switchTab(page, 'years');
  await expect(page.locator('#lb-header select[data-change="lb-sort"] option')).toHaveCount(4);
  await expect(fields).toHaveCount(1);
  await expect(fields.first()).toHaveText('年代 / 年份');
  await expect(page.locator('#lb-search')).toHaveAttribute('placeholder', '如 1980、1985 或 1980–1989');

  await switchTab(page, 'artists');
  await expect(page.locator('#lb-header select[data-change="lb-sort"] option')).toHaveCount(1);
  await expect(page.locator('#lb-header select[data-change="lb-artist-mode"]')).toHaveCount(1);
  await expect(page.locator('#lb-header select[data-change="lb-artist-mode"] option')).toHaveCount(2);
  await expect(page.locator('#lb-header .lb-summary [data-act="lb-all"]')).toHaveCount(2);
});

test('排序选择与方向按钮改变请求口径', async ({ page }) => {
  const { before } = await openLibrary(page, 'albums');
  expect((await lastBrowseParams(page)).sort).toBe('added');
  // 默认排序的初始方向由 lbDefaultDirection 决定（albums+added 为降序）。
  expect((await lastBrowseParams(page)).direction).toBe('desc');

  await page.selectOption('#lb-header select[data-change="lb-sort"]', 'plays');
  let params = await untilBrowse(page, before, p => p.sort === 'plays');
  expect(params.direction).toBe('desc');
  await expect(page.locator('[data-act="lb-direction"]')).toHaveAttribute('aria-label', '降序 ↓');

  await page.locator('[data-act="lb-direction"]').click();
  params = await lastBrowseParams(page);
  expect(params.direction).toBe('asc');
  await expect(page.locator('[data-act="lb-direction"]')).toHaveAttribute('aria-label', '升序 ↑');

  // 搜索范围选择器同样直接进请求。
  const fBefore = watchBrowse(page).length;
  await page.selectOption('#lb-header select[data-change="lb-field"]', 'album');
  params = await untilBrowse(page, fBefore, p => p.field === 'album');
  expect(params.category).toBe('albums');

  // 随机排序把方向按钮换成重新洗牌，并带上 seed。
  await page.selectOption('#lb-header select[data-change="lb-sort"]', 'random');
  await expect(page.locator('[data-act="lb-reshuffle"]')).toHaveCount(1);
  await expect(page.locator('[data-act="lb-direction"]')).toHaveCount(0);
  params = await lastBrowseParams(page);
  expect(params.sort).toBe('random');
  expect(params.seed).toBeTruthy();
});

test('搜索受控于 ACT 口径，并与全局搜索框互相镜像', async ({ page }) => {
  await openLibrary(page, 'albums');
  const before = await settle(page);
  const search = page.locator('#lb-search');
  await expect(search).toHaveAttribute('type', 'search');
  await expect(search).toHaveAttribute('aria-label', '搜索音乐库');
  expect((await lastBrowseParams(page)).q).toBe('');

  // 在曲库输入框里逐字敲只写进当前帧的 query，不直接取数（取数由 ACT["lb-search"] 发起）。
  await search.fill('Cirrus');
  expect(await page.evaluate(() => lbFrame().query.q)).toBe('Cirrus');
  expect(watchBrowse(page).length).toBe(before);

  // 全局搜索框才是防抖入口：主干 onInput → S.search → libraryBrowserSearch → 300ms 后取数，
  // 重绘后两个输入框落到同一个词。
  const gs = page.locator('#global-search');
  await gs.fill('Borealis');
  const params = await untilBrowse(page, before, p => p.q === 'Borealis');
  expect(params.q).toBe('Borealis');
  // 防抖入口把页码复位到第 1 页（libraryBrowserSearch 的口径），并保留当前分类。
  expect(params.page).toBe('1');
  expect(params.category).toBe('albums');
  await expect(search).toHaveValue('Borealis');
  expect(await page.evaluate(() => S.search)).toBe('Borealis');
  await expect(page.locator('.lb-album')).toHaveCount(1);

  // 放大镜按钮走同一条 ACT["lb-search"]；无匹配结果也不崩，仍然报总数。
  const empty1 = watchBrowse(page).length;
  await search.fill('zzz-no-such-track');
  await page.locator('.lb-go[data-act="lb-search"]').click();
  await untilBrowse(page, empty1, p => p.q === 'zzz-no-such-track');
  await expect(page.locator('#lb-body .empty')).toHaveCount(1);
  await expect(page.locator('#lb-total')).toHaveText('0 项 · 0 首曲目（批量操作包含全部页，仅选择可解码曲目）');
  await expect(gs).toHaveValue('zzz-no-such-track');
});

test('手机端搜索展开保持焦点并把放大镜变成提交键', async ({ page }) => {
  // .lb-search-toggle 只在 640px 以下的手机工具栏出现（library-browser.css 的折叠规则），
  // 此时侧栏收成抽屉，改走底栏的曲库入口。
  await page.setViewportSize({ width: 420, height: 820 });
  const log = watchBrowse(page);
  await page.goto('/');
  await expect(page.locator('#controller-nav')).toBeVisible();
  await page.locator('#controller-nav [data-act="controller-nav"][data-target="library"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator(PAINTED).first()).toBeVisible();
  expect(log.length).toBeGreaterThan(0);
  const toolbar = page.locator('#lb-header .lb-toolbar');
  await expect(toolbar).toHaveClass(/toolbar/);
  await expect(toolbar).not.toHaveClass(/search-open/);
  // 折叠态下输入框与文字「搜索」按钮一起被 CSS 收起，只剩放大镜。
  await expect(page.locator('#lb-search')).not.toBeVisible();
  const toggle = page.locator('.lb-search-toggle[data-act="lb-search-toggle"]');
  await expect(toggle).toBeVisible();
  await expect(toggle).toHaveAttribute('aria-expanded', 'false');
  await expect(toggle).toHaveAttribute('aria-label', '展开搜索');

  await toggle.click();
  await expect(toolbar).toHaveClass(/search-open/);
  const submit = page.locator('.lb-search-toggle[data-act="lb-search"]');
  await expect(submit).toHaveAttribute('aria-expanded', 'true');
  await expect(submit).toHaveAttribute('aria-label', '搜索');
  await expect.poll(() => page.evaluate(() => document.activeElement && document.activeElement.id)).toBe('lb-search');

  // 展开态下同一枚图标变成提交键，点它等价于点「搜索」。
  const before = watchBrowse(page).length;
  await page.fill('#lb-search', 'Borealis');
  await submit.click();
  await untilBrowse(page, before, p => p.q === 'Borealis');
  expect((await lastBrowseParams(page)).q).toBe('Borealis');
});

test('目录页签可下钻到来源、切换子目录口径并退回', async ({ page }) => {
  const { before } = await openLibrary(page, 'folders');
  // 来源层没有递归开关（它只在具体的源层里描述「含子目录」）。
  await expect(page.locator('[data-change="lb-recursive"]')).toHaveCount(0);
  await expect(page.locator('#lb-body .lb-name')).toHaveText('E2E');

  await page.locator('#lb-body .lb-name[data-act="lb-open"]').click();
  await expect(crumbs(page)).toHaveCount(2);
  await expect(currentCrumb(page)).toHaveText('E2E');
  await expect(page.locator('#lb-body .q-row')).toHaveCount(3);
  let params = await untilBrowse(page, before, p => p.source_id && p.category === 'folders');
  expect(params.source_id).toMatch(/^mnt-/);
  expect(params.directory).toBe('');
  expect(params.recursive).toBe('false');
  // 目录行的副标题是相对路径（trackRow 的 extra 口径）。
  await expect(page.locator('#lb-body .q-row .q-extra').first()).toContainText('.wav');

  // 「搜索子目录」是 CHG 口径：勾上后重发同一层并带 recursive=true。
  const recursive = page.locator('#lb-header [data-change="lb-recursive"]');
  await expect(recursive).toHaveCount(1);
  const mid = watchBrowse(page).length;
  await recursive.check();
  params = await untilBrowse(page, mid, p => p.recursive === 'true');
  expect(params.source_id).toBeTruthy();
  await expect(recursive).toBeChecked();

  await recursive.uncheck();
  await untilBrowse(page, mid, p => p.recursive === 'false');
  await expect(crumbs(page)).toHaveCount(2);

  // 退回第一段：栈被截短，请求回到来源层（不带 source_id 的目录列表）。
  await crumbs(page).nth(0).click();
  await expect(crumbs(page)).toHaveCount(1);
  await expect(currentCrumb(page)).toHaveText(CRUMBS.folders);
  await expect(page.locator('#lb-body .lb-name')).toHaveText('E2E');
});

test('专辑卡片交给主干详情页层并可原路退回曲库墙', async ({ page }) => {
  await openLibrary(page, 'albums');
  const first = page.locator('.lb-album-open').first();
  const album = await first.getAttribute('data-album');
  expect(album).toMatch(/未识别/);
  await first.click();
  // 专辑详情层由 app.js 的 ALB 簇接管同一片岛区域：工具栏让位给返回行。
  const back = page.locator('#lb-header [data-act="album-page-back"]');
  await expect(back).toHaveCount(1);
  await expect(page.locator('#lb-header .lb-toolbar')).toHaveCount(0);
  await expect(page.locator('#lb-body .q-row').first()).toBeVisible();

  await back.click();
  await expect(page.locator('#lb-header .lb-toolbar')).toHaveCount(1);
  await expect(crumbs(page)).toHaveCount(1);
  await expect(page.locator('.lb-album')).toHaveCount(3);
});

test('批量条按当前页选择专辑并可清空', async ({ page }) => {
  await openLibrary(page, 'albums');
  await page.locator('[data-act="lb-bulk-page"]').click();
  await expect(page.locator('.lb-bulk .b-cnt')).toHaveText('已选 3 张专辑');
  await expect(page.locator('.lb-album.selected')).toHaveCount(3);
  await expect(page.locator('.lb-album-check input')).toHaveCount(3);
  await expect(page.locator('.lb-album-check input').first()).toBeChecked();
  // 选中后才出现的入队/下一首/替换三键；专辑页签不给「加入列表」。
  for (const act of ['lb-bulk-enqueue', 'lb-bulk-next', 'lb-bulk-replace']) {
    await expect(page.locator(`[data-act="${act}"]`)).toHaveCount(1);
  }
  await expect(page.locator('[data-act="lb-bulk-playlist"]')).toHaveCount(0);

  // 原生 checkbox 被 CSS 收在 label 里（视觉隐藏），点 label 才是用户的取消勾选动作。
  await page.locator('.lb-album-check').first().click();
  await expect(page.locator('.lb-bulk .b-cnt')).toHaveText('已选 2 张专辑');
  await expect(page.locator('.lb-album.selected')).toHaveCount(2);

  await page.locator('[data-act="lb-bulk-clear"]').click();
  await expect(page.locator('.lb-album.selected')).toHaveCount(0);
  await expect(page.locator('.lb-bulk .b-cnt')).toHaveText('已选 0 首');
});

test('艺术家首字母方块、索引条目与本地分页不产生额外请求', async ({ page }) => {
  await openLibrary(page, 'artists');
  const before = watchBrowse(page).length;
  // 全部 + 26 字母 + 0-9 + # = 29 块，默认「全部」按下。
  const tiles = page.locator('.lb-initials .lb-index-tile');
  await expect(tiles).toHaveCount(29);
  await expect(tiles.first()).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('#lb-header .lb-initials')).toHaveAttribute('aria-label', '艺术家首字母');
  const card = page.locator('.lb-artist-tile');
  await expect(card).toHaveCount(1);
  await expect(card.locator('.lb-artist-mono')).toHaveText('#');
  await expect(card.locator('strong.truncate')).toHaveText('未知艺术家');
  await expect(card.locator('.hint')).toHaveText('3 首');

  // 点首字母只是本地切片（艺术家索引没有服务端分页）。
  await page.locator('.lb-index-tile[data-initial="#"]').click();
  await expect(page.locator('.lb-index-tile[data-initial="#"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(card).toHaveCount(1);
  await page.locator('.lb-index-tile[data-initial="A"]').click();
  await expect(page.locator('#lb-body .lb-artist-tile')).toHaveCount(0);
  await expect(page.locator('#lb-body .empty')).toHaveCount(1);
  await page.locator('.lb-index-tile[data-initial=""]').click();
  await expect(card).toHaveCount(1);
  expect(watchBrowse(page).length).toBe(before);

  // 索引表只有一个条目，分页条仍报出区间与页码。
  const pager = page.locator('#lb-pages .lb-pagination');
  await expect(pager.locator('.lb-range')).toHaveText('第 1–1 条 / 共 1 条');
  await expect(pager.locator('#lb-artist-page-num')).toHaveValue('1');
});

test('艺术家索引条目下钻到该艺术家的专辑并留两级面包屑', async ({ page }) => {
  const { before } = await openLibrary(page, 'artists');
  await page.locator('.lb-artist-tile[data-act="lb-artist-open"]').click();
  await expect(crumbs(page)).toHaveCount(2);
  // lb-artist-open 是在「艺术家」页签自己的帧栈上压一层，第一段仍是艺术家索引。
  await expect(crumbs(page).nth(0)).toHaveText(CRUMBS.artists);
  await expect(crumbs(page).nth(1)).toHaveText('未知艺术家');
  await expect(crumbs(page).nth(0)).toBeEnabled();
  const params = await untilBrowse(page, before, p => p.category === 'albums' && p.artist === '');
  expect(params.artist_mode).toBe('album');
  await expect(page.locator(GRID.albums)).toHaveCount(1);

  // 退回第一段：栈被截短，艺术家索引按 TTL 就地重绘，不再取数。
  const settled = await settle(page);
  await crumbs(page).nth(0).click();
  await expect(crumbs(page)).toHaveCount(1);
  await expect(currentCrumb(page)).toHaveText(CRUMBS.artists);
  await expect(page.locator(GRID.artists)).toHaveCount(1);
  expect(watchBrowse(page).length).toBe(settled);
});

test('岛的每次重绘都在标记内嵌套 zephyr-voice-field 并重装语音麦克风', async ({ page }) => {
  await page.addInitScript(() => {
    window.__recs = [];
    class FakeRec {
      constructor() { this.lang = ''; window.__recs.push(this); window.__lastRec = this; }
      start() {}
      stop() { setTimeout(() => this.onend && this.onend(), 0); }
      fire(text) { this.onresult({ resultIndex: 0, results: Object.assign([{ 0: { transcript: text }, isFinal: true }], { length: 1, resultIndex: 0 }) }); }
    }
    window.SpeechRecognition = FakeRec;
  });
  await openLibrary(page, 'albums');

  // 宿主元素是 .lb-query 的直接子节点，输入住在宿主里面（岛的模板契约）。
  const host = page.locator('#lb-header .lb-query > zephyr-voice-field');
  await expect(host).toHaveCount(1);
  await expect(host.locator('input#lb-search')).toHaveCount(1);
  // VoiceField 岛接管宿主后补上装饰类与兄弟按钮。
  await expect(page.locator('.voice-field:has(#lb-search) .voice-btn')).toHaveCount(1);
  await expect(page.locator('#lb-search').locator('xpath=ancestor::*[1]')).toHaveClass(/voice-field/);

  // 换排序触发整段表头重绘：麦克风槽位必须随新 DOM 重新出现，不能只剩裸输入框。
  const before = watchBrowse(page).length;
  await page.selectOption('#lb-header select[data-change="lb-sort"]', 'name');
  await untilBrowse(page, before, p => p.sort === 'name');
  await expect(page.locator('#lb-header .lb-query > zephyr-voice-field input#lb-search')).toHaveCount(1);
  await expect(page.locator('.voice-field:has(#lb-search) .voice-btn')).toHaveCount(1);

  // 换分类同样重建表头。
  await switchTab(page, 'tracks');
  await expect(page.locator('#lb-header .lb-query > zephyr-voice-field input#lb-search')).toHaveCount(1);
  await expect(page.locator('.voice-field:has(#lb-search) .voice-btn')).toHaveCount(1);

  // 听写落字要等会话结束（stop → onend → change）才经 ACT["lb-search"] 进请求。
  const mid = watchBrowse(page).length;
  await page.locator('.voice-field:has(#lb-search) .voice-btn').click();
  await page.evaluate(() => window.__lastRec.fire('Aurora'));
  await expect(page.locator('#lb-search')).toHaveValue('Aurora');
  expect(watchBrowse(page).length).toBe(mid);
  await page.evaluate(() => window.__lastRec.stop());
  await untilBrowse(page, mid, p => p.q === 'Aurora');
  expect((await lastBrowseParams(page)).q).toBe('Aurora');
});

test('换语言就地重绘文案而不重新取数', async ({ page }) => {
  await openLibrary(page, 'albums');
  const cardCount = await page.locator('.lb-album').count();
  const order = await page.locator('#lb-body > *').evaluateAll(els => els.map(el => el.className));
  const before = await settle(page);
  await expect(currentCrumb(page)).toHaveText('专辑');

  await page.evaluate(() => I18n.setPreference('en'));
  await expect(currentCrumb(page)).toHaveText('Albums', { timeout: 15_000 });
  await expect(page.locator('#lb-total')).toContainText(/Items: 3 · Tracks: 3/);
  await expect(page.locator('#lb-search')).toHaveAttribute('placeholder', 'Search this category…');
  await expect(page.locator('[data-act="lb-bulk-page"]')).toHaveText('Select this page');
  await expect(page.locator('.lb-album')).toHaveCount(cardCount);
  expect(await page.locator('#lb-body > *').evaluateAll(els => els.map(el => el.className))).toEqual(order);
  expect(watchBrowse(page).length).toBe(before);

  await page.evaluate(() => I18n.setPreference('server'));
  await expect(currentCrumb(page)).toHaveText('专辑', { timeout: 15_000 });
  await expect(page.locator('#lb-total')).toHaveText('3 项 · 3 首曲目（批量操作包含全部页，仅选择可解码曲目）');
});

test('主干仍按桥接符号驱动曲库屏（全局函数、ACT 与 CHG 齐备）', async ({ page }) => {
  await openLibrary(page, 'albums');
  const shape = await page.evaluate(() => ({
    LB: typeof LB,
    lbState: typeof lbState,
    lbFrame: typeof lbFrame,
    lbT: typeof lbT,
    shellLibraryBrowser: typeof shellLibraryBrowser,
    refreshLibraryBrowser: typeof refreshLibraryBrowser,
    paintLibraryBrowserHeader: typeof paintLibraryBrowserHeader,
    paintLibraryBrowserItems: typeof paintLibraryBrowserItems,
    lbGridResized: typeof lbGridResized,
    lbPageSize: typeof lbPageSize,
    lbLiveKind: typeof lbLiveKind,
    lbDefaultAlbumsQuery: typeof lbDefaultAlbumsQuery,
    libraryBrowserLanguageChanged: typeof libraryBrowserLanguageChanged,
    libraryBrowserSearch: typeof libraryBrowserSearch,
    openLibraryTab: typeof openLibraryTab,
    openLibraryAlbum: typeof openLibraryAlbum,
    openArtistAlbums: typeof openArtistAlbums,
  }));
  expect(Object.entries(shape).filter(([k, v]) => k !== 'LB' && v !== 'function').map(([k]) => k)).toEqual([]);
  expect(shape.LB).toBe('object');
  const handlers = await page.evaluate(() => ({
    acts: ['lb-open', 'lb-back', 'lb-crumbs-toggle', 'lb-page', 'lb-page-jump', 'lb-direction', 'lb-reshuffle', 'lb-search',
      'lb-search-toggle', 'lb-initial', 'lb-artist-page', 'lb-artist-jump', 'lb-artist-open', 'lb-artist-albums',
      'lb-pick', 'lb-all', 'lb-bulk-page', 'lb-bulk-clear', 'lib-refresh'].map(k => typeof ACT[k]),
    chgs: ['lb-select', 'lb-album-select', 'lb-field', 'lb-sort', 'lb-recursive', 'lb-artist-mode'].map(k => typeof CHG[k]),
  }));
  expect(handlers.acts.every(t => t === 'function'), `missing ACT handlers: ${handlers.acts.join(',')}`).toBe(true);
  expect(handlers.chgs.every(t => t === 'function'), `missing CHG handlers: ${handlers.chgs.join(',')}`).toBe(true);
  // 刷新键经岛对 lib-refresh 的包装落回主干处理器：再取一次同一屏。
  const refreshed = await settle(page);
  await page.locator('#lb-header [data-act="lib-refresh"]').click();
  await expect.poll(() => watchBrowse(page).length, { timeout: 15_000 }).toBeGreaterThan(refreshed);
  await expect(page.locator('.lb-album')).toHaveCount(3);
});

test('离开再回到曲库会重建宿主区域并按当前页签取数', async ({ page }) => {
  const log = watchBrowse(page);
  await openConsole(page);
  await libTab(page, 'albums').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator(PAINTED).first()).toBeVisible();
  await expect(page.locator('#lb-header')).toHaveCount(1);
  const first = log.length;

  // 离开时整段 #view 被别的壳替换，区域随之消失；回来时岛重新挂载并再次取数。
  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');
  await expect(page.locator('#lb-header')).toHaveCount(0);
  await libTab(page, 'albums').click();
  await expect(page.locator('#lb-header')).toHaveCount(1);
  await expect(page.locator('#lb-total')).not.toBeEmpty();
  expect(log.length).toBeGreaterThan(first);
});
