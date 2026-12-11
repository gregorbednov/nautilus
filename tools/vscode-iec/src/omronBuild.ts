import { execFile } from "node:child_process";
import * as fs from "node:fs/promises";
import { isIP } from "node:net";
import * as os from "node:os";
import * as path from "node:path";
import { promisify } from "node:util";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions } from "./cli";
import { errorAwareChannel, showError } from "./errorPopup";

// This module is also loaded by the web extension. Only native commands
// use the Node process runner, so wait until one of them is invoked.
function execCLI(file: string, args: string[], options: ReturnType<typeof cliExecOptions>) {
  return promisify(execFile)(file, args, options);
}

async function saveProjectInputs(root: vscode.Uri, names: string[]): Promise<void> {
  for (const doc of vscode.workspace.textDocuments) {
    if (!doc.isDirty || doc.uri.scheme !== root.scheme || doc.uri.authority !== root.authority) continue;
    if (names.some(name => path.relative(path.join(root.fsPath, name), doc.uri.fsPath) === "") && !await doc.save()) {
      throw new Error(`Could not save ${doc.fileName}`);
    }
  }
}

async function readProjectJSON(root: vscode.Uri, name: string) {
  const bytes = await vscode.workspace.fs.readFile(vscode.Uri.joinPath(root, name));
  return parseProjectJSON(name, bytes);
}

function parseProjectJSON(name: string, bytes: Uint8Array) {
  try {
    return JSON.parse(Buffer.from(bytes).toString("utf8"));
  } catch (err) {
    throw new Error(`${name}: ${err instanceof Error ? err.message : String(err)}`);
  }
}

function pickCJ1Folder() {
  const roots = vscode.workspace.workspaceFolders ?? [];
  return roots.length === 1 ? roots[0] : vscode.window.showWorkspaceFolderPick({ placeHolder: "Choose the Omron CJ1 project folder" });
}

const programOnly = "Download and leave in PROGRAM";
const testRun = "Test RUN and restore original";
const cpuModes = { PROGRAM: 0, MONITOR: 2, RUN: 4 } as const;
type CJ1Mode = keyof typeof cpuModes;
const modeChoices: CJ1Mode[] = ["PROGRAM", "MONITOR", "RUN"];

function modeName(code: number): CJ1Mode | undefined {
  return modeChoices.find(mode => cpuModes[mode] === code);
}

const modelNames: Readonly<Record<string, string>> = {
  "CJ1M CPU21": "CJ1M_CPU21",
  "CJ1H-H CPU65": "CJ1H_CPU65H",
};

export function endpointError(input: string): string | undefined {
  const match = /^(\[[^\]]+\]|[^:]+):(\d+)$/.exec(input.trim());
  if (match && isIP(match[1].replace(/^\[|\]$/g, "")) === (match[1].startsWith("[") ? 6 : 4) &&
      Number(match[2]) >= 1 && Number(match[2]) <= 65535) return;
  return "Enter an IPv4 address or bracketed IPv6 address and a port (e.g. 192.0.2.10:9600).";
}

export const omronEndpointHint = "For IEC projects, set target.omron.endpoint in nautilus.yaml to prefill this field.";

interface CJ1Status {
  cpu: { model: string; version: string; raw: string };
  status: { mode: number; status: number; fatal: number; nonFatal: number; raw: string };
}

interface CJ1DownloadReport {
  session: {
    state: string;
    finished: boolean;
    observedExecutionMode?: number;
    candidate: { readback?: { exact: boolean } };
  };
  taskFlags?: string;
  originalVerified?: boolean;
}

interface DownloadPrompts {
  showQuickPick(items: readonly string[], options: vscode.QuickPickOptions): Thenable<string | undefined>;
  showInputBox(options: vscode.InputBoxOptions): Thenable<string | undefined>;
  showOpenDialog(options: vscode.OpenDialogOptions): Thenable<vscode.Uri[] | undefined>;
  showWarningMessage(message: string, options: vscode.MessageOptions, button: string): Thenable<string | undefined>;
}

async function pickUM(prompts: DownloadPrompts, title: string) {
  const files = await prompts.showOpenDialog({ title, filters: { "User memory image": ["um", "bin", "n1"] } });
  return files?.[0];
}

type CJ1DownloadCandidate = {
  model: string;
  imageSHA256: string;
  endpoint?: string;
} | {
  model: string;
  legacy: { manifestBytes: Uint8Array; source: Uint8Array; settings: Uint8Array };
};

