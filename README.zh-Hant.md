# Zephyr HiFi Kit · 和風 HiFi 音樂播放套件

**版本 1.14 · 發布標籤 `v1.14`**

[語言選擇](README.md) · [简体中文](README.cn.md) · [English](README.en.md) · [安裝與部署](INSTALL.md) · [版本更新紀錄](CHANGELOG.md)

Zephyr HiFi Kit 把音樂檔案、曲庫與本機或網路播放設備接在一起：伺服器端讀取本機目錄或 NAS 共用區，透過內嵌 Web 控制台瀏覽音樂、管理播放佇列，支援 Windows 與 Linux 伺服器端以系統預設輸出直接發聲，並經 ZAT（Zephyr Audio Transport）把音訊串流到終端。同時保留終端註冊、軟體下發、授權與維護功能。

伺服器端支援 Linux amd64/arm64 與 Windows amd64；Linux 播放終端使用 ALSA 音訊版，Android 終端使用 AAudio。**Linux 與 Windows 伺服器端都能直接走系統預設輸出播放，也能推送到遠端終端；Windows 側不是會自動登記的系統服務。**

## 1.14 更新重點

1.14 把更新判定從「最新 tag」換成簽名頻道清單，並補齊伺服器端本機節點的系統資訊、播放佇列清除的兩選選單與均衡器三檔的可用性：

- 簽名頻道清單成為主源：`stable.json` 由發布私鑰簽出 ed25519 邊車 `.sig`，伺服器端先驗簽、再解析、下載後核 `sha256` 與 `size`；`sequence` 回退、`not_after` 逾期、驗簽未過或結構不合規都是硬失敗——拒絕本次更新、保留目前版本與上一次有效清單並在控制台明說驗簽失敗，絕不把拒絕降級成回落。只有傳輸層取不到才讓舊 GitHub Releases 源應答，並標成 `trust=fallback`；上次有效清單落盤只存原始位元組與邊車，重啟後重新驗簽，退避也分清單與整源兩級。
- 相容語義進了文件：`min_from` 宣告允許直接升到本版本的最低舊版本，低於門檻的執行個體把「立即套用」變成「需手動升級」並跳過自動套用；終端目標改由相容矩陣在 `min_server`/`max_server` 區間裡挑選，終端不再等伺服器端先動，也不會收到伺服器端驅動不了的 agent。
- 零設定跟隨簽名源：官方清單位址 `https://zephyr.hk/update/v1/<channel>.json` 與發布公開金鑰內建，預設 `stable`；`HIFIHUB_UPDATE_MANIFEST` 指內網或大陸鏡像、`HIFIHUB_UPDATE_CHANNEL` 換頻道、`HIFIHUB_RELEASE_KEYS` 在輪換重疊期追加金鑰（只增不替）、`HIFIHUB_ARTIFACT_HOSTS` 補產物網域，既有 `HIFIHUB_UPDATE_FEED` 指向 `.json` 按清單讀、指向非 `.json` 仍是純舊源；下載網域開放 GitHub Pages/raw 系，其餘仍要求與清單同源。
- 發布側：`cmd/release-keygen` 產生種子並列出要內建的公開金鑰行，`cmd/release-manifest` 掃 Release 產物算摘要與體積、遞增 `sequence`、保留歷史條目並寫 `index.json`，`-verify` 以二進位內建的根回讀校驗，`-pubkey` 在簽名前就回答這把鑰匙簽出的清單會不會被已發布執行個體整批拒收；`release-manifest.yml` 在 Release 發布後把清單簽名推送到預設分支的 `docs/update/v1/`，與站點共用 Pages 已在服務的同棵 docs 樹。版本口徑一律兩段——`min_from` 寫成 `1.10.0` 會讓所有 `1.10` 執行個體被判定低於門檻而停掉自動升級。
- 伺服器端本機節點補齊「系統資訊」：終端側採集件移植進 `hostinfo` 套件，新增 `GET /api/v1/nodes/{id}/system`，本機走行程內即時取樣（`source=live`）、終端回答最近心跳（`source=heartbeat`），差別由欄位暴露而不是藏在數字裡；主機列不再把伺服器端行程自身的 CPU/記憶體當成整機讀數，行程份額改走 `agent_cpu`/`agent_mem_mb`，磁碟與 `/metrics/server` 用同份讀數。主機名稱、核心字串與磁碟卷佈局只在管理員層出現。
- 本機的「網路診斷」與「軟體包體檢」由伺服器端行程自己執行：探針在後台跑完再走與 agent 完全相同的 Result 路徑落庫，抽屜不必按節點類型分支；探針目標由本套件固定（伺服器端監聽位址與兩個知名群播群組），請求不能指定主機或埠，`os-upgrade`/`apt-install`/`apt-source` 明確拒絕並給出應複製的指令，每輪寫 `node_command_host` 稽核，一輪只允許一個進行中的檢查；體檢刻意不跑 `apt-get update`（服務帳戶寫不動 `/var/lib/apt/lists`），改報索引陳舊度並隨 `packages` 回可升級數量與是否需要重啟。
- 播放佇列的「清空」改為兩選選單：「清空全部」保持既有行為（空表覆寫並停止播放），「清空未播放的曲目」只丟掉游標之後的尾段，已播放前綴與目前曲目原樣保留、帶上原 `position` 整表覆寫，因此不發 `stop`，目前曲目播完自然收尾；佇列為空與游標已在末行各有明確提示。
- 均衡器三檔真正可用：圖形檔在滑桿上方畫出只讀總響應曲線（前端合成伺服器端同條濾波鏈），雙擊桿歸零、點曲線跳到最近頻段，窄屏改橫向捲動；參量檔把曲線變成控件，拖點改頻率與增益、滾輪改 Q、觸屏長按進頻寬檔、雙擊加段、右鍵刪段，段數上限與伺服器端一致，數字表單折進 `<details>`；預設從下拉裡的一行名字改成縮圖曲線卡片，套用連均衡類型與濾波器一起換，另加 A/B 兩檔對比與虛線參考線。介面與 `dsp.go` 不動。
- 測試與閘門：清單結構與選型、相容矩陣區間、驗簽（篡改、回退、逾期、頻道不符、錯誤 key_id）、條件請求與快取重啟、兩級退避、回落只發生在傳輸失敗、`min_from` 阻擋自動套用、產物鏡像與 size 強校驗與下載網域白名單各有用例；前端補佇列選單結構、游標保留與兩條空態守衛，並釘住 Go 側與 shell 助手共用的標記名與兩段號口徑。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 自 1.10 的 v104 隨佇列清除選單升到 v105、隨 EQ 曲線升到 v106，本批合流後取 v107。
- 文件與官網：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 與官網三語頁面同步 1.14 重點與指標，含清單變數表、鏡像指令與兩段號口徑。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK（版本碼 1011000）、建置腳本、CI 預設值、容器映像、MCP 插件、官網下載入口與安裝腳本範例統一為 1.14。
## 1.05 更新重點（歷史版本）

1.05 是 1.04 之後的播放穩定性與曲庫效能批次：

- DLNA 渲染器離線判定修復：存在性改依 SSDP 通告週期判定，不再沿用終端心跳口徑，消除週期性誤判離線與隨之而來的播放失敗。
- 網盤掃描首個失敗揭露：本輪首個音訊檔案讀取失敗的具體原因同步進入即時進度、掃描結果與伺服器端日誌，日誌每輪僅記一則，後續失敗只計數不刷屏。
- 讀取失敗率熔斷與定時退避：網盤掃描觀察滿 50 個讀取樣本且失敗佔比不低於 90% 即中止本輪，保留已入索引曲目、掛載保持可用；觸發熔斷的來源定時掃描以 1 小時起指數退避、上限 12 小時，一輪走通即歸零，手動更新掃描不受影響。
- 文件夾瀏覽持久快照：無篩選的 folders 目錄頁依查詢與曲庫代號快取進 browse_cache 表，冷請求不再每次全庫掃描（約 2 秒），同參併發合併為一次計算；代號持久化跨重啟保留，掃描、音樂來源編輯與播放歷史寫入即整批作廢。
- 播放控制台徽標精簡：資訊列移除終端緩衝上方的連線狀態、輸出碼率與播放/暫停徽標，刪除隨之無引用的三語詞條。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 隨本批升到 v83。
- 文件與官網：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 與官網三語頁面同步 1.05 重點與指標。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI 預設值、容器映像、MCP 插件、官網下載入口與安裝腳本範例統一為 1.05。

