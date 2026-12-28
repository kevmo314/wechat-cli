// Runs before WeChat's library in both the logic worker and the page frames.
// It provides the native interface the library expects, backed by a MessagePort.
"use strict";
(() => {
  let port;
  const base = document.currentScript.src.replace(/[^/]*$/, "");
  const send = message => port.postMessage(message);
  const local = {__proto__: null, getSystemInfo: () => __systemInfo};
  self.__bridge = {
    local, send,
    // Title and tab bars leave some pages less than the full screen.
    resize(height) { __systemInfo.windowHeight = __wxConfig.windowHeight = height; },
    connect(p) {
      port = p;
      port.onmessage = ({data: m}) => {
        if (m.kind === "resize") return self.__bridge.resize(m.height);
        const b = self.WeixinJSBridge;
        if (m.kind === "callback") b.invokeCallbackHandler(m.id, m.result, {});
        else if (m.kind === "event") b.subscribeHandler(m.name, m.data, m.view, {nativeTime: Date.now()});
      };
    },
    // Runs a script at once. Packages leave out files that would be empty, so a
    // missing one is not an error.
    load(target, name) {
      const x = new XMLHttpRequest();
      x.open("GET", base + name, false); x.send();
      if (x.status !== 200) return;
      const script = target.document.createElement("script");
      script.textContent = x.responseText + "\n//# sourceURL=" + name;
      target.document.documentElement.append(script);
      script.remove();
    },
  };
  self.WeixinJSCore = {
    invokeHandler(name, text, id) {
      const args = text ? JSON.parse(text) : {};
      const run = local[name] || local[name.replace(/Sync$/, "")];
      if (run) {
        try { return JSON.stringify({errMsg: name + ":ok", ...run(args)}); }
        catch (e) { return JSON.stringify({errMsg: name + ":fail " + e.message}); }
      }
      send({kind: "invoke", name, args, id});
      return "";
    },
    publishHandler(name, data, views) {
      send({kind: "publish", name, data, views});
    },
  };
  __bridge.error = e => send({kind: "error", text: String(e.message) + " " + (e.filename || "").split("/").pop() + ":" + e.lineno});
  __bridge.unhandledrejection = e => send({kind: "error", text: "rejection: " + (e.reason && (e.reason.stack || e.reason.errMsg || e.reason.message) || e.reason)});
  for (const type of ["error", "unhandledrejection"]) self.addEventListener(type, __bridge[type]);
  const report = console.error;
  console.error = (...a) => { try { send({kind: "error", text: a.map(x => x && x.stack || (typeof x === "object" ? JSON.stringify(x) : String(x))).join(" ").slice(0, 1500)}); } catch {} report.apply(console, a); };
})();
