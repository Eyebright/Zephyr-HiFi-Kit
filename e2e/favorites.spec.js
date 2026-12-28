const { test, expect } = require('@playwright/test');
const { openConsole, openSettings, BASE_URL, ADMIN_NAME, TRACK_TITLES } = require('./lib/harness');

// 阶段 D2c（方案 §7 迁移纪律）：收藏屏的 classic 资产 internal/web/assets/favorites.js
// （概览预览卡 / 收藏页签的曲目清单与专辑墙 / 分页与空尾页回退 / 搜索与嵌套
// zephyr-voice-field 接缝 / 批量条 / 播放栏心形 / 专辑心形同步 / 个人化问候）岛化之前，
// 先把它的「屏幕级」契约翻译成浏览器断言，并且先在现行 classic 实现上跑绿；
// 迁入 frontend/packages/favorites 之后这些断言一个字都不必改。
//
// 纯实现细节（FV.previewSeq / FV.revision / LB.request 竞态守卫、请求参数装配、
// albumSet 同步算法）继续留在 internal/web/favorites.test.cjs 的 vm 形态里——
// 它们经 internal/web/vm-assets.cjs 加载岛源，迁包后仍旧跑真引擎。
//
// 数据面（scripts/e2e-server.sh 已核实）：三首无标签 WAV，专辑名固定为「未识别｜X」、
// 艺术家为空；曲库总共 3 项，而收藏页的 page_size 写死 24，所以「分页 / 空尾页回退 /
// 预览失败卡 / 缺失与不可解码徽标 / 恶意元数据 / 批量全选」这些屏只能用 route 应答喂出来
// （controller.spec.js 已有同样先例）。真实收藏则一律走 API 播种，并在每个用例前清零：
// 收藏是服务端全局状态，workers=1 共用同一个库。

const favTab = page => page.locator('#nav [data-act="xp-lib-tab"][data-tab="favorites"]');
const overview = page => page.locator('#nav [data-act="nav"][data-view="overview"]');
const previewCard = page => page.locator('#ov-favorites');

async function favRequest(request, method, path, body) {
  const res = await request.fetch(BASE_URL + '/api/v1' + path, {
    method, headers: { Origin: BASE_URL }, data: body,
  });
  const text = await res.text();
  let json = null;
  try { json = text ? JSON.parse(text) : null; } catch (e) { /* 非 JSON 应答交给断言报错 */ }
  return { status: res.status(), json, text };
}

async function seededTracks(request) {
  const res = await request.fetch(BASE_URL + '/api/v1/tracks');
  expect(res.status()).toBe(200);
  const all = await res.json();
  const out = {};
  for (const title of TRACK_TITLES) {
    const track = all.find(item => item.title === title);
    expect(track, `种子曲目 ${title} 不在库里`).toBeTruthy();
    out[title] = track;
  }
  return out;
}

async function clearFavorites(request) {
  for (const kind of ['track', 'album']) {
    const list = await favRequest(request, 'GET', `/favorites?kind=${kind}&page=1&page_size=96`);
    expect(list.status, list.text).toBe(200);
    for (const item of list.json.items) {
      const identity = item.kind === 'album'
        ? { kind: 'album', artist: item.artist || '', album: item.album || '' }
        : { kind: 'track', track_id: item.track_id };
      const removed = await favRequest(request, 'DELETE', '/favorites', identity);
      expect(removed.status, removed.text).toBe(200);
    }
    const after = await favRequest(request, 'GET', `/favorites?kind=${kind}&page=1&page_size=96`);
    expect(after.json.total, `清场后仍有 ${kind} 收藏`).toBe(0);
  }
}

async function saveFavorite(request, identity) {
  const res = await favRequest(request, 'PUT', '/favorites', identity);
  expect(res.status, res.text).toBe(200);
  expect(res.json.saved).toBe(true);
}

// 录制收藏接口：屏上「发了什么请求」是本页签最要紧的契约（kind、q、page 的联动）。
function watchFavorites(page) {
  if (page.__favLog) return page.__favLog;
  const log = [];
  page.on('request', req => {
    const url = new URL(req.url());
    if (!url.pathname.startsWith('/api/v1/favorites')) return;
    log.push({
      method: req.method(), path: url.pathname,
      params: Object.fromEntries(url.searchParams.entries()),
    });
  });
  page.__favLog = log;
  return log;
}

async function untilFavorite(page, before, match) {
  const log = watchFavorites(page);
  await expect.poll(() => log.slice(before).filter(match).length, { timeout: 15_000 })
    .toBeGreaterThan(0);
  return log.slice(before).filter(match).pop();
}

// handler(params) 返回 undefined 时放行真实服务，返回对象时按应答渲染。
function mockFavoriteList(page, handler) {
  return page.route('**/api/v1/favorites**', async route => {
    const url = new URL(route.request().url());
    if (url.pathname !== '/api/v1/favorites') return route.fallback();
    const reply = handler(Object.fromEntries(url.searchParams.entries()));
    if (reply === undefined) return route.fallback();
    if (reply.status) return route.fulfill({ status: reply.status, json: reply.json || {} });
    return route.fulfill({ json: reply });
  });
}

// 与 voice.spec.js 同一套假识别器：岛在挂载时才读 window.SpeechRecognition。
function fakeSpeech(page) {
  return page.addInitScript(() => {
    window.__recs = [];
    class FakeRec {
      constructor() {
        this.lang = ''; this.interimResults = false; this.continuous = false;
        this.maxAlternatives = 1; this.stopped = false;
        window.__recs.push(this); window.__lastRec = this;
      }
      start() {}
      stop() {
        this.stopped = true;
        const rec = this;
        setTimeout(() => { if (rec.onend) rec.onend(); }, 0);
      }
      fire(text) {
        const item = { 0: { transcript: text }, isFinal: true };
        this.onresult({ resultIndex: 0, results: Object.assign([item], { length: 1 }) });
      }
      fail(error) { this.onerror({ error }); }
    }
    window.SpeechRecognition = FakeRec;
  });
}

