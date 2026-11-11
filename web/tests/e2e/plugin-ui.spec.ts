import { expect, test, type Page, type Frame } from "@playwright/test";
import { readFileSync } from "node:fs";

const sample = readFileSync(new URL("../../../examples/plugins/hello-ui/ui/index.html", import.meta.url), "utf8");
const serverSource = readFileSync(new URL("../../../internal/server/plugin_ui.go", import.meta.url), "utf8");
const csp = serverSource.match(/const pluginUICSP = "([^"]+)"/)![1];
const uiPath = "/api/v1/m/self/plugins/hello-ui/ui/index.html";
const node = { id: "hello", type: "hello-ui.hello", title: "Hello UI", fields: { greeting: "Hello", password: "stored-secret", extra: "undeclared-secret" }, inputs: {}, position: { x: 300, y: 0 } };
const nodeType = {
  name: "hello-ui.hello", title: "Hello UI", plugin: "hello-ui", face: "plugin-ui", inputs: [], outputs: [{name: "status", type: "status"}],
  fields: [{ name: "greeting", widget: "text", default: "Hello" }, { name: "password", widget: "text", secret: true, default: "default-secret", options: ["secret-option"] }, { name: "enabled", widget: "toggle" }, { name: "count", widget: "number" }],
};
const machine = { id: "self", name: "host", dnsName: "host.example", os: "windows", state: "online", self: true, version: "test", protocol: 2 };

async function open(page: Page) {
  // shortcut: API/SSE are mocked here, add daemon-backed browser coverage when peer test infrastructure exists.
  await page.route("**/plugins/hello-ui/ui/index.html", (route) => route.fulfill({
    contentType: "text/html", headers: { "Content-Security-Policy": csp, "X-Content-Type-Options": "nosniff", "Cross-Origin-Resource-Policy": "same-origin" },
    body: sample + `<script>window.received=[];addEventListener('message',e=>{if(e.source===parent)received.push(e.data)})</script>`,
  }));
  await page.addInitScript((events) => {
    if (window !== window.top) return;
    const w = window as unknown as Record<string, unknown>;
    w.readyCount = 0;
    addEventListener("message", (e) => { if (e.data?.agenttree === 1 && e.data.type === "ready") w.readyCount = Number(w.readyCount) + 1; });
    class Source {
      onopen: (() => void) | null = null;
      listeners: Record<string, ((event: { data: string }) => void)[]> = {};
      constructor() { setTimeout(() => { this.onopen?.(); for (const e of events) this.emit(e); }, 0); w.emit = (e: {type:string}) => this.emit(e); }
      addEventListener(type: string, fn: (event: { data: string }) => void) { (this.listeners[type] ??= []).push(fn); }
      emit(e: {type:string}) { for (const fn of this.listeners[e.type] ?? []) fn({data: JSON.stringify(e)}); }
      close() {}
    }
    w.EventSource = Source;
  }, [
    {type: "machines", data: [machine]},
    {type: "snapshot", machine: "self", data: {nodes: [node], types: [nodeType], states: {hello: {outputs: {}, status: {state: "ok"}}}}},
  ]);
  await page.goto("/");
  await expect(page.frameLocator(".plugin-frame").getByRole("textbox")).toHaveValue("Hello");
  return page.frames().find((f) => f.url().endsWith(uiPath))!;
}

async function send(frame: Frame, message: Record<string, unknown>) {
  await frame.evaluate((m) => parent.postMessage({agenttree: 1, ...m}, "*"), message);
}

async function emit(page: Page, event: unknown) {
  await page.evaluate((e) => (window as unknown as {emit: (e: unknown) => void}).emit(e), event);
}

test("sample renders, sends exactly one field PATCH, and call success/error round-trips", async ({page}) => {
  const patches: unknown[] = [];
  const calls: unknown[] = [];
  await page.route("**/nodes/hello", (route) => {
    patches.push(route.request().postDataJSON());
    return route.fulfill({json: {...node, fields: {greeting: "Hi"}}});
  });
  await page.route("**/nodes/hello/call/echo", (route) => {
    calls.push(route.request().postDataJSON());
    return route.fulfill({json: {greeting: "Hi"}});
  });
  await page.route("**/nodes/hello/call/fail", (route) => route.fulfill({status: 502, json: {error:{message:"Action failed"}}}));
  const frame = await open(page);
  const ui = page.frameLocator(".plugin-frame");
  await ui.getByRole("textbox").fill("Hi");
  await ui.getByRole("button", {name: "Save", exact:true}).click();
  await expect.poll(() => patches).toEqual([{fields:{greeting:"Hi"}}]);
  await ui.getByRole("button", {name: "Echo", exact:true}).click();
  await expect(ui.locator("output")).toHaveText('{"greeting":"Hi"}');
  expect(calls).toEqual([{greeting:"Hi"}]);
  await send(frame, {type:"call",requestId:"failure",name:"fail",args:{}});
  await expect(ui.locator("output")).toHaveText("Action failed");
});

