# Zephyr HiFi Kit · 和風 HiFi 音樂播放套件

**版本 0.96 · 發布標籤 `v0.96`**

[語言選擇](README.md) · [简体中文](README.cn.md) · [English](README.en.md) · [安裝與部署](INSTALL.md) · [版本更新紀錄](CHANGELOG.md)

Zephyr HiFi Kit 把音樂檔案、曲庫與本機或網路播放設備接在一起：伺服器端讀取本機目錄或 NAS 共用區，透過內嵌 Web 控制台瀏覽音樂、管理播放佇列，支援 Windows 與 Linux 伺服器端以系統預設輸出直接發聲，並經 ZAT（Zephyr Audio Transport）把音訊串流到終端。同時保留終端註冊、軟體下發、授權與維護功能。

伺服器端支援 Linux amd64/arm64 與 Windows amd64；Linux 播放終端使用 ALSA 音訊版，Android 終端使用 AAudio。**Linux 與 Windows 伺服器端都能直接走系統預設輸出播放，也能推送到遠端終端；Windows 側不是會自動登記的系統服務。**

## 0.96 更新重點

- 首頁與控制台效能：首頁不再拉全量 `/tracks`，改由兩個唯讀端點供數——`/api/v1/library/new-albums` 分頁返回預先算好的最新專輯序列，`/api/v1/library/stats` 直接讀索重建（`rebuildTrackKeys`）順帶寫好的統計列（每源計數存成 `source_tracks:<id>`，掛載卡因此完全不需要 browse 掃描）；設定頁把各分區改成依需求分塊載入，整頁共用一次 `/nodes` 讀取。這些讀取乾淨且重複，於是再加一層按「請求 URI + 曲庫代號」尋址的唯讀回應快取（30 秒 TTL、4 MiB FIFO、弱 ETag 走 304），任何改動曲庫資料的路徑都會推進代號：索引重建、收藏、封面回填提交、換庫類維護作業；控制台所有傳輸前面統一掛一層 gzip，SSE、range 讀取與 `/dl/` 產物直通。正式實例的 21k 真實曲庫實測：stats 冷啟動 1.6 秒、熱 8 毫秒，new-albums 穩定在 0.37 秒左右。
- DTS-in-WAV 真正能播：WAV 頭寫著 44.1kHz/16bit 立體聲 PCM、data 段其實是環繞碼流的抓取碟，以前會被當 PCM 直推 DAC——放出的是雜訊，日誌裡也沒有任何異常。識別先按 14bit 打包把碼流重建出來（實測同步碼 `0x7FFE8001` 落在位元偏移 2，每 28672 位元重複一次，正好是 44.1kHz 的一個 1024 取樣 DTS 幀），要求 1MB 視窗內同步距離恆定且幀頭與首幀自洽；剩下的誤判交給真正要播它的解碼器定奪——ffmpeg 對抓取碟回報 `Audio: dts`、對真實 PCM 抓取回報 `pcm_s16le`，全庫驗證無誤。本地候選確認限時 3 秒且失敗放行：把環繞碟誤判成 PCM 放出來是雜訊，反向只多花一次轉碼。
- 播放鏈路：ffmpeg 解 dca → `-ac 2` 降混 → 取樣率與位元深度皆依裝置能力（預設 `s24le`；裝置只接受 16-bit 時同一條鏈改瞄準 `s16le`，不會落回信任碟片假頭的通用轉換），限幅寫在 filter graph 內部。順序與取樣格式都是有意為之：限幅放在佈局轉換之前管不到七路相加的總能量，只給 layout 會讓協商挑到 float，而 ffmpeg 6.1 的降混矩陣帶 +3dB 相干增益。同一視窗實測：float 鏈有數百個頂滿取樣、電平比整數鏈高約 9dB；整數域限幅幾乎完全透明（帶限幅 rms −24.84dBFS，不帶 −24.85），而 +6dB 壓力測試下頂滿取樣從 10,739 個降到 0 個。
- CUE 分段與轉換路徑打通：新增 `openConvertedWindow`——輸入 seek 落在目標前一幀，`atrim` 依來源時鐘裁掉這段餘量，結尾用 `end_sample` 而不是取整的 `-t`；曲目表持續化 `cue_start`/`cue_end` 並配套框算術。庫列只能寫 PCM（頭就是假的），所以介面徽章改讀 probe 確認後的佈局顯示 DTS 並附一行說明；沒裝 ffmpeg 的伺服器端回報新錯誤碼 `dts_ffmpeg_missing`（三語詞條已補），不再籠統回報解碼失敗。
- U 碟首次插入改為待確認：不再自動註冊成來源、也不自動掃描，而是登記為待確認發現並亮一次鈴鐺告警；確認一次即成為已儲存的可移除來源，之後每次熱插拔靜默沿用。忽略/重新載入、未確認列的消失清理、固定碟的開機防護在兩套 watcher 上口徑一致，設定頁新增「發現的 U 碟」卡片。順帶修掉封面回填的死鎖：`mountRoots` 現在先把查詢列排空再進 `localDirectory`，避免與單連線 SQLite 池下的 `Mount` 互等。
- udev 掛載鏈隨發布包分發：`99-music-usb.rules`、`music-usb-mount@.service`、tmpfiles.d 設定與 `music-usb-mount` helper（amd64/arm64）都打進伺服器端包，安裝與卸載對稱，CI 斷言包內內容。helper 以 root 依 UUID 唯讀掛載到 `/run/music-usb`，遇固定碟或不合法 UUID 明確拒絕，規則只設 `SYSTEMD_WANTS` 因而不會雙觸發，拔出靠 `BindsTo` 的 dev-%i 與 `ExecStop` 收尾。執行目錄擁有權從 `RuntimeDirectory=` 改為 tmpfiles.d 條目——遞迴 chown 會撞上活動的唯讀掛載並以 EROFS 崩壞迴圈；`/run/music-usb` 同時列入 `ProtectSystem=strict` 下的 `ReadWritePaths`。
- OAuth 回調跨裝置可用：回調監聽繫結到 `:port`（取不到具體位址時回落 `0.0.0.0`），重新導向統一為 `http://zephyr.local:18931/callback`，授權不再只能在伺服器端本機完成。
- 前端快取：`sw.js` 的 `CACHE_VERSION` 升到 v46。
- 統一發布：伺服器端、Linux Agent、Android 核心與 APK、建置腳本、CI、容器映像、MCP 插件與官網下載入口一律為 0.96。
- 升級建議：從 0.95 換二進位即可，資料庫結構、曲庫索引與播放授權檔都不需要遷移。DTS 環繞碟與轉碼播放鏈路依賴 ffmpeg（見 [INSTALL.md](INSTALL.md)）；Linux 側要讓 U 碟自動掛載生效需重跑安裝腳本，把 udev 規則、helper、單元與 tmpfiles 設定落盤，首次插入仍需人工確認才入庫。詳見 [CHANGELOG.md](CHANGELOG.md) 的「建議與升級注意事項」。

