// 站点背景音乐（BGM）唯一配置。换曲只改这里 + 放对应音频文件，app.js 不需要动。
// 三种语言各一条占位纯音乐，都是 Kevin MacLeod / incompetech.com 的 CC-BY 4.0 曲目，
// 来源、许可、署名与改编说明见 bgm/LICENSE.md。
window.ZEPHYR_BGM = {
  // 纯氛围音量：够听见又不压过页面上的讲解文字与 UI 提示音（app.js 里的 Audio2.blip）。
  volume: 0.28,
  // 默认开启，理由见 app.js 里 bgmOn 的注释（改动前页面已在自行尝试自动播放）；用户开关记在 localStorage。
  storageKey: "zephyr-bgm",
  // 语言键与页面 <html lang> 对齐：zh-Hant（默认落地页）/ zh-CN / en。
  tracks: {
    "zh-Hant": {
      // 替代「一生何求」的占位曲：粤语抒情气质 —— 钢琴与大提琴对话、速度偏慢、留有呼吸。
      placeholderFor: "一生何求",
      file: "bgm/reawakening.mp3",
      title: "Reawakening",
      source: "https://incompetech.com/music/royalty-free/mp3-royaltyfree/Reawakening.mp3",
      isrc: "USUAN1400017",
      seconds: 214,
      bytes: 2569083,
      sha256_16: "5c5aa14bc2ca4f2d"
    },
    "zh-CN": {
      // 替代「龙卷风」的占位曲：华语流行气质 —— 钢琴独奏、旋律线清楚、节奏略带动感。
      placeholderFor: "龙卷风",
      file: "bgm/there-is-romance.mp3",
      title: "There is Romance",
      source: "https://incompetech.com/music/royalty-free/mp3-royaltyfree/There%20is%20Romance.mp3",
      isrc: "USUAN1100044",
      seconds: 198,
      bytes: 2372290,
      sha256_16: "2bf01e27585d95eb"
    },
    "en": {
      // 替代「500 Miles」的占位曲：民谣气质 —— 吉他为主、速度平缓、结构循环适合当底乐。
      placeholderFor: "500 Miles",
      file: "bgm/clear-air.mp3",
      title: "Clear Air",
      source: "https://incompetech.com/music/royalty-free/mp3-royaltyfree/Clear%20Air.mp3",
      isrc: "USUAN1100626",
      seconds: 184,
      bytes: 2205827,
      sha256_16: "3182361d89fee6a6"
    }
  },
  author: "Kevin MacLeod",
  authorUrl: "https://incompetech.com/",
  license: "CC-BY-4.0",
  licenseUrl: "http://creativecommons.org/licenses/by/4.0/"
};