test("init/update omits secrets and updates node, nodeType, state, offline and theme", async ({page}) => {
  const frame = await open(page);
  const received = () => frame.evaluate(() => (window as unknown as {received: unknown[]}).received);
  await expect.poll(async () => (await received()).length).toBeGreaterThan(0);
  const initial = await received();
  expect(initial).toContainEqual(expect.objectContaining({agenttree:1,type:"init",nodeType:expect.objectContaining({name:"hello-ui.hello"}),offline:false}));
  expect(JSON.stringify(initial)).not.toMatch(/stored-secret|default-secret|secret-option|undeclared-secret|agenttree_token/);
  await emit(page, {type:"node",machine:"self",data:{node:{...node,title:"Updated",fields:{greeting:"Updated"}}}});
  await expect(page.frameLocator(".plugin-frame").getByRole("textbox")).toHaveValue("Updated");
  await emit(page, {type:"types",machine:"self",data:{types:[{...nodeType,title:"New type title"}]}});
  await emit(page, {type:"state",machine:"self",data:{id:"hello",state:{outputs:{status:{type:"status",value:{value:42}}},status:{state:"ok",message:"Working"}}}});
  await expect.poll(async () => (await received()).at(-1)).toMatchObject({type:"update",state:{status:{message:"Working"}}});
  await page.emulateMedia({colorScheme:"dark"});
  await emit(page, {type:"machines",data:[{...machine,state:"offline"}]});
  await expect.poll(async () => (await received()).at(-1)).toMatchObject({type:"update",node:{title:"Updated"},nodeType:{title:"New type title"},offline:true,theme:"dark"});
});

test("foreign window messages and malformed fields/calls are ignored; offline blocks writes", async ({page}) => {
  const writes: string[] = [];
  page.on("request", (r) => { if (r.method() !== "GET") writes.push(r.url()); });
  const frame = await open(page);
  await page.evaluate(() => {
    window.postMessage({agenttree:1,type:"setField",name:"greeting",value:"foreign"}, "*");
    const other = document.createElement("iframe");
    other.srcdoc = `<script>parent.postMessage({agenttree:1,type:'call',requestId:'foreign',name:'echo',args:{}},'*')</script>`;
    document.body.appendChild(other);
  });
  for (const m of [
    {type:"setField",name:"missing",value:"x"}, {type:"setField",name:"enabled",value:"true"}, {type:"setField",name:"count",value:"1"},
    {type:"setField",name:"greeting",value:"問".repeat(1366)}, {type:"call",requestId:"x",name:"../escape",args:{}}, {type:"call",requestId:42,name:"echo",args:{}},
  ]) await send(frame, m);
  await emit(page, {type:"machines",data:[{...machine,state:"offline"}]});
  await expect(page.frameLocator(".plugin-frame").getByRole("textbox")).toBeDisabled();
  await send(frame, {type:"setField",name:"greeting",value:"offline"});
  await send(frame, {type:"call",requestId:"offline",name:"echo",args:{}});
  await page.waitForTimeout(100);
  expect(writes).toEqual([]);
});

test("resize clamps dimensions and rejects nonnumeric messages", async ({page}) => {
  const frame = await open(page);
  const iframe = page.locator(".plugin-frame");
  await expect(iframe).toHaveCSS("width", "240px");
  await send(frame, {type:"resize",width:900,height:50});
  await expect(iframe).toHaveCSS("width", "800px");
  await expect(iframe).toHaveCSS("height", "120px");
  await send(frame, {type:"resize",width:"400",height:NaN});
  await expect(iframe).toHaveCSS("width", "800px");
  await send(frame, {type:"resize",width:240,height:180});
  await expect(iframe).toHaveCSS("height", "180px");
});