## 1.04 更新重點（歷史版本）

1.04 是 1.03 之後的轉換透明化、跳轉狀態、隨機佇列與播放控制台批次：

- ALSA 回落揭露：終端直出（hw）開啟失敗回落 plug 時不再靜默轉換——SETUP 應答以機器可讀的 `alsa_plug_fallback` 前綴上報回落裝置與原因，伺服器端狀態投影 `output_fallback`，控制台播放條與播放詳細顯示「回落輸出」徽標，三語說明點名實際裝置並講清取樣格式由 ALSA plug 層轉換、非硬體位完美直通；停止播放或切換裝置即清除。
- 軟音量抖動與真實緩衝：S16 軟音量在位完美播放之外疊加 TPDF 抖動，消除小音量漸弱的量化失真與細節遺失；SETUP 應答上報終端真實緩衝幀數（無上報的舊終端回落 4096），控制台剩餘緩衝顯示終端自身數值。
- 跳轉中間態：seek 打斷轉碼鏈後、首幀寫入終端前，播放狀態上報 `seeking`，控制台在播放中顯示「正在跳轉…」警示徽標，暫停態不顯示，DTS 等重開耗時數秒時進度不再看似凍結。
- Android 終端說明：位完美（MQA/DoP）播放中音量滑桿停用時補三語提示，說明音量鎖定為 100% 的原因。
- 退出隨機恢復順序佇列：進入隨機前保存原本的線性順序（`sequence_order`），退出隨機時依目前曲目位置恢復順序佇列；隨機模式下的編輯與入隊也會同步維護該順序。
- 即時頻譜背景：播放控制台的頻響背景改由正在播放曲目的即時頻譜驅動；伺服器端提供 24 段對數頻段資料，控制台輪詢更新，閒置或暫停時回落至靜態中性曲線。
- 移除重新隨機按鈕：播放控制台移除「重新隨機」按鈕、對應動作與三語詞條，以及 `POST /nodes/{id}/queue/mode` 的 `reshuffle` 參數和 `reshuffle_not_supported` 錯誤；隨機模式下入隊新曲仍會自動重洗。
- 時長統一時鐘格式：播放控制台的佇列總時長與播放進度、曲目時長統一為補零時鐘格式（不足 1 小時 `mm:ss`，滿 1 小時 `hh:mm:ss`），並刪除 `queueDurationHours`/`queueDurationMinutes` 文案。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 隨本批升到 v82。
- 文件與官網：`README.md`、`README.cn.md`、`README.en.md`、`README.zh-Hant.md`、`INSTALL.md` 與官網三語頁面同步 1.04 重點與指標。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI 預設值、容器映像、MCP 插件、官網下載入口與安裝腳本範例統一為 1.04。

## 1.03 更新重點（歷史版本）

1.03 是 1.02 之後的終端升級與播放穩定性修復批次：

- 非 Debian 終端 tar.gz 自升級：Agent 心跳上報 `upgrade_format`（有 dpkg 為 `deb`，僅有 systemd 為 `tar.gz`），伺服器端按格式與建置類型下發管理版或音訊版 `hifihub-agent_<版本>_linux_<架構>[_audio].tar.gz`；終端校驗 SHA256 後安全解壓（拒絕絕對路徑、`..` 與符號連結），原子替換 `/usr/local/bin/hifihub-agent` 並可更新 systemd 單元，重啟失敗時嘗試恢復原檔案。缺少 `systemctl` 時明確報錯；舊版 1.02 非 Debian 終端首次需用新版安裝腳本手動升級一次。
- 切歌無聲修復：終端在 EOF 後復用 gapless 輸出 handle 前先重新啟用輸出（ALSA `snd_pcm_prepare`、AAudio `requestStart`、USB 重啟 pump），無法復用時完整重開；其他寫入失敗重建播放器並重試目前 chunk，仍失敗則以非致命 underrun 上報並釋放句柄，不再出現伺服器端顯示播放中但終端無聲。
- 播放延遲統計修復：`stageHist.quantile` 的 overflow 分桶索引越界 panic 修復，並補回歸測試。
- 裝置與播放控制台：裝置清單把本機音訊置頂並折疊播放裝置；播放控制台新增頻響背景，剩餘緩衝顯示改用終端自身緩衝數值。
- 隨機佇列：隨機模式下入隊新曲目時重新洗牌佇列，並保持目前（或自動播放的新）曲目錨定首位、游標歸零。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 升到 v78。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI 預設值、容器映像、MCP 插件、官網下載入口與安裝腳本範例統一為 1.03。

## 1.02 更新重點（歷史版本）

1.02 是 Safari 相容、三語收斂與終端控制台精簡批次：

- Safari 相容修復：舊版 Safari 上 `AudioContext.resume()` 的 TypeError 與頁面顯示問題已修復，並補齊三語 404、語言跳轉與 WebAudio 行為。
- 語言審計回歸修復：修正三語控制台與終端介面的 i18n 審計回歸。
- 終端控制台精簡：Linux／Windows 終端本機控制台收斂為唯讀播放控制台並補齊三語；Android 終端控制台同步完成繁中、簡中、英文三語在地化。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 升到 v76。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI、容器映像、MCP 插件與官網下載入口一律為 1.02。

## 1.01 更新重點（歷史版本）

1.01 是 1.0 之後的設定頁打磨與隨機佇列互動批次：前四條是本版新增，其餘條目為 1.0/0.99/0.98/0.97/0.96 引入、本版本全盤保留的內容。

- 設定頁繼續打磨：音樂來源列操作收進「更多…」選單，封面線上補全增加本輪進度條與「已處理 / 總數 / 已解決 / 待重試」摘要並在補全進行中輪詢刷新；維護、備份與還原、資料清理與歌詞清理拆分為各自獨立的忙碌狀態並顯示對應處理文案；連線資訊卡併入「關於我們」，授權資訊分區只保留金鑰管理；三語詞條與設定頁測試同步更新。
- 隨機佇列拖動與重新隨機：隨機播放中的佇列允許直接拖動調整順序，單條移動與整表改寫都保持 shuffle 模式並依新順序播放；播放主控台新增「重新隨機」按鈕，呼叫 `POST /nodes/{id}/queue/mode` 帶 `reshuffle:true`，目前曲目錨定首位後重新 Fisher-Yates 並設 `position=0`，一般模式請求仍保持冪等；Android 主控台佇列列標註「隨機播放中」，Linux 終端本機主控台顯示播放模式並在隨機／列表循環下允許上一首／下一首邊界環繞。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 升到 v74——兩條分支都把快取從 v73 升到 v74，合流後統一為 v74。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI、容器映像、MCP 插件與官網下載入口一律為 1.01。

