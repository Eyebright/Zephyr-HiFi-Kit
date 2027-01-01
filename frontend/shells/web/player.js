// 阶段 island-player 切块先行件（2027-01-01，复盘 §三-4 / 计划第二批）：播放器控制台
// 引擎退出岛包的 boot 同步面。这里是它的新家——steps-vite 的第二趟 build() 把本入口
// 单独打成 /dist/island-player.js，shells/web/islands.js 在模块体里对它发起动态导入，
// 并把那条 promise 以 islandPlayerReady() 交还主干（openPlayerLazy 等入口先就位再开屏）。
// 引擎本体不变：packages/control/player.js 依旧禁止 import/export，靠尾部
// Object.assign(globalThis, …) 交还符号，见其头尾注释。切出来的是时序，不是契约。
import "../../packages/control/player.js";