async function openFavoritesTab(page) {
  await openConsole(page);
  await favTab(page).click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator('#lb-body .fav-heading')).toBeVisible();
  await expect(page.locator('#lb-body .fav-heading .chips .chip')).toHaveCount(2);
}

const trackRow = (page, index) => page.locator('#lb-body .fav-list .fav-row').nth(index);

test('概览收藏卡：类型芯片、查看全部与无收藏空态', async ({ page, request }) => {
  await clearFavorites(request);
  watchFavorites(page);
  await openConsole(page);

  // 标题来自 favoriteGreeting()：有昵称时是「{name} 喜欢的音乐」，没有时是「我喜欢的音乐」。
  await expect(previewCard(page).locator('.sec-head .sec-title')).toContainText(/喜欢的音乐/);
  const chips = previewCard(page).locator('.fav-heading .chip');
  await expect(chips).toHaveCount(2);
  await expect(previewCard(page).locator('.fav-heading .chips')).toHaveAttribute('aria-label', '收藏类型');
  await expect(chips.nth(0)).toHaveAttribute('data-kind', 'track');
  await expect(chips.nth(0)).toHaveAttribute('aria-pressed', 'true');
  await expect(chips.nth(0)).toHaveText('曲目');
  await expect(chips.nth(1)).toHaveAttribute('data-kind', 'album');
  await expect(chips.nth(1)).toHaveAttribute('aria-pressed', 'false');
  await expect(chips.nth(1)).toHaveText('专辑');

  const viewAll = previewCard(page).locator('[data-act="favorites-open"]');
  await expect(viewAll).toHaveCount(1);
  await expect(viewAll).toContainText('查看全部');
  await expect(viewAll).toHaveAttribute('data-kind', 'track');

  // 无收藏 → 是曲目空态文案，不是失败卡，也不是常驻的加载态。
  await expect(previewCard(page).locator('.fav-preview')).toHaveCount(0);
  await expect(previewCard(page).locator('.fav-note')).toHaveCount(0);
  await expect(previewCard(page).locator('.empty .e-line'))
    .toHaveText('播放时点亮爱心，把喜欢的曲目留在这里。');
});

test('预览行渲染：元数据转义、缺失徽标与勾选框门槛', async ({ page, request }) => {
  await clearFavorites(request);
  await mockFavoriteList(page, params => {
    if (params.kind !== 'track') return undefined;
    return {
      items: [
        {
          kind: 'track', track_id: 'xss-1', title: '<img src=nope onerror=alert(1)>夜曲',
          artist: 'A&b "<c>"', album: '专辑<span>', decodable: true, missing: false, track_count: 1,
        },
        {
          kind: 'track', track_id: 'gone-1', title: '消失曲', artist: '某人',
          album: '某专', decodable: true, missing: true, track_count: 1,
        },
        {
          kind: 'track', track_id: 'nodec-1', title: '无解码曲', artist: '某人',
          album: '某专', decodable: false, missing: false, track_count: 1,
        },
      ],
      total: 3, page: 1, page_size: 6,
    };
  });
  watchFavorites(page);
  await openConsole(page);

  const rows = previewCard(page).locator('.fav-preview .fav-row');
  await expect(rows).toHaveCount(3);

  // 元数据只能当文字落地：注入的标签必须原样出现在文本里，且不能生成元素。
  await expect(rows.nth(0).locator('.q-title')).toHaveText(
    '<img src=nope onerror=alert(1)>夜曲');
  await expect(previewCard(page).locator('img[src="nope"]')).toHaveCount(0);
  await expect(rows.nth(0).locator('.q-sub')).toHaveText('A&b "<c>" · 专辑<span>');

  // 只有「在库且可解码」的曲目行才有批量勾选框；缺失与不可解码行占位而不给勾选。
  await expect(rows.nth(0).locator('input[data-change="favorite-sel"]'))
    .toHaveAttribute('data-id', 'xss-1');
  await expect(rows.nth(0).locator('input[data-change="favorite-sel"]'))
    .toHaveAttribute('aria-label', '<img src=nope onerror=alert(1)>夜曲');
  await expect(rows.nth(1).locator('input[data-change="favorite-sel"]')).toHaveCount(0);
  await expect(rows.nth(1).locator('.lb-check-space')).toHaveCount(1);
  await expect(rows.nth(2).locator('input[data-change="favorite-sel"]')).toHaveCount(0);

  await expect(rows.nth(1).locator('.badge.warn')).toHaveText('文件不可用 · 收藏仍保留');
  await expect(rows.nth(2).locator('.badge.warn')).toHaveText('当前无可解码曲目');

  // 坏文件仍可取消收藏，但不能再推去播放。
  await expect(rows.nth(0).locator('[data-act="favorite-play"]')).toBeEnabled();
  await expect(rows.nth(1).locator('[data-act="favorite-play"]')).toBeDisabled();
  await expect(rows.nth(2).locator('[data-act="favorite-play"]')).toBeDisabled();
  for (let i = 0; i < 3; i++) {
    const remove = rows.nth(i).locator('[data-act="favorite-remove"]');
    await expect(remove).toHaveClass(/fav-heart is-favorite/);
    await expect(remove).toHaveAttribute('aria-pressed', 'true');
  }
  await expect(rows.nth(0).locator('[data-act="favorite-remove"]'))
    .toHaveAttribute('aria-label', '取消收藏 <img src=nope onerror=alert(1)>夜曲');
});

