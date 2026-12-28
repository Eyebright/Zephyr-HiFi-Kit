const { test, expect } = require('@playwright/test');
const { BASE_URL, nodeRow, openConsole, openDeviceTable } = require('./lib/harness');

// terminal-center.js shows the host node under the tcLocalAudioNode phrase ("本机音频")
// whenever its stored alias is empty or one of the two legacy defaults, which is the case on
// a freshly seeded e2e server. nodeRow() filters on a substring, so localRow() below pins the
// exact text too: the pre-1.08 literal "服务端本机音频" contains this one and must not be able
// to satisfy the selector silently.
const LOCAL_ALIAS = '本机音频';

// The loopback origin is the administrator session, so these reads are the same
// ones the console issues for itself.
async function apiGet(request, route) {
  const res = await request.get(`${BASE_URL}/api/v1${route}`, { headers: { Origin: BASE_URL } });
  expect(res.status(), await res.text()).toBe(200);
  return res.json();
}

// The server's own outputs are enumerated rather than invented, so what shows up
// depends on the audio the test host has. Both branches are asserted: whatever
// the registry lists must be on screen, and a machine with nothing to enumerate
// must not be shown a phantom device.
// The list mode remembers which rows were opened, so a spec expands only when the
// row is still folded and never races the poll that repaints the table.
async function expandDevices(row) {
  const toggle = row.locator('[data-act="tc-dev-expand"][data-id="local"]');
  if (await toggle.getAttribute('aria-expanded') !== 'true') await toggle.click();
}

// The console repaints the row on its own poll, so the checkbox is not a
// trustworthy signal that a click landed: under load it can show the previous
// value long after the write. Each attempt therefore asks the server first and
// only clicks while the server still disagrees, which also keeps a slow repaint
// from being mistaken for a lost click and writing twice.
async function setActivation(page, request, hw, want) {
  const pick = page.locator(`#nd-table input[data-change="tc-dev-act"][data-hw="${hw}"]`);
  // The checkbox is the visually-hidden half of the switch; an operator toggles
  // it by clicking the track.
  const track = pick.locator('xpath=ancestor::label[1]');
  await expect(async () => {
    const rows = (await apiGet(request, '/nodes/local/devices')).devices;
    if (rows.find(d => d.hw === hw).enabled === want) return;
    await track.click({ timeout: 2000 });
    throw new Error(`clicked the switch, server still says enabled=${want}`);
  }, `the switch must set ${hw} to enabled=${want}`).toPass({ timeout: 30_000, intervals: [300] });
  await expect.poll(() => pick.isChecked(), { timeout: 25_000 }).toBe(want);
}

// Resolves the host row and asserts the label is exactly the phrase-table copy, so a
// regression in either direction (old default leaking through, or a language switch) fails
// here instead of being papered over by substring matching.
async function localRow(page) {
  const row = nodeRow(page, LOCAL_ALIAS);
  await expect(row.locator('button.tc-name')).toHaveText(/^本机音频$/);
  return row;
}

