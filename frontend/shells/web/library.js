// 阶段 island-library 切块推广（2027-01-01，计划第二批轮二）：曲库浏览屏的引擎与
// 屏幕壳退出岛包的 boot 同步面。这里是它们的新家——steps-vite 的第四趟 build() 把本
// 入口单独打成 /dist/island-library.js。与 player/favorites 两岛不同，曲库在 boot
// 不上屏（初始视图是概览），islands.js 只经 islandLazy("library") 登记发布函数，
// 真正的抓取发生在主干首次等待时：paintViewShell 的切屏门控，以及 openAlbumPage /
// openPlaylistPage / 播放器与收藏面的跨屏直达（它们都等 islandLibraryReady()）。
// 引擎本体不变：packages/library/browse.js 依旧禁止 import/export，靠尾部
// Object.assign(globalThis, …) 交还符号；屏幕级契约由 e2e/library.spec.js 钉住。
import { mount, unmount } from "svelte";
import "../../packages/library/browse.js";
import LibraryBrowser from "../../packages/library/LibraryBrowser.svelte";

// 自定义元素注册原先挂在 islands.js 的 ISLANDS 表里（boot 求值即定义）；宿主标签
// <zephyr-library-browser> 现在随这座岛出现，注册时机随之移到岛求值时——主干门控
// 等到 promise 落地才铺 innerHTML，升级仍与 innerHTML 赋值同帧完成，绘制路径不变。
if (typeof customElements !== "undefined" && !customElements.get("zephyr-library-browser")) {
  class LibraryIsland extends HTMLElement {
    connectedCallback() {
      if (this.__mounted) return;
      this.__mounted = mount(LibraryBrowser, { target: this });
    }
    disconnectedCallback() {
      if (this.__mounted) {
        unmount(this.__mounted);
        this.__mounted = null;
      }
    }
  }
  customElements.define("zephyr-library-browser", LibraryIsland);
}