test('预览失败卡：role=status 提示与重试恢复', async ({ page, request }) => {
  await clearFavorites(request);
  let down = true;
  await mockFavoriteList(page, params => {
    if (params.kind !== 'track') return undefined;
    if (down) return { status: 500, json: { error: 'mock_favorites_down' } };
    return {
      items: [{
        kind: 'track', track_id: 'ok-1', title: '恢复曲', artist: '某人',
        album: '某专', decodable: true, missing: false, track_count: 1,
      }], total: 1, page: 1, page_size: 6,
    };
  });
  watchFavorites(page);
  await openConsole(page);

  await expect(previewCard(page).locator('.fav-note[role="status"]')).toContainText(
    '喜欢的音乐暂时无法读取，不影响其他播放功能。');
  const retry = previewCard(page).locator('[data-act="favorite-preview-refresh"]');
  await expect(retry).toHaveText('重试');
  await expect(previewCard(page).locator('.fav-preview')).toHaveCount(0);
  // 失败态下类型芯片仍在，屏幕不至于塌成一块空白。
  await expect(previewCard(page).locator('.fav-heading .chip')).toHaveCount(2);

  down = false;
  await retry.click();
  await expect(previewCard(page).locator('.fav-preview .fav-row .q-title')).toHaveText('恢复曲');
  await expect(previewCard(page).locator('.fav-note')).toHaveCount(0);
});

test('预览类型切换就地重取数据并联动查看全部', async ({ page, request }) => {
  await clearFavorites(request);
  await mockFavoriteList(page, params => {
    if (params.kind === 'album') {
      return {
        items: [
          {
            kind: 'album', track_id: '', title: '循环天使', artist: '甲',
            album: '循环天使', track_count: 5, decodable: true, missing: false,
          },
          {
            kind: 'album', track_id: '', title: '旧专辑', artist: '乙',
            album: '旧专辑', track_count: 2, decodable: true, missing: true,
          },
        ], total: 2, page: 1, page_size: 6,
      };
    }
    return {
      items: [{
        kind: 'track', track_id: 't-1', title: '曲目一', artist: '甲',
        album: '乙', decodable: true, missing: false, track_count: 1,
      }], total: 1, page: 1, page_size: 6,
    };
  });
  const log = watchFavorites(page);
  await openConsole(page);
  await expect(previewCard(page).locator('.fav-preview .fav-row')).toHaveCount(1);
  const before = log.length;

  await previewCard(page).locator('.fav-heading .chip[data-kind="album"]').click();
  await untilFavorite(page, before, item => item.params.kind === 'album');
  await expect(previewCard(page).locator('.fav-heading .chip[data-kind="album"]'))
    .toHaveAttribute('aria-pressed', 'true');

  // 专辑行说「艺术家 · N 首」，并且只有可用的专辑能点进详情页。
  const albumRows = previewCard(page).locator('.fav-preview .fav-row');
  await expect(albumRows).toHaveCount(2);
  await expect(albumRows.nth(0).locator('.q-title .lb-name')).toHaveText('循环天使');
  await expect(albumRows.nth(0).locator('.q-title .lb-name'))
    .toHaveAttribute('data-act', 'favorite-album-open');
  await expect(albumRows.nth(0).locator('.q-sub')).toHaveText('甲 · 5 首');
  await expect(albumRows.nth(1).locator('.lb-name')).toHaveCount(0);
  await expect(albumRows.nth(1).locator('.q-title')).toContainText('旧专辑');
  await expect(albumRows.nth(1).locator('.badge.warn')).toHaveText('文件不可用 · 收藏仍保留');
  // 查看全部把当前预览类型带进收藏页签，这是两屏之间唯一的显式交接。
  await expect(previewCard(page).locator('[data-act="favorites-open"]'))
    .toHaveAttribute('data-kind', 'album');
});

test('查看全部带类型进入收藏页签的专辑墙', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  await saveFavorite(request, {
    kind: 'album', artist: tracks.Borealis.artist || '', album: tracks.Borealis.album,
  });
  watchFavorites(page);
  await openConsole(page);
  await previewCard(page).locator('.fav-heading .chip[data-kind="album"]').click();
  await expect(previewCard(page).locator('.fav-preview .fav-row')).toHaveCount(1);

  await previewCard(page).locator('[data-act="favorites-open"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(favTab(page)).toHaveClass(/active/);
  await expect(favTab(page)).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#lb-header h1')).toContainText('我喜欢的');
  await expect(page.locator('#lb-header .lb-note')).toHaveText(
    '曲目和专辑分别收藏，保存在服务端；文件不可用时仍保留收藏。');
  await expect(page.locator('#lb-body .fav-heading .chip[data-kind="album"]'))
    .toHaveAttribute('aria-pressed', 'true');
  const cards = page.locator('#lb-body .lb-albums .lb-album');
  await expect(cards).toHaveCount(1);
  await expect(cards.locator('strong')).toHaveText(tracks.Borealis.album);
  await expect(cards.locator('.lb-album-open')).toHaveAttribute('data-act', 'favorite-album-open');
  await expect(cards.locator('[data-act="favorite-remove"]')).toHaveClass(/is-favorite/);
  await expect(cards.locator('[data-act="favorite-remove"]')).toHaveAttribute('aria-pressed', 'true');
  // 收藏页不报曲库总数：那一行属于分类页签的工具条。
  await expect(page.locator('#lb-total')).toHaveCount(0);
  await expect(page.locator('#lb-body .fav-heading [data-act="favorite-push-all"]')).toHaveCount(0);
  await expect(page.locator('#lb-body .fav-heading .hint')).toHaveText('1 项收藏');
});

