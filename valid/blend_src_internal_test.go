// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package valid

// White-box tests for the defensive branches of the @blend_src validation
// (card P2-VALID-005): the stage debug names used in the error texts, the
// out-of-range member type handle guard, and the location-0 collision arm of
// the interface branch. The last one is unreachable through the IR flow — a
// blend-src struct is a single result and its members are not walked — but it
// mirrors Rust's BindingCollision check (valid/interface.rs:882-886), so it
// is exercised directly instead of being dropped.

import (
	"testing"

	"github.com/gogpu/naga/ir"
)

// blendSrcIndex returns a pointer to a blend source index for bindings.
func blendSrcIndex(v uint32) *uint32 { return &v }

// TestStageDebugNames pins the Rust Debug names the @blend_src error texts
// carry (valid/interface.rs InvalidAttributeInStage/InvalidInputAttributeInStage).
func TestStageDebugNames(t *testing.T) {
	cases := []struct {
		stage ir.ShaderStage
		want  string
	}{
		{ir.StageVertex, "Vertex"},
		{ir.StageTask, "Task"},
		{ir.StageMesh, "Mesh"},
		{ir.StageFragment, "Fragment"},
		{ir.StageCompute, "Compute"},
		{ir.ShaderStage(99), "ShaderStage(99)"},
	}
	for _, c := range cases {
		if got := stageDebug(c.stage); got != c.want {
			t.Errorf("stageDebug(%d) = %q, want %q", int(c.stage), got, c.want)
		}
	}
}

// TestValidateBlendSrcStructInvalidMemberType: a member whose type handle is
// out of range makes the check return without a blend error and without
// panicking; the member checks report the bad handle, as the comment says.
func TestValidateBlendSrcStructInvalidMemberType(t *testing.T) {
	loc0 := ir.Binding(ir.LocationBinding{Location: 0, BlendSrc: blendSrcIndex(0)})
	loc1 := ir.Binding(ir.LocationBinding{Location: 0, BlendSrc: blendSrcIndex(1)})
	st := ir.StructType{Members: []ir.StructMember{
		{Binding: &loc0, Type: 99},
		{Binding: &loc1, Type: 99},
	}}
	m := &ir.Module{Types: []ir.Type{{Name: "O", Inner: st}}}
	v := &validator{module: m, capabilities: CapAll}
	v.validateBlendSrcStruct(0, st)
	if len(v.errors) != 0 {
		t.Errorf("errors = %v, want none (the member checks report the bad handle)", v.errors)
	}
	if v.blendSrcTypes[0] {
		t.Error("a struct with out-of-range member types must not be marked blend-src")
	}
}

// TestValidateVaryingBlendSrcLocationCollision covers the location-0
// collision arm of the blend-src interface branch directly.
func TestValidateVaryingBlendSrcLocationCollision(t *testing.T) {
	loc := ir.Binding(ir.LocationBinding{Location: 0, BlendSrc: blendSrcIndex(0)})
	st := ir.StructType{Members: []ir.StructMember{{Binding: &loc, Type: 0}}}
	m := &ir.Module{Types: []ir.Type{
		{Inner: ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}},
		{Name: "O", Inner: st},
	}}
	v := &validator{
		module:        m,
		capabilities:  CapAll,
		blendSrcTypes: map[ir.TypeHandle]bool{1: true},
		locationMask:  map[uint32]bool{0: true},
	}
	ep := &ir.EntryPoint{Name: "f", Stage: ir.StageFragment}
	v.validateVarying(ep, "result", 1, nil, true)
	const want = `entry point "f": result: Multiple bindings at location 0 are present`
	if len(v.errors) != 1 || v.errors[0].Message != want {
		t.Errorf("errors = %v, want exactly %q", v.errors, want)
	}
}
