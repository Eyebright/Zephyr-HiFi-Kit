// 阶段 D island registry for the web shell (shells/web).
//
// Every declarative mount point in the console markup (<zephyr-theme-toggle>,
// later the control screens) becomes a custom element backed by a Svelte 5
// component. The core trunk is NOT bundled here (see packages/ui/host.js):
// this module only mounts what the classic scripts already provide. 阶段 D2c 起的例外
// 是「无壳引擎伴侣」：本包 boot 同步面只剩频谱画布引擎 SpectrumFx 一个随包携带——
// 播放器/收藏/曲库三簇自 island-player 切块起各自成岛（/dist/island-{player,favorites,
// library}.js，前两个 boot-kick、第三个按需），它们靠尾部 Object.assign(globalThis, …)
// 把主干仍按老名字调用的符号交还，宿主状态本身始终住在主干。
//
// The bundle must stay enumerable for the service worker precache: exactly
// islands.js + islands.css (plus the split islands), enforced by
// frontend/tools/steps-vite.mjs.
import { mount, unmount } from "svelte";
import ThemeToggle from "../../packages/ui/ThemeToggle.svelte";
import VoiceField from "../../packages/control/VoiceField.svelte";
import ControllerNav from "../../packages/control/ControllerNav.svelte";
// 阶段 island-library 切块推广（第二批轮二）：曲库浏览屏的引擎与屏幕壳
// （packages/library/browse.js + LibraryBrowser.svelte）退出本包的 boot 同步面，改由
// shells/web/library.js 单独打成 /dist/island-library.js。与 player/favorites 不同，
// 曲库在 boot 不上屏（初始视图是概览），所以不在模块体发起 boot-kick，只经下面的
// islandLazy 登记 islandLibraryReady()——主干首次等待（切屏门控与跨屏直达）才真正抓取。
// 自定义元素 zephyr-library-browser 的注册也随之迁进那座岛。
// 阶段 island-player 切块推广：收藏屏引擎（原随本包侧挂的 packages/favorites/engine.js）
// 改由 shells/web/favorites.js 单独成岛（/dist/island-favorites.js），本模块体求值即动态
// 抓取。它仍不进 ISLANDS 注册表：宿主容器（#ov-favorites 与「我喜欢的」页签区域）由主干
// app.js 铺出，符号靠引擎尾部 Object.assign(globalThis, …) 挂回，主干与 browse.js 的调用
// 面本就全是 typeof 守卫，见 packages/favorites/engine.js 头部。
// 阶段 island-player 切块先行件：播放器控制台屏幕簇引擎（开屏 playerShell、实时绘制、
// 睡眠定时、队列虚拟视口与拖排、加轨面板、交接面板）不再侧挂进本包——改由 shells/web/player.js
// 单独成岛（/dist/island-player.js），本模块体求值时立刻发起动态导入补回时序。引擎文件仍禁止
// import/export、尾部 Object.assign(globalThis, …) 交还符号的契约不变，见
// packages/control/player.js 头部与尾部说明；主干 boot 可达的调用点（播放条睡眠浮层、
// invalidateTrackWindows、openPlayer 入口）已配 typeof 守卫与 openPlayerLazy 包装。
// 阶段 D2c 子轮二：播放器背景板的画布引擎（原 /spectrum.js 经典资产）。同 favorites/player
// 形态——无壳、无 import/export，纯副作用导入把引擎平铺进岛包；Rollup 的 minify 吃掉它的
// 注释与空白，单独出屏要 12.8KB gz，进包只让 islands.js 从 44.6KB 涨到 49.9KB gz。
// 引擎求值即发布 globalThis.SpectrumFx，vm harness 那侧的装载映射见
// internal/web/vm-assets.cjs，正文禁止出现模块语法。
// 引擎就位后立刻补一次宿主绑定：app.js 的频谱段现在是「顶层 let 别名 + plyFxHostBind()」，
// 注入的 get/set 仍指向主干那份 const PLY 的 fx 槽，所以实例照旧每页唯一、换主题走
// retheme 重建色面而瀑布历史条带存活。岛模块跑在全部 classic 之后、DOMContentLoaded boot
// 之前，openPlayer 要到用户点播放条才会碰到 plyFxStart，这个先后是安全的。bind 幂等，
// harness 里主干那行 typeof 兜底已经调过一次也不会重复建实例。
import "../../packages/core/spectrum.js";

