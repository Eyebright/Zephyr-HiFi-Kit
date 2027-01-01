<script>
	// 阶段 D2c（方案 §5 packages/library、§7 迁移纪律）：曲库浏览屏的屏幕壳岛。
	//
	// 主干渲染音乐库时调用 browse.js 发布的 shellLibraryBrowser()，拿到的就是
	// <zephyr-library-browser> 这一个宿主标签。自定义元素随 /dist/island-library.js
	// 求值注册（阶段 island-library 切块：引擎与壳一起退出 islands.js 的 boot 同步面），
	// 主干的切屏门控要等这座岛就位才铺壳，所以 innerHTML 赋值一返回，升级必然同步完成、
	// Svelte 5 的 mount() 也同步落 DOM，下面三个区域立刻在文档里，紧随其后的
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

<!-- 阶段 island-library 切块：原先这里有一条 :global(zephyr-library-browser){display:contents}
     接缝规则。宿主标签现在随岛出现、不再随 islands.js 出包，规则单独编译会多出一份
     island-library.css 产物；它本就属于页面样式，已并进 classic 资产 library-browser.css，
     与本文件尾注的取舍一致（样式表留在主干）。组件没有 <style> 块，Svelte 就不会给上面的
     标签加作用域类名，岛渲染出的 DOM 与迁移前逐字节一致。 -->
