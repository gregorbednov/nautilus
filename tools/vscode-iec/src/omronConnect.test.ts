import * as assert from "node:assert/strict";
import * as path from "node:path";
import Module from "node:module";
import { test } from "node:test";

const manifest = { path: "/workspace/sample/nautilus.yaml", fsPath: "/workspace/sample/nautilus.yaml" };
const cxt = { path: "/workspace/sample/program.cxt", fsPath: "/workspace/sample/program.cxt" };
const endpoint = "192.0.2.10:9600";
const configured = "192.0.2.11:9600";
const previous = "192.0.2.12:9600";
let yamlEndpoint: string | undefined;
const programs = new Set(["file:///workspace/sample/main.ld"]);
const model = {
  rows: [{ name: "InputBit", scope: "", key: "v0" }],
  bindings: [{ name: "v0", address: "W0.00", type: "BOOL" }],
};

let picked = manifest;
const calls: unknown[][] = [];
const loader = Module as unknown as { _load: (...args: unknown[]) => unknown };
const original = loader._load;
const modules: Record<string, unknown> = {
  vscode: {
    Uri: {
      joinPath: (uri: { path: string }, ...parts: string[]) => {
        const joined = path.posix.join(uri.path, ...parts);
        return { path: joined, toString: () => "file://" + joined };
      },
    },
    workspace: {
      isTrusted: true,
      fs: { readFile: async () => Buffer.from("saved source") },
    },
    window: {
      showOpenDialog: async (options: { filters: Record<string, string[]> }) => {
        const extensions = Object.values(options.filters).flat();
        assert.ok(extensions.includes("yaml"));
        assert.ok(extensions.includes("cxt"));
        return [picked];
      },
      showInputBox: async (options: { prompt: string; value?: string }) => {
        assert.match(options.prompt, /target\.omron\.endpoint/);
        assert.equal(options.value, picked === cxt ? previous : yamlEndpoint);
        return endpoint;
      },
    },
    commands: { executeCommand: async (command: string) => calls.push([command]) },
  },
  "./cli": { cliCommand: () => "naut", cliExecOptions: () => ({}) },
  "./ldPreview": {
    ldGraph: async (_bytes: Uint8Array, path: string) => {
      calls.push(["ldGraph", path]);
      return { model: { omron: model } };
    },
  },
  "./omronBuild": { endpointError: () => undefined, omronEndpointHint: "Set target.omron.endpoint in nautilus.yaml." },
  "./omronWatch": { omronSourceKey: () => "saved CXT" },
  "./testHooks": { notifyWarning: (message: string) => assert.fail(message) },
  "node:child_process": {
    execFile: (cli: string, args: string[], _options: unknown, done: (err: null, value: { stdout: string }) => void) => {
      calls.push([cli, ...args]);
      done(null, { stdout: JSON.stringify({ ...model, endpoint: yamlEndpoint, programs: ["main.ld"] }) });
    },
  },
};
loader._load = function (this: unknown, ...args: unknown[]) {
  return modules[String(args[0])] ?? original.apply(this, args);
};
const { connectOmronController } = require("./omronConnect") as typeof import("./omronConnect");
loader._load = original;

test("Connect to Controller opens a saved IEC manifest or CXT for read-only Live Values", async () => {
  const values: Parameters<typeof connectOmronController>[0] = {
    omronEndpoint: previous,
    followOmron: (...args) => { calls.push(["followOmron", ...args]); },
    toggle: () => { calls.push(["toggle"]); },
    snapshot: () => ({ enabled: false, fresh: false, readOnly: false, tags: [], locals: [], forces: new Map() }),
  };
  await connectOmronController(values);
  assert.deepEqual(calls.splice(0), [
    ["naut", "omron", "watch-bindings", manifest.fsPath],
    ["followOmron", endpoint, { ...model, programs: ["main.ld"] }, undefined, programs],
    ["toggle"],
    ["nautilusLiveValues.focus"],
  ]);

  yamlEndpoint = configured;
  await connectOmronController(values);
  assert.deepEqual(calls.splice(0), [
    ["naut", "omron", "watch-bindings", manifest.fsPath],
    ["followOmron", endpoint, { ...model, endpoint: configured, programs: ["main.ld"] }, undefined, programs],
    ["toggle"],
    ["nautilusLiveValues.focus"],
  ]);

  picked = cxt;
  await connectOmronController(values);
  assert.deepEqual(calls.splice(0), [
    ["ldGraph", cxt.path],
    ["followOmron", endpoint, model, "saved CXT"],
    ["toggle"],
    ["nautilusLiveValues.focus"],
  ]);
});