- 斷線自動續播（T12 階段二）：終端短暫斷線（30 秒視窗內）後回線，服務端依斷點位置（pts 換算毫秒）自動續播目前曲目，agent 在斷線期間保持 PCM 緩衝駐留；斷線期間佇列有任何變動（跳轉／重排／清空）即放棄續播並向已回線終端補發 STOP 釋放聲卡；不可回跳的轉碼鏈自動回落到整曲重播。
- 軌間銜接最佳化（T10 階段一）：STOP 幀攜帶可選的 advance 提示，EOF 自動切曲隨帶該提示；agent 在 5 秒視窗內同裝置同格式曲目復用已輸出的 handle，縮短連續曲目間的空檔，逾時或格式變化回落到關閉-重開。
- 裝置拔出降級鏈（T13）：ZAT 協定新增機器可讀的 `device_gone` 錯誤碼，Linux／Android／Windows 三平台把輸出裝置消失以非致命方式回報；服務端依「節點預設 → 終端 default → 依 sort 掃其它已啟用輸出 → 全不可用則清續播標記、停播並給出點名原因的提示」降級；Windows 因 waveOut 沒有回呼，走 2 秒輪詢加 errno 的雙路徑冪等偵測。
- 播放歷史釘選與佇列單項操作（T18）：「最近聽過」新增服務端持久 `recent_pins` 短路表（依 kind 鍵控，專輯／藝人日後可直接加入），清單 pin 優先回傳，`POST /api/v1/history/pin` 暴露在 play 層；主控台歷史列新增 pin 按鈕、點擊不重排 DOM；佇列新增單項移除／移動端點，播放器面板可直接對單條操作。
- UE/UI 第二波次 · 接入鏈與手機基本盤：連線資訊卡集中顯示主控台位址；配對碼可列印、掃描即消耗；mDNS 主機名轉正並釘進憑證；文件把手機引導到 `.local` 主控台入口；抽屜與播放器彈窗接入瀏覽器歷史堆疊、新增防抖斷線橫幅與佇列加入重試態；觸控尺寸與輸入防放大擴展到 980px 斷點；殼層快照 stale-while-revalidate 與預壓縮資產快取；播放器改讀佇列快照與曲庫分頁視窗；總覽頁可一鍵續播上次播放脈絡。
- UE/UI 第二波次 · 終端健康與可觀測：各後端輸出欠載計數隨 STATUS 上報並端到端打通到主控台徽標與端點緩衝水位 meter；起播依四個里程碑逐終端打點直方圖；心跳採樣寫入有界終端指標環表並在終端詳情抽屜顯示 7 天資源趨勢圖；`agent-logs` 一鍵遠端取終端最近日誌（機密遮罩）並配主控台日誌抽屜。
- UE/UI 第二波次 · 水位閉環、換址與升級切面：緩衝狀態分級上報並依分級閉合 pacing，播放器水位由端到端投影驅動（T6）；終端對已遷移的服務端位址免重啟熱切換（T11）；升級失敗依階段歸類並顯示 Android 待確認列（T23），探索掃描與 agent 退回埠可覆寫，SSH 安裝完成後直接指向授權閘門。
- UE/UI 第二波次 · 終端側、遠端與前端收斂：終端主控台新增本機睡眠定時與佇列跳轉；Android 播放通知帶 MediaStyle 傳輸控件；zephyr-remote 取得播放清單 ls/show/play 動詞與唯讀 DSP 面板；Linux 與 Android 終端主控台新增最近歷史面板（P2-4）；前端收斂為工作階段、授權、/nodes 與時鐘的單一事實源，終端抽屜改差異重繪；佇列拖拽把手加觸感並拒絕隨機中的拖動，最近聽過卡片長出常聽清單與歷史整理。
- UE/UI 第二波次 · 設定頁打磨與安全：音樂來源操作折進「更多」選單，封面補全磁貼折進詳情列，冗長設定文案折成一句話結論；終端本機主控台新增 `HIFIHUB_AGENT_LOCAL_READONLY_AUTH` 開關（預設關閉）把唯讀請求置於鑑權之後；文件補上 Windows 房間定位與遠端存取指引。
- i18n 死鍵稽核閘門（S6）：新增零依賴腳本 `scripts/i18n-deadkeys.cjs`（錨點加括號配平加 `vm` 靜態求值，685 檔案語料），掛在 CI 前端套件之後；死鍵基線歸零（最後一個 `topology.intro` 已刪除）。
- 線上問題修復：SSH 探測不再被目標機缺少 `hostname`（exit 127）打斷；百度網盤音樂源列新增「重新授權」按鈕——刷新 token 並重新掛載，目錄、索引與掃描設定保持不變，webdav／baidu 源的「連線測試」不再被卡住；隨機模式下整張專輯／播放清單替換佇列時依請求首曲錨定重洗，不再尾部順接。
- 前端快取（1.0）：`sw.js` 的 `CACHE_VERSION` 從 v64 升到 v73。
- 拓撲視圖新增「網路播放設備」層：設備拓撲頁在 伺服器端→終端→終端掛載輸出 之外，把在線的網路播放設備（DLNA renderer、AirPlay 喇叭等）作為獨立層展示，含啟用狀態與失敗原因。
- 手機底部導覽把投放快捷換成播放清單，控制器底欄直達播放清單。
- 終端健康白盒化：agent 心跳加報進程級 CPU/記憶體（`/proc/self`）與佔用 DAC 的進程名，終端卡區分「整機 / agent 自身」兩組佔用並直接顯示佔用 DAC 的進程名；告警新增終端離線（`node_offline`）、溫度 ≥80 °C（`node_temp`）、CPU ≥90 %（`node_cpu`）三條規則，復用 ack 後 24 小時靜默遲滯防噪音。
- 紅外遙控音量鍵：`KEY_VOLUMEUP`/`KEY_VOLUMEDOWN`/`KEY_MUTE` 映射為音量步進（±5 %）與靜音切換，以 ZAT snapshot 音量為單一真值，與控制台滑桿同步。
- 斷線重連激進退避：斷線後前 30 秒用 1s,1s,2s,2s…（封頂 5s）快速重試，短閃斷秒級恢復；超出視窗回到原倍增序列，上限不變。
- 安全收口：已持有 SPKI pin 的終端在 TLS 探測逾時/握手失敗時拒絕明文回落（此前唯一的安全降級路徑），原因寫入快照 Detail 供控制台展示。
- 播放器顯示協商出的真實輸出率（`output_rate`），源率與輸出率不一致時給出警示徽章與解釋提示；PWA 離線冷啟動修復——`ZEPHYR_CONFIG` 內聯進 `index.html`、刪除 `server-config.js`，離線預快取清單不再漏檔導致斷網冷啟動拋錯。
- 前端護欄與併發補強：新增 ACT/CHG 靜態一致性測試（`data-act` 生產者×註冊表雙向比對，動態鍵顯式白名單），按確證清單刪除死詞條鍵、孤兒動作與零調用函數及無調用方的 album-regroup 維護路由；alerts 雙寫共享序號、拓撲刷新 busy 合併、AirPlay 配對輪詢在分頁隱藏時跳過。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 升到 v64（0.98 為 v61，導覽線 v62、拓撲線 v63、0.99 批次 v64；1.0 已再升到 v73；1.01 再升到 v74；1.02 升到 v76）。
- 「播放裝置」恢復為側欄可展開分組：入口展開後是 拓撲 / 裝置清單 / 軟體套件與來源 三個子項，分別把播放裝置頁切到拓撲圖、清單與軟體套件視圖；分組預設展開、展開狀態記在工作階段內，行動裝置的抽屜渲染同一份清單。
- 設定改為頂欄一鍵直達：頂欄的「管理員」下拉撤除，原位換成「設定」按鈕，點擊即開啟設定頁——管理員未解鎖時仍走設定頁內的解鎖卡片；原下拉裡的稱呼編輯與鎖定管理員入口在設定頁內照舊可達。圖示、title 與 aria-label 隨三語 `core.settings` 詞條調整。
- 音樂資料夾的本機目錄來源可就地改絕對路徑：設定→音樂資料夾裡，普通本機來源（非 U 碟卷）的「伺服器端絕對目錄」不再唯讀，直接改成正確位置即可——後端只為這一種情形放行 `target`，新路徑照舊過絕對路徑、目錄存在性與 `allowedRoots` 檢查；曲目身分是「來源 ID + 相對路徑」，指向同一批檔案時索引與播放統計原樣保留，無須刪來源重加，U 碟卷的列仍拒絕改路徑。
- SMB 來源採納系統掛載點：服務以非特權帳號執行，自行建立 CIFS 掛載不可行，因此 SMB 來源可以填寫 fstab/systemd automount 已在掛載的目錄——`/proc/mounts` 裡該目錄確為同一 host+share 的 cifs 掛載即被採納，`Mount()` 只檢查內核條目、絕不呼叫 `mount.cifs`，卸載/歸檔/刪除也不釋放系統掛載；目錄恰為該共享系統掛載的 local 列還能就地改標成 SMB 來源（索引、統計與曲目身分全留），掛載列新增唯讀 `external` 欄位供前端辨識。
- 隨機佇列落到實處：佇列表那個隱藏的 `shuffle_order` 凍結排列取消了。開啟隨機時，把「目前曲目錨定首位、其餘 Fisher-Yates」的結果直接寫進 `playback_queue.track_ids` 並清空順序欄，畫面上看到的順序就是實際播放順序。上一首／下一首與片尾環繞因此改成 `pos±1` 遞進；舊庫裡仍存著凍結排列的列，在第一次讀取時惰性收攏；隨機狀態下的手動編輯保留使用者排的新順序；關閉隨機則把隨機順序原樣留作線性順序。控制台移除「隨機時禁止拖動」的限制，切換模式後依介面回應重繪佇列，並給出「已按隨機順序鎖定佇列，可拖動調整」的提示（三語詞條已補）。
- 備份與維護從十張卡收成七張：「音樂分類整理」「專輯重新分組」「標籤編碼修復」合成一張「曲庫資訊修復」（補齊缺少的標籤／修復亂碼標籤），兩張危險卡合成一張「資料清理」（全部曲目索引／操作日誌）。專輯重新分組不再有獨立入口——重新讀取全部檔案、補齊缺少的標籤與修復亂碼標籤都會重算所觸及曲目的分組，`/settings/maintenance/album-regroup` 端點仍為升級回填保留。曲庫語境的「中繼資料」在介面與錯誤文案裡一律改稱「標籤」；軟體包與 APT 的 metadata 是另一回事，仍寫作「中繼資料」。
- 危險動作先給數字：清空全部曲目索引的確認框帶上目前曲數；清理孤兒封面先讀新增的 `GET /settings/maintenance/orphan-covers-preview` 取得記錄筆數與佔用位元組，再進確認框；索引清空與封面清理都要過空檔檢查（播放中回 409 `maintenance_playback_active`）。另有十五組文案精簡與 88 條未引用詞條清理。
- `POST /settings/maintenance/text-repair` 補上確認權杖（不相容變更）：請求內容必須帶 `{"confirm":"REPAIR"}`，缺少或數值錯誤回 400 `text_repair_confirmation_required`。仍快取舊版控制台的瀏覽器按「修復亂碼標籤」會直接吃到這個 400 並讀到對應提示，直到 service worker 取到本版。
- 百度網盤授權不再卡在上彈窗：控制台是 `https://zephyr.local`、回調頁是 `http://zephyr.local:18931/callback`，跨來源讀不到 `popup.location.href`，回調頁又自行關閉，舊邏輯拿到空 code 就提示「授權未完成」並退出，取碼介面從未被呼叫。現在輪詢結束後一律呼叫取碼介面、`code` 允許空字串，上彈窗被攔截也走伺服器端擷取的路徑；只有取碼失敗才回報錯誤，`oauth_callback_timeout` 另有專屬提示，指明這台裝置必須能開啟哪個位址。這一處取碼單獨放寬到 130 秒——伺服器端等回調要握住整整兩分鐘才回 504，控制台預設的 30 秒會先掐斷，讓專屬提示變成通用的逾時訊息。
- 拓撲頁的伺服器端本機音訊收成摺疊清單：主機卡的輸出改用與終端同款的逐列清單，預設摺起，展開與否記在本機儲存因而重新載入後仍在原位；聲音確實從主機播出時強制展開且不給摺疊按鈕，正在播放的輸出不會被收進看不見的地方。
- 統一發布（1.0）：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI、容器映像、MCP 插件與官網下載入口一律為 1.0。
- 升級建議：1.0 本批仍只是換二進位與內嵌控制台，新增的 `recent_pins` 歷史釘選表與終端指標環表由程式自動建表遷移，曲庫索引、播放佇列與授權檔都不涉及資料搬遷；續播、軌間銜接與裝置拔出降級依賴終端協定增強，建議伺服器端與終端（Linux agent、Android APK）同批升級，舊終端上這些能力自動退化為原有行為。0.99 相對 0.98 只是換二進位與內嵌控制台；0.97 相對 0.96 也只是換二進位，佇列的 `shuffle_order` 欄由程式自行清空，轉碼播放與 DTS 環繞碟依賴 ffmpeg，U 碟自動掛載所需的 udev 鏈已在 0.96 落盤（見 [INSTALL.md](INSTALL.md)）。詳見 [CHANGELOG.md](CHANGELOG.md) 的「建議與升級注意事項」。