test("bounded calls return busy errors, deduplicate pending IDs and survive state updates", async ({page}) => {
  let callCount = 0;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  await page.route("**/nodes/hello/call/echo", async (route) => {
    callCount++;
    await gate;
    await route.fulfill({json:{echo:true}});
  });
  const frame = await open(page);
  const results = () => frame.evaluate(() => (window as unknown as {received: {type:string;requestId:string;ok:boolean}[]}).received.filter((m) => m.type === "result"));
  for (let i=0;i<16;i++) await send(frame, {type:"call",requestId:String(i),name:"echo",args:{}});
  await expect.poll(() => callCount).toBe(16);
  await send(frame, {type:"call",requestId:"0",name:"echo",args:{}});
  await send(frame, {type:"call",requestId:"busy",name:"echo",args:{}});
  await expect.poll(results).toContainEqual(expect.objectContaining({requestId:"busy",ok:false}));
  expect(callCount).toBe(16);
  await emit(page, {type:"state",machine:"self",data:{id:"hello",state:{outputs:{},status:{state:"ok",message:"Changed during call"}}}});
  release();
  await expect.poll(async () => (await results()).filter((r) => r.ok).length).toBe(16);
  await emit(page, {type:"machines",data:[{...machine,state:"offline"}]});
  await expect(page.frameLocator(".plugin-frame").getByRole("textbox")).toBeDisabled();
  await send(frame, {type:"call",requestId:"offline",name:"echo",args:{}});
  await expect.poll(results).toContainEqual(expect.objectContaining({requestId:"offline",ok:false}));
  expect(callCount).toBe(16);
});

test("pan, zoom, selection, node drag and connection preserve the frame and suppress pointer events", async ({page}) => {
  await page.route("**/nodes/hello", (route) => route.fulfill({json:node}));
  await open(page);
  await expect.poll(() => page.evaluate(() => (window as unknown as {readyCount:number}).readyCount)).toBe(1);
  await page.locator('.react-flow__node .title').click();
  const title = (await page.locator('.react-flow__node .title').boundingBox())!;
  await page.mouse.move(title.x+10,title.y+8); await page.mouse.down();
  await page.mouse.move(title.x+60,title.y+40,{steps:8});
  await expect(page.locator(".plugin-frame")).toHaveCSS("pointer-events", "none");
  await page.mouse.up();
  await expect(page.locator(".plugin-frame")).not.toHaveCSS("pointer-events", "none");
  await page.mouse.move(1050,650); await page.mouse.down(); await page.mouse.move(1100,700,{steps:8});
  await expect(page.locator(".plugin-frame")).toHaveCSS("pointer-events", "none");
  await page.mouse.up();
  await page.getByRole("button", {name:"Zoom In",exact:true}).click();
  const port = (await page.locator('.react-flow__handle.source').boundingBox())!;
  await page.mouse.move(port.x+port.width/2,port.y+port.height/2); await page.mouse.down();
  await page.mouse.move(1000,600,{steps:8});
  await expect(page.locator(".plugin-frame")).toHaveCSS("pointer-events", "none");
  await page.mouse.up();
  await expect(page.locator(".plugin-frame")).not.toHaveCSS("pointer-events", "none");
  await expect(page.frameLocator(".plugin-frame").getByRole("textbox")).toHaveValue("Hello");
  expect(await page.evaluate(() => (window as unknown as {readyCount:number}).readyCount)).toBe(1);
});

test("sandbox blocks API fetch, parent DOM and cookie reads, also on direct navigation", async ({page, context, baseURL}) => {
  let apiReads = 0;
  await page.route("**/api/v1/machines", (route) => { apiReads++; return route.fulfill({json:["sensitive"]}); });
  await context.addCookies([{name:"agenttree_token",value:"secret-token",url:baseURL!,httpOnly:true,sameSite:"Strict"}]);
  const frame = await open(page);
  // Evaluate in the opaque frame rather than synthesizing failures in the parent.
  expect(await frame.evaluate(async () => {
    let fetchBlocked=false,parentBlocked=false,cookieBlocked=false;
    const violations: string[]=[];
    addEventListener("securitypolicyviolation", (e) => violations.push(e.effectiveDirective));
    try { await fetch("/api/v1/machines"); } catch { fetchBlocked=true; }
    try { void parent.document.body; } catch { parentBlocked=true; }
    try { void document.cookie; } catch { cookieBlocked=true; }
    await new Promise((resolve) => setTimeout(resolve,50));
    return {fetchBlocked,parentBlocked,cookieBlocked,violations};
  })).toEqual({fetchBlocked:true,parentBlocked:true,cookieBlocked:true,violations:expect.arrayContaining(["connect-src"])});
  expect(apiReads).toBe(0);
  const response = await page.goto(uiPath);
  expect(response?.headers()["content-security-policy"]).toBe(csp);
  expect(response?.headers()["x-content-type-options"]).toBe("nosniff");
  expect(response?.headers()["cross-origin-resource-policy"]).toBe("same-origin");
  expect(await page.evaluate(() => { try { void document.cookie; return false; } catch { return true; } })).toBe(true);
  expect(await page.evaluate(async () => { try { await fetch("/api/v1/machines"); return false; } catch { return true; } })).toBe(true);
  expect(apiReads).toBe(0);
});
