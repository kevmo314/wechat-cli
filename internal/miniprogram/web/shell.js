"use strict";
const $ = id => document.getElementById(id), token = location.hash.slice(1);
const api = async (name, body = {}, signal) => {
  const r = await fetch("/api/" + name, {method: "POST", headers: {"X-Token": token, "Content-Type": "application/json"}, body: JSON.stringify(body), signal});
  if (!r.ok) throw Error((await r.text()).trim());
  return r.json();
};
const log = text => {
  const li = document.createElement("li");
  li.textContent = text; $("log").append(li);
  if ($("log").children.length > 400) $("log").firstChild.remove();
  console.log(text);
};
let app, service, nextView = 1, stack = [], hidden = new Map();
const views = new Map();
let saving = Promise.resolve(); // one at a time, so the last write wins

const tell = (port, name, data, view) => port.postMessage({kind: "event", name, data, view});
const current = () => stack.at(-1);
const clean = url => { const [, path, query] = String(url).match(/^\/?([^?]*)\??(.*)$/s); return {path: path.replace(/\.html$/, ""), query: Object.fromEntries(new URLSearchParams(query)), raw: query}; };
const isTab = path => (app.config.tabBar?.list || []).some(t => t.pagePath.replace(/\.html$/, "") === path);

function open(url, openType) {
  const {path, query, raw} = clean(url);
  if (!app.config.pages.includes(path)) throw Error("page not found " + path);
  const id = nextView++, frame = document.createElement("iframe");
  frame.sandbox = "allow-scripts allow-same-origin";
  frame.src = `${app.base}view.html?${new URLSearchParams({page: path, id})}`;
  const view = {id, frame, path, query, raw, port: null, queue: []};
  views.set(id, view);
  $("pages").append(frame);
  route(view, openType);
  return view;
}
const pageWindow = path => ({...app.config.global?.window, ...app.config.page[path + ".html"]?.window});
function route(view, openType) {
  view.window ||= pageWindow(view.path);
  show(view);
  service.postMessage({kind: "resize", height: $("pages").clientHeight});
  tell(service, "onAppRoute", {path: view.path + ".html", rawPath: view.path + (view.raw ? "?" + view.raw : ""), query: view.query, openType, webviewId: view.id, scene: app.config.appLaunchInfo.scene, renderer: "webview", page: app.config.page[view.path + ".html"]}, view.id);
  view.routed = () => { view.routed = null; tell(service, "onAppRouteDone", {path: view.path + ".html", query: view.query, openType, webviewId: view.id}, view.id); };
  if (view.ready) setTimeout(() => view.routed?.(), 50);
}
function show(view) {
  for (const v of views.values()) for (const f of [v.frame, v.web?.frame]) if (f) f.style.visibility = v === view ? "visible" : "hidden";
  bars(view.path, view.window);
}
function bars(path, w) {
  $("nav").hidden = w.navigationStyle === "custom";
  $("nav").style.background = w.navigationBarBackgroundColor || "#fff";
  $("nav").style.color = w.navigationBarTextStyle === "white" ? "#fff" : "#000";
  $("title").textContent = w.navigationBarTitleText || "";
  $("back").hidden = stack.length < 2;
  $("tabs").hidden = !app.config.tabBar || app.config.tabBar.custom || !isTab(path);
}
function close(view) { views.delete(view.id); view.frame.remove(); view.web?.frame.remove(); if (hidden.get(view.path) === view) hidden.delete(view.path); }