async function isOmronIECProject(root: vscode.Uri): Promise<boolean> {
  const entries = await vscode.workspace.fs.readDirectory(root);
  const hasFile = (file: string) => entries.some(([name, type]) => name === file && (type & vscode.FileType.File) !== 0);
  return !hasFile("cj1.json") && hasFile("nautilus.yaml");
}

async function saveOmronIECInputs(root: vscode.Uri): Promise<void> {
  const inputs = vscode.workspace.textDocuments.flatMap(doc => {
    if (doc.uri.scheme !== root.scheme || doc.uri.authority !== root.authority) return [];
    const relative = path.relative(root.fsPath, doc.uri.fsPath);
    return relative && !path.isAbsolute(relative) && !relative.split(path.sep).includes("..") &&
      /\.(st|ld|fbd|json|ya?ml)$/i.test(relative) ? [relative] : [];
  });
  await saveProjectInputs(root, inputs);
}

async function prepareCJ1Download(cli: string, root: vscode.Uri): Promise<CJ1DownloadCandidate> {
  if (await isOmronIECProject(root)) {
    await saveOmronIECInputs(root);
    const { stdout } = await promisify(execFile)(cli, ["omron", "prepare-download", root.fsPath], cliExecOptions({ timeoutMs: 60_000 }));
    const proof = JSON.parse(stdout);
    if (!Object.prototype.hasOwnProperty.call(modelNames, proof.model) ||
        typeof proof.imageSHA256 !== "string" || !/^[a-f0-9]{64}$/.test(proof.imageSHA256)) {
      throw new Error("Omron IEC download preparation did not return a supported CPU model and image checksum.");
    }
    return { model: proof.model, imageSHA256: proof.imageSHA256, endpoint: proof.endpoint };
  }

  const manifestURI = vscode.Uri.joinPath(root, "cj1.json");
  await saveProjectInputs(root, ["cj1.json"]);
  const manifestBytes = await vscode.workspace.fs.readFile(manifestURI);
  const manifest = parseProjectJSON("cj1.json", manifestBytes);
  if (manifest.sourceFormat !== undefined && manifest.sourceFormat !== "") {
    throw new Error("Omron download requires a CXT ladder project.");
  }
  await saveProjectInputs(root, ["program.cxt", "settings.json"]);
  const [source, settings] = await Promise.all(["program.cxt", "settings.json"].map(name =>
    vscode.workspace.fs.readFile(vscode.Uri.joinPath(root, name))));
  if (!Object.prototype.hasOwnProperty.call(modelNames, manifest.model)) throw new Error("Choose a supported CJ1 model in cj1.json.");
  return { model: manifest.model, legacy: { manifestBytes, source, settings } };
}

