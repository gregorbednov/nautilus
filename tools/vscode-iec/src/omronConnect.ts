import { execFile } from "node:child_process";
import { promisify } from "node:util";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions } from "./cli";
import { ldGraph } from "./ldPreview";
import type { LiveValues } from "./liveValues";
import { endpointError, omronEndpointHint } from "./omronBuild";
import { omronSourceKey, type OmronWatchModel } from "./omronWatch";
import { notifyWarning } from "./testHooks";

export async function connectOmronController(values: Pick<LiveValues, "omronEndpoint" | "followOmron" | "snapshot" | "toggle">): Promise<void> {
  if (!vscode.workspace.isTrusted) {
    void notifyWarning("Omron monitoring requires a trusted workspace.");
    return;
  }
  const [source] = await vscode.window.showOpenDialog({
    title: "Choose the Omron project manifest or CXT for Live Values",
    defaultUri: vscode.workspace.workspaceFolders?.[0]?.uri,
    filters: { "Omron projects": ["yaml", "yml", "cxt", "CXT"] },
  }) ?? [];
  if (!source) return;
  try {
    let omron: OmronWatchModel | undefined;
    let sourceKey: string | undefined;
    if (/\.cxt$/i.test(source.path)) {
      const bytes = await vscode.workspace.fs.readFile(source);
      const { model, error } = await ldGraph(bytes, source.path);
      if (error) throw new Error(error);
      omron = (model as { omron?: OmronWatchModel } | undefined)?.omron;
      sourceKey = omronSourceKey(source, bytes);
    } else {
      const { stdout } = await promisify(execFile)(cliCommand(), ["omron", "watch-bindings", source.fsPath], cliExecOptions());
      omron = JSON.parse(stdout) as OmronWatchModel;
    }
    if (!omron?.bindings.length || !omron.rows?.length || omron.error) {
      throw new Error(omron?.error ?? "The selected project has no readable Omron bindings.");
    }
    const endpoint = (await vscode.window.showInputBox({
      title: "Omron CJ1 Live Values",
      prompt: `Read-only FINS/TCP IP address and port. ${omronEndpointHint}`,
      placeHolder: "192.0.2.10:9600",
      value: sourceKey ? values.omronEndpoint : omron.endpoint,
      validateInput: endpointError,
    }))?.trim();
    if (!endpoint || endpointError(endpoint)) return;
    if (sourceKey) {
      values.followOmron(endpoint, omron, sourceKey);
    } else {
      const root = vscode.Uri.joinPath(source, "..");
      const taskURI = (file: string) => vscode.Uri.joinPath(root, ...file.split("/")).toString();
      const programs = new Set((omron.programs ?? []).map(taskURI));
      const rows = omron.rows.map(row => row.program ? { ...row, program: taskURI(row.program) } : row);
      values.followOmron(endpoint, { ...omron, rows }, undefined, programs);
    }
    if (!values.snapshot().enabled) values.toggle();
    await vscode.commands.executeCommand("nautilusLiveValues.focus");
  } catch (error) {
    const failure = error as { stderr?: string; message?: string };
    void notifyWarning(failure.stderr?.trim() || failure.message || String(error));
  }
}
