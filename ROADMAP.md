# naga Roadmap

> **Pure Go Shader Compiler — WGSL to SPIR-V, MSL, GLSL, HLSL, and DXIL. Zero CGO.**
>
> Current: **v0.22.10** (December 2026) · Target: **v1.0.0** (December 2026)

---

## Vision

**naga** is the shader compiler foundation for the [GoGPU](https://github.com/gogpu) ecosystem. It compiles WGSL to every major GPU backend — Vulkan, Metal, OpenGL, DirectX 11/12, and DirectX 12 SM 6.x (DXIL) — in Pure Go with zero CGO.

Our goal: **the most complete, most tested, most portable shader compiler available outside of browser engines.** Not a toy, not a wrapper — a production compiler that powers real GPU applications (2D graphics, GUI toolkits, ML training, game engines).

### Core Principles

1. **Pure Go** — No CGO, easy cross-compilation, single binary deployment
2. **Six Backends** — SPIR-V (Vulkan), MSL (Metal), GLSL (OpenGL), HLSL (DirectX 11/12), DXIL (DirectX 12 SM 6.x)
3. **Spec Compliant** — W3C WGSL, Khronos SPIR-V, Metal Shading Language, HLSL, DXIL specifications
4. **Production-Ready** — Tested on real hardware (Intel, AMD, Apple Silicon), verified by external contributors
5. **Rust Naga Parity** — Structural golden-file parity with [Rust naga](https://github.com/gfx-rs/wgpu/tree/trunk/naga) across all text backends

### Who Uses naga

| Consumer | Use Case |
|----------|----------|
| [gogpu/wgpu](https://github.com/gogpu/wgpu) | Pure Go WebGPU — Vulkan, Metal, DX12, GLES, Software backends |
| [gogpu/gg](https://github.com/gogpu/gg) | 2D graphics — GPU SDF acceleration, Vello compute shaders |
| [gogpu/ui](https://github.com/gogpu/ui) | GUI toolkit — 22+ widgets, 4 themes, GPU-accelerated rendering |
| [born-ml/born](https://github.com/born-ml/born) | ML framework — GPU compute training (migrated from go-webgpu) |
| Flutter embedding (@georgebuilds) | Flutter Impeller on Pure Go GPU stack |

---

## Where We Are (v0.22.10)

**~386K lines of Go (scc), 6 backends. Every IR, SPIR-V, MSL, GLSL and HLSL output is compared with Rust naga's on its
172-shader WGSL corpus (gfx-rs/wgpu 14328f49); differences are recorded per output with a reason.**

| Backend | Rust comparison | Validation | Status |
|---------|-----------------|------------|--------|
| SPIR-V | instruction counts (exact comparison planned) | spirv-val in CI | Production |
| MSL | exact text | M3 Max Metal 3.1 verified | Production |
| GLSL | exact text | Version-aware binding (GL 3.3–4.6, ES 3.0–3.2) | Production |
| HLSL | exact text | SM 5.0 / SM 6.0 | Production |
| DXIL | — (Rust naga has no DXIL backend) | 236/267 entry points IDxcValidator, 113/177 DXC golden (Rust naga corpus at gfx-rs/wgpu 14328f49 and own corpus) | Experimental |
| Go Native SIMD | — (no Rust counterpart) | — | Planned pre-v1.0 (ADR-004, FEAT-GOSIMD-001): IR → generated Go code using `goexperiment.simd` (SoA, a scalar fallback under `//go:build !goexperiment.simd`) as the fast path of the Pure Go software backend, which keeps its SPIR-V interpreter as the fallback; the runtime lives in gogpu/wgpu, the codegen here |
| IR | types, expressions, statements | — | Production |

---

## Roadmap to v1.0.0 (December 2026)

### Phase 1: API Stability (July 2026)

**Goal: stable public API contract — no breaking changes after this phase.**

| Task | Priority | Status | Description |
|------|----------|--------|-------------|
| ARCH-001: Internal packages | P1 | ✅ Done (v0.21.0) | Implementations in `internal/`; one `Compile` per backend, shared `backend` options, public `valid` package |
| API review + freeze | P1 | Review done (v0.21.0) | One API in Rust naga's shape with safe zero values; the freeze is v1.0 |
| Deprecation pass | P1 | Superseded | Breaking changes before v1.0 ship directly, with a migration table (CHANGELOG 0.21.0) |
| `go doc` audit | P2 | Planned | Every exported symbol has clear godoc, every package has doc.go |

### Phase 2: Test Coverage (August–September 2026)

**Goal: 80%+ per-package coverage — awesome-go requirement.**

| Task | Priority | Status | Description |
|------|----------|--------|-------------|
| Coverage wave 5+ | P1 | Planned | wgsl 65%→80%, msl 64%→80%, hlsl 71%→80% |
| DXIL downstream corpus | P2 | In Progress | gg's production shaders vendored and validated in CI; born and ui next |
| DXIL differential testing | P2 | Planned | naga WGSL→DXIL vs naga WGSL→HLSL→DXC→DXIL roundtrip |
| Native Go fuzzing | P2 | Planned | `testing/F` fuzzing for WGSL parser and all backends |
| WebGPU CTS integration | P3 | Planned | Test against WebGPU Conformance Test Suite shaders |

### Phase 3: DXIL Graduation (September–October 2026)

**Goal: DXIL backend from experimental to production — 100% IDxcValidator, 80%+ DXC golden parity.**

| Task | Priority | Status | Description |
|------|----------|--------|-------------|
| IDxcValidator: whole corpus | P1 | 236/267 | 13 entry points fail validation, 17 do not compile yet (counted per entry point of the Rust and own corpora) |
| DXC golden parity 80%+ | P1 | 113/177 (64%) | Structural match with DXC roundtrip output |
| DXIL optimization passes | P2 | Done (5 passes) | DCE, SROA, mem2reg, inlining, strength reduction |
| Microsoft IDxcValidator AV issue | P2 | On hold | Re-check before filing: P1-DXIL-101 (v0.21.3) found a crash source in our own validator wrapper (blob on a moving goroutine stack) |
| SM 7.0 SPIR-V readiness | P3 | Monitoring | Microsoft adopting SPIR-V for SM 7.0 — our SPIR-V backend is the long-term path |

### Phase 4: Hardening & Polish (November 2026)

**Goal: fix remaining edge cases, finalize documentation.**

| Task | Priority | Status | Description |
|------|----------|--------|-------------|
| SPIR-V structural parity | P2 | 87/93 | 6 allow-listed (3 ahead of Rust: workgroup layout-free types) |
| SPV-008 runtime residual | P2 | Workaround in gg | Nested for-loops/if-else incorrect runtime results despite valid SPIR-V |
| Shared optimization passes | P3 | DXIL-only now | Lift DCE/SROA/mem2reg to IR level for all backends |
| Documentation finalization | P1 | In Progress | ARCHITECTURE.md, CONTRIBUTING.md and the migration table updated for v0.21.0; `go doc` audit next |

### Input Frontends (in the v1.0 scope)

**Goal: any input, any output — the frontends share one IR and one combined-sampler / binding model.**

| Frontend | Priority | Status | Description |
|----------|----------|--------|-------------|
| SPIR-V input | P1 | Phases 1-3 complete in v0.22.0; stores through a row-major member translated (P3-SPVIN-007) | `spirv.Parse` reads a binary into IR: types, constants, decorations, globals, control flow, calls, images and sampling, atomics, subgroups, the combined image sampler split, entry-point wrappers, row-major matrix members with their reads and stores, and the Coherent/Volatile memory decorations. `nagac -from-spirv` turns a binary into SPIR-V, MSL, HLSL or GLSL. Ported from Rust naga's `front/spv` |
| GLSL input | P2 | Phases 0–5, `textureQueryLod`, the subgroup built-in variables and the subgroup elect and all-equal builtins shipped; the declaration rules of P2-GLSLIN-023..026 enforced (preview: some subgroup forms refused) | `glsl.Parse` reads GLSL into IR: Vulkan GLSL 440/450/460 and the GL 3.30 core / ES 3.00 dialects — its own preprocessor and parser, interface blocks with std140/std430 layouts, storage images, specialization constants, the builtin catalogue with the image and sampling surface (texture gather, image queries, the level-of-detail query `textureQueryLod`), the barrier family, the atomic families (memory and image atomics, compare-exchange included) and the subgroup builtins (the vote, ballot, elect, shuffle, quad and arithmetic families), the combined image sampler split, and for a source without `layout(binding)` one binding counter per group with `ParseOptions.ResourceBindings`; a GL 3.30 core or ES 3.00 source's plain uniforms are collected into one generated std140 block reported by `ParseInfo.DefaultBlock`; each dialect's feature gates, ES precision rules and `#extension` matrix follow the Khronos specifications with glslang as the recorded cross-check. MSL and HLSL output matches Rust naga's `naga-cli` on the vendored corpus with every difference recorded (NAGA-FEAT-002) |
| Slang input | P2 | Planned (Phase 1 pre-v1.0) | HLSL subset ("HLSL with import", ~80% of real Slang shaders), a native Pure Go parser — no C++ FFI, no `slangc` dependency — 30–40K lines (ADR-075); Slang adoption 34% in the Khronos 2026 survey. It reuses the GLSL frontend's C-like parser, overload resolution and preprocessor. Phase 2 (generics monomorphization) is additive after v1.0 |

### v1.0.0 Release (December 2026)

**Goal: stable, documented, 80%+ tested, production-proven shader compiler.**

| Milestone | Status | Notes |
|-----------|--------|-------|
| Complete Rust naga parity | In Progress | Corpus synced to gfx-rs/wgpu 14328f49; every difference recorded per output with a reason |
| SPIR-V binary validation 100% | In Progress | spirv-val in CI, also in the Vulkan environments; 5 corpus shaders do not compile to SPIR-V yet (recorded as unsupported) |
| DXIL backend production-ready | In Progress | 236/267 entry points IDxcValidator, GPU readback on Intel and NVIDIA; target: whole corpus |
| API stability guarantee | Planned | Semantic versioning contract, Phase 1 |
| Test coverage 80%+ | Planned | awesome-go requirement, Phase 2 |
| Performance benchmarks published | ✅ Done | 46 benchmarks, −32% allocs, −34% bytes |
| Comprehensive documentation | In Progress | ARCHITECTURE.md, CONTRIBUTING.md, pkg.go.dev |
| Real-world validation | ✅ Done | gg, ui, born-ml, Quake (ironwail-go), Flutter embedding |

---

## Future Directions (post-v1.0)

### New Frontends

| Frontend | Priority | Description |
|----------|----------|-------------|
| **WGSL output** | Medium | IR → WGSL printer. Roundtrip testing, shader formatting/normalization |

The SPIR-V and GLSL input frontends are in the v1.0 scope: see "Input frontends" above.

### Tooling & Developer Experience

| Feature | Priority | Description |
|---------|----------|-------------|
| **Source maps** | Medium | Debug info mapping SPIR-V/DXIL instructions back to WGSL source locations |
| **LSP integration** | Medium | Language server protocol for WGSL editor support (syntax, diagnostics, hover) |
| **Shader minification** | Low | Remove debug names, compact identifiers for production builds |
| **WGSL formatter** | Low | Canonical formatting (like `gofmt` for WGSL) |

### Ecosystem Integration

| Integration | Description |
|-------------|-------------|
| **gogpu/compute** | GPU compute abstraction (shader cache, pipeline cache, buffer pool) — naga as shader compiler |
| **gogpu/editor** | Code editor widget — WGSL syntax highlighting powered by naga lexer |
| **WebGPU CTS** | Conformance testing against W3C WebGPU test suite |

---

## Non-Goals

- **Runtime compilation** — naga is ahead-of-time only (compile-time shader compilation)
- **Shader reflection** — use SPIR-V reflection tools (spirv-cross, spirv-reflect)
- **GLSL/HLSL as primary input** — WGSL is the primary language; other frontends are future/optional
- **LLVM dependency** — DXIL backend generates LLVM 3.7 bitcode directly, no LLVM library needed

---

## Architecture

```
                      WGSL Source
                           │
                           ▼
                   ┌───────────────┐
                   │  wgsl/lexer   │
                   │  wgsl/parser  │
                   └───────┬───────┘
                           │ AST
                           ▼
                   ┌───────────────┐
                   │  wgsl/lower   │
                   └───────┬───────┘
                           │ IR
                           ▼
                   ┌───────────────┐
                   │  ir/validate  │
                   │  ir/resolve   │
                   └───────┬───────┘
                           │
        ┌──────────┬───────┼───────┬──────────┐
        ▼          ▼       ▼       ▼          ▼
   ┌─────────┐ ┌──────┐ ┌──────┐ ┌──────┐ ┌──────┐
   │  spirv/ │ │ msl/ │ │ glsl/│ │ hlsl/│ │ dxil/│
   └────┬────┘ └───┬──┘ └───┬──┘ └───┬──┘ └───┬──┘
        │          │        │        │         │
        ▼          ▼        ▼        ▼         ▼
     SPIR-V      MSL      GLSL    HLSL      DXIL
    (Vulkan)   (Metal)  (OpenGL) (DX11/12) (DX12 SM6)
```

---

## Released Versions

| Version | Date | Highlights |
|---------|------|------------|
| **v0.18.0** | 2026-07 | Unified validator with capabilities (ADR-002, #85), Rust naga architecture parity |
| **v0.17.16** | 2026-07 | MSL 64-bit atomic validation (PR #82, @besmpl), swizzle parenthesization fix (#83) |
| **v0.17.15** | 2026-06 | MSL function-scope workgroup vars (PR #77, @georgebuilds), per-EP zero-init filtering |
| **v0.17.14** | 2026-06 | GLSL version-aware binding, UniformInfo reflection, Codecov OIDC (BUG-GLES-005) |
| **v0.17.13** | 2026-05 | DXIL PHI node ordering fix, coverage waves 3-4, ~60% overall |
| **v0.17.12** | 2026-05 | ARCH-001 internal packages refactor, 13 panics→errors |
| **v0.16.4** | 2026-04 | GLSL workgroup zero-init per-element loop |
| **v0.16.2** | 2026-04 | HLSL 72/72 parity (100%), ForceLoopBounding |
| **v0.16.1** | 2026-04 | 164/164 spirv-val pass (100%), +45 SPIR-V fixes |
| **v0.15.0** | 2026-03 | ALL 5 backends 100% Rust parity (IR/SPIR-V/MSL/GLSL/HLSL) |
| **v0.13.1** | 2026-02 | SPIR-V OpArrayLength fix, 68 benchmarks, −32% allocs |
| **v0.1.0** | 2025-12 | Initial release (~10K LOC) |

→ **See [CHANGELOG.md](CHANGELOG.md) for detailed release notes**

---

## Contributing

We welcome contributions! Current priority areas:

1. **MSL/Metal testing** — real hardware verification on Apple Silicon
2. **Test coverage** — help reach 80%+ per-package (see [CONTRIBUTING.md](CONTRIBUTING.md))
3. **DXIL parity** — DXC golden diff reduction
4. **Real-world shaders** — test cases from production applications
5. **Documentation** — improve docs, examples, tutorials

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

---

## License

MIT License — see [LICENSE](LICENSE) for details.