export async function downloadCJ1Project(root: Pick<vscode.WorkspaceFolder, "uri" | "name">, output: vscode.OutputChannel, prompts: DownloadPrompts = vscode.window): Promise<void> {
  if (!vscode.workspace.isTrusted) throw new Error("Omron downloads require a trusted workspace.");
  const cli = cliCommand();
  const candidate = await prepareCJ1Download(cli, root.uri);

  const mode = await prompts.showQuickPick([programOnly, testRun], { title: "Omron CJ1 Download" });
  if (!mode) return;
  const endpoint = (await prompts.showInputBox({
    title: "Omron CJ1 Target",
    prompt: `Direct FINS/TCP IP address and port. ${omronEndpointHint}`,
    placeHolder: "192.0.2.10:9600",
    value: "imageSHA256" in candidate ? candidate.endpoint : undefined,
    validateInput: endpointError,
  }))?.trim();
  if (!endpoint || endpointError(endpoint)) return;

  const compiled = "Compare compiled bytes";
  const saved = "Use a saved new4 resident UM";
  const referenceMode = "legacy" in candidate
    ? await prompts.showQuickPick([compiled, saved], { title: "Omron CJ1 Readback Reference" })
    : compiled;
  if (!referenceMode) return;
  const reference = referenceMode === saved ? await pickUM(prompts, "Select the verified new4 resident UM") : undefined;
  if (referenceMode === saved && !reference) return;

  let original: vscode.Uri | undefined;
  let taskCount = "0";
  if (mode === testRun) {
    original = await pickUM(prompts, "Select the exact original UM to restore");
    if (!original) return;
    const count = await prompts.showInputBox({
      title: "Omron CJ1 Task Check", prompt: "Number of active task flags to verify from TK0 (0 skips this check)",
      value: "0", validateInput: value => /^(?:[0-9]|[12][0-9]|3[0-2])$/.test(value) ? undefined : "Enter a number from 0 to 32.",
    });
    if (count === undefined) return;
    taskCount = count;
  }
  const [referenceBytes, originalBytes] = await Promise.all([
    reference && vscode.workspace.fs.readFile(reference), original && vscode.workspace.fs.readFile(original),
  ]);

  const { stdout: targetJSON } = await promisify(execFile)(cli, ["omron", "status", "-transport", "tcp", "-endpoint", endpoint], cliExecOptions());
  const target: CJ1Status = JSON.parse(targetJSON);
  if (target.cpu?.model !== modelNames[candidate.model] || !target.cpu.raw || !target.status?.raw) {
    throw new Error(`CPU at ${endpoint} reports ${target.cpu?.model ?? "unknown"}; project targets ${candidate.model}.`);
  }
  const state = target.status;
  if (state.mode !== 0 || (state.status & 1) !== 0 || state.fatal !== 0 || state.nonFatal !== 0) {
    throw new Error(`PLC at ${endpoint} must be in clean PROGRAM before downloading.`);
  }

  const action = mode === testRun ? "Run Test and Restore" : "Download to PLC";
  const version = target.cpu.version?.split("\0").filter(Boolean).join(" / ");
  const detail = [
    `Project: ${root.name}`,
    ...("imageSHA256" in candidate ? [`Image SHA-256: ${candidate.imageSHA256}`] : []),
    `Controller: ${target.cpu.model}${version ? " (" + version + ")" : ""} at ${endpoint}`,
    mode === testRun
      ? `This replaces the PLC program, starts RUN and restores ${original!.fsPath} in PROGRAM. Confirm the bench is isolated before starting.`
      : "This replaces the PLC program and leaves the controller in PROGRAM.",
  ].join("\n");
  if (await prompts.showWarningMessage(`${action}?`, { modal: true, detail }, action) !== action) return;

  await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: `Omron CJ1: ${mode}`, cancellable: false }, async () => {
    const dir = path.join(root.uri.fsPath, "build");
    await fs.mkdir(dir, { recursive: true });
    const job = await fs.mkdtemp(path.join(dir, "download-"));
    output.show(true);
    output.appendLine(`${mode} at ${endpoint}\nJournal: ${path.join(job, "journal")}`);
    const targetFile = path.join(job, "target.json");
    const args = ["omron", "download", "-project", "-endpoint", endpoint, "-target", targetFile, "-journal", path.join(job, "journal"), "-execute"];
    await fs.writeFile(targetFile, targetJSON, { flag: "wx" });
    if ("legacy" in candidate) {
      const { manifestBytes, source, settings } = candidate.legacy;
      await Promise.all([
        fs.writeFile(path.join(job, "cj1.json"), manifestBytes, { flag: "wx" }),
        fs.writeFile(path.join(job, "program.cxt"), source, { flag: "wx" }),
        fs.writeFile(path.join(job, "settings.json"), settings, { flag: "wx" }),
      ]);
    } else {
      // The CLI recompiles locally and rejects a changed image before dialing.
      args.push("-expected-image-sha256", candidate.imageSHA256);
    }
    if (referenceBytes) {
      const file = path.join(job, "resident-reference.um");
      await fs.writeFile(file, referenceBytes, { flag: "wx" });
      args.push("-resident-reference", file);
    }
    if (originalBytes) {
      const file = path.join(job, "expected-original.um");
      await fs.writeFile(file, originalBytes, { flag: "wx" });
      args.push("-run", "-check-task-flags", taskCount, "-return-original", "-expected-original", file);
    }
    args.push("legacy" in candidate ? job : root.uri.fsPath);

    let stdout: string;
    try {
      // The CLI bounds network exchanges and owns trial recovery. A VS Code
      // process timeout could interrupt a restore in progress.
      ({ stdout } = await promisify(execFile)(cli, args, cliExecOptions({ timeoutMs: 0 })));
    } catch (error) {
      const failure = error as Error & { stdout?: string; stderr?: string };
      if (failure.stdout) {
        output.appendLine(failure.stdout.trim());
        await fs.writeFile(path.join(job, "result.json"), failure.stdout, { flag: "wx" }).catch(error => {
          output.appendLine(`Could not save report: ${String(error)}`);
        });
      }
      throw new Error(failure.stderr?.trim() || failure.message);
    }
    output.appendLine(stdout.trim());
    await fs.writeFile(path.join(job, "result.json"), stdout, { flag: "wx" });
    const report: CJ1DownloadReport = JSON.parse(stdout);
    const bench = mode === testRun;
    if (!report.session?.finished || report.session.candidate?.readback?.exact !== true ||
        (bench
          ? !report.originalVerified || report.session.observedExecutionMode !== 4 ||
            (Number(taskCount) > 0 && report.taskFlags !== "01".repeat(Number(taskCount)))
          : report.session.state !== "candidate-matched")) {
      throw new Error("Omron download did not report the requested verified outcome. See the journal.");
    }
    const tasks = Number(taskCount) > 0 ? `, verified TK0–TK${Number(taskCount) - 1}` : "";
    const message = bench ? `RUN verified${tasks}. Original restored in PROGRAM.` : "Download verified. PLC is in PROGRAM.";
    output.appendLine(message);
    void vscode.window.showInformationMessage(message);
  });
}

