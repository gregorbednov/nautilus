import * as assert from "node:assert/strict";
import Module from "node:module";
import { test } from "node:test";
import type * as vscode from "vscode";

const file = (fsPath: string) => ({ scheme: "file", fsPath } as vscode.Uri);
const parent = file("/workspace");
const root = file("/workspace/sample");
const cxtRoot = file("/workspace/legacy");
const ld = file("/workspace/sample/main.ld");
const cxt = file("/workspace/legacy/program.cxt");
const st = file("/workspace/runtime/main.st");
const manifest = file("/workspace/sample/nautilus.yaml");
const calls: unknown[][] = [];
let active: vscode.Uri | undefined;
let workspaceFolders = [parent];
let picked: vscode.Uri | undefined;
let resolved: string | undefined;
let failure: string | undefined;
let saveSucceeds = true;
let dirty = false;

const loader = Module as unknown as { _load: (...args: unknown[]) => unknown };
const original = loader._load;
const modules: Record<string, unknown> = {
  vscode: {
    Uri: { file },
    workspace: {
      get workspaceFolders() { return workspaceFolders.map(uri => ({ uri })); },
      get textDocuments() {
        return [{ uri: manifest, fileName: manifest.fsPath, isDirty: dirty,
          save: async () => { calls.push(["save", manifest]); return saveSucceeds; } }];
      },
    },
    window: {
      showWorkspaceFolderPick: async () => { calls.push(["pick"]); return picked && { uri: picked }; },
    },
    commands: { executeCommand: async (...args: unknown[]) => { calls.push(args); } },
  },
  "./cli": { cliCommand: () => "naut", cliExecOptions: () => ({}), isMissing: () => false },
  "./diagramCommands": { editorResourceUri: (arg?: vscode.Uri) => arg ?? active },
  "./testHooks": { notifyError: (message: string) => calls.push(["error", message]) },
  "node:child_process": {
    execFile: (_cli: string, args: string[], _options: unknown,
      done: (err: unknown, value?: { stdout: string }) => void) => {
      calls.push(args);
      if (failure) done({ stderr: failure });
      else done(null, { stdout: JSON.stringify({ directory: resolved }) });
    },
  },
};
loader._load = function (this: unknown, ...args: unknown[]) {
  return modules[String(args[0])] ?? original.apply(this, args);
};
const { downloadProgramToController } = require("./programDownload") as typeof import("./programDownload");
loader._load = original;

const runtime = async (resource?: vscode.Uri) => { calls.push(["runtime", resource]); };
const lookup = (resource: vscode.Uri) => ["omron", "resolve-project", resource.fsPath];

test("common Download uses the active project and preserves the runtime path", async () => {
  active = ld;
  resolved = root.fsPath;
  await downloadProgramToController(runtime);
  assert.deepEqual(calls.splice(0), [lookup(ld), ["nautilus.omron.downloadProject", root]]);

  resolved = cxtRoot.fsPath;
  await downloadProgramToController(runtime, cxt);
  assert.deepEqual(calls.splice(0), [lookup(cxt), ["nautilus.omron.downloadProject", cxtRoot]]);

  active = st;
  resolved = undefined;
  await downloadProgramToController(runtime);
  assert.deepEqual(calls.splice(0), [lookup(st), ["runtime", st]]);
});

test("common Download resolves the chosen folder and stops on cancellation or a routing error", async () => {
  active = undefined;
  workspaceFolders = [parent, root];
  picked = undefined;
  await downloadProgramToController(runtime);
  assert.deepEqual(calls.splice(0), [["pick"]]);

  picked = root;
  resolved = root.fsPath;
  await downloadProgramToController(runtime);
  assert.deepEqual(calls.splice(0), [["pick"], lookup(root), ["nautilus.omron.downloadProject", root]]);

  failure = "target.omron.model is invalid";
  await downloadProgramToController(runtime, ld);
  assert.deepEqual(calls.splice(0), [lookup(ld), ["error", failure]]);
  failure = undefined;
});

test("common Download saves a pending manifest change before choosing a backend", async () => {
  dirty = true;
  resolved = root.fsPath;
  await downloadProgramToController(runtime, ld);
  assert.deepEqual(calls.splice(0), [["save", manifest], lookup(ld), ["nautilus.omron.downloadProject", root]]);

  saveSucceeds = false;
  await downloadProgramToController(runtime, ld);
  assert.deepEqual(calls.splice(0), [["save", manifest], ["error", `Could not save ${manifest.fsPath}`]]);
});
