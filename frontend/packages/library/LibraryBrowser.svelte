<script>
	// 阶段 D2c（方案 §5 packages/library、§7 迁移纪律）：曲库浏览屏的屏幕壳岛。
	//
	// 主干渲染音乐库时调用 browse.js 发布的 shellLibraryBrowser()，拿到的就是
	// <zephyr-library-browser> 这一个宿主标签。自定义元素升级是同步的（定义在
	// islands.js 求值时就注册好了，index.html 的 module 脚本排在全部 classic 脚本
	// 之后、DOMContentLoaded 之前），Svelte 5 的 mount() 也是同步落 DOM，所以
	// view.innerHTML 赋值一返回，下面三个区域就已经在文档里，紧随其后的
	// refreshLibraryBrowser() 照旧直接往里绘制——迁移前它是往 shellLibraryBrowser()
	// 拼出的同名 div 里绘制，区域 id 与 .card.lb-browser 类名一字未改。
	//
	// 岛只管壳：浏览状态、绘制函数、ACT/CHG 注册点与语音/搜索框的文档级监听都留在
	// browse.js（vm harness 要按经典脚本形状加载那份源码，见那里的头部说明）。
	// 屏幕级契约由 e2e/library.spec.js 钉住。
</script>

<section class="card lb-browser">
	<div id="lb-header"></div>
	<div id="lb-body"></div>
	<div id="lb-pages"></div>
</section>

<style>
	/* 样式表留在主干：assets/library-browser.css 仍是 classic 资产（与 D3 保留
	   controller.css 同一取舍），岛包只带下面这一条接缝规则。
	   宿主刻意只做挂载点、不参与布局：#view 的排布、.card 的外边距、≤640px 下
	   .lb-browser 的内边距全部照常命中 .card.lb-browser，自定义元素不生成盒子。
	   这里只写 :global 规则，Svelte 就不会给上面的标签加作用域类名，
	   岛渲染出的 DOM 与迁移前的壳逐字节一致。 */
	:global(zephyr-library-browser) {
		display: contents;
	}
</style>
