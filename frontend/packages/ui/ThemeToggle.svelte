<script>
	// 阶段 D (方案 §7 迁移纪律): the console's topbar tri-state theme button,
	// behaviour-pinned by e2e/theme.spec.js before this island existed.
	// The markup — id, classes, data-act, the three icon variants — is the
	// contract the console CSS (theme-ic switching via [data-theme-pref]) and
	// the i18n attributes already speak; only the mount point changed.
	import { onMount } from "svelte";
	import { themeCore, hasThemeHost, lightMq, i18nEngine } from "./host.js";

	let btn = $state(null);

	// Same label composition as app.js themeApply(): dictionary when present,
	// bare key when not, so neither mount point can invent a third variant.
	function refreshLabel() {
		if (!btn) return;
		const T = themeCore();
		const pref = T.readPreference(typeof localStorage !== "undefined" ? localStorage : null);
		const I = i18nEngine();
		const label = I && I.has && I.has("core.theme") ? I.t("core.theme") + " · " + I.t(T.labelKey(pref)) : T.labelKey(pref);
		btn.title = label;
		btn.setAttribute("aria-label", label);
	}

	// Standalone shells only: apply the stored preference and announce it with
	// the exact { preference, effective, reason } shape app.js dispatches.
	function standaloneApply(reason) {
		const T = themeCore();
		const detail = T.applyTo(
			globalThis.document?.documentElement,
			globalThis.document?.querySelector?.('meta[name="theme-color"]'),
			T.readPreference(localStorage),
			T.systemMode(lightMq())
		);
		if (typeof CustomEvent === "function") {
			document.dispatchEvent(new CustomEvent("zephyr-theme-changed", { detail: { ...detail, reason } }));
		}
		refreshLabel();
	}

	onMount(() => {
		refreshLabel();
		document.addEventListener("zephyr-theme-changed", refreshLabel);
		if (!hasThemeHost()) {
			// No app.js engine here — the island becomes the engine's client.
			btn.addEventListener("click", () => {
				const T = themeCore();
				T.writePreference(localStorage, T.nextPreference(T.readPreference(localStorage)));
				standaloneApply("user");
			});
			const mq = lightMq();
			if (mq) {
				const onChange = () => {
					if (themeCore().readPreference(localStorage) === "auto") standaloneApply("system");
				};
				if (typeof mq.addEventListener === "function") mq.addEventListener("change", onChange);
				else if (typeof mq.addListener === "function") mq.addListener(onChange);
			}
		}
		return () => document.removeEventListener("zephyr-theme-changed", refreshLabel);
	});
</script>

<button class="icon-btn" id="top-theme" bind:this={btn} data-act="theme-cycle" title="外观主题" data-i18n-title="core.theme" aria-label="外观主题" data-i18n-aria-label="core.theme">
	<svg class="ic theme-ic theme-ic-auto" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" aria-hidden="true"><circle cx="12" cy="12" r="9" /><path d="M12 3a9 9 0 0 1 0 18z" fill="currentColor" stroke="none" /></svg>
	<svg class="ic theme-ic theme-ic-light" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" /></svg>
	<svg class="ic theme-ic theme-ic-dark" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8z" /></svg>
</button>

<style>
	/* The element is a mount seam, not a layout box: the button has to sit in
	   the topbar exactly where the classic markup's button did. */
	:global(zephyr-theme-toggle) {
		display: contents;
	}
</style>
