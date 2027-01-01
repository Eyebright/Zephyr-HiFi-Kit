// 阶段 island-player 切块推广（2027-01-01，计划第二批 favorites 轮）：收藏屏引擎
// 照播放器先例退出岛包 boot 同步面——steps-vite 第三趟 build() 把本入口单独打成
// /dist/island-favorites.js，shells/web/islands.js 求值即动态抓取并以
// islandFavoritesReady() 交还 promise。引擎本体不变：packages/favorites/engine.js
// 依旧禁止 import/export，尾部 Object.assign(globalThis, …) 交还 fvT/FV/
// refreshFavoritePreview 等 31 个桥接符号——主干与 browse.js 对它们本就全是
// typeof 守卫调用，这一刀只切时序。#ov-favorites 概览卡与播放条 pb-fav 的
// 占位窗口由岛侧 onReady 回调补画，两种到达顺序都收敛。
import "../../packages/favorites/engine.js";
