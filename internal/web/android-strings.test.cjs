const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const root = path.resolve(__dirname, "..", "..");
const res = path.join(root, "android", "app", "src", "main", "res");
const locales = {
  "zh-CN": path.join(res, "values", "strings.xml"),
  en: path.join(res, "values-en", "strings.xml"),
  "zh-TW": path.join(res, "values-zh-rTW", "strings.xml")
};
const simplified = /[时这为说会对发实现见动务单选择电话开关线网体数据记录设项应该从与进还过将无个么吗让给获输错视频专备间两图导内补环门问题长条头显标签认证语读写听声乐书车东马鱼龙华国爱广学觉义礼万亿币银钱价买卖费资产业术农铁钢红绿蓝复种历压边变处传断队难点热启码软构层删闭仅临优状态总览确检测试验锁凭载远连续]/;

function readStrings(file) {
  const source = fs.readFileSync(file, "utf8");
  const entries = new Map();
  for (const match of source.matchAll(/<string name="([^"]+)">([\s\S]*?)<\/string>/g)) {
    assert.ok(!entries.has(match[1]), path.basename(path.dirname(file)) + " duplicate string " + match[1]);
    entries.set(match[1], match[2]);
  }
  return entries;
}

test("Android string resources cover every locale with matching keys and placeholders", () => {
  const catalog = Object.fromEntries(Object.entries(locales).map(([locale, file]) => [locale, readStrings(file)]));
  const base = catalog["zh-CN"];
  assert.ok(base.size > 150);
  for (const locale of Object.keys(locales)) {
    assert.deepEqual([...catalog[locale].keys()].sort(), [...base.keys()].sort(), locale + " string keys differ");
    for (const [key, value] of catalog[locale]) {
      const expected = [...base.get(key).matchAll(/%\d+\$[-+0-9.#]*[a-zA-Z]|%[sd]/g)].map(m => m[0]).sort();
      const actual = [...value.matchAll(/%\d+\$[-+0-9.#]*[a-zA-Z]|%[sd]/g)].map(m => m[0]).sort();
      assert.deepEqual(actual, expected, locale + " " + key + " placeholders differ");
    }
  }
  for (const [key, value] of catalog["zh-TW"]) {
    assert.ok(!simplified.test(value), "zh-TW " + key + " contains a simplified-only character");
  }
});

test("Android Kotlin sources carry no hardcoded Chinese UI text", () => {
  const dir = path.join(root, "android", "app", "src", "main", "java", "hk", "zephyr", "terminal");
  for (const file of fs.readdirSync(dir).filter(name => name.endsWith(".kt"))) {
    const source = fs.readFileSync(path.join(dir, file), "utf8");
    assert.ok(!/[\u3400-\u9fff]/.test(source), file + " contains hardcoded Chinese text");
  }
});
