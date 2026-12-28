"use strict";
(() => {
  const base = document.currentScript.src.replace(/[^/]*$/, ""), q = new URLSearchParams(location.search), channel = new MessageChannel();
  window.__webviewId__ = Number(q.get("id"));
  window.__route__ = q.get("page");
  __bridge.local.getSystemInfo = () => __systemInfo;
  __bridge.local.loadJsFiles = a => { for (const path of a.paths) __bridge.load(window, base + "app/" + path.replace(/^\//, "")); return {}; };
  // The library and templates load first, so nothing arrives before them.
  addEventListener("DOMContentLoaded", () => {
    __bridge.connect(channel.port1);
    parent.postMessage("view", "*", [channel.port2]);
  });
})();