test('收藏页签曲目清单：搜索框、计数、推送入口与尾页分页器', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  await saveFavorite(request, { kind: 'track', track_id: tracks.Aurora.id });
  await saveFavorite(request, { kind: 'track', track_id: tracks.Borealis.id });
  watchFavorites(page);
  await openFavoritesTab(page);

  const heading = page.locator('#lb-body .fav-heading');
  await expect(heading.locator('.chip[data-kind="track"]')).toHaveAttribute('aria-pressed', 'true');
  await expect(heading.locator('label.fav-query')).toContainText('搜索收藏');
  await expect(page.locator('#fav-search')).toHaveAttribute('type', 'search');
  await expect(page.locator('#fav-search')).toHaveAttribute('placeholder', '曲目、专辑或艺术家');
  await expect(page.locator('#fav-search')).toHaveValue('');
  await expect(heading.locator('[data-act="favorite-search"]')).toHaveText('搜索');
  await expect(heading.locator('.hint')).toHaveText('2 项收藏');
  await expect(heading.locator('[data-act="favorite-push-all"]')).toHaveText('推送播放');
  await expect(heading.locator('[data-act="favorite-push-all"]')).toBeEnabled();

  const rows = page.locator('#lb-body .fav-list .fav-row');
  await expect(rows).toHaveCount(2);
  // 服务端按「最新收藏在前」返回；无标签种子曲目的艺术家为空 → 落「未知艺术家」。
  await expect(rows.nth(0).locator('.q-title')).toHaveText('Borealis');
  await expect(rows.nth(0).locator('.q-sub')).toHaveText('未知艺术家 · 未识别｜Borealis');
  await expect(rows.nth(1).locator('.q-title')).toHaveText('Aurora');
  await expect(rows.nth(0).locator('[data-change="favorite-sel"]')).toHaveAttribute('data-id', tracks.Borealis.id);

  const pager = page.locator('#lb-pages .lb-pagination');
  await expect(pager).toContainText('第 1 / 1 页 · 2 项');
  await expect(pager.locator('[data-act="fav-page"]').nth(0)).toHaveText('上一页');
  await expect(pager.locator('[data-act="fav-page"]').nth(1)).toHaveText('下一页');
  await expect(pager.locator('[data-act="fav-page"][data-page="0"]')).toBeDisabled();
  await expect(pager.locator('[data-act="fav-page"][data-page="2"]')).toBeDisabled();
  await expect(page.locator('#lb-body .lb-bulk')).toHaveCount(0);
});

test('收藏搜索：按钮、回车与 zephyr-voice-field 嵌套接缝', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  for (const title of TRACK_TITLES) {
    await saveFavorite(request, { kind: 'track', track_id: tracks[title].id });
  }
  await fakeSpeech(page);
  const log = watchFavorites(page);
  await openFavoritesTab(page);

  // 主干只写裸 <input>，麦克风由岛上的 custom element 就地升级；壳的接缝形状要钉住。
  await expect(page.locator('#lb-body .fav-heading label.fav-query > zephyr-voice-field > input#fav-search')).toHaveCount(1);
  await expect(page.locator('.voice-field:has(#fav-search)')).toHaveCount(1);
  await expect(page.locator('.voice-field:has(#fav-search) .voice-btn')).toHaveCount(1);

  await page.locator('#fav-search').fill('Aurora');
  const beforeSearch = log.length;
  await page.locator('[data-act="favorite-search"]').click();
  await untilFavorite(page, beforeSearch, item => item.params.q === 'Aurora');
  await expect(page.locator('#lb-body .fav-list .fav-row')).toHaveCount(1);
  await expect(page.locator('#lb-body .fav-list .fav-row .q-title')).toHaveText('Aurora');

  // 回车等价于点搜索按钮（主干上的 keydown 监听属于本屏契约之一）。
  await page.locator('#fav-search').fill('Borealis');
  const beforeEnter = log.length;
  await page.locator('#fav-search').press('Enter');
  await untilFavorite(page, beforeEnter, item => item.params.q === 'Borealis');
  await expect(page.locator('#lb-body .fav-list .fav-row .q-title')).toHaveText('Borealis');

  // 听写落字后岛自己补发 favorite-search，不必再碰键盘；框里残留的关键词会被当成听写前缀
  // 保留（base + 转写），所以先清空再听写。
  await page.locator('#fav-search').fill('');
  const beforeVoice = log.length;
  await page.locator('.voice-field:has(#fav-search) .voice-btn').click();
  await page.evaluate(() => window.__lastRec.fire('Cirrus'));
  await expect(page.locator('#fav-search')).toHaveValue('Cirrus');
  // 会话结束（stop → onend → change）才补发搜索，中途不投请求。
  const midVoice = log.length;
  await page.evaluate(() => window.__lastRec.stop());
  await untilFavorite(page, beforeVoice, item => item.params.q === 'Cirrus');
  expect(log.slice(midVoice).filter(item => item.params.q === 'Borealis').length).toBe(0);
  await expect(page.locator('#lb-body .fav-list .fav-row .q-title')).toHaveText('Cirrus');

  // 重画之后 VoiceField 仍要升级：勾选驱动整屏重建，输入框换了节点，
  // 听写壳与已输入的关键词都得跟着活下来。
  const beforeCheck = log.length;
  await page.locator('#lb-body .fav-list .fav-row label.check').click();
  await expect(page.locator('#lb-body .fav-list .fav-row')).toHaveCount(1);
  await expect(page.locator('#fav-search')).toHaveValue('Cirrus');
  await expect(page.locator('.voice-field:has(#fav-search) .voice-btn')).toHaveCount(1);
  await expect(page.locator('#lb-body .lb-bulk')).toBeVisible();
  expect(log.slice(beforeCheck).filter(item => item.path === '/api/v1/favorites').length).toBe(0);

  // 搜不到时是本屏的空文案，不是加载态。
  await page.locator('#fav-search').fill('查无此曲');
  const beforeMiss = log.length;
  await page.locator('#fav-search').press('Enter');
  await untilFavorite(page, beforeMiss, item => item.params.q === '查无此曲');
  await expect(page.locator('#lb-body .empty .e-line')).toHaveText('没有匹配的收藏');
});

