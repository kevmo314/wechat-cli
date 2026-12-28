// Runs before WeChat's library in both the logic worker and the page frames.
// It provides the native interface the library expects, backed by a MessagePort.
"use strict";
(() => {
  let port, queue = [];
  const send = message => port ? port.postMessage(message) : queue.push(message);
  const local = {};
  self.__bridge = {
    local, send,
    connect(p) {
      port = p;
      port.onmessage = ({data: m}) => {
        const b = self.WeixinJSBridge;
        if (m.kind === "callback") b.invokeCallbackHandler(m.id, m.result, {});
        else if (m.kind === "event") b.subscribeHandler(m.name, m.data, m.view, {nativeTime: Date.now()});
      };
      queue.forEach(message => port.postMessage(message));
      queue = null;
    },
  };
  // Runs a script at once. Packages leave out files that would be empty, so a
  // missing one is not an error.
  self.__bridge.load = (target, url) => {
    const x = new XMLHttpRequest();
    x.open("GET", url, false); x.send();
    if (x.status !== 200) return;
    const script = target.document.createElement("script");
    script.textContent = x.responseText + "\n//# sourceURL=" + url.split("/").slice(4).join("/");
    target.document.documentElement.append(script);
    script.remove();
  };
  self.WeixinJSCore = {
    invokeHandler(name, text, id) {
      const args = text ? JSON.parse(text) : {};
      if (local[name]) {
        const result = local[name](args);
        if (result !== undefined) return JSON.stringify({errMsg: name + ":ok", ...result});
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
  console.error = (...a) => { send({kind: "error", text: a.map(x => x && x.stack || (typeof x === "object" ? JSON.stringify(x) : String(x))).join(" ").slice(0, 1500)}); report.apply(console, a); };
})();
