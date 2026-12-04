"use strict";

(() => {
  const messages = {
    install: ["添加到主屏幕", "加入主畫面", "Add to Home Screen"],
    installing: ["正在打开安装提示…", "正在開啟安裝提示…", "Opening install prompt…"],
    network: ["网络可用；播放控制仍需连接服务器。", "網路可用；播放控制仍需連線至伺服器。", "Network available; playback control still requires a server connection."],
    offline: ["当前离线。请连接到 Zephyr 服务器以控制播放；不支持离线播放。", "目前離線。請連線至 Zephyr 伺服器以控制播放；不支援離線播放。", "You are offline. Connect to your Zephyr server to control playback; offline playback is not supported."],
    reconnect: ["重新连接", "重新連線", "Reconnect"],
    reload: ["重新加载", "重新載入", "Reload"],
    manual: ["在浏览器菜单或“分享”菜单中选择“添加到主屏幕”或“安装应用”。", "在瀏覽器選單或「分享」選單中選擇「加入主畫面」或「安裝應用程式」。", "In the browser menu or Share menu, choose Add to Home Screen or Install app."],
    secure: ["安装应用需要 HTTPS 或 localhost。普通 HTTP 仍可在线使用。", "安裝應用程式需要 HTTPS 或 localhost。一般 HTTP 仍可線上使用。", "App installation requires HTTPS or localhost. Ordinary HTTP can still be used online."],
    unsupported: ["此浏览器不支持应用安装；请使用支持的浏览器在线连接服务器。", "此瀏覽器不支援應用程式安裝；請使用支援的瀏覽器連線至伺服器。", "This browser does not support app installation; use a supported browser to connect to the server."],
    dismissed: ["已取消安装。可稍后通过浏览器菜单添加到主屏幕。", "已取消安裝。可稍後透過瀏覽器選單加入主畫面。", "Installation dismissed. You can add to Home Screen later from the browser menu."],
    requested: ["已请求安装，请完成浏览器提示中的步骤。", "已要求安裝，請完成瀏覽器提示中的步驟。", "Installation requested. Complete the steps shown by your browser."],
    installFailed: ["无法打开安装提示。请通过浏览器菜单安装，或重新加载后重试。", "無法開啟安裝提示。請透過瀏覽器選單安裝，或重新載入後重試。", "Could not open the install prompt. Use the browser menu, or reload and try again."],
    workerFailed: ["无法准备离线界面。仍可在线使用；重新加载可重试。离线播放不受支持。", "無法準備離線介面。仍可線上使用；重新載入可重試。不支援離線播放。", "Could not prepare the offline interface. Online use is still available; reload to retry. Offline playback is not supported."],
    update: ["更新已就绪。请关闭所有控制器标签页和应用窗口，再重新打开。", "更新已就緒。請關閉所有控制器分頁和應用程式視窗，再重新開啟。", "Update ready. Close all controller tabs and app windows, then reopen."],
    installStatus: ["应用安装状态", "應用程式安裝狀態", "App installation status"]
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
  const displayMode = window.matchMedia?.("(display-mode: standalone)");
  let installed = displayMode?.matches === true || navigator.standalone === true;
  let pendingPrompt = null, prompting = false, installMessage = "", workerFailed = false;
  let registration = null, lastUpdate = 0, mounted = false, shellOffline = false;
  let controls, panel, updateOnly, connection, installButton, reloadButton, status, workerStatus, offlineText, reconnectButton;

  function render() {
    if (!mounted) return;
    const offline = shellOffline || navigator.onLine === false;
    if (controls) {
      const waiting = registration?.waiting ? t("update") : "";
      // An installed window keeps only the notice that an update needs every window closed.
      // The failure hint points at a reload button this mode no longer shows, so it drops out.
      workerStatus.textContent = installed ? waiting : workerFailed ? t("workerFailed") : waiting;
      workerStatus.hidden = !workerStatus.textContent;
      if (installed) {
        controls.replaceChildren(...(workerStatus.hidden ? [] : updateOnly));
        controls.hidden = workerStatus.hidden;
      } else {
        controls.replaceChildren(...panel);
        controls.hidden = false;
        connection.textContent = t(offline ? "offline" : "network");
        installButton.disabled = !supported || prompting;
        installButton.textContent = t(prompting ? "installing" : "install");
        reloadButton.textContent = t(offline ? "reconnect" : "reload");
        status.textContent = t(!secure ? "secure" : !supported ? "unsupported" : installMessage || "manual");
        controls.setAttribute("aria-label", t("installStatus"));
      }
    }
    const notice = document.getElementById("controller-offline");
    if (notice) {
      notice.hidden = !offline;
      offlineText.textContent = t("offline");
      reconnectButton.textContent = t("reconnect");
    }
  }

  async function install() {
    if (!supported || installed || prompting) return;
    if (!pendingPrompt) {
      installMessage = "manual";
      render();
      return;
    }
    const prompt = pendingPrompt;
    pendingPrompt = null; // Browser install events are single-use, even on failure.
    prompting = true;
    installMessage = "";
    render();
    try {
      // Called directly from a click: preserve the browser's user activation.
      await prompt.prompt();
      const choice = await prompt.userChoice;
      installMessage = choice?.outcome === "accepted" ? "requested" : "dismissed";
    } catch {
      installMessage = "installFailed";
    } finally {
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
    controls = document.getElementById("controller-install-root");
    if (controls) {
      connection = element("p", "controller-pwa-connection");
      connection.setAttribute("role", "status");
      installButton = button("btn ghost sm controller-pwa-install", install);
      reloadButton = button("btn ghost sm controller-pwa-reload", reload);
      status = element("p", "controller-pwa-status");
      status.setAttribute("role", "status");
      workerStatus = element("p", "controller-pwa-update");
      workerStatus.setAttribute("role", "status");
      const actions = element("div", "controller-pwa-actions");
      actions.append(installButton, reloadButton);
      panel = [connection, actions, status, workerStatus];
      updateOnly = [workerStatus];
    }
    const notice = document.getElementById("controller-offline");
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
    installMessage = "";
    render();
  });
  window.addEventListener("appinstalled", () => {
    installed = true;
    pendingPrompt = null;
    installMessage = "";
    render();
  });
  displayMode?.addEventListener?.("change", event => {
    installed = event.matches || navigator.standalone === true;
    render();
  });
  window.addEventListener("offline", render);
  window.addEventListener("online", () => { render(); void revalidate(); });
  document.addEventListener("language-changed", render);
  document.addEventListener("visibilitychange", () => {
    if (document.visibilityState === "visible") void revalidate();
  });
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", mount, { once: true });
  else mount();
})();
