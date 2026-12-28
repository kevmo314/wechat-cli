// Runs the program's logic. WeChat gives its library and the program separate
// JavaScript globals that share one heap; nested frames do the same here.
"use strict";
addEventListener("message", ({source, data: {storage}, ports: [port]}) => {
  if (source !== parent || !port) return;
  const base = location.href.replace(/[^/]*$/, "");
  const {local, send} = __bridge;
  const store = new Map(Object.entries(storage)), files = new Map();
  const area = a => (a.storageId ?? 0) + ":";
  const save = (key, value) => { value ? store.set(key, value) : store.delete(key); send({kind: "store", key, value}); };
  const fail = (name, why) => ({errMsg: name + ":fail " + why});

  local.getSystemInfo = () => __systemInfo;
  for (const suffix of ["", "Sync", "Async"]) {
    const define = (name, run) => { if (suffix !== "Async") local[name + suffix] = run; };
    define("setStorage", a => { save(area(a) + a.key, {data: a.data, dataType: a.dataType}); return {}; });
    define("getStorage", a => store.get(area(a) + a.key) || fail("getStorage" + suffix, "data not found"));
    define("removeStorage", a => { save(area(a) + a.key); return {}; });
    define("clearStorage", a => { for (const k of [...store.keys()]) if (k.startsWith(area(a))) save(k); return {}; });
    define("getStorageInfo", a => {
      const keys = [...store.keys()].filter(k => k.startsWith(area(a)));
      return {keys: keys.map(k => k.slice(area(a).length)), currentSize: Math.ceil(keys.reduce((n, k) => n + JSON.stringify(store.get(k)).length, 0) / 1024), limitSize: 10240};
    });
    // Package files are read-only; wxfile:// lives in memory for this run.
    const read = path => {
      path = String(path);
      if (path.startsWith("wxfile://")) return files.get(path);
      const x = new XMLHttpRequest();
      x.open("GET", base + "app/" + path.replace(/^\//, "").split("/").map(encodeURIComponent).join("/"), false);
      // A synchronous request can only return text; this charset keeps the bytes.
      x.overrideMimeType("text/plain; charset=x-user-defined");
      try { x.send(); } catch { return; }
      return x.status === 200 ? Uint8Array.from(x.responseText, c => c.charCodeAt(0) & 255) : undefined;
    };
    const missing = (name, p) => fail(name + suffix, `no such file or directory "${p}"`);
    define("access", a => read(a.path) ? {} : missing("access", a.path));
    define("readFile", a => {
      const bytes = read(a.filePath);
      if (!bytes) return missing("readFile", a.filePath);
      if (a.encoding) return {data: new TextDecoder().decode(bytes)};
      return {__nativeBuffers__: [{key: "data", base64: base64(bytes)}]};
    });
    define("stat", a => { const b = read(a.path); return b ? {stat: {mode: 33188, size: b.length, lastAccessedTime: 0, lastModifiedTime: 0}, stats: {mode: 33188, size: b.length}} : missing("stat", a.path); });
    define("writeFile", a => {
      const buffer = (a.__nativeBuffers__ || [])[0];
      files.set(a.filePath, buffer ? Uint8Array.from(atob(buffer.base64), c => c.charCodeAt(0)) : new TextEncoder().encode(a.data || ""));
      return {};
    });
    define("fs_appendFile", a => {
      const old = files.get(a.filePath) || new Uint8Array(), more = new TextEncoder().encode(a.data || ""), all = new Uint8Array(old.length + more.length);
      all.set(old); all.set(more, old.length); files.set(a.filePath, all);
      return {};
    });
    define("unlink", a => files.delete(a.filePath) ? {} : missing("unlink", a.filePath));
    define("mkdir", () => ({}));
    define("readdir", a => ({files: [...files.keys()].filter(k => k.startsWith(a.dirPath)).map(k => k.slice(a.dirPath.length).replace(/^\//, ""))}));
  }
  const base64 = bytes => { let s = ""; for (let i = 0; i < bytes.length; i += 32768) s += String.fromCharCode(...bytes.subarray(i, i + 32768)); return btoa(s); };

  let task = 0;
  for (const kind of ["Request", "Download", "Upload", "Socket"]) {
    const make = a => {
      const id = String(++task), key = kind[0].toLowerCase() + kind.slice(1) + "TaskId";
      send({kind: "task", type: kind, id, args: a});
      return {[key]: id, ...(kind === "Socket" ? {socketTaskId: id} : {})};
    };
    local[`create${kind}Task`] = local[`create${kind}TaskAsync`] = make;
    local[`operate${kind}Task`] = () => ({});
  }

  // Every API is offered; the shell decides which ones do anything.
  local.getPermissionBytes = a => ({permissionBytes: a.indexes.map(() => 1)});
  local.getABTestConfig = () => ({testConfig: {}});
  self.WeixinWorker = {};

  // Inline scripts run at once and report errors with their details.
  const load = (target, name) => __bridge.load(target, base + name);
  let last = 1;
  const contexts = new Map(), engine = {
    async: false,
    mainContextId: 1,
    allocEmpty() {
      const frame = document.createElement("iframe"), id = ++last;
      document.body.append(frame);
      const target = frame.contentWindow;
      Object.assign(target, {__wxConfig: self.__wxConfig, WeixinJSContext: engine, WeixinJSContextId: id});
      for (const type of ["error", "unhandledrejection"]) target.addEventListener(type, __bridge[type]);
      contexts.set(id, target);
      return id;
    },
    alloc() { const id = make(); run(id, "lib/", ["WASubContext.js"]); return id; },
    create(names) { const id = alloc(); run(id, "app/", names); return id; },
    destroy(id) { contexts.get(id)?.frameElement.remove(); contexts.delete(id); return 1; },
    evaluateScriptFile(id, name, done) { const ok = run(id, "app/", [name]); done?.(); return ok; },
    loadJsFiles: (id, names) => run(id, "app/", JSON.parse(names)),
    loadLibFiles: (id, names) => run(id, "lib/", JSON.parse(names)),
  };
  const make = engine.allocEmpty, alloc = engine.alloc;
  const run = (id, folder, names) => {
    const target = id === 1 ? self : contexts.get(id);
    for (const name of names) load(target, folder + name.replace(/^\//, ""));
    return 1;
  };
  self.WeixinJSContext = engine;
  __bridge.connect(port);
  load(self, "lib/WAServiceMainContext.js");
  send({kind: "started"});
}, {once: true});
parent.postMessage("service", "*");
