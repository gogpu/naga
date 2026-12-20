// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package msl_test

import (
	"strings"
	"testing"

	"github.com/gogpu/naga/backend"
	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/msl"
	"github.com/gogpu/naga/spirv"
	"github.com/gogpu/naga/wgsl"
)

const spirvFrontendGlobalsShader = `
@group(0) @binding(0) var<uniform> color: vec4<f32>;
@group(0) @binding(1) var tex: texture_2d<f32>;
@group(0) @binding(2) var samp: sampler;

struct VertexOutput {
    @builtin(position) position: vec4<f32>,
    @location(0) tint: vec4<f32>,
}

@vertex
fn vs(@builtin(vertex_index) i: u32) -> VertexOutput {
    return VertexOutput(vec4<f32>(f32(i), 0.0, 0.0, 1.0), color);
}

@fragment
fn fs(in: VertexOutput) -> @location(0) vec4<f32> {
    return in.tint * textureSample(tex, samp, in.tint.xy);
}
`

// TestSPIRVFrontendEntryPointGlobals: naga's SPIR-V frontend, as Rust's,
// gives every function an expression for every global, whether it uses the
// global or not. An entry point still takes only the resources it uses, as
// Rust naga's writer goes by the function's ModuleInfo uses, so each entry
// point's map needs only its own: Rust wgpu-hal's Metal device maps a
// resource only into the stages its layout entry is visible to.
func TestSPIRVFrontendEntryPointGlobals(t *testing.T) {
	m, _, err := wgsl.Parse(spirvFrontendGlobalsShader, wgsl.ParseOptions{})
	if err != nil {
		t.Fatalf("wgsl: %v", err)
	}
	words, _, err := spirv.Compile(m, spirv.Options{})
	if err != nil {
		t.Fatalf("spirv.Compile: %v", err)
	}
	parsed, _, err := spirv.Parse(words, spirv.ParseOptions{KeepCoordinateSpace: true})
	if err != nil {
		t.Fatalf("spirv.Parse: %v", err)
	}

	slot := func(n uint8) *uint8 { return &n }
	resources := map[string]msl.EntryPointResources{
		"vs": {Resources: map[ir.ResourceBinding]msl.BindTarget{{Group: 0, Binding: 0}: {Buffer: slot(0)}}},
		"fs": {Resources: map[ir.ResourceBinding]msl.BindTarget{
			{Group: 0, Binding: 1}: {Texture: slot(0)},
			{Group: 0, Binding: 2}: {Sampler: &msl.BindSamplerTarget{Slot: 0}},
		}},
	}
	for _, c := range []struct {
		stage  ir.ShaderStage
		name   string
		has    string
		hasNot string
	}{
		{ir.StageVertex, "vs", "[[buffer(0)]]", "[[texture(0)]]"},
		{ir.StageFragment, "fs", "[[texture(0)]]", "[[buffer(0)]]"},
	} {
		code, _, err := msl.Compile(parsed, msl.Options{
			PerEntryPointMap: resources,
			EntryPoint:       &backend.EntryPointSelector{Stage: c.stage, Name: c.name},
		})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !strings.Contains(code, c.has) || strings.Contains(code, c.hasNot) {
			t.Errorf("%s: want %s and no %s as arguments:\n%s", c.name, c.has, c.hasNot, code)
		}
	}
}
