"use strict";

(() => {
  const messages = {
    install: ["添加到主屏幕", "加入主畫面", "Add to Home Screen"],
    offline: ["离线不可用，需连接服务器", "離線不可用，需連線至伺服器", "Offline unavailable — connect to a server."],
    reconnect: ["重新连接", "重新連線", "Reconnect"],
    reload: ["重新加载", "重新載入", "Reload"],
    manual: ["浏览器菜单 → 添加到主屏幕", "瀏覽器選單 → 加入主畫面", "Browser menu → Add to Home Screen"],
    manualIos: ["分享 → 添加到主屏幕", "分享 → 加入主畫面", "Share → Add to Home Screen"],
    manualAndroid: ["⋮ → 安装应用", "⋮ → 安裝應用程式", "⋮ → Install app"],
    workerFailed: ["离线不可用，重新加载可重试", "離線不可用，重新載入可重試", "Offline unavailable — reload to retry."],
    update: ["更新已就绪，关闭后重新打开", "更新已就緒，關閉後重新開啟", "Update ready — close and reopen."],
    close: ["关闭", "關閉", "Close"]
  };
  const i18n = typeof I18n !== "undefined" ? I18n : null;
  i18n?.register("pwa", messages);
  const t = key => {
    if (i18n) return i18n.t("pwa." + key);
    const language = document.documentElement.lang || navigator.language || "en";
    const index = /^zh(?:-|$)/i.test(language) ? /(?:hant|tw|hk|mo)/i.test(language) ? 1 : 0 : 2;
    return messages[key][index];
  };
  const secure = window.isSecureContext === true && ["https:", "http:"].includes(window.location.protocol);
  const supported = secure && "serviceWorker" in navigator;
  // 浮层只问「这台浏览器能不能装成应用」。装不了的浏览器（无 Service Worker、file: 打开）
  // 不配再多弹一次窗。
  const hintable = "serviceWorker" in navigator && window.location.protocol !== "file:";
  const agent = navigator.userAgent || "";
  const touchTablet = navigator.maxTouchPoints > 1 && /MacIntel/.test(navigator.platform || "");
  const manualKey = /iPad|iPhone|iPod/.test(agent) || touchTablet ? "manualIos"
    : /Android|HarmonyOS|MiuiBrowser/i.test(agent) ? "manualAndroid" : "manual";
  const HINT_SEEN = "zephyr.pwa.installHint";
  const displayMode = window.matchMedia?.("(display-mode: standalone)");
  let installed = displayMode?.matches === true || navigator.standalone === true;
  let pendingPrompt = null, prompting = false, workerFailed = false, hintDismissed = false, hintClosable = false;
  let registration = null, lastUpdate = 0, mounted = false, shellOffline = false;
  let notice, hint, offlineText, reconnectButton;

  function hintSeen() {
    if (hintDismissed) return true;
    try { return localStorage.getItem(HINT_SEEN) === "seen"; } catch { return false; }
  }

  function markHintSeen() {
    hintDismissed = true;
    try { localStorage.setItem(HINT_SEEN, "seen"); } catch { /* 隐私模式记不住，代价只是下次还弹一次。 */ }
  }

  function render() {
    if (!mounted) return;
    const offline = shellOffline || navigator.onLine === false;
    if (notice) {
      notice.hidden = !offline;
      offlineText.textContent = t("offline");
      reconnectButton.textContent = t("reconnect");
    }
    if (hint) renderHint();
  }

  // 一张浮层，三选一：待更新要重开窗口 > 离线界面没准备好 > 一次性安装提示。
  // 前两种是当前状态，关掉后状态若还在仍会回来；最后一种关一次就永远不再自动弹。
  function renderHint() {
    if (registration?.waiting) { setHint(t("update"), null, false); return; }
    if (installed) { setHint(null, null, false); return; }
    if (workerFailed) { setHint(t("workerFailed"), { text: t("reload"), action: reload }, false); return; }
    if (!hintable || hintSeen()) { setHint(null, null, false); return; }
    // 浏览器给了原生安装入口时，那一行本身就是按钮；否则只陈述菜单路径。
    if (pendingPrompt) { setHint(t("install"), { text: t("install"), action: install }, true); return; }
    setHint(t(manualKey), null, true);
  }

  function setHint(text, action, closable) {
    hint.replaceChildren();
    hint.hidden = !text;
    hintClosable = !!text && closable;
    if (!text) return;
    const line = action ? button("controller-pwa-hint-action", action.action) : element("span", "controller-pwa-hint-text");
    line.textContent = text;
    hint.append(line);
    if (!closable) return;
    const close = button("controller-pwa-hint-close", dismissHint);
    close.textContent = "×";
    close.setAttribute("aria-label", t("close"));
    hint.append(close);
  }

  function dismissHint() {
    markHintSeen();
    renderHint();
  }

  async function install() {
    if (installed || prompting || !pendingPrompt) return;
    const prompt = pendingPrompt;
    pendingPrompt = null; // Browser install events are single-use, even on failure.
    prompting = true;
    markHintSeen();
    render();
    try {
      // Called directly from a click: preserve the browser's user activation.
      await prompt.prompt();
      await prompt.userChoice;
    } catch { /* 原生入口没谈成也不再解释，浏览器地址栏的安装项仍在。 */ }
    finally {
      prompting = false;
      render();
    }
  }

  function element(tag, className) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    return node;
  }
  function button(className, action) {
    const node = element("button", className);
    node.type = "button";
    node.addEventListener("click", action);
    return node;
  }
  function reload() { window.location.reload(); }

  function watchWorker(worker) {
    if (!worker) return;
    const changed = () => {
      if (worker.state === "redundant") workerFailed = true;
      if (worker.state === "activated") workerFailed = false;
      render();
    };
    worker.addEventListener("statechange", changed);
    changed();
  }

  async function register() {
    if (!supported) return;
    try {
      registration = await navigator.serviceWorker.register("/sw.js", { scope: "/", updateViaCache: "none" });
      watchWorker(registration.installing);
      registration.addEventListener("updatefound", () => watchWorker(registration.installing));
    } catch {
      workerFailed = true;
    }
    render();
  }

  async function revalidate() {
    if (!registration || navigator.onLine === false || Date.now() - lastUpdate < 60000) return;
    lastUpdate = Date.now();
    try {
      await registration.update();
      workerFailed = false;
    } catch {
      // A failed update preserves the working shell without an automatic reload loop.
      workerFailed = true;
    }
    render();
  }

  function mount() {
    if (mounted) return;
    mounted = true;
    hint = document.getElementById("controller-install-hint");
    notice = document.getElementById("controller-offline");
    if (notice) {
      notice.setAttribute("role", "status");
      offlineText = element("span");
      reconnectButton = button("btn ghost sm", reload);
      notice.replaceChildren(offlineText, reconnectButton);
    }
    render();
    shellStatus();
    void register();
  }

  function shellStatus() {
    if (!supported) return;
    try {
      navigator.serviceWorker.controller?.postMessage({ type: "ZEPHYR_CONTROLLER_SHELL_STATUS" });
    } catch { /* A stopped worker must not prevent normal online use. */ }
  }
  if (supported) {
    navigator.serviceWorker.addEventListener("message", event => {
      if (event.source !== navigator.serviceWorker.controller ||
          event.data?.type !== "ZEPHYR_CONTROLLER_SHELL_STATUS" || typeof event.data.offline !== "boolean") return;
      shellOffline = event.data.offline;
      render();
    });
    navigator.serviceWorker.addEventListener("controllerchange", shellStatus);
  }

  window.addEventListener("beforeinstallprompt", event => {
    if (!supported || installed) return;
    event.preventDefault();
    pendingPrompt = event;
    render();
  });
  window.addEventListener("appinstalled", () => {
    installed = true;
    pendingPrompt = null;
    render();
  });
  displayMode?.addEventListener?.("change", event => {
    installed = event.matches || navigator.standalone === true;
    render();
  });
  window.addEventListener("offline", render);
  window.addEventListener("online", () => { render(); void revalidate(); });
  document.addEventListener("language-changed", render);
  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && hintClosable) dismissHint();
  });
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") void revalidate();
  });
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", mount, { once: true });
  else mount();
})();