## 目前能力與界線

| 面向 | 已實作行為與限制 |
|---|---|
| 音樂來源 | 四種掛載類型：伺服器端本機目錄（`local`）、SMB/NAS（`smb`）、WebDAV（`webdav`）、百度網盤（`baidu`）。Windows 走系統 SMB/UNC 工作階段，Linux 用核心 `mount.cifs` 掛載，fstab/systemd 已掛載的目錄會被採納為外部來源；WebDAV 憑證經 secretbox 密封、TLS 支援系統驗證／指紋釘選／明確跳過，入庫前先做 Range 探查；百度網盤走 OAuth2 與伺服器端回呼取權令，只索引掛載目錄範圍內的內容，支援即時目錄瀏覽與按需入庫。U 盤插入由隨包 udev 規則觸發 systemd 唯讀掛載，曲庫出現「待確認」卡片，可一鍵採納或忽略 |
| 來源生命週期 | 同一個實際來源會沿用既有來源；預設增量掃描，依檔案大小與修改時間跳過未變動者；可完整重掃；歸檔保留索引與來源身分，不刪除原始音樂 |
| 曲庫 | 藝人、專輯、曲目、類型、年份、作曲家、資料夾瀏覽；搜尋、排序、分頁、收藏、播放列表、歷史與收聽統計 |
| 音訊格式 | 原生解碼 FLAC（Linux 音訊版走 libFLAC，其他建置走純 Go 實作）與 16/24-bit 整數 PCM WAV；DSF/DFF 以 DoP 打包輸出、立體聲上限約 DSD256，更高自動轉 PCM，原生 DSD 與 DST 未實作；DTS-in-WAV 環繞碟經 ffmpeg 降混立體聲並做整數限幅（需系統裝有 ffmpeg）；外掛 `.cue`（UTF-8/UTF-16 編碼識別、多 `FILE` 區塊、CD 影格索引）把整軌 WAV/FLAC 鏡像切成虛擬分軌，原生解碼與 ffmpeg 轉換都帶樣本視窗。MP3/AAC/ALAC/OGG/OPUS 只編目與識別編碼、伺服器端不解碼播放，唯一例外是 DLNA 渲染器宣告支援時原檔直透、由裝置自行解碼；網盤來源不放行 CUE 分軌與 DSD/MQA 直通 |
| 位元完美與 MQA | MQA / MQA-CD 只做識別與位元完美直通，展開交給支援 MQA 的 DAC，伺服器端不含 MQA 解碼實作；需終端上報 MQA 能力並走 `hw:` 輸出，期間軟體音量鎖定、DSP 旁通。DSD 的 DoP 輸出同樣只適用於遠端音訊終端且需在該裝置手動開啟（預設轉 PCM）。伺服器端本機發聲只有 PCM 通路 |
| 播放 | ZAT 串流、伺服器端本機輸出（Windows 經 WinMM，Linux 經 aplay/pw-play/paplay）與網路輸出（UPnP/DLNA 渲染器，AirPlay 喇叭僅限 Linux 伺服器端）；每個播放設備獨立的佇列與 4 種播放模式（順序／循環全部／單曲循環／隨機，空閒設備入佇列即播）、暫停/續播/停止、跳轉、音量與睡眠計時器；每裝置獨立等化（16 段 graphic EQ + ≤8 段 RBJ PEQ + 前級增益 + 軟限幅）在伺服器端 PCM 通路內生效；取樣率依終端能力協商，只下調到不超過來源取樣率的最高檔，不悄悄升頻 |
| 網路播放輸出 | UPnP/DLNA 渲染器與（僅 Linux 伺服器端）AirPlay 喇叭由發現迴圈直接登記進「播放設備」，**預設未啟用**；任何推送入口都會先查啟用狀態，未啟用即回報 `device_not_activated`，不建立輸出端點、不啟動 sidecar、不送音訊。啟用狀態跟著穩定識別（DLNA UDN、AirPlay 裝置 id）走，換 IP、重新發現或伺服器重啟都不遺失；離線只標離線，不自動刪除。DLNA 由喇叭自行到一次性權令的拉流埠 `7900` 取音訊，防火牆需為可信網段放行該埠 |
| 播放協議 | 自研 ZAT：首 4 位元組嗅探 TLS/ZAT1 與版本、TLS 1.3、明文策略 auto/off/require、註冊下發 SPKI pin 且已釘選的終端拒絕明文回落、斷線 30 秒內重連續播、轉移播放同步握手。DLNA：伺服器端作為控制點驅動區域網路渲染器（M-SEARCH 發現 → GetProtocolInfo 取能力 → SetAVTransportURI 拉流），渲染器宣告支援的格式原檔直透。AirPlay：經 `cliairplay` 子行程推流，RAOP 與 AirPlay 2 雙識別、支援 HomeKit PIN 配對與設密碼的喇叭，固定 44.1 kHz/16-bit 立體聲、一臺一行程、一次只推一臺。對外沒有可直連播放的 HTTP 音訊流端點 |
| 管理員 | 單一管理員、工作階段 Cookie 與姓名／稱呼；本機 localhost 自動取得信任工作階段，遠端管理仍須明確登入；不是多使用者帳號系統，也沒有角色切換，敏感處理程序在伺服器端會再次驗證 |
| 首次使用 | 可跳過的歡迎頁與三步驟引導；姓名／稱呼與進度會持久保存；跳過不會建立密碼、不會自動裝終端、也不會繞過權限 |
| 終端 | 一次性註冊令牌、SSH 自動安裝（需確認主機指紋）、上線狀態、逐台終端授權、DAC 與播放保護設定、Linux 軟體安裝與系統維護 |
| 下發與授權 | 簽名產物、BOM 期望態、任務、灰度下發與稽核日誌；應用目錄區分公開應用與自行上傳；內建 3 個終端席位，可匯入離線簽名的許可證擴充 |
| 介面語言 | 簡體中文、繁體中文與英文三語：Web 控制台、Linux 終端本機控制台、Android 終端與官網都隨語言切換；伺服器端只回語意化錯誤碼、由前端詞條表在地化，缺譯與死鍵由 CI 閘門校驗；PWA 離線外殼帶快照與回滾，並遵循 `prefers-reduced-motion` |
| 效能與工程 | 儲存層唯讀連線池讓瀏覽與播放熱讀不再排隊在單一寫入連線之後；瀏覽快取依曲庫世代失效，配持久快照與同參併發合併；回應統一弱 ETag 與 gzip；封面依內容雜湊儲存並移出 SQLite；掃描支援增量、定時與 fsnotify 觸發，讀取失敗率熔斷後以 1 小時起指數退避、上限 12 小時；播放請求裝填即返回、握手與舊串流收尾轉入背景；播放門控把維護與下發任務排進空閒視窗；終端灰度發布依 ring 收斂，配 rollouts／BOM 回退與自訂 apt 來源 |
| 智慧代理接入 | `hifihub-player` MCP 插件沿用伺服器端管理 API，提供曲庫檢索、佇列與播放控制、每設備等化；本機自動取得管理工作階段，遠端部署要自備工作階段 Cookie；不會繞過席位授權與播放門控 |
| 維護 | 音樂資料匯出/還原、封面容量/缺失/孤兒統計與清理；曲庫匯出只含封面中繼資料，封面檔必須跟著整個資料目錄一起備份。這不是包含密碼、節點身分與原始音訊的整機備份 |