## 目前能力與界線

| 面向 | 已實作行為與限制 |
|---|---|
| 音樂來源 | 伺服器端本機絕對路徑、SMB/NAS 共用區；Windows 走系統 SMB/UNC 工作階段，Linux 有 CIFS 後端，也能讀已掛載的目錄 |
| 來源生命週期 | 同一個實際來源會沿用既有來源；預設增量掃描，依檔案大小與修改時間跳過未變動者；可完整重掃；歸檔保留索引與來源身分，不刪除原始音樂 |
| 曲庫 | 藝人、專輯、曲目、類型、年份、作曲家、資料夾瀏覽；搜尋、排序、分頁、收藏、播放列表、歷史與收聽統計 |
| 播放 | ZAT 串流、伺服器端本機輸出（Windows 經 WinMM，Linux 經 aplay/pw-play/paplay）與網路輸出（UPnP/DLNA 渲染器，AirPlay 喇叭僅限 Linux 伺服器端）；每個播放設備獨立的佇列與模式（空閒設備入佇列即播）、暫停/續播/停止、跳轉、音量、16 段 EQ/PEQ 與睡眠計時器。遠端終端支援 DSD 的 PCM 與 DoP；本機 PCM 輸出不支援 MQA/DoP 位元完美直通 |
| 網路播放輸出 | UPnP/DLNA 渲染器與（僅 Linux 伺服器端）AirPlay 喇叭由發現迴圈直接登記進「播放設備」，**預設未啟用**；任何推送入口都會先查啟用狀態，未啟用即回報 `device_not_activated`，不建立輸出端點、不啟動 sidecar、不送音訊。啟用狀態跟著穩定識別（DLNA UDN、AirPlay 裝置 id）走，換 IP、重新發現或伺服器重啟都不遺失；離線只標離線，不自動刪除。DLNA 由喇叭自行到一次性權令的拉流埠 `7900` 取音訊，防火牆需為可信網段放行該埠 |
| 管理員 | 單一管理員、工作階段 Cookie 與姓名／稱呼；本機 localhost 自動取得信任工作階段，遠端管理仍須明確登入；不是多使用者帳號系統，也沒有角色切換，敏感處理程序在伺服器端會再次驗證 |
| 首次使用 | 可跳過的歡迎頁與三步驟引導；姓名／稱呼與進度會持久保存；跳過不會建立密碼、不會自動裝終端、也不會繞過權限 |
| 終端 | 一次性註冊令牌、SSH 自動安裝（需確認主機指紋）、上線狀態、逐台終端授權、DAC 與播放保護設定、Linux 軟體安裝與系統維護 |
| 下發與授權 | 簽名產物、BOM 期望態、任務、灰度下發與稽核日誌；應用目錄區分公開應用與自行上傳；內建 3 個終端席位，可匯入離線簽名的許可證擴充 |
| 智慧代理接入 | `hifihub-player` MCP 插件沿用伺服器端管理 API，提供曲庫檢索、佇列與播放控制、每設備等化；本機自動取得管理工作階段，遠端部署要自備工作階段 Cookie；不會繞過席位授權與播放門控 |
| 維護 | 音樂資料匯出/還原、封面容量/缺失/孤兒統計與清理；曲庫匯出只含封面中繼資料，封面檔必須跟著整個資料目錄一起備份。這不是包含密碼、節點身分與原始音訊的整機備份 |

