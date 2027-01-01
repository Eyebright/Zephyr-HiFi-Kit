<script module>
	// 阶段 D3（方案 §7 迁移纪律）：手机端播放导航从 internal/web/assets/controller.js
	// 迁入 packages/control。controller 命名空间的整份词典随岛迁移 ——
	// scripts/i18n-deadkeys.cjs 以常量名 CONTROLLER_I18N_ENTRIES 为锚点把本文件当作
	// 词条来源，改这个结构要同步改那边的 anchor 与 CANONICAL_CONCAT。
	// 词典只在岛挂载时注册一次；classic 侧不再有 I18n.register("controller", …)。
	const CONTROLLER_I18N_ENTRIES = {
	  navigation: ["手机播放导航", "手機播放導覽", "Playback navigation"],
	  home: ["主页", "主頁", "Home"],
	  library: ["曲库", "曲庫", "Library"],
	  devices: ["播放设备", "播放裝置", "Devices"],
	  playlists: ["播放列表", "播放清單", "Playlists"],
	  deviceHint: ["选择输出设备后，从曲库投送音乐；这里只控制播放，不修改终端配置。", "選擇輸出裝置後，從曲庫投送音樂；這裡只控制播放，不修改終端設定。", "Choose an output, then cast from the library. This view controls playback, not terminal configuration."],
	  current: ["当前设备", "目前裝置", "Selected"],
	  select: ["选择", "選擇", "Select"],
	  browse: ["去曲库投送", "前往曲庫投送", "Cast from library"],
	  noOutput: ["尚无可用音频输出", "尚無可用音訊輸出", "No available audio output"],
	  noDevices: ["尚无播放设备，请在服务端连接终端。", "尚無播放裝置，請在伺服器連接終端。", "No playback devices. Connect a terminal on the server."],
	  noMatches: ["没有匹配的设备", "沒有相符的裝置", "No matching devices"],
	  unavailable: ["不可用", "無法使用", "Unavailable"],
	  failed: ["无法读取设备状态，请检查连接后重试。", "無法讀取裝置狀態，請檢查連線後重試。", "Device status is unavailable. Check the connection and retry."],
	  loading: ["正在读取设备…", "正在讀取裝置…", "Loading devices…"],
	  refresh: ["刷新", "重新整理", "Refresh"],
	  server: ["服务器", "伺服器", "Server"]
	};
</script>