以上描述的是原始碼層級的能力，不是各平台的驗收結論。1.14 依 CI 驗證流水線執行（含 Windows 實機任務與音訊建置測試），本機正式環境也持續在跑；仍不宣稱所有格式、每一台 DAC 與所有 NAS 都已驗證。同一份曲庫可在多台裝置獨立收聽，但伺服器端不做跨終端時鐘同步，因此不能以「同步多房間」系統驗收。

### 音訊建置怎麼選

- **管理版伺服器端**：純 Go 建置可解碼 FLAC（16/24/32-bit）與受支援的整數 PCM WAV；Linux 的 CGO 音訊版使用 libFLAC。MQA / MQA-CD 可識別並位元完美直通至 DAC（不重取樣、鎖定軟體音量），展開由 DAC 完成；DSD 預設轉換為 PCM，依播放裝置明確選擇 DoP 後才位元完美直通，立體聲上限約 DSD256、更高自動轉 PCM；CUE 整軌鏡像切為虛擬分軌、DTS-in-WAV 環繞碟經 ffmpeg 降混立體聲；MP3/AAC/ALAC/OGG/OPUS 與 32-bit 浮點 WAV 不在伺服器端解碼範圍，僅 DLNA 直透例外；不支援 DoP 時使用 ffmpeg PCM 回退；原生 DSD 傳輸待後續版本。
- **伺服器端本機音訊**：枚舉本機真實輸出（`win:<guid>`／`hw:C,D`／PipeWire·Pulse sink），選哪台走哪台，不占終端席位；未選擇時走系統預設設備。Windows 經 WinMM，Linux 把 S16LE 裸 PCM 交由 `aplay`／`pw-play`／`paplay`；兩者都支援 S16LE、既有取樣率與最多雙聲道，其他 PCM/DSD 由 ffmpeg 轉換；不支援 MQA/DoP 位元完美直通。Linux 端需要裝有上述任一命令，並且執行帳號在 `audio` 群組內。
- **AirPlay 輸出**：只有 Linux 伺服器端能做 AirPlay 發送端，因為上游 `cliairplay` 只發布 Linux 二進位。解碼後的 S16LE PCM（44.1 kHz／立體聲，DSD 與更高取樣率先轉成 PCM）從標準輸入餵給 `cliairplay`，RAOP 與 AirPlay 2 的會話由它建立；喇叭是被推的一方，不會回頭連伺服器端，所以不必額外開放監聽埠，前提是伺服器端與喇叭在同一可達網段、mDNS 組播通得過去。一次只推一台喇叭，多房間留待後續版本；`cliairplay` 缺失或驗證不過時，這條路徑顯示原因並停用，其他播放不受影響。
- **管理版 Linux 終端**：沒有 ALSA 播放後端，只能管理與接收下發，不能真的用 ZAT 發聲。要播放請改裝音訊版終端。
- **音訊版 Linux 終端**：CGO + ALSA。能否保留原始取樣率與位元深度，取決於 DAC、設備選擇、音量等設定，「位元完美」不是無條件保證。
- **Linux 終端支援矩陣**：首批正式支援 Ubuntu 22.04/24.04、Debian 12 與 Raspberry Pi OS Bookworm；`ID_LIKE` 指向 Debian/Ubuntu 的同源衍生版（例如 Armbian）會在警告後繼續安裝。管理包與音訊包都提供 amd64、arm64、armhf；Raspberry Pi OS 不支援 amd64。有聲卡的終端優先裝音訊包。安裝腳本與終端控制台都會顯示相容性檢查結果。
- **Android**：AAudio 會先要求獨佔模式，必要時退回共用模式；實際結果依設備與系統音訊路徑而異。
- `ffmpeg` 為安裝期依賴：Linux 安裝腳本偵測到缺失時會自動安裝（容器鏡像已內建），Windows 啟動腳本偵測到缺失時給出 `winget install Gyan.FFmpeg` 命令，ZIP 仍不捆綁外部工具；自備的二進位可用 `HIFIHUB_FFMPEG` 指定。`ffprobe` 與 GPG 仍為按功能自行選擇的安裝項目，各功能的用途與目前解碼限制見 [INSTALL.md](INSTALL.md)；裝了這些工具不代表所有播放格式就自動可用。

