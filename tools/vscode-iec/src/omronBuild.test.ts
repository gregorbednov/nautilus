import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import type * as vscode from "vscode";
import Module from "node:module";
import { test } from "node:test";

const endpoint = "192.0.2.10:9600";
const snapshot = {
  cpu: { model: "CJ1M_CPU21", version: "03.00", raw: "AA==" },
  status: { mode: 4, status: 5, fatal: 0, nonFatal: 0, raw: "BA==" },
};
const targetJSON = JSON.stringify(snapshot);
const calls: string[][] = [];
const information: string[] = [];
let iecWorkspace = false;
let projectEndpoint: string | undefined;
const approvedImage = "4".repeat(64);
const workspace = {
  isTrusted: true, textDocuments: [],
  fs: {
    readDirectory: async () => [["nautilus.yaml", 1]],
  },
};
let targetFile: string | undefined;

const moduleLoader = Module as unknown as { _load: (...args: unknown[]) => unknown };
const load = moduleLoader._load;
const testModules: Record<string, unknown> = {
  vscode: {
    workspace, FileType: { File: 1 }, ProgressLocation: { Notification: 15 },
    window: {
      withProgress: (_options: unknown, run: () => Promise<void>) => run(),
      showInformationMessage: (message: string) => information.push(message),
    },
  },
  "./cli": { cliCommand: () => "naut", cliExecOptions: () => ({}) },
  "node:child_process": {
    execFile: (_cli: string, args: string[], _options: unknown, done: (err: null, value: { stdout: string }) => void) => {
      calls.push(args);
      if (args[1] === "prepare-download") {
        done(null, { stdout: JSON.stringify({ model: "CJ1M CPU21", imageSHA256: approvedImage, endpoint: projectEndpoint }) });
        return;
      }
      if (args[1] === "download") {
        done(null, { stdout: JSON.stringify({ session: { state: "candidate-matched", finished: true, candidate: { readback: { exact: true } } } }) });
        return;
      }
      if (args[1] === "status") {
        const state = iecWorkspace ? { ...snapshot, status: { ...snapshot.status, mode: 0, status: 0 } } : snapshot;
        done(null, { stdout: JSON.stringify(state) });
        return;
      }
      targetFile = args[args.indexOf("-target") + 1];
      assert.equal(fs.readFileSync(targetFile, "utf8"), targetJSON);
      const after = { ...snapshot, status: { ...snapshot.status, mode: 2 } };
      done(null, { stdout: JSON.stringify({ before: snapshot, after, changed: true }) });
    },
  },
};
moduleLoader._load = function (this: unknown, ...args: unknown[]) {
  return testModules[String(args[0])] ?? load.apply(this, args);
};
const { setCJ1Mode, downloadCJ1Project } = require("./omronBuild") as typeof import("./omronBuild");
moduleLoader._load = load;

test("CJ1 mode is sent to the CLI only after confirming the connected target", async () => {
  const output: Parameters<typeof setCJ1Mode>[0] = {
    name: "Nautilus CJ1", show() {}, hide() {}, append() {}, appendLine() {}, replace() {}, clear() {}, dispose() {},
  };
  const statusArgs = ["omron", "status", "-transport", "tcp", "-endpoint", endpoint];
  let confirm = false;
  const prompts: NonNullable<Parameters<typeof setCJ1Mode>[2]> = {
    showInputBox: async options => {
      assert.equal(options.value, endpoint);
      return endpoint;
    },
    showQuickPick: async (choices, options) => {
      assert.deepEqual(choices, ["PROGRAM", "MONITOR"]);
      assert.match(options.title ?? "", /RUN/);
      return "MONITOR";
    },
    showWarningMessage: async (_message, options, button) => {
      assert.equal(options.modal, true);
      assert.match(options.detail ?? "", /CJ1M_CPU21 at 192\.0\.2\.10:9600: RUN → MONITOR/);
      return confirm ? button : undefined;
    },
  };
  workspace.isTrusted = false;
  await assert.rejects(setCJ1Mode(output, endpoint, prompts), /trusted workspace/);
  assert.deepEqual(calls, []);

  workspace.isTrusted = true;
  await setCJ1Mode(output, endpoint, prompts);
  assert.deepEqual(calls.splice(0), [statusArgs]);
  assert.deepEqual(information, []);

  confirm = true;
  await setCJ1Mode(output, endpoint, prompts);
  assert.deepEqual(calls, [
    statusArgs,
    ["omron", "set-mode", "-endpoint", endpoint, "-target", targetFile, "-execute", "MONITOR"],
  ]);
  assert.ok(targetFile && !fs.existsSync(targetFile));
  assert.deepEqual(information, ["Omron CJ1 at 192.0.2.10:9600 is in MONITOR."]);
});

test("IEC Download approves a compiled checksum and downloads the manifest project", async () => {
  iecWorkspace = true;
  calls.length = 0;
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "naut-iec-download-test-"));
  try {
    const root = { name: "sample", index: 0, uri: { fsPath: dir, scheme: "file", authority: "" } as vscode.Uri };
    const output: Parameters<typeof downloadCJ1Project>[1] = {
      name: "Nautilus CJ1", show() {}, hide() {}, append() {}, appendLine() {}, replace() {}, clear() {}, dispose() {},
    };
    let confirm = false;
    const prompts: NonNullable<Parameters<typeof downloadCJ1Project>[2]> = {
      showQuickPick: async () => "Download and leave in PROGRAM",
      showInputBox: async options => {
        assert.match(options.prompt ?? "", /target\.omron\.endpoint/);
        assert.equal(options.value, projectEndpoint);
        return endpoint;
      },
      showOpenDialog: async () => assert.fail("IEC download uses the compiled image for verification"),
      showWarningMessage: async (_message, options, button) => {
        assert.match(options.detail ?? "", new RegExp(approvedImage));
        return confirm ? button : undefined;
      },
    };
    await downloadCJ1Project(root, output, prompts);
    const prepare = ["omron", "prepare-download", dir];
    const status = ["omron", "status", "-transport", "tcp", "-endpoint", endpoint];
    assert.deepEqual(calls.splice(0), [prepare, status]);
    assert.ok(!fs.existsSync(path.join(dir, "build")));

    confirm = true;
    projectEndpoint = "192.0.2.11:9600";
    await downloadCJ1Project(root, output, prompts);
    const [actualPrepare, actualStatus, actualDownload] = calls;
    assert.deepEqual(actualPrepare, prepare);
    assert.deepEqual(actualStatus, status);
    assert.equal(actualDownload[actualDownload.indexOf("-endpoint") + 1], endpoint);
    assert.deepEqual(actualDownload.slice(-3), ["-expected-image-sha256", approvedImage, dir]);
    const snapshotPath = actualDownload[actualDownload.indexOf("-target") + 1];
    assert.ok(fs.existsSync(snapshotPath));
    assert.ok(!fs.existsSync(path.join(path.dirname(snapshotPath), "cj1.json")));
  } finally {
    iecWorkspace = false;
    projectEndpoint = undefined;
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
