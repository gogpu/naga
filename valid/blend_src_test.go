// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package valid_test

import (
	"fmt"
	"testing"

	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/valid"
)

// Card P2-VALID-005: the @blend_src struct rules. Rust naga checks them in
// two layers — the struct definition (valid/type.rs:710-884) and the entry
// point use (valid/interface.rs:866-896) — and Go naga checked only the
// capability, so an invalid dual-source struct compiled and reached MSL.

// blendSrcStruct lowers src and returns the handle of the struct named name.
func blendSrcStruct(t *testing.T, src, name string) (*ir.Module, ir.TypeHandle) {
	t.Helper()
	m, err := lowerWGSLNoFatal(src)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	for i := range m.Types {
		if m.Types[i].Name != name {
			continue
		}
		if _, ok := m.Types[i].Inner.(ir.StructType); ok {
			return m, ir.TypeHandle(i)
		}
	}
	t.Fatalf("struct %q not found", name)
	return nil, 0
}

// TestBlendSrcIncompleteRejected: a struct naming only one blend source is
// Rust's IncompleteBlendSrcUsage (valid/type.rs:872-883).
func TestBlendSrcIncompleteRejected(t *testing.T) {
	m, h := blendSrcStruct(t, `enable dual_source_blending;
struct O { @location(0) @blend_src(0) a: vec4f }
@fragment fn f() -> O { return O(vec4f(1.0)); }`, "O")

	want := fmt.Sprintf("Type [%d] 'O' is invalid: Invalid `@blend_src` structure: "+
		"`@blend_src` structure must specify two sources. "+
		"Found `@blend_src(0)` but not `@blend_src(1)`.", h)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcWithOtherBindingsRejected: with @blend_src members present,
// @location may appear only on those members (valid/type.rs:838-844).
func TestBlendSrcWithOtherBindingsRejected(t *testing.T) {
	m, h := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(0) @blend_src(0) a: vec4f,
    @location(0) @blend_src(1) b: vec4f,
    @location(1) c: vec4f,
}
@fragment fn f() -> O { return O(vec4f(1.0), vec4f(1.0), vec4f(1.0)); }`, "O")

	want := fmt.Sprintf("Type [%d] 'O' is invalid: Invalid `@blend_src` structure: "+
		"Structure using `@blend_src` may not specify `@location` on any other members. "+
		"Found a binding at `@location(1)`.", h)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcTypeMismatchRejected: both sources must have one type
// (valid/type.rs:847-855).
func TestBlendSrcTypeMismatchRejected(t *testing.T) {
	m, h := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(0) @blend_src(0) a: vec4f,
    @location(0) @blend_src(1) b: vec2f,
}
@fragment fn f() -> O { return O(vec4f(1.0), vec2f(1.0)); }`, "O")

	members := m.Types[h].Inner.(ir.StructType).Members
	want := fmt.Sprintf("Type [%d] 'O' is invalid: Invalid `@blend_src` structure: "+
		"Both `@blend_src` structure members must have the same type. "+
		"`blend_src(0)` has type [%d] and `blend_src(1)` has type [%d].",
		h, members[0].Type, members[1].Type)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcFragmentArgumentRejected: a blend-src struct is an output only,