test('收藏分页器说真页码，越界页自动夹回尾页', async ({ page, request }) => {
  await clearFavorites(request);
  const items = n => Array.from({ length: n }, (_, i) => ({
    kind: 'track', track_id: `pg-${i + 1}`, title: `曲目${i + 1}`, artist: '甲',
    album: '乙', decodable: true, missing: false, track_count: 1,
  }));
  await mockFavoriteList(page, params => {
    // 第 1 页说总共有 25 项（两页），第 2 页却只报 12 项：引擎必须把页码夹回尾页。
    if (params.page === '2') return { items: [], total: 12, page: 2, page_size: 24 };
    return { items: items(3), total: 25, page: 1, page_size: 24 };
  });
  const log = watchFavorites(page);
  await openFavoritesTab(page);

  const pager = page.locator('#lb-pages .lb-pagination');
  await expect(pager).toContainText('第 1 / 2 页 · 25 项');
  await expect(pager.locator('[data-act="fav-page"][data-page="0"]')).toBeDisabled();
  await expect(pager.locator('[data-act="fav-page"][data-page="2"]')).toBeEnabled();
  // 本屏的页脚只有一对「上/下一页」，没有曲库分类页那套跳转与首末页控件。
  await expect(pager.locator('[data-act="fav-page"]')).toHaveCount(2);
  await expect(pager.locator('.lb-jump')).toHaveCount(0);

  // 阶段 D2c 勘误：本页脚曾借用曲库 "lb-page" 键（只认 data-offset 且复位 q.page=1），
  // 页码体系错位导致按钮从来翻不动——迁移前即如此。现已改走本屏自有 "fav-page"
  // 真页码键（见 engine.js 同处注释），这里直接点「下一页」推进越界页：页码交给
  // 收藏接口，拿到空尾页后必须自己夹回尾页重取，屏幕上不能留一张空页。
  const before = log.length;
  await pager.locator('[data-act="fav-page"][data-page="2"]').click();
  await untilFavorite(page, before, item => item.params.page === '2');
  await untilFavorite(page, before, item => item.params.page === '1');
  await expect(pager).toContainText('第 1 / 2 页 · 25 项');
  await expect(page.locator('#lb-body .empty')).toHaveCount(0);
  await expect(page.locator('#lb-body .fav-list .fav-row')).toHaveCount(3);
});

test('收藏分页器点下一页真的翻页（D2c 修复：本屏自有 fav-page 键）', async ({ page, request }) => {
  await clearFavorites(request);
  const items = (n, prefix) => Array.from({ length: n }, (_, i) => ({
    kind: 'track', track_id: `${prefix}-${i + 1}`, title: `${prefix}${i + 1}`, artist: '甲',
    album: '乙', decodable: true, missing: false, track_count: 1,
  }));
  await mockFavoriteList(page, params => params.page === '2'
    ? { items: items(2, '乙'), total: 26, page: 2, page_size: 24 }
    : { items: items(3, '甲'), total: 26, page: 1, page_size: 24 });
  const log = watchFavorites(page);
  await openFavoritesTab(page);
  const rows = page.locator('#lb-body .fav-list .fav-row');
  await expect(rows).toHaveCount(3);
  await expect(rows.nth(0).locator('.q-title')).toHaveText('甲1');

  const before = log.length;
  await page.locator('#lb-pages [data-act="fav-page"][data-page="2"]').click();
  await untilFavorite(page, before, item => item.params.page === '2');
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0).locator('.q-title')).toHaveText('乙1');
  await expect(page.locator('#lb-pages .lb-pagination')).toContainText('第 2 / 2 页 · 26 项');

  // 回到上一页同样走按钮，q.page 体系下页脚计数即时对齐。
  await page.locator('#lb-pages [data-act="fav-page"][data-page="1"]').click();
  await expect(rows.nth(0).locator('.q-title')).toHaveText('甲1');
  await expect(page.locator('#lb-pages .lb-pagination')).toContainText('第 1 / 2 页 · 26 项');
});

test('收藏批量条：勾选计数、全选筛选结果与清空', async ({ page, request }) => {
  await clearFavorites(request);
  const rowsOf = (kind, n) => Array.from({ length: n }, (_, i) => ({
    kind, track_id: kind === 'track' ? `sel-${i + 1}` : '', title: kind === 'album' ? `专辑${i + 1}` : `曲目${i + 1}`,
    artist: '甲', album: kind === 'album' ? `专辑${i + 1}` : '乙', decodable: true, missing: false, track_count: 2,
  }));
  await mockFavoriteList(page, params =>
    ({ items: rowsOf(params.kind, 3), total: 3, page: 1, page_size: 24 }));
  await page.route('**/api/v1/favorites/select**', route =>
    route.fulfill({ json: { total: 4, track_ids: ['sel-1', 'sel-2', 'sel-3', 'off-page'] } }));
  const log = watchFavorites(page);
  const queuePosts = [];
  page.on('request', req => {
    if (req.method() === 'POST' && new URL(req.url()).pathname.includes('/queue/batch')) queuePosts.push(req.url());
  });
  await openFavoritesTab(page);
  const painted = log.length;

  await trackRow(page, 0).locator('label.check').click();
  const bulk = page.locator('#lb-body .lb-bulk');
  await expect(bulk).toHaveCount(1);
  await expect(bulk.locator('.b-cnt')).toHaveText('已选 1 首');
  await expect(trackRow(page, 0)).toHaveClass(/selected/);
  await expect(trackRow(page, 0).locator('input[data-change="favorite-sel"]')).toBeChecked();
  await expect(trackRow(page, 1)).not.toHaveClass(/selected/);
  // 勾选只重画本屏，不该重新取数。
  expect(log.slice(painted).filter(item => item.path === '/api/v1/favorites')).toEqual([]);

  await bulk.locator('[data-act="favorite-sel-filtered"]').click();
  await expect(page.locator('#lb-body .lb-bulk .b-cnt')).toHaveText('已选 4 首');
  await expect(trackRow(page, 0)).toHaveClass(/selected/);
  await expect(trackRow(page, 2)).toHaveClass(/selected/);

  // 没有可用播放设备时，批量入队停在闸门上：只提示，不发队列请求。
  await page.locator('[data-act="favorite-bulk-enqueue"]').click();
  await expect(page.locator('#toast-root')).toContainText('请先在播放栏选择可用播放设备');
  await page.locator('[data-act="favorite-bulk-next"]').click();
  await expect(page.locator('#toast-root')).toContainText('请先在播放栏选择可用播放设备', { timeout: 15_000 });
  expect(queuePosts).toEqual([]);

  await page.locator('[data-act="favorite-bulk-clear"]').click();
  await expect(page.locator('#lb-body .lb-bulk')).toHaveCount(0);
  await expect(trackRow(page, 0)).not.toHaveClass(/selected/);

  // 换收藏类型会清掉勾选，避免把曲目 id 带进专辑墙。
  await trackRow(page, 0).locator('label.check').click();
  await expect(page.locator('#lb-body .lb-bulk .b-cnt')).toHaveText('已选 1 首');
  await page.locator('#lb-body .fav-heading .chip[data-kind="album"]').click();
  await expect(page.locator('#lb-body .lb-albums .lb-album')).toHaveCount(3);
  await expect(page.locator('#lb-body .lb-bulk')).toHaveCount(0);
  await page.locator('#lb-body .fav-heading .chip[data-kind="track"]').click();
  await expect(page.locator('#lb-body .lb-bulk')).toHaveCount(0);
});

