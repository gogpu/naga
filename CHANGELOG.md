# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **IR: `ir.RayQueryBegin`**, a `RayQueryFunction` that makes the query a new variable (Rust naga's
  `RayQueryFunction::Begin`). The WGSL frontend writes it for a `ray_query` declared inside a loop; code that
  switches over the ray query functions needs a case for it.
- **MSL: `Options.SkipRayQueryInitTracking`** (Rust naga's `ray_query_initialization_tracking = false`) leaves out
  the ray query state variables and the ray validity checks.

### Fixed

- **MSL: ray queries use `metal::raytracing::intersection_query`** as Rust naga does, instead of an `intersector`
  that traced the whole ray in one step. `rayQueryProceed` now stops at each candidate, and
  `rayQueryGetCandidateIntersection`, `rayQueryConfirmIntersection`, `rayQueryGenerateIntersection` and
  `rayQueryTerminate` work, so non-opaque triangles and AABB geometry can be traced. Invalid rays and calls out of
  order are ignored, as in the SPIR-V backend. The five ray query shaders of the Rust corpus now match Rust's MSL.
- **SPIR-V: a `ray_query` declared in a loop starts each iteration uninitialized** instead of in the state the last
  iteration left it in.
- **WGSL: `rayQueryGenerateIntersection` accepts a computed distance.** The expression was not emitted before the
  statement, so `rayQueryGenerateIntersection(&q, -b - sqrt(d))` failed validation.

## [0.22.12] - 2026-12-26

### Changed

- **MSL: `Writer.write` writes `%s`, `%d` and `%%` without `fmt`** (by @cssbruno, based on #283). The MSL
  writer formatted every string and integer through `fmt.Fprintf`; it now writes `%s` (string arguments),
  `%d` (built-in integer arguments) and `%%` itself, and leaves any other verb, flag, named type or argument
  count to `fmt`, so the output is unchanged. A measurement over the snapshot corpus shows no measurable
  speedup (sec/op within noise) and a small allocation increase (B/op +0.07%, allocs/op +0.15%), so this is
  the MSL consistency piece of #281, not a performance fix.

## [0.22.11] - 2026-12-20

### Fixed

- **Breaking: WGSL: `f64` and the `lf` suffix now require `enable wgpu_f64;`, as Rust naga** (card
  P2-WGSL-126). Rust naga's `wgpu_f64` enable extension (gfx-rs/wgpu#10982) is implemented: `enable wgpu_f64;`
  is a known enable-extension, and using `f64` (the scalar type, `vecN<f64>`, `matCxR<f64>`, `f64(x)`) or an
  `lf` literal without it fails with Rust's "the `wgpu_f64` enable extension is not enabled" at the word that
  needs it. A shader that enabled `wgpu_f64` was rejected as an unknown extension before and now compiles; a
  shader that used `f64`/`lf` with no enable at all was accepted before and is now rejected. Migration: add
  `enable wgpu_f64;` to the top of any shader that uses `f64` or `lf`. This is Rust parity, not a W3C WGSL
  requirement: `wgpu_f64` is an implementation-specific extension of upstream naga.

## [0.22.10] - 2026-12-16

### Fixed

- **MSL: an entry point takes only the globals it names or refers to** (#291, by @samyfodil). The MSL writer took a
  global as used by a function whenever the function's expression arena held an `Expression::GlobalVariable` for
  it, whether anything referred to that expression or not. The SPIR-V frontend gives every function one for every
  global, so each entry point of a module from `spirv.Parse` took every resource of the module as an argument, and
  a binding map that holds a resource only for the stages it is visible to failed with "resource binding missing
  from the binding map". The writer now follows Rust naga's analyzer (`irutil.UsedGlobals`): a global counts when an
  expression, statement, local initializer or name uses it, and a chain's use propagates down every link; an
  access chain that is only a base reference is no use.

- **MSL: scalar `distance` and `length` are written as `metal::abs`** (#290, by @samyfodil). MSL has vector
  overloads only for `metal::distance` and `metal::length`, so a scalar call made Metal reject the shader ("call to
  'distance' is ambiguous"). Scalar arguments are now written as `metal::abs(a - b)` and `metal::abs(a)`, as Rust
  naga writes them; binary and ternary operands go through the non-scoped path so their parentheses stay, and
  vectors keep the builtins.

- **MSL: fixed-size array elements are padded out to the array's stride** (#292, by @samyfodil). std140 gives
  `float` and `vec2` arrays in a uniform block a stride of 16, and the IR carries it; the writer declared them
  `float inner[N]`, so Metal packed the elements 4 or 8 bytes apart while the struct's offsets and padding assumed
  16, and every element past the first and every member after the array was read from the wrong bytes. An array
  whose stride exceeds its element's Metal size now wraps each element in `struct { T value; char _pad[n]; }` and
  accesses it through `.value`; arrays whose stride is the element's size, `vec3` arrays among them, are unchanged.
  `declarations.frag`'s MSL now differs from the pinned Rust naga's, which has the bug, and is recorded as an
  intentional deviation.

- **SPIR-V: `GLSL.std.450` S/U instructions read their operands with the instruction's signedness** (#293, by
  @samyfodil). `SAbs`, `SSign`, `SMin`, `SMax` and `SClamp` compare as signed, and `UMin`, `UMax` and `UClamp` as
  unsigned, whatever the signedness of the operand and result types, which SPIR-V lets differ; the frontend mapped
  them to `Math` over the operands as they were, so a `UMin` of an `i32` and a `u32` became `Min(i32, u32)`, which
  Metal rejects as `metal::min(int, uint)`, and a signed compare of unsigned values gave the wrong answer. Operands
  whose signedness differs from the instruction's are bitcast to it, and the result is bitcast back when the result
  type differs. This includes `FindSMsb` (signed) and `FindUMsb` (unsigned), which map to `FirstLeadingBit`:
  `FindUMsb` of an `i32` `-2` took the signed path and gave 0, not 31.

### Changed

- **The Go-version statement is uniform and checked in CI.** `go.mod` is the single source of truth (`go 1.27.0`),
  the README carries one `**Requirements:** Go 1.27 or newer` line, and its static Go badge and second requirement
  line are removed. CI runs the test matrix on the `stable` alias, a `test-minimum` job on the `go.mod` floor, and
  a `readme-parity` job that fails when the two disagree or another Go-version claim appears.

## [0.22.9] - 2026-12-14

### Changed

- **The minimum Go version is 1.27** (card CHORE-GO-VERSION-001). `go.mod`, the CI matrix and the README
  requirement move off Go 1.25, which left support when 1.27 shipped and gets no security fixes. Go 1.26's
  support ends around February 2027, so one supported version keeps the test matrix honest; the toolchain the
  planned Go Native SIMD backend needs is the motivation, not a code necessity, since its scalar fallback
  builds without the experiment. A consumer on an older toolchain gets the newer one through Go's automatic
  toolchain switching (`GOTOOLCHAIN=auto`, the default), or needs Go 1.27 installed.

### Performance

- **HLSL: the namer shares the reserved keyword maps and counts expression references in a slice** (#282, by
  @cssbruno). `newNamer` copied the 564 reserved keywords into fresh maps on every compile; the namer now
  points at the shared read-only maps, and `updateExpressionsToBake` counts references in a list indexed by
  handle. The HLSL output is unchanged; `*Emit` benchmarks: B/op −66% to −91%, allocs/op −5% to −19%, sec/op
  geomean −74% (about 3.9× faster).

- **SPIR-V: expression reference counts are kept in slices indexed by expression handle** (#284, by
  @cssbruno). `accessUses` and `exprRefCount` move from maps to slices sized to the function's expressions,
  written through guarded helpers; the emitted SPIR-V is identical on the whole corpus (196 binaries, the same
  five compile errors) and `spirv-val` results are unchanged. Benchmarks: B/op −0.6% to −2.2%, allocs/op −1.0%
  to −3.4%.

## [0.22.8] - 2026-12-07

### Fixed

- **MSL: an entry point taking a struct argument beside an argument with its own `@location` keeps the struct's
  varyings and its builtin parameter names** (#275, by @dvoyni). The writer returned early whenever an argument
  carried its own location, so a struct argument's location members were left out of the `[[stage_in]]` struct and
  its builtin member became an unnamed parameter. Both are now flattened into one input struct in argument order,
  as Rust naga's writer does.

- **The validator rejects an entry point argument or result without a binding, and a struct member without
  one** (card P2-VALID-004). Rust naga's `VaryingError::MissingBinding` and `MemberMissingBinding` were not
  ported: an argument, a result or a struct member that named no binding validated, and MSL then emitted a
  varying nothing declared, so the driver failed at pipeline creation. `validateVarying` now reports the
  first missing member and both error texts, for arguments and results alike, as
  `VaryingContext::validate` does (`valid/interface.rs:853-914`). Reported in #276.

- **The validator enforces the `@blend_src` struct rules** (card P2-VALID-005). A struct with `@blend_src`
  members was checked only for the capability: a single source, a stray `@location`, mismatched source types and a
  use outside a fragment output all validated. Type validation now mirrors Rust naga's block
  (`valid/type.rs:710-884`) with its error texts — both sources, each at location 0 with index 0 or 1, no
  `@location` on the other members, one I/O-shareable source type — and a passing struct is treated as one
  fragment output, as `VaryingContext::validate` does (`valid/interface.rs:866-896`).

- **The starved-run CI retry sees through the aggregate `Required checks` gate** (#278). The retry decision in
  `.github/workflows/rerun-starved.yml` counted every failed job as a real failure, and the aggregate gate derives
  its failure from the starved legs, so the retry never fired on the very runs it exists for. The decision now
  counts only the CI legs.

## [0.22.7] - 2026-11-20

### Added

- **The GLSL frontend accepts `textureSamples` and lowers it to the IR's sample-count query** (card
  P2-GLSLIN-014). The builtin takes the multisampled sampler classes of GLSL 4.00 — `sampler2DMS` and
  `sampler2DMSArray`, in all three texel kinds — and becomes `ImageQueryNumSamples`, converted to the `int`
  the GLSL call returns, the query the WGSL frontend, the SPIR-V frontend and every backend already
  implement. The 2D multisampled array overload is injected when its argument asks for it, like Rust's
  `D2_MULTI_TEXTURES_ARRAY` variation, so a shader that uses only `sampler2DMS` sees that overload alone.
  The GL 3.30 core and ES 3.00 dialects refuse the call at the version gate (GLSL 4.00 / ES 3.10), with
  glslang's verdict recorded in the dialect corpus. `imageSamples` stays out of the frontend: it takes a
  multisampled storage image, a class the frontend does not model (`image2DMS` is not a type it parses,
  matching Rust naga's own refusal), so no argument could ever match such an overload.

### Changed

- **CI retries a run once when its jobs were starved at runner acquisition** (the macOS arm64 capacity
  shortage of September–November 2026). The listener reruns the failed jobs only when every
  failed-or-cancelled job was cancelled at zero steps with no runner assigned, on the first attempt, with no
  newer run for the same commit; a real failure is never retried, and the judged run's code is never
  executed by the listener.

### Fixed

- **GLSL below 4.00 / ES 3.10 gets `countLeadingZeros` as Rust naga's log2 polyfill instead of `findMSB`**
  (card P2-GLSL-005). `findMSB` exists only from desktop GLSL 4.00 and ES 3.10, so every shader that called
  `countLeadingZeros` produced GLSL that no driver compiles at the backend's default target, GLSL 3.30.
  Below the integer-functions boundary the backend now emits Rust's polyfill operand for operand
  (`31.0 - floor(log2(x + 0.5))`, the negative-int short-circuit, `mix(…, lessThan(x, 0))` for the vector
  form); at and above it the built-in path is unchanged, and `firstLeadingBit`/`firstTrailingBit` stay
  unconditional, as in Rust. glslang validates the emitted source at 330/ES 300/ES 310/400.

- **`@builtin(view_index)` compiles and validates at shader model 6.1 on DXIL** (card P2-DXIL-109). With
  `PSVRuntimeInfo1.UsesViewID` set, the PSV0 part must carry one output-dependence mask per non-empty output
  stream before the input-to-output tables, and the module's `dx.viewIdState` the same mask — neither was
  written, so IDxcValidator rejected every such shader with "PSV0 part is not well-formed". The viewid
  analyzer now marks the outputs that depend on the ViewID input and feeds both tables from one result; the
  emitted container matches DXC's for the same shaders, masks and tables bit-identical. The ViewID feature
  bit and the PSV0 flag come from one shared predicate that also recognises the builtin arriving as a struct
  member of the entry input — that shape emits `dx.op.viewID` too, and without the flag the validator
  rejected the container with "Flags must match usage".

- **Type sizes are bounded by Rust naga's `MAX_TYPE_SIZE` wherever they are derived** (card P2-WGSL-116). An
  array's size is its element count times the stride; computed in uint32, `array<f32, 0x40000000>` wrapped to
  a zero-size struct that compiled without an error, and an array of `0x20000001` elements exceeded the bound
  silently outside a struct. The shared `ir.Layouter` (Rust's `proc::Layouter`) now computes sizes in 64-bit
  arithmetic and fails with "size exceeds the limit of 2147483647 bytes" for anything above
  `ir.MaxTypeSize` (`valid/mod.rs:41`), following `try_size`: a runtime-sized array counts one element, an
  override count not evaluated yet counts none, a count above the limit is refused before the product, and a
  struct's span is bounded too — a deliberate completion of Rust's rule, which returns that span unchecked.
  The layouter bounds every module it lays out (a consumer runs it for workgroup storage sizes); it is a
  backstop rather than a validation gate, so the frontends refuse oversized types where they are created:
  the WGSL frontend with the shader-creation errors Rust reports — "type is too large" at the array, and
  "struct member is too large" at the member's name when the array is a member's type — plus one final
  layouter run over every lowered module, and the SPIR-V frontend by laying each array out as it parses it.
  A lowering error that carries its own source position now keeps it instead of having its structured span
  re-anchored at the declaration.

- **`@size` and `@align` on a struct member are evaluated and validated instead of being silently dropped**
  (card P1-WGSL-122, found by the expert's validation of #261). Only a bare decimal literal used to be read;
  any other spelling — a named constant, a constant expression, a hex literal — was ignored, so the module
  compiled with a default layout, and invalid values (`@align(3)`, `@size(2)` on an `f32`, `@align(1)` on a
  `vec4<f32>`) were accepted with a wrong layout instead of being refused. The argument now goes through the
  same module-const evaluation as `@group`/`@binding`/`@id` and enforces the spec's rules — a
  `const-expression` resolving to `i32`/`u32`; `@align` a power of two and at least the member type's
  alignment; `@size` at least the type's size and on a type with creation-fixed footprint — with Rust naga's
  messages and the argument's span, and an override or runtime name in either attribute is the same
  shader-creation error `@id` already gives. A member offset may no longer exceed Rust's `MAX_TYPE_SIZE`
  (i32::MAX), checked in 64-bit arithmetic so a huge `@size` cannot wrap the accumulator. Red-on-base tests
  cover the dropped layouts (offsets and span) and every rule.

- **Diagnostics come in a stable order across compiles** (card P3-API-008): the WGSL lowerer collected the
  unused-variable warnings while ranging over a Go map, so their order changed between runs of the same
  compiler and a consumer's stderr-diff harness — wgpu's gate compares two runs of its shader corpus — could
  not tell a real difference from noise. The finding came from that external harness, not from this repo's
  own tests. `wgsl.Parse` now sorts the warnings by source position, then message; a 200-compile determinism
  test pins it.

- **A module-scope declaration is usable before its declaration through every syntax the dependency-order
  walkers read** (issue #261). The walkers that order WGSL declarations missed four node kinds — the operand
  and the target type of `bitcast`, `const_assert` conditions in both scopes, `binding_array` element and
  size, and constant-expression attribute arguments (`@workgroup_size(N)` with a later `const N`) — so a
  function that used a later declaration through any of them failed with "unresolved identifier" or an
  unknown type, although module-scope declarations are in scope across the whole program. An exhaustiveness
  test now carries one node of every expression, type, statement and declaration kind with a sentinel
  reference, so a future AST node that a walker misses fails the test instead of shipping an ordering hole.

## [0.22.6] - 2026-11-18

### Added

- **The ballot-mask built-in variables are now written on MSL, HLSL and DXIL** (card P2-IR-042). Those backends
  have no such built-in, so each mask is synthesised from the invocation's lane index and the subgroup size per
  32-bit word — never from a ballot of true, which holds only the active lanes while the spec's mask spans
  every invocation of the subgroup. A new internal package holds the extension's equations as the semantic
  oracle, exhaustively tested over every power-of-two size up to 128 and every lane; each writer's test
  transcribes its emitted formula line for line and checks it against the oracle. HLSL writes helper functions
  calling `WaveGetLaneIndex`/`WaveGetLaneCount`; MSL declares each mask as a kernel local over
  `thread_index_in_simdgroup`/`threads_per_simdgroup`; DXIL builds the vec4 through
  `dx.op.waveGetLaneIndex`/`dx.op.waveGetLaneCount`, and IDxcValidator accepts the emitted DXIL for every mask.
  The GLSL subgroup matrix's mask row now compiles through its SPIR-V, MSL and HLSL legs. A mask as a struct
  member stays refused on MSL with the limitation named (no attribute could carry it).

- **Ballot-mask built-in variables across the IR, both frontends and the backends that can express them** (card
  P2-IR-041, ADR-014 D5). The IR gains `ir.BuiltinSubgroupEqMask`, `GeMask`, `GtMask`, `LeMask` and `LtMask`
  — vec4<u32> inputs whose bit i is set when i = ID / i >= ID / i > ID / i <= ID / i < ID (ID = the subgroup
  invocation id, bits above the subgroup size zero), SPIR-V's `SubgroupEqMask` … `SubgroupLtMask` BuiltIns
  (4416–4420), none of which Rust naga has. Validation adds the BALLOT operation class to the `CapSubgroup` the
  subgroup variables already needed. The GLSL frontend lowers `gl_SubgroupEqMask` … `gl_SubgroupLtMask`
  (previously refused), gated by the ballot family's extension; the SPIR-V frontend maps the five decorations;
  the SPIR-V backend writes the decorated Input variables with GroupNonUniformBallot, and the GLSL text
  backend writes the variable names — and now requests the subgroup extensions for any shader that merely
  reads one of the nine subgroup variables, a gap that left a scalar-only use without its `#extension`.
  MSL, HLSL and DXIL refuse the five with a named limitation: the spec's mask spans every invocation while a
  ballot of true holds only the active lanes, so a correct synthesis needs lane-and-subgroup-size word
  arithmetic — its own card (P2-IR-042) with a Go evaluator of the equations as the oracle. Verified end to
  end: glslang accepts the source, the emitted SPIR-V passes spirv-val with the five decorated Input
  variables, the GLSL output round-trips, and the MSL/HLSL refusals are asserted by the matrix.

- **Clustered subgroup forms across the IR, both frontends and the backends that can express them** (card
  P2-IR-040, ADR-014 D4). The IR gains `ir.CollectiveOperationClusteredReduce` and a `ClusterSize uint32`
  field on `ir.StmtSubgroupCollectiveOperation` — the clustered reductions of `GL_KHR_shader_subgroup`
  (`subgroupClusteredAdd/Mul/Min/Max/And/Or/Xor`, "an integral constant expression. At least 1. A power of
  2.") and SPIR-V's `ClusteredReduce` group operation with its optional Cluster Size operand, none of which
  Rust naga has. Validation adds `valid.SubgroupClustered` (the bit Rust reserved and left commented out),
  requires the size to be at least 1 and a power of 2, requires it to stay 0 on every other collective, and
  refuses the votes under it. The GLSL frontend lowers the seven builtins with glslang's error texts for a
  non-constant, zero, negative or non-power-of-2 size, and the SPIR-V frontend maps `ClusteredReduce` with
  its constant operand. The SPIR-V backend writes the native form with `GroupNonUniformClustered`, the GLSL
  text backend writes the builtins; MSL, HLSL (before the SM 6.5 multi-prefix operations) and DXIL have no
  clustered form and refuse with a named limitation — a shuffle-based emulation is future work. Verified end
  to end: spirv-val on the emitted SPIR-V, glslang on every matrix source, and the GLSL subgroup matrix;
  unit tests pin the IR shape, the operand rules, the frontend mappings and each backend's output or refusal.
- **Ballot bit operations across the IR, both frontends and every backend** (card P2-IR-039, ADR-014 D3).
  The IR gains `ir.StmtSubgroupBallotBit` and the `ir.SubgroupBallotBitOperation` enum (Extract, Count,
  InclusiveCount, ExclusiveCount, FindLSB, FindMSB, InverseBallot) — the seven ballot bit forms of
  `GL_KHR_shader_subgroup_ballot` and SPIR-V's `GroupNonUniformBallot` capability, none of which Rust naga
  has. The result reuses `ir.ExprSubgroupOperationResult` (bool for extract and inverse ballot, u32 for the
  counts and finds); validation is the existing BALLOT class with `Mask` vec4<u32> and `Index` a u32 scalar
  read by extract only. The GLSL frontend lowers `subgroupBallotBitExtract`, `subgroupBallotBitCount`,
  `subgroupBallotInclusiveBitCount`, `subgroupBallotExclusiveBitCount`, `subgroupBallotFindLSB`,
  `subgroupBallotFindMSB` and `subgroupInverseBallot` (previously refused or unrecognized), converting an
  ivec4 mask or int index to uint as glslang does; the SPIR-V frontend maps the five `OpGroupNonUniform*`
  opcodes. Every backend writes the forms: SPIR-V natively (opcodes 340–344), GLSL text as the builtins, and
  HLSL, MSL and DXIL as arithmetic over the four mask words (`countbits`/`firstbitlow`/`firstbithigh`,
  `metal::popcount`/`ctz`/`clz`, `dx.op.unaryBits` Countbits/FirstbitLo/FirstbitHi), masked to the subgroup
  size as the SPIR-V and GLSL specs require — the wave count intrinsics count the live wave's predicate, not
  a mask value, so they are not used. MSL threads the subgroup size and lane index kernel inputs to callees
  by value. Verified end to end: spirv-val on the emitted SPIR-V, dxc `cs_6_0` on the emitted HLSL,
  IDxcValidator on the emitted DXIL (including the conversions and a mixed-builtin module), and the GLSL
  subgroup matrix; unit tests per layer pin the IR shape, the operand rules and each backend's output.

### Fixed

- **`valid.MissingCapabilities` now reports SUBGROUP for an elect-only module** (found while implementing
  P2-IR-039; card P2-IR-038 follow-up). The capability collector listed the ballot, collective and gather
  statements but not `StmtSubgroupElect`, so a module whose only subgroup operation was an elect passed a
  backend's `MissingCapabilities` gate even when subgroups were unsupported. Elect and the new ballot bit
  statement are now collected; a gate-table case pins it, proven to fail on the previous code.

## [0.22.5] - 2026-11-17

### Fixed

- **Subgroup scans and vector wave operands no longer miscompile in DXIL and GLSL** (cards P1-DXIL-115,
  P1-DXIL-116, P1-GLSL-016). The DXIL emitter wrote a reduction (`dx.op.waveActiveBit`) for an And/Or/Xor
  scan and dropped the inclusive part of a Min/Max scan, and the GLSL writer fell back to `subgroupAdd`
  for any scan it had no builtin for — every lane got a silently wrong value, reachable from SPIR-V input
  (the GLSL frontend already refuses these scans). Both now refuse the min/max/and/or/xor scans with a
  named limitation, matching the MSL/HLSL writers (the P0-MSL-111 precedent); the Add/Mul scans keep their
  prefix form (`dx.op.wavePrefixOp`, `subgroupExclusive/InclusiveAdd/Mul`). A vector subgroup operand in
  DXIL (e.g. `subgroupAdd(vec4<f32>)` from GLSL or SPIR-V input) was computed for the first component only;
  it is now expanded into one scalar wave op per component and reassembled — the form DXC itself emits for
  a vector wave intrinsic. Verified end to end: GLSL → `dxil.Compile` → IDxcValidator accepts the vector
  reductions and the Add/Mul scans; emitter and writer unit tests pin the refusals and the per-component
  expansion, each proven to fail on the previous code.

## [0.22.4] - 2026-11-16

> **The GLSL input frontend stays a preview.** `glsl.Parse` reads a large part of Vulkan GLSL 440/450/460 and of
> the GL 3.30 core / ES 3.00 dialects, and every form it accepts is verified end to end (see below), but the
> frontend is **not complete**: a few subgroup forms the IR cannot express are still refused with named
> limitations (the ballot bit helpers and the `gl_Subgroup*Mask` variables, and the clustered forms); the
> Min/Max/And/Or/Xor scans stay refused until the text backends write them; and the `ParseInfo` /
> `ParseOptions` shape may still change until the frontend is complete. The refusals list the limits rather
> than lowering a source the IR cannot express.

### Added

- **Subgroup elect and all-equal across the IR, both frontends and every backend** (card P2-IR-038, ADR-014).
  The IR gains `ir.StmtSubgroupElect` and `ir.SubgroupOperationAllEqual` (Rust naga has neither; elect is a
  statement because it must run exactly once per invocation, and all-equal is a vote whose result is a bool).
  The GLSL frontend now lowers `subgroupElect` (basic family) and `subgroupAllEqual` (vote family: bool, int,
  uint, float and their vectors) instead of refusing them, and the WGSL frontend lowers `subgroupElect`, which
  it previously only gated. Each backend writes the form where the target has it: SPIR-V with
  `OpGroupNonUniformElect` and `OpGroupNonUniformAllEqual`; MSL with `simd_is_first()`, while all-equal is
  expanded to `simd_broadcast_first` + `simd_all` per component because Metal has no all-equal simd function;
  HLSL with `WaveIsFirstLane()` and `WaveActiveAllEqual()`; the GLSL backend with the source builtins; and DXIL
  with `waveIsFirstLane` and `waveActiveAllEqual` (bool operands widened to i32, vector all-equal refused while
  the emitter has no vector wave overload). The SPIR-V frontend maps both opcodes too. The remaining subgroup
  gaps — the ballot bit operations (P2-IR-039), the clustered forms (P2-IR-040) and the `gl_Subgroup*Mask`
  variables (P2-IR-041) — stay refused with named limitations, and the ADR fixes the IR shape each will take
  before the v1.0 freeze.

## [0.22.3] - 2026-11-16

> **The GLSL input frontend ships as a preview.** `glsl.Parse` reads a large part of Vulkan GLSL 440/450/460
> and of the GL 3.30 core / ES 3.00 dialects, and every form it accepts is verified end to end (see below),
> but the frontend is **not complete**: a few subgroup forms the IR cannot express are refused with named
> limitations (`subgroupElect`, `subgroupAllEqual`, the ballot bit helpers and the `gl_Subgroup*Mask`
> variables, and the clustered forms); the Min/Max/And/Or/Xor scans stay refused until the text backends write
> them; and the `ParseInfo` / `ParseOptions` shape may still change until the frontend is complete. The
> refusals list the limits rather than lowering a source the IR cannot express.

### Added

- **GLSL frontend: the subgroup built-in variables** (NAGA-FEAT-002, card P2-GLSLIN-027). The four scalar
  variables of `GL_KHR_shader_subgroup_basic` — `gl_SubgroupSize`, `gl_SubgroupInvocationID`, `gl_SubgroupID`
  and `gl_NumSubgroups` (GLSL 4.60 §8.18) — lower onto the IR's `BuiltinSubgroupSize`,
  `BuiltinSubgroupInvocationID`, `BuiltinSubgroupID` and `BuiltinNumSubgroups` as private u32 globals bound as
  entry-point arguments, which is what glslang compiles (input variables decorated `SubgroupSize`,
  `SubgroupLocalInvocationId`, `SubgroupId`, `NumSubgroups`). Availability follows the subgroup builtins':
  the basic family's extension must be enabled (glslang: "'gl_SubgroupSize' : required extension not
  requested: GL_KHR_shader_subgroup_basic") and GLSL ES before 3.10 has no subgroup operations. The ballot
  family's mask variables (`gl_SubgroupEqMask` and siblings) stay refused with a message naming the missing
  IR value, and the remaining subgroup gaps (elect, all-equal, the ballot bit operations, the clustered forms)
  are recorded on the new card P2-IR-038 with glslang's SPIR-V shape for each and what every backend would
  need — they require an IR design before v1.0, not a frontend patch.

- **GLSL frontend: `textureQueryLod`** (NAGA-FEAT-002, card P1-GLSLIN-012). The level-of-detail query of GLSL
  4.00 §8.9 is accepted where glslangValidator accepts it — the 1D, 2D, 3D, cube, 1D-array, 2D-array and
  cube-array sampled, depth (shadow) and integer sampler classes, with the spatial coordinate and without the
  array layer — through the combined-sampler split, in a fragment shader only (SPIR-V's `OpImageQueryLod` is
  fragment-stage only). The GL 3.30 core and ES 3.00 dialects refuse it with the version rule, as does any
  multisampled sampler (no GLSL overload exists). The IR gains `ir.ImageQueryLod`, carrying the query's sampler
  and coordinate because SPIR-V, MSL and HLSL need both and the IR has no sampled-image value; it is a recorded
  deviation from Rust naga, whose IR has no level-of-detail query. The SPIR-V backend writes
  `OpImageQueryLod` on an `OpSampledImage` (Capability `ImageQuery`), the MSL backend
  `calculate_clamped_lod`/`calculate_unclamped_lod` packed into a `float2` (MSL 2.2; 1D textures are refused —
  Metal has no such query for them), the HLSL backend `CalculateLevelOfDetail`/`CalculateLevelOfDetailUnclamped`
  in a `float2` wrapper (depth images need shader model 6.8 for a comparison sampler and non-float sampled
  images have no such method, so both are refused), and the GLSL backend `textureQueryLod` (desktop GLSL 4.00+,
  never ES: glslangValidator happens to accept it at 3.30, but the specification declares it at 4.00 and the
  writer refuses a target the driver would reject). A 16-row matrix runs every accepted form through
  glslangValidator, spirv-val, MSL, dxc and the GLSL round trip, pins the SPIR-V shape to glslang's, and
  asserts each backend's refusals.

### Fixed

- **DXIL: an image query's own operands are counted, so the reassociation pass sees them** (found while
  landing `textureQueryLod`). The writer's operand collector returned only the query's image, so the level of
  an `imageQuerySize` (pre-existing) and the sampler and coordinate of a `textureQueryLod` were invisible to
  the pass's use counting — a query whose operands nothing else read could be treated as dead. The collector
  now walks the query's every operand, in both walkers, pinned by a unit test.

- **MSL: a vector operand to a subgroup collective is written as one scalar `simd` call per component instead
  of a call on the vector, which Metal rejects** (card P2-GLSLIN-028). Metal's `simd_sum`/`simd_min`/… take
  and return scalars, while the subgroup operation on a vector is defined per component (SPIR-V's
  `OpGroupNonUniformFAdd` on a vector type reduces each component independently, which glslang emits); the
  writer now evaluates the operand once and expands the call per component, with the result rebuilt into the
  vector. The HLSL and SPIR-V writers already carried vectors (dxc compiles `WaveActiveSum` on vectors), and
  three matrix rows run the vector forms through glslang, spirv-val, MSL, HLSL and the GLSL round trip.

- **GLSL frontend: four declaration rules are enforced instead of accepted silently** (NAGA-FEAT-002, cards
  P2-GLSLIN-023..026).
  - A storage image whose declared class contradicts its `layout(...)` format is refused at the qualifier with
    glslang's wording — `iimage2D` takes signed integer formats, `uimage2D` unsigned integer ones, `image2D`
    the floating-point and normalized ones (GLSL 4.60 §4.4.8: "It is a compile-time error to declare an image
    variable where the format qualifier does not match the image variable type"). Before, the format replaced
    the placeholder and the declared class was dropped, so `layout(r32ui) uniform iimage2D img;` lowered with
    the wrong sign.
  - A `shared` variable with an initializer is refused (GLSL 4.60 §4.3.8: "Variables declared as shared may
    not have initializers"); before, the initializer was lowered as if the GL model gave shared storage a
    defined starting value.
  - A user declaration of a name beginning with the reserved `gl_` prefix is refused at every declaration
    site — module-scope and local variables, parameters, functions, block type names, block instances and
    block members, named blocks' members included (GLSL 4.60 §3.7). The builtins keep resolving, and struct
    type names and
    struct members stay accepted: the reservation covers names declared as variables and functions, and
    glslang accepts `struct gl_S { float gl_y; };` in both its GL and Vulkan modes. A predeclared builtin's
    redeclaration (`layout(origin_upper_left) in vec4 gl_FragCoord;`) is refused with the same message — the
    frontend does not model builtin redeclarations, and refusing beats the silent location input it used to
    become.
  - A repeated module-scope name is refused with glslang's `'a' : redefinition`. One table now holds every
    module-scope declaration — plain uniforms collected into the default block, interface blocks' instances
    and instance-less members, opaque resources, combined image samplers, module-scope constants and
    variables. Before, the later declaration won silently while the earlier one's references still resolved
    to it. A local that shadows a module-scope name stays legal, and the members of a block declared with an
    instance name stay out of the table — GLSL scopes them to the instance, and glslang accepts two such
    blocks with a member of the same name.
  - Every refusal was probed against glslangValidator 11:16.2.0 and is pinned by a unit test and the new
    24-row declaration-rules matrix (glslang, spirv-val, MSL, HLSL and the GLSL round trip on the accepted
    forms); the image matrix gained the four class/format refusal rows. The atomic upgrade's
    initializer guard can no longer be reached from source — the declaration refusal fires first, with one
    diagnostic — and stays as a defensive check of the IR invariant.

- **MSL: a subgroup scan of Min, Max, And, Or or Xor is refused instead of being silently written as a
  reduction.** The MSL writer mapped those operations to `simd_min`/`simd_max`/`simd_and`/`simd_or`/`simd_xor`
  without looking at the collective operation, so an `InclusiveScan` or `ExclusiveScan` — reachable today from
  SPIR-V input through `OpGroupNonUniform*` with a scan group operation — compiled to a plain reduction: the
  shader built and returned the wrong value. Metal has no prefix form for these operations, so the writer now
  refuses the scan with a message naming the gap. The reductions are unchanged, and the Add and Mul scans keep
  their `simd_prefix_*` forms. The GLSL frontend keeps refusing the scans, with its message updated to match.

## [0.22.2] - 2026-11-16

> **The GLSL input frontend ships as a preview.** `glsl.Parse` already reads a large part of Vulkan GLSL
> 440/450/460 and of the GL 3.30 core / ES 3.00 dialects, and every form it accepts is verified end to end
> (see below), but the frontend is **not complete**: `textureQueryLod` is not implemented yet; a few subgroup
> forms the IR cannot express are refused with named limitations (`subgroupElect`, `subgroupAllEqual`, the
> ballot helpers, the clustered forms, the Min/Max/And/Or/Xor scans, and the subgroup built-in variables); a
> few GLSL rules are not enforced on the way in (an image declared with mismatched sign/format, a `shared`
> initializer, `gl_`-prefixed identifiers, duplicate module-scope declarations); and the `ParseInfo` /
> `ParseOptions` shape may still change until the frontend is complete. The refusals list the limits rather
> than lowering a source the IR cannot express.

### Added

- **GLSL frontend, Phase 5: the subgroup builtins** (NAGA-FEAT-002, card P1-GLSLIN-017). The seven
  `GL_KHR_shader_subgroup_*` extension families are recognized and their builtins lower onto the IR's subgroup
  statements: `subgroupBarrier` and the `subgroupMemoryBarrier*` family at subgroup scope, `subgroupAll`/`Any`,
  `subgroupBallot` with `subgroupBroadcast`/`BroadcastFirst`, the shuffle family (`subgroupShuffle`,
  `ShuffleXor`, `ShuffleUp`, `ShuffleDown`), the quad family (`subgroupQuadBroadcast`, `subgroupQuadSwap*`)
  and the arithmetic reductions with the inclusive/exclusive `Add` and `Mul` scans. Availability follows the
  extension directive; GL 3.30 core gets the builtins through the extensions exactly as glslangValidator
  compiles them, and GLSL ES 3.00 refuses with the version rule (3.10). Forms the IR cannot express are
  refused with a message naming the missing capability: `subgroupElect`, `subgroupAllEqual`, the ballot
  bit/extract/count/find helpers, the `subgroupClustered*` family, `subgroupMemoryBarrierAtomicCounter`, the
  Min/Max/And/Or/Xor scans (no text backend writes them), and the basic family's built-in variables, whose
  entry-point wiring is still to do. A 56-row matrix runs every accepted form through glslangValidator, SPIR-V
  accepted by spirv-val, MSL, HLSL and the GLSL round trip, and pins each refusal.

- **`glsl.Parse`: GLSL source to naga IR** (NAGA-FEAT-002, Phase 1). The frontend parses Vulkan GLSL
  440/450/460 — declarations, statements, the expression grammar, interface blocks with std140/std430
  layouts, storage images, specialization constants and the builtin function catalogue — and lowers it to
  the same IR the other frontends produce. A combined image sampler (`uniform sampler2D`) becomes an image
  global and a sampler global (Rust naga refuses the declaration; gfx-rs/wgpu#4342), with
  `ParseInfo.CombinedSamplers` reporting each split and `ParseOptions.SamplerBindings` placing the sampler.
  Errors have the WGSL frontend's shape: one `*ParseError` whose labels carry the first error and whose notes
  carry the rest. 44 of the 47 Rust GLSL test shaders parse into modules that validate and compile through
  the SPIR-V, MSL and HLSL backends; the other three carry no `#version` directive and are refused.
- **GLSL frontend, Phase 3: images and sampling end to end** (NAGA-FEAT-002). The texture and image surface covers
  every form the image and sampling matrix exercises under `#version 450`, each verified end to end through
  validation, SPIR-V (spirv-val), MSL and HLSL: the `texture()` family with bias, offset, gradient, LOD and projection
  variants; shadow comparisons for 2D, 2D arrays, cubes and cube arrays; `texelFetch`/`texelFetchOffset`
  including the multisampled form; `textureSize` for every dimension with its arrayed and multisampled shapes;
  `textureQueryLevels`; and `imageLoad`/`imageStore`/`imageSize` on 2D, 3D and arrayed storage images with the
  float, unorm, uint and int formats. New beyond Rust's GLSL frontend, each with its tests: `textureGather` and
  `textureGatherOffset` (sampled, depth, and the constant `comp` argument), the `memoryBarrier*` family and
  `groupMemoryBarrier`, and `barrier()` mapped to the workgroup barrier glslang emits — Rust's `Barrier::all()`
  forced SPIR-V 1.3 and subgroup semantics on an ordinary compute shader. `textureGatherOffsets` and
  `memoryBarrierAtomicCounter` are refused with a message naming the limitation, and `groupMemoryBarrier` orders
  at device scope (never narrower than glslang); both record the IR gaps they wait on.
- **GLSL frontend, Phase 4: the GL 3.30 core and ES 3.00 dialects** (NAGA-FEAT-002). `glsl.Parse` now accepts
  `#version 330 core` and `#version 300 es` shaders and enforces each dialect's rules instead of the Vulkan
  ones: a source without `layout(binding)` gets its module-scope resources numbered by one counter per group
  (uniform blocks, images and plain samplers in declaration order; the split sampler of a combined sampler after
  the images resolve, as design §11 has it),
  with `ParseOptions.ResourceBindings` reserving a resource's slot by source name (an unmatched entry is a
  warning, a collision a `*ParseError`) and `ParseOptions.SamplerBindings` placing a split sampler. Feature
  gates refuse what the dialects lack, each with glslang's evidence in the code: compute, storage buffers and
  images, push constants, `double`, `layout(binding=/set=)` and varying locations; `float16_t` in GL 3.30
  requires `GL_EXT_shader_explicit_arithmetic_types_float16`; `textureGather` and `textureQueryLevels` name
  their version rules. ES 3.00's precision rules are enforced (a fragment shader needs a default float
  precision statement; a statement may name a sampler type, GLSL ES 3.00 §4.5.4) and precision qualifiers on
  struct and block members parse. `#extension` follows §3.3's behavior rules in the GL/ES dialects — a name
  outside the recognized list is a warning, because the frontend cannot enumerate the Khronos registry (card
  P2-GLSLIN-022), while `all : require|enable` is an error — and the Vulkan path keeps Rust's behaviour of not
  interpreting the directive; the seven `GL_KHR_shader_subgroup_*` names are recognized exactly while the
  subgroup builtins carry a named limitation. The 440/450/460 behaviour is unchanged. A new own dialect corpus (`testdata/glsl-dialects`, 49 shaders) and its matrix
  (`snapshot/glsl_dialect_matrix_test.go`) run every row through glslangValidator, validation, SPIR-V
  (spirv-val), MSL and HLSL.
- **GLSL frontend: plain (non-block) uniforms in GL 3.30 core and ES 3.00 sources** (NAGA-FEAT-002, card
  P1-GLSLIN-021). `uniform mat4 mvp;` outside any block is the most common declaration form in OpenGL and
  WebGL sources, and the IR has no location-addressed resource — every resource is a descriptor. The frontend
  now collects every plain uniform of a module into one synthesized uniform block, `gl_DefaultUniformBlock`,
  members in source declaration order with std140 offsets (GLSL 4.60 §7.6.2.2). `glsl.ParseInfo.DefaultBlock`
  reports the block's binding, size and every member's offset and size, so a caller fills the buffer from the
  report instead of re-deriving the layout; `frontend.DefaultBlockName` is the key for
  `ParseOptions.ResourceBindings` when the slot must be chosen explicitly (otherwise the one-counter model
  places the block at the first plain declaration's position, a collision stays a `*ParseError`). The offsets
  match glslangValidator's, member for member, including `vec3` padding, 16-byte array strides and `matCxR`
  column strides. Vulkan GLSL keeps refusing a plain uniform — the Vulkan profile has no default uniform
  block, as glslang states — with the message now naming that rule instead of a pending feature. A `bool`
  member keeps its IR type; the HLSL and MSL targets take it, while Vulkan SPIR-V forbids an `OpTypeBool`
  inside a block (declare the flag as `uint`/`int`, the same four bytes).
- **GLSL frontend: atomic memory functions and image atomics** (NAGA-FEAT-002, card P1-GLSLIN-015). The eight
  atomic memory functions of GLSL 4.60 §8.11 (`atomicAdd`, `atomicMin`, `atomicMax`, `atomicAnd`, `atomicOr`,
  `atomicXor`, `atomicExchange`, `atomicCompSwap`) on shared variables and buffer-block members, int and uint
  overloads with GLSL's implicit conversion on the value operand, lowered onto the IR's existing atomic
  statements; and the eight `imageAtomic*` functions of §8.12 on `r32i`/`r32ui` storage images, compare-exchange
  included (`OpAtomicCompareExchange` on the texel pointer, MSL `atomic_compare_exchange_weak`, HLSL
  `InterlockedCompareExchange`, GLSL `imageAtomicCompSwap`). Image atomics are statements: the IR carries no
  result for one, so using an image atomic's old value is refused with a message naming that limitation, and
  `atomic_uint` counters are refused for the same class of reason (no atomic-counter resource in the IR). A
  vector-component operand (`atomicAdd(v.x, 1u)`, which glslang accepts) is refused because the IR's atomic
  pointer is to a scalar; `imageAtomicExchange` on `r32f` is refused because the IR has no float-atomic
  capability. Version gates: atomic memory functions require GLSL 4.30 (ES 3.10), image atomics 4.20. A
  workgroup atomic uses the `Workgroup` scope (Rust naga's mapping) where glslang uses `Device` — narrower and
  valid, recorded in the tests.

### Changed

- `wgsl.ParseError` renders through the shared `internal/errfmt`; its behaviour is unchanged.
- **GLSL frontend, Phase 2: MSL and HLSL output matches Rust naga's `naga-cli` byte for byte** on every derived
  golden of the vendored GLSL corpus (design §18.2, new `TestGLSLTextReference`): 72 of 83 goldens match
  exactly, 6 are the `#version` refusals (11 further source/backend pairs the pinned naga cannot translate
  have no golden) and five are recorded deviations, each explained in the test — one where Rust's own output
  is invalid HLSL, four where our compaction keeps a named type Rust drops (the typifier resolves modf/frexp
  result structs by name until they are modeled, card P2-IR-034). The MSL writer now follows Rust's expression scoping (parentheses
  of unary, binary, ternary and swizzle operands), renders constant composites the way Rust does (arrays as
  `{{…}}`, structs with member padding, no splat collapsing) and writes no level/bias/gradient for a 1D image
  sample: Metal's `texture1d` has no such `sample` overload. The HLSL writer now ports Rust's `GetDimensions`
  rule per query and image shape (`NumLevels`/`NumSamples`/`NumLayers` read different components) and writes an
  arrayed storage-image store as one `int3(coordinate, array_index)`, which is the only form HLSL accepts; two
  images whose query wrappers differ in element type or storage format now get their own wrapper, as HLSL
  overloads.

### Fixed

- **MSL: image atomics on arrayed textures dropped the array layer.** The writer addressed the texel with the
  coordinate alone, so `imageAtomic*` on a 2D array or a cube array targeted layer 0 in every layer — a silent
  miscompile (Rust naga's writer has the same flaw; its GLSL frontend never reaches the shape). The layer is now
  the second argument of the texture atomic call, and the compare-exchange form writes the same way.
- **GLSL std140 layout of `bool` members and struct members.** A `bool` occupies four bytes in a uniform block
  and a struct member's base alignment is rounded up to a `vec4`'s under std140 (GLSL 4.60 §7.6.2.2), as
  glslangValidator lays them out; the frontend's layout put the member after a `bool` one byte past its start
  and a struct member at its natural alignment, so an interface block with such members and a caller filling
  its buffer disagreed about where the data goes. Both rules now apply to every std140 block, the synthesized
  default block and the user's interface blocks alike (std430 keeps its natural alignment; Rust naga's layout
  keeps the old numbers here, a recorded deviation where the specification decides).
- **SPIR-V: image size and layer queries on multisampled and storage images.** The layer-count query always
  emitted `OpImageQuerySizeLod`, but the level-carrying form is only valid for a sampled or depth image with a
  single sample; multisampled and storage images take the level-free `OpImageQuerySize`, whose last component is
  the layer count. Reachable from WGSL `textureDimensions`/`textureNumLayers` on storage textures and from GLSL
  `textureSize`. A 1D arrayed size query now extracts its scalar width with `OpCompositeExtract` instead of an
  invalid vector shuffle (Rust naga's writer has the same flaw there; its GLSL frontend never reaches the shape).
- **64- and 16-bit float literals** (GLSL 4.60 §4.1.4): `1.0lf` and `1.0hf`/`1.0HF` were refused by the lexer,
  so a Vulkan GLSL shader using the `double` and `float16_t` types the frontend already supports died at its
  first literal. The suffixes now produce `ir.LiteralF64` and `ir.LiteralF16`, gated by the same dialect rule as
  their types (`double` needs 4.00+, `float16_t` the float16 extension outside Vulkan), and a bare `l`/`h`
  suffix is a precise lexer error.
- **A texture offset must be a constant expression** (GLSL 4.50 §8.9), for the `texture*Offset` family as for
  `textureGatherOffset`: a run-time offset used to be accepted and written as the `ConstOffset` operand of an
  `OpImageSample*` instruction, which `spirv-val` rejects ("Expected Image Operand ConstOffset to be a const
  object"). It is a `*ParseError` naming the rule now. glslang is laxer here and accepts the source; the spec
  decides.
- **The validator checks store and initializer types, and entry-point varying types**, as Rust naga's does.
  A store whose value type does not match the pointer's and a local initializer that does not match the
  variable were accepted and then failed in every backend (`mat3x2 c = m3;`, `vec4 → vec3`, `int i = 1.9`);
  a matrix (or other non-IO-shareable type) as a `@location` varying validated while MSL and HLSL cannot
  express it. Both are rejected now with Rust's messages.
- **The GLSL frontend sizes unsized array constructors** (`float[](a, b, c)`) from the argument list instead
  of keeping a runtime-sized type — the module used to parse and validate while SPIR-V, MSL and HLSL output
  was invalid — and resolves a split combined sampler's binding in a post-pass after the module-scope
  declarations: supplied `SamplerBindings` are reserved, the rest take the next free slot of their group in
  source order, and a collision is a `*ParseError`. Two combined samplers (or a sampler followed by a UBO)
  used to collide and produce a module `valid.Validate` rejected.
- **HLSL writes a non-scalar `Select` as `select(condition, accept, reject)`** instead of a C++ ternary, which
  dxc rejects for vector conditions (`select(a, b, a > b)` from WGSL, and the GLSL corpus's `bool-select.frag`).
  Rust naga's HLSL output has the same defect; the GLSL text gate records the deliberate deviation.
- **The SPIR-V backend takes the result type of `length`, `distance` and `determinant` from the operand**, so
  f64 shaders produce valid SPIR-V (the result was hard-coded f32; card P1-SPV-023).
- **The GLSL frontend can no longer be made to exhaust the process by untrusted input.** Three recursion
  paths are bounded: `#if` expressions (4096 levels), operator chains in the lowering (the parser reads chains
  in loops and only now the lowering counts its depth against `maxExprDepth`), and macro expansion through
  function-like arguments (`maxExpansionDepth` used to be reset to 0 when an argument was pre-expanded — 63 KB
  of source reached 7.1 GB of memory and 300 KB was an out-of-memory kill). The preprocessor's token budget
  now charges every token it produces, including the ones that land in macro-argument slices.
- Error reporting builds one line index per parse (`ir.SourceLines`) instead of rescanning the source per
  diagnostic: 100k `#error` diagnostics over a 1.4 MB source report in well under a second instead of 8.2 s.
- `naga.Compact` no longer keeps a global variable or function alive through an expression no statement
  reaches (the GLSL frontend leaves such dead references in the entry point's arena — an unused push constant
  stayed in every output), and traces the type graph from the used handles, so a type reachable only from an
  unused type goes with it. Named types stay under both keep values: our typifier resolves the predeclared
  modf/frexp result structs by name, so removing them broke compaction of any shader that uses `modf` or
  `frexp` (card P2-IR-034 tracks the model that removes the exception).
- The validator accepts duplicate function names and duplicate struct member names, as Rust naga's validator
  does: GLSL overloads share a function name, and the GLSL entry-point wrapper flattens an output array under
  the variable's own name.
- The WGSL frontend reports a redeclaration of a module-scope name or of a struct member as an error, as Rust
  naga does; that rule used to live in the validator.

## [0.22.1] - 2026-11-14

The SPIR-V input frontend's Phase 3 follow-ups: a store through a row-major matrix member is translated instead of
refused, a projected sample of an arrayed image takes the array layer and the projection from the right components,
the storage-expression budget counts every expression it charges for, and the post-parse errors report the
declaration they refuse.

### Added

- **`spirv.Parse` translates a store through a row-major matrix member** (P3-SPVIN-007), where it used to refuse
  one: the memory of a row-major matrix holds the transpose of the value the shader sees, so a whole-matrix store
  writes `Transpose(value)`, a column store becomes one store per component, and a single element is written
  through the reversed access indices — element `[c][r]` of the SPIR-V matrix is IR element `[r][c]`. The
  translation follows the SPIR-V spec (`RowMajor`, `OpStore`); Rust naga writes the value untransposed, so a
  shader does not read back what it wrote, and there is no Rust output to compare with. A store also invalidates
  the value the load path side-loaded, so an `OpLoad` after an `OpStore` through the same or an aliasing pointer
  reads the memory again instead of the pre-store value. Two shapes stay refused with their own errors: a whole
  array of row-major matrices (every element would need its own transpose, which a pointer to the array cannot
  express) and a matrix that is not square (the transpose maps the two layouts onto each other only when the row
  and column counts are equal; the load path keeps the shape Rust naga produces there). New corpus fixtures
  cover a column store, an element store and a whole-matrix store with a read-back.

### Fixed

- **A projected sample of an arrayed image** (P3-SPVIN-004): `OpImageSampleProj*` on an arrayed image takes the
  coordinate `(s, t, layer, q)` — the array layer is the component before the projection, which is the last
  one (SPIR-V spec, `OpImageSampleProj*`). The frontend read the projection from the layer's position and
  produced no array layer at all, so both were wrong; the depth reference of a projected comparison divided by
  the same wrong component. Rust naga has the same shape — its `extract_image_coordinates` comment says arrayed
  images "can't be Proj" — and no GLSL or WGSL producer reaches it (`textureProj` has no array-sampler
  overload).
- **The storage-expression budget counts every expression a function's arena starts with** (P3-SPVIN-005): the
  sampler half of each combined image sampler is appended to every function's arena, and the budget did not count
  it, so the enforced bound sat below the documented `maxStorageExpressions`. The count includes it now, and a
  test pins both sides of the boundary with 1,024 combined samplers.
- **The post-parse phases report the declaration they refuse** (P3-SPVIN-006): a combined-sampler binding another
  resource already uses, an atomically accessed global with an initializer, and a resource sampled both ways
  returned errors with `ParseError.Offset` 0. They now carry the byte offset of the variable declaration, and
  every other post-parse phase routes its error through the position parsing ended at instead of returning it
  bare.

## [0.22.0] - 2026-11-14

The SPIR-V input frontend gains the things the 0.21.12 notes said were still to come: row-major matrix members
(reads; a store through one is refused with a clear error until the spec-correct store lands, P3-SPVIN-007),
SPIR-V input on the command line, the Coherent/Volatile memory decorations end to end — the SPIR-V frontend, the
WGSL attributes, the writers and the validator's capability model — and the empty-name distinction. So the
recorded limits on row-major access, memory decorations, `nagac --from-spirv` and empty names no longer hold.
The projective sample of an arrayed image still drops the projection term and the array layer (P3-SPVIN-004).

### Added

- **`ir.NamePresence` and the `NamePresent` fields** (P3-IR-033): every entity Rust naga keeps as
  `Option<String>` — global variables, functions, function arguments, local variables, struct members, types,
  constants, overrides — now records whether a name exists but is empty, and the MSL, HLSL, GLSL and SPIR-V
  writers tell the two empty cases apart as Rust does (a present empty name sanitizes to `unnamed`, an absent
  one takes the entity's fallback). `TestSPVTextReference` matches all 16 Rust MSL/HLSL goldens byte for byte;
  the four that were pinned as deviations are gone. Public API: eight additive `NamePresent` fields, the
  `ir.NamePresence` accessor, and the validator rule that rejects a set bit on a non-empty name.

- **`spirv.Parse` reads row-major matrix members** (NAGA-FEAT-001): an access chain that reaches a `RowMajor`
  matrix member side-loads the transposed value — Rust naga's `lookup_load_override` — and the load of that
  pointer yields it instead of reading the column-major layout. Covers the member itself, a column inside it,
  and an element of an array of row-major matrices. Loading the whole array of row-major matrices keeps Rust's
  plain-load behaviour (its `Pending` override is unused there), pinned by a test that names it. Reads work;
  a store through a row-major matrix is refused with a clear error (`a store through a row-major matrix is not
  supported`): the IR has no transposed store, and Rust naga writes it untransposed, a miscompile rather than a
  behaviour to port (card P3-SPVIN-007). A column index that is not a constant inside a row-major matrix is
  refused (`invalid access`): the IR has no dynamic transposed access, and Rust's frontend requires the constant
  too.
- **`nagac -from-spirv` and `-backend`**: the command reads a SPIR-V binary through `spirv.Parse` and emits
  SPIR-V (the default), MSL, HLSL or GLSL; WGSL input can target the same backends. Both frontends share the
  parse, validation and pipeline-constants path, and the terminal guard now covers only the binary output. The
  end-to-end test compiles WGSL to SPIR-V, feeds the binary back through `-from-spirv` into every text backend,
  and covers a truncated binary, an unknown backend and the terminal rule.
- **`ir.GlobalVariable.MemoryDecorations`** with the `ir.MemoryCoherent`/`ir.MemoryVolatile` flags
  (P2-SPVIN-001): the SPIR-V frontend keeps the Coherent and Volatile decorations it used to drop, the SPIR-V
  writer emits them again, and the validator requires the storage address space and the new
  `valid.CapMemoryDecorationCoherent`/`valid.CapMemoryDecorationVolatile` capabilities with Rust naga's error
  texts. Public API additions: the `MemoryDecorations` field on a public IR type, and the two capability
  constants.
- **`@coherent` and `@volatile` travel from WGSL to every writer**: the WGSL frontend keeps the attributes in
  `GlobalVariable.MemoryDecorations` (it used to parse and drop them), the MSL writer emits `coherent device`,
  HLSL `globallycoherent`, GLSL `coherent`/`volatile`, and the SPIR-V writer emits both decorations, as Rust
  naga's writers do. The validator's capability model reads the field, so `MissingCapabilities` is honest, and
  the backend supported lists mirror Rust's: MSL and HLSL allow Coherent only, so a volatile module is refused
  for them; GLSL and SPIR-V allow both, and DXIL lists neither, so a module carrying either decoration is
  refused there until it gets a lowering (card P3-DXIL-114; the two corpus entries are recorded as known
  failures).
- **`nagac -capabilities`**: the input is validated against a comma-separated list of Rust capability flag names
  (`all` by default, as Rust's CLI), and text backends intersect it with their supported list, so a module the
  target cannot express is refused before its writer runs. The command also prints the frontend's warnings and a
  SPIR-V parse error's byte offset.
- **Row-major corpus with Rust outputs** (P3-TEST-018): five SPIR-V fixtures — a member read, a column read, an
  element of an array member, the whole array passed to a function, and the refused store — with Rust naga's MSL,
  HLSL and GLSL outputs as goldens. `TestRowMajorCorpus` compares all three text backends byte for byte after the
  expression-name normalization, and pins the store's refusal as that fixture's expected result (P3-SPVIN-007).
  Sources, the exact `glslc` command and the driver's options: `snapshot/testdata/rust-derived/row-major/PROVENANCE.md`.

### Fixed

- **Restrict bounds clamping skips a constant index in bounds** (found by the row-major corpus): the MSL writer
  clamped a dynamic index expression whose value was a constant — a literal, a module constant or a scalar zero
  value — even when it was provably in bounds, writing `m.inner[metal::min(unsigned(1), 1u)]` where Rust naga
  writes `m.inner[1]`; when the length was resolved only by walking the access chain (a row-major member), the
  clamp was added unconditionally. The decision now resolves the index the way Rust naga's `access_needs_check`
  does and clamps with the resolved length.

## [0.21.12] - 2026-11-13

A patch with the rest of the SPIR-V input frontend — structured control flow and calls, images and sampling,
atomics, subgroups and the combined image sampler split — and the MSL/HLSL writer fixes the new text reference
found. The frontend is not complete, and this release does not claim it is: row-major matrix access is refused,
a projective sample of an arrayed image drops the projection term and the array layer, Coherent and Volatile are
dropped (the IR has no memory decorations), an empty global name is indistinguishable
from an absent one (P3-IR-033), and `nagac --from-spirv` is still to come; the MINOR release comes when those
land. The writer fixes change generated MSL/HLSL text for existing WGSL input too — names and formatting as well
as goldens.

### Added

- **`spirv.Parse` reads images, sampling, atomics, subgroups and combined image samplers** (NAGA-FEAT-001,
  Phase 3): `OpTypeImage`/`OpTypeSampler`/`OpTypeSampledImage` uses, the whole `OpImageSample*` family
  (projection, depth reference, gather, bias, level, gradient and constant offset), `OpImageFetch`,
  `OpImageRead`, `OpImageWrite`, the `OpImageQuery*` family, and sampling through a binding array; atomics on
  plain integers, with Rust naga's atomic type upgrade — the globals and struct fields an atomic instruction
  reaches get an `Atomic` leaf type after parsing, and compare-exchange builds the predeclared
  `__atomic_compare_exchange_result<T>`; the `GroupNonUniform*` ballot, reduction, scan, broadcast, shuffle and
  quad-swap operations; and the combined image sampler glslc emits, `ParseOptions.CombinedImageSampler` and
  `ParseOptions.SamplerBindings` deciding how a variable of that type splits into an image and a sampler global
  (design §12), with `ParseInfo.CombinedSamplers` reporting each split. A sampler or image used only for
  comparison sampling gets the depth-comparison type, one used both ways is refused; a texture or sampler
  passed to a helper function carries its sampling there and back to the caller's global, as Rust naga's
  `parameter_sampling` does. All 33 modules of the Rust SPIR-V corpus now parse into IR that validates; the
  WGSL corpus round trip through our own SPIR-V writer rises to 132 of 172 shaders. Where Rust naga builds IR its own typifier rejects, this frontend does not: an
  `OpImageQuerySize` on an arrayed image recomposes the extended size SPIR-V asks for, a gather on a depth image
  is not splatted, and a texture coordinate of neither scalar nor vector type is an error rather than a panic;
  `OpCompositeInsert` is bounded (the IR rebuilds the composite, and a nested insert over a large one would
  otherwise build an IR far larger than the module).
- **Text reference for the SPIR-V corpus**: `TestSPVTextReference` writes MSL and HLSL for every module of the
  Rust SPIR-V corpus and compares with Rust naga's goldens — 12 of 16 byte-identical after normalizing the
  `_eN` expression names, which follow the frontend's expression arena; the 4 that differ do so for one recorded
  reason (card P3-IR-033). The goldens are the pinned Rust naga corpus's own reference outputs, vendored with
  their checksums.
- **`backend.EntryPointResultStructName`** — the fallback name Rust naga's namer gives an anonymous entry point
  result struct (`VertexOutput`, `FragmentOutput`, `ComputeOutput`; false for task and mesh, where Rust's namer
  is unreachable). Exported so the MSL and HLSL writers share one implementation instead of duplicating the
  table; it moves to an internal package with the next change that touches it.
- **`spirv.Parse` reads structured control flow, phis and function calls** (NAGA-FEAT-001, Phase 2):
  `OpSelectionMerge`, `OpLoopMerge`, `OpBranch`, `OpBranchConditional` and `OpSwitch` become `If`, `Loop` (with
  `break if` where the back edge is conditional), `Switch`, `Break` and `Continue`; `OpPhi` becomes a local
  variable stored on each incoming edge; `OpFunctionCall` becomes a `Call`. Functions are ordered callees first
  by the same topological sort of the call graph Rust naga uses, so the IR's function order matches Rust's, and
  a recursive call is refused as in Rust. Input Rust naga panics on or turns into IR its validator rejects is a
  `*ParseError` here: an undefined label or callee, a call that does not match the callee's type, a function
  defined twice, a conditional branch back to a block already placed, a branch to a loop's merge block from
  outside the loop, a return inside a continuing block. Two valid shapes the IR cannot express are refused with
  a `*ParseError` that names them, where Rust naga builds wrong IR or fails: a switch case that branches to the
  merge block of the loop around the switch (Rust makes it a switch `break`, so the loop never exits), and a
  loop whose merge block comes before its continue construct. Where Rust naga miscompiles, we do not: a switch
  literal that shares the default's target runs the default body (Rust runs the next case); a case or the default
  that branches into another case, with statements on the way, falls through into it, because the cases are
  ordered by their fall-through edges and the default moves before the case it falls into (Rust keeps the default
  last, so the statements of the case it falls into, or of the default a case falls into, are lost or the wrong
  case runs); a conditional branch from a case into the next case falls through too (Rust's `if` arm takes that
  case's block). A case or the default that is a loop header keeps its loop: the back edge to the header is not a
  fall-through. Fall-through the IR cannot express by case order is a `*ParseError`: two cases falling into one,
  a cycle, a branch into another case from inside a construct nested in a case, a selection, switch or loop nested
  in a case that merges at another case, a conditional branch into two cases, and a default at the enclosing
  loop's continue target, each of which spirv-val rejects too; and
  `OpLogicalAnd`/`OpLogicalOr` on bool vectors become the componentwise `And`/`InclusiveOr` (Rust emits
  `LogicalAnd`/`LogicalOr`, which its own validator rejects). Control flow nests at most 128 levels and types,
  pointers included, at most 64; both limits are checked where the input declares them. When Phase 2 landed, 16
  of the 33 Rust SPIR-V test modules parsed and validated, and 91 of the WGSL test shaders round-tripped through
  our SPIR-V writer and back.

### Fixed

- **MSL and HLSL: output for SPIR-V input now matches Rust naga's, found by the new text reference.** MSL wrote a
  barrier's memory-space calls in its own order where Rust writes storage, workgroup, subgroup, texture (visible
  only when one barrier names several memories, which WGSL never produces); MSL wrote an entry point's input
  aliases before the private globals and local variables, where Rust writes private globals, aliases, locals;
  both namers called an anonymous entry point result struct `type_N` instead of Rust's
  `VertexOutput`/`FragmentOutput`/`ComputeOutput`; the HLSL namer numbered anonymous types and named unnamed
  functions and globals by handle (`type_4`, `function_0_`, `global_0_`) where Rust numbers them by naming order
  and falls back to `type`/`function`/`global`; a subgroup compute entry point's `SV_GroupIndex` member was
  hardcoded `__local_invocation_index` instead of the namer's name; the HLSL writer appended a `return;` to a
  void function whose IR has none, and left a blank line where a module has no named constants. WGSL output
  changes in two places, both now matching Rust: an entry point that has private globals and varying inputs
  declares the private globals before the input aliases, and the subgroup member is named by the namer.
- **MSL and HLSL: a fall-through switch case with statements keeps them.** MSL wrote only the label of such a
  case and dropped its body; HLSL wrote C fall-through, which FXC does not support. Both now match Rust naga: MSL
  writes the body in braces without `break`, HLSL writes the case's body followed by the bodies of every case it
  falls into, each in its own scope, then one `break`. WGSL never produces such a case (its fall-through cases are
  empty), so WGSL output is unchanged; the SPIR-V frontend does.

## [0.21.11] - 2026-11-13

### Added

- **`spirv.Parse` reads a SPIR-V binary and lowers it to IR** (NAGA-FEAT-001, Phase 1): the second input path after
  WGSL, ported from Rust naga's `front::spv` on the generated `spvenums` package. This phase reads the header and
  the module sections, every type the IR has (scalars, vectors, matrices, arrays, runtime arrays, structs, images,
  samplers), constants and overrides, decorations (resource bindings, built-ins, locations, layout, storage
  access), global variables, and straight-line function bodies: loads and stores, access chains, the arithmetic,
  comparison, logical and conversion instructions, the `GLSL.std.450` math functions and derivatives. Each entry
  point gets Rust's wrapper: inputs are copied from the arguments into the private globals the parsed function
  reads, outputs are loaded and returned, unwritten built-in outputs get Rust's default values, and the Y of a
  `Position` output is negated unless `ParseOptions.KeepCoordinateSpace` is set. `ParseOptions` also carries
  `AllowUnknownCapabilities`; `ParseInfo` reports warnings. Modules are not compacted, as in Rust: the result
  validates and every backend accepts it as parsed. The remaining phases — structured control flow and calls,
  images, sampling and atomics, the combined image sampler split, `nagac --from-spirv` and fuzz — follow as their
  own changes; an instruction outside the implemented set is a `*ParseError` that names it, never silent output.
- **`ir.BuiltinValue` gains the five built-ins the SPIR-V frontend produces** (P1-IR-031): `BuiltinBaseInstance`,
  `BuiltinBaseVertex`, `BuiltinCullDistance`, `BuiltinPointCoord` and `BuiltinWorkGroupSize`, appended after
  `BuiltinBarycentricNoPerspective` so every existing value is unchanged, with names for error messages
  (`BuiltinValue.String`). WGSL cannot spell them; the SPIR-V frontend maps them from their `BuiltIn` decorations.
  The validator checks their stage, direction and type as Rust naga does (BaseInstance/BaseVertex a vertex input
  of u32, CullDistance a vertex or mesh output array of one to eight f32, PointCoord a fragment input of
  vec2<f32>, WorkGroupSize a compute-like input of vec3<u32>). `valid.CapCullDistances` (bit 8, Rust's
  `CULL_DISTANCE`) gates `@builtin(cull_distance)` the way `CapClipDistances` gates clip distances.
  Backend support, each following Rust naga: SPIR-V maps BaseInstance/BaseVertex (BuiltIn 4425/4424 with
  `DrawParameters` and `SPV_KHR_shader_draw_parameters`), CullDistance (4) and PointCoord (16); MSL names
  BaseInstance (MSL 1.2), BaseVertex, PointCoord and WorkGroupSize and refuses cull distances as Rust does; HLSL
  and DXIL map cull distances to `SV_CullDistance` (DXIL through the same two-element signature split as
  `SV_ClipDistance`) and refuse the other four; GLSL names all five and requests `GL_EXT_clip_cull_distance` for
  cull distances. Two limits, both deliberate: `@builtin(workgroup_size)` is refused by the SPIR-V backend,
  because SPIR-V decorates it on a constant and the interface-variable form Rust writes is rejected by
  spirv-val; and `@builtin(cull_distance)` is not reachable through any backend yet, because every backend's
  capability gate refuses `CULL_DISTANCE`, as Rust's does — the writer mappings are in place for the SPIR-V
  frontend phase, which enables the capability together with end-to-end tests. A built-in a backend cannot
  express is refused with an error naming the entry point and the built-in; the old silent stand-ins (`""`,
  `gl_UNKNOWN`, `SV_Unknown%d` and the arbitrary-semantic fallback) are gone.

### Changed

- **The validator accepts unnamed struct members** (NAGA-FEAT-001): an empty member name is an unnamed member, which
  the SPIR-V frontend produces (`StructMember.name` is `None` in Rust naga) and every backend already names for
  itself (`member`, with the namer's suffix); unnamed members take part in no duplicate-name check. The WGSL
  frontend names every member it creates.
- **The SPIR-V enums are generated from the vendored grammar** (P2-SPV-021): `Op`, the operand kinds,
  capabilities, decorations, built-ins, execution models and modes, storage classes and the GLSL.std.450
  instructions now live in `spirv/internal/spvenums`, generated by `go generate` from the vendored SPIR-V
  headers and checked by a drift test. The backend and the upcoming SPIR-V frontend share one set instead of
  two hand-kept copies; the SPIR-V output is byte-identical (goldens and `TestSpirvValBinarySummary` green).
  Internal package, no public API change. The generation also corrected the task-payload storage class: the
  hand-kept constant said 5328, which the specification assigns to `CallableDataKHR`; the grammar gives
  `TaskPayloadWorkgroupEXT` = 5402, now pinned by a test.

### Removed

- **`wgsl.Diagnostic` and `wgsl.Label` are removed** (NAGA-FEAT-001): `frontend.Diagnostic` and
  `frontend.Label` replace them, in a new public `frontend` package that also holds the combined image sampler
  vocabulary (`CombinedImageSamplerPolicy`, `SamplerBindings`, `CombinedSampler`) the SPIR-V and GLSL frontends
  share. Breaking, pre-v1.0: a caller names `frontend.Diagnostic` in `wgsl.ParseInfo.Warnings` and
  `frontend.Label` in `wgsl.ParseError.Labels`.

### Fixed

- **SPIR-V: a switch whose every case ends in `break` no longer drops the code after it.** A silent Vulkan/SPIR-V
  miscompile, present since v0.15.0. The shape: a `switch` where no case, `default` included, falls off its end,
  every case ends in `break`, `return`, `continue` or `discard`, and at least one ends in `break`, followed by any
  statement:
  `switch x { case 1: { b[1] = 20; break; } default: { b[1] = 40; break; } } b[1] = 50;`. The writer counted a
  case ending in `break` as leaving the switch for good, so it made the switch's merge block `OpUnreachable` and
  wrote nothing after the switch; here the store of 50 was missing, and inside a loop the rest of the loop body
  after the switch was missing. spirv-val accepted the module. A `break` in a switch case leaves only that switch,
  so the merge is now unreachable only when every case ends in `continue`, `return` or `discard`, and Rust naga's
  output matches (it always continues in the merge block). A switch with a case that falls off its end without
  `break` was not affected (WGSL cases may omit the final `break`), nor were the MSL, HLSL, GLSL and DXIL
  backends. From SPIR-V input the shape reaches this writer once the SPIR-V frontend reads control flow in a
  later phase: it ends every case that does not fall through with `break`.
- **MSL, HLSL and GLSL write an unnamed constant's value in place** (NAGA-FEAT-001, unreleased Phase 1): a SPIR-V
  input that used an `OpConstant` without an `OpName` gave text that referred to a constant it never declared
  (`use of undeclared identifier 'const_type_0_2'`). The writers now write the value, as Rust naga does for an
  unnamed constant. WGSL constants are always named; their output is unchanged.
- **HLSL: `asinh`, `acosh` and `atanh` compile.** HLSL has no such intrinsics, so a shader that called them gave
  HLSL that dxc and FXC refuse. They are now written as `log(x + sqrt(x * x ± 1.0))` and
  `0.5 * log((1.0 + x) / (1.0 - x))`, as Rust naga writes them. The DXIL backend still refuses these functions
  with an `unsupported unary math function` error; that is tracked separately.
- **WGSL: out-of-range integer literals, repeated attributes and unterminated block comments are errors**
  (P1-WGSL-113, P1-WGSL-114, P3-WGSL-115). Three inputs the WGSL spec makes shader-creation errors were accepted,
  two of them changing the program silently:
  - an integer literal outside its type's range was clamped (`3000000000i` became 2147483647, `@group(4294967297)`
    became 4294967295). It is now refused with Rust naga's message, `numeric literal not representable by target
    type`, for every suffix; an attribute argument past u32 is refused as the next entry describes. This includes `-2147483648i`: the literal `2147483648i` is not an i32 before the minus applies (the spec
    and Rust naga agree). The valid spellings of i32's minimum are `i32(-2147483648)` (an abstract literal
    converted to i32) and `-2147483647i - 1`.
  - an attribute repeated on one declaration (`@group(0) @group(1)`) was accepted with the last value winning; it
    is now Rust's `repeated attribute` error. `@diagnostic` may still repeat, as the spec allows. The check runs
    before the attributes are collected, so a source made of repeats no longer amplifies into a large AST.
  - a block comment left open at the end of the source was accepted; it is now `unterminated block comment`, at
    the opening `/*`.
- **WGSL: attribute arguments are const-expressions, and unknown attributes are errors.**
  - `@group`, `@binding`, `@location`, `@blend_src`, `@id` and the `binding_array` size are evaluated as Rust
    naga's `const_u32` does: any const-expression of a concrete integer scalar, so `@group(0u)`, `@binding(0x1)`,
    `@location(1u)` and `binding_array<T, 4u>` are accepted again. A named constant (`@group(A)`) used to be
    dropped silently, losing the binding; it now gives its value. A negative, float or non-constant argument is
    refused with Rust's messages (`must be non-negative (>= 0)`, `must be a const-expression that resolves to a
    concrete integer scalar`), and a binding-array size of zero or below with `array element count must be positive
    (> 0)`.
  - `@id` dropped its parse error, so `@id(70000)`, `@id(0x10)` and `@id(5u)` left the override without a pipeline
    ID. Hex and suffixed IDs are accepted, and an ID above 65535 is Rust's `pipeline constant ID must be between 0
    and 65535 inclusive`.
  - An attribute name the parser does not know was accepted and ignored, and a source of many distinct unknown
    names (`@a0 @a1 …`, 8.9 MB) allocated about 1 GB. It is now Rust's `unknown attribute` error, at the first
    one.
- **SPIR-V frontend: four defects in hostile or unusual input.**
  - An `OpVectorShuffle` with five or more components panicked `spirv.Parse`. The swizzle keeps the first four
    components, as Rust naga does; a shuffle whose result type is not a vector is refused.
  - Every function's expressions start with one per global and constant, as in Rust naga, so a 208 KB module of
    4,000 constants and 4,000 functions built 16M expressions. The total over all functions is now capped at
    1,048,576 and a module past it is refused at the function that crosses it.
  - The default interpolation of an entry point's inputs and outputs was written through the binding the variable
    and its struct type share: an input used by a fragment entry point and then by a vertex one gave the vertex
    argument perspective interpolation. The binding is copied first, as in Rust naga.
  - A vector `OpSMod` converted its operands with the vector's byte size as the scalar width and failed
    validation. It now uses the scalar width (Rust naga has the same defect).
- **The SPIR-V capability table is regenerated from vendored headers and diffed in CI** (P2-SPV-020).
  `internal/spvnames` now carries the headers its table was generated from — `spirv.h` and
  `spirv.core.grammar.json` of SPIRV-Headers `vulkan-sdk-1.4.341.0` with the upstream LICENSE, a PROVENANCE.md
  and a manifest under `testdata/upstream/` — and `TestTableMatchesVendoredHeaders` regenerates `table.go` from
  that copy and fails on any difference, on every OS and for contributors. The generation and the
  grammar-vs-`spirv.h` cross-check moved into `internal/spvnames/gen`, so the test runs exactly the code
  `go generate ./internal/spvnames` runs; the generated header now names the headers revision it came from.
- **MSL: the packed-vec3 cast scalar comes from the member that packs, and a malformed pointer cannot panic the
  component-store detector** (P2-MSL-107, LOW-3/LOW-4 of the v0.21.10 review). `writeBitcastOperand` and
  `writeWrappedBinaryOperand` fell back to `metal::float3(...)` when the operand's resolved type was not a vector;
  the scalar now comes from `shouldPackMember`, the predicate that decides the packing, as Rust's
  `get_packed_vec_kind` does. No valid IR changed, so no golden moved. `threadgroupVectorComponentStore` reads the
  workgroup vector type only after checking the handle against the type arena, like its neighbour guards, with a
  test that reaches the branch. The `workgroup-uniform-load-atomic.metal` deviation note now names the
  ReadZeroSkipWrite fallback difference (`DefaultConstructible()` instead of the type's oob local), which no corpus
  run exercises.
- **DXIL: `clip_distances` arrays of five to eight distances write their second signature element** (P1-DXIL-082).
  D3D carries at most four clip distances per `SV_ClipDistance` element, so an `array<f32, N>` with N > 4 now
  splits into `SV_ClipDistance0` (four channels) and `SV_ClipDistance1` (the rest) in the whole pipeline: the OSG1
  signature, PSV0, the entry-point metadata, `dx.viewIdState` and the `storeOutput` calls. The layout is DXC's own
  two-output form (`float4 c0 : SV_ClipDistance0; float c1 : SV_ClipDistance1`), checked against a `dxc -dumpbin`
  of that shader; every N from 1 to 8 passes IDxcValidator for both the constructor and the local-variable return.
  A ninth distance is refused as unsupported — WGSL caps `clip_distances` at eight and D3D has two elements.
- **HLSL: the safe `naga_div` guard is the only implementation, and a test pins it** (P1-HLSL-038). The writer
  already selected the safe divisor for run-time integer division — `lhs / (((lhs == MIN) & (rhs == -1)) | (rhs == 0) ? 1 : rhs)`,
  which gives the WGSL results (`e1 / 0 == e1`, `INT_MIN / -1 == INT_MIN`) exactly as Rust naga's HLSL writer does.
  The unsafe form, `b != 0 ? a / b : 0`, survived in an uncalled copy in `functions.go` and a flag-gated block that
  nothing set; both are removed with the tests that pinned that text, so a future re-wiring cannot reintroduce the
  wrong value. `TestE2E_IntegerDivisionGuard` asserts the emitted guard for both scalar kinds and fails on the old
  form. The readback case `integers/div-guard-rt` runs the guarded cases on a GPU: i32 `5 / 0`, `-5 / 0`,
  `INT_MIN / -1` and u32 `5 / 0`.
- **HLSL: 2-row matrices in uniform buffers take Rust naga's wrapped layout** (BUG-UNIFORM-MAT2-001). A `matCx2`
  in a `cbuffer` is a struct of column vectors (`__mat4x2_f32`), and the writer now uses Rust's names and access
  shapes: a constant column is member access (`u_am[0]._0`), a run-time column goes through
  `__get_col_of_mat4x2_f32(u_am[i], idx)`. Before, an element of a uniform array was indexed as `u_am[0][0]`, which
  HLSL rejects — DXC: "type 'const __mat2x2' does not provide a subscript operator" — so such shaders did not
  compile at all. The wrapper now covers `matCx2<f16>` too (`__mat4x2_f16`, `half2` columns) instead of declaring
  it `row_major`, and a store of a struct's f16 matrix member into a storage buffer writes its columns instead of
  dropping them. The `access`, `mat_cx2` and `mat_cx2_f16` HLSL goldens are byte-identical to Rust's.
- **HLSL: the mesh-shader built-ins no longer borrow `SV_Position`** (BUG-HLSL-BUILTIN-SEMANTIC-001). An unmapped
  built-in used to get `SV_Position`, so `triangle_indices`, `vertices`, `primitives`, `vertex_count`,
  `primitive_count`, `point_index`, `line_indices` and `mesh_task_size` produced fields with a semantic HLSL does
  not define for them. `BuiltInToSemantic` now returns both the semantic and whether HLSL can express the built-in,
  as Rust naga's `BuiltIn::to_hlsl_str` does: `cull_primitive` gets `SV_CullPrimitive`, the virtual mesh built-ins
  get no semantic at all, and `point_size`/`draw_index` stay a loud compile error. The mesh-shader HLSL output still
  differs from Rust where the mesh entry-point writer is not ported (upstream a53ffffe); those deviation entries now
  belong to PARITY-UPSTREAM-001.
- **GLSL: a `sample_mask` output is written to `gl_SampleMask`, not `gl_SampleMaskIn`** (P1-GLSL-006). The writer
  named the input variable for both directions, so the assignment went to the input built-in — glslangValidator:
  "'gl_SampleMaskIn' : required extension not requested". Both GLSL built-ins are `int` arrays while WGSL's
  `sample_mask` is `u32`, so the generated code converts at the use site (`uint(gl_SampleMaskIn[0])` on the read,
  `gl_SampleMask[0] = int(...)` on the write); without them a GLSL 4.30 fragment shader with these built-ins does
  not compile either.
- **GLSL: integer division and remainder select a safe divisor** (P1-GLSL-009). GLSL leaves `x / 0`,
  `INT_MIN / -1` and their remainders undefined, while WGSL defines them: `x / 0 == x`, `INT_MIN / -1 == INT_MIN`,
  and the remainder is 0 in both cases. The writer now emits typed `naga_div` / `naga_mod` overloads for exactly
  the operand types a shader uses (scalars and vectors, signed and unsigned), as Rust naga's HLSL and MSL writers
  do; Rust's GLSL writer emits a bare `/`. The helpers are emitted only when the module needs them.

## [0.21.10] - 2026-11-11

### Fixed

- **`cmd/spvdis` and the snapshot diagnostics now share one complete capability-name table** (P2-SPV-019). The names
  lived in two copies, in `cmd/spvdis` and in the snapshot tests, and the duplication is what let them drift; a
  single `internal/spvnames` table now serves both — 280 capabilities with 50 aliases, generated from the SPIR-V
  grammar and checked name by name against `spirv.h` of the same headers package. `spvdis` names every capability of
  the specification instead of printing a number for the ones the old 96-entry tables lacked.
- **A capability name in a Rust test parameter that the table does not know is an error** (P2-SPV-019). It was
  dropped silently, which left `AllowedCapabilities` unset and compiled that shader with every capability allowed, so
  the corpus proved nothing about it. The error names the `.toml` file and the name; `MeshShadingEXT` (5283) and
  `RayTracingKHR` (4479) now resolve to the capabilities Rust uses.
- **MSL: a run-time component store into a workgroup vector was lost on the Apple Paravirtual Metal device**
  (P1-MSL-106). The readback case `vars/workgroup-split-rt` read the vector as 0 in every lane there, while the
  shader's `workgroupBarrier()` was present, WGSL makes an index store touch only that component's memory
  locations, and our MSL matched Rust naga and Tint — the device's compiler loses the store. The writer now emits
  the component store through a scalar pointer, `((threadgroup uint*)&c)[i] = v;`, for a workgroup vector and for
  a workgroup matrix column, keeping the chain's bounds-check rendering. Loads, static component stores,
  swizzle-assignment writes and every other address space are unchanged; no golden changes. The readback case's
  `knownFailures` entry is dropped: it passes on the Paravirtual device and on all ten local backend-adapter
  pairs (five adapters).
- **MSL: `workgroupUniformLoad` of an atomic copied the atomic object** (BUG-MSL-WGULOAD-ATOMIC-001). `uint x = wg;`
  copies an atomic, which MSL forbids; Rust naga loads through it with
  `metal::atomic_load_explicit(&ptr, metal::memory_order_relaxed)`, and the statement now goes through the same load
  path, bounds policy included, as an ordinary load.
- **MSL: a bitcast of a `packed_int3` struct member reinterpreted the packed value** (BUG-MSL-PACKED-BITCAST-001). A
  packed vec3 is 12 bytes where `metal::uint3` is 16, so `as_type` on the member is a Metal compile error; the
  operand is unpacked first, as Rust naga does (`as_type<metal::uint3>(metal::int3(in.chunk))`).
- **MSL: a fragment entry point with two returns declared `const auto _tmp` twice** (BUG-MSL-MULTI-RETURN-001) — a
  redefinition. The temporary's name now comes from the namer, as in Rust naga (upstream 0892b384), so the second is
  `_tmp_1`. The MSL deviation ledger drops from 48 to 45 entries across the three fixes.

## [0.21.9] - 2026-11-09

### Added

- **`spirv.Capability` names for the capabilities wgpu builds locally**: `CapabilityStorageImageWriteWithoutFormat`
  (56), `CapabilityDrawParameters` (4427), `CapabilityRayQueryKHR` (4472), `CapabilityDotProductInputAll` (6016)
  and `CapabilityDotProductInput4x8Bit` (6017). A test pins the five numbers to the SPIR-V specification.
- **`spirv.CapabilitySet`**, with `NewCapabilitySet` and `Has`; `spirv.Options.AllowedCapabilities` takes it. A
  plain `map[spirv.Capability]struct{}` value remains assignable, so existing callers do not change.

### Fixed

- **`spirv.Options.AllowedCapabilities` documented an error the code never made**: a capability outside the set
  was said to be an error. The set gates only operations that have a fallback (the packed dot-product polyfill);
  capabilities the module needs for its types, builtins and memory are declared whether or not the set lists
  them, as Rust naga's `capabilities_used` does — the set is not a rejection list.
- **`cmd/spvdis` and the snapshot test diagnostics printed wrong capability names**: from 26 the names were one
  low, and the 44xx/50xx/60xx entries were off by whole ranges (4437 for `StorageBuffer16BitAccess`, 5009 for
  `StencilExportEXT`, 6423 for `DotProductInputAll`). Every pair now matches `spirv.h`, and `RayQueryKHR`,
  `Int64ImageEXT`, `FragmentBarycentricKHR`, `DemoteToHelperInvocation`, `AtomicFloat32AddEXT` and the
  dot-product `6016`–`6019` are named. The SPIR-V golden dumps were regenerated: only the capability names
  changed, the binaries are identical.
- **Readback corpus: `vars/workgroup-split-rt` is a known failure for the `metal` backend on the Apple
  Paravirtual adapter.** The device's compiler loses a dynamic component store into a threadgroup `vec4`, so the
  case reads 0 where it expects the written values. The shader has its `workgroupBarrier()`; WGSL makes an index
  store write only its component's memory locations (the component-race rule is scoped to swizzle view writes);
  our MSL matches Rust naga and Tint. The entry carries P1-MSL-106 and is not a skip: a passing run is reported
  as an unexpected pass, so an Apple fix or a workaround is noticed.
- **`spirv/README.md`** still described the IR-to-SPIR-V translation as upcoming and carried a machine-specific
  GOROOT in its test snippet; both corrected.

## [0.21.8] - 2026-11-09

### Fixed

- **DXIL: a 32-bit storage element of more than four components was read with `dx.op.rawBufferLoad`, which
  needs shader model 6.2** (P1-DXIL-072). DXC writes `dx.op.bufferLoad`, one call per four components at a byte
  coordinate, at `cs_6_0`, and the emitter now does the same for every 32-bit element, so the 6.2 refusal is
  gone. A 64-bit element still needs 6.3: `rawBufferLoad`/`Store` take `i64`/`f64` only from 6.3, and the
  emitter writes native 64-bit values; DXC reaches 6.0 only by emulating every 64-bit operation with 32-bit
  pairs. P1-DXIL-047 and P2-DXIL-060 gain regression coverage for their local-aggregate probes, which the
  v0.21.1 aggregate work had already fixed.

- **WGSL: an integer division or remainder by a const-expression zero, and a const-expression shift amount
  at or above the bit width, were accepted** (P1-WGSL-101). WGSL §arithmetic-expr makes both
  shader-creation errors. The check lives in the WGSL lowerer, which knows the evaluation stage of every
  expression: a `let` is a run-time expression even when bound to a constant, and an override-expression is
  a pipeline-creation error at most, so both stay valid. Rust naga checks the same two rules in its
  validator, where a let bound to a constant looks like the constant and valid shaders are rejected; our
  check follows the spec for those cases. The messages are Rust's ("Division by zero", "Shift amount
  exceeds the bit width of Scalar(Scalar { kind: Uint, width: 4 })") and the note cites the spec section.
  Covers binary expressions, compound assignments and swizzle assignments.
- **WGSL: a function-scope `var` outside the function address space was accepted** (P2-WGSL-112). WGSL
  §var-decls: "Variables in the private, storage, uniform, workgroup, and handle address spaces must only be
  declared in module scope." A `var<workgroup>` inside a function body was lowered to a function variable, a
  silent semantic change, and such a variable also escaped the DXIL groupshared size limit, which sums
  module-scope variables. It is now rejected at parse time, as Rust naga does, with the same message and note;
  the error cites the spec section.

## [0.21.7] - 2026-11-08

### Fixed

- **DXIL: a bool local merged across branches was `phi i1`, or `alloca i1`, and both run wrong on WARP**
  (P2-DXIL-107, P2-DXIL-092). The short-circuit local of an `||`/`&&` chain meets at two if merges. Promoted to
  `phi i1` (v0.21.3) it made WARP, the D3D12 software adapter that GPU-less CI runners use, run neither arm's
  stores; kept in an `alloca i1` it ran right there, but D3D12's GPU-based validation dropped the stores, on the
  dispatch-indirect validation shader of gogpu/wgpu. The mem2reg pass now promotes bool locals as i32, the shape
  DXC's frontend gives them: each phi incoming is zero-extended at the end of the branch that produces it, and
  every load is the comparison with zero. The `||` chain emits `phi i32` with `zext i1 ... to i32` incomings and
  `icmp ne` at the use, and no `alloca i1`. Verified by running the shader on WARP and on an NVIDIA GPU with and
  without GPU-based validation: all four pass, where before the fix WARP failed without GPU-based validation on
  the `phi i1` shape and with it on the alloca shape. New readback case `flow/short-circuit-or-rt`.
  IDxcValidator corpus 238/267 entry points and DXC golden `diff=0` 113 are unchanged; line parity against DXC
  rises from 15442 to 15448 of 26521.

## [0.21.6] - 2026-11-08

A patch with the WGSL lexer's memory fix, the fragment position.w correction on D3D, and the DXIL and HLSL fixes
wgpu v0.34.11 needs. No IR change; the one public addition is a SPIR-V option.

### Fixed

- **WGSL: the lexer tokenized the whole source before parsing** (P1-WGSL-107). A 1 MB input held about 40 MB of
  tokens and allocated 200 MB in total, and a parse that failed early still paid for all of it. The lexer now
  streams one token at a time, with the parser keeping a one-token cursor and the parser-side template-list
  splitting unchanged. An early-refused 1 MB parse allocates about 9.7 KB (16 MB: 9.7 KB, against 3.35 GB), and a
  valid 1 MB module allocates a quarter less. Wall time still grows with the input: the parser's error recovery
  scans to the end of an input that has no declaration after the error.
- **HLSL and DXIL: a fragment shader's position.w read the clip w instead of 1/w** (P1-HLSL-037). WGSL defines the
  fragment position builtin's w as the reciprocal of the clip position, while D3D's SV_Position.w carries the clip
  w; a shader reading position.w got 3.4914 where Vulkan and GLES gave 0.2865. The position input is now
  initialized as `float4(pos.xyz, 1.0 / pos.w)` in HLSL, and DXIL inverts the loaded component. A deliberate,
  recorded deviation from Rust naga, which leaves it un-inverted; wgpu's DX12 readback passes with its exclusion
  removed.
- **HLSL: a storage store nested more than 20 statements deep was refused** (P2-HLSL-036). The guard used the
  emitted indentation as a recursion depth; WGSL allows brace nesting up to 127, and Rust naga has no such limit.
  The writer's own type-nesting recursion is counted separately, and the output is unchanged for every shader that
  compiled before.
- **DXIL: a compute built-in used as a run-time index into a local array failed with "function argument 0 not in
  value map"** (P1-DXIL-106). The liveness test looked only at emit ranges and missed the index chain reached
  through a store's pointer; it now uses the compiler's transitive expression liveness.
- **DXIL: more than 32768 bytes of workgroup storage compiled silently to a container D3D12 refuses**
  (P2-DXIL-105). `Compile` now refuses with `backend.ErrUnsupported` above 32768 bytes (28672 for mesh shaders),
  the limit DXC's validator enforces.

### Added

- **SPIR-V: `spirv.Options.DemoteToHelperInvocation`** (P2-SPV-015), an opt-in that writes WGSL `discard` as
  `OpDemoteToHelperInvocation`, so derivatives in the quad stay defined after a discard, as WGSL requires. Below
  SPIR-V 1.6 the module declares the `SPV_EXT_demote_to_helper_invocation` extension. The zero value keeps
  `OpKill`, Rust naga's behaviour; a decision on the default is tracked for v1.0.

## [0.21.5] - 2026-11-08

A patch with one security fix and the chain-limit fix announced as a known issue in 0.21.4. Everyone on an earlier
version should update: any version since 0.15.0 can be run out of memory by a few hundred bytes of WGSL.

### Security

- **WGSL: a chain of swizzles took work exponential in its length** (P1-WGSL-109). Lowering a multi-component swizzle
  lowered its base twice, so `v.wzyx.wzyx…` with n swizzles did 2^n work: 16 allocated 200 times more than 8, and 32
  of them, about 200 bytes of WGSL, ended the process with Go's fatal "out of memory", which cannot be recovered.
  The same held through a matrix column or a pointer (`m[0].wzyx…`, `(*p).wzyx…`). Affected since 0.15.0. Each base
  is now lowered once, so the work grows with the length of the chain; a test checks that for every chain the
  lowerer reaches through a reference. The advisory is published as GHSA-jjcr-w8qv-hvfq.

### Fixed

- **WGSL: long `else if` chains and deep expressions that Rust naga compiles were refused** (P1-WGSL-106, the known
  issue of 0.21.4). The limits added in 0.21.3 were Tint's: 127 statement levels, with each `else if` counted as a
  brace level, and expressions 512 operators deep. Rust naga bounds neither chain; its CLI (14328f4, 1 MiB main stack
  on Windows) compiles about 650 `else if` and 1500 unary minus before it overflows its own stack. The limits are now
  1024 statement levels (each `else if` still one level, but no longer one of the 127 brace levels, as in Rust) and
  4096 expression levels. The error texts keep their wording with the new numbers: `reached max expression depth of
  4096` and `statement nesting depth / chaining length exceeds limit of 1024` (code that matched `512` or `127` in
  them needs updating). The deepest shader they admit compiles through the validator and every backend in under a
  second with about 4 MiB of stack; a million-long chain is still one parse error.

### Documentation

- The input limits are documented: the nesting limits in the `wgsl.Parse` documentation (`naga.Compile` points to
  it), the DXIL entry-point size and variable-byte refusals in `dxil.Compile`, and all of them in SECURITY.md.

## [0.21.4] - 2026-11-08

A small patch with three fixes gogpu/wgpu ran into: two GLSL outputs that GL drivers rejected, and WGSL compound
assignment through a pointer parameter. It also adds a short acknowledgment of Rust naga and updates the README.

### Fixed

- **GLSL: a u32 mip level or sample was not cast to `int` in bounds-checked image loads** (P1-GLSL-013). Under the
  Restrict and ReadZeroSkipWrite `ImageLoad` policies, `clamp`, `textureSize`, `texelFetch` and the bounds-check
  comparisons got the unsigned value as is. GLSL has no implicit `uint` to `int` conversion, so drivers rejected the
  shader ("cannot convert from uint to int", "textureSize: no matching overloaded function"). This hit every
  `textureLoad` with a u32 level compiled with ReadZeroSkipWrite, which gogpu/wgpu uses on GL 4.30 and later.
  Unchecked already cast it. Rust naga has the same bug under Restrict and in the ReadZeroSkipWrite condition.
- **GLSL: `@builtin(primitive_index)` failed to compile on GLSL ES** (BUG-GLSL-PRIMITIVE-ID-001). `gl_PrimitiveID` is
  an `int`, and ES has no implicit conversion to the `u32` WGSL declares. It is now read as `uint(gl_PrimitiveID)`.
  Below ES 3.20 and GLSL 1.50 the output requires `GL_OES_geometry_shader` / `GL_ARB_geometry_shader4`, as Rust naga
  writes it.
- **WGSL: compound assignment through a pointer parameter was refused** (P1-WGSL-108). `*p += x`, `(*p)++` and the
  other compound forms, with `p` a function parameter of pointer type, failed validation with "Operation Add can't
  work with Pointer": the current value was not loaded through the parameter. The left side of an assignment is
  always a reference, so it is now always loaded, as Rust naga does. Local pointers (`let p = &v;`) were not affected.

### Documentation

- README: a short Acknowledgments section; the golden-output count is updated (914); two claims we cannot prove are
  removed; the note that SPIR-V is compared with Rust naga's by instruction counts is added. UPSTREAM records the
  design reference and the one file derived from Rust naga's code, with its MIT notice in
  `third_party/gfx-rs-naga/`.

### Known issues

- **WGSL: the chain limits added in 0.21.3 are stricter than Rust naga's** (P1-WGSL-106). A chain of more than 127
  `else if` and an expression deeper than 512 operators are refused. Rust naga 14328f4 accepts both, for example 500
  `else if` and 600 unary minus. No shader in the test corpora or in gg, g3d or ui comes near either limit; the
  deepest expression there is 72. The next patch moves the limits back to Rust's floor.

## [0.21.3] - 2026-11-06

A patch of fixes, mostly DXIL, found reviewing 0.21.2 and testing it on the GPU with gogpu/wgpu, plus three fixes for
untrusted shader input that could crash or stall the host process (see Security; every user that compiles shaders it
does not control should update). New, small API: each backend's `SupportedCapabilities()` and
`valid.MissingCapabilities`, WGSL `i16`/`u16`, GLSL `TranslationInfo.ClipDistanceCount`, and SPIR-V/MSL
`Options.SkipIntDivChecks`. `Compile` now refuses, with an error matching `backend.ErrUnsupported`, a module that
needs a capability the backend lacks; such modules used to compile into code no driver accepts.

### Added

- **GLSL: `TranslationInfo.ClipDistanceCount`** (P2-GLSL-012), Rust naga's `ReflectionInfo.clip_distance_count`. It is
  the N of the `out float gl_ClipDistance[N];` re-declaration a vertex entry point writes for
  `@builtin(clip_distances)`, and 0 for every other entry point. A GLES runtime needs it to `glEnable`
  `GL_CLIP_DISTANCE0` to `GL_CLIP_DISTANCE(N-1)`; the GLSL text does not say how many.
- **Backends declare the capabilities they support, and refuse the rest** (P2-API-005). `spirv`, `msl`, `hlsl`,
  `glsl` and `dxil` each get `SupportedCapabilities() valid.Capabilities` (Rust's `supported_capabilities`, plus
  `CLIP_DISTANCES` for HLSL which Rust leaves out; the DXIL list is ours), and `Compile` returns an error that wraps
  `backend.ErrUnsupported` and names the capability (`Capabilities(SHADER_FLOAT32_ATOMIC)`) for a module that needs one
  outside the list. With `Options.EntryPoint` set, only what that entry point's output holds counts: another entry
  point that needs a capability the backend lacks does not block it (MSL and HLSL write every function, HLSL every
  global too; SPIR-V, GLSL and DXIL write the functions and globals the entry point can use). GLSL and HLSL used to
  write `atomic<f32>` code no compiler accepts. New in `valid`:
  `MissingCapabilities(module, supported)`, a light walk (about 1% of a SPIR-V compile) and `Capabilities.String`.
  Also refused now, as Rust's lists say: early depth test in HLSL, MSL and DXIL (it was ignored), and binding arrays in
  GLSL. wgpu offers none of these on those backends.
- **SPIR-V and MSL: `Options.SkipIntDivChecks`** (P2-API-003), Rust naga's `emit_int_div_checks = false`. It writes
  integer `/` and `%` as raw `OpSDiv`/`OpUDiv`/`OpUMod` (SPIR-V) or the plain operators (MSL) instead of calling the
  guard helpers that make a zero divisor and `INT_MIN / -1` defined, as the WGSL spec requires. The zero value keeps
  the guards. Signed `%` in SPIR-V keeps its helper either way, as in Rust (`OpSRem` is poison for negative operands in
  Vulkan without `VK_KHR_maintenance8`). HLSL and GLSL have no such option in Rust and none here; DXIL is not covered
  yet.
- **WGSL: 16-bit integers `i16` and `u16` under `enable wgpu_int16`** (P2-WGSL-102), as in Rust naga. The enable and its
  capability check existed, but the type names did not, so every use failed with "unknown type". New IR literal kinds
  `ir.LiteralU16` and `ir.LiteralI16`; the constant evaluator folds 16-bit values; SPIR-V, MSL and HLSL write them
  (Rust's `int16.wgsl` matches). `i16(f16(33000.0))` is 32752 as the WGSL spec defines the conversion, where Rust gives
  32767, a value no f16 holds. GLSL and DXIL refuse 16-bit integers with a clear error; DXIL used to compile them at
  SM 6.2 without a word.

### Fixed

- **DXIL: loops and branches with no observable effect were kept** (P1-DXIL-069). Every `if` condition, `switch`
  selector and `break if` counted as live, so a loop that only counts, or a branch that only steers dead code,
  stayed in the shader and cost GPU time. A condition is now live only when its construct holds something live (a
  store to memory, an atomic, a barrier, a discard, a return, a value read later, or a break or continue out of a
  construct that is itself live), and a loop with nothing live in it is removed, as DXC's LoopDeletion does. A loop
  kept because a value read after it depends on it keeps its exit conditions, and the analysis takes time linear in
  loop nesting (each block is walked once per pass, not twice per enclosing loop). Eight
  corpus shaders whose `main` DXC compiles to `ret void` now match DXC.
- **DXIL: no basic block without a predecessor** (P2-DXIL-092). When both arms of an `if`/`else` returned (the IR's
  trailing return goes into each arm), the merge block after it stayed in the function holding only a branch to the
  exit, and nothing branched to it. DXC never emits such a block. Blocks no path from the entry reaches are now
  dropped before value numbering. 17 corpus entry points had one, 8 of them gg production entry points (fine.wgsl x3,
  flatten, draw_leaf, draw_reduce, pathtag_reduce, pathtag_scan); a new gate checks every corpus and gg entry point.
  D3D12 GPU-based validation on WARP still runs the wrong arm of gogpu/wgpu's indirect-dispatch validation shader
  (P2-DXIL-092 stays open).
- **DXIL: `dxil.Validate` at `ValidateFull` failed or crashed at random on Windows** (P1-DXIL-101). The IDxcBlob
  handed to dxil.dll and the slot for its result lived on the goroutine stack, while dxil.dll calls back into Go
  through that blob during validation. When the runtime moved the stack in such a callback (a collection shrinking
  it, or growth), dxil.dll wrote the result into the old copy, and Validate reported "Validate returned S_OK with
  NULL IDxcOperationResult" for a valid container, or dxil.dll called through a stale pointer and the process
  died. The blob, its bytes and the result slot now live together in one process-heap allocation, with real COM
  reference counting (the result keeps a reference to the blob) and QueryInterface for IUnknown and IDxcBlob.
- **DXIL: the 2001st `dxil.Validate` at `ValidateFull` in a process ended it on Windows** with "fatal error: too
  many callback functions". Each validation created a new `syscall.NewCallback` for its worker thread, and the Go
  runtime has 2000 callback slots that it never frees. The worker thread procedure is now one callback for the
  process.
- **DXIL: vector compute built-ins in an input struct were refused** (P2-DXIL-093). `local_invocation_id`,
  `global_invocation_id`, `workgroup_id` and `num_workgroups` as members of a compute entry point's input struct
  failed with "compute builtin … not supported as struct member (scalar only)". They are now read as they are
  as arguments, one `dx.op` call per component (`num_workgroups` from its constant buffer).
- **DXIL: a module with 16-bit types kept the min-precision data layout** (P2-DXIL-098). Every module was written
  with the legacy layout that stores 8- and 16-bit values in 32 bits, and the UseNativeLowPrecision flag was set
  only on an entry point that used a 16-bit value. A module with 16-bit types is now written as DXC writes it with
  `-enable-16bit-types` (what wgpu-hal passes for `shader-f16` and 16-bit integers): the native data layout, and
  UseNativeLowPrecision on each of its entry points; LowPrecisionPresent, and with it the SFI0 requirement, still
  follows the 16-bit values an entry point uses.
- **`dxil.Compile` wrote blobs D3D cannot take instead of refusing them** (P1-DXIL-094). Two resources of one
  class whose register ranges overlap in a space (for example a binding array at `t0` and another buffer at `t1`
  without a binding map), or two unbounded ranges in a space, and a signature element past D3D's 32 rows (more
  than 32 vertex inputs) compiled, and only IDxcValidator or pipeline creation rejected the result. `Compile` now
  returns an error naming the resources or the element, in DXC's words ("resource plain at register 1 overlaps
  with resource arr at register 0, space 0", "input signature element LOC32 at location (32,0) size (1,1) is
  out of range").
- **DXIL: a load from a multi-channel storage texture did not declare TypedUAVLoadAdditionalFormats**
  (P1-DXIL-096). `textureLoad` from a storage texture whose format has more than one channel needs the typed UAV
  load of additional formats; DXC sets the shader flag (and SFI0 bit) for it, we did not, and IDxcValidator
  rejected the shader with "Flags must match usage" (`image.wgsl`). The flag is now set when such a load is
  emitted.
- **DXIL: a packed input read in part had no AlwaysReads bits, and 16-bit inputs and outputs were declared 32-bit**
  (P1-DXIL-095). An input packed at a start column above 0 and read in some of its components got an empty
  AlwaysReads mask in the input signature (the usage was not shifted to the element's columns), which
  IDxcValidator rejected; this was not specific to `f16`. `f16` (and 16-bit integer) signature elements were
  declared as 32-bit in the signatures, PSV0 and `!dx.entryPoints` and packed into rows with 32-bit elements, while
  the shader loaded and stored them as 16-bit values. They are now native 16-bit elements in rows of their own
  width, as DXC declares them with `-enable-16bit-types`.
- **DXIL: shader model 6.6 and later created resource handles with `dx.op.createHandle`** (P1-DXIL-090). The
  validator rejects it from 6.6 ("opcode 'CreateHandle' should only be used in 'Shader model 6.5 and below'"), so
  every pipeline compiled for a device that reports 6.6 or later failed. From 6.6 handles are now created as DXC
  creates them, with `dx.op.createHandleFromBinding` and `dx.op.annotateHandle` and resource properties built as
  DXC builds them; a UAV that takes 64-bit atomics is marked with `Atomic64Use` instead of the
  `AtomicInt64OnHeapResource` flag, which only applies to unbound handles. Checked with IDxcValidator at 6.0
  through 6.8 (the validator we run does not know 6.9).
- **DXIL: the WaveOps shader flag was set for subgroup built-ins and barriers that emit no wave operation**
  (P1-DXIL-086). The flag came from the declared subgroup built-ins and subgroup statements, so an unread
  `@builtin(subgroup_size)` or a `subgroupBarrier()` (a plain `dx.op.barrier`) declared WaveOps, and IDxcValidator
  rejected the shader with "Flags must match usage". It is now set from the emitted wave and quad `dx.op` calls, as
  DXC derives it.
- **DXIL: subgroup built-ins on vertex and fragment shaders became input signature elements** (P1-DXIL-087).
  `@builtin(subgroup_size)` and `subgroup_invocation_id` on a graphics entry point were given a signature row and
  read with `loadInput`, so the input signature and PSV0 did not match the module. They are now read with
  `WaveGetLaneCount` / `WaveGetLaneIndex`, as in compute and as DXC lowers them, and have no signature element;
  one rule (`d3d.IntrinsicInput`) now decides which inputs are read through their own `dx.op` for every
  signature producer. A `subgroup_invocation_id` in a compute input struct declared `dx.op.waveGetLaneIndex.i32`,
  which the validator rejects; the intrinsic has no overload suffix.
- **DXIL: fragment system-value inputs had no interpolation mode, and unallocated system values broke the container**
  (P1-DXIL-083). `@builtin(primitive_index)`, `front_facing` and `sample_index` were declared with interpolation mode
  Undefined; DXC gives every non-float pixel input `nointerpolation`, and Intel's driver read a wrong primitive index
  for the second triangle. PSV0 and the module now both say Constant. Shaders with `@builtin(frag_depth)`,
  `sample_mask` or `sample_index` were rejected by IDxcValidator: PSV0 wrote StartRow 0xFF for these unallocated
  elements where DXC writes 0, OSG1 named the coverage output `SV_Unknown6` instead of `SV_Coverage`, and the
  signature string table followed the sorted records instead of the module's element order.
- **DXIL: `exp`, `log`, `dot4I8Packed` and `dot4U8Packed` were refused** (P1-DXIL-078, P1-DXIL-067). `exp` and
  `log` are now lowered as DXC lowers them, `Exp(x * log2(e))` and `Log(x) * ln(2)` (DXIL's Exp and Log are base 2),
  which unblocks Born's sigmoid, softmax, erf and attention kernels on the DXIL path. The packed dot products are
  `dx.op.dot4AddPacked` from SM 6.4 and, below it, the unpack-and-dot polyfill the HLSL writer uses.
- **DXIL: only the first of 2 to 4 `clip_distances` was written** (P1-DXIL-082). A struct return counted an array
  member as one scalar, so a vertex shader returning `@builtin(clip_distances) clip: array<f32, N>` stored element 0
  and IDxcValidator rejected it ("Not all elements of output SV_ClipDistance were written"); PSV0 also counted one
  output row per element where the signature and the metadata declare one row with a column per element. Every
  element is now stored in its column. An array of 5 to 8 is refused by `dxil.Compile` with an unsupported error
  (`backend.ErrUnsupported`) naming the size: it needs a second `SV_ClipDistance` signature element, not written yet.
- **DXIL: `subgroupAny` and `subgroupAll` gave a u32 where the shader has a bool** (P1-DXIL-085). The i1 that
  `dx.op.waveAnyTrue` / `waveAllTrue` return was widened to an i32, so `select(0u, 1u, subgroupAny(c))` was rejected
  ("Invalid type for value") and `!subgroupAll(c)` or an `if` on it gave a malformed record. The result is now the i1
  itself, as DXC leaves it.
- **DXIL: function-local structs, arrays of structs, arrays of vectors and matrices accessed by part** (P1-DXIL-064,
  P1-DXIL-065, P1-DXIL-071, P1-DXIL-079, P1-DXIL-081). The emitter kept such a local whole and had a path for each
  shape of access, and many shapes had none or a wrong one: `p[i].x` of an array of vectors gave a malformed record,
  a member of an element of an array of structs (`ss[i].b`, `ss[i].a = x`) or a column component of a matrix
  (`m[1].y`) was refused, copying a struct member that is a struct gave a mistyped GEP, and a run-time `T(array(a, 1),
  2)` stored the array's second element into `t.k`. One case was silent: a zero-initialized struct with a struct
  member started uninitialized, so reading a part of it read undefined memory. Such locals are now split before the
  emitter as DXC's SROA splits them, with the pass that already split workgroup memory: one local per struct member,
  one array per member below arrays of structs, vectors whole, everything else a one-dimensional array of its
  scalars, initializers split with them. Each index is clamped to its own dimension first under the Restrict policy.
  An entry point whose function and private variables take more than 64 KiB together is refused, since each
  whole-variable initialization is written element by element (see Security).
- **DXIL: 64-bit shifts, negation and integer `abs` gave modules the validator could not read** (P1-DXIL-080). An
  LLVM shift takes both operands in the shifted type, but a WGSL shift amount is a `u32`: `u64 << 3u`, `i64 >> n` and
  `-i64(x)` put an i32 next to an i64 ("Invalid record"), as did `sign`, `~x`, `x * 2^N`, `x % 2^N` and `x - C` on
  64-bit values. The amount is now widened and masked with width − 1, as DXC does, which also gives the WGSL result
  for a run-time amount at or past the bit width (LLVM leaves that shift undefined); vector shifts, which were refused
  at any width, are emitted per component; integer `abs` went to FAbs, which has float overloads only, and is now
  `IMax(x, 0 - x)` (unsigned: `x`). The Rust `int64` shader validates.
- **DXIL: the PSV0 ViewID dependency table had the wrong stride where signature elements share a row**
  (P1-DXIL-089). The table was sized by the number of signature elements instead of the packed rows the PSV0 header
  gives (DXC's `NumVectorsUsed`), so a vertex shader with more than eight outputs packed into fewer rows wrote two mask
  dwords per input where the reader takes one, and a fragment shader with packed inputs wrote a table longer than the
  header's. IDxcValidator, which D3D12 runs at pipeline creation, rejected such shaders with 0x80aa0013 ("ViewIDState
  mismatch between PSV0 and the DXIL module"); gg's `sdf_render` vertex shader was one. The table now follows the
  header's row counts.
- **`dxilval --wgsl` dropped the entry points it could not compile without a word** (P1-TEST-007). It validated the
  rest and could exit 0, and `--corpus` counted a shader whose entry points all failed as having none. Each such entry
  point is now printed with its compile error (`CS/compute1: COMPILE_ERROR …`), `--wgsl` and `--dump` exit 1 when one
  did not compile, and `--corpus` counts it as `COMPILE_FAIL` and exits 1 when nothing was rejected by the
  validator.
- **HLSL and GLSL: `atomicStore` and `atomicLoad` were plain stores and reads** (BUG-ATOMIC-POLYFILL-001). Neither
  language has an atomic load or store, and we wrote `workgroup_x = 1u;`, `buf.Store(0, asuint(1u))` and
  `uint v = workgroup_x;`, which race with the other invocations' atomics: a silent data race on wgpu's default DX12
  path (FXC). They are now atomic, as in Rust naga (gfx-rs/wgpu#9387): HLSL
  `{ uint dummy = 0; InterlockedExchange(x, 1u, dummy); }` and `uint v; InterlockedOr(x, 0, v);`, GLSL
  `atomicExchange(x, 1u);` and `atomicOr(x, 0u)`. For a 64-bit atomic in a storage buffer we write
  `InterlockedExchange64` and `InterlockedOr64`; Rust writes the 32-bit methods there, which DXC accepts with a
  narrowing warning and which cut the value to 32 bits.
- **GLSL and HLSL: `atomicSub` with a negative operand produced a predecrement.** The subtraction is an add of the
  negated value, and `atomicSub(&a, -1)` became `atomicAdd(a, --1)` in GLSL (gfx-rs/wgpu#9924) and
  `atomicSub(&b, -1li)` became `InterlockedAdd(b, --1L, …)` in HLSL, which compilers reject. GLSL now writes
  `- -1` as Rust does; HLSL writes the space only before an operand that starts with a minus, where Rust still writes
  `--`.
- **HLSL: a 3D texture sample offset lost its z** (BUG-HLSL-SAMPLE-OFFSET-001). The offset was always wrapped in
  `int2(...)` (a DXC workaround), so `textureSampleLevel(t3d, s, uvw, 0.0, vec3<i32>(-1, 2, -3))` sampled at offset
  (-1, 2, 0) and a 1D offset was widened. The wrapper now has the offset's own type, `int`, `int2` or `int3`, as in
  Rust naga (gfx-rs/wgpu#9951).
- **MSL: without a `PerEntryPointMap`, the immediates, sizes and external texture arguments had no slot**
  (P0-MSL-096). The automatic numbering gave slots to buffers, textures and samplers only, so
  `constant Params& pc`, `constant _mslBufferSizes& _buffer_sizes` and an external texture's planes and parameters
  were written without `[[buffer(N)]]` or `[[texture(N)]]`, which Metal rejects, and an external texture counted as
  one texture, moving the textures after it. The numbering now follows Rust wgpu-hal's Metal device: the immediates
  buffer first (buffer 0, when the module has immediate data or `ClampFragDepth` is set), then the resources by
  (group, binding), an external texture taking three textures and a buffer, then the sizes buffer after the last
  buffer. Resource slots move up by one in a module with immediate data. More than 256 slots of one kind is now an
  error instead of a wrap. gogpu/wgpu always passes a map and is not affected.
- **MSL: errors raised while writing the module were prefixed `msl: msl:`.** They now carry the prefix once.
- **MSL: a module-scope splat took a `float` vector type unless its value was an i32, u32, f32 or bool literal**
  (BUG-F16-SILENT-BACKENDS-001). `const h = vec3<f16>(1.5h);` was written
  `constant metal::half3 h = metal::float3(1.5h);`, and a splat of a named constant of any type became a float vector.
  The vector type now comes from the type of the splatted value, as in Rust naga, through the types of the module's
  global expressions. An expression that cannot be a constant, and a global expression handle out of range, are now
  errors instead of an empty `{}` initializer.
- **GLSL: a module-scope splat took a `vec` (float) type unless its value was an i32, u32 or bool literal.** A splat
  of an i32 constant was written `vec3(7)` and an f64 splat `vec3(1.0LF)`. The vector type now comes from the
  splatted value's type, as in MSL above. An expression that cannot be a constant and a handle out of range are errors
  instead of the literal `0`.
- **GLSL: 64-bit integers produced GLSL that does not compile.** `i64`/`u64` types were written as
  `int64_t`/`uint64_t` and their literals as `5000000000L`, without the extension that declares them; glslang rejects
  the output at the first `int64_t`, yet Compile reported success. GLSL now refuses 64-bit integer types and literals
  with "GLSL has no 64-bit integer type", as Rust naga does. That error, and the ones for 16-bit integers and 16-bit
  floats, wrap `backend.ErrUnsupported`: `glsl.SupportedCapabilities` lists `SHADER_INT64`, `SHADER_INT16` and
  `SHADER_FLOAT16` as Rust's list does, and its doc says the writer refuses those types.
- **DXIL: locals read by part read uninitialized memory** (P0-DXIL-091). A local that is never stored and is read
  through a component, an element or a member never got its initial value: `var v = vec4f(...); v[i]` (even `v.y`),
  an array of arrays `xs[i][j]`, a zero-initialized `var xs: array<vec2f, 2>; xs[i]` and an array of structs read
  through an element. IDxcValidator accepted these modules. Such a local now keeps its alloca with its initializer, or
  its zero value, stored after it, as DXC does. v0.21.1 (P0-DXIL-084) covered arrays of scalars and vectors with an
  initializer only. Still a compile error, not a silent result: a member of an array element of structs used directly
  (`ss[i].b`), arrays of structs with vector members, arrays of matrices and a local matrix read by column (P1-DXIL-065).
- **DXIL: a helper called in a loop kept its struct, array and matrix locals from the previous call** (P0-DXIL-091).
  `var arr = array(5u, 6u); arr[1] += x; return arr[1];` returned 6, 7, 9 instead of 6, 7, 8. Every call now starts
  such a local afresh, as WGSL requires; a local the helper never writes keeps its initializer.
- **DXIL: nested helpers cost extra allocas since v0.21.1** (P2-DXIL-088). The inliner stored a dead initial value into
  its own return slots, flags and argument spills when it inlined an already-inlined helper, which kept them out of
  mem2reg. gg's coarse shader is back from 139 to 74 allocas at SM 6.2.
- **nagac: flags after the input file were ignored** (P2-API-004). `nagac t.wgsl -o a.spv` exited 0, wrote no file and
  dumped the binary SPIR-V to stdout: Go's flag package stops at the first non-flag argument, and nagac never checked
  what was left. It now rejects any argument after the input file with a usage error that names them and exits with
  status 2; write `nagac -o a.spv t.wgsl`. nagac also refuses to write binary SPIR-V to a terminal and asks for `-o`
  (redirected stdout and `/dev/null` still work). The README examples had the flags after the input file.
- **WGSL: a binding_array element passed to a texture call had its arguments read wrong** (P1-WGSL-094). The lowerer
  looked the texture's type up by the variable's name, so `textureLoad(arr[i], coords, layer, level)` on an arrayed,
  multisampled or depth texture mixed up the array index, level and sample index without an error. It now uses the
  resolved type of the image expression, as Rust naga does.
- **Validation: storage, uniform and workgroup pointers as function parameters were accepted** (P1-IR-030). WGSL allows
  only function and private pointers as parameters (without the unrestricted_pointer_parameters extension, which
  neither Rust naga nor naga implements); such a shader compiled to MSL with an unchecked index. Taking the address of
  a single vector component (`&v.x`, `&v[i]`) is rejected too. Both errors use Rust naga's wording.
- **WGSL: an attribute on a declaration it does not apply to was ignored** (P2-WGSL-103). `@vertex struct S {…}`,
  `@workgroup_size` on a const, `@group`/`@binding` on a non-variable and the like are now shader-creation errors, as
  the WGSL spec requires; Rust naga accepts most of them. No shader of gg, g3d, ui, wgpu or Born ML is affected.
- **SPIR-V: `subgroupBroadcast` used OpGroupNonUniformBroadcast with a run-time index**, which SPIR-V before 1.5 allows
  only with a constant. It is now OpGroupNonUniformShuffle, as Rust naga writes it.
- **HLSL: a load passed straight to a subgroup operation was not baked**, so it was read at the call instead of where
  the WGSL evaluates it.
- **MSL: wrapped helper functions (`naga_div`, `naga_mod`, …) come in expression order**, as Rust naga writes them.

### Security

- **DXIL: a declared array length became one store per element, with no bound** (P1-DXIL-103), when the variable
  was initialized, so a shader of a few dozen bytes could exhaust memory (`var a: array<f32, 8000000>;`). Arrays of
  scalars in function and private variables were affected since v0.20.4, which started writing their zero
  initialization; this release's local split extended it to arrays of vectors and structs. Function and private
  variables above 64 KiB per entry point are now refused with an unsupported error (WGSL requires 8192 bytes).
- **DXIL: a small shader could keep `dxil.Compile` busy for minutes or run it out of memory** (P1-DXIL-104). The DXIL
  backend inlines every helper function, as DXC does, and a chain of helpers that each call the next one twice inlines
  into 2^n copies of the last: about one kilobyte of WGSL took over a minute, two kilobytes ran the process out of
  memory. An application that compiles shaders it does not control could be stalled this way. `dxil.Compile` now
  computes the inlined size of the entry point before inlining, in time linear in the module, and refuses an entry
  point larger than 65536 expressions and statements with an error that matches `backend.ErrUnsupported`. The largest
  entry point among the test corpora and the gg, g3d, ui and wgpu shaders is under 2000. Affected: every release
  since v0.17.4 for helpers without side effects, and for every helper since v0.20.4 (measured on v0.20.3 and v0.21.2).
  The other backends do not inline and are not affected.
- **WGSL: deeply nested input crashed the process with a stack overflow.** The parser had no recursion limit, so a few
  hundred KB of nested parentheses (500 000 `(` were enough), blocks, template types or call arguments ended the
  host process with Go's `fatal error: stack overflow`, which `recover()` cannot catch: a denial of service for any
  program that compiles untrusted WGSL. The parser now has Rust naga's limits at the same productions: recursion depth
  200 (expressions, statements, template arguments), refused with Rust's `internal WGSL front end error` / note `Parser
  recursion limit exceeded`, and brace nesting 127 (the WGSL spec limit), refused with Rust's `brace nesting limit
  reached`. Long chains, which Rust leaves unbounded and which then overflowed the stack after parsing (a million
  `- ` or `+ 1` in a backend writer, a million `else if` while lowering), are bounded too, beyond Rust and at Tint's
  limits (WGSL spec §2.4 lets an implementation refuse a program past its limits): an expression tree deeper than 512
  operators (binary, unary, member, index and call chains, heights of operands added) is refused with `reached max
  expression depth of 512`, and each `else if` counts as one more level of the 127 statement nesting, refused with
  `statement nesting depth / chaining length exceeds limit of 127`. The deepest expression in Rust naga's, gg's, g3d's
  and Tint's 23 000 test shaders is 72 and the longest chain 125 `if`s (Tint's own test), so no real shader comes near
  either limit. Every release from v0.1.0 to v0.21.2 is affected.

### Known issues

- **DXIL:** indexing a local array with a built-in input (`local_invocation_index`) fails `dxil.Compile` with
  "function argument 0 not in value map" (P1-DXIL-106); a compile error, not a miscompile, and not new in this release.
- **DXIL:** `clip_distances` arrays of 5 to 8 elements and `@early_depth_test(force)` are refused with an unsupported
  error (P1-DXIL-082, P2-DXIL-100); the barycentric built-ins are not supported yet (P2-DXIL-073).
- **DXIL:** workgroup variables larger than D3D12 allows compile without an error, and the DXC validator rejects the
  result (P2-DXIL-105). The WebGPU limit `maxComputeWorkgroupStorageSize` keeps such shaders out of gogpu/wgpu.
- **DXIL:** with D3D12 GPU-based validation on WARP, gogpu/wgpu's dispatch-indirect validation shader still runs the
  wrong arm of its `||` chain, as in 0.21.2 (P2-DXIL-092). Without GPU-based validation it is right on WARP, Intel and
  NVIDIA.
- **HLSL:** a storage-buffer store nested more than 20 statements deep is refused (P2-HLSL-036).
- Still open from 0.21.2 and earlier: per-element buffer sizes for storage-buffer `binding_array`s in MSL
  (P1-MSL-101) and the WGSL const-expression divisor/shift gap (P1-WGSL-101).

## [0.21.2] - 2026-11-03

An MSL patch: every index into a runtime-sized array is now bounds-checked under Restrict, which gogpu/wgpu's Metal
backend uses, and three ReadZeroSkipWrite defects found while reviewing that fix are fixed. Bounds and `arrayLength`
follow the WGSL spec's NRuntime. Other backends are unchanged. No API change.

### Fixed

- **MSL: the Restrict bounds-check policy left a top-level runtime-sized array unchecked** (P0-MSL-100). An index
  into `var<storage> a: array<T>` (directly, through `let p = &a`, or a constant index) was written as is, so an
  out-of-bounds write landed in the next binding on Metal; only a runtime-sized array that is the last member of a
  struct was clamped. Every index into a runtime-sized array is now clamped to the WGSL spec's last element,
  NRuntime - 1 with NRuntime = truncate((EBBS - offset) / stride):
  `a[metal::min(unsigned(i), (_buffer_sizes.size0 - 0 - 4) / 4)]`. Found by gogpu/wgpu's
  `TestStorageBufferOutOfBoundsContained` on CI's Metal device. Where an element's size is below its stride
  (`array<vec3<f32>>`), Rust naga subtracts the size and admits one index past NRuntime when the binding ends in a
  partial stride; we keep the spec's bound. ReadZeroSkipWrite, which used Rust's form, now checks against the same
  NRuntime.
- **MSL: `arrayLength` returns the WGSL spec's NRuntime when an element's size is below its stride.** It was Rust
  naga's `1 + (EBBS - offset - size) / stride`, which for `array<vec3<f32>>` on a binding of 16N+12 bytes returns N+1;
  the spec's NRuntime = truncate((EBBS - offset) / stride) is N. It now agrees with the bounds checks above. Output is
  Rust's wherever an element's size equals its stride; the HLSL, DXIL, GLSL and SPIR-V backends already returned
  NRuntime.
- **MSL: ReadZeroSkipWrite checks of atomics on runtime-sized arrays read the wrong size or produced invalid MSL**
  (P0-MSL-102). Atomics had their own copy of the bounds check. It named the `_buffer_sizes` field by the array's
  position among runtime-sized globals, so with two of them an atomic was checked against the other buffer's size, and
  with a sized global first the field did not exist. It skipped the check of a runtime-sized array reached through a
  struct element (`atomicSub(&e[i].c[j], 1)` checked only `j`). For a top-level array and for
  `atomicCompareExchangeWeak` it wrapped the operand, taking the address of a conditional. Atomics now use the check
  that loads and stores use, as Rust naga does: `uint(i) < 1 + (_buffer_sizes.size2 - 4 - 4) / 4 ?
  metal::atomic_fetch_add_explicit(&y.d[i], 1u, …) : DefaultConstructible()`.
- **MSL: under ReadZeroSkipWrite the value operand of a store or an atomic lost its own bounds check.** The check of
  the stored-to pointer switched off every check inside the statement, so `b[i] = v[j]` read `v[j]` unchecked from a
  private array, and so did `atomicAdd(&a[i], v[j])` and both operands of `atomicCompareExchangeWeak`. Only the pointer
  chain is written unchecked now, as in Rust naga.
- **MSL: a ReadZeroSkipWrite access used as an operand was printed without parentheses** (P0-MSL-104). The check is a
  C++ ternary, which binds looser than every binary operator: `total = _e8 + uint(_e9) < 4 ? arr.inner[_e9] :
  DefaultConstructible();` read as `(_e8 + uint(_e9)) < 4 ? …`, a wrong value even for an in-bounds index; a select
  condition had the same problem. The ternary is now parenthesized in a binary operand and a select condition, as in
  Rust naga's output.
- **MSL: a bounds-checked runtime-sized array inside a storage-buffer `binding_array` is now a compile error** instead
  of a wrong check, and so is `arrayLength` of such a member, which returned `0` (P1-MSL-103): the backend passes no
  per-element buffer sizes yet (ReadZeroSkipWrite returned zero for every element but the first; Restrict did not
  clamp). Tracked as P1-MSL-101.

### Known issues

- **MSL:** storage-buffer `binding_array`s get no per-element buffer sizes, so a bounds-checked runtime-sized member or
  its `arrayLength` does not compile (P1-MSL-101). gogpu/wgpu exposes no storage-buffer binding arrays.
- **Validation:** a `ptr<storage>`, `ptr<uniform>` or `ptr<workgroup>` function parameter is accepted without
  `unrestricted_pointer_parameters`, and `&(*q)[k]` (the address of a vector component) is accepted; the WGSL spec and
  Rust naga reject both (P1-IR-030). Such a shader now fails in the MSL backend instead of compiling unclamped.
- **Default paths, silent:** HLSL and GLSL write `atomicStore` as a plain assignment, and GLSL writes
  `atomicSub(x, -1)` as `--1` (BUG-ATOMIC-POLYFILL-001); HLSL `SampleLevel` offsets are always `int2`, so a 1D offset
  is widened and a 3D offset truncated (BUG-HLSL-SAMPLE-OFFSET-001); MSL writes some `f16` splats with the wrong type
  (BUG-F16-SILENT-BACKENDS-001); texture calls on `binding_array` elements can read their arguments with the wrong shape
  (P1-WGSL-094). Next patch.
- **MSL:** a `var<immediate>` parameter gets no `[[buffer(N)]]` when `PerEntryPointMap` is nil (P0-MSL-096).
- Still open from 0.21.1: the remaining P0-DXIL-084 shapes, the DXIL wave-op and `exp`/`log` cards, workgroup
  zero-initialization's second LocalInvocationId input, DXIL barycentrics and the WGSL const-expression divisor/shift
  gap, as listed there.

## [0.21.1] - 2026-11-02

A patch for silent DXIL miscompiles that IDxcValidator accepts, found while gogpu/wgpu tested this release on the GPU,
and a SPIR-V barrier the Vulkan validation layer rejects. No API change.

### Fixed

- **DXIL: a variable updated in a loop read its value from before the loop** (P0-DXIL-046). When every load and
  store of a local sat in one block inside a loop and the block read it before storing it, mem2reg promoted it as if
  the block ran once: each iteration read the pre-loop value and the store was dropped. `x += i + 1u; out[i] = x;`
  wrote 1, 2, 3, 4 instead of 1, 3, 6, 10, and a `loop {}` whose counter was read and incremented that way never
  ended. Such a variable now keeps its alloca, as variables stored across blocks of a loop already did; a variable
  declared inside the loop is stored first and is still promoted. IDxcValidator accepted the wrong modules. Present
  since v0.17.4. New readback case `loops/outer-acc-rt`.
- **DXIL: a function called in a loop saw the values its previous call left in its variables.** The DXIL path
  inlines every function, and the inliner gave the caller the callee's variables with their initializers, which a
  caller's variable gets once, at entry. A helper accumulating in a loop of its own (`var sum = 0u; for … { sum += …; }`)
  or storing only in a branch returned the previous call's value. Each call now stores the initializer, or zero, of
  the helper's scalar and vector variables where it starts. New readback case `calls/inlined-local-rt`.
- **DXIL: a local `var` array with a constant initializer read by index lost the initializer** (P0-DXIL-084). The
  emitter resolved whole-variable loads of a never-stored local straight to its initializer, but `xs[i]` (run-time or
  constant index) loaded from an alloca that nothing was stored to, so it read uninitialized memory while
  IDxcValidator accepted the module. Shaders such as `var positions = array<vec2f, 3>(vec2(-1.0), ...);
  positions[vertex_index]` drew nothing on D3D12 with DXIL. Such a local now keeps its alloca with the initializer
  stored, as DXC does; a zero-value constructor (`array<f32, 4>()`, `S()`) is stored as zeros, where it failed to
  compile or read nothing stored. Present in every release checked (v0.17.16, v0.20.5, v0.21.0); arrays of `f32`
  vectors written with literal components took a correct select-chain path and were not affected. New readback case
  `vars/const-init-array-rt`.
- **SPIR-V: `subgroupBarrier()` was invalid for Vulkan** (P2-SPV-013). Its memory semantics were
  `AcquireRelease|SubgroupMemory`, and `SubgroupMemory` is not a Vulkan storage class, so the validation layer rejected
  the module at `vkCreateShaderModule` (VUID-StandaloneSpirv-MemorySemantics-10870). It now orders uniform, workgroup
  and image memory, as glslang compiles GLSL `subgroupBarrier`. Below SPIR-V 1.3 a subgroup barrier is refused with a
  `*backend.VersionError`, as every other subgroup operation is. Rust naga emits the same invalid semantics.

### Known issues

- **DXIL, silent:** more shapes of P0-DXIL-084 still read memory nothing stored: a vector local with a constant
  initializer indexed with `[]` (`var v = vec4f(1, 2, 3, 4); v[i]`), an array of arrays, an array of vectors declared
  without an initializer, and a struct, array or matrix variable of a function called in a loop. Next patch. DXIL is
  opt-in in gogpu/wgpu; its default DX12 path (HLSL through FXC) is not affected.
- **DXIL:** subgroup `any`/`all` and the `subgroup_size` built-in in some shapes fail validation (P1-DXIL-085, 086,
  087); `exp()`/`log()` (P1-DXIL-078) and some run-time indexed local arrays (P1-DXIL-079 and the local-aggregate
  cards), named for this release in 0.21.0, move to the next patch. All are compile or validation errors, not silent.
- Still open from 0.21.0: the second LocalInvocationId input of workgroup zero-initialization (BUG-ZERO-INIT-INDEX-001,
  was P2-SPV-014), the barycentric built-ins on DXIL (P2-DXIL-073), and the WGSL const-expression divisor/shift gap
  (P1-WGSL-101).

## [0.21.0] - 2026-11-02

The last planned breaking release before v1.0 (ADR-010): one public surface, in Rust naga's shape, with safe zero
values. `apidiff` against v0.20.5 lists every change; the entries below explain them.

### Migrating from 0.20

| 0.20 | 0.21 |
|---|---|
| `naga.Parse` + `naga.Lower`, `wgsl.Lower*`, `wgsl.NewParser`… | `wgsl.Parse(src, wgsl.ParseOptions{}) (*ir.Module, wgsl.ParseInfo, error)`; errors are `*wgsl.ParseError` (`Format`, `Location`) |
| `naga.Validate`, `ir.Validate`, `ir.ValidateWithCapabilities` | `valid.Validate(m, valid.Options{Capabilities, SubgroupStages, SubgroupOperations}) (valid.ModuleInfo, error)` — zero = no optional capability |
| `ir.Capabilities`, `ir.Cap*`, `ir.ValidationError(s)` | `valid.Capabilities`, `valid.Cap*`, `valid.Error`, `valid.Errors` |
| `naga.GenerateSPIRV`, `spirv.NewBackend(o).Compile(m)` | `spirv.Compile(m, spirv.Options{}) ([]byte, spirv.TranslationInfo, error)` — every backend: `Compile(*ir.Module, Options) (out, TranslationInfo, error)` |
| `hlsl.Compile(m, *Options)`, `hlsl.DefaultOptions() *Options` | `hlsl.Compile(m, hlsl.Options{})`; `DefaultOptions()` is the zero `Options` in every backend |
| `naga.ProcessOverrides(m, opts) (*ir.Module, error)` | `naga.ProcessOverrides(m, info, opts) (*ir.Module, valid.ModuleInfo, error)` — pass the `ModuleInfo` of your `valid.Validate` |
| `naga.CompileOptions{SPIRVVersion, Debug, Validate, BoundsCheckPolicies}` | `naga.CompileOptions{SPIRV spirv.Options, Capabilities valid.Capabilities, SkipValidation}` |
| `naga.EntryPointSelector`, glsl/hlsl entry point names, `msl.PipelineOptions` | `*backend.EntryPointSelector{Stage, Name}` in every backend's `Options.EntryPoint` and in `OverrideOptions` |
| per-backend `BoundsCheckPolicy`/`Policies`, `ClampFragDepth`, zero-init bools, `dxil.ShaderModel`/`SM6_*` | `backend.BoundsCheckPolicies` (zero = `Restrict`), `backend.ClampFragDepth`, `backend.ZeroInitializeWorkgroupMemoryMode` (zero = polyfill), `backend.ShaderModel{Major, Minor}` |
| `ForceLoopBounding`, `RayQueryInitTracking` | `SkipLoopBounding`, `SkipRayQueryInitTracking` (safe at zero) |
| a target version raised for you; `backend.ShaderModelError` | refused: `*backend.VersionError{Space, Feature, Required, Requested}` (`errors.Is(err, backend.ErrUnsupported)`) — pass the device's version |
| glsl `WriterFlags`, binding bases, `ForceHighPrecision` | `SkipAdjustCoordinateSpace`, `ForcePointSize`, `TextureShadowLod`, `DrawParameters`; bases removed |
| binding map keys `glsl.BindingMapKey`, `dxil.BindingLocation`, `spirv.ResourceBinding` | `ir.ResourceBinding`; a non-nil map must list every resource (else `backend.ErrMissingBinding`, unless `FakeMissingBindings`) |
| `ir.Compact*`, `ir.CompactUnused`, `ir.KeepUnused*` | `naga.Compact(m, naga.KeepUnusedYes/No)` |
| `ir.TypeSize`, `ir.TypeAlignment`, `ir.TypeResInner`, `ir.ResolveLiteralType`, `ir.NeedsPreEmit`, `ir.ResolveExpressionType` | `ir.Layouter`, `TypeResolution.Inner`, `Literal.Type`, `Expression.NeedsPreEmit`; expression typing is internal |
| `ir.Constant{Value, IsAbstract}`, `ir.ConstantValue`… | `ir.Constant{Name, Type, Init}` (`Init` indexes `Module.GlobalExpressions`) |
| `ir.StorageAccessMode`, `StorageRead`/`Write`… | `ir.StorageAccess` bit set (`StorageAccessLoad`, `Store`, `Atomic`) |
| `ir.Interpolation{Kind, Sampling}`, `ir.EarlyDepthTest{Conservative}`, `ir.StmtBarrier` | `ir.LocationBinding{Interpolation *Interpolation, Sampling *Sampling, PerPrimitive}`, `EarlyDepthForce`/`EarlyDepthAllow`, `StmtControlBarrier` + `StmtMemoryBarrier` |
| `ir.SpacePushConstant` (`var<push_constant>`) | `ir.SpaceImmediate` (`var<immediate>`); later address-space values shift by one |
| `ir.ExprAlias`, `ir.ExprPhi`, `ir.AtomicLoad`/`Store`, `Module.TypeUseOrder`/`TypeAliasNames`, `Function.ExpressionTypes` | removed (backend-internal or never produced) |
| spirv `Instruction`, `ModuleBuilder`, `Op*`, `GLSLstd*`, `Capability*` … | internal; `spirv.Capability` stays for `ExtraCapabilities`/`AllowedCapabilities` |
| hlsl `Error`/`ErrorKind`, `Feature*`, `*ToHLSL` helpers | removed (internal); errors wrap `backend.ErrUnsupported` / `backend.ErrMissingBinding` |

### Changed

- **Readback corpus: `calls/dce-live-local-chain-rt`.** vec3 helper results inlined through two return slots, the
  shape in which naga 0.20.4's DXIL dropped gg's Difference and Soft Light blend math (fixed in 0.20.5): 0.20.4 wrote
  zeros for two of the three modes and the validator accepted it.
- **Readback corpus format 2.** A known failure can carry `"skip": true`: the runner does not dispatch the case on
  matching runs (the GPU hangs or the device is lost) and reports it skipped with its card, as Rust wgpu's
  `FailureCase` skip. Format 1 cases still read; `skip` needs format 2. A case that requires a feature a backend
  never exposes is no longer compiled for it (`gles` and `shader-f16`).
- **Breaking: one workgroup zero-init option** in `spirv`, `msl`, `hlsl`, `glsl` and `dxil`:
  `ZeroInitializeWorkgroupMemory backend.ZeroInitializeWorkgroupMemoryMode` (P1-API-002). `ZeroInitWorkgroupPolyfill`,
  the zero value and Rust naga's default in every backend, stores zero from the generated code;
  `ZeroInitWorkgroupNative` (`OpConstantNull` initializers) is SPIR-V only and an error elsewhere;
  `ZeroInitWorkgroupNone` leaves the memory as it is. Replaces the `msl` and `hlsl` bools of that name, whose zero
  value skipped the zeroing WebGPU requires, and `glsl`/`dxil` `SkipWorkgroupMemoryZeroInit`.
- **Breaking: safety switches are on at the zero value.** `ForceLoopBounding` (spirv, msl, hlsl) becomes
  `SkipLoopBounding` and spirv `RayQueryInitTracking` becomes `SkipRayQueryInitTracking`: loops are bounded and ray
  queries tracked unless the caller opts out, as Rust naga's defaults and wgpu-hal have them. An Options literal that
  left `ForceLoopBounding` unset now bounds loops. `spirv.UseStorageInputOutput16` stays an opt-in (zero = f32
  polyfill), since it needs device support.
- **Breaking: a binding map that leaves out a resource is an error.** A nil map is the documented identity mapping;
  a non-nil map, empty too, must list every resource, or compiling fails with an error wrapping
  `backend.ErrMissingBinding` unless `FakeMissingBindings` is set, as wgpu-hal runs Rust naga
  (`fake_missing_bindings: false`). spirv: `RequireBindings` (off at zero, so a missing entry was silently kept at
  its WGSL binding) is replaced by `FakeMissingBindings`. msl: a nil `PerEntryPointMap` numbers the resources
  automatically, as before; a non-nil one must have an entry for every entry point that uses resources (an entry
  point it left out got automatic slots before), and `FakeMissingBindings` writes Rust's placeholders only for
  resources a non-nil map leaves out. glsl gains `FakeMissingBindings`: on a version with explicit bindings
  (desktop 4.20, ES 3.10) a resource a non-nil `BindingMap` leaves out was written without a binding, so it got the
  driver's binding 0 (Rust naga does that silently); samplers need no entry, as GLSL combines them with the texture.
  hlsl: `DefaultOptions` no longer sets `FakeMissingBindings` or an empty `BindingMap` (a nil map places resources at
  their WGSL group and binding); a resource a non-nil map left out was silently written at `register(0, space0)`
  although the doc promised an error. `SamplerHeapTargets` is a pointer: nil is Rust's default (standard samplers at
  `s0, space0`, comparison samplers at `s0, space1`), where the zero struct put both heaps in one register. A nil
  `SamplerBufferBindingMap` places group G's index buffer at `register(tG, space255)` (it was `t0, space0` for every
  group); a `texture_external` without an `ExternalTextureBindingMap` entry is an error (it was left undeclared).
  The HLSL errors match `backend.ErrMissingBinding` with `errors.Is`. dxil gains `FakeMissingBindings` with the same
  rules for `BindingMap` (a resource a non-nil map left out kept its WGSL numbers) and `SamplerBufferBindingMap`.
- **Breaking: `num_workgroups` in HLSL needs `SpecialConstantsBinding`.** HLSL has no system value for it; without
  the binding it was written as `SV_GroupID`, the workgroup's ID instead of the count (Rust naga does the same). It is
  an error now, also under `FakeMissingBindings`. In DXIL it read a constant buffer at `b0, space0`, which can
  collide with the caller's own `b0`; it is an error now, and `FakeMissingBindings` keeps that buffer.
- **Breaking: the SPIR-V backend never raises the version.** The zero `spirv.Options.Version` is 1.0, the only version
  every Vulkan device accepts without knowing the device (it wrote a 0.0 header). A feature that needs a newer version
  is an error, as Rust naga's `SpirvVersionTooLow`: subgroup operations below 1.3 were silently raised to 1.3, which a
  Vulkan 1.0 device rejects. A value copied between Workgroup memory (layout-free types, VUID-10684) and a buffer used
  `OpCopyLogical` and raised the module to 1.4; below 1.4 it is now copied member by member in a function per type,
  as Tint does, so gg's Vello stages compile to valid SPIR-V 1.0.
- **Breaking: one shader model type.** `hlsl.Options.ShaderModel` and `dxil.Options.ShaderModel` are
  `backend.ShaderModel{Major, Minor}`, replacing the `hlsl.ShaderModel` enum with its methods and dxil's struct with
  the exported variables `SM6_0` … `SM6_9`. The zero value is the backend's floor: 5.1 for HLSL (the enum's zero was
  5.0), 6.0 for DXIL (`dxil.Options{}` wrote 0.0 in the container part headers and 6.0 in `!dx.shaderModel`; both
  carry the same version now). A model the backend cannot write is an error. `hlsl.TranslationInfo.RequiredShaderModel`
  is a `backend.ShaderModel` too.
- **Breaking: no backend raises a target version; one error says it is too low.** `dxil.Compile` raised
  `Options.ShaderModel` to the model a feature needs (the view index 6.1, 16-bit types 6.2, ray queries and mesh
  shaders 6.5, 64-bit atomics 6.6); `hlsl.Compile` wrote SV_ViewID and mesh shaders at any model. Both now return a
  `*backend.VersionError` naming the feature and the model, as DXC's validator rejects such a module and Rust naga's
  HLSL writer returns `ShaderModelTooLow`. Pass the device's highest supported model. For now DXIL refuses the same
  way a storage buffer whose element has more than four components below 6.2, or 64-bit elements below 6.3: it is
  written with raw buffer operations, our limit and not the shader's (DXC writes bufferLoad there; P1-DXIL-072).
  The MSL backend raised `Options.LangVersion` the same way and wrote the raised version in the header while it chose
  version-dependent code for the requested one; it now refuses as Rust naga's writer does: `@invariant` 2.1,
  `instance_index` and `blend_src` 1.2, `primitive_index` and barycentrics 2.3, `view_index` 2.2, `reverseBits`,
  `extractBits` and `insertBits` 1.2, ray queries 2.4, mesh shaders 3.0, per-vertex inputs 4.0, writable storage in
  vertex and fragment stages 1.2, binding arrays 2.0 (of read-write storage textures 3.0), r64 storage textures 3.1.
  The zero `LangVersion` stays 2.1 (Rust's default is 1.0): a Metal device passes its own version. SPIR-V refuses
  likewise. Every refusal is one `*backend.VersionError{Space, Feature, Required, Requested}` (`backend.VersionSPIRV`,
  `VersionShaderModel`, `VersionMSL`), which replaces `backend.ShaderModelError` and wraps `backend.ErrUnsupported`:
  "ray query needs MSL 2.4, Options.LangVersion is 2.1".
- **Breaking: one entry point selector.** `Options.EntryPoint` is a `*backend.EntryPointSelector{Stage, Name}` in
  `spirv`, `msl`, `hlsl`, `glsl` and `dxil`, replacing glsl's and hlsl's name strings and msl's
  `PipelineOptions.EntryPoint`; a selector names the stage too, as a SPIR-V or GLSL input may hold two entry points of
  one name. nil writes every entry point in SPIR-V, MSL and HLSL; GLSL and a DXIL container hold one, so there nil is
  accepted only for a module with exactly one (glsl used to take the first, dxil always took the first). A selector the
  module lacks is an error wrapping `backend.ErrEntryPointNotFound`; the `hlsl.ErrEntryPointNotFound` error kind, which
  nothing returned, is removed. The text backends name identifiers over the whole
  module and write the selected entry point, as Rust naga does, so GLSL locals lose a stray `_1` suffix (`poly_1` →
  `poly`, `out_1` → `out_`, as in Rust's output). A SPIR-V module for one entry point leaves out the globals it does not
  use and the functions it cannot call (Rust's `spv::PipelineOptions`): the nine per-entry-point SPIR-V outputs of the
  Rust corpus now compile and compare with Rust instead of being unsupported.
- **Breaking: immediate data has an explicit register in HLSL and DXIL.** `hlsl.Options.ImmediatesTarget` and
  `dxil.Options.ImmediatesTarget` (`*BindTarget`, Rust naga's `immediates_target`) place the `var<immediate>`
  constant buffer, the root constants D3D12 binds in the root signature. A module with immediate data and no target
  is an error wrapping `backend.ErrMissingBinding`, `FakeMissingBindings` or not: HLSL wrote `register(b0)` silently,
  which can take the caller's own b0, and DXIL gave the buffer a synthetic register that the PSV0 resource table left
  out. The dead `msl.EntryPointResources.PushConstantBuffer` is removed (`ImmediatesBuffer` is the field).
- **Breaking: one backend contract.** Every backend is `Compile(*ir.Module, Options) (output, TranslationInfo, error)`
  with `Options` by value: `spirv.Compile` replaces `spirv.NewBackend(opts).Compile(m)` (the exported `spirv.Backend`
  was a type alias of an internal type), `dxil.Compile` returns a `TranslationInfo` too, and `hlsl.Compile` takes
  `hlsl.Options` and returns `hlsl.TranslationInfo` by value (`hlsl.DefaultOptions` returns a value). The spirv and
  dxil `TranslationInfo` carry `EntryPointNames`, as the text backends' do.
- **Breaking: `naga.CompileOptions` is `{SPIRV spirv.Options, Capabilities, SkipValidation}`.** It carries the whole
  `spirv.Options` instead of a copy of three fields (`SPIRVVersion`, `Debug`, `BoundsCheckPolicies`), and
  `SkipValidation` replaces `Validate`, so the zero value validates. `DefaultOptions()` is the zero value: it used to
  ask for SPIR-V 1.3, and `naga.Compile` now writes SPIR-V 1.0, Rust naga's default; a shader that needs a newer
  version (subgroup operations need 1.3) is an error until `SPIRV.Version` gives one. gg's 25 production shaders
  compile and pass spirv-val at the zero options.
- **Breaking: validation is its own package, `valid`** (ADR-010 N2, S-A, B4), as Rust naga's `valid` module:
  `valid.Validate(module, valid.Options) (valid.ModuleInfo, error)` replaces `ir.Validate` and
  `ir.ValidateWithCapabilities`, which returned `([]ValidationError, error)`. `ir` is the data model only; the
  validator types expressions with the same internal typifier as the backends, which `ir` cannot import.
  Problems come back as one error, a `valid.Errors` holding all of them (`errors.As` finds each `*valid.Error`). The
  zero `valid.Options` allows no optional capability: `ir.Validate` used to allow every one (`CapAll`), so a caller
  that validated f64, i64 or f16 shaders now passes the device's capabilities. The new `valid.ModuleInfo` gives, per
  function and entry point, the `GlobalUses` of every global (`GlobalUseRead`, `Write`, `Query`, `Atomic`, Rust
  naga's `valid::GlobalUse`), callees included: what a WebGPU implementation needs for the workgroup storage limit and
  bind group layout checks. Moved from `ir`: `Capabilities` with every `Cap*` and `CapAll`, `ModuleInfo`,
  `FunctionInfo`, `GlobalUse`; renamed: `ValidateOptions` → `valid.Options`, `ValidationError` → `valid.Error`,
  `ValidationErrors` → `valid.Errors`. `naga.CompileOptions.Capabilities` is a `valid.Capabilities`.
  `Function.ExpressionTypes` is removed.
- **Breaking: the validator checks every capability Rust naga checks on a feature naga's IR can express** (ADR-010
  S-B), with Rust's texts. Besides f64, i64 and f16 (literals too, which were missed): subgroup operations, barriers,
  built-ins and stages; 64-bit and f32 atomics; texture atomics; ray queries and acceleration structures; mesh shaders;
  multiview, primitive index, clip distances, barycentrics, draw index; dual-source blending; early depth test; 16-bit
  norm storage textures; binding arrays of each resource kind; per-vertex inputs; i16/u16. `valid.Options` gains
  `SubgroupStages` and `SubgroupOperations` (Rust's bits); zero derives them from the capabilities, as Rust. Zero
  `Options` still accepts every core WebGPU shader, immediates and `texture_external` included; a caller using an
  optional feature passes the device's capabilities (Rust's `features_to_naga_capabilities` mapping). Every Rust corpus
  shader validates with exactly the capabilities its parameters grant, and fails without any one of them.
- **Validator: an expression used before it is in scope is an error**, as Rust naga's `NotInScope`. It found two
  places where naga produced such IR: the WGSL frontend emitted an `atomicStore` value after the store, and
  `ProcessOverrides` remapped `Emit` ranges by their ends, emitting an expression twice (gfx-rs/wgpu#10646); both
  fixed.
- **Breaking: the IR has only the kinds Rust naga's IR has** (ADR-010 B6). `ir.ExprAlias`, `ir.ExprPhi`,
  `ir.PhiIncoming` and `ir.PhiPredKey` existed for the DXIL backend's SSA pass and now live inside it;
  `ir.AtomicStore` and `ir.AtomicLoad`, which nothing produced (an atomic load is a `Load`, a store a `Store`, as in
  Rust), are removed. `valid.Validate` reports an expression kind it does not know instead of accepting it.
- **Breaking: `naga.ProcessOverrides(module, info, OverrideOptions) (*ir.Module, valid.ModuleInfo, error)`**, as Rust
  naga's `process_overrides`: it takes the `ModuleInfo` of the caller's validation and returns the module's info.
  With nothing to do (no overrides, and no entry point to pick out of several) it returns the module and that info as
  they are; otherwise it validates the specialised module again, structure only (every capability allowed, as Rust),
  and returns its new info: capabilities are checked by the caller's `valid.Validate`.
- **Breaking: IR names and widths follow Rust naga** (ADR-010 N1, N6, N7, N8): `valid.Capabilities` is `uint64`, as
  Rust's bits go above 31, and `CapAll` sets every bit; `MathQuantizeF16` is `MathQuantizeToF16` and
  `BuiltinClipDistance` is `BuiltinClipDistances`; `ExprLocalVariable.Variable` is a `LocalVariableHandle` and
  `Function.Body` an `ir.Block`; the exported `ir.Validator` type, never usable from outside, is unexported.
- **Breaking: every `DefaultOptions()` is the zero `Options`.** They had drifted from the safe zero values:
  `msl.DefaultOptions` gave `ReadZeroSkipWrite` everywhere (now `Restrict`), `spirv.DefaultOptions` SPIR-V 1.1 with
  native f16 inputs and outputs (now 1.0 and the f32 polyfill; native f16 IO needs `SHADER_F16` and device support, so
  it is opt-in). `glsl` (3.30), `dxil` (shader model 6.0) and `hlsl` behave as before. `msl.DefaultBoundsCheckPolicies`
  is removed: wgpu's Metal policies are `ReadZeroSkipWrite` on every field of `backend.BoundsCheckPolicies`.
- **Breaking: the three meanings of "capabilities" have three names.** `spirv.Options.Capabilities` (extra
  capabilities to declare) is `ExtraCapabilities`; `spirv.Options.CapabilitiesAvailable` (the allowed set, Rust naga's
  `capabilities`) is `AllowedCapabilities`; `naga.CompileOptions.Capabilities` (what the IR validator allows) stays.
- **Breaking: GLSL writer flags are named fields, and GL clip space is converted at the zero value.**
  `glsl.Options.WriterFlags` and the `glsl.WriterFlag*` constants are replaced by `SkipAdjustCoordinateSpace`,
  `ForcePointSize` and `TextureShadowLod`. A vertex entry point now converts `gl_Position` to GL clip space by
  default, as Rust naga's default flags and wgpu-hal's GLES backend do; the zero `WriterFlags` left it unconverted.
  Removed, as they had no effect: `ExplicitTypes`, `DebugInfo`, `Minify`, the `Sampler`/`Texture`/`Uniform`/
  `StorageBindingBase` offsets and `ForceHighPrecision` (ES output always declares `precision highp float;`).
- **Breaking: `spirv.Options.AdjustCoordinateSpace` works, and `Validation` is removed.** The field was accepted and
  ignored; it now negates the y of every `Position` output after the store, as Rust naga's `ADJUST_COORDINATE_SPACE`.
  The zero value leaves positions as they are (Vulkan flips y with a negative viewport height; wgpu-hal sets the flag
  only for devices that ignore one, although Rust's `Options::default()` has it on). `Validation` did nothing.
- **Breaking: msl vertex pulling is one option.** `msl.Options.VertexPulling *msl.VertexPullingOptions{VertexBuffers}`
  replaces `VertexPullingTransform` and `VertexBufferMappings`; `msl.PipelineOptions` and `msl.CompileWithPipeline`
  are removed (`EntryPoint` and `AllowAndForcePointSize` live in `msl.Options`).
- **Breaking: shared bounds-check policies.** `spirv`, `msl`, `glsl`, `hlsl`, `dxil` and `naga.CompileOptions` `BoundsCheckPolicies` are
  `backend.BoundsCheckPolicies`; the constants follow Rust naga's order, and the zero value is `BoundsCheckRestrict`
  on every field, which WebGPU requires (Rust's default is `Unchecked`; a device with robust buffer and image access
  can set `Buffer` and `ImageLoad` to it). msl's `Image` field is `ImageLoad`, as in Rust and the other backends, and
  `msl.BoundsCheckPolicies.Contains` is gone; `msl.DefaultBoundsCheckPolicies` still returns `ReadZeroSkipWrite`
  everywhere. glsl's `ImageStore` field, which nothing read, is gone (Rust has none); `BindingArray` has no effect
  there, as GLSL has no binding arrays. `hlsl.Options.RestrictIndexing` and `dxil.Options.RestrictIndexing` are replaced by `Index` (function, private,
  workgroup memory and values) and `Buffer` (uniform buffers whose `BindTarget.RestrictIndexing` is set, as in Rust);
  storage buffers and image loads are bounds-checked by Direct3D; `ReadZeroSkipWrite` on `Index`, `Buffer` or
  `BindingArray` is refused. `BindingArray` `Restrict` now clamps binding-array indices in HLSL and DXIL too, which Rust's HLSL
  writer never checks. An unbounded binding array under `Restrict` in SPIR-V, HLSL and DXIL takes its size from the binding
  map (`BindingArraySize`), as wgpu passes it; without it compiling fails. GLSL ES cannot query a texture's levels or samples, so it
  cannot check the level or sample of a `textureLoad`: a GLSL ES target sets `ImageLoad` to `Unchecked`, as wgpu-hal
  does below desktop GLSL 4.30, or compiling such a load fails with an error that says so.
- **Breaking: one call from WGSL to IR, and Rust's error shape** (ADR-010 N3, N4). `wgsl.Parse(source,
  wgsl.ParseOptions{}) (*ir.Module, wgsl.ParseInfo, error)` replaces the lexer, parser, AST and lowerer that were
  public (`wgsl.NewLexer`, `Tokens`, `NewParser`, `Module`, `Lower`, `LowerWithSource`, `LowerWithWarnings`,
  `LowerResult`, `Warning`, `Span`, `Position`), as Rust naga's `front::wgsl::Frontend::parse`; the module is not
  validated. Its error is a `*wgsl.ParseError{Message, Labels, Notes}`: `Error()` is the message alone, as Rust's
  Display; `Location(source)` gives the line and column and `Format(source, path)` renders the labelled lines as
  Rust's `emit_to_string_with_path`. The parser's further errors are notes. Warnings come in
  `ParseInfo.Warnings []wgsl.Diagnostic{Message, Span}`. Spans are one type, `ir.Span{Start, End}` in bytes, with
  `Location(source) ir.SourceLocation{Line, Column, Offset, Length}` (Rust's `Span::location`; columns count bytes).
  The root package keeps `Compile`, `CompileWithOptions` (its parse error now reads `wgsl:<line>:<column>: <message>`
  and wraps the `*wgsl.ParseError`), `ProcessOverrides` and their types; removed are `naga.Parse`, `Lower`,
  `LowerWithSource`, `LowerWithCapabilities` (use `wgsl.Parse` and `valid.Validate`), `GenerateSPIRV` (`spirv.Compile`),
  `Validate` (`valid.Validate`) and the `Cap*` constants (`valid.Cap*`).
- **Breaking: error categories every backend shares** (ADR-010 N9). The new `backend.ErrUnsupported` is wrapped by
  every refusal of what a target cannot express: an option value a backend refuses, a shader model or GLSL version
  below what the shader needs (`*backend.VersionError`, `*glsl.MissingFeaturesError`), a built-in without a name
  there, a construct a backend cannot write (`hlsl`'s `*Error` of kinds `UnsupportedFeature`, `UnsupportedType`,
  `InvalidShaderModel`). Messages are unchanged; `errors.Is(err, backend.ErrUnsupported)` tells "this target cannot"
  from a broken module or a missing binding (`backend.ErrMissingBinding`). `naga.ErrEntryPointNotFound` is removed:
  `ProcessOverrides` wraps `backend.ErrEntryPointNotFound`, as the backends do.
- **Breaking: `ir.StorageFormatUnknown` is `StorageFormatUndefined`** (ADR-010 R1), the zero value meaning "no format
  set", as webgpu.h's `Undefined = 0`. The validator rejects a storage image with it, and the WGSL frontend rejects an
  unknown format name (`unknown storage format: \`x\``, Rust naga's text); both left the format undefined before, and
  the backends wrote some format for it.
- **Breaking: one binding key, and each backend exports its contract only** (ADR-009 row 1, ADR-010 F, D10). Every
  binding map is keyed by `ir.ResourceBinding{Group, Binding}`: `spirv.ResourceBinding`, `hlsl.ResourceBinding`,
  `glsl.BindingMapKey` and `dxil.BindingLocation` are removed (same fields; msl already used `ir.ResourceBinding`).
  `spirv` keeps `Compile`, `Options`, `TranslationInfo`, `Version`, `BindingInfo` and `Capability`, now a real
  `uint32` type with constants of the SPIR-V numbers (it was an alias of an internal type); its binary writer
  (`ModuleBuilder`, `Writer`, `Instruction`, `Block`…), every opcode and enumeration constant and
  `StorageFormatToImageFormat` are internal, as in Rust naga. `hlsl` keeps `Compile`, `Options`, `TranslationInfo`
  and its binding types; its type-name and keyword helpers (`ScalarToHLSL`, `BuiltInToSemantic`, `Escape`,
  `IsReserved`…), helper-name constants, `Writer`, `FeatureFlags`, `Io`, `RegisterType`, `Span`,
  `DefaultBindTarget` and the `BindTarget.With*` methods are gone. `hlsl.Error`, `ErrorKind`, `NewError*` are
  removed: `Compile` never returned them (it returned the internal error), so `errors.As` on them never matched;
  branch with `backend.ErrUnsupported` and `backend.ErrMissingBinding`. `hlsl.TranslationInfo` keeps
  `EntryPointNames`, as Rust's reflection; `UsedFeatures`, `RequiredShaderModel`, `RegisterBindings` and
  `HelperFunctions` are removed. No public package declares a type alias any more.
- **Breaking: two barrier statements, as Rust** (ADR-010 E3). `ir.StmtBarrier` is `ir.StmtControlBarrier`, and the new
  `ir.StmtMemoryBarrier{Flags}` (Rust's `Statement::MemoryBarrier`) orders memory without synchronizing execution, so
  a SPIR-V `OpMemoryBarrier` has an IR form for the SPIR-V and GLSL frontends. Every backend writes it as Rust does:
  SPIR-V `OpMemoryBarrier`, GLSL `memoryBarrier*()` without `barrier()`, HLSL `DeviceMemoryBarrier()` /
  `GroupMemoryBarrier()`, MSL `threadgroup_barrier` (Metal has no memory-only barrier), DXIL `dx.op.barrier` without
  the thread-group sync (DXC's lowering of the HLSL intrinsics). WGSL has no memory barrier; its output is unchanged.
- **Breaking: one storage access bit set** (ADR-010 E2). `ir.StorageAccess` is Rust naga's bit set,
  `StorageAccessLoad | StorageAccessStore | StorageAccessAtomic` (1, 2, 4), for storage buffers
  (`GlobalVariable.Access`) and storage images (`ImageType.StorageAccess`). It replaces `ir.StorageAccessMode`
  (`StorageRead`, `StorageReadWrite`) and the image enum (`StorageAccessRead`, `Write`, `ReadWrite`, `Atomic`), whose
  zeros differed (buffer read_write, image read). The empty set is "unset": the validator rejects it on a storage
  variable or a storage image, rejects a write-only storage variable (Rust's "Storage address space doesn't support
  write-only access") and an access on any other space; hand-built IR states the access. Migration: `StorageRead` →
  `StorageAccessLoad`, `StorageReadWrite` → `StorageAccessLoad | StorageAccessStore`.
- **Breaking: interpolation and sampling are separate, as Rust** (ADR-010 E4). `ir.LocationBinding` has
  `Interpolation *ir.Interpolation` and `Sampling *ir.Sampling` (nil = none, Rust's `Option`) and `PerPrimitive bool`;
  `ir.Interpolation` is `Perspective, Linear, Flat, PerVertex` and `ir.Sampling` is `Center, Centroid, Sample, First,
  Either`, in Rust's order. `ir.InterpolationKind`, `ir.InterpolationSampling` and the old `Interpolation{Kind,
  Sampling}` struct are removed. WGSL `@interpolate(flat, first | either)`, `@interpolate(per_vertex)` (with `enable
  wgpu_per_vertex`) and `@per_primitive` (with `enable wgpu_mesh_shader`) are now represented and written as Rust
  writes them:
  - SPIR-V `PerVertexKHR` with `FragmentBarycentricKHR`;
  - MSL `vertex_value<T>` (MSL 4.0);
  - HLSL `nointerpolation` + `GetAttributeAtVertex` (shader model 6.1) and `: primitive`.

  GLSL refuses `first` sampling (Rust's `FirstSamplingNotSupported`), `per_vertex` and `per_primitive`. DXIL refuses
  `per_vertex` and `per_primitive` (P2-DXIL-074), and SPIR-V and MSL refuse `per_primitive` (no mesh shaders yet).
  **Behaviour:** an integer `@location` input of a fragment shader or output of a vertex shader must be
  `@interpolate(flat)`, as WGSL requires; it was made flat silently, and `valid.Validate` now rejects it with Rust's
  message, as it rejects the other interpolation/sampling combinations Rust's validator rejects. Output for shaders
  without `@interpolate` is unchanged.
- **Breaking: a constant is its init expression, as Rust** (ADR-010 B5). `ir.Constant` is `{Name, Type, Init}`;
  `Init` indexes `Module.GlobalExpressions`. `Constant.Value`, `Constant.IsAbstract` and the types `ConstantValue`,
  `ScalarValue`, `CompositeValue`, `ZeroConstantValue` are removed: the value was a second copy of the init (equal on
  the whole corpus), and an abstract constant is one whose type is abstract. Every backend writes a constant from its
  init, as Rust's writers do; SPIR-V now declares constants in the order of the global expressions, as Rust does (the
  order of two goldens changes, nothing else). The validator rejects an out-of-range `Init`.
- **Breaking: `ir` keeps the data model and the helpers a frontend or backend outside naga needs** (ADR-010 B7).
  New: `ir.Layouter` (`Update(m) error`, `Layout(h) TypeLayout{Size, Alignment}`, Rust's `proc::Layouter`) replaces
  `ir.TypeSize` and `ir.TypeAlignment` with the same numbers; `TypeResolution.Inner(types)` replaces `ir.TypeResInner`;
  `Literal.Type()` replaces `ir.ResolveLiteralType`; `Expression.NeedsPreEmit()` replaces `ir.NeedsPreEmit`;
  `naga.Compact(m, naga.KeepUnused)` (Rust's `compact::compact`, a crate-level module, not under `ir`) replaces
  `CompactConstants`, `CompactExpressions`, `CompactTypes` and `CompactUnused`; `ir.KeepUnused` is `naga.KeepUnused`.
  `ir` has no pass that rewrites a module any more: `InlineUserFunctions`, `ReorderTypes`, `RemapExpressionHandles`
  and `RemapStatementExpressionHandles` are internal, with one copy of each handle walker (a test fails when a new
  IR kind has no case in them). Internal now as well: `CheckWorkgroupSizesResolved`, `ResolvePendingArraySizes`, `IndexableLengthOf`,
  `ConstIndexValue`, `FlattenCompose`, `DeduplicateEmits`, `IsAbstractType`, `ResolveAtomicPointerScalar`,
  `FindFrexpResultType`, `FindModfResultType`.
- **Breaking: the IR carries no expression types of its own** (ADR-010 B4). One internal typifier (Rust's
  `Typifier`: one memoized pass over the arena) types expressions for every backend, the DXIL passes and the WGSL
  frontend; each backend's `Compile` types the module once. `ir.ResolveExpressionType`, `Module.TypeUseOrder` and
  `Module.TypeAliasNames` (never written) are removed. `ExprWorkGroupUniformLoadResult` gains `Ty`, the loaded
  type, as Rust's `WorkGroupUniformLoadResult { ty }`; the frontend now reports a non-pointer argument with Rust's
  message. The typing that each backend redid per expression cost up to ~10× the rest of `Compile` on gg's shaders;
  now it is 1–8% (SPIR-V compile of gg's 25 shaders: 33 ms → 5 ms). Output is unchanged.

### Added

- **Readback corpus: 11 cases** (32 → 43): calls/helper-chain-rt, arg-order-rt, result-both-branches-rt,
  entry-input-arg-rt; loops/switch-break-in-loop-rt; flow/if-in-if-phi-rt; floats/f16-ops-rt;
  uniforms/struct-mixed-rt; vars/private-vec-rt, workgroup-zero-rt, workgroup-composite-rt. Run on Vulkan, DX12
  (FXC and DXIL) on Intel and NVIDIA, GLES and software. They found two DXIL failures beyond the known ones: a
  switch in an inlined helper hangs NVIDIA GPUs (P0-DXIL-055), and DXIL refuses workgroup vectors and emits
  invalid DXIL for workgroup structs (P1-DXIL-066). Both are open, with known failures in the corpus; DXIL is
  opt-in in gogpu/wgpu (`GOGPU_DX12_DXIL=1`). Both are fixed below.
- DXIL regression tests for chains of inlined helpers and of locals (P0-DXIL-055).
- **Readback corpus: 6 more cases** (43 → 49) for the DXIL fixes below: flow/return-in-switch-in-loop-rt,
  entry-return-guard-rt, dead-if-shared-condition-rt; vars/workgroup-split-rt, workgroup-vec-dynamic-rt,
  workgroup-tile-dynamic-rt.
- **Readback corpus: 2 more cases** (49 → 51) for the DXIL inliner fix below: calls/helper-atomic-cmpxchg-rt (an
  atomic compare-exchange whose compare value is computed in the helper) and calls/helper-wg-uniform-load-rt (a
  workgroupUniformLoad in a helper). Before the fix DXIL produced an invalid module for the first and failed to
  compile the second.

### Fixed

- **HLSL for FXC: a helper's `return` inside a `switch` inside a loop read wrong values** (all released versions).
  FXC, the compiler of shader models 5.x and wgpu's default DX12 path, inlines the helper and turns that return
  into the case's `break`: the returned value and the loop exit were lost, without an error (fxc 10.0.26100; the
  readback case flow/return-in-switch-in-loop-rt read 70 for 1021 on Intel and NVIDIA). Below shader model 6.0 such
  a helper now has one exit: each return stores its value and sets a flag, breaks leave the switch and the loop, and
  the one `return` is at the end, which FXC compiles right. Rust naga writes the return in place, as we still do from
  shader model 6.0, where DXC compiles it. Of the 293 WGSL files of the test corpora and gg, only that readback case
  changes (P0-HLSL-033).
- **MSL: `@builtin(clip_distances)` clips** (all released versions). The output member was written as the wrapped
  WGSL array without `[[clip_distance]]`, so Metal ignored it and clipped nothing, without an error. It is now
  `float clip_distances [[clip_distance]] [N];`, filled element by element in the return, as Rust naga writes it
  (BUG-MSL-CLIP-DISTANCES-001); the MSL output of the corpus's clip-distances shader equals Rust's.
- **MSL and GLSL: math functions written as expansions computed their argument several times, without parentheses**
  (all released versions). Exposure: a shader passes a compound expression (not a plain variable, load or constant)
  as the argument of
  - MSL, every language version: an integer `sign`, `firstLeadingBit`, the offset of `extractBits` or `insertBits`;
  - MSL below 2.1: `pack4x*`/`unpack4x*`;
  - GLSL: `pack4x*`/`unpack4x*`, an integer `dot`, and `unpack4x8snorm`/`unorm` or `unpack2x16snorm`/`unorm` on a
    GLSL version without the native function.

  The writers repeated the argument in the code they expand to, so it was computed again each time, and in MSL the
  expansion's operators bound into it: `sign(a & b)` compared `a & (b > 0)`, `firstLeadingBit(a & b)` used `~a & b`,
  `unpack4xI8(a & b)` shifted only `b` — wrong values without an error. The argument is now computed once into a
  temporary, as Rust naga's writers do (P1-MSL-098). No shader of the test corpus or of gg is exposed; the int64 GLSL
  golden's `dot` arguments become temporaries, with the same value.
- **Ray query shaders no longer panic.** Compaction kept the module's special types (the ray intersection struct, the
  external texture parameter types) only when they were named, and never renumbered them, so once an unused type before
  one was removed every backend indexed past the type arena: gfx-rs/wgpu's ray query examples panicked in every
  backend. Special types and a mesh entry point's output types are now kept and renumbered, as Rust naga's compaction
  does. gfx-rs/wgpu's seven ray query examples are vendored and compiled with every backend that writes ray queries.
  Found by @ahmedtd while porting the examples to gogpu/wgpu (gogpu/wgpu#369).
- **SPIR-V ray queries, as Rust naga 55534165.** The committed and candidate intersection helpers read barycentrics
  and front face for every hit, not only triangle hits (they branched on "not none" instead of "triangle"), and
  `rayQueryProceed` called `OpRayQueryProceedKHR` again after traversal had finished, which SPIR-V leaves undefined
  (HLSL does not); it now returns false without the call, as Rust naga does.
- **Breaking: the validator rejects operations a stage cannot run** (all released versions accepted them), as Rust
  naga's `ForbiddenStageOperations`: `discard` outside a fragment shader; control and memory barriers and
  `workgroupUniformLoad` outside compute-like stages; `textureSample`, `textureSampleBias`, `textureSampleCompare`
  and derivatives outside a fragment shader. An entry point is checked with every function it calls ("Entry point
  main at Vertex is invalid: Uses operations forbidden at this stage"). The WGSL spec makes each a shader-creation
  error; the backends wrote code the driver rejects or that has no defined result. Sampling at an explicit level, at
  level zero or with gradients stays valid in every stage. No shader of the test corpus or of gg is affected
  (P1-IR-028).
- **Breaking: `enable` directives are checked** (all released versions ignored every name but `swizzle_assignment`).
  The WGSL spec makes each of these a shader-creation error; Rust naga checks them the same way, except where noted:
  - An unknown name is "unknown enable-extension `x`". Known: `f16`, `clip_distances`, `dual_source_blending`,
    `subgroups`, `subgroup_size_control`, `primitive_index`, `draw_index`, `swizzle_assignment`, `wgpu_mesh_shader`,
    `wgpu_ray_query`, `wgpu_ray_query_vertex_return`, `wgpu_ray_tracing_pipeline`, `wgpu_cooperative_matrix`,
    `wgpu_per_vertex`, `wgpu_binding_array`, `wgpu_int16`, `wgpu_debug_printf`.
  - A feature used without its extension is "the `x` enable extension is not enabled", at the use:
    - `f16`: the `f16` type, `vecNh`, `matCxRh`, `h` literals;
    - `clip_distances`, `primitive_index`, `draw_index`: the built-in values of those names;
    - `dual_source_blending`: `@blend_src`;
    - `subgroups` (or `subgroup_size_control`, which enables it): the built-in values `subgroup_invocation_id`,
      `subgroup_size`, `subgroup_id` and `num_subgroups`, the spec's 21 `subgroup*` functions and the 4 `quad*`
      functions;
    - `wgpu_binding_array`: `binding_array`;
    - `wgpu_ray_query` or `wgpu_ray_tracing_pipeline`: `acceleration_structure`, `ray_query`, `RayDesc`,
      `RayIntersection`; `wgpu_ray_query_vertex_return`: `vertex_return`;
    - `wgpu_mesh_shader`: `@task`, `@mesh`, `@payload`, `@per_primitive`, `var<task_payload>` and the mesh output
      built-ins; `wgpu_ray_tracing_pipeline`: the ray tracing stages and payload address spaces; `wgpu_per_vertex`:
      `@interpolate(per_vertex)`; `wgpu_int16`: `i16`/`u16`; `wgpu_cooperative_matrix`: `coop_mat*`;
      `wgpu_debug_printf`: `debugPrintf`.

    The gate is Rust's for every name; some of these features are not implemented by this frontend yet and still
    fail with the enable: `i16`/`u16`, `coop_mat*`, `debugPrintf`, `vertex_return`, the ray tracing pipeline stages
    and payloads, `subgroupElect` and `@subgroup_size`.
  - A directive after the first declaration is "expected global declaration, but found a global directive".
  - Beyond Rust, by the spec: `enable subgroups;` is accepted (Rust rejects it as not yet supported) and required for
    the subgroup built-ins listed above (Rust requires nothing); `subgroup_size_control` is accepted and enables
    `subgroups`. `subgroupBarrier`, a wgpu function the spec does not define, needs no enable, as in Rust.

  Add the `enable` line your shader is missing; every shader of gg and of the test corpora already validates, except
  Rust's own `subgroup-operations` test input, which cannot carry `enable subgroups;` for Rust (P1-WGSL-098).
- **Breaking: the validator checks the operand of a unary operator** (all released versions accepted any), as Rust
  naga: negation takes a float or signed integer, `!` a bool, `~` an integer, each a scalar or vector, as the WGSL
  spec has them. `-m` of a matrix, `-x` of a `u32` and `~f` of a float compiled to whatever each backend made of them
  (SPIR-V failed late, GLSL wrote it); they are now "Operation Negate can't work with [3]" (Rust's text, with the
  operand's expression handle). No shader of the test corpus or of gg is affected (P1-WGSL-096).
- **Breaking: the validator checks the operands of binary operators** (all released versions accepted any), as
  Rust naga: `+ - * / %` and comparisons take concrete numbers of one type (with WGSL's scalar–vector and
  matrix–vector shapes for `*`), `& | ^` integers (and `& |` bools), `&& ||` bools, shifts an integer shifted by a
  `u32` of its size. `f & f` on floats, `mat2x2f() * mat3x3f()`, `u32 + i32` and `vec2<bool> < vec2<bool>` compiled to
  whatever each backend made of them; they are now "Operation And can't work with [2] (of type Vector { size: Tri,
  scalar: Scalar { kind: Float, width: 4 } }) and [2] (of type …)" (Rust's text). Rust's checks of a constant zero
  divisor and a constant shift amount past the bit width are not ported: they also reject a valid `let z = 0u; x / z`
  (a `let` is run time in WGSL); the WGSL frontend will check const-expressions instead (P1-IR-029).
- **Breaking: `select()` takes a bool condition** (all released versions accepted any), as the WGSL spec's overloads
  and Rust naga: a `bool` with scalar or vector values, or a `vecN<bool>` with `vecN` values, and both values of one
  type. A float condition such as `select(a, b, step(e, x))` is "Expected selection condition to be a boolean value,
  got Vector { size: Tri, scalar: Scalar { kind: Float, width: 4 } }" (Rust's text); write the comparison instead,
  `select(a, b, x >= e)`, which selects the same values. The backends had disagreed on such a condition: SPIR-V
  compared it with zero, HLSL wrote a ternary DXC rejects, GLSL a `mix()` that is not a select for other weights, and
  DXIL invalid bitcode. The SPIR-V backend's conversion is removed. gg's `blend.wgsl` (`blend_soft_light`) uses this
  shape; it needs the gg release that fixes it (P1-WGSL-095).
- **Breaking: `var<immediate>` rules** (all released versions accepted any), as the WGSL immediate-data proposal and
  Rust naga have them: the store type holds no array, at any depth of its structs ("Global variable [0] 'im' is
  invalid: Type is not valid for use as a immediate data"), and an entry point uses at most one immediate variable,
  its callees included ("Entry point main at Compute is invalid: More than 1 immediate data variable is used"); two
  entry points may use one each. Every backend compiled such shaders before; GLSL refused them only in its writer
  (P1-WGSL-097).
- **Validator: two entry points may put their own resource at one binding.** Any two globals with the same
  `@group`/`@binding` in a module were rejected; as Rust naga, a collision is now checked per entry point, among the
  globals it uses, callees included ("Entry point main at Compute is invalid: Bindings for [1] conflict with other
  resource"). Shaders Rust accepts, among them the corpus's `image` and `shadow`, validate now; a new test validates
  the whole corpus.
- **DXIL output is the same on every run.** Promoting locals to SSA values walked the variables in map order where it
  creates phis and zero values, so a shader with several promoted locals (gg's `flatten.wgsl` and `path_count.wgsl`)
  got its phis in a different order on each compile; every order was equivalent, but the bytes changed and pipeline
  caches missed. Since 0.17.4, which added this pass. A new test compiles every corpus shader and gg's production shaders with each backend
  several times and requires the same bytes. gg's shaders are now vendored, with their license and provenance, so the
  gg production test runs everywhere instead of skipping when no gg checkout sits next to naga.
- **DXIL: analyses skipped operands of some expressions and statements.** Dead-code elimination, input-usage masks
  and the emitter's handle visitors missed image sample and query levels, a ray query's intersection operand, an
  atomic compare-exchange's compare value, subgroup shuffle/broadcast lanes and ray-query function operands, so an
  operand reachable only through them could be dropped or left out of a signature mask. Every visitor now covers
  every IR kind, and a test fails when a new kind or operand is missed (DXIL output for the corpus is unchanged).
- **GLSL: 64-bit constants kept only their low 32 bits.** A `u64`/`i64` module constant was written through its low
  word without the 64-bit suffix: `const big: u64 = 5000000000lu;` became `const uint64_t big = 705032704u;`. Module
  constants are now written by the same literal writer as everything else (`5000000000ul`).
- **DXIL: inlined helpers could read the wrong values.** The inliner's statement walker had no case for
  `workgroupUniformLoad`, ray queries, subgroup operations and image atomics, and did not remap the compare value of
  an atomic compare-exchange, so a helper inlined into its caller kept handles that pointed at unrelated caller
  expressions. One shared walker now serves inlining, compaction and overrides. The ray-query shaders, which this
  failed to compile, now compile and fail DXIL validation for another reason (P1-DXIL-075).
- **`@early_depth_test`: `unchanged` meant `force`, and SPIR-V ignored it** (ADR-010 E1). `ir.EarlyDepthTest` is
  Rust naga's shape, `ir.EarlyDepthForce{}` or `ir.EarlyDepthAllow{Conservative}` (it was a struct with only the
  conservative depth, so `force` and `unchanged` were one value, both writing GLSL `layout(early_fragment_tests)`).
  SPIR-V now writes `EarlyFragmentTests`, `DepthGreater`, `DepthLess` or `DepthUnchanged`, as Rust's writer does; GLSL
  writes `layout (depth_unchanged) out float gl_FragDepth;` for `unchanged`, and neither below GLSL 1.30 / ES 3.10
  (Rust's version check). An unknown word or a missing argument is an error ("unknown conservative depth: `x`", Rust's
  text); it was taken as `force`. **Breaking:** `EntryPoint.EarlyDepthTest` is the interface, nil for none.
- **WGSL storage access words** (ADR-010 E2). `texture_storage_*<f, atomic>` lowered as `read_write`, an unknown
  access word as `write`, and a storage texture without an access was accepted. `atomic` is now load, store and
  atomic, as Rust; an unknown word is "unknown access: \`x\`" (Rust's text); a missing access is an error.
- **`@builtin(draw_index)` and `@builtin(barycentric_no_perspective)` compiled as the fragment coordinate.** The IR
  had no such built-ins and the lowerer named every built-in it did not know `position`, with no error. The IR has
  `BuiltinDrawIndex` and `BuiltinBarycentricNoPerspective` now (Rust naga's `DrawIndex` and
  `Barycentric { perspective: false }`), and an unknown built-in name is an error. Every backend writes them or
  refuses the entry point, as Rust naga does:
  - SPIR-V: `BuiltIn DrawIndex` with `DrawParameters` and `SPV_KHR_shader_draw_parameters`; `BaryCoordNoPerspKHR`.
  - GLSL: `gl_BaryCoordNoPerspEXT`. The draw index is `gl_DrawID` from GLSL 4.60. The new
    `glsl.Options.DrawParameters` (Rust's `DRAW_PARAMETERS`) says the device has `GL_ARB_shader_draw_parameters`:
    the draw index is then `gl_DrawIDARB` at any desktop version, and `instance_index` adds `gl_BaseInstanceARB`
    instead of the `naga_vs_first_instance` uniform. Below 4.60 without it, and on GLSL ES, the draw index is an
    error (`DRAW_INDEX`); Rust writes `gl_DrawID`, which no earlier GLSL declares.
  - HLSL: `noperspective float3 … : SV_Barycentrics`. SV_Barycentrics and SV_ViewID need shader model 6.1, so
    barycentrics below it are a `*backend.VersionError` too (Rust writes them at any model). The draw index and
    point size have no semantic and are refused ("Unsupported builtin" in Rust); they were written `SV_Position`.
  - MSL: `[[barycentric_coord, center_no_perspective]]`, MSL 2.3. Barycentrics are now members of the `[[stage_in]]`
    struct, as in Rust naga (fc9060f5). The draw index is refused (Rust's `UnsupportedBuiltIn`).
  - DXIL: the draw index, point size and both barycentrics are refused; the semantic mapper named them
    `SV_Unknown<N>`, so the corpus barycentrics and draw-index shaders passed the validator with a wrong signature.
  - SPIR-V refuses an entry point with a built-in it has no mapping for, instead of writing `Position`.
- **SPIR-V 1.5 and later: no explicit layout on Function and Private variables.** Vulkan forbids `ArrayStride`,
  `Offset` and `MatrixStride` on the types of Function and Private variables from SPIR-V 1.5 on
  (VUID-StandaloneSpirv-None-10684), and the validation layer rejected every shader with a local or private array or
  struct at the version a Vulkan 1.2 device takes. Those variables now take layout-free types, copied to and from the
  decorated ones with `OpCopyLogical`, as Workgroup variables already did; up to SPIR-V 1.4 the output is unchanged.
  Rust naga has the same defect (gfx-rs/wgpu#7696). The spirv-val corpus now also runs at the Vulkan environment of
  each version consumers write (1.0, 1.3, 1.5, 1.6). It found three more problems, open under Known issues.
- **SPIR-V: `@invariant` was dropped.** The position built-in it marks now carries the `Invariant` decoration, as in
  Rust naga; without it the vertex position could differ between pipelines that share it. The `SampleMask` built-ins
  share one `array<u32, 1>` type instead of declaring one each.
- **SPIR-V: checked image loads were invalid SPIR-V** in three shapes, found when `Restrict` became the default and
  spirv-val ran over the corpus with it: `Restrict` on `u32` coordinates built its vector of ones from an `i32` one
  (Rust naga does the same); `ReadZeroSkipWrite` on a multisampled or storage texture branched without an
  `OpSelectionMerge`; and both queried a `texture_external` with `OpImageQuerySize`, which only multisampled and
  storage images take (level 0 is queried now).
- **GLSL: a feature the target version lacks is an error**, as Rust naga's `check_availability` makes it, instead
  of GLSL the driver rejects: a compute shader, a storage buffer or `sample` interpolation on GLSL 3.30, and a
  checked `textureLoad` level or sample on GLSL ES (which has no `textureQueryLevels`) compiled before. The error is a
  `*glsl.MissingFeaturesError` (target version, Rust's feature names, and whether the ImageLoad checks asked for
  them), for `errors.As`. Features are
  now collected only from the globals the entry point uses, as in Rust, so an entry point beside a storage buffer it
  does not use no longer asks for `GL_ARB_shader_storage_buffer_object`.
- **DXIL: silent miscompiles of control flow.** A `break` in a `switch` inside a loop left the loop (P0-DXIL-057);
  a `return` inside control flow of an entry point did nothing, so out-of-range invocations past a bounds guard
  kept writing (P0-DXIL-052); `discard` was dropped (P0-DXIL-068). Every return of an entry point now branches to
  one exit block, as DXC emits it, and an early return in an inlined helper is lowered with a returned flag and
  guards (Mesa `nir_lower_returns`) instead of a break in a synthetic loop, which a `switch` or an inner loop caught.
- **DXIL: every helper is inlined**, as DXC and Mesa do. Standalone helpers with control flow read back garbage or
  hung NVIDIA GPUs (P0-DXIL-053, P0-DXIL-055); wgpu's readback run reads every case correctly with them inlined.
- **DXIL: workgroup memory.** Workgroup vectors, matrices, structs and arrays of them were refused at compile time
  or gave invalid DXIL (P1-DXIL-066); workgroup memory is now split into scalars by one pass before the emitter, as
  DXC's SROA and Mesa's shared lowering do. In v0.20.4 and v0.20.5 two shapes compiled to DXIL the validator
  accepts but that read wrong values: a workgroup vector, or an array of vectors written whole per element, read
  only through a run-time component index kept just one component per vector.
- **DXIL: `var<private>` vectors** kept only their first component; private variables are now locals of the entry
  point, as Mesa lowers them (P0-DXIL-059).
- **DXIL: dead code elimination.** A condition shared by two `if`s, one of them with nothing live in it, failed to
  compile (P1-DXIL-061); dead `if`s and `switch`es are now removed structurally and liveness computed again, as
  DXC's CFGSimplification before DCE. Liveness through chains of pure calls is computed to a fixed point.
- **IR validator:** `break`, `continue` and `return` are checked as Rust naga's `ControlFlowAbility`, with its
  messages: a `break` in a `switch` outside a loop is valid.

### Known issues

- **SPIR-V for Vulkan** (found by the new Vulkan-environment validation): `subgroupBarrier` uses memory semantics
  Vulkan rejects (P2-SPV-013); the workgroup zero-initialization of an entry point that reads `local_invocation_id`
  and `local_invocation_index` declares a second LocalInvocationId input (P2-SPV-014).
- **DXIL:** `@builtin(barycentric)` and `@builtin(barycentric_no_perspective)` are refused; SV_Barycentrics is not
  written yet (P2-DXIL-073). HLSL writes it from shader model 6.1.
- **WGSL spec gap:** an integer division or remainder by a const-expression zero (`x / 0u`) and a shift by a
  const-expression of at least the bit width (`x << 32u`) are shader-creation errors in the WGSL spec and are still
  accepted. Rust naga's validator check is not ported because it also rejects valid shaders that divide or shift by a
  `let`; the frontend will check const-expressions in the next minor (P1-WGSL-101).
- **DXIL:** `exp()` and `log()` are refused (P1-DXIL-078), and some function-local arrays indexed at run time do not
  compile (P1-DXIL-079 and the local-aggregate cards); both are compile errors, planned for v0.21.1. DXIL is opt-in
  in gogpu/wgpu.

## [0.20.5] - 2026-10-31

Most of this release is @roffe's work on the GLSL, MSL, SPIR-V and DXIL
backends. Thank you!

### Added

- `ClampFragDepth` in `spirv.Options`, `msl.Options` and `glsl.Options`:
  WebGPU clamps `frag_depth` to the viewport's depth range, and Vulkan,
  Metal and GL do not. With the option set, a fragment entry point clamps
  the depth it writes to two `f32`, min then max, at
  `ClampFragDepth.Offset` of its immediate data: push constants in
  SPIR-V, the immediates buffer in MSL, the immediates uniform in GLSL,
  after the entry point's own immediate data. GLSL lists the two floats in
  `TranslationInfo.ImmediateItems`. This is Dawn's model. Rust naga's
  SPIR-V writer clamps to 0..1 by default instead; a nil option clamps
  nothing. (#124, by @roffe)
- Choosing how workgroup memory is zeroed: `spirv.Options.ZeroInitializeWorkgroupMemory`
  (`ZeroInitWorkgroupPolyfill`, the zero value; `ZeroInitWorkgroupNative`
  with `OpConstantNull` initializers for devices with
  `shaderZeroInitializeWorkgroupMemory`; `ZeroInitWorkgroupNone`) and
  `glsl.Options.SkipWorkgroupMemoryZeroInit`, as Rust naga allows for
  every backend (#135, by @roffe); `dxil.Options.SkipWorkgroupMemoryZeroInit`
  (#134, by @roffe). These options change to one shape across the
  backends in 0.21.0.
- `glsl.Options.BoundsCheckPolicies` gets `Index` and `Buffer`; `Restrict`
  clamps indices, so an index out of bounds cannot read outside an array
  on GL, where a robust context covers buffers only. (#120, by @roffe)
- DXIL: `Options.RestrictIndexing` clamps run-time indices into function,
  private and workgroup arrays, matrices and vectors, and
  `BindTarget.RestrictIndexing` those of a constant buffer, as the HLSL
  options do. `Options.FragmentEntryPoint`, `SpecialConstantsBinding` and
  `DynamicStorageBufferOffsetsTargets` work as their HLSL counterparts.
  (#128, by @roffe)
- `BindTarget.DynamicStorageBufferSizeIndex` in `hlsl` and `dxil`: the
  index of a dynamically offset storage binding's size in the dynamic
  offsets constant buffer, so `arrayLength()` counts the binding as WebGPU
  does. (#132, by @roffe)
- GPU readback corpus in `testdata/readback`: compute shaders with their
  input buffers and the values a correct backend writes back. gogpu/wgpu runs
  every case on each backend and adapter; `TestReadbackCorpusCompile` checks
  that every naga backend compiles and validates each case. Format and rules
  are in `testdata/readback/README.md`. (#141, #142)
- Third-party test inputs in `testdata/upstream`, copied verbatim with their
  license, provenance and a manifest checked by `TestUpstreamTrees`. Seven
  SPIR-V tests that compile Rust naga and gfx-rs/wgpu example shaders read a
  directory outside the repository and were skipped everywhere else, CI
  included; they now run. (#143)
- `glsl.TranslationInfo.ImmediateItems`: the GL uniforms that carry an entry
  point's `var<immediate>` data, each with its GLSL access path, type, byte
  offset and size, so a GL runtime can feed immediate data with
  `glGetUniformLocation` and `glUniform*` (Rust naga's
  `ReflectionInfo::immediates_items`). Offsets follow the variable's WGSL
  layout, including `@size` and `@align`. The GLSL backend now refuses an
  entry point that uses two immediate variables, and arrays in immediate
  data, which WGSL does not allow. (#144)

### Fixed

- **DXIL: buffers read and written at the wrong bytes** — constant buffer
  values are now read at their WGSL offsets (two-row matrix columns 8
  bytes apart, struct padding, integer members), storage buffer access
  chains such as `data[3].z` and `data[i][j]` reach the right bytes, and
  padded values (a struct of two `vec3`, `mat3x3`) load and store at their
  WGSL offsets. 64-bit fields of mixed structs and `f16` values (now
  native 16-bit, shader model 6.2) load and store as DXC does, and the
  dynamic offsets of storage buffers are added to their addresses.
  (#128, by @roffe)
- **DXIL: wrong values from locals, operators and depth textures** — a
  run-time index into an array value picked the first element (a
  fullscreen triangle from a `let` array put every vertex at the first);
  unary operators, `sign` and matrix conversions applied to the first
  component only; depth samples and loads were vectors; inlined local
  copies and the stores of a local read into another live local were lost
  (the boids example lost its flocking rules). A component the emitter has
  no value for is now an error instead of whatever value came next.
  (#128, by @roffe)
- **DXIL: bindings and signatures** — a sampler read its heap slot at the
  wrong register and its handle ignored the heap's first register; a
  fragment result that is not a struct went to row 0 instead of the row of
  its location; vkd3d-shader refused modules without a pointer type for
  every function; external textures were written as a texture of ints and
  are now refused. (#128, by @roffe)
- **DXIL: workgroup memory started undefined** — the HLSL, MSL, GLSL and
  SPIR-V backends zero it as WebGPU requires; DXIL now does too, and a
  64-bit integer zero is a 64-bit constant. Workgroup matrices are refused
  for now. (#134, by @roffe)
- **`arrayLength()` of a storage buffer bound with a dynamic offset** —
  HLSL and DXIL counted from the bind group's offset to the end of the
  buffer, whatever the binding size; see `DynamicStorageBufferSizeIndex`
  above. Rust naga has the same problem. (#132, by @roffe)
- **Two-row matrices in uniform buffers** — WGSL puts the columns of a
  `matCx2` 8 bytes apart, and std140 rounds them up to 16, so a `mat2x2`
  in a uniform struct read its second column, and every member after it,
  from the wrong place. SPIR-V (the Vulkan validation layer refused these
  shaders) and GLSL now declare such types std140-compatible and convert
  on load, and so do `f16` matrices of three and four rows in SPIR-V.
  Rust naga's GLSL writer still has this bug. (#125, by @roffe)
- **GLSL** — below GLSL 430 and ES 310 a storage buffer became a std140
  uniform block that a GL backend bound at the wrong buffer, and is now an
  error, as in Rust naga; texture/sampler pairs sampled in helper
  functions got no mapping; a texture sampled with two samplers silently
  used one of them and is now an error; depth textures sampled without a
  comparison were declared as shadow samplers and did not compile;
  `texelFetch` under the `Restrict` image load policy missed its clamped
  level outside sampled texture globals (#120, by @roffe). `f16` types and
  values, which GLSL lacks, are now an error instead of reading other
  bytes, and identifiers starting with `gl_` (reserved by GLSL, refused by
  strict compilers) are renamed as in Rust naga (#129, by @roffe).
- **MSL** — vertex pulling wrote locals the function body did not read,
  so the output did not compile; `PipelineOptions.AllowAndForcePointSize`
  was ignored; kernels now get `max_total_threads_per_threadgroup` from
  MSL 2.1; a resource missing from a per-entry-point map fell back to its
  binding number and is now an error unless `FakeMissingBindings` is set.
  (#121, by @roffe)
- **IR inliner** — an inlined call's arguments that alias the caller's
  variables are read from the caller, and the load that replaces an
  inlined call's result is emitted. (#128, by @roffe)
- **DXIL: local structs and arrays read wrong values** — three silent
  miscompiles, all in 0.20.4; the validator accepted each module.
  - A struct `var` initialized from run-time values read zeros
    (`var s = S(x, y); s.a` gave 0): the store of the constructor was
    dropped when the struct was split into its members.
  - An element or member of a `let` copy of a local array or struct read
    the variable as it was at the use, not at the `let`
    (`let a = arr; arr[0] += 1; a[0]` gave the incremented value). Struct
    and array arguments of a function call had the same bug when another
    argument changed them through a pointer.
  - A struct `var` initialized from a named constant
    (`const cs = S(7, vec2(8, 9)); var s = cs;`) lost the initializer.

  (#145)
- **HLSL: `sign()` of a float returned integer bits** — HLSL's `sign`
  returns `int` for every argument, and the backend wrote it bare, so on
  FXC a `vec4<f32>` received the bit patterns of -1, 0 and 1, and a stored
  `sign(-2.0)` became `0xFFFFFFFF`. The result of a float `sign` is now
  converted back to its type, as in Rust naga. This was listed as a known
  issue of 0.20.4.

### Known issues

The DXIL backend stays opt-in. These are not fixed in this release:
- From 0.20.4, found by GPU readback: a `return` inside a loop is lost;
  one loop shader gives wrong results on NVIDIA only; a helper whose
  result passes through two local variables loses its body; `break`
  inside a `switch` inside a loop leaves the loop.
- A `var<private>` vector, which 0.20.4 lowered to one scalar, is now
  refused with an error. A run-time `Compose` stored to a local struct with
  an array member gives a module the validator rejects, and a local array
  of structs does not compile.
- `select()` with a non-bool vector condition fails DXIL validation. Such
  WGSL is invalid per the spec, and naga does not reject it yet; gg fixes
  its blend shader first.
- gg's `sdf_render` vertex entry point fails validation on its PSV0
  ViewIDState, as in 0.20.4.

## [0.20.4] - 2026-10-29

Most of the fixes below come from @roffe's review of the backends. Thank
you!

### Fixed

- **`%` on negative operands gave the wrong sign or an undefined result**
  — WGSL defines float `e1 % e2` as `e1 - e2 * trunc(e1 / e2)` (sign of
  `e1`). The SPIR-V backend emitted `OpFMod` and the DXIL backend a floored
  remainder, so `-1.5 % 1.0` was `0.5` on Vulkan and on the DXIL path
  instead of `-0.5`; SPIR-V now uses `OpFRem`, DXIL the truncated form.
  Signed integer `%` in SPIR-V no longer uses `OpSRem` (undefined for a
  negative operand in Vulkan without `VK_KHR_maintenance8`), and GLSL
  writes integer `%` as `a - b * (a / b)`, since GLSL leaves `%` undefined
  for negative operands. An integer `/` or `%` the SPIR-V backend cannot
  guard is now a compile error instead of a raw unguarded instruction, as
  in Rust naga. (#118, by @roffe)
- **`countLeadingZeros` and `countTrailingZeros` in SPIR-V, HLSL and
  GLSL** — `countLeadingZeros` returned the index of the highest set bit
  instead of the number of zero bits above it (and 32 for a negative `i32`
  in GLSL); `countTrailingZeros(0)` returned `0xFFFFFFFF` instead of 32.
  (#136, #137, by @roffe; fixes #133)
- **Variables declared without an initializer did not start at zero** —
  SPIR-V emitted function and private variables without an initializer, so
  they started undefined and drivers folded that into whichever value one
  branch assigned (`var x: u32;` set to 77 only on a branch not taken read
  77 on NVIDIA and lavapipe). Such variables are now zero-initialized, in
  DXIL as well. A `var` without initializer declared inside a loop body now
  starts at zero on every iteration on every backend instead of keeping the
  previous iteration's value (the same bug as gfx-rs/wgpu#9489). (#119, by
  @roffe)
- **DXIL: `countLeadingZeros` and `firstLeadingBit` were inverted** —
  DXIL's `FirstbitHi`/`FirstbitSHi` count from the most significant bit;
  the emitter treated them as bit indices, so `countLeadingZeros(1u)` gave
  0 instead of 31 and `countLeadingZeros(-1)` 32 instead of 0. They are now
  lowered as DXC lowers `firstbithigh`, and every vector component gets its
  own operation (vectors produced bitcode the GPU driver rejected). (#139)
- **DXIL: integer division and remainder by zero and `MIN / -1`** — LLVM's
  `sdiv`/`udiv`/`srem`/`urem` are undefined there and the result depended
  on the driver. Run-time operands now get WGSL's results (`e1 / 0 = e1`,
  `MIN / -1 = MIN`, `e1 % 0 = 0`, `MIN % -1 = 0`). (#139)
- **DXIL: vector derivatives and several vector built-ins computed only the
  first component** — `dpdx`, `dpdy`, `fwidth` (all controls), `step`,
  `smoothstep`, `pow`, `sign`, `degrees`, `radians`, `extractBits` and
  `insertBits` emitted their instruction chain once, on component 0. The
  other components took whatever value the emitter had emitted next: wrong
  results where the bitcode stayed well formed (gg's MSDF text measured
  `fwidth` of `tex_coord.x` only; its blend and composite shaders use
  `step(vec3, x)`), and records `dxc -dumpbin` cannot parse ("Invalid
  record") where it did not. `dxc -dumpbin` and naga's own bitcode check
  accepted the well-formed ones.
  These functions are now emitted per component, like the other math
  built-ins and like DXC, which emits one derivative per component. (#138)
- **HLSL: private arrays, vertex outputs, `clip_distances`,
  `primitive_index`** — a module-scope `var<private>` array was declared
  with its size on the type, which FXC and DXC reject; a vertex stage
  paired with a fragment stage that reads no location wrote every output,
  so D3D12 refused the pipeline; `@builtin(clip_distances)` and
  `@builtin(primitive_index)` fell back to `SV_Position` and are now
  `SV_ClipDistance` and `SV_PrimitiveID`, as in Rust naga. (#122, #130, by
  @roffe)
- **WGSL: texture calls on a texture passed as a function argument** — the
  lowerer took the texture's type from a global variable of the same name,
  so `textureLoad` on an array or multisampled texture argument read the
  wrong operands as level, layer or sample. (#127, by @roffe)
- **32-bit targets and `go vet` on Windows** — naga did not build for
  `GOARCH=386` or `arm`, and `GOOS=windows go vet` reported six misuses of
  `unsafe.Pointer` in the DXC validator bindings. (#126, by @roffe)

### Known issues

The DXIL backend stays opt-in. GPU readback tests found these, not fixed in
this release: a `return` inside a loop is lost; one loop shader gives wrong
results on NVIDIA only; a helper whose result passes through two local
variables (for example a helper inlined into another helper) loses its
body; `break` inside a `switch` inside a loop leaves the loop.

HLSL: `sign()` of a float vector is written without a conversion, and
HLSL's `sign` returns `int`, so on FXC the result holds the integer bit
patterns of -1, 0 and 1. Rust naga casts the result; the fix is planned
for the next release.

## [0.20.3] - 2026-10-18

### Fixed

- **DXIL: a local `var` with an initializer that changes in a loop started
  from uninitialized memory** — the emitter allocated the variable but never
  stored its initializer. A loop counter `for (var j = 0u; j < 4u; j++)` read
  garbage, so on the GPU the loop body did not run and its writes were lost;
  the same applied to vectors, arrays and structs initialized and then
  changed in a loop (for example the light loop of the `shadow` shader).
  IDxcValidator accepted these modules. The initializer is now stored right
  after the variable's `alloca`, as DXC does (Mesa lowers such initializers
  to stores at the top of the function). Found by a GPU readback test on
  Intel and NVIDIA through the D3D12 DXIL path.
- **DXIL: a loop variable initialized from a run-time value lost its
  initial value** — `for (var j = i; j < n; j++)` (the lowerer stores `i`
  before the loop): the DXIL mem2reg pass removed that store, only then
  found the variable stored inside the loop and left it in memory, so the
  loop read an uninitialized counter (also the corpus `collatz` shader).
  Variables stored inside a loop are now excluded before the pass starts
  rewriting.
- **DXIL: `v[i]` on a local vector with a run-time index used component 0**
  — a local vector is held as one variable per component, and a dynamic
  index fell back to the first one: `v[i] = v[i] + 1u` in a loop over `i`
  read and wrote `v.x` only. Loads now select over the components and
  stores update each component with a select on the index, as Mesa lowers
  indirect accesses.

## [0.20.2] - 2026-10-18

### Fixed

- **`naga.ProcessOverrides` rejected valid shaders that pass an override
  through a `let`** — with `override k: f32 = -1.0;`,
  `let a = min(k, 0.0); o[0] = sqrt(a);` failed with "sqrt built-in function
  argument is out of valid range" (also `log`, and integer division by a
  `let` that is 0). An expression that refers to a `let` is a run-time
  expression in WGSL, so it is no longer evaluated after the override is
  substituted: `sqrt(-1.0)` is written for the GPU, which yields NaN, as
  without the override. Errors in override-expressions themselves
  (`sqrt(min(k, 0.0))` without a `let`) are still reported. Rust naga 30
  rejects these shaders (gfx-rs/wgpu#10646, #9002).

## [0.20.1] - 2026-10-18

Pipeline-overridable constants now go through one pass, a port of Rust naga's
`back::pipeline_constants::process_overrides` on the shared constant evaluator
of v0.20.0 (#93). Callers run it before a backend, as wgpu-hal does in Rust.
This completes v0.20.0, which moved constant evaluation to the shared
evaluator but left pipeline constants on the old float64 folding. The fix
replaces the old override API; see Migration.

### Migration

- Replace `glsl.Options.PipelineConstants` / `msl.Options.PipelineConstants`
  (and `ir.ProcessOverrides`) with
  `naga.ProcessOverrides(module, naga.OverrideOptions{Constants: ..., EntryPoint: ...})`
  before the backend. Every backend now returns an error wrapping
  `ir.ErrUnresolvedOverride` for a module that still uses overrides (DXIL
  emitted the defaults, MSL resolved them itself).
- `naga.Compile` / `CompileWithOptions` apply the defaults themselves.
- Test for a runtime-sized array with `ArraySize.IsRuntimeSized()` instead of
  `Size.Constant == nil`: an array sized by an override has a pending size.
- `ir.CompactConstants(m)` is `ir.CompactConstants(m, ir.KeepUnusedYes)`.

### Added

- **`naga.ProcessOverrides`** with `OverrideOptions{Constants, EntryPoint}`,
  `PipelineConstants`, `EntryPointSelector` and `*PipelineConstantError` with
  the sentinels `ErrOverrideNotFound`, `ErrOverrideMissingValue`,
  `ErrOverrideValueNotFinite`, `ErrOverrideValueOutOfRange`,
  `ErrNegativeWorkgroupSize`, `ErrNegativeMeshOutputMax` and
  `ErrEntryPointNotFound`. Messages are Rust's. The input is never modified;
  the result keeps the selected entry point as `EntryPoints[0]`. Where the
  WebGPU spec decides, it is stricter than Rust: keys are compared exactly
  (Rust also takes `"013"` for `@id(13)`), checked in sorted order (Rust
  iterates a hash map), a selector that matches nothing is an error, and an
  override created for a compound array size is handled (Rust panics).
- **`ir.EntryPoint.WorkgroupSizeOverrides`** and **`ir.ArraySize.Pending`**
  (Rust `workgroup_size_overrides`, `ArraySize::Pending`), with
  `ArraySize.IsRuntimeSized`, `ArraySize.Resolve` and
  `ir.ResolvePendingArraySizes`.
- **`ir.ErrUnresolvedOverride`**, `ir.CheckWorkgroupSizesResolved`,
  `ir.KeepUnused`, `ir.RemapExpressionHandles`,
  `ir.RemapStatementExpressionHandles`, `ir.NeedsPreEmit`, `ir.TypeAlignment`.

### Fixed

- **Pipeline constants: every operator but `+ - * /` became 0** —
  `ir.ProcessOverrides` (the GLSL backend's pipeline constants) folded with
  `float64` and wrote 0 for any other operator: with `override n: u32 = 7u;`,
  `n % 4u` and `n << 1u` were `0u`, `select(0u, 1u, n > 3u)` was
  `(0u ? 1u : 0u)` (invalid GLSL), `var<private> v = o || false` was `false`.
  Every expression that uses an override is now evaluated with WGSL
  semantics; the GLSL output of a 33-operation test shader is byte-identical
  to Rust's.
- **A workgroup size given by an override was 1** — in every backend:
  `naga.Compile` (used by wgpu's Vulkan and software backends) wrote
  `LocalSize 1 2 1` for `@workgroup_size(wg, 2)` with `wg = 4u` (Rust:
  `4 2 1`). A negative or non-integer size is now reported instead of
  becoming 1.
- **An array sized by an override was runtime-sized** — HLSL
  `a = (uint[])0;` (invalid), MSL a bounds check against buffer sizes for a
  workgroup variable. It is now sized with the override's value.
- **The validator accepted override-sized arrays where WGSL forbids them** —
  `var<private> a: array<u32, n>` and `arrayLength(&a)` on an array that is
  not runtime-sized passed validation and failed later in a backend; they are
  now rejected with Rust's messages. Entry point bodies are validated like
  other functions (only their stage requirements were checked).
- **GLSL and DXIL folded constants with `float64` at write time** —
  `const d: f64 = 5.0lf; d % 3.0lf` was written as `0.0` in GLSL (Rust:
  `(d - 3.0LF * trunc(d / 3.0LF))`); DXIL folded override defaults the same
  way.
- **Pipeline-constant values** — a bool is true unless the value is 0 or NaN
  (WebIDL; it was `value == 1.0`); unknown keys, NaN or infinite numbers and
  values out of the type's range are errors (they were ignored, accepted or
  truncated); an override no entry point uses needs no value.
- **`naga.Compile` of a shader using an override failed** with "unsupported
  expression kind: ir.ExprOverride"; overrides take their defaults.
- **MSL printed every override twice** — as `<name>` and `<name>_1`, several
  `_1` copies with zero values.
- **docs/ARCHITECTURE.md** no longer claims that the SPIR-V and MSL backends
  emit overrides as specialization or function constants (they never did),
  and states the measured Rust reference and spirv-val figures instead of the
  old "100% parity" ones; SPIR-V file paths updated.

### Removed

- `ir.ProcessOverrides`, `ir.PipelineConstants`, `ir.EvalBinaryFloat`,
  `ir.EvalUnaryFloat`, `ir.LiteralToFloat`, the unused `ir.OverrideInitExpr`
  types, `glsl.Options.PipelineConstants`, `msl.Options.PipelineConstants`.

## [0.20.0] - 2026-10-18

### Added

- **`naga.CompileOptions.BoundsCheckPolicies`** — passes SPIR-V bounds-check
  policies through the one-call compile API.
- **`ir.ConstIndexValue` and `ir.IndexableLengthOf`** — the index and length
  rules of a bounds check (Rust naga's `GuardedIndex::from_expression` and
  `TypeInner::indexable_length`), shared by the backends.

- **`(*ir.Module).Clone`** — a deep copy of a module: nothing in the copy is
  shared with the original, so either can change without affecting the other.
  Like Rust naga's `#[derive(Clone)]` on `Module`, the copy follows the IR
  types, so new fields and statement kinds are copied without code changes.
- **`spirv.Options.BindingMap` and `spirv.Options.RequireBindings`** — the
  SPIR-V binding map of Rust naga (`spv::Options::binding_map`). An entry
  (`spirv.ResourceBinding` → `spirv.BindingInfo`) sets the `DescriptorSet` and
  `Binding` decorations of a resource, and `BindingArraySize` declares a
  binding array with that many elements, sized or unbounded in WGSL alike. An
  unbounded binding array can now be bounds-checked: the check uses
  `BindingArraySize` as its length. A resource without an entry keeps its
  WGSL `@group`/`@binding`; `RequireBindings` makes it an error
  (`spirv.ErrMissingBinding`) instead. It is the inverse of Rust's
  `fake_missing_bindings`, so the zero value behaves like Rust's default.
  The snapshot tests now read `[[spv.binding_map]]` from the Rust test
  parameters: `binding-arrays` and `binding-buffer-arrays` declare their
  binding arrays with 10 elements, as Rust's reference output does.

### Changed

- **Rust reference comparison measures what it claims** — `TestRustReference`
  now compares every output Rust naga's snapshot driver writes for the corpus:
  expectations come from each shader's TOML `targets` (Rust's defaults when
  absent) instead of whether a reference file happens to exist, per-entry-point
  outputs are included, and pipeline constants are applied before every backend
  as in Rust's driver. A compile error is a failure, not a skip. Known
  differences are recorded per output file in `snapshot/rust_deviations_test.go`
  (intentional / bug / unsupported, each with a reason and a fingerprint of the
  difference) instead of a per-shader allow-list that silenced all backends.
  This surfaced 9 never-compared per-entry-point SPIR-V references (the SPIR-V
  backend cannot emit a single entry point yet), MSL differences that the old
  allow-list hid under a SPIR-V reason, and differences between
  `ir.ProcessOverrides` and Rust's `process_overrides`.
- **Golden snapshots** apply the same preparation: shaders with overrides now
  produce SPIR-V and GLSL goldens (previously skipped), override values from the
  test parameters are applied (MSL goldens held zeros), and 9 golden files that
  no test compared were removed. A compile error on a backend Rust targets for
  the shader fails the test; `TestGoldenInventory` fails on golden files no test
  compares.
- **`TestRustReferenceInventory`** checks that the vendored references are
  exactly the files Rust's driver writes for the corpus.
- **External tools** (`spirv-val`, `spirv-dis`, `dxc`) follow one policy
  (`internal/testtools`): a missing tool skips its checks with an explicit
  reason, or fails when listed in `NAGA_REQUIRE_TOOLS`. Several SPIR-V
  validations used to be skipped silently.
- Removed `TestRustReferenceComparison`, which only logged SPIR-V differences.

- **Test corpus reorganized with recorded provenance** — the Rust naga test
  inputs, parameters and reference outputs now live, verbatim and under their
  upstream names, in `snapshot/testdata/rust/` with the upstream license files;
  outputs generated by running Rust naga live in `snapshot/testdata/rust-derived/`;
  our own shaders in `snapshot/testdata/own/`. Each Rust tree has a
  `MANIFEST.json` (SHA-256 and git blob id per file), and
  `TestRustCorpusIntegrity` fails on any edited, missing or unlisted file. An
  audit before the move found every vendored file in the upstream history and
  none edited locally. Test results are unchanged.
- **`internal/cmd/corpussync`** — syncs the vendored corpus from a gfx-rs/wgpu
  checkout, reading files from git objects so they stay byte-exact, and writes
  the manifest.
- **Rust corpus synced to gfx-rs/wgpu 14328f49 (2026-10-14)** — the vendored
  tree now comes from one upstream commit (1007 files; 30 shaders added, 2
  removed, 21 changed upstream), and the
  derived IR snapshots and `ptr-deref-test` outputs are regenerated at the same
  commit with the generator recorded in the manifest. Every output we no longer
  match is recorded in `snapshot/rust_deviations_test.go`: where our output is
  byte-identical to the previous reference, the reason names the upstream
  commits we have not ported (`snapshot/rust_upstream_test.go`); every other
  difference was reviewed against its full diff. Shaders we cannot lower yet
  (cooperative matrices, `debugPrintf`, 16-bit integers, ray tracing pipelines,
  short-circuit operators in module constants) are listed with their expected
  error, and IR snapshot differences are pinned like output differences. The
  review found silent miscompiles that are now tracked: unknown `@builtin`
  names lowered as `position`, HLSL builtins without a semantic emitted as
  `SV_Position`, loop-local variables not reset per iteration, 2-row matrices
  in uniform buffers read with the WGSL layout, `@interpolate(per_vertex)`
  dropped, HLSL `SampleLevel` offsets always `int2`, non-atomic `atomicStore`
  in GLSL/HLSL, and invalid MSL/GLSL in several cases.
- **README, ROADMAP, AGENTS.md and llms.txt no longer claim complete Rust
  naga parity** — the per-backend match counts came from the older corpus and
  a counts-only SPIR-V comparison; they now describe how the comparison works
  and where the known differences are recorded.
- **Snapshot test parameters read strictly** — MSL vertex formats use Rust's
  serialized names and an unknown one is an error (it silently became
  `float32`); the GLSL `version` is read in every TOML spelling (two spellings
  silently fell back to ES 310); a failure to read a parameter file other than
  "not found" is an error. The IR snapshot parser reads
  `GlobalVariable.memory_decorations`, `EntryPoint.incoming_ray_payload` and
  cooperative matrix types, and reports a set field our IR cannot represent.
- **`TestMSL_AbstractTypesVarFull` runs again** — it read its shader through a
  path that never existed and was always skipped; it now passes, and a missing
  shader fails the test instead of skipping it.
- **SPIR-V golden snapshots show every operand**
  ([#101](https://github.com/gogpu/naga/pull/101)) — the golden printer stopped
  early on several instructions: `OpVariable` never showed its initializer (64
  initialized variables looked uninitialized), `OpTypeImage` printed a fixed
  `Unknown` format, `OpFunction` always printed `None`, and optional memory
  operands, image operands, loop controls and branch weights were dropped. A
  property test now checks every opcode the printer knows.
- **CI validates SPIR-V** ([#104](https://github.com/gogpu/naga/pull/104)) —
  the Test job builds `spirv-val` and `spirv-dis` from pinned SPIRV-Tools
  v2026.1 sources (cached per OS) and runs with
  `NAGA_REQUIRE_TOOLS=spirv-val,spirv-dis`, so the SPIR-V validation and
  reference comparison run on Linux, Windows and macOS instead of being skipped.
  golangci-lint is pinned to an exact version (v2.15.0).

- **Snapshot tests read `[bounds_check_policies]` once and strictly** — one
  parser mirrors Rust naga's `BoundsCheckPolicies` (`index`, `buffer`,
  `image_load`, `binding_array`; an unknown field or policy is an error)
  instead of three per-backend parsers. The SPIR-V options now receive the
  `buffer` policy, which nine Rust corpus shaders set; the GLSL reader no
  longer looks for an `image_store` field Rust does not have.
- **SPIR-V: one `OpAccessChain` per dereference** — the pointer a load, store,
  atomic or call uses is built as one access chain from the root variable with
  every index, as in Rust naga's `write_access_chain`, instead of one access
  chain per `Access`/`AccessIndex` link on top of the previous one. Same memory
  accesses (checked load by load over the snapshot corpus and the gg shaders),
  fewer instructions and pointer types (snapshot goldens: 661 fewer
  `OpAccessChain`, 32 fewer `OpTypePointer`). It also lets a bounds check put
  the whole access inside its in-bounds branch.
- **GLSL: an `f16` literal is an error** — GLSL has no 16-bit float type, and
  the writer silently wrote such a literal as `0`. It now returns Rust naga's
  error "GLSL has no 16-bit float type". None of the corpus shaders that use
  `f16` targets GLSL in Rust.
- **WGSL: recursive and cyclic declarations are errors** — WGSL forbids
  recursion. A function calling itself compiled, and a cycle of constants was
  tolerated; they now report Rust's "declaration of `f` is recursive" /
  "declaration of `A` is cyclic".
- **DXIL figures re-measured on the synced Rust corpus** — README, AGENTS.md,
  ROADMAP.md and docs/ARCHITECTURE.md now state 172 of 237 corpus entry points
  passing IDxcValidator and 103 of 182 DXC roundtrip comparisons matching
  exactly; gg production shaders: 45 of 50 entry points valid (the earlier
  "161/170" and "61/61" figures predate the corpus sync and current gg).

### Removed

- **`ir.CloneModuleForOverrides`** — replaced by `(*ir.Module).Clone`. It
  copied only the top level of function bodies, so the copy shared nested
  blocks and handle pointers with the original.

### Fixed

- **WGSL: module-scope constants rejected every built-in call**
  ([#93](https://github.com/gogpu/naga/issues/93)) —
  `const A: bool = any(vec2<bool>(true, false));` failed with
  `unsupported call expression 'any'`, and `const E: f32 = 1.0 / sqrt(2.0);`
  with a misleading literal error. Every expression is now lowered through one
  constant evaluator (`internal/consteval`, Rust naga's `try_eval_and_append`):
  module `const`, `override` and `var<private>` initializers in a module const
  context, function bodies in runtime behavior. The `@const` built-ins Rust
  evaluates are evaluated, and so are the ones Rust leaves unevaluated but the
  specification marks `@const` (`mix`, `smoothstep`, `ldexp`, pack/unpack, …).
  A value the specification makes a shader-creation error is reported (integer
  overflow, division by zero, a function outside its domain), also where Rust
  lets it through.
- **WGSL: automatic conversions mutated values in place** — a nested
  constructor `vec4(vec3(vec2(6, 7), 8), 9)` stored to a `vec4<f32>` kept
  integer inner vectors (MSL `float4(int3(int2(6, 7), 8), 9.0)`), and an
  abstract-float constant was stored as `f32` at declaration
  (`const A = 1.79e308; const X: f32 = A / 1.0e300;` gave `INFINITY` instead
  of `1.79e8`). Conversions
  now follow Rust naga's `conversion.rs`: a conversion is an `As` evaluated by
  the evaluator, abstract floats keep `f64` precision, and abstract constants
  are real constants that compaction removes.
- **WGSL: `x++` / `x--` accepted any reference** — an `f32` increment
  compiled; it now reports Rust's error (only `i32` and `u32` references).
- **WGSL: `&&` / `||` in `override` and `var<private>` initializers were
  lost** — in v0.19.1 `override o: bool; var<private> v = o && false;`
  compiled, but the initializer was silently dropped (SPIR-V: a `Private`
  variable without an initializer, whose value is undefined). Outside a
  function body they are a plain
  binary expression (a deciding constant left operand short-circuits); in a
  function body they always become an `if`, as in Rust, so `true || q()` keeps
  `q()` in an untaken branch.
- **WGSL: the right side of a swizzle assignment was not converted** —
  `w.xz = vec2(1, 2)` on a `vec3<f32>` stored `i32` components into a float
  vector (invalid SPIR-V). It now converts like any assignment.
- **IR: result types of `length`, `distance`, `determinant`, `transpose`,
  `outer`, sampled-image loads and `workgroupUniformLoad` of an atomic** —
  the resolver returned `f32` for any `length`/`distance`, left `transpose` and
  `outer` unresolved, treated an `Sint` sampled image as float, and typed
  `workgroupUniformLoad(&atomic)` as the atomic. `workgroup-uniform-load-atomic`
  now compiles to SPIR-V.
- **SPIR-V: bounds-check policies were ignored for array, vector and matrix
  indices** — `spirv.Options.BoundsCheckPolicies.Index` was never read, so no
  index was ever checked: an out-of-bounds index was undefined behavior on
  Vulkan whatever the options said. The policies now follow Rust naga
  (`proc::index`, `back/spv/index.rs`): `Index` for function, private and
  workgroup memory and values, `Buffer` (new) for storage and uniform
  buffers, `BindingArray` (new) for binding arrays. `Restrict` clamps the
  index with `UMin(index, length - 1)` (`OpArrayLength` for runtime-sized
  arrays); `ReadZeroSkipWrite` compares it with `OpULessThan`, runs the access
  only in bounds and reads zero otherwise. Beyond Rust: atomic loads and
  stores stay atomic under `ReadZeroSkipWrite`, and read-modify-write atomics
  are supported there (an out-of-bounds atomic does nothing and returns
  zero). The checks in the Rust corpus shaders `bounds-check-restrict`,
  `bounds-check-zero`, `binding-buffer-arrays` and `policy-mix` now match
  Rust's opcode for opcode. A known index into a value is an
  `OpCompositeExtract`, and a known access-chain index a `u32` constant, as
  in Rust. `BoundsCheckPolicies.ImageStore`, which nothing read, is removed
  (Rust has no such policy).
- **SPIR-V: indexing a loaded value read memory again**
  ([#103](https://github.com/gogpu/naga/pull/103)) — an `Access` or
  `AccessIndex` on a `Load` became an access chain and a new load, so a `let`
  snapshot changed when memory was written after it:
  `let s = data; data[1] = 9u; out = s[1];` stored `9`. A loaded value is now
  indexed with `OpCompositeExtract` (or a temporary for a dynamic index), as in
  Rust naga.
- **SPIR-V: `atomicLoad` and `atomicStore` were plain loads and stores**
  ([#100](https://github.com/gogpu/naga/pull/100)) — they were emitted as
  `OpLoad`/`OpStore`, a data race that `spirv-val` cannot detect. They are now
  `OpAtomicLoad`/`OpAtomicStore`. Every atomic operation now takes its scope
  from the address space (`Workgroup` for workgroup data, was `Device`) as an
  `i32` constant, with relaxed memory semantics, as Rust naga does.
- **SPIR-V: dead access chains and loads at `Emit`**
  ([#102](https://github.com/gogpu/naga/pull/102)) — every pointer-typed
  `Access`/`AccessIndex` produced an access chain and a load nobody used (3750
  chains, 1597 loads and 23 `OpCopyLogical` across the snapshot corpus); on
  atomic data each was a non-atomic read. The `NonUniform` decoration for
  non-uniform binding-array indices was only on the dead chain; it is now on
  the pointer the load or store uses.
- **SPIR-V: `any`, `all`, `isnan` and `isinf` failed to compile**
  ([#94](https://github.com/gogpu/naga/pull/94), by @dvoyni) — the backend had
  no lowering for relational expressions and returned
  `unsupported expression kind`. They now map to `OpAny`, `OpAll`, `OpIsNan`
  and `OpIsInf`. `any` and `all` of a scalar `bool` are passed through in the
  WGSL lowerer, as in Rust naga; GLSL used to write `any(bool)`, which glslang
  rejects.
- **SPIR-V: module-scope vectors used as operands lost their values**
  ([#92](https://github.com/gogpu/naga/pull/92), by @dvoyni) — a `const` or
  `var<private>` vector used in an expression (`mix`, `clamp`, arithmetic,
  through a `let`) reached the shader as zero, with no error. Module-scope
  initializers are now written in one pass over the module's constant
  expressions, as in Rust naga.
- **Compiling a module no longer changes it**
  ([#105](https://github.com/gogpu/naga/pull/105)) — `glsl.Compile` with pipeline
  constants and `dxil.Compile` rewrote the caller's module through data their
  copy shared with it (nested blocks inside loops, ifs and switches, call
  results and arguments, sample and atomic operands). A second compile of the
  same module then produced wrong code: GLSL lost conditions and atomic operands,
  and DXIL produced a different container. Both now work on a full
  `Module.Clone`. A new test compiles every corpus module with every backend
  and checks the module is unchanged afterwards.

## [0.19.1] - 2026-10-16

### Fixed

- **Types referenced only by module-scope initializers were compacted away**
  ([#96](https://github.com/gogpu/naga/pull/96), found via
  [#92](https://github.com/gogpu/naga/pull/92)) — `ir.CompactTypes` now traces
  the global expressions reachable from constant, override and global variable
  initializers and keeps the types they carry (`Compose`, `ZeroValue`), matching
  Rust naga's compact pass. Previously the column type of
  `const M = mat2x2<f32>(vec2<f32>(..), vec2<f32>(..))` was removed and the column
  `Compose` nodes were left with a dangling type handle.
- **`var<private>` constructor initializers built after compaction** — the WGSL
  lowerer now builds a global variable's constructor initializer at its
  declaration, as Rust naga does, instead of after type compaction. Component
  types (e.g. a matrix column vector) are registered in declaration order, and a
  column type missing from the arena no longer silently falls back to type
  handle 0 (the matrix itself).
- **Module-scope initializer IR now matches Rust naga** for matrix and
  zero-value constructors (16 forms pinned against Rust IR dumps):
  - a zero-value constructor with an explicit type (`vec2<f32>()`,
    `mat2x2<f32>()`) is `ZeroValue` for both `const` and `var<private>`; only a
    partial constructor (`: vec2<f32> = vec2()`) expands to zero literals;
  - a reference to an abstract constant (`const A = 1;` used in an `f32`
    context) is converted to the expected type — it was emitted as an `i32`
    literal inside an `f32` vector;
  - a negated abstract literal in a `var<private>` initializer (`-1`) is folded
    to one literal instead of a `Unary` expression;
  - a matrix built from scalars orders its global expressions as Rust does.
- **MSL: scalar `select()` as a binary operand lost its parentheses**
  ([#95](https://github.com/gogpu/naga/issues/95)) — a scalar-condition
  `select` is written as a C++ ternary, which binds looser than every binary
  operator, so `a | select(x, y, c)` became `a | c ? y : x` and computed
  `(a | c) ? y : x` on Metal. The ternary is now parenthesized as an operand of
  a binary operator, matching Rust naga. A vector-condition select
  (`metal::select(...)` call) is no longer wrapped in redundant parentheses
  when accessed (`metal::select(...).y`), also matching Rust naga.
- **GLSL: `select()` with a vector condition produced invalid GLSL** — it was
  written as a ternary with a `bvecN` condition, which GLSL rejects (a ternary
  needs a scalar `bool`). It is now `mix(reject, accept, condition)`, matching
  Rust naga; output verified with glslangValidator. As in Rust naga, non-float
  values need GLSL ES 3.10 / desktop 4.50 (or `GL_EXT_shader_integer_mix`).
- **Override default values lost or mistyped** — `override c: f32 = 2.3f;` and
  `override k: f16 = 1.5h;` lost their default entirely (the suffix made the
  literal fail to parse, leaving no initializer). `override a: u32 = 0;` got an
  `f32` default (MSL emitted `constant uint a = 0.0;`), and `override b: i32 = -1;`
  was not folded. Defaults are now a single literal of the declared type, and
  literal operands of override-dependent `var<private>` initializers take the
  variable's type, matching Rust naga.

### Changed

- **`TestIRReference` compares global expressions** — the Rust IR reference test
  now deep-compares `GlobalExpressions` (expression kinds and fields, including
  `Compose`/`ZeroValue` type handles), not just their count. Three pre-existing
  differences are listed with their cause and exact count; a higher count fails
  as a regression, a lower one must be recorded, so the list can only shrink.

## [0.19.0] - 2026-08-27

### Added

- **`enable swizzle_assignment` extension** ([#89](https://github.com/gogpu/naga/issues/89),
  ADR-003) —
  multi-component swizzle on the left-hand side of assignments is now supported
  when the `swizzle_assignment` language extension is enabled. Matches the W3C
  WGSL spec ([gpuweb/gpuweb#5268](https://github.com/gpuweb/gpuweb/pull/5268),
  merged 2026-08-25). All 11 Dawn test patterns supported: single/multi-component,
  chained swizzle, indexed (constant + dynamic), compound assignment. The lowerer
  decomposes lvalue swizzle to load → per-component extract → construct → store
  (Dawn pattern) — all backends work without changes. Without the extension,
  a clear error message guides the user.

### Fixed

- **Swizzle false positive on struct members** — `parseSwizzleMap` no longer
  treats struct member names like `"arr"` as RGBA swizzle patterns. Restores
  `pointers.wgsl` SPIR-V validation (172/172).

## [0.18.0] - 2026-07-27

### Added

- **Unified capability-based validator** ([#85](https://github.com/gogpu/naga/issues/85), ADR-002) —
  `ir.ValidateWithCapabilities(module, caps)` enforces scalar width restrictions
  matching Rust naga's validator architecture. Types `f64`, `i64`, `u64`, `f16`
  are now rejected unless the caller enables the corresponding capability flag.
  The validator is the single gate between lowerer and backends — no per-backend
  duplication. Zero allocations, ~87 ns per module.
- **`ir.Capabilities` type** — bitflags matching Rust naga `valid::Capabilities`:
  `CapFloat64` (1<<1), `CapShaderInt64` (1<<16), `CapShaderFloat16` (1<<26), `CapAll`.
- **`CompileOptions.Capabilities`** — pass device capabilities through the compile
  pipeline. Default `0` (strict — rejects extended types unless explicitly enabled).

### Changed

- `ir.Validate(module)` now uses `CapAll` (permissive) for backward compatibility.
  Use `ir.ValidateWithCapabilities(module, caps)` for strict validation.
- WGSL lowerer is always permissive — capability enforcement moved from lowerer
  to unified validator (architecture: lowerer → IR → validator → backend).

## [0.17.16] - 2026-07-26

### Fixed (MSL)

- **64-bit atomic capability validation** ([#79](https://github.com/gogpu/naga/issues/79), PR #82, @besmpl) —
  `msl.Compile` now returns a descriptive error for 64-bit atomic operations
  that Metal cannot represent instead of emitting invalid intrinsics. Matching
  Rust Naga, result-discarded `min`/`max` in storage address space remain
  supported; loads, stores, full operations, result-producing min/max, and
  workgroup min/max are rejected.
- **MSL: swizzle of binary expression missing parentheses** ([#83](https://github.com/gogpu/naga/issues/83)) —
  `writeSwizzle` now wraps binary/select sub-expressions in parentheses,
  matching Rust naga's `is_scoped=false` semantics. Without this, C++ member
  access (`.`) bound tighter than arithmetic operators, causing
  `mat * vec.xyz` instead of `(mat * vec).xyz` — a type error that Metal
  compiler rejected. Discovered via g3d `standard.wgsl` shader on Apple M5.

## [0.17.15] - 2026-06-15

### Fixed (MSL)

- **MSL: workgroup vars at function-body scope** (PR #77, @georgebuilds) —
  workgroup (`threadgroup`) variables are now declared inside the kernel function
  body (`threadgroup T name;`) instead of as entry-point parameters
  (`threadgroup T& name`). The parameter form requires the host to call
  `setThreadgroupMemoryLength:atIndex:` before dispatch (Rust wgpu-hal does this);
  our Pure Go Metal HAL does not, causing workgroup memory to silently no-op.
  Function-scope declarations are legal MSL, statically sized by the compiler,
  and need no host-side setup. Verified on Apple M3 Max with Metal 3.1 runtime.
  Intentional divergence from Rust naga, recorded in reference allow-list.
- **MSL: per-entry-point workgroup zero-init filtering** — `writeWorkgroupZeroInit`
  now filters by entry-point usage (matching Rust naga `fun_info[handle].is_empty()`),
  so only workgroup vars actually used by the entry point are declared and zeroed.
  Fixes latent bug where unused vars were incorrectly zero-initialized.

### Changed

- **CONTRIBUTING.md** — added snapshot test infrastructure documentation
  (golden file naming convention, reference allow-list, adding new test shaders),
  updated project structure (hlsl, dxil, snapshot, cmd/spvdis, cmd/dxilval),
  added testing commands (TestRustReference, UPDATE_GOLDEN, SPIR-V validation).

## [0.17.14] - 2026-06-08

### Added (GLSL)

- **GLSL version-aware binding support (BUG-GLES-005)** — GLSL backend now
  provides full infrastructure for runtime binding fallback on GL < 4.2 drivers
  (e.g., WSL2 Mesa d3d12 with GL 4.1 / GLSL 410). Follows Rust wgpu-hal
  `device.rs:438-461` pattern.
  - `SupportsExplicitLocations()` method on `Version` — gates `layout(binding=N)`
    emission on GLSL >= 420 (desktop) or >= 310 (ES). Matches Rust naga
    `mod.rs:213`.
  - `UniformInfo` struct — reflection data for uniform/storage blocks (block name,
    binding, storage flag). Populated during GLSL code generation.
  - `TranslationInfo.Uniforms` field — carries uniform block reflection to the
    HAL for post-link `glGetUniformBlockIndex`/`glUniformBlockBinding` assignment.
  - `VersionES300` constant — safe minimum for OpenGL ES contexts.
  - Writer collects `uniformInfos` during `writeUniformBlock`, `writeUniformVariable`,
    and `writeStorageVariable` for the runtime binding fallback path.

## [0.17.13] - 2026-05-08

### Fixed (DXIL)

- **PHI node ordering** — mem2reg Phase B phi instructions now grouped at
  top of basic blocks before non-phi instructions. Fixes `path_count.wgsl`
  (Vello tilecompute) IDxcValidator "PHI nodes not grouped at top of basic
  block" error. Root cause: merged StmtEmit runs emitted low-handle regular
  expressions before high-handle phi expressions.

### Added

- Test coverage waves 3-4: hlsl 70.6%, wgsl/lower 65.3%, msl 64.2%,
  spirv 76.5%, dxil/emit 37.4%. Overall ~60%.

## [0.17.12] - 2026-05-07

### Changed

- **ARCH-001: Internal packages refactoring** — all backends restructured
  following DXIL pattern. Implementation moved to `internal/codegen/`,
  public API uses real types (not aliases).
  - `glsl/internal/codegen/` — 9 files, thin public wrapper
  - `msl/internal/codegen/` — 10 files, thin public wrapper
  - `hlsl/internal/codegen/` — 15 files, shared namer in `internal/backend/`
  - `spirv/internal/codegen/` — 5 files, thin public wrapper
  - `wgsl/internal/parser/` + `wgsl/internal/lower/` — parser/lowerer split
  - `internal/registry/` — TypeRegistry extracted from ir/
  - `internal/textutil/` — shared IndentWriter (DRY across glsl/hlsl/msl)
  - Public API surface reduced from 398 to ~120 symbols

### Fixed

- **13 panics converted to error returns** across all backends.
  GLSL/HLSL `exitLoop`/`exitSwitch` stack corruption, SPIR-V
  `emitScalarType`/`addressSpaceToStorageClass`/`findTypeHandleByID`
  and 6 more. ~200 caller sites updated.

- **Unsupported stage validation** — GLSL and MSL now reject mesh/task
  shader stages with clear error messages instead of generating invalid code.

### Added

- **Test coverage: 12/18 packages ≥80%**. Enterprise-quality tests with
  hand-crafted IR modules, output verification, and regression protection.
  - 100%: internal/textutil, dxil/internal/module
  - 96.6%: internal/backend
  - 92.9%: dxil/passes/mem2reg
  - 88.6%: dxil/passes/dce
  - 83.8%: wgsl/parser, dxil/bitcode
  - 83.0%: dxil/viewid, dxil/passes/sroa
  - 81.1%: ir
  - 80.6%: glsl/codegen, 80.8%: dxil/container

## [0.17.11] - 2026-05-06

### Fixed (DXIL)

- **Array-of-vector flattening** (BUG-DXIL-041).
  `array<vec4<f32>, N>` locals caused "Invalid record" from IDxcValidator.
  Three coordinated bugs: (1) GEP index not scaled by vector width,
  (2) single-scalar load instead of multi-scalar vector load,
  (3) garbage component IDs from missing `pendingComponents`. Fixed via
  `tryLoadVectorFromFlatArray()` and `scaleIndexForVecArray()`.
  Reported by wgpu agent via `fine.wgsl` (tilecompute blend stack).

### Metrics

- gg production: 58/59 → **61/61 (0 failures)** 🏆
- DXC golden diff=0: 105 (unchanged)
- Line parity: 55.1% (unchanged)
- IDxcValidator: 161/170 (unchanged)

## [0.17.10] - 2026-04-30

### Added (DXIL)

- **Workgroup struct decomposition** — struct-typed groupshared variables
  decomposed into per-member globals with MSVC-mangled suffix names.
- **ViewID ExprAlias/ExprPhi** — precise post-mem2reg dataflow tracking
  instead of conservative all-inputs→all-outputs fallback.
- **Instruction scheduling infrastructure** — eval-right-first for resource
  reads, `exprLeadsToResourceRead()`, `leafEmitPriority()`.
- **StmtEmit range merging** — consecutive emit ranges merged for
  cross-range reassociation.
- **Constant folding** — int-to-float casts (`sitofp`/`uitofp`), bitcast
  float→i32 for raw buffer stores, binary op folding infrastructure.
- **Alignment encoding fix** — `log2(bytes)+1` for store/load/alloca/globalvar.
- **Mul-to-shl in CBV/UAV** — byte-offset stride via `addMulOrShlInstr()`.
- **TBAA normalizer** — strip LLVM optimization hint metadata.

### Metrics

- DXC golden diff=0: 104 → **105** (+1)
- Line parity: 54.5% → **55.1%** (+0.6pp)

## [0.17.9] - 2026-04-30

### Added (DXIL)

- **Per-member loadInput DCE** — backwards reachability analysis eliminates
  `dx.op.loadInput` calls for unused struct input members after inlining.
- **Zero-store local promotion** — unassigned struct members resolve to zero
  constants, eliminating alloca/load chains.
- **Same-type integer cast elimination** — `bitcast i32↔i32` is no-op.
- **Sub→add canonicalization** — `sub X, C` → `add X, -C` for positive constants.
- **Mul→shl strength reduction** — `mul X, 2^N` → `shl X, N`.
- **QuantizeF16 via legacy ops** — `dx.op.legacyF32ToF16`/`F16ToF32` instead
  of `fptrunc`/`fpext`. Eliminates NativeLowPrecision flag cascade (13 shaders).
- **Int64 flag from emitted bitcode** — scans LLVM module, not IR type arena.
- **AtomicInt64OnHeapResource flag** — 64-bit atomics on non-workgroup resources.
- **MSVC groupshared name decoration** — `\01?name@@3typeA` format for workgroup vars.
- **createHandle legacy path** — always use opcode 57, removed unused
  createHandleFromBinding path.

### Fixed (DXIL)

- **Input sigId** — uses element index, not register row. Fixes packed inputs.
- **ViewID StartCol** — packed linear indexing includes column offset.
- **Cross-argument struct input ordering** — reverse signature order globally.

### Metrics

- DXC golden diff=0: 94 → **104** (+10)
- Line parity: 48.1% → **54.5%** (+6.4pp)

## [0.17.8] - 2026-04-30

### Fixed

- **Function call argument type validation** ([#66](https://github.com/gogpu/naga/issues/66)).
  WGSL lowerer now validates argument count and types against function
  parameters. Passing `vec2<u32>` where `u32` is expected now produces a
  clear compile error instead of silently generating invalid shader code
  that crashes at pipeline creation. Reported by @maxsupermanhd.

- **Mandatory semicolons** — 16 places in the parser changed from optional
  to required semicolons per WGSL grammar. `const X: u32 = 42` without `;`
  now errors. For-loop init/update handled via `inForHeader` context flag.

- **`@must_use` enforcement** — functions with `@must_use` attribute now
  reject calls where the result is discarded as a statement.

- **`@compute` requires `@workgroup_size`** — compute entry points without
  `@workgroup_size` attribute now error at compile time.

- **`const_assert` evaluation** — `const_assert false;` now produces a
  compile error. Supports bool literals, negation, logical ops, integer
  comparisons, and named constants. Complex expressions gracefully skipped.

- **`@binding`/`@group` pairing** — resource variables with `@binding`
  but no `@group` (or vice versa) now error.

- **Zero-sized arrays rejected** — `array<T, 0>` now produces a compile
  error per WGSL spec (array size must be positive).

- **Invalid swizzle components** — GLSL-only `s/t/p/q` swizzle names
  rejected. Mixed namespaces (`v.xg`, `v.rb`) rejected. Only `x/y/z/w`
  and `r/g/b/a` accepted, each set must be used consistently.

### Validation parity

All 8 fixes verified against Rust naga — identical rejection behavior.

## [0.17.6] - 2026-04-23

### Fixed (DXIL)

- **Single-store local promotion** — eliminates alloca/store/load chains
  for vertex/fragment output staging, matching DXC's direct `storeOutput`.
- **Sampler heap after input loads** — DXC emit ordering for fragment shaders.
- **HLSL namer suffix** — trailing `_` on resource names ending with
  digits or matching HLSL keywords.
- **Input used mask sorted order** — correct extended properties metadata
  for fragment shaders with multiple struct inputs.
- **Fragment input signature ordering** — LOC semantics before SV_Position.
- **Raw buffer i32 overload** — float loads via i32 + bitcast, matching
  DXC ByteAddressBuffer convention.
- **Strength reduction** — `urem x, 2^N` → `and x, (2^N-1)` at emit time.

### Metrics

- DXC golden diff=0: 82 → **94** (+12)
- Line parity: 46.5% → **48.1%**

## [0.17.5] - 2026-04-23

### Added

- **`ir.TypeSize()` — shared type size calculation** matching Rust naga
  `TypeInner::try_size(gctx)`. Used by wgpu core for late buffer binding
  size validation (VAL-006). 23 unit tests.

- **`ir.StorageFormat.IsUnorm()` / `IsSnorm()`** — predicate methods for
  storage texture format classification, used by DXIL backend for correct
  component type metadata.

### Fixed (DXIL)

- **UNorm/SNorm component types** — `rgba8unorm` → `UNormF32` (14) in metadata.
- **CBV metadata size** — actual struct size, not vec4-rounded.
- **Named metadata ordering** — `!dx.resources` before `!dx.viewIdState`.
- **dx.op attribute classification** — correct `nounwind readonly` attributes.

### Changed

- **DXC golden normalizer** — function declarations and attribute definitions
  sorted alphabetically, eliminating false-positive ordering diffs.

### Metrics

- DXC golden diff=0: 72 → **82** (+10)
- Line parity: 45.7% → **46.5%**

### Notes

- **DXIL validation gate terminology.** Prior releases reported "N/N DXC
  validation" pass counts. The underlying command is `dxc.exe -dumpbin`,
  which is a parser-printer (structural parse + human-readable dump), not
  a full DXIL validator. It catches malformed bitcode (e.g. the "Invalid
  record" class of bugs fixed in BUG-DXIL-004) but does NOT cross-check
  ABI-level metadata against D3D12 runtime expectations (e.g. PSV0
  `ShaderStage` byte against the pipeline slot). **Genuine validation via
  `IDxcValidator::Validate()` — including a three-layer defensive wrapper
  that prevents `dxil.dll` AV on any input — landed in 0.17.4 (see
  `cmd/dxilval`, `internal/dxcvalidator`, and BUG-DXIL-VALIDATOR-REAL
  entries below).** CHANGELOG/README/ROADMAP wording in past entries has
  been left as-is for historical accuracy; new entries distinguish
  "DXC parse" from "IDxcValidator real validation".

## [0.17.4] - 2026-04-21

### Added

- **`cmd/dxilval` — Pure Go DXIL validation CLI backed by IDxcValidator**
  (FEAT-DXIL-010 + BUG-DXIL-VALIDATOR-REAL, v0.17.4). First-ever Pure Go
  integration with Microsoft's `IDxcValidator` (`dxil.dll`), zero CGO.
  Three modes: `dxilval shader.dxil` validates a single container,
  `dxilval --wgsl shader.wgsl` compiles through naga and validates each
  entry point, `dxilval --corpus dir/` walks a directory and reports a
  typed-error summary. Internal `internal/dxcvalidator` package wraps
  `IDxcValidator` via `syscall` + a custom `IDxcBlob` implemented through
  `syscall.NewCallback`, spawns a fresh OS thread via `kernel32!CreateThread`
  (mandatory — `dxil.dll`'s thread-local allocator is set up in
  `DLL_THREAD_ATTACH`, which Windows only fires for threads created AFTER
  `LoadLibrary`), and falls back to Windows 10 SDK paths when `dxil.dll`
  is not on `PATH`. The empirical "first-ever `VALID (S_OK)`" check on
  the golden min1 DXIL fixture is now a permanent unit test
  (`TestSmokeValidateGoldenFixture`) instead of a one-off PoC.

- **`internal/dxcvalidator` — three-layer defensive validation stack**
  (BUG-DXIL-VALIDATOR-REAL, v0.17.4). Any blob handed to `dxil.dll`
  passes through a staged defence that prevents the validator-AV classes
  documented in Phase 0 research:

  - **Layer 0 — emitter-side assertion.** `dxil/internal/emit/emitter.go`
    now refuses to emit a container when the entry function is unset.
    Without this guard, the BUG-DXIL-012 regression class would write
    `!dx.entryPoints[0][0] = null`, which causes `IDxcValidator` to AV
    at `dxil.dll+0xe9da` (NULL+0x18) in its entry-point walker. Any
    future regression becomes an attributable Go error instead of a
    silent process crash.
  - **Layer 1 — `PreCheckContainer` structural check**
    (FEAT-VALIDATOR-PRECHECK-001). `internal/dxcvalidator/precheck.go`
    walks the DXBC container at fixed offsets and rejects truncated
    blobs, bad magic, bad part counts, malformed part headers, missing
    `DXIL` / `ILDB` / `PSV0` / `ISG1` / `OSG1` parts, invalid PSV0
    stage bytes, and empty entry-function-name strings. Ten typed
    sentinel errors (`errors.Is`-switchable), every branch exercised by
    unit tests, runs before the `HeapAlloc` copy so rejection costs
    nothing.
  - **Layer 2 — `bitcheck.Check` bitcode metadata walker**
    (FEAT-VALIDATOR-BITCHECK-001). `internal/dxcvalidator/bitcheck/` is
    a minimal Pure Go LLVM 3.7 bitstream reader mirroring
    `dxil/internal/bitcode/writer.go` one-to-one. It walks just far
    enough to find the `!dx.entryPoints` named metadata and verify each
    entry-point tuple has a non-null function reference in operand 0.
    Skips non-metadata blocks via block-length fast-forward. Scoped
    specifically to the BUG-DXIL-012 AV class — not a general-purpose
    LLVM bitcode parser. ~2500 LOC including tests, five typed
    sentinel errors, 72.3% line coverage, DXC abbreviation-decoding
    implemented and exercised via hand-assembled fixtures. A minimal
    real DXC integration fixture is deferred to
    FEAT-VALIDATOR-BITCHECK-002.

  The wrapper is also defensive against sporadic `dxil.dll` misbehaviour
  observed during corpus walking — the validator occasionally returns
  `S_OK` with a `NULL IDxcOperationResult` on some inputs
  (`debug-symbol-large-source.wgsl`), which the wrapper now catches
  and surfaces as a clean typed error instead of dereferencing NULL
  through the COM vtable.

- **DXIL: PSV0 signature element generalization for all binding kinds**
  (BUG-DXIL-019 follow-up, v0.17.4). `buildGraphicsPSVSigs` /
  `makePSVSignatureElement` now cover every graphics-stage I/O binding:
  `LocationBinding` (inputs and non-fragment outputs → arbitrary
  `TEXCOORD` with real location-based index; fragment color outputs →
  `SV_Target` with location as semantic index) plus the full system-
  value set (`BuiltinFrontFacing`, `BuiltinSampleIndex`,
  `BuiltinSampleMask`, `BuiltinClipDistance`, `BuiltinPrimitiveIndex`,
  `BuiltinViewIndex`). Interpolation mode mapping covers all DXIL
  `InterpolationMode` enum values (Constant / Linear / LinearNoperspective
  / Centroid / Sample variants). Per-side (input/output) start-row
  tracking replaces the previous always-zero `StartRow`. Refactor into
  `psvSemanticForBinding` / `psvSemanticForBuiltin` /
  `psvSemanticForLocation` / `psvInterpolationMode` / `psvComponentType`
  helpers for readability.

- **DXIL: `Options.BindingMap`** — public API for remapping WGSL `@group`/`@binding`
  to DXIL `(space, register)`, mirroring `hlsl.Options.BindingMap`. Required for wgpu
  root signatures, which use monotonic per-class counters
  (`SRV=t0,t1,…` / `UAV=u0,u1,…` / `CBV=b0,b1,…`). Without a map, behavior is
  unchanged (raw WGSL numbers used as absolute DXIL registers — backward compatible).
  New public types: `dxil.BindingLocation`, `dxil.BindTarget`, `dxil.BindingMap`.

### Fixed

- **DXIL: read-only storage buffers classified as SRV** — `var<storage, read>` now
  lowers to SRV (t-register, `ByteAddressBuffer`), while `var<storage, read_write>`
  stays UAV (u-register, `RWByteAddressBuffer`), matching the HLSL backend. Previously
  all `SpaceStorage` globals became UAV, causing register collisions in pipelines
  that mix read-only and read-write storage buffers (e.g. particle sim `pin`/`pout`).
  Also fixes latent bug in `resourceKind` where SRV storage buffers fell through to
  `Texture2D` metadata kind.

- **DXIL: SRV storage compute path — binding arrays and struct vector loads**
  (BUG-DXIL-004). Two fixes needed after the SRV classification change to unblock
  real compute workloads:
  - `resolveBindingArrayUAVChainFromGV` was still gated on `class == UAV`, so
    `binding_array<T>` over `var<storage, read>` fell through to a generic scalar
    load path (`binding-buffer-arrays` regressed 163/163 → 162/163). Relaxed to
    `isStorageBufferClass`, matching the other nine `resolveUAV*` helpers.
  - Pre-existing "Invalid record" in `@compute` + vector-field-of-local-struct
    loads, exposed by particles sim: loading `p.vel` where `p` is a local
    `Particle{pos: vec2, vel: vec2}` fell through to generic `emitLoad`, which
    emitted a single scalar `load float` and never set `pendingComponents`.
    Downstream `emitBinaryVectorized`/`getComponentID` grabbed the adjacent
    `cbufferLoadLegacy` struct-typed result as an f32 operand, corrupting the
    bitcode. Fixed by decomposing vector struct-field loads into N per-component
    GEP + scalar load with proper `pendingComponents` tracking.
  - Regression corpus: `compute-storage-read-rw.wgsl` (canonical SRV storage
    compute) and `compute-storage-struct-read-rw.wgsl` (minimal particles
    reproducer). `TestDxilValSummary`: **165/165 (100%)**, up from 163/163.

- **DXIL: DCE pass (dead code elimination)** — mark-and-sweep pass removes dead
  locals, dead control flow, dead pure function calls, and dead resources from
  the IR before DXIL emission. Matches the `DxilLinker.cpp` optimization pipeline
  used by DXC.

- **DXIL: SROA pass (scalar replacement of aggregates)** — struct-typed local
  variables are decomposed into per-member locals, enabling mem2reg promotion
  of individual fields. Init-only locals emit their initializer directly and
  skip alloca entirely.

- **DXIL: mem2reg Phase B** — if/switch phi insertion with SSA construction for
  promoted locals. Extends the existing Phase A (straight-line promotion) with
  control-flow-aware phi placement.

- **DXIL: inline pass improvements** — alias aggregate/opaque args (struct,
  texture, sampler) instead of copying; two-tier inline policy (pure simple
  helpers inlined automatically); early-return wrapping via loop+break pattern
  for helpers with multiple returns; arg-spill StmtEmit coverage for mem2reg
  promotion of spilled arguments.

- **DXIL: PrefixStable register packing** — register allocation now matches the
  DXC algorithm: sort by class priority (UAV > SRV > CBV > Sampler), then by
  declaration order within each class, producing identical ISG1/OSG1/PSG1 row
  assignments.

- **DXIL: createHandle class priority ordering** — handle creation order now
  follows DXC convention (UAV > SRV > CBV > Sampler), fixing validation
  mismatches in shaders with mixed resource types.

- **DXIL: barrier mode flags + noduplicate** — barrier intrinsics now emit
  proper DXIL mode flags and carry the `noduplicate` function attribute,
  matching DXC output exactly.

- **DXIL: fast-math flags + operand canonicalization** — arithmetic instructions
  carry fast-math flags matching DXC defaults; commutative binary ops follow
  LLVM InstCombine canonicalization (constants to RHS); Reassociate pass for
  commutative chains.

- **DXIL: loadInput reverse ISG1 row order** — input loads now emit in reverse
  ISG1 row order matching DXC, with component-level DCE eliminating unused
  loads.

- **DXIL: raw buffer i32 overload + bitcast** — float stores to raw buffers use
  the `i32` `bufferStore` overload with bitcast, matching DXC behavior instead
  of emitting a non-existent float overload.

- **DXIL: post-DCE shader model version auto-upgrade** — after dead code
  elimination, the emitter re-scans used intrinsics and upgrades the SM version
  if remaining code requires a higher minimum (e.g. SM 6.0 → 6.2 for wave ops).

- **DXIL: IR-based input signature Used mask** — ISG1 Used column now computed
  from IR reachability analysis rather than always marking all inputs as used.

- **DXIL: CBV typed struct members** — uniform buffer types now emit LLVM struct
  members with proper types (`[4 x <4 x float>]` for mat4x4) instead of raw
  byte arrays, matching DXC's `hostlayout.struct` convention.

- **DXIL: HLSL-style type naming** — DXIL metadata and type names now use
  HLSL-compatible naming (`class.Texture2D`, `hostlayout.struct.Uniforms`),
  matching DXC for golden diff parity.

- **DXIL: sampler heap SRV ordering + configurable bindings** — sampler heap
  entries follow SRV class ordering; `Options` now supports configurable
  sampler bindings for custom root signature layouts.

- **DXIL: per-component ViewID taint propagation** — output signature ViewID
  dependencies are tracked per-component through the dataflow graph, matching
  DXC's PSV0 ViewID taint analysis.

- **DXIL: dead resource elimination** — unreachable global resources (detected
  via reachable globals analysis after inlining) are excluded from handle
  creation and metadata tables.

- **DXIL: input signature extended-properties null mask** — ISG1 extended
  properties table uses null entries for inputs that carry no extra metadata,
  matching DXC's sparse encoding.

- **DXIL: TestDxilDxcGolden** — new SPIR-V-style golden parity test comparing
  naga DXIL output against DXC reference across 182 shaders. Reports line-level
  parity percentage and exact-match (diff=0) counts.

- **DXIL: TestDxilValGGProduction** — regression guard validating all 57 gg
  production entry points through IDxcValidator on every test run.

### Metrics (DXIL hardening batch)

- **IDxcValidator:** 152/170 → 161/170 (94.7%, +9 shaders)
- **DXC golden diff=0:** 24 → 72 (+48 shaders exact match)
- **DXC golden line parity:** 37.0% → 45.7% (+8.7pp)
- **gg production:** 50/57 → 57/57 (100%, all entry points VALID)
- **Visual:** black screen → circles + text rendering on D3D12 DXIL pipeline
- **Text backends:** 100% unchanged (MSL/HLSL/GLSL/SPIR-V untouched)

## [0.17.3] - 2026-04-11

### Added

- **DXIL: CBV (Constant Buffer) loads** — `dx.op.cbufferLoadLegacy` for `var<uniform>`.
  Register index calculation (byteOffset/16), component extraction via `extractvalue`.
  Supports f32/i32/f64/i64/f16 overloads, struct member access at arbitrary offsets.

- **DXIL: Compute shader support (Phase 2)** — `@compute` entry points now compile to DXIL:
  - Thread ID builtins: `dx.op.threadId`, `dx.op.groupId`, `dx.op.threadIdInGroup`,
    `dx.op.flattenedThreadIdInGroup`
  - `numthreads` metadata from `@workgroup_size(X,Y,Z)`
  - UAV storage buffers: `dx.op.bufferLoad`/`dx.op.bufferStore` for `var<storage, read_write>`
  - Atomic operations: `dx.op.atomicBinOp` (add, subtract, and, or, xor, min, max, exchange),
    `dx.op.atomicCompareExchange`, atomic load/store
  - Barriers: `dx.op.barrier` with storage/workgroup/subgroup flag mapping
  - Reference: Mesa `nir_to_dxil.c`

### Fixed

- **DXIL: bitcode binary operation opcodes** — `BinOpKind` constants used LLVM IR enum
  numbering (FAdd=1) instead of bitcode unified opcodes (Add/FAdd=0). DXC decoded our
  FAdd as FSub. Fixed to match Mesa `dxil_module.h` encoding.

- **DXIL: finalize() operand remapping** — `finalize()` remapped ALL instruction operands
  as value IDs, corrupting type IDs, opcodes, alignment values, and basic block indices.
  Added `valueOperandIndices()` that precisely identifies which operands are values per
  instruction type.

- **DXIL: alloca alignment encoding** — Was `log2(bytes)`, should be `log2(bytes)+1` per
  LLVM 3.7 / Mesa `dxil_emit_alloca()`.

- **DXIL: vector local variable scalarization** — Single alloca for `vec4<f32>` replaced
  with per-component allocas. Store/Load now operate on correct components.

- **DXIL: GEP struct access** — Added `getelementptr` (FUNC_CODE_INST_GEP=43) for struct
  member access from local variable pointers. Nested struct access with flat offset
  computation. Struct store decomposed into per-scalar-field GEP + store.

- **DXIL: retail hash wired up** — `ComputeRetailHash()` (INF-0004 modified MD5) was
  implemented but never called. Now used when `UseBypassHash=false`.

- **DXIL: push constants as CBV** — `SpacePushConstant` and `SpaceImmediate` globals
  classified as CBV resources with synthetic bindings.

- **DXIL: resource metadata rewrite** — Per-class metadata matching Mesa exactly. CBV
  fields[6] = buffer size (was resource kind), SRV/UAV 9-11 fields with element type tags,
  fields[1] = undef pointer (was null). Fixes 23 DXC validator crashes.

- **DXIL: struct return decomposition** — Multi-output shaders (struct returns with multiple
  @location fields) now decompose into per-field GEP + scalar load + storeOutput.

- **DXIL: binary op vector scalarization** — Vector binary operations decomposed into
  per-component scalar ops with scalar-vector broadcast.

- **DXIL: global variable allocas** — Non-resource globals (workgroup, private) get proper
  alloca pointers instead of placeholder values.

- **DXIL: array/matrix CBV loads, dynamic GEP, UAV constant-index fix** — Matrix
  CBV loads (one cbufferLoadLegacy per column), array local variable allocas,
  dynamic Access with GEP, UAV constant-index access fix. 3 more shaders pass DXC.

- **DXIL: SRV/UAV direct loads, dynamic CBV index, array output decomposition** —
  SRV/UAV loads routed to bufferLoad (not LLVM load), dynamic CBV index with stride
  arithmetic, ZeroValue/Compose dynamic array access, array-typed builtin outputs.

- **DXIL: typed undef for bufferStore, deep UAV chains, entry-block allocas** —
  Float bufferStore uses typed undef (f32, was i32). Deep UAV pointer chains
  (struct-wrapped arrays, nested Access). All allocas in entry block (was lazy).

- **DXIL: mesh shader intrinsics (SM 6.5)** — SetMeshOutputCounts (168),
  StoreVertexOutput (171), StorePrimitiveOutput (172), EmitIndices (169).
  All 4 mesh shaders pass DXC (9 entry points). PSG1 primitive signatures.

- **DXIL: struct-typed entry point arguments** — Fragment/vertex shaders with struct
  inputs (e.g., `vertex: VertexOutput`) now correctly load per-member with row tracking.
  Fixes 14 additional shaders.

- **DXIL: helper function emission with per-function value ID isolation** — Each helper
  function gets independent value ID space. `collectCalledFunctions()` pre-scans entry point.

- **DXIL: switch statements** — Cascading `icmp eq` + conditional branches with merge block.

- **DXIL: 17 pack/unpack math functions** — pack4x8snorm/unorm, unpack4x8snorm/unorm,
  pack2x16float/snorm/unorm, unpack variants, pack4xI8/U8/clamp, unpack4xI8/U8.

- **DXIL: matrix operations** — mat*vec, vec*mat, mat*mat, mat+/-mat, mat*scalar, transpose.
  All scalarized to component-wise DXIL instructions (dot products for multiply).

- **DXIL: workgroup atomics** — LLVM `atomicrmw`/`cmpxchg` for workgroup variables
  (add, sub, and, or, xor, min, max, xchg, compare-exchange).

- **DXIL: vector select scalarization, math broadcast, ExprArrayLength, helper vector returns,
  struct member component stores, atomic compare-exchange result struct, abstract literals,
  matrix alloca, refract/modf/frexp/quantizeF16** — systematic fixes across emitter.

- **DXIL: atomic type width support (i32/i64/f32)** — workgroup atomics now use correct
  type width instead of hardcoded i32. Fixes f32/i64 atomic shaders.

- **DXIL: ExprOverride + ProcessOverrides** — pipeline override constants now compile.
  DXIL test harness processes overrides (same as SPIR-V/HLSL).

- **DXIL: matrix column extraction, f16 constant encoding** — AccessIndex on matrix
  returns full column vector (was single scalar). F16 constants use IEEE 754 half-precision.

- **DXIL: typed zero constants, CBV/UAV resource pass-through, struct field loads** —
  f16/i64 zero constants use correct types. CBV resource AccessIndex pass-through.
  UAV struct field byte offset + scalar type resolution. Multi-register struct loads.

- **DXIL: FRem lowering** — LLVM FRem lowered to `a - b * floor(a/b)` (DXC rejects FRem).

- **DXIL: texture intrinsics** — `dx.op.getDimensions` (72) for textureDimensions/numLevels/numSamples/numLayers,
  `dx.op.textureLoad` (66) for imageLoad, `dx.op.textureStore` (67) for imageStore.

- **DXIL: complex UAV access chains, array load/store decomposition, workgroup uniform load** —
  Matrix column+component UAV access, multi-member struct arrays, 512-element array copy,
  StmtWorkGroupUniformLoad as barrier+load+barrier pattern.

- **DXIL: 8 texture sampling intrinsics** — OpSample(60), OpSampleBias(61),
  OpSampleLevel(62), OpSampleGrad(63), OpSampleCmp(64), OpSampleCmpLevelZero(65),
  OpTextureGather(73), OpTextureGatherCmp(74). Previously only OpSample.

- **DXIL: binding array dynamic handles** — `dx.op.createHandle` with dynamic index
  for `binding_array<T>` resources. Both ExprAccess and ExprAccessIndex paths.

- **DXIL: NumWorkGroups via synthetic CBV** — `$Globals` CBV with cbufferLoadLegacy
  for compute dispatch dimensions (DXIL has no intrinsic, matches DXC approach).

- **DXIL: ray query intrinsics (SM 6.5)** — 35 new opcodes (178-212): allocateRayQuery,
  traceRayInline, proceed, candidateType, committedStatus, all intersection getters.
  RayIntersection struct (34 components). Auto SM upgrade to 6.5.

- **DXIL: image atomics** — StmtImageAtomic via dx.op.atomicBinOp/atomicCompareExchange
  with texture handles and spatial coordinates.

- **DXIL: wave/subgroup operations (SM 6.0+)** — 13 wave intrinsics: waveGetLaneIndex(111),
  waveGetLaneCount(112), waveAnyTrue(113), waveAllTrue(114), waveActiveBallot(116),
  waveReadLaneAt(117), waveReadLaneFirst(118), waveActiveOp(119), waveActiveBit(120),
  wavePrefixOp(121), quadReadLaneAt(122), quadOp(123).

- **DXIL: DXC dumpbin validation** — **163/163 testable shaders pass DXC dumpbin (100%)**.
  Zero val_fail. Zero compile_fail. 2 expected fail (no entry points).
  ALL 6 backends at 100%. World's first Pure Go DXIL generator at full validation.

### Fixed (other backends)

- **SPIR-V: OpIMul for vec4\<f32\>*f32 after unpack4x8unorm (BUG-SPIRV-003)** —
  `resolveMathType()` missing return types for 10 pack/unpack functions. `unpack4x8unorm(u32)`
  returned `u32` instead of `vec4<f32>`, causing `OpIMul` instead of `OpVectorTimesScalar`.
  Fixes gg#252, naga#61.

### Changed

- **SPIR-V Rust reference: allow-list for intentional divergences** — Unified allow-list
  across all backends (SPIR-V/MSL/HLSL/GLSL) for shaders where our output intentionally
  differs from Rust naga (Workgroup layout-free types per VUID-StandaloneSpirv-None-10684,
  no-compact-pass for entry-point-less shaders). 0 fail across all backends.

- **SPIR-V validation: 165/165** — Added `ptr-deref-test` shader (+1 from v0.17.2).

## [0.17.2] - 2026-04-10

### Fixed

- **SPIR-V: OpFunctionCall type mismatch with Workgroup values (BUG-SPIRV-002)** — Regression
  from v0.17.1 Workgroup fix. Values loaded from `Workgroup` variables had layout-free types
  that propagated into `OpFunctionCall` arguments, causing type mismatch with decorated function
  parameters. Fix: insert `OpCopyLogical` immediately after every `OpLoad` from Workgroup
  (in `emitLoad`, `emitAccess`, `emitAccessIndex`), converting layout-free → decorated at the
  load point. Guard `maybeCopyLogicalForStore` against double-conversion when value is already
  decorated. Validated: 164/164 naga shaders + 23/23 gg GPU shaders pass spirv-val v2026.1.
  (gogpu/wgpu#134, reported by @SideFx via gogpu/ui#67)

## [0.17.1] - 2026-04-08

### Fixed

- **SPIR-V: Workgroup ArrayStride violation (VUID-StandaloneSpirv-None-10684)** — SPIR-V backend
  emitted `ArrayStride` decoration on array types used in `Workgroup` storage class, which is
  forbidden without `SPV_KHR_workgroup_memory_explicit_layout`. Intel Vulkan silently accepted this,
  but Qualcomm Adreno correctly rejected it — causing invisible text on Snapdragon X Elite.
  Fix: emit separate layout-free type declarations for Workgroup variables (arrays without
  `ArrayStride`, structs without `Offset`/`MatrixStride`). Uses `OpCopyLogical` (SPIR-V 1.4+)
  to bridge Workgroup ↔ Storage type mismatches. Constant deduplication added to prevent
  duplicate `OpConstant` IDs that break `OpCopyLogical` type equivalence.
  Rust naga has the same bug ([gfx-rs/wgpu#7696](https://github.com/gfx-rs/wgpu/issues/7696),
  fix PR [#9295](https://github.com/gfx-rs/wgpu/pull/9295) still open).
  (gogpu/wgpu#134, reported by @SideFx via gogpu/ui#67)

## [0.17.0] - 2026-04-06

### Added

- **DXIL backend (experimental)** — First Pure Go DXIL generator. Direct DXIL
  generation from naga IR for DX12 Shader Model 6.0. Eliminates FXC/DXC compiler
  dependency entirely. Zero CGO, zero external dependencies.
  **Verified: 2400+ frames at 60 FPS on D3D12 (Intel Iris Xe).**
  Rust naga has not implemented this (open issue since 2020).
  190 tests, ~12.5K LOC. Public API: `dxil.Compile()`, `dxil.DefaultOptions()`.
  - LLVM 3.7 bitcode writer with VBR encoding, nested blocks, abbreviation records
  - DXBC container with DXIL, ISG1, OSG1, PSV0, SFI0, HASH parts
  - BYPASS hash (Agility SDK 1.615+, January 2025) — no dxil.dll signing needed
  - Full expression lowering: literals, binary/unary ops, compose, access, splat,
    select, load/store, swizzle, derivatives, relational, type casts (10 LLVM
    cast opcodes), math intrinsics (30+ functions including min/max/clamp/dot/
    cross/mix/fma/smoothstep/pow/length/distance/normalize)
  - Control flow: LLVM basic blocks with br/br_cond, loops with back edges,
    break/continue via loop context stack, BreakIf support
  - Local variables: alloca + load + store with proper bitcode serialization
  - Resource bindings: dx.op.createHandle(57) for CBV/SRV/Sampler,
    dx.op.sample(60) for texture sampling, dx.resources metadata
  - I/O signatures: ISG1/OSG1 with semantic mapping (SV_Position, TEXCOORD,
    SV_Target, SV_VertexID, SV_InstanceID, SV_IsFrontFace, SV_Depth)
  - Pipeline state validation: PSV0 with runtime info, shader stage, wave lanes
  - Vector scalarization: DXIL has no native vectors — vec4 = 4 separate values,
    per-component tracking via exprComponents map
  - dx.op intrinsic system: overload-typed function declarations, lazy caching
  - Value ID remapping: emitter local IDs → serializer global numbering via finalize()
  - Error hardening: unsupported features return errors (not silent skip)

## [0.16.6] - 2026-04-05

### Performance

- **TypeRegistry zero-alloc lookups** — Refactored `normalizeType()` to `appendTypeKey()`
  using `keyBuf []byte` with inline `string(keyBuf)` map index (Go compiler optimization).
  Eliminates heap string allocation per type lookup. large_pbr: -59 allocs/op.
- **Lexer token preallocation** — Token slice estimate `len(source)/4` (was `/6`).
  Prevents slice regrowth for typical shaders.
- **SPIR-V Backend reuse** — `Backend.Reset()` + `ModuleBuilder.Reset()` clear
  all state without deallocating (Go 1.21+ `clear()` keeps map capacity).
  `Compile()` calls `Reset()` internally. Small shaders: 4.9× fewer allocs
  (68→14), 14× fewer bytes (17KB→1.2KB). Reuse benchmarks included.
- **Lowerer/Parser pre-sizing** — Expression, statement, declaration slices
  pre-allocated based on AST size estimates. TypeRegistry capacity hints.
- **Overall: 594 → 562 allocs/op (-5.4%). SPIR-V reuse: 68 → 14 allocs (4.9×).**

## [0.16.5] - 2026-04-05

### Changed

- **Dead code removal** — Removed 3 unused functions found by full codebase audit
  (398 symbols scanned across 6 packages): `flattenBinding` (glsl), 
  `concretizeTypeInner` (ir/compact), `resolveLiteralTypeInner` (ir/process_overrides).

## [0.16.4] - 2026-04-04

### Fixed

- **GLSL: per-element loop for workgroup array zero-init** — Same fix as HLSL:
  arrays >= 256 elements use `for` loop instead of inline constructor list
  (`Type[256](elem, elem, ... ×256)` = 12KB single line). Prevents GL driver
  compiler slowdown and potential crashes on mobile/embedded GL drivers.

## [0.16.3] - 2026-04-04

### Fixed

- **Per-element loop for workgroup array zero-init** — FXC hangs 22 seconds on
  `(StructType[256])0` bulk assign. Replaced with per-element `for` loop:
  `for (uint _naga_zi_0 = 0u; ...) { arr[_naga_zi_0] = (ElementType)0; }`.
  Compilation time: 22s → 68ms. Handles nested arrays recursively.
  First implementation in the industry to fix this — Rust naga, ANGLE, Dawn
  all have the same bug or workaround it differently.
- **Defaults changed to match Rust** — `ForceLoopBounding: true`,
  `RestrictIndexing: true` (were both `false`).

#### HLSL backend: parity fixes

- **Dot4I8Packed/Dot4U8Packed** — dot4add intrinsics (SM 6.4+) with polyfill. (3 shaders)
- **Pack4xI8/U8/Clamp + Unpack4xI8/U8** — shift+mask polyfills. (2 shaders)
- **LiteralF16** — float16_t with h suffix. (2 shaders)
- **ValuePointerType** — storage access stride computation. (1 shader)
- **StmtImageAtomic** — InterlockedXxx on RWTexture coordinates. (2 shaders)
- **ExprWorkGroupUniformLoadResult** — barrier + typed load + barrier. (1 shader)
- **ExprBinary in global scope** — const binary expressions. (1 shader)
- **Float exponent formatting** — removed spurious '+' in exponents. (1 shader)
- **naga_extractBits/naga_insertBits** — per-type overloads matching Rust. (1 shader)
- **Pack/Unpack 2x16/4x8 snorm/unorm/float** — all 10 inline polyfills. (1 shader)
- **f16 infrastructure** — NagaConstants struct, matrix padding, storage Store patterns. (1 shader)
- **Demand-driven StorageLoadHelpers** — match Rust approach. (1 shader)

## [0.16.1] - 2026-04-04

### Fixed

#### SPIR-V binary validation: 29 → 0 failures, 16 → 0 compile failures (164/164 pass)

All fixes validated against Rust naga reference (`naga/src/back/spv/`).
SPIR-V TestRustReference: 4/87 → 90/93 (3 minor structural gaps, not bugs).

- **Depth texture sampling** — Dref sampling uses scalar f32 result type;
  non-Dref depth sampling uses vec4 then CompositeExtract for first component.
  Matches Rust naga image.rs:823-837. (4 shaders)

- **Function pointer arguments** — `isPointerExpression` now recognizes
  pointer-typed FunctionArgument params. `emitCall` uses `emitPointerExpression`
  for pointer parameters. (1 shader: access)

- **Integer dot product** — OpDot only works on float vectors. Integer dot
  products now use manual expansion (CompositeExtract + IMul + IAdd).
  Matches Rust naga write_dot_product. (1 shader)

- **FMix scalar-to-vector splatting** — When FMix selector is scalar but
  operands are vectors, splat scalar via OpCompositeConstruct.
  Matches Rust naga Mix handling. (2 shaders)

- **Integer vec×scalar multiply** — OpIMul requires matching types. Scalar
  operand splatted to vector via OpCompositeConstruct before IMul.
  Matches Rust naga write_vector_scalar_mult. (1 shader)

- **Matrix add/sub decomposition** — SPIR-V FAdd/FSub don't work on matrix
  types. Decomposed into column-wise vector operations.
  Matches Rust naga write_matrix_matrix_column_op. (1 shader)

- **VectorTimesMatrix result type** — Result vector size must equal matrix
  column count, not left vector size. Also fixed MatrixTimesMatrix for
  non-square matrices. (1 shader)

- **ImageQuerySize dimensionality** — Result type now matches image
  dimensionality (2D→vec2, 3D→vec3, etc.) instead of always vec3.
  ImageQueryNumLayers uses OpImageQuerySizeLod + CompositeExtract.
  Matches Rust naga image.rs:1142-1210. (1 shader)

- **Bitcast width conversion** — Width-changing integer casts now use
  OpUConvert/OpSConvert instead of OpBitcast (which requires equal bit width).
  Matches Rust naga block.rs:2061-2066. (1 shader + 5 bonus)

- **Atomic int64 result types** — Atomic operations on int64 now use correct
  64-bit scalar result type instead of hardcoded 32-bit. (2 shaders)

- **AtomicCompareExchange struct** — OpAtomicCompareExchange returns scalar,
  not struct. Now constructs `{old_value, exchanged}` struct via
  OpCompositeConstruct with OpIEqual for the exchanged bool.
  Matches Rust naga block.rs:3414+. (2 shaders + 1 bonus)

- **ControlBarrier SubgroupMemory** — Fixed MemorySemanticsSubgroupMemory
  constant (0x80, not 0x200). Barrier emission now matches Rust naga
  write_control_barrier. (1 shader)

- **ConstOffset image operand** — Changed from ConstOffsets (0x40, Gather-only)
  to ConstOffset (0x08, valid for all sampling). (partial fix)

- **Image store coordinates** — Integer coordinates now use proper bitcast
  instead of float conversion. (2 shaders)

- **External texture handling** — ImageClassExternal uses float sampled type
  and OpImageQuerySizeLod for queries. (1 shader)

- **ImageGatherExtended capability** — Removed spurious emission for
  ConstOffset operands. Only needed for dynamic Offset. (1 shader)

- **spirv-val target env** — Uses spv1.6 for general SPIR-V correctness
  validation, with --uniform-buffer-standard-layout for std430 matrix stride.

- **Pointer function arguments** — Copy-in/copy-out (spill) pattern for passing
  OpAccessChain results to OpFunctionCall. SPIR-V requires memory object declarations
  (OpVariable/OpFunctionParameter) as pointer arguments. (3 shaders)

- **Image Lod float conversion** — SPIR-V ExplicitLod requires float Lod operand.
  Integer level converted via OpConvertSToF/OpConvertUToF. (2 shaders)

- **Binding arrays RuntimeArray** — Proper wrapping in Block-decorated struct. (1 shader)

- **Mesh shaders** — MeshEXT/TaskEXT execution models, SPV_EXT_mesh_shader
  extension, OutputVertices/OutputPrimitivesEXT execution modes. (4 shaders)

- **Pipeline overrides (OpSpecConstant)** — ExprOverride expressions emitted as
  OpSpecConstant/OpSpecConstantComposite with SpecId decoration. (3 shaders)

- **Image atomics (OpImageTexelPointer)** — StmtImageAtomic emits
  OpImageTexelPointer then standard atomic ops on the texel pointer. (2 shaders)

- **WorkGroupUniformLoad** — Emitted as ControlBarrier + OpLoad + ControlBarrier
  matching Rust naga's pattern. (1 shader)

- **Pack4xI8/U8/Clamp + Unpack4xI8/U8** — Shift+mask pack/unpack polyfills
  for 4×8-bit integer packing. (5 shaders)

- **ProcessOverrides remap fixes** — StmtAtomic.Compare and StmtRayQuery
  fields now correctly remapped during override processing. (2 shaders)

### Known Issues

- **0 SPIR-V binary validation failures.** All 164 shaders compile and pass spirv-val.

- **3 SPIR-V structural differences** from Rust reference (Int8 capability,
  decoration counts) — not validation or compilation issues.

## [0.16.0] - 2026-04-02

### Added

- **GLSL: TextureMappings in TranslationInfo** — Reports texture-sampler
  binding pairs for combined sampler2D, enabling GLES HAL SamplerBindMap
  construction. Matches Rust naga ReflectionInfo pattern.

### Fixed

#### SPIR-V binary validation: 63 → 29 failures (−34 fixed)

All fixes validated against Rust naga reference (`naga/src/back/spv/`).

- **SPV_KHR_storage_buffer_storage_class extension** — StorageBuffer storage
  class requires this extension for SPIR-V < 1.3 (default version is 1.1).
  Matches Rust naga writer.rs:2580. (5 shaders)

- **Workgroup ArrayStride decoration** — Workgroup variables must not have
  explicit layout decorations per VUID-StandaloneSpirv-None-10684. Added
  layout-free type emission for Workgroup address space. (1 shader)

- **OpLoad on runtime-sized arrays** — SPIR-V forbids loading entire
  runtime-sized arrays. Global variables containing runtime arrays now return
  pointers instead of loaded values. (2 shaders)

- **OpImageFetch result type** — Hardcoded vec4<f32> replaced with correct
  type derived from image SampledKind. (1 shader)

- **SPV_KHR_multiview, SPV_KHR_fragment_shader_barycentric,
  SPV_KHR_integer_dot_product extensions** — Added when corresponding
  capabilities are used. (6 shaders)

- **CapabilityImageGatherExtended** — Added for textureGather with offset. (2 shaders)

- **SampleMask BuiltIn** — Wrapped in array<u32,1> per SPIR-V spec. (1 shader)

- **SPIR-V version 1.3 requirement** — RequireVersion(1.3) for subgroup/
  GroupNonUniform capabilities. (1 shader)

- **Duplicate OpTypeSampler** — Cached to emit exactly once. (3 shaders)

- **ClipDistance/PrimitiveIndex builtins** — Added to builtinToSPIRV mapping. (1 shader)

- **OpAtomicFAddEXT (6035)** — Float32 atomics use OpAtomicFAddEXT instead
  of OpAtomicIAdd. Atomic scalar resolution returns kind+width for int64. (4 shaders)

- **AtomicCompareExchange unequal semantics** — Unequal operand uses Acquire
  (not AcquireRelease) per VUID-StandaloneSpirv-UnequalMemorySemantics-10875. (3 shaders)

- **ExecutionModeDepthReplacing** — Fragment shaders writing FragDepth now
  emit DepthReplacing per VUID-FragDepth-FragDepth-04216. (2 shaders)

- **SPV_KHR_integer_dot_product version comparison** — Fixed 0x10006 → 0x10600
  (SPIR-V version encoding is major<<16|minor<<8). (2 shaders)

#### GLSL

- **Depth texture combined sampler naming** — When a depth texture is used with
  both regular and comparison samplers, the combined sampler names were swapped
  due to non-deterministic Go map iteration. Fixed with deterministic sorting. (1 shader)

### Known Issues

- **29 SPIR-V binary validation failures** at release time. Fixed in [Unreleased]
  section above (29 → 6 remaining).

## [0.15.2] - 2026-04-01

### Fixed

- **HLSL: revert direct sampler kostyl, restore heap pattern** — Reverted the
  direct sampler register binding from v0.15.1. DX12 HAL now implements proper
  sampler heap.

## [0.15.1] - 2026-03-31

### Fixed

- **HLSL: revert direct sampler register binding mode** — Samplers always use the
  sampler heap indirection pattern (`nagaSamplerHeap[indexBuffer[N]]`), matching
  Rust wgpu-hal architecture. The DX12 HAL now properly implements the global
  sampler heap with per-bind-group sampler index buffers and provides
  `SamplerBufferBindingMap` to naga during shader compilation.

## [0.15.0] - 2026-03-30

### Highlights

- **ALL 5 backends at 100% Rust naga parity** — complete exact output match
- **IR Reference: 144/144 (100%)** — complete structural match with Rust naga on ALL shaders
- **SPIR-V Backend: 87/87 (100%)** — exact output match with Rust naga (was 40/87)
- **MSL Backend: 91/91 (100%)** — exact output match with Rust naga
- **GLSL Backend: 68/68 (100%)** — exact output match with Rust naga
- **HLSL Backend: 58/58 (100%)** — exact output match with Rust naga
- **ir/ test coverage: 82%** — up from 24%, with 148 new unit tests
- **994 golden output files** across 4 backends, 164 test shaders
- **Quake 1** renders on gogpu/wgpu Pure Go Vulkan backend (gogpu#157)

### Added

#### IR Level
- **needsPreEmit auto-interrupt** — `addExpression` automatically interrupts emitter for
  Literal, Constant, ZeroValue, GlobalVariable, FunctionArgument, LocalVariable, Override
  expressions, matching Rust naga's `constant_evaluator::append_expr`
- **Splat in GlobalExpressions** — single-arg vector constructors produce `ExprSplat` GE
- **ZeroValue in GlobalExpressions** — zero-arg constructors produce `ExprZeroValue` GE
- **Swizzle const-fold** — `vec4(vec2(1,2), vec2(3,4)).wzyx` fully evaluated at compile time
- **dot4I8Packed/dot4U8Packed const-fold** — packed dot product evaluated at compile time
- **Abstract composite constant inline** — `ABSTRACT_ARRAY[i]` inlines array literals
- **Binary const eval → GE** — `vec2(1.0f) + vec2(3.0f, 4.0f)` produces GlobalExpressions directly
- **Constant alias GE sharing** — `const ALIAS = ORIGINAL` reuses GE handle
- **Void call emitter restart** — proper emitter state after void function calls
- **Matrix column grouping** in nested constructor GlobalExpressions
- **As conversion for scalar type mismatch** — `vec4f(u32_value)` inserts `ExprAs` convert

#### SPIR-V Backend
- **87/87 (100%) Rust naga parity** — exact binary output match on all reference shaders
- **Integer div/mod safety wrappers** — `naga_div`/`naga_mod` helper functions prevent
  division by zero and i32 MIN/-1 overflow, matching Rust naga behavior
- **Image bounds checking** — Restrict and ReadZeroSkipWrite policies with coordinate
  clamping for texture load/store operations
- **Ray query helper functions** — 6 helper functions per ray query (initialize, proceed,
  terminate, committed/candidate intersection getters)
- **Force loop bounding** — iteration counter prevents infinite loops on malformed shaders
- **Workgroup zero-init polyfill** — zero-initializes workgroup memory at entry point start
- **20+ new capabilities** — ClipDistance, Geometry, GroupNonUniform, Float16 storage,
  AtomicFloat32AddEXT, StorageImageExtendedFormats, SampleMaskPostDepthCoverage,
  SubgroupBallotKHR, and more
- **NonWritable/Flat/NonUniform decorations** — correct propagation for binding arrays
  and storage buffer access
- **OpLoad dereferencePointerType fix** — correct type resolution for pointer loads
- **Float16 constant emission** — proper OpConstant for f16 values
- **ModfStruct/FrexpStruct fix** — correct result struct types for decomposition functions
- **Saturate FClamp fix** — `saturate()` emits FClamp with 0.0/1.0 bounds
- **f16 I/O polyfill** — bitcast-based conversion for f16 entry point interface variables
- **Composite spilling** — by-value dynamic indexing spills composites to local variables
- **SSA entry point struct args** — correct argument handling for entry point structs
- **Capability-aware dot4 polyfill** — software emulation when DotProduct unavailable
- **Entry point interface vars** — SPIR-V 1.4+ globals, ForcePointSize decoration

#### GLSL Backend
- **68/68 (100%) Rust naga parity** — exact text output match on all reference shaders
- **`dominates_global_use` reachability** — correct global variable emission per entry point
- **ProcessOverrides** — pipeline constant specialization for GLSL output
- **Image bounds checking** — coordinate clamping for texture operations

#### MSL Backend
- **Vertex Pulling Transform** — complete implementation in `msl/vertex_pulling.go`:
  `_mslBufferSizes` struct, 42 vertex format unpacking functions, buffer type structs,
  bounds-checked byte unpacking from raw vertex buffers
- **External Texture Support** — `NagaExternalTextureWrapper` struct, multi-plane YUV
  sampling (`nagaTextureSampleBaseClampToEdge`), texture load (`nagaTextureLoadExternal`),
  dimensions query (`nagaTextureDimensionsExternal`), transfer function color space conversion
- **TOML inline table parsing** — `msl_pipeline = { key = val }` format support

#### WGSL Frontend
- **Ray query support** — `acceleration_structure`, `ray_query` types, `RayDesc`/
  `RayIntersection` predeclared structs, `RAY_FLAG_*` constants, 7 ray query
  builtins. Full SPIR-V + HLSL + MSL backend emission.
- **Subgroup operations** — `subgroupBallot`, `subgroupAdd/Mul/Min/Max/And/Or/Xor`,
  `subgroupBroadcast/First`, `subgroupShuffle*`, `quadSwap*`, `subgroupBarrier`.
  Full SPIR-V backend with correct capabilities. HLSL/MSL/GLSL placeholders.
- **Vector const-exprs** — component-wise binary operations at module scope
  (`const X = vec2(1.0) + vec2(3.0, 4.0)`). Splat expansion for scalar→vector.
- **Override declarations** — `@id(N) override name: type = default;`
- **f16/i64/u64/f64 scalar types** — `enable f16/int64;` directives, literal
  suffixes (`1.0h`, `42li`, `42lu`, `1.0lf`), type constructors
- **`break if` syntax** — continuing block `break if condition;`
- **Type aliases** — `alias FVec3 = vec3<f32>;` with constructor support
- **`const_assert` declarations** — compile-time assertions (evaluated as no-op)
- **`workgroupUniformLoad` builtin** — maps to `ir.StmtWorkGroupUniformLoad`
- **`atomicCompareExchange` result struct** — `.old_value`/`.exchanged` member access
- **Template list edge cases** — trailing commas, `>=` disambiguation
- **`diagnostic` directive** — top-level `diagnostic(...)` skipping
- **164 WGSL test shaders** — 144/144 Rust reference (100%) + 20 custom

### Changed

#### SPIR-V Backend
- **Block Ownership Model (NAGA-ARCH-001)** — refactored function emission
  from flat instruction list to block-based architecture matching Rust naga.
  Each SPIR-V basic block is now a first-class `Block` struct consumed by
  `FunctionBuilder`. `LoopContext` passed by value for isolated nested loop
  contexts. Eliminates `loopStack`/`breakStack` mutable state and
  `blockEndsWithTerminator()` post-hoc checks. Produces identical SPIR-V
  output — zero behavioral changes.

### Performance

#### GLSL Backend
- **Dead code elimination via entry-point reachability (GLSL-001)** — GLSL
  writer now walks the call graph from the target entry point and only emits
  reachable types, constants, globals, and functions. SDF fragment shader
  output reduced from 639KB to target <50KB. Fixes 5-10 second startup
  delay on GLES backend ([naga#42](https://github.com/gogpu/naga/issues/42)).

### Fixed

#### SPIR-V Backend
- **Workgroup Offset decoration removed (SPIRV-001)** — `emitTypeNoLayout()`
  now handles struct types by creating separate type IDs without Offset,
  ColMajor, or MatrixStride member decorations. Fixes Vulkan validation error
  `VUID-StandaloneSpirv-None-10684` on all Vello compute shaders. Matches
  Rust naga `global_needs_wrapper()` pattern.

#### MSL Backend
- **Workgroup variables emitted as entry point parameters (MSL-002)** —
  `var<workgroup>` globals now appear as `threadgroup T& name` parameters
  in compute entry points. Previously skipped because they have no resource
  binding. Fixes `undeclared identifier 'sh_scratch'` on macOS Metal.
- **Barrier calls fully namespace-qualified** — `threadgroup_barrier()` and
  `mem_flags` now prefixed with `metal::`. Fixes `undeclared identifier
  'mem_flags'` on strict Metal compilers.
- **Runtime-sized array typedef** — dynamic arrays (`array<T>`) now emit
  `typedef T name[1];` in MSL output. Fixes `unknown type name 'type_6'`
  for storage buffer parameters.

## [0.14.8] - 2026-03-16

### Fixed

#### GLSL Backend
- **Bind group collision in GLSL output** — `@group(0) @binding(0)` and
  `@group(1) @binding(0)` both generated `layout(binding = 0)`, causing
  uniform shadowing on GLES. SDF viewport uniform was overwritten by clip
  uniform, making all SDF shapes invisible. Now flattens to unique GL
  binding points: `group * 16 + binding + base`.

## [0.14.7] - 2026-03-15

### Fixed

#### MSL Backend
- **Multi-group binding index collision** — `@group(0) @binding(0)` and `@group(1) @binding(0)` both mapped to Metal `[[buffer(0)]]`, causing shader compilation failure on macOS. The MSL backend now assigns sequential per-type indices (buffer, texture, sampler) across all bind groups sorted by `(group, binding)`, matching the Rust wgpu-hal approach. When `PerEntryPointMap` provides explicit mappings, those take priority. ([gogpu/gg#209](https://github.com/gogpu/gg/issues/209))

## [0.14.6] - 2026-03-06

### Fixed

#### MSL Backend
- **Pass-through globals for helper functions** — textures, samplers, uniforms, and storage buffers used by non-entry-point functions are now passed as extra parameters and arguments; previously MSL helper functions could not access entry point resource bindings, causing `undeclared identifier` errors (e.g., `msdf_atlas`, `msdf_sampler`, `sh_scratch`) for any shader with helper functions referencing global resources ([gogpu/ui#23](https://github.com/gogpu/ui/issues/23))

## [0.14.5] - 2026-03-04

### Fixed

#### MSL Backend
- **Buffer parameters use references (`&`) instead of pointers (`*`)** — buffer parameters now generate `constant Uniforms& u [[buffer(0)]]` (reference) instead of `constant Uniforms* u [[buffer(0)]]` (pointer); pointer syntax required `->` or `(*u).` for member access while the expression writer generates `.` access, causing Metal compilation errors on Apple Silicon ([gogpu/ui#23](https://github.com/gogpu/ui/issues/23))

## [0.14.4] - 2026-03-01

### Fixed

#### MSL Backend
- **Vertex `[[stage_in]]` for struct-typed arguments** — vertex shaders with struct-typed inputs (e.g., `fn vs_main(in: VertexInput)`) now correctly generate a synthesized `_Input` struct with `[[attribute(N)]]` members and `[[stage_in]]` parameter; previously only fragment stage was handled, causing undefined `in_` reference ([gogpu/ui#23](https://github.com/gogpu/ui/issues/23))
- **`metal::discard_fragment()` namespace** — `discard_fragment()` now emits with required `metal::` namespace prefix; bare call was rejected by Metal shader compiler

## [0.14.3] - 2026-02-25

### Fixed

#### SPIR-V Backend
- **Deferred store for multiple call results** — Variables initialized from expressions containing multiple function call results now correctly emit deferred `OpStore` instructions for each intermediate result
- **Deferred store for `var x = atomicOp()`** — Atomic operation results used in variable initialization now correctly generate deferred stores instead of losing the value (NAGA-SPV-006)
- **`OpLogicalEqual` for bool comparisons** — Boolean equality expressions now emit correct `OpLogicalEqual` opcode; transitive deferred stores propagate through boolean comparison chains
- **Atomic result type for `atomic<i32>` struct fields** — Atomic operations on signed integer struct members now use correct `OpTypeInt 32 1` result type instead of unsigned
- **Prologue var init splitting** — Variable initializations that reference other local variables are now split from the function prologue into `StmtStore` at the declaration point, preventing use-before-definition in SPIR-V (NAGA-SPV-007)

## [0.14.2] - 2026-02-22

### Added

#### Test Infrastructure
- **Golden snapshot test system** (`snapshot/`) — compiles 30 WGSL shaders through all 4 backends (SPIR-V, GLSL, HLSL, MSL), compares output to ~118 stored golden files; supports `UPDATE_GOLDEN=1` for regeneration
- **20 new reference shaders** — collatz, atomics, workgroup_memory, quad, vertex_colors, uniforms_mvp, multi_output, math_builtins, conversions, swizzle, expressions_complex, structs, arrays, matrices, let_and_var, loops_advanced, switch_advanced, texture_sample, texture_storage, pointers
- **WGSL error case tests** (`wgsl/wgsl_errors_test.go`) — 76 test cases covering parse errors (39) and lowering errors (37): unknown types, unresolved identifiers, missing tokens, wrong builtin argument counts, reserved words
- **IR validator semantic tests** (`ir/validate_semantic_test.go`) — 47 test functions covering type validation, constants/globals, entry points, functions, expressions, statements, and positive edge cases
- **SPIR-V capability tracking tests** (`spirv/capabilities_test.go`) — 13 test functions verifying correct OpCapability emission: Shader always present, Float16/64, Int8/16/64, ImageQuery, DotProduct, no-emit-when-unused, no duplicates
- **SPIR-V disassembler** for golden snapshots — extracted from `cmd/spvdis/` into reusable test helper, produces diff-friendly text output

### Fixed

#### SPIR-V Backend
- **Deterministic output** — replaced `map[int]uint32` with `[]uint32` slices for entry point interface variables and struct member extraction; Go map iteration order was causing non-reproducible SPIR-V binaries

#### GLSL Backend
- Emit `#extension GL_ARB_separate_shader_objects : enable` for desktop GLSL < 4.10 — `layout(location)` on inter-stage varyings requires this extension; NVIDIA drivers reject generated code without it ([#31](https://github.com/gogpu/naga/issues/31))

## [0.14.1] - 2026-02-21

### Fixed

#### HLSL Backend
- `row_major` qualifier for matrix struct members in cbuffer/uniform blocks — DX12 `M[i]` column access was returning rows instead of columns, causing transposed transforms and invisible geometry
- `mul(right, left)` argument reversal for `row_major` matrices — HLSL `mul()` semantics differ from WGSL `*` operator when layout changes
- Unique entry point names — prevent HLSL duplicate function errors when multiple entry points reference the same function
- Typed call results — function calls now use correct return type instead of void

#### GLSL Backend
- Clear `namedExpressions` between function compilations — expression handle names from one WGSL function were leaking into subsequent functions, causing `undeclared identifier` errors in GLES shaders

## [0.14.0] - 2026-02-21

Major WGSL language coverage expansion: 15/15 Essential reference shaders from Rust naga test suite now compile to valid SPIR-V.

### Added

#### WGSL Parser
- Abstract type constructors without template parameters (`vec3(1,2,3)`, `mat2x2(...)`, `array(...)`)
- `bitcast<T>(expr)` template syntax with dedicated AST node
- `binding_array<T, N>` type syntax
- Float literal suffixes without decimal point (`1f`, `1h`)
- Switch statement: `default` as case selector, trailing commas, optional colon
- Increment/decrement statements (`i++`, `i--`)

#### WGSL Lowerer
- 48 predeclared short type aliases (`vec3f`, `mat4x4f`, `vec2i`, etc.)
- Struct constructor syntax (`StructName(field1, field2)`)
- Pointer dereference on assignment LHS (`*ptr = value`)
- `_` discard identifier in assignments and let bindings
- `modf().fract`/`.whole` and `frexp().fract`/`.exp` member access on builtin results
- `bitcast` expression lowering
- Constant expression evaluator for switch case selectors
- `dot4I8Packed` / `dot4U8Packed` packed dot product builtins
- `textureGather`, `textureGatherCompare`, `textureSampleBaseClampToEdge`
- `texture_depth_2d_array` as non-parameterized type
- `textureSampleCompare` / `textureSampleCompareLevel`
- Global variable type inference from initializer
- `BindingArrayType` for descriptor array types

#### SPIR-V Backend
- `OpTranspose` (native SPIR-V opcode 84) with matrix type swap
- Matrix type caching (prevents duplicate OpTypeMatrix)
- 25 new math functions: bit manipulation (countOneBits, reverseBits, extractBits, insertBits, firstLeadingBit, firstTrailingBit, countLeadingZeros, countTrailingZeros), pack/unpack (4x8snorm, 4x8unorm, 2x16snorm, 2x16unorm, 2x16float), quantizeToF16
- `OpSDotKHR` / `OpUDotKHR` with SPV_KHR_integer_dot_product extension
- `OpImageGather` / `OpImageDrefGather` with component index
- `OpBitCount`, `OpBitReverse`, `OpBitFieldInsert`, `OpBitFieldSExtract`, `OpBitFieldUExtract`
- Pointer access chains on function arguments
- `findCallResultInTree` extended to 12+ expression types
- `BindingArrayType` emission (OpTypeArray/OpTypeRuntimeArray)
- Identity conversion early return

#### IR
- `BindingArrayType` struct for descriptor array types

#### Testing
- **17 reference shader regression tests** — 15 Essential + 2 bonus (skybox, water) from Rust naga test suite, embedded as string literals for CI compatibility
- SPIR-V validation via `spirv-val` in CI

### Fixed

#### WGSL Frontend
- Compound assignment (`+=`, `-=`) on local variables — removed explicit ExprLoad
- `textureDimensions` accepting 1 argument (texture only)
- `>>` token splitting for nested template closing (`ptr<function, vec3<f32>>`)
- Const with constructor expressions (`const light = vec3<f32>(1,2,3)`)
- Unary negation in constant expressions (`const X = -0.1`)
- `let` bindings emitted at declaration point for SSA dominance correctness
- Float literals without trailing digit (`1.` now parsed correctly)
- Module-level constants with constructor initializers
- Switch statement termination analysis for exhaustive matching
- Trailing semicolons after closing braces no longer cause parse errors
- Vector type inference from constructor arguments

#### SPIR-V Backend
- `OpIMul` result type for scalar*vector promotion (was using scalar type instead of vector)
- `MatrixStride` decoration for uniform matrix members
- `let` variable semantics — emit `OpLoad` for `let` bindings (value semantics, not reference)
- `OpCapability ImageQuery` emitted when using `textureDimensions`/`textureNumLevels`
- Matrix multiply (`OpMatrixTimesVector`, `OpVectorTimesMatrix`, `OpMatrixTimesMatrix`) type handling
- Deferred `OpStore` for variables initialized from complex expressions
- Vector/scalar type promotion for `add`, `subtract`, `modulo` binary operations
- `select()` builtin: float-to-bool condition conversion
- Arrayed texture coordinate handling (array index as separate component)
- `OpImageWrite` operand ordering for storage textures
- Sampled type derived from storage format for `OpTypeImage` (was defaulting to float)
- `atomicStore` / `atomicLoad` — correct SPIR-V opcode emission
- Workgroup variable layout decorations (Offset, ArrayStride)
- `OpDecorate Block` deduplication — no longer emits duplicate decorations
- Loop `continuing` block codegen — correct back-edge and merge block structure
- Uniform struct wrapping — storage/uniform buffer structs get correct member decorations
- Vector type conversion in composite constructors

## [0.13.1] - 2026-02-17

SPIR-V OpArrayLength fix, comprehensive benchmarks, and compiler allocation optimization (−32%).

### Fixed

- **SPIR-V `OpArrayLength`** — Runtime-sized array length queries (`arrayLength()`) now emit
  correct `OpArrayLength` instruction. Handles both bare storage arrays (wrapped in synthetic
  struct) and struct member arrays. Fixes "unsupported expression kind: ExprArrayLength" crash
  in compute shaders with dynamic buffer sizes.

### Added

- **Comprehensive compiler benchmarks** — 68 benchmarks across all 7 packages (root, wgsl, spirv,
  glsl, hlsl, msl, ir) with `ReportAllocs()` and `b.SetBytes()` throughput metrics. Covers
  full pipeline (lex→parse→lower→validate→generate), cross-backend comparison, and per-stage
  isolation. Table-driven by shader complexity (small/medium/large).

### Changed

- **Compiler allocation reduction (−32.3%)** — Large PBR shader: 1384→937 allocs, 203KB→134KB.
  Word arena for SPIR-V instructions (eliminates per-instruction `make()`), shared
  `InstructionBuilder` with `Reset()`, package-level lookup tables in lowerer (eliminates
  6 map allocations per compile including 66-entry `getMathFunction`), capacity hints in
  parser/lexer/backend. SPIR-V generate stage: −58.4% allocs. Lowerer bytes: −68.6%.

## [0.13.0] - 2026-02-15

GLSL backend improvements, HLSL struct entry point fix, and SPIR-V vector/scalar multiply and bool conversion fixes.

### Added

#### GLSL Backend
- **UBO blocks for struct uniforms** — Struct uniform variables now emit `layout(std140) uniform BlockName { ... }` blocks instead of bare uniform declarations
- **Entry point struct I/O** — Vertex/fragment entry points with struct parameters and return types now correctly emit `in`/`out` declarations for each struct member

#### Testing
- **SPIR-V loop iteration regression tests** — Tests verifying correct loop codegen
- **SPIR-V conditional call result regression tests** — Tests for function calls inside if/return blocks

### Fixed

#### GLSL Backend
- **Array syntax** — Array declarations now use correct GLSL syntax (`float name[3]` instead of `float[3] name`)
- **Built-in mappings** — WGSL builtins correctly mapped to GLSL equivalents (`gl_Position`, `gl_VertexID`, etc.)
- **Entry point generation** — Correct `void main()` generation with proper layout qualifiers
- **Local variable initializers** — Variables with initializers now emit correct GLSL initialization

#### HLSL Backend
- **Struct entry point arguments with member bindings** — Entry points accepting struct parameters with `@builtin`/`@location` member bindings now correctly generate HLSL input structs with proper semantics

#### SPIR-V Backend
- **`OpVectorTimesScalar`** — Vector-scalar multiplication now emits the dedicated `OpVectorTimesScalar` instruction instead of component-wise multiply
- **Opcode number corrections** — Fixed incorrect opcode values for vector/scalar operations
- **Bool-to-float conversion** — `f32(bool_expr)` now generates correct `OpSelect` instead of failing with "unsupported conversion"
- **Variable initialization from expressions** — Additional fixes for `var x = expr;` patterns
- **Math function argument handling** — Improved argument ordering for `smoothstep`, `clamp`, `select`, `abs`, `min`, `max`

### Changed
- Removed unused test helper `validateSPIRVBinaryBasic`

## [0.12.1] - 2026-02-13

Hotfix: wire up HLSL codegen (was causing DPC_WATCHDOG_VIOLATION BSOD on DX12), complete all 93 WGSL built-in functions.

### Added

#### WGSL Frontend
- **All 93 WGSL built-in functions** — Complete coverage of the W3C WGSL specification
  - 14 math functions: `modf`, `frexp`, `ldexp`, `inverse`, `quantizeToF16`, `outerProduct`, `pack4xI8`/`U8`, `pack4xI8Clamp`/`U8Clamp`, `unpack4xI8`/`U8`
  - 9 derivative functions: `dpdx`, `dpdy`, `fwidth` + `Coarse`/`Fine` variants
  - 4 relational functions: `all`, `any`, `isnan`, `isinf`
  - `arrayLength` for runtime-sized arrays

#### Testing
- **HLSL end-to-end golden tests** — 14 tests covering the full WGSL → HLSL pipeline
  - Triangle shader, vertex/fragment, compute, uniform buffers
  - Math functions, control flow (if/else, switch, loops), swizzle
  - Entry point deduplication, stub detection, semantic validation

### Fixed

#### HLSL Backend
- **Wire up codegen** — Connect implemented expression/statement/function codegen to the writer
  - Entry point functions now generate actual HLSL bodies instead of stub placeholders
  - Regular functions call `writeFunctionBody()` for complete code generation
  - Entry points use `writeEntryPointWithIO()` with proper I/O structs and semantics
  - Removed duplicate function emission (entry points were written twice)
- **Fragment output semantic** — Fragment shader `@location(N)` now maps to `SV_TargetN` (was `TEXCOORD0`)
- **Builtin extraction** — `@builtin(vertex_index)` correctly extracted from input struct to local variable
- **Array syntax** — HLSL arrays now use correct syntax:
  - Declarations: `float2 name[3]` instead of `float2[3] name`
  - Initializers: `{elem1, elem2}` instead of `type[3](elem1, elem2)`
- **Named expression ordering** — Expression names cached AFTER writing initializer (prevents `float x = x;`)

## [0.12.0] - 2026-02-10

SPIR-V function call support and compute shader codegen improvements for GPU SDF pipeline.

### Added

#### SPIR-V Backend
- **`OpFunctionCall`** — Function call support for non-entry-point functions
  - Emits `OpFunctionCall` with correct result type and argument passing
  - Enables modular WGSL shaders with helper functions

#### Testing
- **SPIR-V codegen analysis tests** for SDF compute shaders (~2000 LOC)
  - `sdf_analysis_test.go` — Validates SPIR-V output for SDF batch shader patterns
  - `var_ifelse_test.go` — Tests variable initialization and if/else codegen

### Fixed

#### SPIR-V Backend
- **Compute shader codegen** — Multiple fixes for real-world compute shader patterns
  - Fixed `var` initialization from expressions (was emitting zero instead of computed value)
  - Fixed hex literal suffix parsing (`0xFFu` now correctly parsed as `u32`)
  - Improved expression handling for complex compute shader workflows

#### WGSL Frontend
- **Hex literal suffixes** — `0xFFu` and `0xFFi` now correctly parsed with type suffix

## [0.11.1] - 2026-02-09

Critical SPIR-V opcode corrections and compute shader fixes. Fixes incorrect code generation for logical operators, comparisons, shifts, and local variable initializers — all discovered during GPU SDF compute shader development.

### Fixed

#### SPIR-V Backend
- **`OpLogicalAnd` opcode** — Was 164 (`OpLogicalEqual`), corrected to 167 per SPIR-V spec
  - WGSL `&&` compiled to boolean equality instead of logical AND
  - `false && false` incorrectly evaluated to `true`
  - Caused filled rectangles to render as outlines in compute shaders
- **Comparison opcodes swapped** — `OpFOrdGreaterThan` and `OpFOrdLessThanEqual` had each other's values
  - `>` behaved as `<=` and vice versa in float comparisons
- **Shift opcodes rotated** — `OpShiftLeftLogical`, `OpShiftRightLogical`, `OpShiftRightArithmetic` corrected
  - Bit shift operations produced wrong results (e.g., RGBA channel packing)
- **Local variable initializers** — `var x: f32 = 0.0` now emits `OpStore` for the initial value
  - `OpVariable` was emitted without initializer; `LocalVariable.Init` field was ignored by backend
  - Variables started with undefined values, causing conditional stores to not propagate
- **Entry point interface** — Only Input/Output variables listed per SPIR-V 1.3 spec
  - Uniform and StorageBuffer variables no longer incorrectly included
- **Void function termination** — Explicit `OpReturn` for functions without terminator
- **Boolean literal type** — Consistent type deduplication via `emitScalarType`
- **Runtime-sized arrays** — `OpTypeRuntimeArray` for storage buffer `array<T>` (was returning error)
- **Type conversions** — `f32(x)`, `u32(y)` now generate correct conversion opcodes instead of compose
- **Unsigned integer literals** — `1u` suffix correctly parsed as `u32` (was always `i32`)
- **Array stride** — Automatic `ArrayStride` decoration for runtime arrays (std430 layout)

#### WGSL Frontend
- **`f16` pre-registration removed** — No longer emits `OpCapability Float16` in shaders that don't use `f16`
  - Fixes Vulkan validation errors on devices without `shaderFloat16` support

### Added
- `OpLogicalEqual` (164), `OpLogicalNotEqual` (165) SPIR-V opcodes
- `OpConvertFToU`, `OpConvertFToS`, `OpConvertSToF`, `OpConvertUToF`, `OpBitcast` conversion opcodes
- `nagac` now targets SPIR-V 1.3 by default

## [0.11.0] - 2026-02-07

SPIR-V control flow fix and 55 new WGSL built-in math functions.

### Fixed

#### SPIR-V Backend
- **`if/else` control flow** — Fixed invalid SPIR-V causing GPU hang on all drivers
  - Root cause: `blockEndsWithTerminator()` didn't handle `StmtBlock` wrapper from WGSL lowerer
  - Reject branch wrapped in `StmtBlock{}` by `lowerStatement()` vs flat `lowerBlock()` for accept
  - Result: `OpReturn` emitted in reject block followed by spurious `OpBranch` (two terminators)
  - Merge block left without terminator — undefined behavior in structured control flow
  - Fix: Added `StmtBlock` and nested `StmtIf` handling to `blockEndsWithTerminator()`
  - Added `OpUnreachable` emission for merge blocks when both branches terminate
  - Fixed `AddLabel()` → `AddLabelWithID()` for correct merge block targeting

### Added

#### WGSL Built-in Functions (55 new, 67 total math functions)
- **Trigonometric**: `cosh`, `sinh`, `tanh`, `acos`, `asin`, `atan`, `atan2`, `asinh`, `acosh`, `atanh`
- **Angle conversion**: `radians`, `degrees`
- **Decomposition**: `ceil`, `floor`, `round`, `fract`, `trunc`
- **Exponential**: `exp`, `exp2`, `log`, `log2`, `pow`
- **Geometric**: `distance`, `faceForward`, `reflect`, `refract`
- **Computational**: `sign`, `fma`, `mix`, `step`, `smoothstep`, `inverseSqrt`, `saturate`
- **Matrix**: `transpose`, `determinant`
- **Bit manipulation**: `countTrailingZeros`, `countLeadingZeros`, `countOneBits`, `reverseBits`, `extractBits`, `insertBits`, `firstTrailingBit`, `firstLeadingBit`
- **Data packing**: `pack4x8snorm`, `pack4x8unorm`, `pack2x16snorm`, `pack2x16unorm`, `pack2x16float`
- **Data unpacking**: `unpack4x8snorm`, `unpack4x8unorm`, `unpack2x16snorm`, `unpack2x16unorm`, `unpack2x16float`
- **Selection**: `select(falseVal, trueVal, condition)` — Component-wise selection

#### Testing
- SPIR-V `if/else` control flow test — validates correct block termination
- 55 new math function compilation tests — all functions verified end-to-end
- `select()` function test with scalar and vector variants

## [0.10.0] - 2026-02-01

WGSL language features: local const, switch statements, and storage texture support.

### Added

#### WGSL Language Features
- **Local const declarations** — `const` inside function bodies with compile-time evaluation
- **Switch statements** — Full switch/case/default support with SPIR-V `OpSwitch` generation

#### Storage Texture Support
- **`ir.StorageFormat`** — 50+ texture formats (rgba8unorm, r32float, etc.)
- **`ir.StorageAccess`** — Access modes (read, write, read_write)
- **ImageType extension** — StorageFormat and StorageAccess fields for storage textures
- **WGSL parsing** — `texture_storage_2d<rgba8unorm, write>` syntax support
- **SPIR-V generation** — Correct `OpTypeImage` format decorations for storage images

#### SPIR-V Backend
- **ImageFormat constants** — All SPIR-V image format values
- **StorageFormatToImageFormat()** — IR to SPIR-V format conversion

### Changed
- Texture type parsing refactored to `parseTextureType()` with proper dimension/class detection
- Removed unused `textureDim()` function

## [0.9.0] - 2026-01-30

Sampler support, swizzle operations, and SPIR-V development tools.

### Added

#### Sampler Types
- `sampler` and `sampler_comparison` type support in WGSL lowerer
- Lazy sampler type registration (prevents spurious OpTypeSampler in shaders without textures)

#### Swizzle Support
- Full swizzle support via `OpVectorShuffle` in SPIR-V backend
- Handles all WGSL swizzle patterns (e.g., `.xyz`, `.rgba`, `.xxyy`)

#### Struct Member Bindings
- `Binding` field on `StructMember` for `@builtin`/`@location` on struct members
- `hasPositionBuiltin` validation for vertex shader struct returns

#### SPIR-V Development Tools
- `cmd/spvdis` — SPIR-V disassembler for debugging shader compilation (~480 LOC)
- `cmd/texture_compile` — Texture shader compile tool for testing (~95 LOC)

### Fixed

#### SPIR-V Backend
- **Block decoration** — Added `OpDecorate Block` for uniform/storage/push_constant struct types
  - Required by Vulkan VUID-StandaloneSpirv-Uniform-06676
- **Member offset ordering** — Fixed `emitTypes()` to run before struct member decorations
- **Pointer/value semantics** — Fixed entry point parameter handling for correct SPIR-V output

#### WGSL Lowerer
- **Uniform buffer alignment** — Proper alignment calculation for uniform buffer layout
- **Sampler registration** — Samplers now created on-demand instead of pre-registered

### Changed
- Extracted expression ref helpers to separate functions (fixes funlen linter)
- Removed unused code from SPIR-V backend

## [0.8.4] - 2026-01-10

Critical SPIR-V backend fix for Intel Vulkan driver compatibility.

### Fixed

#### SPIR-V Backend
- **Instruction ordering** — Fixed OpVariable declarations to appear before OpLoad instructions
  - SPIR-V spec requires all OpVariable at START of first block
  - Intel Iris Xe Graphics was rejecting shaders with incorrect ordering
  - Other drivers (NVIDIA, AMD) were more lenient but technically incorrect
- **Array access semantics** — Added OpLoad after OpAccessChain
  - OpAccessChain returns pointer, but consumers expect values
  - Fixed undefined behavior in array/struct member access

### Changed
- **Constant naming** — Renamed BuiltIn*Id constants to BuiltIn*ID (Go naming convention)
  - `BuiltInVertexId` → `BuiltInVertexID`
  - `BuiltInInstanceId` → `BuiltInInstanceID`
  - `BuiltInPrimitiveId` → `BuiltInPrimitiveID`
  - `BuiltInInvocationId` → `BuiltInInvocationID`
  - `BuiltInSampleId` → `BuiltInSampleID`
  - `BuiltInWorkgroupId` → `BuiltInWorkgroupID`
  - `BuiltInLocalInvocationId` → `BuiltInLocalInvocationID`
  - `BuiltInGlobalInvocationId` → `BuiltInGlobalInvocationID`

## [0.8.3] - 2026-01-04

Critical MSL backend fix for vertex shader position output.

### Fixed

#### MSL Backend
- **[[position]] attribute placement** — Fixed to emit on struct member instead of function signature
  - MSL requires `[[position]]` on struct member, not on function return type
  - Before: `vertex float4 vs_main(...) [[position]] { }` (invalid MSL)
  - After: `struct vs_main_Output { float4 member [[position]]; }; vertex vs_main_Output vs_main(...) { }` (valid MSL)
  - Matches behavior of original Rust naga implementation
- **Simple type output structs** — Now generates output struct for simple types with builtin bindings
- **Return statement handling** — Fixed return for simple type output structs

## [0.8.2] - 2026-01-04

MSL backend improvements for ARM64 macOS triangle rendering.

### Fixed

#### MSL Backend
- **Triangle shader compilation** — Fixed entry point output struct handling for vertex shaders
- **Return attribute handling** — Improved `@builtin(position)` and other return type attributes
- **Struct member emission** — Fixed struct field ordering and attribute placement

### Added
- **MSL backend tests** — Comprehensive test coverage for struct handling and entry points
- **xcrun integration tests** — Real Metal shader validation on macOS (skipped on other platforms)

### Changed
- Improved WGSL lowering for complex struct types
- Better error messages for unsupported shader features

### Contributors
- @ppoage — ARM64 macOS fixes and testing

## [0.8.1] - 2025-12-29

### Fixed

#### WGSL Lowering
- **clamp() built-in function** — Added missing `clamp` to math function map
  - Root cause: `getMathFunction()` was missing `clamp` → `ir.MathClamp` mapping
  - Caused "unknown function: clamp" error during shader compilation
  - Affected any WGSL shader using `clamp(value, min, max)`

### Added
- **Comprehensive math function tests** — `TestMathFunctions` covering all 12 WGSL built-in math functions
  - Tests: abs, min, max, clamp, sin, cos, tan, sqrt, length, normalize, dot, cross
  - Verifies correct IR generation for each function

## [0.8.0] - 2025-12-28

Code quality improvements and SPIR-V backend bug fixes.

### Fixed

#### SPIR-V Backend
- **sign() type checking** — Now correctly uses `SSign` for signed integers vs `FSign` for floats
- **atomicMin/Max signed vs unsigned** — Now correctly uses `OpAtomicSMin`/`OpAtomicSMax` for signed integers and `OpAtomicUMin`/`OpAtomicUMax` for unsigned

#### WGSL Frontend
- **Function resolution** — Added pre-registration pass for forward function references
- **Return type attributes** — Parser now correctly handles attributes on return types (e.g., `@builtin(position)`)

### Changed
- Removed dead `Write()` method from SPIR-V writer
- Removed unused `module` field from `spirv.Writer` struct
- Code cleanup in `hlsl/types.go` nolint directives

## [0.7.0] - 2025-12-28

HLSL backend for DirectX shader compilation (~8.8K new LOC).

### Added

#### HLSL Backend (DirectX)
- `hlsl/backend.go` — Public API: `Options`, `TranslationInfo`, `Compile()`
  - DXC-first strategy (Shader Model 6.0+)
  - FXC compatibility mode (Shader Model 5.1)
  - Vertex, fragment, and compute shader support
- `hlsl/writer.go` — HLSL code generation writer (~400 LOC)
- `hlsl/types.go` — Type generation (~500 LOC)
  - Scalars: float, half, double, int, uint, bool
  - Vectors: float2, float3, float4, int*, uint*
  - Matrices: float2x2, float3x3, float4x4
  - Structs with HLSL semantics
- `hlsl/expressions.go` — Expression code generation (~1100 LOC)
  - Literals, binary/unary operations
  - Access expressions (array, struct, swizzle)
  - 70+ HLSL intrinsic functions
  - Texture sampling: Sample, SampleLevel, SampleBias, SampleGrad, Gather
  - Derivatives: ddx, ddy, fwidth (coarse/fine variants)
- `hlsl/statements.go` — Statement code generation (~600 LOC)
  - Control flow (if, switch, loop, for)
  - GPU barriers (GroupMemoryBarrier, DeviceMemoryBarrier, AllMemoryBarrier)
  - Return, discard, break, continue
- `hlsl/storage.go` — Buffer and atomic operations (~500 LOC)
  - ByteAddressBuffer, RWByteAddressBuffer
  - StructuredBuffer<T>, RWStructuredBuffer<T>
  - cbuffer for uniforms
  - Atomics: InterlockedAdd, And, Or, Xor, Min, Max, Exchange, CompareExchange
- `hlsl/functions.go` — Entry point generation (~500 LOC)
  - Input/output structs with HLSL semantics (SV_Position, TEXCOORD, SV_Target)
  - `[numthreads(x,y,z)]` for compute shaders
  - Helper functions for safe math operations
- `hlsl/keywords.go` — HLSL reserved word escaping (200+ keywords)
- `hlsl/conv.go` — IR to HLSL type/semantic conversion
- `hlsl/namer.go` — Identifier mangling for HLSL compliance
- `hlsl/errors.go` — HLSL-specific error types
- `hlsl/shader_model.go` — Shader Model version handling
- `hlsl/bind_target.go` — Register binding management (b/t/s/u)

### Notes
- HLSL backend enables DirectX GPU rendering on Windows
- Supports DirectX 11 (SM 5.1) and DirectX 12 (SM 6.0+)
- Total: ~8800 lines of code

## [0.6.0] - 2025-12-25

GLSL backend for OpenGL shader compilation (~2.8K new LOC).

### Added

#### OpenGL Shading Language Backend
- `glsl/backend.go` — Public API: `Options`, `TranslationInfo`, `Compile()`
  - `GLSLVersion` configuration (GLSL 330, 400, 450, ES 300, ES 310)
  - Vertex, fragment, and compute shader support
- `glsl/writer.go` — GLSL code generation writer
- `glsl/types.go` — Type generation (~300 LOC)
  - Scalars: float, int, uint, bool
  - Vectors: vec2, vec3, vec4, ivec*, uvec*, bvec*
  - Matrices: mat2, mat3, mat4, mat2x3, etc.
  - Arrays with fixed size
  - Textures: sampler2D, sampler3D, samplerCube
- `glsl/expressions.go` — Expression code generation (~400 LOC)
  - Literals, binary/unary operations
  - Access expressions (array, struct, swizzle)
  - GLSL built-in function calls
- `glsl/statements.go` — Statement code generation (~300 LOC)
  - Variable declarations
  - Control flow (if, for, while, loop)
  - Assignments and function calls
- `glsl/functions.go` — Entry point generation (~400 LOC)
  - `void main()` with layout qualifiers
  - Vertex: `layout(location = N) in/out`
  - Fragment: `layout(location = N) out`
  - Compute: `layout(local_size_x/y/z)` workgroup size
- `glsl/keywords.go` — GLSL reserved word escaping (183 keywords)
- `glsl/backend_test.go` — Comprehensive unit tests (40+ tests)

### Changed
- README.md updated with GLSL backend documentation
- Architecture section now includes GLSL backend structure

### Notes
- GLSL backend enables OpenGL GPU rendering on all platforms
- Supports OpenGL 3.3+, OpenGL ES 3.0+
- Required by wgpu GLES backend for Linux/embedded platforms

## [0.5.0] - 2025-12-23

MSL backend for Metal shader compilation (~3.6K new LOC).

### Added

#### Metal Shading Language Backend
- `msl/backend.go` — Public API: `Options`, `TranslationInfo`, `Compile()`
- `msl/writer.go` — MSL code generation writer
- `msl/types.go` — Type generation (~400 LOC)
  - Scalars: float, half, int, uint, bool
  - Vectors: float2, float3, float4, etc.
  - Matrices: float2x2, float3x3, float4x4
  - Arrays with fixed size
  - Textures: texture2d, texture3d, texturecube
  - Samplers: sampler
- `msl/expressions.go` — Expression code generation (~600 LOC)
  - Literals, binary/unary operations
  - Access expressions (array, struct, swizzle)
  - Math function calls
- `msl/statements.go` — Statement code generation (~350 LOC)
  - Variable declarations
  - Control flow (if, for, while, loop)
  - Assignments and function calls
- `msl/functions.go` — Entry point generation (~500 LOC)
  - `[[vertex]]` for vertex shaders
  - `[[fragment]]` for fragment shaders
  - `[[kernel]]` for compute shaders
  - Stage input/output structs
- `msl/keywords.go` — MSL/C++ reserved word escaping
- `msl/backend_test.go` — Unit tests for MSL compilation

### Changed
- Pre-release check script now uses kolkov/racedetector (Pure Go, no CGO)
- Updated ecosystem: gogpu v0.5.0 (macOS Cocoa), wgpu v0.6.0 (Metal backend)

### Notes
- MSL backend enables Metal GPU rendering on macOS/iOS
- Required by wgpu v0.6.0 Metal backend

## [0.4.0] - 2025-12-12

Compute shader support with atomics, barriers, and developer experience improvements (~2K new LOC).

### Added

#### Compute Shader Infrastructure
- `wgsl/parser.go` — Access mode parsing for storage buffers
  - `var<storage, read>` — Read-only storage buffer
  - `var<storage, read_write>` — Read-write storage buffer
  - `var<workgroup>` — Workgroup shared memory
- `wgsl/lower.go` — Workgroup size extraction from `@workgroup_size` attribute
- `ir/ir.go` — `AtomicType` for `atomic<u32>` and `atomic<i32>`

#### Atomic Operations
- `wgsl/lower.go` — Atomic function lowering (~150 LOC)
  - `atomicAdd(&ptr, value)` — Atomic addition
  - `atomicSub(&ptr, value)` — Atomic subtraction
  - `atomicMin(&ptr, value)` — Atomic minimum
  - `atomicMax(&ptr, value)` — Atomic maximum
  - `atomicAnd(&ptr, value)` — Atomic bitwise AND
  - `atomicOr(&ptr, value)` — Atomic bitwise OR
  - `atomicXor(&ptr, value)` — Atomic bitwise XOR
  - `atomicExchange(&ptr, value)` — Atomic exchange
  - `atomicCompareExchangeWeak(&ptr, cmp, val)` — Compare and exchange
- `spirv/backend.go` — SPIR-V atomic emission (~100 LOC)
  - `OpAtomicIAdd`, `OpAtomicISub`, `OpAtomicAnd`, `OpAtomicOr`, `OpAtomicXor`
  - `OpAtomicUMin`, `OpAtomicUMax`, `OpAtomicExchange`, `OpAtomicCompareExch`
- `ir/expression.go` — `ExprAtomicResult` for atomic operation results

#### Workgroup Barriers
- `wgsl/lower.go` — Barrier function lowering
  - `workgroupBarrier()` — Synchronize workgroup threads
  - `storageBarrier()` — Memory barrier for storage buffers
  - `textureBarrier()` — Memory barrier for textures
- `spirv/backend.go` — `OpControlBarrier` emission with memory semantics

#### Address-of and Dereference Operators
- `wgsl/lower.go` — `&` and `*` operator handling
  - `&var` — Returns pointer (no-op for storage variables)
  - `*ptr` — Creates `ExprLoad` for dereferencing

#### Unused Variable Warnings
- `wgsl/lower.go` — Warning infrastructure (~50 LOC)
  - `Warning` type with message and source span
  - `LowerResult` struct containing module and warnings
  - `LowerWithWarnings()` API for accessing warnings
  - Variables prefixed with `_` are intentionally ignored
  - `checkUnusedVariables()` called after each function

#### Better Error Messages
- `wgsl/errors.go` — `SourceError` type with source location
- `wgsl/errors.go` — `FormatWithContext()` for pretty error display
- `wgsl/lower.go` — `LowerWithSource()` preserves source for errors

### Changed
- `spirv/spirv.go` — Added SPIR-V opcodes for atomics and barriers
- Total: 203 tests across all packages (+79 from v0.3.0)

### Fixed
- Type switch in `emitAtomic` now uses assignment form (gocritic fix)

## [0.3.0] - 2025-12-11

`let` type inference, array initialization, and texture sampling (~3K new LOC).

### Added

#### Type Inference for `let` Bindings
- `wgsl/lower.go` — `inferTypeFromExpression()` method (~80 LOC)
  - Supports inferring type from any expression
  - `let x = 1.0` → inferred f32
  - `let v = vec3(1.0)` → inferred vec3<f32>
  - `let n = normalize(v)` → inferred from function return type
- `wgsl/lower_type_inference_test.go` — 6 new tests

#### Array Initialization Syntax
- `wgsl/lower.go` — Array constructor handling (~50 LOC)
  - `array(1, 2, 3)` shorthand with inferred type and size
  - `array<f32, 3>(...)` explicit syntax
  - Element type inferred from first element
- Tests for array shorthand and vector arrays

#### Texture Sampling Operations
- `wgsl/lower.go` — Texture function lowering (~250 LOC)
  - `textureSample(t, s, coord)` — Basic sampling
  - `textureSampleBias(t, s, coord, bias)` — With LOD bias
  - `textureSampleLevel(t, s, coord, level)` — Specific mip level
  - `textureSampleGrad(t, s, coord, ddx, ddy)` — With derivatives
  - `textureLoad(t, coord, level)` — Direct texel load
  - `textureStore(t, coord, value)` — Write to storage texture
  - `textureDimensions(t)` — Get texture size
  - `textureNumLevels(t)` — Get mip count
  - `textureNumLayers(t)` — Get array layer count
- `spirv/backend.go` — SPIR-V image operations (~200 LOC)
  - `OpSampledImage` — Combine texture and sampler
  - `OpImageSampleImplicitLod` — textureSample
  - `OpImageSampleExplicitLod` — textureSampleLevel
  - `OpImageFetch` — textureLoad
  - `OpImageWrite` — textureStore
  - `OpImageQuerySize*` — textureDimensions
  - `OpImageQueryLevels` — textureNumLevels
  - Helper methods: `getSampledImageType()`, `emitVec4F32Type()`

### Changed
- `wgsl/lower.go` — `lowerLocalVar()` supports optional type with inference
- `wgsl/lower.go` — `isBuiltinConstructor()` includes "array"
- `wgsl/lower.go` — `lowerBuiltinConstructor()` handles array shorthand
- `naga_test.go` — Enabled `TestCompileWithMathFunctions` (was skipped)
- Total: 124 tests across all packages

### Fixed
- Array size now correctly uses pointer (`*uint32`) per IR definition
- SPIR-V OpImageFetch uses coordinate without sampler

## [0.2.0] - 2025-12-11

Type inference and SPIR-V backend improvements (~2K new LOC).

### Added

#### Type Inference System
- `ir/resolve.go` — Complete type inference engine (~500 LOC)
  - Resolves types for all 25+ expression kinds
  - Handles literals, constants, composites, binary/unary ops
  - Supports nested types (vectors, matrices, arrays, structs)
  - `TypeResolution` struct for dual handle/inline representation
- `ir/resolve_test.go` — 8 comprehensive unit tests

#### Type Deduplication
- `ir/registry.go` — Type registry for SPIR-V compliance (~100 LOC)
  - Ensures each unique type appears exactly once
  - Normalized type keys for structural equality
  - Supports all IR type kinds
- `ir/registry_test.go` — 18 unit tests

#### SPIR-V Backend Improvements
- Proper type resolution instead of placeholders
- Correct int/float/uint opcode selection:
  - `IAdd/ISub/IMul` vs `FAdd/FSub/FMul`
  - `SDiv/UDiv/FDiv` for signed/unsigned/float
  - `IEqual/SLessThan` vs `FOrdEqual/FOrdLessThan`
- `emitInlineType()` for temporary types
- Range-based iteration to avoid large struct copies

#### Testing
- `spirv/shader_test.go` — 10 end-to-end shader compilation tests
- `wgsl/lower_type_inference_test.go` — 3 integration tests
- `wgsl/deduplication_test.go` — Type deduplication tests
- Total: 67+ tests across all packages

### Changed
- `ir/ir.go` — Added `TypeResolution` struct and `ExpressionTypes` to `Function`
- `wgsl/lower.go` — Integrated type registry and expression type tracking
- `spirv/backend.go` — Uses real types from inference system (~350 lines changed)
- `ir/validate.go` — Range-based iteration for performance

### Fixed
- SPIR-V binary output now has correct type IDs for all expressions
- Comparison operators correctly return `bool` or `vec<bool>`
- Math functions select correct int vs float GLSL.std.450 instructions

## [0.1.0] - 2025-12-10

First stable release. Complete WGSL to SPIR-V compilation pipeline (~10K LOC).

### Added

#### Intermediate Representation (IR)
- `ir/expression.go` — 33 expression types (~520 LOC)
  - Literals (f32, f64, i32, u32, bool)
  - Binary/Unary operators (17 binary, 3 unary)
  - Access expressions (array, struct, swizzle)
  - Math functions (60+ supported)
  - Texture operations (sample, load, query)
- `ir/statement.go` — 16 statement types (~320 LOC)
  - Control flow (if, loop, switch, break, continue)
  - Memory operations (store, atomic)
  - Function calls
- `ir/validate.go` — Comprehensive IR validation (~750 LOC)
  - Type validation
  - Expression validation
  - Statement validation
  - Entry point validation

#### AST to IR Lowering
- `wgsl/lower.go` — AST → IR converter (~1050 LOC)
  - Type resolution (scalars, vectors, matrices, arrays, structs)
  - Built-in type recognition
  - Binding resolution (@builtin, @location, @group/@binding)
  - Expression lowering
  - Statement lowering

#### SPIR-V Backend
- `spirv/writer.go` — Binary module builder (~670 LOC)
  - SPIR-V header generation
  - Instruction encoding
  - String encoding with padding
- `spirv/backend.go` — IR → SPIR-V translator (~1500 LOC)
  - Type emission (all IR types)
  - Constant emission (scalars, composites)
  - Function emission
  - Expression emission (33 expression types)
  - Control flow (if, loop, break, continue)
  - 40+ built-in math functions via GLSL.std.450
  - Derivative functions (dpdx, dpdy, fwidth)
- `spirv/spirv.go` — SPIR-V constants and opcodes
  - 100+ opcodes
  - 81 GLSL.std.450 extended instructions

#### Public API
- `naga.go` — Public API (~160 LOC)
  - `Compile(source)` — One-function compilation
  - `CompileWithOptions(source, opts)` — Custom options
  - `Parse()`, `Lower()`, `Validate()`, `GenerateSPIRV()` — Individual stages

#### CLI Tool
- `cmd/nagac/main.go` — Command-line compiler
  - `-o` output file
  - `-debug` include debug names
  - `-validate` enable validation
  - `-version` show version

#### Tests
- `naga_test.go` — 7 integration tests
- `ir/validate_test.go` — 12 validation tests
- `spirv/backend_test.go` — Backend tests
- `spirv/writer_test.go` — Writer tests
- `wgsl/lower_test.go` — Lowering tests

### Changed
- Updated `.golangci.yml` with exclusions for compiler complexity
- Expanded `spirv/spirv.go` with full opcode set

---

[Unreleased]: https://github.com/gogpu/naga/compare/v0.22.12...HEAD
[0.22.12]: https://github.com/gogpu/naga/compare/v0.22.11...v0.22.12
[0.22.11]: https://github.com/gogpu/naga/compare/v0.22.10...v0.22.11
[0.22.10]: https://github.com/gogpu/naga/compare/v0.22.9...v0.22.10
[0.22.9]: https://github.com/gogpu/naga/compare/v0.22.8...v0.22.9
[0.22.8]: https://github.com/gogpu/naga/compare/v0.22.7...v0.22.8
[0.22.7]: https://github.com/gogpu/naga/compare/v0.22.6...v0.22.7
[0.22.6]: https://github.com/gogpu/naga/compare/v0.22.5...v0.22.6
[0.22.5]: https://github.com/gogpu/naga/compare/v0.22.4...v0.22.5
[0.22.4]: https://github.com/gogpu/naga/compare/v0.22.3...v0.22.4
[0.22.3]: https://github.com/gogpu/naga/compare/v0.22.2...v0.22.3
[0.22.2]: https://github.com/gogpu/naga/compare/v0.22.1...v0.22.2
[0.22.1]: https://github.com/gogpu/naga/compare/v0.22.0...v0.22.1
[0.22.0]: https://github.com/gogpu/naga/compare/v0.21.12...v0.22.0
[0.21.12]: https://github.com/gogpu/naga/compare/v0.21.11...v0.21.12
[0.21.11]: https://github.com/gogpu/naga/compare/v0.21.10...v0.21.11
[0.21.10]: https://github.com/gogpu/naga/compare/v0.21.9...v0.21.10
[0.21.9]: https://github.com/gogpu/naga/compare/v0.21.8...v0.21.9
[0.21.8]: https://github.com/gogpu/naga/compare/v0.21.7...v0.21.8
[0.21.7]: https://github.com/gogpu/naga/compare/v0.21.6...v0.21.7
[0.21.6]: https://github.com/gogpu/naga/compare/v0.21.5...v0.21.6
[0.21.5]: https://github.com/gogpu/naga/compare/v0.21.4...v0.21.5
[0.21.4]: https://github.com/gogpu/naga/compare/v0.21.3...v0.21.4
[0.21.3]: https://github.com/gogpu/naga/compare/v0.21.2...v0.21.3
[0.21.2]: https://github.com/gogpu/naga/compare/v0.21.1...v0.21.2
[0.21.1]: https://github.com/gogpu/naga/compare/v0.21.0...v0.21.1
[0.21.0]: https://github.com/gogpu/naga/compare/v0.20.5...v0.21.0
[0.20.5]: https://github.com/gogpu/naga/compare/v0.20.4...v0.20.5
[0.20.4]: https://github.com/gogpu/naga/compare/v0.20.3...v0.20.4
[0.20.3]: https://github.com/gogpu/naga/compare/v0.20.2...v0.20.3
[0.20.2]: https://github.com/gogpu/naga/compare/v0.20.1...v0.20.2
[0.20.1]: https://github.com/gogpu/naga/compare/v0.20.0...v0.20.1
[0.20.0]: https://github.com/gogpu/naga/compare/v0.19.1...v0.20.0
[0.19.1]: https://github.com/gogpu/naga/compare/v0.19.0...v0.19.1
[0.15.0]: https://github.com/gogpu/naga/compare/v0.14.8...v0.15.0
[0.14.8]: https://github.com/gogpu/naga/compare/v0.14.7...v0.14.8
[0.14.7]: https://github.com/gogpu/naga/compare/v0.14.6...v0.14.7
[0.14.6]: https://github.com/gogpu/naga/compare/v0.14.5...v0.14.6
[0.14.5]: https://github.com/gogpu/naga/compare/v0.14.4...v0.14.5
[0.14.4]: https://github.com/gogpu/naga/compare/v0.14.3...v0.14.4
[0.14.3]: https://github.com/gogpu/naga/compare/v0.14.2...v0.14.3
[0.14.2]: https://github.com/gogpu/naga/compare/v0.14.1...v0.14.2
[0.14.1]: https://github.com/gogpu/naga/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/gogpu/naga/compare/v0.13.1...v0.14.0
[0.13.1]: https://github.com/gogpu/naga/compare/v0.13.0...v0.13.1
[0.13.0]: https://github.com/gogpu/naga/compare/v0.12.1...v0.13.0
[0.12.1]: https://github.com/gogpu/naga/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/gogpu/naga/compare/v0.11.1...v0.12.0
[0.11.1]: https://github.com/gogpu/naga/compare/v0.11.0...v0.11.1
[0.11.0]: https://github.com/gogpu/naga/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/gogpu/naga/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/gogpu/naga/compare/v0.8.4...v0.9.0
[0.8.4]: https://github.com/gogpu/naga/compare/v0.8.3...v0.8.4
[0.8.3]: https://github.com/gogpu/naga/compare/v0.8.2...v0.8.3
[0.8.2]: https://github.com/gogpu/naga/compare/v0.8.1...v0.8.2
[0.8.1]: https://github.com/gogpu/naga/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/gogpu/naga/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/gogpu/naga/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/gogpu/naga/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/gogpu/naga/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/gogpu/naga/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/gogpu/naga/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/gogpu/naga/releases/tag/v0.2.0
[0.1.0]: https://github.com/gogpu/naga/releases/tag/v0.1.0
