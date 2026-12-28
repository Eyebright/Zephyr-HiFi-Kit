<script module>
	// One dictation session at a time across every field on the page, matching
	// the old voice-search.js singleton (阶段 D2c, 方案 §5 packages/control).
	// Each mounted field registers itself as the owner while it records; the
	// next field to start halts the previous one first.
	let owner = null;
</script>

<script>
	// 阶段 D2c (方案 §7 迁移纪律): the Web Speech dictation enhancer, migrated
	// from voice-search.js. The renderers now wrap their search inputs in
	// <zephyr-voice-field>; this island upgrades the host exactly when the
	// input lands (custom element semantics replace the old MutationObserver
	// sweep) and keeps the classic contract the CSS and the specs speak:
	// host class "voice-field", sibling <button class="voice-btn">, .live while
	// listening, transcript streamed through "input" events, and a finishing
	// "change" event plus the per-view ACT re-dispatch.
	import { onMount } from "svelte";
	import { i18nEngine } from "../ui/host.js";

	const MIC = '<svg class="ic" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="9" y="2.5" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0014 0"/><path d="M12 18v3.5"/><path d="M8.5 21.5h7"/></svg>';

	// Locale → recognition language, verbatim from the old voiceLang().
	function voiceLang() {
		const lang = String(document.documentElement.lang || "zh-CN").toLowerCase();
		if (lang.startsWith("zh-tw") || lang.startsWith("zh-hant")) return "zh-TW";
		if (lang.startsWith("en")) return "en-US";
		return "zh-CN";
	}

	const speechRecognition = () => window.SpeechRecognition || window.webkitSpeechRecognition;

	let btn = $state(null);
	let listening = $state(false);
	let localeTick = $state(0);
	let supported = $state(false);
	let host = null;
	let input = null;
	let rec = null;
	let base = "";
	let acc = "";
	let active = false;

	const tr = key => {
		const I = i18nEngine();
		return I && I.t ? I.t("app." + key) : key;
	};
	const label = $derived((localeTick, listening ? tr("voiceListening") : tr("voiceInput")));

	function halt() {
		if (rec) { try { rec.stop(); } catch (e) { /* already stopped */ } }
	}

	function reset() {
		active = false;
		listening = false;
		rec = null;
		acc = "";
		if (owner === thisOwner) owner = null;
	}

	function finish() {
		input.dispatchEvent(new Event("change", { bubbles: true }));
		// The classic renderers wire search through ACT; re-dispatch exactly as
		// before so the debounced reads fire without waiting for the next keystroke.
		if (typeof ACT === "object" && ACT) {
			if (input.id === "lb-search" && typeof ACT["lb-search"] === "function") ACT["lb-search"]();
			else if (input.id === "fav-search") ACT["favorite-search"]();
		}
		input.focus();
	}

	function toggle() {
		const SR = speechRecognition();
		if (!SR || !input) return;
		if (active) { halt(); return; }
		if (owner && owner !== thisOwner) owner.halt();
		const rec2 = new SR();
		rec = rec2; active = true; listening = true;
		base = input.value.trim(); acc = "";
		owner = thisOwner;
		rec2.lang = voiceLang(); rec2.interimResults = true; rec2.continuous = false; rec2.maxAlternatives = 1;
		rec2.onresult = ev => {
			let interim = "";
			for (let i = ev.resultIndex; i < ev.results.length; i++) {
				const r = ev.results[i];
				if (r.isFinal) acc += r[0].transcript; else interim += r[0].transcript;
			}
			input.value = [base, (acc + interim).trim()].filter(Boolean).join(" ");
			input.dispatchEvent(new Event("input", { bubbles: true }));
		};
		rec2.onerror = ev => {
			if (typeof toast !== "function") return;
			if (ev.error === "not-allowed" || ev.error === "service-not-allowed") toast(tr("voiceDenied"), "err");
			else if (ev.error !== "aborted" && ev.error !== "no-speech") toast(tr("voiceFailed"), "err");
		};
		rec2.onend = () => {
			const text = acc.trim();
			const wasActive = active;
			reset();
			if (wasActive) { if (text) finish(); else input.focus(); }
		};
		try { rec2.start(); } catch (e) { reset(); if (typeof toast === "function") toast(tr("voiceFailed"), "err"); }
	}
	const thisOwner = { halt };

	onMount(() => {
		host = btn ? btn.closest("zephyr-voice-field") : null;
		input = host ? host.querySelector("input") : null;
		supported = !!speechRecognition() && !!input;
		if (!supported) return;
		host.classList.add("voice-field");
		const onLanguage = () => { localeTick++; };
		document.addEventListener("language-changed", onLanguage);
		return () => document.removeEventListener("language-changed", onLanguage);
	});
</script>

{#if supported}
	<button type="button" class={listening ? "voice-btn live" : "voice-btn"} bind:this={btn} aria-label={label} title={label} onclick={() => toggle()}>
		{@html MIC}
	</button>
{:else}
	<span bind:this={btn} hidden></span>
{/if}

<style>
	/* The host element is the layout wrapper the old span.voice-field was:
	   display:contents keeps the untouched markup inline-neutral, and the
	   runtime-added "voice-field" class (style.css) switches it to the
	   positioned flex field the classic CSS already defines. */
	:global(zephyr-voice-field) {
		display: contents;
	}
</style>
