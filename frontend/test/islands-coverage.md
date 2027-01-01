# 岛覆盖矩阵（P1-2①，2027-01-01，计划第三批-3）

把「哪条岛契约由哪枚钉持有、哪条只剩源码文本断言」显式列账，让组件级盲区可管理而非凭印象（对应复盘 §三-4 的真空段认定）。行=随产物出屏的岛/引擎，列=四层钉点。用例名可在 `e2e/` 直接 grep；源码文本断言指 `frontend/test/islands-bridge.test.cjs` 与 `internal/web/pwa.test.cjs` 的 match/doesNotMatch 类钉子。

## 主岛 /dist/islands.js（boot 同步面）

| 契约 | vm harness（internal/web） | e2e | 源码文本钉 | 备注 |
| --- | --- | --- | --- | --- |
| ThemeToggle 循环 auto→light→dark、播报、跨刷新持久 | theme 段经 host.js | theme.spec:1（循环+持久）、theme.spec:2（系统配色只影响 auto） | islands-bridge「re-publish」段 | 盲区：无 |
| VoiceField 听写流入/变更即止/二次点击只停不开/拒绝授权出 toast/晚渲染补装/换语言标签就地刷新/无 SR 环境降级 | voice harness 走主干路径 | voice.spec 七例逐条同名钉 | 同上 | 组件内部分支大半以屏幕行为形态钉死 |
| ControllerNav 四目标渲染/激活镜像/词条转义/侧栏设备组桥缺失让位/底栏路由/ACT 派发收抽屉/重绘焦点保持 | navPush 相关 harness | nav.spec 九例（手机视口段含底栏全链） | islands-bridge re-publish 段 + 反钉「底栏禁裸调 globalThis.openLibraryTab(」 | 底栏曲库跳必须走 xpLibraryTab 门控（推广轮二教训） |
| Spectrum 共挂（裁决：不切，见计划落地记录·推广轮二） | spectrum.test.cjs、播放器 harness | player.spec 频谱段 | islands.js 体 `plyFxHostBind?.()` 钉 | 切出=boot-kick 加一次 RTT，同步面零收益 |
| 岛↔主干桥四不变量（无模块语法/发布名单/遮蔽扫描/岛间互斥求值） | vm-assets assetSource 抛错 | — | islands-bridge 全六测试 | 数字下限 browse 38 / favorites 31 / player 81 |

## /dist/island-player.js（boot-kick）

| 契约 | vm harness | e2e | 源码文本钉 | 备注 |
| --- | --- | --- | --- | --- |
| 引擎随岛出屏、boot 恰好一取不重取 | control-player ISLAND_SOURCES 映射 | lazy-player:1 | islands-bridge 切块专项 + pwa.test 探针换载体 | |
| 睡眠占位槽两序收敛（岛先到/壳先画） | terminal harness 逐拍 | lazy-player:2 + player.spec 睡眠段 | islands.js `pb-sleep-slot` 双向钉 | |
| openPlayerLazy 同步快路径保时序 | 14 点契约面 harness | player.spec 全量 | islands-bridge `function openPlayerLazy` | |

## /dist/island-favorites.js（boot-kick）

| 契约 | vm harness | e2e | 源码文本钉 | 备注 |
| --- | --- | --- | --- | --- |
| pb-fav 心标与 #ov-favorites 空窗→落地补挂 | favorites.test.cjs | favorites.spec（心标两例含 boot 竞态） | islands.js `pb-fav` 钉 | 清退后壳生成面收窄为心标一族 |
| 收藏屏全契约（分页/搜索/批量/推送） | favorites + history harness | favorites.spec 余量 | — | 岛间引用一律 typeof 守卫（browse→favorites 方向） |

## /dist/island-library.js（**按需**，islandLazy）

| 契约 | vm harness | e2e | 源码文本钉 | 备注 |
| --- | --- | --- | --- | --- |
| boot 零抓取、首访恰好一取、往返轮询不重取 | （harness 恒同步装载，不覆盖此面） | lazy-library:1 | islands-bridge：islandLazy 在位 + 禁 boot-kick + URL 运行期拼接 + index.html 无静态引用 | |
| 切屏等待占位→整壳交棒（viewToken 防串台） | — | lazy-library:2（仅 setView 直切路径） | app.js `v === "library" && typeof lbState !== "function"` | 侧栏/底栏路径切屏前等岛、无占位——两路各钉各的 |
| 抓取失败置空可重试（islandLazy 的 catch 复位） | — | lazy-library:3（route.abort 首跳 → err toast 不切屏 → 二跳重发落地） | — | |
| 自定义元素随岛注册、boot 面不含引擎 | library-browser harness（vm-assets 装载 browse.js 同步形态） | lazy-library:1 探针 `"lb-artist-mode"` | islands-bridge 归属唯一 + pwa.test 反钉 islands.js 不带壳符号 + web_test.go 可服务清单 + sw 预缓存钉 | |
| 曲库屏 18 例全契约（骨架/卡片墙/分页/页签/工具栏/排序/搜索镜像/下钻/专辑层/艺术家索引/重绘不重取数/离开重建） | library + history-stack harness | library.spec 全量 | — | 「切时序不切契约」的主回归面 |
| 岛间跳曲库（播放器四跳/收藏两跳/主干 pl-page-add） | player/favorites harness 同步快路径 | controller.spec golden browse（手机底栏） | libraryIslandCall / libraryGated / xpLibraryTab 三处源码钉 | 禁止新增裸调用点（e2e 三片红的教训） |

## 已知盲区总账

1. ~~islandLazy 失败重试路径无 e2e~~ 已随本矩阵落地补钉（lazy-library 第三例）；2. 组件「内部逻辑分支」中未升格为屏幕行为的少数支（如 VoiceField 内部录音器状态机）仍只有 vm 假 DOM 间接覆盖——属 P1-2② 编译探针的判定对象，探针结论落计划台账，不预承诺测试栈。

维护口径：新切一块岛或新增桥接调用点时，本表加行、islands-bridge 加钉成对出现；删行必须同时删对应源码文本钉，防死钉堆积。
