# Native instruction codec — initial qualified forms

This package is independent Go code. It does not load vendor libraries or use
Windows, COM, Frida or a PLC. It emits numeric 32-bit containers for individual
instructions, not a complete program, N1 envelope or download payload.

Supported initial forms are LD/LDNOT, AND/ANDNOT, OR/ORNOT, OUT/OUTNOT, SET/RSET,
NOP, END and plain MOV/MOV(021)/MOV(21). Direct bit operands cover numeric CIO,
W, H, A and T/C completion flags. Address bounds and read/write restrictions are checked independently
of the network protocol. Symbols, indirect operands, unqualified modifiers/families
and unqualified function-label spellings fail explicitly.

CMP/CMP(020)/CMP(20) compares two unsigned 16-bit values. Both operands are
read sources: direct CIO/W/H/A/D/T/C words or #hex/&decimal literals. Read-only
A0..447 and constants are valid in the second position. T/C here are present
values, not completion flags. Three containers preserve operand position and
literal radix. Indirection, @/% and immediate refresh remain unqualified.
The 212-observation capsule gives 96 exact encodings, 84 invalid-form refusals
and 32 observations outside qualified scope. The saved section separators decode
as ordinary CMP(020) #DEAD #DEAD. Signatures and variations follow
[Omron W474](https://files.omron.eu/downloads/latest/manual/en/w474_cs_cj_nsj-series_plc%2C_sysmac_one_nsj_series_reference_manual_en.pdf?v=1).

Rising (`@`) and falling (`%`) differentiation is supported for LD/LDNOT,
AND/ANDNOT, OR/ORNOT and SET/RSET with the same direct memory constraints as
their plain forms. Input variants use three containers; SET/RSET variants use
two. Modified TR operands, OUT/OUTNOT, branch forms, MOV and timers remain
unqualified. In particular, low-level `%OUT` output does not qualify that form:
W474 lists only immediate-refresh variations for OUT/OUTNOT.

Branch forms are ANDLD, ORLD, NOT/NOT(520), IL/IL(002) and ILC/ILC(003), each one
container with no operands. LD and OUT also accept typed `TemporaryRelay`
operands TR0..TR15. A TR operand is separate from a general memory bit or word;
other Boolean instructions reject it. This is instruction encoding only:
logic-block depth, TR lifetime and IL/ILC pairing require program validation.
The [selected-rung compiler](../compiler/README.md) now performs initial checks
for these rules and composes qualified containers; whole-project lowering and
image generation are still pending.

UP/UP(521) and DOWN/DOWN(522) are zero-operand condition transformers,
consuming three and four containers respectively. Their exact macros are
qualified; the internal field0x120000 is not a public bit address. Modified
forms and incorrect function labels are rejected even when the library emits
containers. The compiler requires both an incoming condition and a later output.

`Profile{Model: CJ1MCPU21}` and `Profile{Model: CJ1HCPU65}` currently describe
observed library-default configurations. Unit-version-specific profiles are
unqualified and rejected. These profiles do not authorize deployment or assert
hardware compatibility. Unit version and timer mode must be qualified before
the whole-project compiler is enabled. `TimerCounterMode: TimerModeBCD` or
`TimerModeBinary` selects the explicit measured mode for individual instructions.
Omitting it leaves timer/counter interpretation unknown and rejects these forms.

```go
instruction, err := il.Parse("LD W1.15")
// Handle err before encoding.
words, err := codec.EncodeInstruction(codec.Profile{Model: codec.CJ1MCPU21}, instruction)
// words == []uint32{0xe205e01f}; handle err before using the result.
```

The decoder handles one qualified instruction and returns its consumed word
count. Unknown instructions, reserved addresses and unqualified forms consume
zero words and return an error, allowing a caller to preserve opaque input.
Decoded source is canonical; original symbols and spelling cannot be recovered
from a machine operand alone. MOV consumes three containers; plain Boolean forms,
NOP and END consume one.

Timers/counters also consume three containers. BCD mode supports TIM, TIMH(015)
and CNT; binary mode supports TIMX(550), TIMHX(551) and CNTX(546). Bare names
are accepted for these six forms. Indices span0..4095; numeric indices and a
matching T/C prefix designate the same slot. Presets are direct word addresses
or literals. BCD requires #hex with every nibble0..9; binary accepts unsigned
#hex and &decimal. The decoder uses the explicit mode because the same numeric
containers can mean TIM or TIMX. Indirect and FB-relative operands remain opaque.

MOV supports direct word sources/destinations in numeric CIO, W, H, A, D,
T and C, and unsigned 16-bit `#` hexadecimal or `&` decimal sources. The radix
marker is retained in the encoding and decoded source. Signed literals,
indirect addressing, symbols and modifiers remain unqualified. A0..447 are
read-only destinations; T/C word operands are present values and may be written
by this measured MOV form. `WordAddress` and `Literal16` expose these distinctions.

## CJ1 authoring catalog audit

The reference for model applicability is the table on printed pages 23–43 of
[Omron W474-E1-13](https://assets.omron.eu/downloads/latest/manual/en/w474_cs_cj_nsj-series_plc%2C_sysmac_one_nsj_series_reference_manual_en.pdf?v=9).
Compare the **CJ1-H/CS1-H** column for CJ1H-H CPU65 and **CJ1M -CPU2@** for
CJ1M CPU21. The table records model and unit-version applicability. Nautilus
limits the insertion catalog to forms covered by its codec and compiler.

| Family | Forms in Nautilus | IEC Function Blocks picker |
| --- | --- | --- |
| Bit conditions | `LD`, `LDNOT`, `AND`, `ANDNOT`, `OR`, `ORNOT` and the qualified `@` and `%` variants | Searchable. These operations need a logic-stack position. Use contacts and branches for ordinary IEC logic. |
| Condition transforms and branch control | `NOT(520)`, `UP(521)`, `DOWN(522)`, `ANDLD`, `ORLD`, `IL(002)`, `ILC(003)` | Searchable. These forms need an existing condition, two logic blocks, or a paired interlock. |
| Bit writes | `OUT`, `OUTNOT`, `SET`, `RSET`, `@SET`, `%SET`, `@RSET`, `%RSET` | Insertable. The operand is the destination bit. |
| Timers | `TIM`, `TIMH(015)` in BCD. `TIMX(550)`, `TIMHX(551)` in Binary. | Insertable. SV uses 100 ms units for TIM/TIMX and 10 ms units for TIMH/TIMHX. Read the completion flag as a BOOL bound to `Tn` and PV as a WORD bound to `Tn`. |
| Counters | `CNT` in BCD. `CNTX(546)` in Binary. | Insertable. The count and reset conditions are independent. The flag and PV use `Cn`. |
| Word operations | `CMP(020)`, `MOV(021)` | Insertable. MOV writes its destination word. CMP updates the shared CPU comparison flags. |
| Program control | `NOP(000)`, `END(001)` | NOP is insertable as a standalone operation. The IEC task compiler provides the terminal END. |

CXT retains the existing mnemonic compiler and explicit round-trip validation.
The mnemonic compiler also understands temporary relay operands `TR0`–`TR15`
at qualified load and save positions. A relay has no independent block form.

W474 also lists forms outside the public insertion catalog. Examples by family:

| W474 table | Examples outside the qualified public catalog |
| --- | --- |
| Sequence inputs, outputs, and control | Immediate-refresh `!` forms, `LD TST`/`LD TSTN`, `KEEP`, `DIFU`/`DIFD`, `JMP`/`JME`, `FOR`/`NEXT`, and multi-interlocks |
| Timers and counters | `TMHH`/`TMHHX`, `TIMU`/`TIMUX`, `TMUH`/`TMUHX`, `TTIM`/`TTIMX`, `TIML`/`TIMLX`, `MTIM`/`MTIMX`, `CNTR`/`CNTRX`, and `CNR`/`CNRX` |
| Comparisons and data movement | `CMPL`, `CPS`/`CPSL`, inline comparison contacts, `MOVL`, `MVN`, `XFER`, `BSET`, `XCHG` and the differentiated and immediate-refresh variants of MOV |
| Remaining table families | Public arithmetic, data conversions, shifts, tables, indexed and block operations, subroutines, tasks and SFC control, floating point, strings, I/O units, and model-specific instructions |

Private compiled FB operations, word-result records, and CX-Programmer library
blocks are separate interfaces. See [Omron W447](https://assets.omron.eu/downloads/manual/en/v2/w447_cx-programmer_fb_st_operation_manual_en.pdf)
for CX-Programmer's requirements. For example, CJ1M and CJ1-H support FBs from
unit version 3.0, and features including InOut variables have further version
and layout constraints. A Nautilus project continues to declare IEC
`FUNCTION_BLOCK` definitions in its libraries. A CXT project selects an
allocated instance from its FB inventory. An IEC `TON` remains available
alongside the native timer when supported by the target.

The CJ1 Function Blocks picker lists `TON`, the project libraries, and the
native instruction catalog. The common runtime's remaining IEC blocks are
outside the CJ1 compiler's current subset.

| IEC block | CJ1 instructions and differences |
| --- | --- |
| `CTU` | `CNT/CNTX` decrement from SV. `CNTR/CNTRX` implement a reversible counter with wraparound. IEC CTU needs count-up, reset to zero, and its own threshold semantics. |
| `TOF` | `TIM/TIMX` are on-delay timers. An off-delay circuit needs additional logic and state. |
| `R_TRIG` | `DIFU(013)` writes a one-cycle pulse to a bit, and `UP(521)` transforms the current execution condition. Both offer rising-edge behavior. A reusable IEC instance needs an explicit CLK-to-Q mapping. |
| `SR` and `RS` | `KEEP(011)` is reset-dominant, matching the RS truth table. SR gives priority to set. KEEP needs an explicit destination bit and is outside the qualified Nautilus codec. |

Native `TIM/TIMX` and `TIMH/TIMHX` indicate completion in the LD and FBD
editors from the PLC's sampled `Tn.Q`. The wire into a timer indicates the
execution condition.

Use `naut omron catalog <project>` for the exact active profile. LD uses
`Gate { CJ1_TIM(3, 17) }`, FBD uses `CALL CJ1_TIM(Gate, 3, 17)`, and
ST uses `CJ1_TIM(Gate, 3, 17);`. The numeric example is a BCD timer.
Binary projects select `CJ1_TIMX`. Existing `OMRON_TIM` sources retain
their implicit profile selection.

## Evidence

The library emits direct DM bit operands even for the CJ1 profiles. W474-E1-13
sections3-3-1..3-3-6,3-4-1 and3-4-8 reserve these forms for CJ2, so the codec
rejects them in both directions. `ParseBitAddress` can still represent their
numeric address fields for research; that does not permit instruction encoding.
DM word transfers and timer presets remain supported. Source:
[Omron W474](https://assets.omron.eu/downloads/latest/manual/en/w474_cs_cj_nsj-series_plc%2C_sysmac_one_nsj_series_reference_manual_en.pdf?v=9).

The immutable fixtures in `testdata` contain 215 explicit cases for each CPU:
430 native library observations. Tests verify the hashes of inputs, exact
injected script/template/worker snapshots and compressed transcripts, then
validate lifecycle, profiles and case correlation before comparing Go results.
292 generated results match the codec, 80 negative cases are rejected and
58 cases remain outside its current instruction forms or documented CPU limits. Three common forms
are also anchored to the separately captured full-project N1 images.

A separate immutable MOV capsule adds 185 cases per CPU (370 observations):
288 encodings match, 72 invalid operands fail, and 10 indirect/modifier/label
cases remain explicitly outside the codec. It covers all seven direct word
areas, area-pair combinations, range boundaries and literal boundaries. All
174 common results from an earlier cold run reproduce in this expanded capture.

The branch capsule adds262 inputs per CPU (524 observations): 86 supported
encodings match, 386 invalid forms fail and52 modified/incorrect-label/foreign
mnemonic controls remain unsupported. All188 common cold-run results reproduce.
ANDLD, ORLD and LD/OUT TR0/TR1 also match containers in both existing full-project
N1 captures. NOT and IL/ILC currently have library-unit evidence only.

The modifier capsule adds454 inputs per CPU (908 observations): 496 generated
results match, 176 invalid cases fail and236 forms remain outside the documented
CPU or qualified operand/instruction scope. All492 common results match a prior
complete cold run. Actual Ghidra assembly/pseudocode for120662e3 and120c8ec7
corroborate the fixed helper literals. Existing N1 captures contain the input
helper/suffix with internal operand0x120000. The exact triple is now separately
qualified as UP(521), not as a differentiated direct address. Other uses of that
internal field remain opaque. It is not a modified-contact project anchor.

Three condition capsules (`condition`, `condition-bcd`, `condition-binary`)
preserve198 observations across both CPUs and all three mode configurations.
Each has10 qualified matches,20 invalid-arity refusals and36 observations outside
the supported spellings. DOWN includes the extra c3000000 container. Two intact
UP-bearing symbolic rungs per original project match complete saved N1 sequences;
the original first rung also compiles but was edited in those saved images.
Instruction signatures and lack of @/% variations follow
[Omron W474](https://www.omron-ap.com/data_pdf/mnu/w474-e1-13_cs_cj_nsj.pdf?id=2045).

The oracle calls the installed compiler's normal constructors, SetPLC,
Initialise, OperandEncode and EncodeFunction in a disposable x86 worker.
Object destruction is explicit. No user project or GUI is involved. This gives
known instruction inputs, but bypasses whole-program checks, allocation,
scheduling, FB lowering and relocation. `accepted` in the raw transcript means
only that this low-level sequence produced containers.

An important negative control: the low-level path emits code even for
`END(999)` and `LD(999)`. Consequently its success cannot qualify arbitrary
function labels. The Go codec accepts only the explicitly qualified spellings.
The previous TIM/TIMH initialization failures are now explained by the measured
binary timer default. Three new mode capsules (84 observations) verify normal
BCD/binary setters and getter readback: TIM/TIMH/CNT initialize in BCD mode;
TIMX/TIMHX/CNTX initialize in binary mode. MOV controls are unchanged. These
probes establish research configuration. A subsequent 840-observation operand
matrix now qualifies the six direct timer/counter forms: 252 encodings match,
540 invalid or wrong-mode forms fail and 48 indirect observations remain
unqualified. Seven numeric timer sequences also match each existing full-project
N1 capture; that corroborates containers, not the source's mode or hardware.
Unit-version profiles and full-program behavior remain unqualified.

Native IL spelling differs from monitoring addresses: numeric `0.00` is CIO;
the oracle rejects `CIO0.00`. Bare T/C in Boolean instructions mean completion flags;
bare T/C in `fins.Memory` mean present values. H512 is rejected in the measured
direct-bit context even though protocol memory addressing has a wider range.
These representations deliberately remain separate.

The library-default result is not hardware qualification. The complete target
still requires the full instruction/CPU/unit matrix, FB and task compilation,
image generation, download/read-back and execution tests.

Internal FB primitive research adds236 observations in separate `fb-*` capsules.
They remain outside this public codec: identifier syntax is context-dependent,
and captured FBICALL code changes after initial encoding. See the
[FB format investigation](../../docs/design/omron-fb-format.md). These observations
must not be treated as qualified ordinary instruction forms.

## N1 task header flags

`EncodeN1TaskFlags(profile, N1TaskOptions)` independently encodes the five
qualified header bits for ordinary unprotected task images: independent IR/DR,
binary timer mode, Extended TIM Hold, copy prohibition and overwrite prohibition.
An explicit BCD/binary mode and one of the two qualified CPU profiles are required.
All64 option/CPU/mode combinations match complete native minimal N1 files;
the portable replay checks every word. Options are explicit because their CXP
source provenance is still unresolved. This is not a complete global header:
FB-derived states, protection checks, allocation, passwords and memory setup
remain separate qualification work. See testdata/header-options-README.md.

## Configured FB memory descriptor

`EncodeN1FBMemory(profile, N1FBMemorySettings)` generates17 memory descriptor
words from five explicit native bank settings and a stack split in native
word-address units. Public getter results are verified for both CPUs; defaults
match the saved FB header. Native SetStackRegister rejects firstSize>totalSize;
Go also rejects unsupported banks, profiles, extents and noncanonical addresses.
This descriptor is not automatically written: without FB definitions the native
writer leaves header[15..31] zero. Controlled files prove that omission even
when FB mode and memory settings are enabled. The later fb-memory-file corpus
also qualifies changed descriptors in complete files with a simple definition.
CXP provenance and storage/overlap qualification remain open.
See testdata/header-memory-README.md for evidence and supported limits.

## Fixed N1 header

`EncodeN1Header(profile, options, layout, memory)` generates42 fixed words,
excluding the separately generated task-configuration table. Layout supplies
definition/instance section lengths and task-block length; offsets and total
length are derived with bounded arithmetic. Explicit memory is required for
definitions and omitted from the serialized header when definitions are absent.
Supported ordinary-task flags, blank native name fields and zero password
buffers complete the bounded scope. All42 words match both saved project
headers, and full-file tests cover ordinary matrices and12 new FB files.
This does not yet link CXP components or initialize project storage. See
testdata/fb-memory-file-README.md for evidence and remaining limits.