let toastTimer, asking = Promise.resolve();
function toast(text, duration) { clearTimeout(toastTimer); $("toast").textContent = text; $("toast").hidden = !text; if (duration) toastTimer = setTimeout(() => $("toast").hidden = true, duration); }
// One dialog at a time, so a program cannot replace an open question.
function ask({title, text, buttons, input, files, opened}) {
  return asking = asking.then(() => new Promise(resolve => {
    const d = $("modal"), form = d.querySelector("form"), field = d.querySelector("input");
    d.querySelector("h2").textContent = title || ""; d.querySelector("p").textContent = text || "";
    field.hidden = input === undefined && !files; field.type = files ? "file" : "text"; field.accept = files?.accept || ""; field.multiple = !!files?.multiple; field.value = input || "";
    form.replaceChildren(...buttons.map((label, i) => { const b = document.createElement("button"); b.textContent = label; b.value = i; return b; }));
    const closed = () => { d.onclose = null; resolve({index: d.returnValue === "" ? -1 : Number(d.returnValue), value: field.value, files: [...field.files || []]}); };
    d.returnValue = ""; d.onclose = closed;
    d.showModal();
    // Closes this dialog only, never one that opened after it.
    opened?.(() => { if (d.onclose === closed) d.close(); });
  }));
}