以上描述的是原始碼層級的能力，不是各平台的驗收結論。0.96 依 CI 驗證流水線執行（含 Windows 實機任務與音訊建置測試），本機正式環境也持續在跑；仍不宣稱所有格式、每一台 DAC、所有 NAS 或同步多房間組態都已驗證。

### 音訊建置怎麼選

- **管理版伺服器端**：純 Go 建置可解碼 FLAC（16/24/32-bit）與受支援的整數 PCM WAV；Linux 的 CGO 音訊版使用 libFLAC。MQA / MQA-CD 可辨識並位元完美直通給 DAC（不重取樣、軟體音量鎖定），展開交給 DAC；DSD 預設轉成 PCM，位元完美的 DoP 需要按播放設備明確選用，DoP 被拒時退回 ffmpeg PCM；原生 DSD 傳輸仍在後續版本規劃中。
- **伺服器端本機音訊**：枚舉本機真實輸出（`win:<guid>`／`hw:C,D`／PipeWire·Pulse sink），選哪台走哪台，不占終端席位；未選擇時走系統預設設備。Windows 經 WinMM，Linux 把 S16LE 裸 PCM 交由 `aplay`／`pw-play`／`paplay`；兩者都支援 S16LE、既有取樣率與最多雙聲道，其他 PCM/DSD 由 ffmpeg 轉換；不支援 MQA/DoP 位元完美直通。Linux 端需要裝有上述任一命令，並且執行帳號在 `audio` 群組內。
- **AirPlay 輸出**：只有 Linux 伺服器端能做 AirPlay 發送端，因為上游 `cliairplay` 只發布 Linux 二進位。解碼後的 S16LE PCM（44.1 kHz／立體聲，DSD 與更高取樣率先轉成 PCM）從標準輸入餵給 `cliairplay`，RAOP 與 AirPlay 2 的會話由它建立；喇叭是被推的一方，不會回頭連伺服器端，所以不必額外開放監聽埠，前提是伺服器端與喇叭在同一可達網段、mDNS 組播通得過去。一次只推一台喇叭，多房間留待後續版本；`cliairplay` 缺失或驗證不過時，這條路徑顯示原因並停用，其他播放不受影響。
- **管理版 Linux 終端**：沒有 ALSA 播放後端，只能管理與接收下發，不能真的用 ZAT 發聲。要播放請改裝音訊版終端。
- **音訊版 Linux 終端**：CGO + ALSA。能否保留原始取樣率與位元深度，取決於 DAC、設備選擇、音量等設定，「位元完美」不是無條件保證。
- **Linux 終端支援矩陣**：首批正式支援 Ubuntu 22.04/24.04、Debian 12 與 Raspberry Pi OS Bookworm；`ID_LIKE` 指向 Debian/Ubuntu 的同源衍生版（例如 Armbian）會在警告後繼續安裝。管理包與音訊包都提供 amd64、arm64、armhf；Raspberry Pi OS 不支援 amd64。有聲卡的終端優先裝音訊包。安裝腳本與終端控制台都會顯示相容性檢查結果。
- **Android**：AAudio 會先要求獨佔模式，必要時退回共用模式；實際結果依設備與系統音訊路徑而異。
- `ffmpeg` 為安裝期依賴：Linux 安裝腳本偵測到缺失時會自動安裝（容器鏡像已內建），Windows 啟動腳本偵測到缺失時給出 `winget install Gyan.FFmpeg` 命令，ZIP 仍不捆綁外部工具；自備的二進位可用 `HIFIHUB_FFMPEG` 指定。`ffprobe` 與 GPG 仍為按功能自行選擇的安裝項目，各功能的用途與目前解碼限制見 [INSTALL.md](INSTALL.md)；裝了這些工具不代表所有播放格式就自動可用。