test('未播放时播放栏心形是禁用态并说明原因', async ({ page, request }) => {
  await clearFavorites(request);
  watchFavorites(page);
  await openConsole(page);
  const heart = page.locator('#pb-favorite');
  await expect(heart).toHaveCount(1);
  await expect(heart).toBeDisabled();
  await expect(heart).toHaveAttribute('aria-pressed', 'false');
  await expect(heart).not.toHaveClass(/is-favorite/);
  await expect(heart).toHaveAttribute('aria-label', '喜欢当前曲目');
  await expect(heart).toHaveAttribute('title', '开始播放曲库曲目后可收藏');
});

test('播放栏心形：点亮当前曲目并可撤销', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  const aurora = tracks.Aurora;
  await saveFavorite(request, { kind: 'track', track_id: aurora.id });

  const node = { node_id: 'nod-mock-fav', devices: [], status: 'online' };
  const deviceKey = `${node.node_id}::hw:9,0`;
  const device = {
    node_id: node.node_id, device_key: deviceKey, hw: 'hw:9,0', name: 'Mock DAC',
    enabled: true, present: true, online: true,
  };
  const playState = {
    node_id: node.node_id, device_key: deviceKey, connected: true,
    session_id: 'mock-fav-session', playing: true, state: 'playing',
    track_id: aurora.id, title: aurora.title, artist: aurora.artist, album: aurora.album,
    duration_ms: aurora.duration_ms, rate: aurora.rate, pts: 0, volume: 60, position: 0,
  };
  await page.route('**/api/v1/playback/devices', route =>
    route.fulfill({ json: [device] }));
  await page.route('**/api/v1/nodes/*/play**', route =>
    route.fulfill({ json: playState }));
  await page.route('**/api/v1/nodes/*/queue**', route =>
    route.fulfill({ json: {
      node_id: node.node_id, device_key: deviceKey, position: 0, mode: 'sequence',
      tracks: [{ ...aurora, track_id: aurora.id }],
    } }));

  const log = watchFavorites(page);
  await openConsole(page);

  const heart = page.locator('#pb-favorite');
  await expect(heart).toBeEnabled();
  await expect(heart).toHaveAttribute('aria-pressed', 'true');
  await expect(heart).toHaveClass(/is-favorite/);
  await expect(heart).toHaveAttribute('data-id', aurora.id);
  await expect(heart).toHaveAttribute('data-saved', 'true');
  await expect(heart).toHaveAttribute('aria-label', '取消喜欢当前曲目');
  await expect(page.locator('#pb-title')).toHaveText(aurora.title);
  // 收藏卡同步：预览里就是这条曲目。
  await expect(previewCard(page).locator('.fav-preview .fav-row .q-title')).toHaveText(aurora.title);

  const before = log.length;
  await heart.click();
  await expect(page.locator('#toast-root')).toContainText('已取消收藏');
  await expect(heart).toHaveAttribute('aria-pressed', 'false');
  await expect(heart).not.toHaveClass(/is-favorite/);
  await expect(heart).toHaveAttribute('data-saved', 'false');
  await expect(heart).toHaveAttribute('aria-label', '喜欢当前曲目');
  await untilFavorite(page, before, item => item.method === 'DELETE');
  // 撤销之后概览预览重取数据，落回空态——收藏写的是服务端，屏上不留第二份真相。
  await expect(previewCard(page).locator('.empty .e-line'))
    .toHaveText('播放时点亮爱心，把喜欢的曲目留在这里。');

  await heart.click();
  await expect(page.locator('#toast-root')).toContainText('已加入我喜欢的曲目');
  await expect(heart).toHaveAttribute('aria-pressed', 'true');
  await expect(heart).toHaveClass(/is-favorite/);
  await untilFavorite(page, before, item => item.method === 'PUT');
  await expect(previewCard(page).locator('.fav-preview .fav-row .q-title')).toHaveText(aurora.title);
});