// Rust's InvalidInputAttributeInStage (valid/interface.rs:879-885).
func TestBlendSrcFragmentArgumentRejected(t *testing.T) {
	m, _ := blendSrcStruct(t, `enable dual_source_blending;
struct S {
    @location(0) @blend_src(0) a: vec4f,
    @location(0) @blend_src(1) b: vec4f,
}
@fragment fn f(s: S) -> @location(0) vec4f { return s.a; }`, "S")

	const want = `entry point "f": argument 0: ` +
		`The attribute "blend_src" is only valid as an output for stage Fragment`
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcVertexOutputRejected: a blend-src struct is a fragment value,
// Rust's InvalidAttributeInStage (valid/interface.rs:873-878).
func TestBlendSrcVertexOutputRejected(t *testing.T) {
	m, _ := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(0) @blend_src(0) a: vec4f,
    @location(0) @blend_src(1) b: vec4f,
}
@vertex fn vs() -> O { return O(vec4f(0.0), vec4f(1.0)); }`, "O")

	const want = `entry point "vs": result: The attribute "blend_src" is not valid for stage Vertex`
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcFragmentOutputAccepted is the counter-case: two I/O-shareable
// sources of one type at location 0 in a fragment output stay valid.
func TestBlendSrcFragmentOutputAccepted(t *testing.T) {
	m, _ := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(0) @blend_src(0) a: vec4f,
    @location(0) @blend_src(1) b: vec4f,
}
@fragment fn f() -> O { return O(vec4f(1.0), vec4f(2.0)); }`, "O")

	expectValid(t, m, valid.Options{Capabilities: valid.CapAll})
}

// TestBlendSrcOffLocationRejected: a blend source anywhere but location 0,
// or an index above 1, is Rust's InvalidBlendSrcIndex (valid/type.rs:726-733).
func TestBlendSrcOffLocationRejected(t *testing.T) {
	m, h := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(1) @blend_src(0) a: vec4f,
    @location(0) @blend_src(1) b: vec4f,
}
@fragment fn f() -> O { return O(vec4f(1.0), vec4f(2.0)); }`, "O")

	want := fmt.Sprintf("Type [%d] 'O' is invalid: Invalid `@blend_src` structure: "+
		"`@blend_src` can only be used at location 0, indices 0 and 1. Found `@location(1) @blend_src(0)`.", h)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcDuplicateSourceRejected: the same index twice is Rust's
// BindingCollisionBlendSrc (valid/type.rs:735-741).
func TestBlendSrcDuplicateSourceRejected(t *testing.T) {
	m, h := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(0) @blend_src(0) a: vec4f,
    @location(0) @blend_src(0) b: vec4f,
}
@fragment fn f() -> O { return O(vec4f(1.0), vec4f(2.0)); }`, "O")

	want := fmt.Sprintf("Type [%d] 'O' is invalid: Invalid `@blend_src` structure: "+
		"Multiple bindings use the same `blend_src` 0", h)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcSecondOnlyRejected: only @blend_src(1) present is the other
// half of Rust's IncompleteBlendSrcUsage (valid/type.rs:872-883).
func TestBlendSrcSecondOnlyRejected(t *testing.T) {
	m, h := blendSrcStruct(t, `enable dual_source_blending;
struct O { @location(0) @blend_src(1) b: vec4f }
@fragment fn f() -> O { return O(vec4f(1.0)); }`, "O")

	want := fmt.Sprintf("Type [%d] 'O' is invalid: Invalid `@blend_src` structure: "+
		"`@blend_src` structure must specify two sources. "+
		"Found `@blend_src(1)` but not `@blend_src(0)`.", h)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBlendSrcNotShareableRejected: the two sources must be one I/O-shareable
// type; a matrix is not (valid/type.rs:856-864, NotIOShareableType).
func TestBlendSrcNotShareableRejected(t *testing.T) {
	m, _ := blendSrcStruct(t, `enable dual_source_blending;
struct O {
    @location(0) @blend_src(0) a: mat2x2f,
    @location(0) @blend_src(1) b: mat2x2f,
}
@fragment fn f() -> O { return O(mat2x2f(), mat2x2f()); }`, "O")

	matrix := ir.TypeHandle(len(m.Types))
	for i := range m.Types {
		if _, ok := m.Types[i].Inner.(ir.MatrixType); ok {
			matrix = ir.TypeHandle(i)
			break
		}
	}
	want := fmt.Sprintf("Invalid `@blend_src` structure: The type [%d] cannot be used for user-defined "+
		"entry point inputs or outputs. Only numeric scalars and vectors are allowed.", matrix)
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}
