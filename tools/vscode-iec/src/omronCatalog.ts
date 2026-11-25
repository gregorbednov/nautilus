import { execFile } from "node:child_process";
import { promisify } from "node:util";
import * as vscode from "vscode";
import { cliCommand, cliExecOptions } from "./cli";

const execCLI = promisify(execFile);
type Instruction = {
  mnemonic: string;
  operands: string[] | null;
  context: string;
  languages: string[];
  timerCounterMode?: "bcd" | "binary";
  call?: string;
  inputs?: string[];
  aliases?: string[];
  number?: string;
};

async function catalog(dir: string): Promise<Instruction[]> {
  const { stdout } = await execCLI(cliCommand(), ["omron", "catalog", dir], cliExecOptions());
  return JSON.parse(stdout) as Instruction[];
}

export async function insertOmronMnemonic(dir: string, existing: string[], mnemonic: string, args: string[]): Promise<string> {
  const form = (await catalog(dir)).find(candidate => candidate.mnemonic === mnemonic);
  if (!form) throw new Error(`${mnemonic} is unavailable in the configured CJ1 profile.`);
  const conditions = form.context === "counter" ? 2 : form.call && form.context !== "standalone" ? 1 : 0;
  const operandCount = (form.operands ?? []).length;
  if (args.length !== conditions + operandCount || args.some(arg => !arg || /[\s;]/.test(arg))) {
    throw new Error(`${mnemonic} requires ${conditions + operandCount} CJ1 operands and conditions.`);
  }
  const result = existing.slice();
  const end = result.findIndex(line => /^END(?:\(001\))?\s*$/i.test(line));
  const boundary = end < 0 ? result.length : end;
  const native = [mnemonic, ...args.slice(conditions)].join(" ");
  if (form.context === "task-end" && end >= 0) throw new Error("This rung already has END.");
  if (form.context === "condition" || form.context === "transform" || form.context === "branch") {
    const last = result[boundary - 1]?.trim().split(/[\s(]/, 1)[0].toUpperCase();
    const output = /^(?:OUT(?:NOT)?|@?SET|%SET|@?RSET|%RSET|CMP|MOV|TIMH?X?|CNTX?)$/.test(last ?? "");
    if (!output) throw new Error(`${mnemonic} needs an existing condition and output in this CXT rung.`);
    result.splice(boundary - 1, 0, native);
  } else {
    result.splice(boundary, 0, ...args.slice(0, conditions).map(arg => `LD ${arg}`), native);
  }
  return result.join("\n");
}

export async function editOmronMnemonics(existing: string[]): Promise<string | undefined> {
  const edited = await vscode.window.showInputBox({
    title: "Edit CJ1 mnemonic rung",
    prompt: "Separate instructions with semicolons",
    value: existing.join("; "),
  });
  return edited?.split(";").map(line => line.trim()).filter(Boolean).join("\n");
}

function instructionSnippet(form: Instruction): vscode.SnippetString {
  const snippet = new vscode.SnippetString().appendText(form.call + "(");
  for (const [i, pin] of (form.inputs ?? []).entries()) {
    if (i > 0) snippet.appendText(", ");
    snippet.appendPlaceholder(pin.startsWith("N (") ? "0" : pin.startsWith("SV") ? "10" : pin.replace(/ /g, "_"));
  }
  return snippet.appendText(");");
}

export function registerOmronCatalog(): vscode.Disposable {
  const completion = vscode.languages.registerCompletionItemProvider({ language: "iec-st", scheme: "file" }, {
    async provideCompletionItems(doc, position, token) {
      if (/^\s*\/\//.test(doc.lineAt(position.line).text)) return;
      if (token.isCancellationRequested) return;
      try {
        const { stdout } = await execCLI(cliCommand(), ["omron", "catalog", "-iec-file", doc.uri.fsPath], cliExecOptions());
        const forms = JSON.parse(stdout) as Instruction[];
        if (token.isCancellationRequested) return;
        return forms.filter(form => form.call).map(form => {
          const item = new vscode.CompletionItem(form.mnemonic, vscode.CompletionItemKind.Function);
          item.detail = `Omron CJ1 ${form.number ?? ""} · ${(form.inputs ?? []).join(", ")}`;
          item.filterText = [form.mnemonic, form.call, form.number, ...(form.aliases ?? [])].filter(Boolean).join(" ");
          item.insertText = instructionSnippet(form);
          item.range = doc.getWordRangeAtPosition(position, /[A-Za-z_][A-Za-z_0-9]*/);
          return item;
        });
      } catch {
        return;
      }
    }
  });
  const command = vscode.commands.registerCommand("nautilus.omron.instructions", () =>
    vscode.commands.executeCommand("editor.action.triggerSuggest"));
  return vscode.Disposable.from(completion, command);
}
