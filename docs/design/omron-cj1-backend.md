# Omron CJ1 backend

A Nautilus IEC project can build an offline N1 image for CJ1M CPU21 or
CJ1H-H CPU65. It uses the standard LD, FBD and ST source files. The same N1
linker assembles the task and FB records from IEC and native CXT sources.

```sh
naut omron new-project -iec ld -model 'CJ1M CPU21' -timer-mode bcd example
naut check example
naut omron build-project example
nix --extra-experimental-features 'nix-command flakes' run .#vscode -- /path/to/example
```

Use **nautilus: Create Project…**, select **Omron CJ1**, then **New Nautilus
IEC project** to set up the same project in VS Code. **nautilus: Build Omron
CJ1 Project** saves the open project inputs and builds the image. The N1
filename is the SHA-256 checksum of the image.

```yaml
dialect: omron
target:
  omron:
    model: CJ1M CPU21
    timer-counter-mode: bcd
    endpoint: "192.0.2.10:9600"
    settings: settings.json
    bindings:
      Enable: W0.00
      InputBit: W0.01
      OutputBit: W0.02
      SourceWord: D0
      DestinationWord: D1
```

The target uses the manifest's task order for cyclic task numbers 256–287.
The `scan` field is for Nautilus tooling. The PLC executes cyclic tasks on
its own cycle. Declare scalar variables in each task and bind them to explicit
CJ1 addresses. New FB instances use the explicit private banks from
`settings.json`. The IEC compiler assigns IDs and allocates the BOOL frame
in order of declaration and task. FB bodies currently support copying or
inverting one BOOL input into one BOOL output. BCD supports one such invocation
per task, with addresses bound to its pins. An explicit `EN` may bind to a BOOL
variable. The compiler uses the qualified CF113 condition for an implicit
always-enabled call.

| Operation | LD | FBD | ST | Profiles |
| --- | --- | --- | --- | --- |
| BOOL contacts, branches and coils | Rungs | Boolean nets | Boolean expressions | BCD and binary |
| Guarded WORD copy | Assignment box | `MOVE(word, EN := enable)` | `IF ... THEN` or `OMRON_MOV` | BCD and binary |
| Project BOOL FB from `lib/` | FB instance | FB instance | Named arguments and output binding | BCD |
| IEC `TON` | FB instance | FB instance | FB instance | BCD and binary |
| CJ1 compare, timer and counter | Native rung boxes | Native `CALL CJ1_…` blocks | `CJ1_CMP`, `CJ1_TIM` / `CJ1_TIMX`, `CJ1_TIMH` / `CJ1_TIMHX`, `CJ1_CNT` / `CJ1_CNTX` | BCD and binary |
| Native edge modifiers and interlock regions | CXT editor | | | BCD and binary |

The compiler catalog is available with `naut omron catalog DIRECTORY` and the
VS Code **Omron CJ1 Instructions…** command. The LD and FBD **Instructions…**
palettes use the same catalog and insert MOV, CMP, timer and counter
instructions through the normal diagram edit commands. Contacts, branches and coils use their regular
diagram actions. The CXT **Instructions…** palette edits the selected native
mnemonic rung and validates the edited task against its profile. **FB…**
continues to open the project FB picker.

`OMRON_CMP(Enable, LeftWord, RightWord)` executes a native compare and sets
CJ1 condition flags. `OMRON_CNT(Count, Reset, Slot, Preset)` takes independent
count and reset conditions. Timers take an enable condition, slot and preset.
The profile selects `TIM`/`TIMX`, `TIMH`/`TIMHX` and `CNT`/`CNTX`. An IEC
decimal preset uses BCD digits in BCD mode and a binary value in binary mode.

The standard `TON` block lowers to `TIM` or `TIMX`. It takes a positive
constant `PT` in multiples of 100 ms and exposes `Q`. Each instance can be
called once per scan. The compiler assigns a timer slot in task and declaration
order, skipping the configured FB timer bank and slots used by explicit timer
instructions and timer operand bindings. Elapsed time `ET` is outside this
subset.

## Controller address

`target.omron.endpoint` is an optional FINS/TCP address with a port. Download
and Connect to Controller always open an editable address field. They prefill
it from the manifest when present. An address typed into the dialog applies
to that operation.

## Download

**Download Program to Controller** selects the Omron backend for the active
CJ1 project and compiles an IEC candidate locally and includes
its SHA-256 in the confirmation dialog. The CLI recompiles and compares that
checksum before starting the controlled transfer. Projects using native
instructions, including `TON`, can use this workflow. IEC images with user FB
records require a source archive. Those images are currently available for
offline builds.

## Live Values

Run **Connect to Controller…**, select **Omron CJ1 (FINS/TCP)** and choose the
saved `nautilus.yaml` or CXT. The **Live Values** view reads the saved IEC
project's bound BOOL and WORD tags over FINS/TCP. The same samples appear
beside variables in the task's text editor and in its LD and FBD diagrams.
Reconnect after changing bindings to load the updated addresses.

## Importing a copy

```sh
naut omron import-iec -model 'CJ1M CPU21' -timer-mode bcd -settings settings.json source.cxt converted
```

The destination must be a new directory. It holds the source bytes and
`import-report.json`. A CXP import also writes a UTF-8 CXT reference. Supported
contact and coil networks and WORD copies are written as ST. The importer
compares task instruction bytes against the CXP/CXT compiler. Review any
blocking entries and complete the conversion before clearing the manifest's
`import-report` setting. Native FB definitions and networks that cannot be
translated without changing task instructions require manual conversion.

The generated artifact is for offline inspection. Hardware qualification,
initialization data, and controller transfer are separate from this project build.