// 阶段 island-player 切块先行件 + favorites 推广轮：boot 可见但退出同步面的引擎岛，
// 一律由本模块体求值（classic 链之后、DOMContentLoaded 之前）经 islandLoad 发起抓取，
// 下载窗与 classic 执行和 boot 重叠，boot 同步面不再包含它们的下载与解析。
// URL 刻意拆成运行期拼接并用 @vite-ignore：这些文件是 steps-vite 后续 build 趟次的产物，
// 编译期不存在于本模块图的解析路径里，静态化只会让 Rollup 报错或把它们摇回包内。
// promise 以 island<Slug>Ready() 交还主干（openPlayerLazy 们等它）；主干挂一个哑 catch
// 只是为了用户始终没进那面屏时不炸 unhandledrejection。onReady 补画 boot 即上屏的
// 占位形态，失败同样哑火：占位留着，开屏入口的提示会说清楚。
function islandLoad(slug, onReady) {
  const p = import(/* @vite-ignore */ "/dist/island-" + slug + ".js");
  p.catch(() => {});
  globalThis["island" + slug.charAt(0).toUpperCase() + slug.slice(1) + "Ready"] = () => p;
  if (onReady) p.then(onReady).catch(() => {});
  return p;
}
// 按需版：只登记发布函数，抓取推迟到第一次有人等它。失败把记忆清掉让下一次进屏可重试，
// 与主干 lazyBundle 的重取语义对齐（URL 运行期拼接的理由与 islandLoad 相同）。
function islandLazy(slug) {
  let p = null;
  globalThis["island" + slug.charAt(0).toUpperCase() + slug.slice(1) + "Ready"] = () => {
    if (!p) {
      p = import(/* @vite-ignore */ "/dist/island-" + slug + ".js");
      p.catch(() => { p = null; });
    }
    return p;
  };
}
islandLazy("library");
// 播放条自 boot 即在屏：壳渲染早于引擎就位时以 .pb-sleep-slot 占位（见 app.js 的
// playerBarShell），引擎落地后立刻就地补上真实睡眠浮层标记——refreshPlayerBar 每秒的
// paintSleepPopover 要能找到 #pb-sleep-wrap 那一族 id。
islandLoad("player", () => {
  const slot = document.querySelector(".pb-sleep-slot");
  if (slot && typeof globalThis.sleepPopoverHtml === "function") {
    slot.outerHTML = globalThis.sleepPopoverHtml("pb", "");
  }
});
// 收藏同理：概览卡（#ov-favorites 由主干铺壳）与播放条 pb-fav 的心标在引擎就位前是
// 空的，落地后补一次预览刷新与壳注入；paintPlayerFavorite 走每秒轮询自然跟上。
islandLoad("favorites", () => {
  if (typeof globalThis.refreshFavoritePreview === "function") globalThis.refreshFavoritePreview();
  const fav = document.querySelector("#player-bar .pb-fav");
  if (fav && !fav.innerHTML.trim() && typeof globalThis.favoritePlayerShell === "function") {
    fav.innerHTML = globalThis.favoritePlayerShell();
  }
});

// 阶段 D2c 子轮二：频谱引擎的宿主绑定入口。上面每条 import 都在本模块体之前求值（ESM
// 求值先于 body），所以这里 SpectrumFx 一定在位；主干 app.js 把 SpectrumFx.init 与
// PLY_FX_* / XP_BACKDROP 别名收进了 plyFxHostBind()，岛侧是它唯一的生产调用点。
// 用 ?.() 而不是直接调：可选调用只是防御性收口——岛包将来若被别的壳（没有播放器控制台的
// 页面）复用，缺了宿主段也不该让整个岛模块抛错。
globalThis.plyFxHostBind?.();

const ISLANDS = {
  "zephyr-theme-toggle": ThemeToggle,
  "zephyr-voice-field": VoiceField,
  // 阶段 D3：手机播放导航（原 controller.js）。岛接管 index.html 里静态的
  // <nav id="controller-nav">，并向主干发布 controllerT/controllerNav 桥接符号
  // 与 "controller-nav" ACT 键。
  "zephyr-controller-nav": ControllerNav
  // 阶段 island-library 切块：zephyr-library-browser 的注册随引擎迁进
  // shells/web/library.js（/dist/island-library.js），主干门控就位后才铺壳。
};

for (const [tag, component] of Object.entries(ISLANDS)) {
  if (typeof customElements === "undefined" || customElements.get(tag)) continue;
  class Island extends HTMLElement {
    connectedCallback() {
      if (this.__mounted) return;
      this.__mounted = mount(component, { target: this });
    }
    disconnectedCallback() {
      if (this.__mounted) {
        unmount(this.__mounted);
        this.__mounted = null;
      }
    }
  }
  customElements.define(tag, Island);
}
