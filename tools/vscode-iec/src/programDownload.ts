import { execFile } from "node:child_process";
import * as path from "node:path";
import { promisify } from "node:util";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions, cliMissingMessage, isMissing } from "./cli";
import { editorResourceUri } from "./diagramCommands";
import { notifyError } from "./testHooks";

export async function downloadProgramToController(
  downloadRuntime: (resource?: vscode.Uri) => Promise<void>,
  arg?: unknown,
): Promise<void> {
  let resource = editorResourceUri(arg);
  if (!resource || resource.scheme !== "file") {
    const folders = vscode.workspace.workspaceFolders ?? [];
    if (folders.length > 1) {
      const picked = await vscode.window.showWorkspaceFolderPick({ placeHolder: "Choose the project to download" });
      if (!picked) return;
      resource = picked.uri;
    } else {
      resource = folders[0]?.uri;
    }
  }
  if (resource?.scheme !== "file") {
    await downloadRuntime();
    return;
  }

  const cli = cliCommand();
  let directory: string | undefined;
  try {
    // Save a draft routing change before choosing any write backend.
    const manifest = vscode.workspace.textDocuments.filter(doc => {
      if (!doc.isDirty || doc.uri.scheme !== "file" || path.basename(doc.uri.fsPath) !== "nautilus.yaml") return false;
      const relative = path.relative(path.dirname(doc.uri.fsPath), resource.fsPath);
      return !path.isAbsolute(relative) && !relative.split(path.sep).includes("..");
    }).sort((a, b) => b.uri.fsPath.length - a.uri.fsPath.length)[0];
    if (manifest && !await manifest.save()) throw new Error(`Could not save ${manifest.fileName}`);
    const { stdout } = await promisify(execFile)(cli, ["omron", "resolve-project", resource.fsPath], cliExecOptions());
    const result = JSON.parse(stdout);
    if (result.directory !== undefined && (typeof result.directory !== "string" || !result.directory)) {
      throw new Error("Invalid project resolution from naut.");
    }
    directory = result.directory;
  } catch (err) {
    const failure = err as { stderr?: string; message?: string };
    void notifyError(isMissing(err) ? cliMissingMessage(cli) : failure.stderr?.trim() || failure.message || String(err));
    return;
  }

  if (directory) {
    await vscode.commands.executeCommand("nautilus.omron.downloadProject", vscode.Uri.file(directory));
  } else {
    await downloadRuntime(resource);
  }
}
