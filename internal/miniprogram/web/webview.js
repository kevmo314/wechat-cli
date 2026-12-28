// Runs first in every page of a <web-view>. It provides what WeChat adds to
// such pages: the bridge that its JS-SDK uses to reach the mini program.
settings => {
  "use strict";
  const {remote, sites, shell, agent} = settings;
  const calls = new Map();
  let next = 1;
  const send = m => parent.postMessage({webview: m}, shell);
  addEventListener("message", e => {
    if (e.source !== parent || e.origin !== shell || !e.data?.webview) return;
    e.stopImmediatePropagation();
    const {id, result} = e.data.webview;
    calls.get(id)?.(result); calls.delete(id);
  });
  Object.defineProperty(Navigator.prototype, "userAgent", {get: () => agent, configurable: true});
  window.__wxjs_environment = "miniprogram";
  window.WeixinJSBridge = {
    invoke(name, args, done) { const id = next++; if (done) calls.set(id, done); send({id, name, args: JSON.parse(JSON.stringify(args ?? {}))}); },
    call(name) { this.invoke(name); },
    on() {}, log() {},
  };
  // A page may name its own server in full, or another of the program's sites.
  const here = url => { const u = new URL(url, document.baseURI), local = u.origin === remote ? location.origin : sites[u.origin]; return local ? local + u.pathname + u.search + u.hash : url; };
  const {fetch} = window, {open} = XMLHttpRequest.prototype;
  window.fetch = (input, init) => fetch(input instanceof Request ? input.url === here(input.url) ? input : new Request(here(input.url), input) : here(input), init);
  XMLHttpRequest.prototype.open = function (method, url, ...rest) { return open.call(this, method, here(url), ...rest); };
  // Browsers keep a frame's cookies only with these attributes, and none for another domain.
  const cookie = Object.getOwnPropertyDescriptor(Document.prototype, "cookie");
  Object.defineProperty(Document.prototype, "cookie", {
    configurable: true, get: cookie.get,
    set(text) { cookie.set.call(this, String(text).split(";").filter((part, i) => !i || !/^\s*(domain|samesite|secure|partitioned)\s*(=|$)/i.test(part)).join(";") + "; SameSite=None; Secure; Partitioned"); },
  });
  addEventListener("DOMContentLoaded", () => document.dispatchEvent(new Event("WeixinJSBridgeReady")));
  addEventListener("load", () => send({title: document.title}));
}
