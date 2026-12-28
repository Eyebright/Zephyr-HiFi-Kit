// 阶段 D island registry for the web shell (shells/web).
//
// Every declarative mount point in the console markup (<zephyr-theme-toggle>,
// later the control screens) becomes a custom element backed by a Svelte 5
// component. The core trunk is NOT bundled here (see packages/ui/host.js):
// this module only mounts what the classic scripts already provide. 阶段 D2c 起的例外
// 是「无壳引擎伴侣」：曲库/收藏/播放器簇的屏幕引擎，以及子轮二起随包携带的频谱画布引擎
// SpectrumFx——它们靠下面的纯副作用导入进包，尾部用 Object.assign(globalThis, …) 把主干
// 仍按老名字调用的符号交还，宿主状态本身始终住在主干。
//
// The bundle must stay enumerable for the service worker precache: exactly
// islands.js + islands.css, enforced by frontend/tools/steps-vite.mjs.
import { mount, unmount } from "svelte";
import ThemeToggle from "../../packages/ui/ThemeToggle.svelte";
import VoiceField from "../../packages/control/VoiceField.svelte";
import ControllerNav from "../../packages/control/ControllerNav.svelte";
// 阶段 D2c：曲库浏览屏（原 library-browser.js）。引擎是纯副作用导入——它没有
// import/export，靠自身顶层的 Object.assign(ACT/CHG/globalThis, …) 与文档级监听
// 在求值时接入主干；LibraryBrowser.svelte 只渲染屏幕壳的三个区域。两者必须一起
// 进岛包，少一个都会让音乐库变成空白，见 packages/library/browse.js 的头部说明。
import "../../packages/library/browse.js";
import LibraryBrowser from "../../packages/library/LibraryBrowser.svelte";
// 阶段 D2c：收藏屏引擎（原 favorites.js）。这块屏幕没有自己的壳——#ov-favorites
// 概览卡片与「我喜欢的」页签区域都由主干 app.js 铺出，岛包只带走绘制与取数逻辑，
// 因此这里是一条纯副作用导入，不进 ISLANDS 注册表。引擎同样禁止 import/export，
// 靠尾部 Object.assign(globalThis, …) 把 fvT/FV/refreshFavoritePreview 等桥接符号
// 交还给 browse.js 与 app.js 的 typeof 守卫，见 packages/favorites/engine.js 头部。
import "../../packages/favorites/engine.js";
// 阶段 D2c 子轮一：播放器控制台屏幕簇引擎（开屏 playerShell、实时绘制、睡眠定时、
// 队列虚拟视口与拖排、加轨面板、交接面板）。同 favorites 形态：无壳、无 import/export，
// 这里只是侧挂副作用导入，不进 ISLANDS 注册表——#ov-player 的骨架仍旧由主干 app.js 铺出。
// 岛在 DOMContentLoaded 之前求值，队列点按/拖排的文档级监听与 ACT/CHG 注册都发生在
// boot() 之前；桥接符号（openPlayer/paintPlayerLive/ply* 系）经尾部
// Object.assign(globalThis, …) 交还给主干与范围外的频谱/EQ 段，见
// packages/control/player.js 头部与尾部说明。
import "../../packages/control/player.js";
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
  "zephyr-controller-nav": ControllerNav,
  // 阶段 D2c：曲库浏览屏（原 library-browser.js）。主干按老名字拿到
  // <zephyr-library-browser> 宿主后立即升级挂载，#lb-header/#lb-body/#lb-pages
  // 由岛铺出，浏览与绘制逻辑随引擎一并入包并挂回 globalThis。
  "zephyr-library-browser": LibraryBrowser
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
