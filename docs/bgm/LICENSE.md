# 站点背景音乐（BGM）来源与许可

三首都是 **Kevin MacLeod** 的作品，来自 [incompetech.com](https://incompetech.com/) 的免版税曲库，许可为 **Creative Commons Attribution 4.0（CC-BY 4.0）**，可商用，但必须署名。

页脚署名文字（每条曲目都要出现，`app.js` 会按当前语言的曲目自动渲染）：

```
"Title"
Kevin MacLeod (incompetech.com)
Licensed under Creative Commons: By Attribution 4.0
http://creativecommons.org/licenses/by/4.0/
```

## 为什么不是那三首歌

「一生何求」「500 Miles」「龙卷风」是商业录音/商业词曲版权作品，不能下载、内嵌或以任何形式放进站点。这里按语言各挑一首气质接近的纯音乐作**占位**，只用于站点的氛围底乐：

| 语言（页面） | 占位对象 | 选用曲目 | 器乐/速度 | 对应文件 | 体积 | 规格 |
|---|---|---|---|---|---|---|
| zh-Hant（`/`，默认落地页） | 一生何求 | Reawakening | 钢琴 + 大提琴，56bpm，3:34 | `bgm/reawakening.mp3` | 2,569,083 B | MP3 (MPEG Layer III) 96 kbps CBR、44.1 kHz、立体声、3:34 |
| zh-CN（`/zh.html`） | 龙卷风 | There is Romance | 钢琴独奏，93bpm，3:18 | `bgm/there-is-romance.mp3` | 2,372,290 B | MP3 96 kbps、44.1 kHz、立体声、3:18 |
| en（`/en.html`） | 500 Miles | Clear Air | 吉他 + 钢琴，68bpm，3:04 | `bgm/clear-air.mp3` | 2,205,827 B | MP3 96 kbps、44.1 kHz、立体声、3:04 |

ISRC：Reawakening `USUAN1400017`、There is Romance `USUAN1100044`、Clear Air `USUAN1100626`。
原始下载文件名即曲目名（`https://incompetech.com/music/royalty-free/mp3-royaltyfree/<曲目名>.mp3`，源文件为 320 kbps、约 7.4–8.6 MB）。

## 对作品做的改动（CC-BY 要求注明修改）

从源文件转码为站点用的版本，**只动了载体与音量包络，没有改动旋律、节奏或剪辑点**：

1. 重采样为 44.1 kHz 立体声，MP3 96 kbps（源文件 320 kbps），以便静态托管与手机流量下可用。
2. 首 2 秒淡入、尾 2.5 秒淡出，用于循环播放时不出现爆音。

转码命令（ffmpeg 9.1）：

```
ffmpeg -i <源文件>.mp3 -vn -af "afade=t=in:st=0:d=2,afade=t=out:st=<时长-2.5>:d=2.5" \
       -ar 44100 -ac 2 -b:a 96k <目标>.mp3
```

## 换曲流程

1. 把新音频文件放进 `bgm/`。
2. 改 `bgm/config.js` 里对应语言的 `file`、`title`、`placeholderFor`、`source`、`seconds`、`bytes`、`sha256_16`。
3. 在 `bgm/LICENSE.md` 更新这张表和署名块。

`app.js` 不需要改。若换成 CC0 或公有领域曲目，可去掉署名块但要在本文件写清许可来源；若换成需要付费 Standard License 的曲目，保留本文件并记录授权凭证位置（凭证本身不要提交进仓库）。