## 適用場景

從一間聽音室到一片多終端 Hi-Fi 機群——Zephyr HiFi Kit 把 Roon / HQPlayer 播放終端、x86 小主機與樹莓派 ARM 終端收斂到一臺 Linux 或 Windows 伺服器端，統一編排、簽名下發、灰度推進。

- **多終端 Hi-Fi 機群**：一臺伺服器端統管多臺播放終端，Roon Bridge、HQPlayer NAA 與系統更新走同一條 GPG 簽名下發鏈，期望態一處定義、全機群收斂。
- **聽音室與音響展廳**：試聽位與展示機群集中編排，按房間、別名分組管理；播放門控雙側攔截，升級與停服務絕不中斷正在進行的試聽。
- **一套曲庫，多處獨立聽音**：客廳、書房、臥室各一臺樹莓派或小主機，共用同一份曲庫、收藏與聆聽統計，各自獨立選曲與發聲；統一期望態、逐房間灰度升級，一條命令入網，誤刪可撤銷恢復。
- **Roon / HQPlayer 重度用戶**：已在跑 Roon Core / HQPlayer 的發燒友，把 NAA 終端與版本收斂到一個可回滾的下發源，BOM 歷史完整保留、隨時回退。
- **運維與集成商**：為客戶批量部署與遠程運維——席位授權、灰度環推進、操作日誌、獨立命令通道與 mDNS / SSDP 網路診斷，一個控制台看全。
- **離線 / 隔離內網**：主金鑰與許可證離線簽發，伺服器端只驗簽；純 Go 單二進制、SQLite 單文件，整鏈路可在隔離 LAN 閉環運行，不訪問公網。

平台覆蓋面：伺服器端 **Linux 多架構 / Windows amd64** · 管理終端 **amd64 / arm64 / armhf** · Linux 音訊終端 **amd64 / arm64 / armhf**（x86 小主機 · 樹莓派 4/5 · 樹莓派 2/3）· 應用 **Roon Bridge / HQPlayer NAA / 系統更新**。

## 功能明細九域

不是路線圖，不是占位。以下每一項都在倉庫裏有對應的 Go 代碼、API 路由與端到端冒煙斷言。官網首屏只保留摘要，完整明細以本節為準。

### 下發核心

應用目錄與多架構產物倉庫，入庫強制 GPG 驗簽。BOM 期望態支援草稿、校驗、發布、導入、導出與歷史回滾；任務狀態機貫穿預檢到驗證，失敗自動回滾。

- 產物入庫 enforce 驗簽，未簽名直接拒絕
- BOM 版本歷史完整保留，可回滾到任意已發布版本
- 播放門控：播放中絕不中斷，等空閒再動服務
- 10 段任務狀態機 + 失敗回滾鏈

### 終端生命週期

一次性註冊令牌（TTL 可選）、三步添加嚮導、終端配置面板，以及註銷後的撤銷恢復。

- 別名 · 房間 · 期望 BOM · DAC 仲裁
- 播放保護 · 維護窗口 · 離線閾值
- 註銷 + 撤銷恢復，誤操作可回退

### 授權與許可

離線簽名許可證啟動，席位實時占用統計，逐終端授權與撤銷。

- 許可證離線簽發，伺服器端只驗簽
- 下發前許可證 + 授權雙門禁
- 席位占用可視化，超額即時攔截

### 運維與診斷

遠程 apt 檢查與升級走獨立命令通道；mDNS / SSDP / 多播網路診斷；內核待重啟訊息。

- 分階段發布按環推進，環內未完成禁止推進
- 系統升級受播放保護雙側攔截
- 網路診斷定位發現協議故障

### 安全信任根

離線主金鑰、受控簽名子金鑰、伺服器端公鑰信任根三層分工，金鑰導入與信任根導出。

- 伺服器端永不持有私鑰
- 終端本地控制台變更需節點金鑰
- 操作日誌 + CSV / JSON 導出

### 音樂與音訊設備

從主頁開始聽音，全站播放欄隨頁可用；分類曲庫與收藏便於選曲，音訊設備集中管理播放設備。

- 主頁與全站播放欄
- 分類曲庫與收藏
- 音訊設備添加與管理終端

### 終端 Agent

註冊、心跳、快照；任務執行覆蓋 apt、dpkg、配置渲染與 systemd 單元白名單；DAC 仲裁執行與播放保護本地門禁；自帶本地控制台（服務、系統更新、網路診斷、電源）。以 root 運行，但每個動作都被白名單與開關約束（amd64 / arm64 / armhf、ALLOW_POWER、ALLOW_LOCAL、節點金鑰門禁）。

### 音訊解決方案 · 自有 ZAT 協議

不止編排別人的播放終端——Zephyr HiFi Kit 自己就是一條完整音訊鏈路：本地目錄、SMB/CIFS、WebDAV 與百度網盤四種來源入庫，U 盤插入即唯讀掛載待採納；按文件頭識別容器與編碼，伺服器端 FLAC 與整數 PCM WAV 原生解碼、外掛 CUE 把整軌鏡像切成虛擬分軌、DTS-in-WAV 環繞碟經 ffmpeg 降混限幅、DSF/DFF 以 DoP 輸出、MQA / MQA-CD 識別後位元完美直通交給 DAC 展開，再經自有 ZAT 協議（取樣時鐘 PTS、節點金鑰鑑權、授權門禁）推到終端 ALSA 位元完美發聲，也可交給區域網路的 DLNA 渲染器與 AirPlay 喇叭。每臺播放裝置都擁有獨立佇列、播放模式與等化。

- 本地目錄 / SMB / WebDAV / 百度網盤四種來源，U 盤插入待確認採納
- FLAC 與整數 WAV 原生解碼，按文件頭識別格式，libFLAC 真實解碼
- CUE 整軌鏡像切虛擬分軌，DTS-in-WAV 經 ffmpeg 降混立體聲並限幅
- DSF/DFF 走 DoP（立體聲、上限約 DSD256），MQA 識別後位元完美直通由 DAC 展開
- ZAT 推流：取樣時鐘 PTS · 節點金鑰鑑權 · 授權門禁 · 斷線 30 秒內重連續播
- DLNA 裝置宣告支援時原檔直透自解碼，AirPlay 經 cliairplay 推送；每臺裝置獨立佇列與 16 段 EQ/PEQ
- 終端 ALSA 位元完美輸出 + 正在播放控制台

### 自動更新 · 伺服器端自升級 + 終端收斂