## 取得 0.96

到[專案 Releases](https://github.com/Eyebright/Zephyr-HiFi-Kit/releases)選 `v0.96`，下載後核對發布用的 SHA-256 校驗碼。下表只說明檔名與用途，不代表資產已上傳完成。

| 用途 | 發布資產 |
|---|---|
| 多架構 Linux 管理版伺服器端 | `Zephyr-HiFi-Kit-server-0.96.tar.gz` |
| Linux 音訊版伺服器端 | `Zephyr-HiFi-Kit-server-0.96-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-server-0.96-audio-arm64.tar.gz` |
| Windows amd64 伺服器端 | `Zephyr-HiFi-Kit-server-0.96-windows-amd64.zip` |
| Windows amd64 伺服器端安裝程式（可選，按目前使用者安裝） | `Zephyr-HiFi-Kit-server-0.96-windows-amd64-setup.exe` |
| Linux 管理版終端 deb | `Zephyr-HiFi-Kit-terminal-0.96-linux-amd64.deb` / `Zephyr-HiFi-Kit-terminal-0.96-linux-arm64.deb` / `Zephyr-HiFi-Kit-terminal-0.96-linux-armhf.deb` |
| Linux 管理版終端合集 | `Zephyr-HiFi-Kit-terminal-0.96-linux.tar.gz` |
| Linux 音訊終端包 | `Zephyr-HiFi-Kit-terminal-0.96-audio-amd64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.96-audio-arm64.tar.gz` / `Zephyr-HiFi-Kit-terminal-0.96-audio-armhf.tar.gz` |
| Android 終端 | `Zephyr-HiFi-Kit-terminal-0.96.apk` |
| 智慧代理插件（MCP） | `Zephyr-HiFi-Kit-mcp-plugin-0.96-windows-amd64.zip` / `-linux-amd64.zip` / `-linux-arm64.zip` |
| 容器映像 | `ghcr.io/eyebright/zephyr-hifi-kit-server:0.96` |

對外產品名稱統一為 Zephyr HiFi Kit，**內部的 `hifihub` 服務名、路徑、環境變數與 API 維持相容**。終端 deb 的 `Package:` 欄位仍是 `hifihub-agent`；`/dl/` 下管理包使用 `hifihub-agent_0.96_<arch>.deb`，音訊包使用 `hifihub-agent_0.96_<arch>_audio.deb`。不要只為了配合新名字去改現有設定。

智慧代理插件與伺服器端同版本發布：解壓縮 `Zephyr-HiFi-Kit-mcp-plugin-0.96-<平台>.zip`，把裡面的 `hifihub-player` 目錄放進智慧代理的插件目錄即可；包內的 `.mcp.json` 已依平台指向對應的 `bin/hifihub-mcp`。預設連線 `http://127.0.0.1:8080` 並自動取得管理工作階段；遠端部署要自行設定 `HIFIHUB_BASE_URL` 與 `HIFIHUB_SESSION_COOKIE`。詳見[插件說明](plugins/hifihub-player/README.md)。

## 快速開始

### Windows 伺服器端

解開 ZIP，在 PowerShell 中進入解壓後的同名目錄：

```powershell
Expand-Archive -LiteralPath .\Zephyr-HiFi-Kit-server-0.96-windows-amd64.zip -DestinationPath .
Set-Location .\Zephyr-HiFi-Kit-server-0.96-windows-amd64
.\start.ps1
```

開啟 `http://localhost:8080/`。啟動腳本預設 HTTP `127.0.0.1:8080`、ZAT `0.0.0.0:7800`，資料存放在 `$env:LOCALAPPDATA\Zephyr-HiFi-Kit\data`。搬移安裝時，要在啟動前用 `HIFIHUB_DATA_DIR` 指回原本的資料目錄。這個腳本預設關閉伺服器端自我更新、自動套用更新與終端版本收斂。要直接發聲時，在側欄「播放設備」頁選「伺服器端本機音訊」，詳見 [INSTALL.md](INSTALL.md) 2.6。

如果 PowerShell 的執行原則限制腳本，不要全域關閉執行原則；[安裝指南](INSTALL.md)給了手動設定環境變數後直接執行 EXE 的等價做法。要開放區網存取，必須明確設定 `HIFIHUB_LISTEN`、防火牆只放行給可信區網對端，並留意 TLS/反代限制。TCP 8080 是 HTTP/API/下載，TCP 7800 是 ZAT。改綁定位址不會同時開啟遠端管理員登入；在開放任何監聽之前，請先讀下面的驗證與反向代理說明。

同一版另有一個 `Zephyr-HiFi-Kit-server-0.96-windows-amd64-setup.exe`：它裝的就是上面那個 ZIP 的目錄內容，按目前使用者放到 `%LOCALAPPDATA%\Zephyr-HiFi-Kit\server`，提供開始功能表入口與選用的登入自啟；不註冊 Windows 服務、不開放防火牆規則、也不動執行原則，解除安裝時只刪程式目錄、保留資料目錄。詳見 [INSTALL.md](INSTALL.md) 2.10。

Windows 發行組合裡的 `dist/` 是管理版終端分發包。要真的用 Linux 終端播放，請依 [INSTALL.md](INSTALL.md) 換成同版本、相符架構的音訊分發包（安裝腳本、音訊 deb 與 `SHA256SUMS` 要一起更新），並先完成這一步再開啟自動收斂；否則管理包可能把有音訊能力的終端蓋掉。Windows 的升級是手動流程：停止播放與伺服器程序 → 完整備份資料目錄與設定 → 替換程式與分發包 → 用同一個資料路徑重新啟動。本包不承諾原地自我更新。本機來源路徑指的是伺服器端那台電腦，不是瀏覽器所在的電腦；Windows 讀取 SMB 共用時用的是伺服器端帳號的網路工作階段與共用權限。

### Linux 伺服器端

請在可信網路環境安裝。Linux 範本預設監聽 `0.0.0.0:8080`，啟動前先限制網路入口。

```sh
sudo apt-get update
sudo apt-get install -y gnupg
tar -xzf Zephyr-HiFi-Kit-server-0.96.tar.gz
cd Zephyr-HiFi-Kit-server-0.96/server
sudo ./install.sh
curl -fsS http://127.0.0.1:8080/api/v1/health
```

需要伺服器端原生 FLAC 解碼時，改用相符架構的音訊版包，並安裝對應的 libFLAC 執行期函式庫。設定留在 `/etc/hifihub/server.env`，狀態留在 `/var/lib/hifihub-server`。沒有桌面的 Linux 機器可以用 SSH 本機埠轉發，在瀏覽器以 localhost 完成首次設定；詳見安裝指南。

### 歡迎頁與三步驟引導

1. **管理員與安全**：在伺服器端本機的 localhost 建立管理員，名字 1–40 字元、密碼至少 12 字元。這個名字只用在首頁問候，不是另一個登入帳號；既有管理員在本機 localhost 會自動登入，遠端使用仍要輸入密碼。
2. **加入音樂來源**：到「設定 → 音樂資料夾」新增本機目錄或 NAS 共用區，啟用/掛載、測試連線並掃描；這一步也可以之後再做。
3. **接上播放終端**：在終端中心簽發一次性令牌，到目標設備上手動安裝，確認上線後授權，再選它的音訊輸出。

歡迎頁可以選「跳過，我自己設定」，之後從「設定 → 管理員與偏好」繼續。跳過只是把引導藏起來，並不代表設定完成；按「開始聆聽」會結束引導並回到首頁，不會自動播放。已有管理員的舊實例不會被強制重設密碼或重跑引導。

**初始設定比登入更嚴格**：目前實作只允許從本機 localhost 進行初始設定。管理員登入接受安全內容（伺服器端認得的 TLS，或嚴格的 loopback 直連），並且在 `HIFIHUB_ADMIN_ALLOW_HTTP=true`（出廠預設）下，也允許來自私有／區網位址的明文 HTTP 管理請求；公開或非私有來源仍需要 HTTPS 或從伺服器端本機連線，把這個開關設成 `false` 就能再次關掉明文管理。明文管理、播放配對與強制跳轉三項都是執行期開關，可以在「播放裝置 → 裝置清單 → 遙控裝置清單 → 伺服器存取方式」裡直接改，變更會保存並立即生效，環境變數只提供首次啟動的預設值（詳見 INSTALL.md 3.3）。區網本身免密：`HIFIHUB_LAN_ADMIN=true`（出廠預設）下，連線來源是本機或區網位址的要求直接以管理員身份進入，不再要求輸入密碼；設成 `false` 就回復成每個裝置都要密碼（伺服器本機的瀏覽器仍會自動取得工作階段，這是原本的行為）。判斷依據是連線實際到來的位址——只有這個位址本身屬於本機或區網時，代理寫入的 `X-Forwarded-For` 才會被採用；公網連線偽稱區網位址拿不到任何權限，轉發頭只可能把一條連線判成外部，絕不會判成內部。伺服器端不信任 `Forwarded`/`X-Forwarded-Proto`，所以只在反向代理收尾 TLS 並不會讓管理員驗證通過。同源、CSRF、JSON 與跨站檢查對區網來源一樣適用。共用網路上的明文登入會讓密碼與工作階段 Cookie 在鏈路上以明文傳遞，而且開關啟用時該網路上的任何裝置都是管理員，請依此決定開放範圍。實際部署界線見 [INSTALL.md](INSTALL.md)。

### 註冊終端

先以管理員身分開啟「音訊設備 → 加入終端」，取得一次性註冊令牌與安裝指令。位址要用終端實際連得到的伺服器端區網位址，不能直接沿用 localhost。Linux 安裝腳本會自動挑架構；Android 裝好 APK 後填入伺服器端位址、6–8 位數字驗證碼與可選別名。註冊、上線、授權是三件不同的事，內建的 3 個席位仍要逐台授權。

「音訊設備」會顯示每台終端目前的版本、伺服器端目標版本與建置類型（音訊版／管理版），可以單台或批次直接升級 Agent。升級會驗證 SHA256，播放中的終端會等它空閒，伺服器端依建置類型挑套件，不會把音訊終端換成管理版；音訊包匯入方式見 INSTALL.md 6.3。

## 升級與安全

- **從 0.4.3 升到 0.96 必須手動安裝一次**：舊的自動更新器把先前的資產名稱硬碼在裡面，新版本沒法修正舊程序裡的資產選擇。
- Windows 用「停止程序 → 完整備份資料與設定 → 替換程式與分發包 → 保留原資料目錄啟動」的手動方式，不承諾自我更新。容器則換映像、保留資料磁碟區。
- Linux 的自我更新與終端版本收斂會受啟用狀態、發布資產、驗證結果、執行權限與播放門控影響，不保證每種安裝環境都能無需人工介入完成升級。
- 正式環境請維持 `HIFIHUB_SIGNATURE_MODE=enforce`；需要簽名驗證時安裝 GPG 並匯入可信公鑰。簽發私鑰留在離線或受控的簽名主機；發布套件裡不應有私鑰、密碼或私人曲庫。使用者自行上傳的本機套件不必自帶簽名：缺少 detached 簽名時，伺服器端會用本機金鑰代簽，入庫前再驗一次；可用 `HIFIHUB_SIGNING_KEY` 固定簽發金鑰。
- 內建管理員不是所有 API 的通用網路進出關卡。仍要限制網路入口，不要把 HTTP、ZAT 或終端本機控制台直接對外開放。

## 開發與原始碼

`cmd/hifihub-server/` 是伺服器端進入點；`internal/` 放 API、曲庫、解碼、管理與內嵌控制台；`agent/` 是獨立的 Go 模組；`zat/` 是共用的傳輸協定；`packaging/` 與 `scripts/` 是部署與建置腳本。`prototype/` 只是原型，不能當成已實作的功能依據。

使用符合 `go.mod` 需求的 Go 工具鏈（目前宣告 `go 1.27.4`）。在倉庫根目錄執行：

```sh
VERSION=0.96 sh scripts/build-release.sh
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
