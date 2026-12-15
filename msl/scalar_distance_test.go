// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package msl_test

import (
	"regexp"
	"testing"

	"github.com/gogpu/naga/msl"
	"github.com/gogpu/naga/wgsl"
)

// TestScalarDistanceAndLength: MSL's distance() and length() have vector
// overloads only, so a scalar call fails to compile as ambiguous. Scalars
// are written as abs(a - b) and abs(a), as Rust naga does (back/msl/writer.rs,
// Mf::Distance and Mf::Length if scalar_argument), with a binary or ternary
// operand of a - b in parentheses; vectors keep the builtins.
func TestScalarDistanceAndLength(t *testing.T) {
	const src = `
@group(0) @binding(0) var<storage, read_write> out: array<f32, 8>;
@group(0) @binding(1) var<storage, read> v: array<vec3<f32>, 2>;
@compute @workgroup_size(1) fn main() {
    out[0] = distance(out[1], out[2]);
    out[1] = length(out[3]);
    out[2] = distance(v[0], v[1]);
    out[3] = length(v[0]);
    out[4] = distance(out[5], out[6] + out[7]);
    out[5] = distance(select(out[6], out[7], out[4] > 0.0), out[3]);
}`
	module, _, err := wgsl.Parse(src, wgsl.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := msl.Compile(module, msl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`metal::abs\(_e\d+ - _e\d+\)`,
		`metal::abs\(_e\d+\)`,
		`metal::distance\(_e\d+, _e\d+\)`,
		`metal::length\(_e\d+\)`,
		`metal::abs\(_e\d+ - \(_e\d+ \+ _e\d+\)\)`,
		`metal::abs\(\(\(_e\d+ > 0\.0\) \? _e\d+ : _e\d+\) - _e\d+\)`,
	} {
		if !regexp.MustCompile(want).MatchString(got) {
			t.Errorf("output lacks %s:\n%s", want, got)
		}
	}
	if n := len(regexp.MustCompile(`metal::(distance|length)\(`).FindAllString(got, -1)); n != 2 {
		t.Errorf("%d calls of metal::distance or metal::length, want 2 (the vector ones):\n%s", n, got)
	}
}