test('专辑收藏：曲库墙点亮后收藏页签与详情页同步', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  const album = tracks.Cirrus.album;
  watchFavorites(page);
  await openConsole(page);

  // 曲库专辑墙的心形来自收藏引擎，未收藏时是空心的「收藏专辑」。
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  const card = page.locator('#lb-body .lb-album').filter({ has: page.locator(`[data-album="${album}"]`) });
  await expect(card).toHaveCount(1);
  const heart = card.locator('[data-act="album-fav"]');
  await expect(heart).toHaveAttribute('aria-pressed', 'false');
  await expect(heart).toHaveAttribute('title', '收藏专辑');
  await expect(heart).not.toHaveClass(/is-favorite/);

  await heart.click();
  await expect(page.locator('#toast-root')).toContainText('已加入我喜欢的专辑');
  await expect(heart).toHaveAttribute('aria-pressed', 'true');
  await expect(heart).toHaveClass(/is-favorite/);
  await expect(heart).toHaveAttribute('title', '取消收藏专辑');
  // 同一屏上别的实例（概览专辑卡）也要一起亮，albumSet 是唯一来源。
  await expect(page.locator(`[data-act="album-fav"][data-album="${album}"]`))
    .toHaveAttribute('aria-pressed', 'true');

  await favTab(page).click();
  await expect(page.locator('#lb-body .fav-heading .chip[data-kind="track"]'))
    .toHaveAttribute('aria-pressed', 'true');
  await page.locator('#lb-body .fav-heading .chip[data-kind="album"]').click();
  await expect(page.locator('#lb-body .lb-albums .lb-album')).toHaveCount(1);
  await expect(page.locator('#lb-body .lb-albums .lb-album strong')).toHaveText(album);
  await expect(page.locator('#lb-body .lb-albums .lb-album [data-act="favorite-remove"]'))
    .toHaveClass(/is-favorite/);

  // 从详情页返回心形同样能取消，取消后曲库墙的心形必须灭掉。
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  const backCard = page.locator('#lb-body .lb-album').filter({ has: page.locator(`[data-album="${album}"]`) });
  await backCard.locator('[data-act="album-fav"]').click();
  await expect(page.locator('#toast-root')).toContainText('已取消收藏');
  await expect(backCard.locator('[data-act="album-fav"]')).toHaveAttribute('aria-pressed', 'false');
  await expect(backCard.locator('[data-act="album-fav"]')).not.toHaveClass(/is-favorite/);
});

test('收藏专辑墙进入详情页并退回收藏页签', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  const album = tracks.Borealis.album;
  await saveFavorite(request, { kind: 'album', artist: tracks.Borealis.artist || '', album });
  watchFavorites(page);
  await openFavoritesTab(page);
  await page.locator('#lb-body .fav-heading .chip[data-kind="album"]').click();
  await expect(page.locator('#lb-body .lb-albums .lb-album strong')).toHaveText(album);

  await page.locator('#lb-body .lb-albums [data-act="favorite-album-open"]').click();
  await expect(page.locator('#lb-body .album-hero-title')).toHaveText(album);
  await expect(page.locator('#lb-body .fav-heading')).toHaveCount(0);
  await expect(page.locator('#lb-header [data-act="album-page-back"]')).toHaveText('返回');
  // 详情页的封面心形读的是同一份 albumSet：进来的路上就该是点亮的。
  await expect(page.locator('#lb-body .album-hero-actions [data-act="album-fav"]'))
    .toHaveAttribute('aria-pressed', 'true');
  await expect(favTab(page)).not.toHaveClass(/active/);

  await page.locator('#lb-header [data-act="album-page-back"]').click();
  await expect(favTab(page)).toHaveClass(/active/);
  await expect(page.locator('#lb-body .fav-heading')).toBeVisible();
  await expect(page.locator('#lb-body .fav-heading .chip[data-kind="album"]'))
    .toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('#lb-body .lb-albums .lb-album strong')).toHaveText(album);
});

test('个人化问候跟随昵称：profile-updated 事件与返回主页', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  await saveFavorite(request, { kind: 'track', track_id: tracks.Aurora.id });
  watchFavorites(page);
  await openConsole(page);
  await expect(page.locator('#ov-greeting')).toContainText(ADMIN_NAME);
  await expect(previewCard(page).locator('.sec-head .sec-title')).toContainText(`${ADMIN_NAME} 喜欢的音乐`);

  // 事件契约：昵称变了就重画收藏卡，不必刷新页面，也不该重新取数。
  const log = watchFavorites(page);
  const before = log.length;
  await page.evaluate(() => {
    XP.profile = { ...XP.profile, display_name: '事件机' };
    document.dispatchEvent(new CustomEvent('profile-updated'));
  });
  await expect(previewCard(page).locator('.sec-head .sec-title')).toContainText('事件机 喜欢的音乐');
  await expect(page.locator('#ov-greeting')).toContainText('事件机');
  await expect(previewCard(page).locator('.fav-preview .fav-row .q-title')).toHaveText(tracks.Aurora.title);
  expect(log.slice(before).filter(item => item.path === '/api/v1/favorites').length).toBe(0);

  // 真实入口：设置页保存昵称 → 概览问候与分区标题一起换人。
  await openSettings(page, 'profile');
  await page.locator('#settings-display-name').fill('试听机');
  await page.locator('[data-act="xp-profile-save"]').click();
  await expect(page.locator('#toast-root')).toContainText('管理员称呼已保存');
  await overview(page).click();
  await expect(page.locator('#ov-greeting')).toContainText('试听机');
  await expect(previewCard(page).locator('.sec-head .sec-title')).toContainText('试听机 喜欢的音乐');

  // 昵称是全局状态，用例结束后还原，免得别的 spec 读到「试听机」。
  await openSettings(page, 'profile');
  await page.locator('#settings-display-name').fill(ADMIN_NAME);
  await page.locator('[data-act="xp-profile-save"]').click();
  await overview(page).click();
  await expect(previewCard(page).locator('.sec-head .sec-title')).toContainText(`${ADMIN_NAME} 喜欢的音乐`);
});