let typing = null, nextInput = 1;
const chosen = new Map(); // files the user picked, by the path the program knows
const kept = new Map(), unsupported = new Set();
const quiet = /^(report|adDataReport|private_|traceEvent|logger|log$|setWebviewPreload|preload|notify|updatePerf|onPage|webVitals|initReady|initRenderDone|operateWXData|operateRealtimeData|updateTranslate|getGlobal|setGlobal|removeGlobal|noticePerf|sendReady)/i;
const native = {
  __proto__: null,
  navigateTo(a) { const v = open(a.url, "navigateTo"); stack.push(v); show(v); return {webviewId: v.id}; },
  redirectTo(a) { const v = open(a.url, "redirectTo"), old = stack.pop(); stack.push(v); if (old) close(old); show(v); return {}; },
  reLaunch(a) { const old = [...views.values()], v = open(a.url, "reLaunch"); old.forEach(close); stack = [v]; if (isTab(v.path)) hidden.set(v.path, v); show(v); return {}; },
  switchTab(a) {
    const {path} = clean(a.url);
    if (!isTab(path)) throw Error("can not switch to no-tabBar page");
    stack.filter(v => !isTab(v.path)).forEach(close);
    let v = hidden.get(path);
    if (v) { stack = [v]; route(v, "switchTab"); } else { v = open(a.url, "switchTab"); stack = [v]; hidden.set(path, v); }
    show(v); return {};
  },
  navigateBack(a = {}) {
    if (stack.length < 2) throw Error("cannot navigate back at first page");
    const n = Math.min(Math.max(1, a.delta || 1), stack.length - 1), old = stack.splice(stack.length - n);
    route(current(), "navigateBack"); old.forEach(close); return {};
  },
  // WeChat draws the focused text field natively, over the page.
  showKeyboard(a, view) {
    native.hideKeyboard();
    const area = a.type === "textarea", field = document.createElement(area ? "textarea" : "input"), id = a.inputId || nextInput++, s = a.style || {};
    if (!area) field.type = a.password ? "password" : "text";
    field.inputMode = {number: "numeric", digit: "decimal", idcard: "text"}[a.type] || "text";
    field.className = "typing"; field.value = a.defaultValue || ""; field.placeholder = a.placeholder || "";
    if (a.maxLength > 0) field.maxLength = a.maxLength;
    for (const [k, v] of Object.entries({left: s.left, top: s.top, width: s.width, height: s.height || s.minHeight, fontSize: s.fontSize})) if (v) field.style[k] = v + "px";
    if (/^#[0-9a-f]{3,8}$/i.test(s.color)) field.style.color = s.color;
    if (/^(left|center|right)$/.test(s.textAlign)) field.style.textAlign = s.textAlign;
    const say = name => view.port.postMessage({kind: "event", name, view: 0, data: {value: field.value, inputId: id, cursor: field.selectionStart ?? field.value.length, height: 0}});
    typing = {id, field, done() { if (typing?.field !== field) return; typing = null; say("onKeyboardComplete"); field.remove(); }};
    field.oninput = e => { if (!e.isComposing) say("onKeyboardValueChange"); };
    field.oncompositionend = () => say("onKeyboardValueChange");
    field.onkeydown = e => { if (e.key === "Enter" && !area && !e.isComposing) { say("onKeyboardConfirm"); if (!a.confirmHold) typing?.done(); } };
    field.onblur = () => typing?.done();
    $("pages").append(field); field.focus();
    setTimeout(() => say("onKeyboardShow"));
    return {inputId: id};
  },
  // A <web-view> fills its page. The page inside it reaches the program through webInvoke.
  insertHTMLWebView(a, view) {
    const frame = document.createElement("iframe");
    frame.sandbox = "allow-scripts allow-same-origin allow-forms allow-modals";
    frame.onload = () => { if (view.web?.src) view.port.postMessage({kind: "event", name: "onWebviewFinishLoad", view: 0, data: {htmlId: a.htmlId, src: view.web.src}}); };
    view.web?.frame.remove();
    view.web = {frame, id: a.htmlId};
    $("pages").append(frame); show(current());
    if (a.src) native.updateHTMLWebView(a, view);
    return {};
  },
  async updateHTMLWebView(a, view) {
    const web = view.web;
    if (!a.src || !web || web.id !== a.htmlId) return {};
    try {
      const {url} = await api("webview", {url: a.src});
      web.src = a.src;
      view.port.postMessage({kind: "event", name: "onWebviewStartLoad", view: 0, data: {htmlId: a.htmlId, src: a.src, isMainFrame: true}});
      web.frame.src = url;
    } catch (e) { tell(service, "onWebInvokeAppService", {name: "error", arg: {url: a.src}}, view.id); throw e; }
    return {};
  },
  removeHTMLWebView(a, view) { if (view.web?.id === a.htmlId) { view.web.frame.remove(); view.web = null; } return {}; },
  // The program can read only the files picked here, and only by uploading them.
  async chooseMessageFile(a) {
    const accept = (a.extension || []).map(e => "." + String(e).replace(/^\./, "")).join() || {image: "image/*", video: "video/*"}[a.type] || "";
    const r = await ask({title: "Choose a file for " + app.name, text: "The program may upload it to its servers.", files: {accept, multiple: a.count > 1}, buttons: ["Cancel", "Choose"]});
    if (r.index !== 1 || !r.files.length) throw Error("cancel");
    return {tempFiles: r.files.slice(0, a.count || 100).map(file => {
      const path = `wxfile://tmp_${crypto.randomUUID()}${file.name.match(/\.\w+$/)?.[0] || ""}`;
      chosen.set(path, file);
      return {path, name: file.name, size: file.size, time: Math.floor(file.lastModified / 1000), type: /^(image|video)\//.exec(file.type)?.[1] || "file"};
    })};
  },
  hideKeyboard() { typing?.done(); return {}; },
  setKeyboardValue(a) { if (typing && typing.id === Number(a.inputId)) { typing.field.value = a.value ?? ""; if (a.cursor >= 0) typing.field.setSelectionRange(a.cursor, a.cursor); } return {}; },
  updateInput(a) { return a.value === undefined ? {} : native.setKeyboardValue(a); },
  // Kept for this run only: the library's own bookkeeping.
  getGlobalStorage: a => { if (!kept.has(a.key)) throw Error("data not found"); return kept.get(a.key); },
  setGlobalStorage: a => { kept.set(a.key, {data: a.data, dataType: a.dataType}); return {}; },
  login: () => api("login"),
  // The program gets nothing, not even the hidden form, until a number is picked.
  getPhoneNumber: async () => {
    const phones = await api("phones");
    const r = await ask({title: "Share your phone number with " + app.name + "?", text: "It will see the whole number.", buttons: ["Cancel", ...phones.map(p => p.show_mobile)]});
    const phone = phones[r.index - 1];
    if (!phone) throw Error("user deny");
    if (phone.need_auth) throw Error("this number needs a text message code; share it from your phone");
    return {encryptedData: phone.encryptedData, iv: phone.iv, cloud_id: phone.cloud_id, data: phone.data};
  },
  getPhoneNumberV2: () => native.getPhoneNumber(),
  // The QR code is in the terminal; the payment itself happens on the phone.
  async requestPayment(a) {
    if (!app.pay) throw Error("not supported");
    const stop = new AbortController();
    let paid;
    await ask({title: "Pay with your phone", text: "Scan the QR code in your terminal with WeChat.", buttons: ["Cancel"], opened: close => { paid = api("pay", a, stop.signal); paid.then(close, close); }});
    stop.abort();
    try { return await paid; } catch (e) { throw e.name === "AbortError" ? Error("cancel") : e; }
  },
  getMenuButtonBoundingClientRect: () => ({width: 87, height: 32, left: 293, right: 380, top: 30, bottom: 62}),
  removeGlobalStorage: a => { kept.delete(a.key); return {}; },
  refreshSession: () => ({expireIn: 7200}),
  getNetworkType: () => ({networkType: "wifi", signalStrength: 100}),
  showToast: a => { toast(a.title, a.duration || 1500); return {}; },
  showLoading: a => { toast(a.title || "Loading…"); return {}; },
  hideToast: () => { toast(""); return {}; }, hideLoading: () => { toast(""); return {}; },
  showModal: async a => { const r = await ask({title: a.title, text: a.content, input: a.editable ? "" : undefined, buttons: a.showCancel === false ? [a.confirmText || "确定"] : [a.cancelText || "取消", a.confirmText || "确定"]}); const yes = a.showCancel === false || r.index === 1; return {confirm: yes, cancel: !yes, content: a.editable ? r.value : undefined}; },
  showActionSheet: async a => { const r = await ask({title: a.alertText, buttons: [...a.itemList, a.cancelText || "取消"]}); if (r.index < 0 || r.index >= a.itemList.length) throw Error("cancel"); return {tapIndex: r.index}; },
  setNavigationBarTitle: (a, v) => { v.window = {...v.window, navigationBarTitleText: a.title}; show(current()); return {}; },
  setNavigationBarColor: (a, v) => { v.window = {...v.window, navigationBarBackgroundColor: a.backgroundColor, navigationBarTextStyle: a.frontColor === "#ffffff" ? "white" : "black"}; show(current()); return {}; },
  // WeChat's servers answer these for a phone. Permissions here are this run's own.
  operateWXData: a => {
    const name = a.data?.api_name;
    if (name === "webapi_getuserallappauth") return {data: JSON.stringify({auth_item: app.location ? [{scope: "scope.userLocation", state: 1}] : [], sub_msg_switch: 0})};
    if (!unsupported.has(name)) log("unsupported " + name);
    unsupported.add(name);
    throw Error("not supported");
  },
  authorize: a => { if (!app.location || !JSON.stringify(a.scope).includes("userLocation")) throw Error("auth deny"); return {}; },
  getLocation: () => { if (!app.location) throw Error("auth deny"); return {...app.location, accuracy: 30, horizontalAccuracy: 30, verticalAccuracy: 0, altitude: 0, speed: 0}; },
};
const okay = new Set(["checkSession", "hideShareMenu", "showShareMenu", "updateShareMenu", "setBackgroundColor", "setBackgroundTextStyle", "disableScrollBounce", "stopPullDownRefresh", "enableLocationUpdate", "setKeepScreenOn", "hideTabBar", "showTabBar", "setTabBarItem", "setTabBarStyle", "hideHomeButton", "setNavigateBackInterception", "loadFontFace", "updateApp", "enableAccelerometer", "setEnableDebug", "vibrateShort", "enterContactMode", "initWebview", "webviewReady"]);

async function invoke(port, m, view) {
  let result;
  try {
    if (native[m.name]) { if (!quiet.test(m.name)) log("call " + m.name); result = {errMsg: m.name + ":ok", ...await native[m.name](m.args, view)}; }
    else if (okay.has(m.name) || quiet.test(m.name)) result = {errMsg: m.name + ":ok"};
    else { if (!unsupported.has(m.name)) log("unsupported " + m.name + " " + JSON.stringify(m.args).slice(0, 200)); unsupported.add(m.name); result = {errMsg: m.name + ":fail not supported"}; }
  } catch (e) { if (!quiet.test(m.name)) log(m.name + " failed: " + e.message); result = {errMsg: m.name + ":fail " + e.message}; }
  if (m.id) port.postMessage({kind: "callback", id: m.id, result});
}

// Programs name their own addresses, so this is a best effort.
const buys = a => !/^(GET|HEAD|OPTIONS)$/i.test(a.method || "GET") && /order|pay|trade|checkout|purchase/i.test(String(a.url).split("?")[0].replace(/^\w+:\/\/[^/]*/, ""));
async function upload(a) {
  const file = chosen.get(a.filePath);
  if (!file) throw Error("file not found");
  if (file.size > 20 << 20) throw Error("file is larger than 20 MB");
  const form = new FormData();
  for (const [key, value] of Object.entries(a.formData || {})) form.append(key, value);
  form.append(a.name, file, file.name);
  const body = new Response(form), header = Object.fromEntries(Object.entries(a.header || {}).filter(([key]) => !/^content-type$/i.test(key)));
  header["Content-Type"] = body.headers.get("Content-Type");
  const bytes = await new Promise(async (resolve, reject) => { const reader = new FileReader(); reader.onload = () => resolve(reader.result.split(",")[1]); reader.onerror = () => reject(reader.error); reader.readAsDataURL(await body.blob()); });
  return api("request", {url: a.url, method: "POST", header, bytes, timeout: a.timeout, upload: true});
}
async function task(m) {
  const name = `on${m.type}TaskStateChange`, key = m.type.toLowerCase() + "TaskId";
  const done = data => tell(service, name, {[key]: m.id, ...data});
  try {
    const a = m.args;
    if (m.type === "Upload") {
      const r = await upload(a);
      log(`${r.statusCode} upload ${a.url.split("?")[0]}`);
      done({state: "success", statusCode: r.statusCode, header: r.header, data: new TextDecoder().decode(Uint8Array.from(atob(r.body), c => c.charCodeAt(0)))});
      return;
    }
    if (m.type !== "Request") throw Error("not supported");
    if (buys(a) && (await ask({title: "Send this to " + app.name + "?", text: "This may place or change a real order.\n\n" + a.method.toUpperCase() + " " + String(a.url).split("?")[0], buttons: ["Cancel", "Send"]})).index !== 1) throw Error("canceled by user");
    const r = await api("request", {url: a.url, method: a.method, header: a.header, text: typeof a.data === "string" ? a.data : "", bytes: a.__nativeBuffers__?.find(b => b.key === "data")?.base64, timeout: a.timeout});
    log(`${r.statusCode} ${a.method || "GET"} ${a.url.split("?")[0]}`);
    const out = {state: "success", statusCode: r.statusCode, header: r.header, cookies: r.cookies || []};
    if (a.responseType === "arraybuffer") out.__nativeBuffers__ = [{key: "data", base64: r.body}];
    else out.data = new TextDecoder().decode(Uint8Array.from(atob(r.body), c => c.charCodeAt(0)));
    done(out);
  } catch (e) { log(`${m.type} failed: ${e.message} ${String(m.args.url).split("?")[0]}`); done({state: "fail", errMsg: e.message}); }
}

function fromService({data: m}) {
  if (m.kind === "invoke") invoke(service, m, views.get(m.args.webviewId) || current());
  else if (m.kind === "task") task(m);
  else if (m.kind === "store") saving = saving.then(() => api("storage", {key: m.key, value: m.value ?? null})).catch(e => log(e.message));
  else if (m.kind === "error") log("logic error: " + m.text);
  else if (m.kind === "started") { log("logic started"); tell(service, "onSubPackageReady", {moduleName: "__APP__", separatedPlugins: [], isLazyLoad: false}); const launch = app.config.appLaunchInfo, v = open(launch.path + "?" + new URLSearchParams(launch.query), "appLaunch"); stack = [v]; if (isTab(v.path)) hidden.set(v.path, v); show(v); }
  else if (m.kind === "publish") {
    let ids = m.views; if (typeof ids === "string") ids = JSON.parse(ids || "[]");
    for (const id of [].concat(ids ?? [])) { const v = views.get(Number(id)); if (!v) continue; const e = {kind: "event", name: m.name, data: parse(m.data), view: 0}; v.port ? v.port.postMessage(e) : v.queue.push(e); }
  }
}
const parse = data => { if (typeof data !== "string") return data; try { return JSON.parse(data); } catch { return data; } };

// Calls from the page in a <web-view>, through WeChat's JS-SDK.
const webCalls = new Set(["navigateTo", "navigateBack", "redirectTo", "reLaunch", "switchTab", "postMessage"]);
function webInvoke(e, view) {
  const {id, name, args, title} = e.data.webview;
  if (title !== undefined) { if (title) native.setNavigationBarTitle({title: String(title)}, view); return; }
  const ok = name === "invokeMiniProgramAPI" && webCalls.has(args?.name);
  log((ok ? "web page " : "unsupported web page call ") + (args?.name || name));
  if (ok) tell(service, "onWebInvokeAppService", {name: args.name, arg: args.arg ?? {}}, view.id);
  e.source.postMessage({webview: {id, result: {errMsg: name + (ok ? ":ok" : ":fail not supported"), err_msg: name + (ok ? ":ok" : ":fail not supported")}}}, e.origin);
}
const webOrigin = new RegExp(`^http://web[a-z0-9]+\\.localhost:${location.port}$`);

addEventListener("message", e => {
  if (e.data?.webview) {
    // The frame may have moved on to a site that is not ours to trust.
    const view = [...views.values()].find(v => v.web?.frame.contentWindow === e.source);
    if (view && webOrigin.test(e.origin)) webInvoke(e, view);
    return;
  }
  if (e.data === "service" && e.source === $("service")?.contentWindow) {
    const channel = new MessageChannel();
    service = channel.port1; service.onmessage = fromService;
    const {path} = app.config.appLaunchInfo;
    bars(path, pageWindow(path));
    e.source.postMessage({storage: app.storage, height: $("pages").clientHeight}, "*", [channel.port2]);
  } else if (e.data === "view" && e.ports[0]) {
    const view = [...views.values()].find(v => v.frame.contentWindow === e.source);
    if (!view || view.port) return;
    view.port = e.ports[0];
    view.port.onmessage = ({data: m}) => {
      if (m.kind === "invoke") invoke(view.port, m, view);
      else if (m.kind === "publish") {
        const data = parse(m.data);
        tell(service, m.name, data, view.id);
        if (/PAGE_EVENT$/.test(m.name) && JSON.stringify(data).includes("__DOMReady")) { view.ready = true; view.routed?.(); }
      }
      else if (m.kind === "error") log(`page error (${view.path}): ${m.text}`);
    };
    view.queue.forEach(x => view.port.postMessage(x)); view.queue = null;
  }
});

$("back").onclick = () => { try { native.navigateBack(); } catch {} };
(async () => {
  app = await api("start");
  document.title = $("name").textContent = app.name;
  $("status").textContent = `Version ${app.version}. ${app.login ? "Signs in as you." : "Sign-in is off."}${app.pay ? "" : " No payments."}`;
  const list = app.config.tabBar?.list || [];
  $("tabs").append(...list.map(t => { const b = document.createElement("button"); if (t.iconData) { const i = new Image(); i.src = "data:image/png;base64," + t.iconData; b.append(i); } b.append(t.text); b.onclick = () => native.switchTab({url: t.pagePath}); return b; }));
  const f = document.createElement("iframe");
  f.id = "service"; f.sandbox = "allow-scripts allow-same-origin"; f.hidden = true; f.src = app.base + "service.html";
  document.body.append(f);
})().catch(e => { $("name").textContent = "Couldn't start"; $("status").textContent = e.message; });