伺服器端週期檢測發布源最新版本，經 feed SHA256 摘要、可選 GPG 驗簽與包內 SHA256SUMS 三重校驗後原子置換二進制並重啟，同時重新整理終端分發集。終端 Agent 版本恆跟隨伺服器端：按灰度環逐批下發簽名升級命令，下載、校驗、dpkg、重啟全自動，心跳確認版本後才判定收斂；失敗退避重試、達上限掛起可一鍵重試，播放中的終端自動等待空閒。離線內網把發布源指向鏡像即可閉環。

- 三重校驗 + 原子置換，崩潰不留半截二進制
- 灰度環整環對齊才推進，並行數與重試上限可調
- 播放保護雙側門禁，升級絕不中斷出聲
- 控制台實時狀態：檢查 · 升級 · 收斂 · 掛起重試

## 取得 1.14

到[專案 Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases)選 `v1.14`，下載後核對發布用的 SHA-256 校驗碼。下表只說明檔名與用途，不代表資產已上傳完成。

| 用途 | 發布資產 |
|---|---|
| 多架構 Linux 管理版伺服器端 | `Zephyr-HiFi-Kit-server-1.11.tar.gz` |
| Linux 音訊版伺服器端 | `Zephyr-HiFi-Kit-server-1.14-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-1.14-audio-arm64.tar.gz` |
| Windows amd64 伺服器端 | `Zephyr-HiFi-Kit-server-1.14-windows-amd64.zip` |
| Windows amd64 伺服器端安裝程式（可選，按目前使用者安裝） | `Zephyr-HiFi-Kit-server-1.14-windows-amd64-setup.exe` |
| Linux 管理版終端 deb | `Zephyr-HiFi-Kit-terminal-1.14-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-1.14-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-1.14-linux-armhf.deb` |
| Linux 管理版終端合集 | `Zephyr-HiFi-Kit-terminal-1.14-linux.tar.gz` |
| Linux 音訊終端包 | `Zephyr-HiFi-Kit-terminal-1.14-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-1.14-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-1.14-audio-armhf.tar.gz` |
| Android 終端 | `Zephyr-HiFi-Kit-terminal-1.11.apk` |
| 智慧代理插件（MCP） | `Zephyr-HiFi-Kit-mcp-plugin-1.14-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| 容器映像 | `ghcr.io/eyebright/zephyr-hifi-kit-server:1.14` |

對外產品名稱統一為 Zephyr HiFi Kit，**內部的 `hifihub` 服務名、路徑、環境變數與 API 維持相容**。終端 deb 的 `Package:` 欄位仍是 `hifihub-agent`；`/dl/` 下管理包使用 `hifihub-agent_1.14_<arch>.deb`，音訊包使用 `hifihub-agent_1.14_<arch>_audio.deb`。不要只為了配合新名字去改現有設定。

智慧代理插件與伺服器端同版本發布：解壓縮 `Zephyr-HiFi-Kit-mcp-plugin-1.14-<平台>.zip`，把裡面的 `hifihub-player` 目錄放進智慧代理的插件目錄即可；包內的 `.mcp.json` 已依平台指向對應的 `bin/hifihub-mcp`。預設連線 `http://127.0.0.1:8080` 並自動取得管理工作階段；遠端部署要自行設定 `HIFIHUB_BASE_URL` 與 `HIFIHUB_SESSION_COOKIE`。詳見[插件說明](plugins/hifihub-player/README.md)。

## 快速開始

### Windows 伺服器端

在 PowerShell 中執行一句話安裝（自動定位最新 Release、下載 `setup.exe` 並依發布 `SHA256SUMS` 校驗後靜默安裝）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -Command "irm https://zephyr.hk/install.ps1 | iex"
```

腳本使用現有的 `Zephyr-HiFi-Kit-server-1.14-windows-amd64-setup.exe`，按目前使用者安裝到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，建立開始功能表入口與登入自啟，不註冊 Windows 服務、不改防火牆與執行原則；裝完後在前景啟動伺服器端，`Ctrl+C` 停止。僅支援 Windows amd64（ARM64 Windows 11 走 x64 模擬，不支援 32 位）；`irm | iex` 無法直接傳參，指定版本用 `$env:ZEPHYR_VERSION='1.14'`，保存腳本後也可用 `-Version 1.14`、`-DryRun`、`-NoStart`。詳見 [INSTALL.md](INSTALL.md) 2.1。

離線或受限環境可手動安裝：解開 ZIP，在 PowerShell 中進入解壓後的同名目錄：

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-1.14-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-1.14-windows-amd64
.\start.ps1
```

開啟 `http://localhost:8080/`。啟動腳本預設 HTTP `127.0.0.1:8080`、ZAT `0.0.0.0:7800`，資料存放在 `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data`。搬移安裝時，要在啟動前用 `HIFIHUB_DATA_DIR` 指回原本的資料目錄。這個腳本預設關閉伺服器端自我更新、自動套用更新與終端版本收斂。要直接發聲時，在側欄「播放設備」頁選「伺服器端本機音訊」，詳見 [INSTALL.md](INSTALL.md) 2.6。

如果 PowerShell 的執行原則限制腳本，不要全域關閉執行原則；[安裝指南](INSTALL.md)給了手動設定環境變數後直接執行 EXE 的等價做法。要開放區網存取，必須明確設定 `HIFIHUB_LISTEN`、防火牆只放行給可信區網對端，並留意 TLS/反代限制。TCP 8080 是 HTTP/API/下載，TCP 7800 是 ZAT。改綁定位址不會同時開啟遠端管理員登入；在開放任何監聽之前，請先讀下面的驗證與反向代理說明。

同一版另有一個 `Zephyr-HiFi-Kit-server-1.14-windows-amd64-setup.exe`：它裝的就是上面那個 ZIP 的目錄內容，按目前使用者放到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，提供開始功能表入口與選用的登入自啟；不註冊 Windows 服務、不開放防火牆規則、也不動執行原則，解除安裝時只刪程式目錄、保留資料目錄。詳見 [INSTALL.md](INSTALL.md) 2.10。

Windows 發行組合裡的 `dist/` 是管理版終端分發包。要真的用 Linux 終端播放，請依 [INSTALL.md](INSTALL.md) 換成同版本、相符架構的音訊分發包（安裝腳本、音訊 deb 與 `SHA256SUMS` 要一起更新），並先完成這一步再開啟自動收斂；否則管理包可能把有音訊能力的終端蓋掉。Windows 的升級是手動流程：停止播放與伺服器程序 → 完整備份資料目錄與設定 → 替換程式與分發包 → 用同一個資料路徑重新啟動。本包不承諾原地自我更新。本機來源路徑指的是伺服器端那台電腦，不是瀏覽器所在的電腦；Windows 讀取 SMB 共用時用的是伺服器端帳號的網路工作階段與共用權限。

### Linux 伺服器端

請在可信網路環境安裝。Linux 範本預設監聽 `0.0.0.0:8080`，啟動前先限制網路入口。

在伺服器端機器上執行一句話安裝（自動定位最新 Release、依架構挑選安裝包、以發布 `SHA256SUMS` 校驗後執行包內 `server/install.sh`）：

```sh
curl -fsSL https://zephyr.hk/install.sh | sudo bash
```

僅支援 Linux amd64/arm64，需要 root 與 systemd；預設安裝管理版，音訊版追加 `--audio`（`curl -fsSL https://zephyr.hk/install.sh | sudo bash -s -- --audio`），指定版本用 `--version 1.14`，只看解析結果用 `--dry-run`。

離線或受限環境可手動安裝：

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-1.11.tar.gz
cd Zephyr-HiFi-Kit-server-1.14/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

需要伺服器端原生 FLAC 解碼時，改用相符架構的音訊版包（或上面一句話命令加 `--audio`），並安裝對應的 libFLAC 執行期函式庫。設定留在 `/etc/hifihub/server.env`，狀態留在 `/var/lib/hifihub-server`。沒有桌面的 Linux 機器可以用 SSH 本機埠轉發，在瀏覽器以 localhost 完成首次設定；詳見安裝指南。

