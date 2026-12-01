import { expect, test } from "vitest";
import { frameData, frameMessage, frameUpdate, validFieldValue } from "./pluginUI";
import type { NodeData } from "../graph";

test("frame messages require the protocol, kind and typed bounded fields", () => {
  for (const raw of [null, [], {}, {agenttree: 2, type: "ready"}, {agenttree: 1, type: "unknown"}, {agenttree: 1, type: "resize", width: NaN, height: 120}, {agenttree: 1, type: "call", name: "../other", requestId: "r", args: {}}, {agenttree: 1, type: "call", name: "echo", requestId: 42, args: {}}, {agenttree: 1, type: "call", name: "echo", requestId: "r", args: "a".repeat(65536)}, {agenttree: 1, type: "setField", name: "x"}]) expect(frameMessage(raw)).toBeNull();
  expect(frameMessage({agenttree: 1, type: "ready"})).toEqual({agenttree: 1, type: "ready"});
  expect(frameMessage({agenttree: 1, type: "call", name: "echo", requestId: "r", args: {a: 1}})?.type).toBe("call");
  const cyclic: unknown[] = []; cyclic.push(cyclic);
  expect(frameMessage({agenttree: 1, type: "call", name: "echo", requestId: "r", args: cyclic})).toBeNull();
});

test("field values follow store widget types and UTF-8 byte limits", () => {
  for (const [widget, value, valid] of [["text", "a".repeat(4096), true], ["text", "問".repeat(1366), false], ["toggle", true, true], ["toggle", "true", false], ["number", 3, true], ["number", Infinity, false], ["number", "3", false], ["text", {}, false], ["text", null, true]] as const) expect(validFieldValue({name:"x", widget}, value)).toBe(valid);
});

test("init/update exposes only this node's declared public fields and no secret defaults", () => {
  const data = {
    node: {id:"one", type:"hello-ui.hello", title:"Hello", fields:{greeting:"hello", password:"stored-secret", unknown:"hidden"}, inputs:{}, position:{x:0,y:0}},
    type: {name:"hello-ui.hello", title:"Hello", fields:[{name:"greeting",widget:"text"},{name:"password",widget:"text",secret:true,default:"default-secret",options:["secret-option"]}]},
    machine: {id:"machine", token:"do-not-send"}, offline:false, state:{outputs:{},status:{state:"ok"}},
  } as unknown as NodeData;
  const payload = frameData(data, "dark");
  expect(payload.node.fields).toEqual({greeting:"hello"});
  expect(payload.nodeType?.fields?.[1]).toEqual({name:"password",widget:"text",secret:true});
  expect(JSON.stringify(payload)).not.toMatch(/stored-secret|default-secret|secret-option|do-not-send|hidden/);
  expect(payload).toMatchObject({theme:"dark",offline:false,state:data.state});
});

test("frame updates are skipped when re-rendered data serializes the same", () => {
  const make = (greeting: string) => ({
    node: {id:"one", type:"hello-ui.hello", title:"Hello", fields:{greeting}, inputs:{}, position:{x:0,y:0}},
    type: {name:"hello-ui.hello", title:"Hello", fields:[{name:"greeting",widget:"text"}]},
    machine: {id:"machine"}, offline:false, state:{outputs:{},status:{state:"ok"}},
  } as unknown as NodeData);
  const first = frameUpdate(undefined, make("hello"), "dark");
  expect(first).not.toBeNull();
  expect(frameUpdate(first!.serialized, make("hello"), "dark")).toBeNull();
  expect(frameUpdate(first!.serialized, make("changed"), "dark")?.payload.node.fields).toEqual({greeting:"changed"});
  expect(frameUpdate(first!.serialized, make("hello"), "light")).not.toBeNull();
});