test('换语言就地重译收藏屏而不重新取数', async ({ page, request }) => {
  await clearFavorites(request);
  const tracks = await seededTracks(request);
  await saveFavorite(request, { kind: 'track', track_id: tracks.Aurora.id });
  const log = watchFavorites(page);
  await openFavoritesTab(page);
  await expect(page.locator('#lb-body .fav-list .fav-row')).toHaveCount(1);
  const before = log.length;

  await page.evaluate(() => I18n.setPreference('en'));
  await expect(page.locator('#lb-body .fav-heading .chip[data-kind="track"]')).toHaveText('Tracks');
  await expect(page.locator('#lb-body .fav-heading .chip[data-kind="album"]')).toHaveText('Albums');
  await expect(page.locator('#lb-body .fav-heading .hint')).toHaveText('Favorites: 1');
  await expect(page.locator('#fav-search')).toHaveAttribute('placeholder', 'Track, album or artist');
  await expect(page.locator('#lb-body .fav-heading [data-act="favorite-search"]')).toHaveText('Search');
  await expect(page.locator('#lb-body .fav-heading [data-act="favorite-push-all"]')).toHaveText('Push play');
  await expect(page.locator('#lb-pages .lb-pagination')).toContainText('Page 1 / 1 · Items: 1');
  await expect(page.locator('#lb-header h1')).toContainText('Favorites');
  expect(log.slice(before).filter(item => item.path === '/api/v1/favorites').length).toBe(0);

  // 概览预览卡同样只重画文案。
  await overview(page).click();
  await expect(previewCard(page).locator('[data-act="favorites-open"]')).toContainText('View all');
  await expect(previewCard(page).locator('.fav-preview .fav-row [data-act="favorite-remove"]'))
    .toHaveAttribute('aria-label', `Remove ${tracks.Aurora.title} from favorites`);

  await page.evaluate(() => I18n.setPreference('server'));
  await expect(previewCard(page).locator('[data-act="favorites-open"]')).toContainText('查看全部');
  await expect(previewCard(page).locator('.fav-heading .chip[data-kind="track"]')).toHaveText('曲目');
});

test('主干仍按桥接符号驱动收藏屏（全局函数、ACT 与 CHG 齐备）', async ({ page, request }) => {
  await clearFavorites(request);
  await openConsole(page);
  // 一律用裸标识符探测：classic 形态的顶层 const（fvT/FV）是词法全局而不是 window 属性，
  // 迁包之后靠 Object.assign(globalThis, …) 变成真属性，只有裸引用能同时跑通两种形态。
  const shape = await page.evaluate(() => ({
    FV: typeof FV,
    fvT: typeof fvT,
    favoriteIdentity: typeof favoriteIdentity,
    favoriteKey: typeof favoriteKey,
    favoritePlayerShell: typeof favoritePlayerShell,
    paintPlayerFavorite: typeof paintPlayerFavorite,
    refreshPlayerFavorite: typeof refreshPlayerFavorite,
    changeFavorite: typeof changeFavorite,
    favoriteAlbumButton: typeof favoriteAlbumButton,
    favoriteAlbumPair: typeof favoriteAlbumPair,
    syncAlbumFavorite: typeof syncAlbumFavorite,
    loadFavoriteAlbums: typeof loadFavoriteAlbums,
    ensureAlbumFavorites: typeof ensureAlbumFavorites,
    albumFavoriteState: typeof albumFavoriteState,
    applyAlbumHeart: typeof applyAlbumHeart,
    favoriteAlbumHeart: typeof favoriteAlbumHeart,
    toggleAlbumFavorite: typeof toggleAlbumFavorite,
    favoriteGreeting: typeof favoriteGreeting,
    favoriteTabs: typeof favoriteTabs,
    paintFavoritePreview: typeof paintFavoritePreview,
    refreshFavoritePreview: typeof refreshFavoritePreview,
    favoriteRow: typeof favoriteRow,
    favoriteAlbumCard: typeof favoriteAlbumCard,
    refreshFavoriteLibrary: typeof refreshFavoriteLibrary,
    favBulkBar: typeof favBulkBar,
    favResolveSelection: typeof favResolveSelection,
    favSelectedCount: typeof favSelectedCount,
    favBulkQueue: typeof favBulkQueue,
    paintFavoriteLibrary: typeof paintFavoriteLibrary,
    favoriteRecord: typeof favoriteRecord,
    playFavorite: typeof playFavorite,
    heartIcon: typeof ICONS === 'object' && /M20\.8 4\.6/.test(ICONS.heart || ''),
    fvShape: typeof FV === 'object' && FV.sel instanceof Set && FV.pending instanceof Set,
  }));
  expect(shape.FV).toBe('object');
  expect(shape.fvShape).toBe(true);
  expect(shape.heartIcon).toBe(true);
  expect(Object.entries(shape)
    .filter(([key]) => !['FV', 'fvShape', 'heartIcon'].includes(key) && key !== 'fvT')
    .filter(([, value]) => value !== 'function')
    .map(([key]) => key)).toEqual([]);
  expect(shape.fvT).toBe('function');

  const handlers = await page.evaluate(() => ({
    acts: ['favorite-current', 'album-fav', 'favorite-remove', 'favorite-play',
      'favorite-album-open', 'favorites-open', 'favorite-preview-kind', 'favorite-preview-refresh',
      'favorite-library-kind', 'favorite-search', 'favorite-push-all', 'favorite-sel-filtered',
      'favorite-bulk-enqueue', 'favorite-bulk-next', 'favorite-bulk-playlist', 'favorite-bulk-clear']
      .map(key => typeof ACT[key]),
    chg: typeof CHG['favorite-sel'],
  }));
  expect(handlers.acts.every(type => type === 'function'),
    `缺少 ACT 处理器：${handlers.acts.join(',')}`).toBe(true);
  expect(handlers.chg).toBe('function');
});
