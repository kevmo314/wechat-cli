"use strict";
(() => {
  const q = new URLSearchParams(location.search), channel = new MessageChannel();
  window.__webviewId__ = Number(q.get("id"));
  window.__route__ = q.get("page");
  // Programs scale themselves by the screen, which must be the phone's.
  const {screenWidth, screenHeight, pixelRatio} = __systemInfo;
  Object.defineProperties(screen, {width: {value: screenWidth}, height: {value: screenHeight}, orientation: {value: {type: "portrait-primary", angle: 0}}});
  window.devicePixelRatio = pixelRatio;
  __bridge.resize(innerHeight);
  __bridge.local.loadJsFiles = a => { for (const path of a.paths) __bridge.load(window, "app/" + path.replace(/^\//, "")); };
  // The library and templates load first, so nothing arrives before them.
  __bridge.connect(channel.port1);
  addEventListener("DOMContentLoaded", () => parent.postMessage("view", "*", [channel.port2]));
})();
