const { test, expect } = require('@playwright/test');
const { openConsole } = require('./lib/harness');

// 阶段 D2c (方案 §7 迁移纪律): the voice dictation screen (voice-search.js) is
// migrated to a packages/control Svelte island. These contracts were pinned on
// the classic decorator FIRST and must pass unchanged on the island. The fake
// SpeechRecognition is installed before any page script runs, because the old
// implementation reads window.SpeechRecognition at evaluation time.
function fakeSpeech(page, opts = {}) {
  return page.addInitScript(o => {
    window.__recs = [];
    class FakeRec {
      constructor() {
        this.lang = ''; this.interimResults = false; this.continuous = false; this.maxAlternatives = 1;
        this.stopped = false;
        window.__recs.push(this);
        window.__lastRec = this;
      }
      start() { if (o.failStart) throw new Error('boom'); }
      stop() {
        this.stopped = true;
        const rec = this;
        setTimeout(() => { if (rec.onend) rec.onend(); }, 0);
      }
      fire(text, final = true) {
        const item = { 0: { transcript: text }, isFinal: final };
        const results = Object.assign([item], { resultIndex: 0 });
        this.onresult({ resultIndex: 0, results: Object.assign([item], { length: 1 }) });
      }
      fail(error) { this.onerror({ error }); }
    }
    if (o.noSpeech) {
      // Bundled Chromium exposes the real API; the enhancement gate reads both
      // spellings at script-evaluation time, so shadow them before anything runs.
      Object.defineProperty(window, "SpeechRecognition", { value: undefined, configurable: true });
      Object.defineProperty(window, "webkitSpeechRecognition", { value: undefined, configurable: true });
      return;
    }
    window.SpeechRecognition = FakeRec;
  }, opts);
}

const mic = page => page.locator('.voice-field .voice-btn');

test('boot decorates the global search box with a working mic button', async ({ page }) => {
  await fakeSpeech(page);
  await openConsole(page);
  const field = page.locator('#global-search').locator('xpath=ancestor::*[1]');
  await expect(field).toHaveClass(/voice-field/);
  await expect(mic(page)).toHaveCount(1);
  await expect(mic(page)).toHaveAttribute('aria-label', '语音输入');
});

test('dictation streams into the input, ends on change, and refocuses', async ({ page }) => {
  await fakeSpeech(page);
  await openConsole(page);
  await mic(page).click();
  await expect(mic(page)).toHaveClass(/live/);
  await expect(mic(page)).toHaveAttribute('title', '正在听写…');
  await page.evaluate(() => window.__lastRec.fire('月亮河'));
  await expect(page.locator('#global-search')).toHaveValue('月亮河');
  await page.evaluate(() => window.__lastRec.stop());
  await expect.poll(() => page.evaluate(() => document.activeElement && document.activeElement.id)).toBe('global-search');
  await expect(mic(page)).not.toHaveClass(/live/);
  expect(await page.evaluate(() => window.__recs.length)).toBe(1);
});

test('a second click while listening stops the session without opening another', async ({ page }) => {
  await fakeSpeech(page);
  await openConsole(page);
  await mic(page).click();
  await mic(page).click();
  expect(await page.evaluate(() => window.__recs.length)).toBe(1);
  expect(await page.evaluate(() => window.__recs[0].stopped)).toBe(true);
});

test('permission denial surfaces the toast, not a crash', async ({ page }) => {
  await fakeSpeech(page);
  await openConsole(page);
  await mic(page).click();
  await page.evaluate(() => window.__lastRec.fail('not-allowed'));
  await expect(page.locator('#toast-root')).toContainText('麦克风权限被拒绝');
});

test('the library search box gets decorated when the view renders late', async ({ page }) => {
  await fakeSpeech(page);
  await openConsole(page);
  await page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator('#lb-search').locator('xpath=ancestor::*[1]')).toHaveClass(/voice-field/);
  await expect(page.locator('.voice-field:has(#lb-search) .voice-btn')).toHaveCount(1);
});

test('the mic label follows a language switch without a reload', async ({ page }) => {
  await fakeSpeech(page);
  await openConsole(page);
  await expect(mic(page)).toHaveAttribute('title', '语音输入');
  await page.evaluate(() => I18n.setPreference('en'));
  await expect(mic(page)).toHaveAttribute('title', 'Voice input', { timeout: 15000 });
});

test('without SpeechRecognition the fields stay plain and usable', async ({ page }) => {
  await fakeSpeech(page, { noSpeech: true });
  await openConsole(page);
  await expect(page.locator('.voice-btn')).toHaveCount(0);
  await page.locator('#global-search').fill('手动输入');
  await expect(page.locator('#global-search')).toHaveValue('手动输入');
});
