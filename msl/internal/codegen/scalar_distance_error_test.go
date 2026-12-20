// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package codegen

import (
	"strings"
	"testing"

	"github.com/gogpu/naga/ir"
)

// TestScalarDistanceOperandError: an operand of a scalar distance or length
// that the writer cannot write fails the compile instead of leaving a partial
// abs( call in the output.
func TestScalarDistanceOperandError(t *testing.T) {
	const src = `
@group(0) @binding(0) var<storage, read_write> out: array<f32, 4>;
@compute @workgroup_size(1) fn main() {
    out[0] = %s;
}`
	for _, tc := range []struct{ name, call string }{
		{"distance, first operand", "distance(out[1] + 1.0, out[2])"},
		{"distance, second operand", "distance(out[1], out[2] + 1.0)"},
		{"length", "length(out[1] + 1.0)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			module := lowerWGSLForTest(t, strings.Replace(src, "%s", tc.call, 1))
			f32 := -1
			for i, ty := range module.Types {
				if s, ok := ty.Inner.(ir.ScalarType); ok && s.Kind == ir.ScalarFloat && s.Width == 4 {
					f32 = i
				}
			}
			if f32 < 0 {
				t.Fatal("f32 type not found")
			}
			fn := &module.EntryPoints[0].Function
			replaced := false
			for i := range fn.Expressions {
				if bin, ok := fn.Expressions[i].Kind.(ir.ExprBinary); ok && bin.Op == ir.BinaryAdd {
					// A scalar kind this backend never writes inline: its error must surface.
					fn.Expressions[i].Kind = ir.ExprWorkGroupUniformLoadResult{Ty: ir.TypeHandle(f32)}
					replaced = true
				}
			}
			if !replaced {
				t.Fatal("operand expression not found")
			}
			err := compileMSLError(t, module, DefaultOptions())
			if !strings.Contains(err.Error(), "unsupported expression kind") {
				t.Fatalf("error %q, want the operand's error", err)
			}
		})
	}
}
