// ui/host — the single bridge from Svelte islands to the classic-script base.
//
// The core trunk (ThemeCore / ApiCore / Realtime) is published by steps-core and
// loaded as plain scripts BEFORE the islands module. Islands therefore must not
// bundle copies of it: importing the module files here would run each IIFE a
// second time and split the engine's state (two ApiCore caches would break the
// play-grant ban; two ThemeCore instances would fight over the palette).
// Everything goes through globalThis.
//
// 阶段 D2c 子轮二起有一份受控例外：SpectrumFx 不再以 /spectrum.js 经典资产出屏，而是由
// shells/web/islands.js 侧挂导入——同一份引擎在页面里仍旧只跑一次（经典副本已退役，构建
// 端 steps-core 也把它列为豁免），所以「一个画布实例」的不变量靠的是「只有一处携带」，
// 不再是「经典先加载」。它能这么搬，是因为主干把 SpectrumFx.init 与 PLY_FX_* 别名推迟到
// plyFxHostBind()（岛模块体里调用），不再要求引擎在 app.js 求值时就位；宿主状态本身住在
// 主干的 PLY.fx 槽上，岛包只是执行体。ThemeCore/ApiCore/Realtime 不满足这个前提（app.js
// 在求值期就 configure/init 它们），照旧走经典链。
//
// 反方向也有一份契约，别只记得这一半：岛要把主干仍在按老名字调用的符号挂回
// globalThis（D3 的 globalThis.controllerT / controllerNav，D2c 的
// packages/library/browse.js 末尾那份 Object.assign(globalThis, {…})）。前提同样是
// 全局词法绑定会盖住 globalThis 属性——主干若声明了同名顶层 const/let，岛发布的契约
// 就静默失灵。所以 classic 侧新增同名声明、或岛少发布一个名字，都要一起改。

export function themeCore() {
  const T = globalThis.ThemeCore;
  if (!T) throw new Error("ui/host: ThemeCore is not loaded — /theme.js must ship before /dist/islands.js");
  return T;
}

// app.js registers the console's own theme engine (classic script → global
// function). When it is present the host owns cycles, system following and
// the canvas repaints; the island is only the button. Without it (kiosk and
// future shells that load the base modules but not app.js) the component runs
// the same ThemeCore engine itself — one contract, two mount points.
export function hasThemeHost() {
  return typeof globalThis.themeCycle === "function";
}

export function lightMq() {
  const T = themeCore();
  return typeof matchMedia === "function" ? matchMedia(T.LIGHT_QUERY) : null;
}

// The dictionary engine is declared `const I18n` in a classic script: a global
// LEXICAL binding, visible to our bundled module as a free name, but NOT a
// property of globalThis (ThemeCore etc. differ — they self-register). When the
// engine is later rewritten as a module the globalThis fallback picks it up, so
// islands keep working across that migration without touching call sites.
export function i18nEngine() {
  if (typeof I18n !== "undefined" && I18n) return I18n;
  return globalThis.I18n || null;
}

// 阶段 D3（方案 §5 packages/control）：点击派发表 `const ACT = {…}` 与控制台状态
// `const S = {…}` 和 I18n 一样是 classic 脚本的顶层 const —— 全局词法绑定，岛模块
// 能以自由标识符读到，但它们不是 globalThis 的属性。岛要注册 ACT 键、要读当前视图，
// 只能走这里，不能写 globalThis.ACT / globalThis.S。
export function actRegistry() {
  if (typeof ACT !== "undefined" && ACT) return ACT;
  return globalThis.ACT || null;
}

// 手机底栏的激活态要读 S.view / S.libTab；缺 app.js 的外壳（kiosk 等）返回 null，
// 由调用方退化成「无激活项」，绝不自己造一份状态。
export function appState() {
  if (typeof S !== "undefined" && S) return S;
  return globalThis.S || null;
}

// icon() 是 app.js 的顶层 function 声明（真挂在 globalThis 上），这里仍按同一套
// 「先自由名、后 globalThis」的探测顺序，避免主干把它改成 const 时岛静默失灵。
export function iconSvg(name, size = 16, cls = "") {
  const f = typeof icon === "function" ? icon : globalThis.icon;
  return typeof f === "function" ? f(name, size, cls) : "";
}
