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
};

const guidance: Record<string, string> = {
  condition: "Start or extend a bit execution condition",
  output: "Place after the execution condition",
  compare: "Compare words and update CJ1 condition flags",
  transform: "Apply to an existing execution condition",
  branch: "Combine two loaded execution conditions",
  interlock: "Pair IL and ILC within the task",
  timer: "Provide a condition, timer number and preset",
  counter: "Provide separate count and reset conditions, then a counter number and preset",
  standalone: "Standalone instruction",
  "task-end": "Keep END in the terminal rung",
};

export async function pickOmronInstruction(dir: string | undefined) {
  const args = ["omron", "catalog", ...(dir ? [dir] : [])];
  const {stdout} = await promisify(execFile)(cliCommand(), args, cliExecOptions());
  const forms = JSON.parse(stdout) as Instruction[];
  return vscode.window.showQuickPick(forms.map(form => ({
    label: form.mnemonic,
    description: [...form.operands ?? [], form.timerCounterMode, form.languages?.map(language => language.toUpperCase()).join("/")].filter(Boolean).join(" · "),
    detail: guidance[form.context],
    form,
  })), { title: "Omron CJ1 Instructions", matchOnDescription: true, matchOnDetail: true });
}

export async function editOmronMnemonicRung(dir: string, mnemonics: string[]): Promise<string | undefined> {
  const picked = await pickOmronInstruction(dir);
  if (!picked) return;
  const {form} = picked;
  const preset = form.timerCounterMode === "binary" ? "&10" : "#0010";
  const defaults: Record<string, string[]> = {
    timer: ["LD W0.00", `${form.mnemonic} 0 ${preset}`],
    counter: ["LD W0.00", "LD W0.01", `${form.mnemonic} 0 ${preset}`],
  };
  const operands = (form.operands ?? []).map((name, i) => name === "Bit" ? "W0.00" : `D${i}`);
  const insert = defaults[form.context] ?? [[form.mnemonic, ...operands].join(" ")];
  const firstEnd = mnemonics.findIndex(text => /^END(?:\(001\))?\s*$/i.test(text));
  const initial = mnemonics.slice();
  if (form.context === "interlock") {
    const boundary = firstEnd < 0 ? initial.length : firstEnd;
    initial.splice(boundary, 0, "ILC");
    initial.unshift("LD W0.00", "IL");
  } else if (form.mnemonic !== "END" || firstEnd < 0) {
    initial.splice(firstEnd < 0 ? initial.length : firstEnd, 0, ...insert);
  }
  const edited = await vscode.window.showInputBox({
    title: `Edit CJ1 mnemonic rung · ${form.mnemonic}`,
    prompt: `${picked.detail}. Separate instructions with semicolons.`,
    value: initial.join("; "),
  });
  return edited?.split(";").map(s => s.trim()).filter(Boolean).join("\n");
}

// Diagrams keep using their own edit commands and data models. MOV is the
// instruction that has a native word-copy representation in both editors.
export async function pickOmronMove(projectDir: string, language: "ld" | "fbd") {
  const picked = await pickOmronInstruction(projectDir);
  if (!picked) return;
  if (picked.form.mnemonic !== "MOV") {
    const languages = picked.form.languages?.map(name => name.toUpperCase()).join(", ");
    void vscode.window.showInformationMessage(`${picked.label} · ${picked.detail} · ${languages}`);
    return;
  }
  const identifiers = /^[A-Za-z_]\w*(?:\s+[A-Za-z_]\w*)*$/;
  const expected = language === "ld" ? 2 : 3;
  const input = await vscode.window.showInputBox({
    title: "Omron MOV",
    prompt: language === "ld" ? "Enter the source and destination WORD tags" : "Enter the enable BOOL, source WORD and destination WORD tags",
    validateInput: value => identifiers.test(value.trim()) && value.trim().split(/\s+/).length === expected
      ? undefined : "Enter existing IEC tag names separated by spaces",
  });
  if (!input) return;
  const words = input.trim().split(/\s+/);
  const [source, destination] = words.slice(-2);
  return { source, destination, enable: language === "fbd" ? words[0] : undefined };
}

export function registerOmronCatalog(): vscode.Disposable {
  return vscode.commands.registerCommand("nautilus.omron.instructions", async () => {
    try {
      const editor = vscode.window.activeTextEditor;
      const folder = editor && vscode.workspace.getWorkspaceFolder(editor.document.uri);
      const picked = await pickOmronInstruction(folder?.uri.fsPath);
      if (!picked || !editor) return;
      const common: Record<string, string> = {
        MOV: "OMRON_MOV(${1:Enable}, ${2:SourceWord}, ${3:DestinationWord})",
        CMP: "OMRON_CMP(${1:Enable}, ${2:LeftWord}, ${3:RightWord})",
        TIM: "OMRON_TIM(${1:Enable}, ${2:0}, ${3:10})",
        TIMX: "OMRON_TIM(${1:Enable}, ${2:0}, ${3:10})",
        TIMH: "OMRON_TIMH(${1:Enable}, ${2:0}, ${3:10})",
        TIMHX: "OMRON_TIMH(${1:Enable}, ${2:0}, ${3:10})",
        CNT: "OMRON_CNT(${1:Count}, ${2:Reset}, ${3:0}, ${4:10})",
        CNTX: "OMRON_CNT(${1:Count}, ${2:Reset}, ${3:0}, ${4:10})",
      };
      const ext = editor.document.uri.path.match(/\.(st|ld|fbd)$/i)?.[1].toLowerCase();
      const mnemonic = picked.form.mnemonic;
      let snippet = common[mnemonic];
      if (mnemonic === "MOV" && ext === "ld") snippet = "RUNG ${1:Move}\n    ${2:Enable} { ${3:DestinationWord} := ${4:SourceWord} }";
      else if (mnemonic === "MOV" && ext === "fbd") snippet = "${1:DestinationWord} := MOVE(${2:SourceWord}, EN := ${3:Enable})";
      else if (ext === "st" && snippet) snippet += ";";
      else snippet = "";
      if (snippet) await editor.insertSnippet(new vscode.SnippetString(snippet));
      else void vscode.window.showInformationMessage(`${mnemonic} · ${picked.detail}`);
    } catch (err) {
      const failure = err as { stderr?: string; message?: string };
      void vscode.window.showWarningMessage(failure.stderr?.trim() || failure.message || String(err));
    }
  });
}