interface CJ1ModeChange {
  before: CJ1Status;
  after: CJ1Status;
  changed: boolean;
}

interface ModePrompts {
  showInputBox: DownloadPrompts["showInputBox"];
  showQuickPick(items: readonly CJ1Mode[], options: vscode.QuickPickOptions): Thenable<CJ1Mode | undefined>;
  showWarningMessage: DownloadPrompts["showWarningMessage"];
}

export async function setCJ1Mode(output: vscode.OutputChannel, currentEndpoint?: string, prompts: ModePrompts = vscode.window): Promise<void> {
  if (!vscode.workspace.isTrusted) throw new Error("Omron mode changes require a trusted workspace.");
  const endpoint = (await prompts.showInputBox({
    title: "Omron CJ1 Target", prompt: "Direct FINS/TCP IP address and port",
    value: currentEndpoint, validateInput: endpointError,
  }))?.trim();
  if (!endpoint || endpointError(endpoint)) return;

  const cli = cliCommand();
  const { stdout: snapshot } = await promisify(execFile)(cli, ["omron", "status", "-transport", "tcp", "-endpoint", endpoint], cliExecOptions());
  const target: CJ1Status = JSON.parse(snapshot);
  const current = modeName(target.status?.mode);
  if (!Object.values(modelNames).includes(target.cpu?.model) || !target.cpu.raw || !target.status?.raw || !current) {
    throw new Error("The endpoint must report a supported CJ1 CPU and a known operating mode.");
  }
  if (target.status.fatal !== 0 || target.status.nonFatal !== 0 ||
      ((target.status.status & 1) !== 0) !== (current !== "PROGRAM")) {
    throw new Error("The controller reported a CPU error or an inconsistent operating mode. Read CPU Status for details.");
  }
  const mode = await prompts.showQuickPick(modeChoices.filter(choice => choice !== current), {
    title: `Omron CJ1 CPU Mode (currently ${current})`,
    placeHolder: "PROGRAM stops execution. MONITOR and RUN execute the resident program.",
  });
  if (!mode) return;

  const action = `Switch to ${mode}`;
  const effect = mode === "PROGRAM" ? "This stops execution of the resident program." :
    "The resident program executes in this mode and can operate outputs.";
  const detail = `${target.cpu.model} at ${endpoint}: ${current} → ${mode}
${effect}`;
  if (await prompts.showWarningMessage(`${action}?`, { modal: true, detail }, action) !== action) return;

  await vscode.window.withProgress({
    location: vscode.ProgressLocation.Notification, title: `Omron CJ1: ${action}`, cancellable: false,
  }, async () => {
    const dir = await fs.mkdtemp(path.join(os.tmpdir(), "naut-cj1-mode-"));
    try {
      const targetFile = path.join(dir, "target.json");
      await fs.writeFile(targetFile, snapshot, { flag: "wx", mode: 0o600 });
      output.show(true);
      output.appendLine(`${target.cpu.model} at ${endpoint}: ${current} → ${mode}`);
      const { stdout } = await promisify(execFile)(cli, ["omron", "set-mode", "-endpoint", endpoint, "-target", targetFile, "-execute", mode], cliExecOptions());
      const report: CJ1ModeChange = JSON.parse(stdout);
      if (report.before?.status?.mode !== cpuModes[current] || report.after?.status?.mode !== cpuModes[mode] || report.changed !== true) {
        throw new Error("The CLI did not confirm the requested CPU mode. Read CPU Status before trying again.");
      }
      const message = `Omron CJ1 at ${endpoint} is in ${mode}.`;
      output.appendLine(message);
      void vscode.window.showInformationMessage(message);
    } finally {
      await fs.rm(dir, { recursive: true, force: true }).catch(error => output.appendLine(String(error)));
    }
  });
}