<script>
	// 岛的行为与旧 classic 版逐项对齐：四个 data-act="controller-nav" 按钮、
	// aria-current 只镜像当前视图/当前曲库页签、icon(glyph,19) 图标、按钮文字过
	// esc（Svelte 插值天然转义）、重绘后把焦点还给同一页签、语言切换即时刷新。
	// 屏幕级契约由 e2e/nav.spec.js 钉住。
	import { onMount, flushSync } from "svelte";
	import { i18nEngine, actRegistry, appState, iconSvg } from "../ui/host.js";

	// [词条键, 路由目标, 图标名]：主页这条的 data-target 是 overview，键名与目标
	// 不同名是主干既有契约，e2e 按 data-target 断言。
	const ITEMS = [["home", "overview", "home"], ["library", "library", "music"], ["devices", "devices", "speaker"], ["playlists", "playlists", "layers"]];

	function controllerT(key) {
		const I = i18nEngine();
		// 地址方案与 scripts/i18n-deadkeys.cjs 的 CANONICAL_CONCAT 钉成的那行一致。
		return I ? I.t("controller." + key) : key;
	}

	// repaint 是唯一的重绘源：主干 renderSidebarNav() 调 controllerNav()、字典换语言
	// 时监听器自调，两者只递增计数；激活态与文案在派生里现读主干状态（S 非响应式）。
	let repaint = $state(0);
	// anchor 用 $state 只是 bind:this 的落点（与 ThemeToggle/VoiceField 同一写法），
	// 它不参与派生，因此不会自成重绘环。
	let anchor = $state(null); // 任一底栏按钮，用来回溯宿主 <nav id="controller-nav">

	const phoneNav = () => anchor
		? anchor.closest("#controller-nav")
		: (typeof document !== "undefined" ? document.getElementById("controller-nav") : null);

	const items = $derived(painted(repaint));
	function painted(version) {
		void version;
		const state = appState();
		const view = state ? state.view : "";
		const libTab = state ? state.libTab : "";
		return ITEMS.map(([label, target, glyph]) => ({ label, target, glyph,
			active: target === "playlists" ? view === "library" && libTab === "playlists"
				: target === "library" ? view === "library" && libTab !== "playlists"
				: view === target }));
	}

	// 主干桥接：先记焦点所在页签，再重绘并同步 flush（boot 期的调用方要求 DOM 立刻
	// 到位，defer 模块的默认微任务时机太晚），最后把焦点还回去、补上地标无障碍名。
	function controllerNav() {
		const root = phoneNav();
		const focused = root && root.contains(document.activeElement) ? document.activeElement.dataset.target : "";
		repaint++;
		flushSync();
		if (root) root.setAttribute("aria-label", controllerT("navigation"));
		if (focused) root.querySelector(`[data-target="${focused}"]`)?.focus();
	}

	const engine = i18nEngine();
	if (engine && engine.register) engine.register("controller", CONTROLLER_I18N_ENTRIES);
	// experience.js 用 `typeof controllerT === "function"` 决定侧栏设备组整组存在与否；
	// 岛是 module，没有顶层声明可写全局，必须显式挂 globalThis。
	globalThis.controllerT = controllerT;
	globalThis.controllerNav = controllerNav;

	// ACT 键沿用 app.js 既有点击派发契约。这里的 ACT 就是 actRegistry() 取到的主干派发表
	// 本身（不是岛自己的表），变量名与下面这种「批量合并进派发表」的写法一起保持
	// internal/web/act-consistency.test.cjs 能静态识别的注册点形状。
	// 处理器里主干符号都是顶层 function 声明（真挂在 globalThis 上），经 global
	// 取用，绕开打包器对自由标识符的遮蔽。
	const ACT = actRegistry();
	if (ACT) Object.assign(ACT, {
		"controller-nav": ds => {
			globalThis.toggleExperienceNav?.(false);
			// 阶段 island-library 切块：openLibraryTab 住在 island-library，底栏首点时
			// 直接裸调会 ReferenceError 空转；统一走 experience.js 的门控入口，岛落地后重入。
			if (ds.target === "library" || ds.target === "playlists") {
				const open = globalThis.xpLibraryTab || globalThis.openLibraryTab;
				return open?.(ds.target === "playlists" ? "playlists" : "albums");
			}
			globalThis.setView(ds.target === "devices" ? "devices" : "overview");
		}
	});

	// 时序兜底：module 脚本 defer 于全部 classic 脚本之后，而首次 renderSidebarNav 在
	// DOMContentLoaded 的 boot() 里，正常路径下桥接已经先就位。若主干将来把首次渲染
	// 提前（或本岛被延迟挂载），侧栏设备组会因当时取不到 controllerT 整组缺席 —— 只在
	// 确实缺席时补一次重绘，正常路径不产生额外渲染。
	if (typeof document !== "undefined") {
		const sidebar = document.getElementById("nav");
		if (sidebar && sidebar.childElementCount && !sidebar.querySelector('[data-act="xp-devices-toggle"]')) {
			globalThis.renderSidebarNav?.();
		}
	}

	onMount(() => {
		const root = phoneNav();
		if (root) root.setAttribute("aria-label", controllerT("navigation"));
		const onLanguage = () => controllerNav();
		document.addEventListener("language-changed", onLanguage);
		return () => document.removeEventListener("language-changed", onLanguage);
	});
</script>

{#each items as item (item.target)}
	<button type="button" data-act="controller-nav" data-target={item.target} aria-current={item.active ? "page" : undefined} bind:this={anchor}>{@html iconSvg(item.glyph, 19)}<span>{controllerT(item.label)}</span></button>
{/each}

<style>
	/* 宿主 <nav id="controller-nav"> 连同它的 id 与 data-i18n-* 属性留在 index.html，
	   controller.css 的四列网格、≤640px 显隐、aria-current 高亮全部照旧命中；
	   自定义元素只是挂载接缝，不参与布局。 */
	:global(zephyr-controller-nav) {
		display: contents;
	}
</style>
