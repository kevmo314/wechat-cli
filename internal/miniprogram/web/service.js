// Runs the program's logic. WeChat gives its library and the program separate
// JavaScript globals that share one heap; nested frames do the same here.
"use strict";
addEventListener("message", ({source, data: {storage, height}, ports: [port]}) => {
  if (source !== parent || !port) return;
  __bridge.connect(port);
  __bridge.resize(height);
  const {local, load, send} = __bridge;
  const store = new Map(Object.entries(storage ?? {}));
  const area = a => (a.storageId ?? 0) + ":", keys = a => [...store.keys()].filter(k => k.startsWith(area(a)));
  const save = (key, value) => { value ? store.set(key, value) : store.delete(key); send({kind: "store", key, value}); };
  local.setStorage = a => save(area(a) + a.key, {data: a.data, dataType: a.dataType});
  local.getStorage = a => { const item = store.get(area(a) + a.key); if (!item) throw Error("data not found"); return item; };
  local.removeStorage = a => save(area(a) + a.key);
  local.clearStorage = a => keys(a).forEach(k => save(k));
  local.getStorageInfo = a => ({keys: keys(a).map(k => k.slice(area(a).length)), currentSize: Math.ceil(keys(a).reduce((n, k) => n + JSON.stringify(store.get(k)).length, 0) / 1024), limitSize: 10240});

  let task = 0;
  for (const kind of ["Request", "Download", "Upload", "Socket"]) {
    local[`create${kind}Task`] = local[`create${kind}TaskAsync`] = args => {
      const id = String(++task);
      send({kind: "task", type: kind, id, args});
      return {[kind.toLowerCase() + "TaskId"]: id};
    };
    local[`operate${kind}Task`] = () => {};
  }

  // Every API is offered; the shell decides which ones do anything.
  local.getPermissionBytes = a => ({permissionBytes: a.indexes.map(() => 1)});
  local.getABTestConfig = () => ({testConfig: {}});
  self.WeixinWorker = {};

  // Inline scripts run at once and report errors with their details.
  let last = 1;
  const contexts = new Map([[1, self]]);
  const run = (id, folder, names) => { for (const name of names) load(contexts.get(id), folder + name.replace(/^\//, "")); return 1; };
  // The library removes some of these from the object, so they call each other directly.
  const allocEmpty = () => {
    const frame = document.createElement("iframe"), id = ++last;
    document.body.append(frame);
    const target = frame.contentWindow;
    Object.assign(target, {__wxConfig: self.__wxConfig, WeixinJSContext: engine, WeixinJSContextId: id});
    for (const type of ["error", "unhandledrejection"]) target.addEventListener(type, __bridge[type]);
    contexts.set(id, target);
    return id;
  };
  const alloc = () => { const id = allocEmpty(); run(id, "lib/", ["WASubContext.js"]); return id; };
  const engine = {
    async: false, mainContextId: 1, allocEmpty, alloc,
    create(names) { const id = alloc(); run(id, "app/", names); return id; },
    destroy(id) { contexts.get(id)?.frameElement.remove(); contexts.delete(id); return 1; },
    evaluateScriptFile(id, name, done) { run(id, "app/", [name]); done?.(); return 1; },
    loadJsFiles: (id, names) => run(id, "app/", JSON.parse(names)),
    loadLibFiles: (id, names) => run(id, "lib/", JSON.parse(names)),
  };
  self.WeixinJSContext = engine;
  load(self, "lib/WAServiceMainContext.js");
  send({kind: "started"});
}, {once: true});
parent.postMessage("service", "*");