function reportCJ1Error(output: vscode.OutputChannel, error: unknown): void {
  const failure = error as { stderr?: string } | undefined;
  const message = failure?.stderr?.trim() || (error instanceof Error ? error.message : String(error));
  output.show(true);
  output.appendLine(message);
  void showError(message);
}

async function saveLegacyCJ1BuildInputs(root: vscode.Uri): Promise<void> {
  await saveProjectInputs(root, ["cj1.json"]);
  const manifest = await readProjectJSON(root, "cj1.json");
  if (manifest.sourceFormat === "st-il") {
    await saveProjectInputs(root, ["program.json", "settings.json"]);
    const program = await readProjectJSON(root, "program.json");
    const names: string[] = [];
    for (const def of program.definitions ?? []) {
      if (typeof def?.name !== "string" || !/^[A-Za-z][A-Za-z0-9_]{0,63}$/.test(def.name)) {
        throw new Error("program.json contains an invalid ST definition name");
      }
      names.push(def.name + ".st");
    }
    await saveProjectInputs(root, names);
  } else if (manifest.sourceFormat === undefined) {
    await saveProjectInputs(root, ["program.cxt", "settings.json"]);
  }
}

export function registerCJ1Build(currentEndpoint: () => string | undefined): vscode.Disposable {
  const output = errorAwareChannel("Nautilus CJ1");
  const command = vscode.commands.registerCommand("nautilus.omron.buildProject", async () => {
    const root = await pickCJ1Folder();
    if (!root) return;
    output.show(true);
    try {
      if (await isOmronIECProject(root.uri)) {
        await saveOmronIECInputs(root.uri);
      } else {
        await saveLegacyCJ1BuildInputs(root.uri);
      }
      const {stdout} = await execCLI(cliCommand(), ["omron", "build-project", root.uri.fsPath], cliExecOptions({timeoutMs: 60_000}));
      output.appendLine(stdout.trim());
      const report = JSON.parse(stdout);
      void vscode.window.showInformationMessage(`Built ${report.model}: ${report.output}`);
    } catch (error) {
      reportCJ1Error(output, error);
    }
  });
  let changingController = false;
  const controllerCommand = async (run: () => Promise<void>) => {
    if (changingController) {
      void vscode.window.showWarningMessage("An Omron download or mode change is already in progress.");
      return;
    }
    changingController = true;
    try {
      await run();
    } catch (error) {
      reportCJ1Error(output, error);
    } finally {
      changingController = false;
    }
  };
  // Keep the old command ID for keybindings and automation.
  const download = vscode.commands.registerCommand("nautilus.omron.downloadProject", (projectDir?: vscode.Uri) => controllerCommand(async () => {
    const root = projectDir instanceof vscode.Uri
      ? { uri: projectDir, name: path.basename(projectDir.fsPath) }
      : await pickCJ1Folder();
    if (root) await downloadCJ1Project(root, output);
  }));
  const mode = vscode.commands.registerCommand("nautilus.omron.setMode", () =>
    controllerCommand(() => setCJ1Mode(output, currentEndpoint())));

  const status = vscode.commands.registerCommand("nautilus.omron.readStatus", async () => {
    const endpoint = (await vscode.window.showInputBox({prompt: "CJ1 FINS/TCP endpoint (host:port)", value: currentEndpoint()}))?.trim();
    if (!endpoint) return;
    output.show(true);
    try {
      const {stdout} = await execCLI(cliCommand(), ["omron", "status", "-diagnostic", "-transport", "tcp", "-endpoint", endpoint], cliExecOptions());
      const report = JSON.parse(stdout);
      const mode = modeName(report.status.mode) ?? `Unknown mode ${report.status.mode}`;
      const hex = (value: number) => value.toString(16).toUpperCase().padStart(4, "0");
      output.appendLine(`${endpoint}  ${mode}  Executing: ${report.executing}  Fatal: ${hex(report.status.fatal)}  Nonfatal: ${hex(report.status.nonFatal)}  CPU error: ${hex(report.errorCode)}`);
    } catch (error) {
      reportCJ1Error(output, error);
    }
  });
  return vscode.Disposable.from(command, download, status, mode, output);
}