### 歡迎頁與三步驟引導

1. **管理員與安全**：在伺服器端本機的 localhost 建立管理員，名字 1–40 字元、密碼至少 12 字元。這個名字只用在首頁問候，不是另一個登入帳號；既有管理員在本機 localhost 會自動登入，遠端使用仍要輸入密碼。
2. **加入音樂來源**：到「設定 → 音樂資料夾」新增本機目錄或 NAS 共用區，啟用/掛載、測試連線並掃描；這一步也可以之後再做。
3. **接上播放終端**：在終端中心簽發一次性令牌，到目標設備上手動安裝，確認上線後授權，再選它的音訊輸出。

歡迎頁可以選「跳過，我自己設定」，之後從「設定 → 管理員與偏好」繼續。跳過只是把引導藏起來，並不代表設定完成；按「開始聆聽」會結束引導並回到首頁，不會自動播放。已有管理員的舊實例不會被強制重設密碼或重跑引導。

**初始設定比登入更嚴格**：目前實作只允許從本機 localhost 進行初始設定。管理員登入接受安全內容（伺服器端認得的 TLS，或嚴格的 loopback 直連），並且在 `HIFIHUB_ADMIN_ALLOW_HTTP=true`（出廠預設）下，也允許來自私有／區網位址的明文 HTTP 管理請求；公開或非私有來源仍需要 HTTPS 或從伺服器端本機連線，把這個開關設成 `false` 就能再次關掉明文管理。明文管理、播放配對與強制跳轉三項都是執行期開關，可以在「播放裝置 → 裝置清單 → 遙控裝置清單 → 伺服器存取方式」裡直接改，變更會保存並立即生效，環境變數只提供首次啟動的預設值（詳見 INSTALL.md 3.3）。區網本身免密：`HIFIHUB_LAN_ADMIN=true`（出廠預設）下，連線來源是本機或區網位址的要求直接以管理員身份進入，不再要求輸入密碼；設成 `false` 就回復成每個裝置都要密碼（伺服器本機的瀏覽器仍會自動取得工作階段，這是原本的行為）。判斷依據是連線實際到來的位址——只有這個位址本身屬於本機或區網時，代理寫入的 `X-Forwarded-For` 才會被採用；公網連線偽稱區網位址拿不到任何權限，轉發頭只可能把一條連線判成外部，絕不會判成內部。伺服器端不信任 `Forwarded`/`X-Forwarded-Proto`，所以只在反向代理收尾 TLS 並不會讓管理員驗證通過。同源、CSRF、JSON 與跨站檢查對區網來源一樣適用。共用網路上的明文登入會讓密碼與工作階段 Cookie 在鏈路上以明文傳遞，而且開關啟用時該網路上的任何裝置都是管理員，請依此決定開放範圍。手機與伺服器端在同一區網時，首選入口是直接開啟 `https://<主機名>.local:8443/`：伺服器端已用 mDNS 廣播自己的主機名，SRV/A 記錄與憑證 SAN 出自同一個值（詳見 INSTALL.md 3.3）。實際部署界線見 [INSTALL.md](INSTALL.md)。

### 註冊終端

先以管理員身分開啟「音訊設備 → 加入終端」，取得一次性註冊令牌與安裝指令。位址要用終端實際連得到的伺服器端區網位址，不能直接沿用 localhost。Linux 安裝腳本會自動挑架構；Android 裝好 APK 後首次啟動會自動搜尋區網內的伺服器端，搜尋不到才需要手動填寫伺服器端位址，再輸入 6–8 位數字驗證碼與可選別名。註冊、上線、授權是三件不同的事，內建的 3 個席位仍要逐台授權。

「音訊設備」會顯示每台終端目前的版本、伺服器端目標版本與建置類型（音訊版／管理版），可以單台或批次直接升級 Agent。升級會驗證 SHA256，播放中的終端會等它空閒，伺服器端依建置類型挑套件，不會把音訊終端換成管理版；音訊包匯入方式見 INSTALL.md 6.3。

## 升級與安全

- **從 0.4.3 升到 1.14 必須手動安裝一次**：舊的自動更新器把先前的資產名稱硬碼在裡面，新版本沒法修正舊程序裡的資產選擇。
- Windows 用「停止程序 → 完整備份資料與設定 → 替換程式與分發包 → 保留原資料目錄啟動」的手動方式，不承諾自我更新。容器則換映像、保留資料磁碟區。
- Linux 的自我更新與終端版本收斂會受啟用狀態、發布資產、驗證結果、執行權限與播放門控影響，不保證每種安裝環境都能無需人工介入完成升級。
- 正式環境請維持 `HIFIHUB_SIGNATURE_MODE=enforce`；需要簽名驗證時安裝 GPG 並匯入可信公鑰。簽發私鑰留在離線或受控的簽名主機；發布套件裡不應有私鑰、密碼或私人曲庫。使用者自行上傳的本機套件不必自帶簽名：缺少 detached 簽名時，伺服器端會用本機金鑰代簽，入庫前再驗一次；可用 `HIFIHUB_SIGNING_KEY` 固定簽發金鑰。
- 內建管理員不是所有 API 的通用網路進出關卡。仍要限制網路入口，不要把 HTTP、ZAT 或終端本機控制台直接對外開放。

## 開發與原始碼

`cmd/hifihub-server/` 是伺服器端進入點；`internal/` 放 API、曲庫、解碼、管理與內嵌控制台；`agent/` 是獨立的 Go 模組；`zat/` 是共用的傳輸協定；`packaging/` 與 `scripts/` 是部署與建置腳本。`prototype/` 只是原型，不能當成已實作的功能依據。

使用符合 `go.mod` 需求的 Go 工具鏈（目前宣告 `go 1.27.4`）。在倉庫根目錄執行：

```sh
VERSION=1.14 sh scripts/build-release.sh
go test ./...
go -C agent test ./...
node --test internal/web/*.test.cjs
```

Linux 音訊建置另外需要 CGO 與 libFLAC/ALSA 開發函式庫；Android 需要 SDK/NDK 與 Gradle，細節見 [INSTALL.md](INSTALL.md)。以上是重現指令，不代表這次文件更新時有實際跑過這些測試。

## 授權條款（GNU AGPL-3.0）

本專案以 **GNU Affero General Public License v3.0** 發布，完整條文見 [LICENSE](LICENSE)（該檔為 FSF 官方條文原文）。版權聲明與必要聲明（Required Notice）見 [NOTICE](NOTICE)，隨附與運行的第三方元件許可見 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。AGPL-3.0 允許商用與再散布，但把「透過網路提供服務」也視為散布：只要你對外提供修改後的版本（例如讓使用者透過網路使用播放控制台或 API），就必須同時提供對應的完整原始碼，並保留版權聲明與本授權條款。

版本分界：0.91 起本倉庫使用 AGPL-3.0；v0.90 及更早的發布資產仍適用當時的條款（0.88–0.89 為 PolyForm Noncommercial 1.0.0，0.87 及更早為 MIT），既已取得之副本不因這次變更而改適用條款。

## 相關文件

- [安裝與部署 / Installation](INSTALL.md) — 含 Windows 伺服器端設定、TLS/反代界線與各平台注意事項
- [版本更新紀錄 / Changelog](CHANGELOG.md)
- [智慧代理插件 / Agent plugin](plugins/hifihub-player/README.md)
- [專案倉庫 / Repository](https://github.com/Eyebright/Zephyr-HiFi-Kit) · [官網 / Website](https://zephyr.hk) · services@zephyr.hk

GNU AGPL-3.0 · [LICENSE](LICENSE) · [NOTICE](NOTICE) · [第三方授權聲明](THIRD_PARTY_NOTICES.md)