test('the server machine lists its own enumerated audio outputs', async ({ page, request }) => {
  const registry = await apiGet(request, '/nodes/local/devices');
  const aggregate = await apiGet(request, '/playback/devices');
  const localKeys = aggregate.filter(d => d.node_id === 'local').map(d => d.device_key).sort();
  // The picker offers the activated outputs; a row that is registered but switched
  // off is deliberately absent, so the comparison is against the activated subset.
  const activated = registry.devices.filter(d => d.enabled).map(d => d.device_key).sort();
  expect(localKeys, `registry=${JSON.stringify(registry.devices.map(d => [d.hw, d.enabled, d.present]))} picker=${JSON.stringify(aggregate.filter(d => d.node_id === 'local').map(d => [d.hw, d.present]))}`).toEqual(activated);
  if (registry.devices.length) {
    // The server registers a host output switched off and waits for the operator to
    // opt in — internal/node/devices.go SyncDevices, pinned by
    // TestSyncDevicesRegistersHostOutputsSwitchedOff and
    // TestSyncDevicesKeepsOnlyOperatorSwitches. A freshly seeded store therefore
    // activates nothing on its own; the picker only offers a row after the switch is
    // flipped below. (阶段 D 收尾勘误：旧断言 "starts activated" 编码的是已被废弃的
    // older-build forced-on 语义，与现行实现自相矛盾——同文件第 61-65 行本就按
    // "switched off is deliberately absent" 比对 picker。无音频机器上本分支被
    // registry.devices.length 守卫跳过，长期掩盖了这处冲突，故此前只报环境性失败。)
    expect(activated.length, 'a freshly enumerated host output waits for the operator to switch it on').toBe(0);
  }

  await openConsole(page);
  await openDeviceTable(page);
  // openDeviceTable reveals the offline seeded terminal; the server's own node is online,
  // so the working list has to be read through the online filter instead.
  await page.locator('#nd-chips [data-act="nd-filter"][data-f="online"]').click();
  const row = await localRow(page);
  await expect(row).toBeVisible();
  await expandDevices(row);

  if (!registry.devices.length) {
    await expect(page.locator('#nd-table')).toContainText('暂无登记设备');
    return;
  }
  for (const d of registry.devices) {
    // terminal-center.js renders the key cell with the node prefix deliberately
    // stripped (deviceKey.slice(indexOf("::")+2)), so the filter matches the bare
    // hw. (阶段 D 收尾勘误：旧写法带 "local::" 前缀，是短键显示改版之前的格式，
    // 此前从未暴露——执行一直在上面的激活断言处中止。)
    const key = page.locator('#nd-table .tc-dev-key', { hasText: d.hw });
    await expect(key).toHaveCount(1);
    await expect(key.locator('xpath=ancestor::tr[1]')).toContainText(d.name || d.reported_name || d.hw);
    // The DSD route belongs to terminals with a bit path; the local sink only converts.
    await expect(key.locator('xpath=ancestor::tr[1]')).not.toContainText('DSD 输出');
  }
  const hw = registry.devices[0].hw;
  const pick = page.locator(`#nd-table input[data-change="tc-dev-act"][data-hw="${hw}"]`);
  await expect(pick).toBeEnabled();

  // Activation is an operator write, so it goes through the switch on the page
  // that holds the administrator session.
  const before = registry.devices[0].enabled;
  await setActivation(page, request, hw, !before);
  const flipped = await apiGet(request, '/nodes/local/devices');
  expect(flipped.devices.find(d => d.hw === hw).enabled, 'the activation must persist').toBe(!before);
  await setActivation(page, request, hw, before);
});

// A stale choice is the interesting failure: the output stays listed so the operator
// can see what was picked, but it reads as unavailable and the cast picker drops it.
test('an output the server no longer has is listed but not selectable', async ({ page, request }) => {
  const registry = await apiGet(request, '/nodes/local/devices');
  const stale = registry.devices.find(d => !d.present);
  test.skip(!stale, 'every registered output is present on this host');
  const aggregate = await apiGet(request, '/playback/devices');
  const row = aggregate.find(d => d.node_id === 'local' && d.hw === stale.hw);
  expect(row, 'a gone output must still be reported so its label survives').toBeTruthy();
  expect(row.present).toBe(false);

  await openConsole(page);
  await openDeviceTable(page);
  await page.locator('#nd-chips [data-act="nd-filter"][data-f="online"]').click();
  const node = await localRow(page);
  await expandDevices(node);
  const tr = page.locator('#nd-table .tc-dev-key', { hasText: stale.hw }).locator('xpath=ancestor::tr[1]');
  await expect(tr).toContainText('未上报');
  await expect(tr.locator('[data-act="pb-device-pick"]')).toHaveCount(0);
});
