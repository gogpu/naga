package codegen

import (
	"regexp"
	"testing"

	"github.com/gogpu/naga/glsl"
	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/valid"
)

// TestStd140ScalarArrayStride: std140 puts the elements of a float or vec2
// array in a uniform block 16 bytes apart. A Metal float[2] or float2[2] has
// them 4 or 8 apart, which put every later member at the wrong offset, so the
// elements are padded to the stride and reached through .value. A vec3 array
// already has a stride of 16 in Metal and stays unpadded.
func TestStd140ScalarArrayStride(t *testing.T) {
	m, _, err := glsl.Parse(`#version 450
layout(std140, set = 0, binding = 0) uniform U { float w[2]; vec2 v[2]; vec3 c[2]; float after; } u;
layout(location = 0) out vec4 o;
void main() {
    int i = int(gl_FragCoord.x);
    o = vec4(u.w[0] + u.w[i], u.v[i].y, u.c[1].z, u.after);
}`, glsl.ParseOptions{Stage: ir.StageFragment})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := valid.Validate(m, valid.Options{Capabilities: valid.CapAll}); err != nil {
		t.Fatal(err)
	}
	code := compileModule(t, m)

	mustContainMSL(t, code, "struct { float value; char _pad[12]; } inner[2];")
	mustContainMSL(t, code, "struct { metal::float2 value; char _pad[8]; } inner[2];")
	mustContainMSL(t, code, "metal::float3 inner[2];")
	mustContainMSL(t, code, "u.w.inner[0].value")
	mustContainMSL(t, code, "u.c.inner[1];")
	for _, re := range []string{`u\.w\.inner\[_e\d+\]\.value`, `u\.v\.inner\[_e\d+\]\.value`} {
		if !regexp.MustCompile(re).MatchString(code) {
			t.Errorf("no dynamic element access %s:\n%s", re, code)
		}
	}
	if body := regexp.MustCompile(`(?s)struct U \{(.*?)\};`).FindStringSubmatch(code); body == nil {
		t.Errorf("no struct U:\n%s", code)
	} else if regexp.MustCompile(`_pad[0-3]\[`).MatchString(body[1]) {
		t.Errorf("struct U pads between its members, which now sit at their std140 offsets:\n%s", body[1])
	}

	verifyMSLWithXcrun(t, code+`
static_assert(__builtin_offsetof(U, v) == 32, "v");
static_assert(__builtin_offsetof(U, c) == 64, "c");
static_assert(__builtin_offsetof(U, after) == 96, "after");
`)
}

// TestPaddedArrayCompose: each element of a padded array is its own braced
// aggregate, in a constant and in a function body.
func TestPaddedArrayCompose(t *testing.T) {
	size := uint32(2)
	ret := ir.ExpressionHandle(2)
	code := compileModule(t, &ir.Module{
		Types: []ir.Type{
			{Inner: ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}},
			{Inner: ir.ArrayType{Base: 0, Size: ir.ArraySize{Constant: &size}, Stride: 16}},
		},
		Constants: []ir.Constant{
			{Name: "array", Type: 1, Init: 2},
		},
		GlobalExpressions: []ir.Expression{
			{Kind: ir.Literal{Value: ir.LiteralF32(1.0)}},
			{Kind: ir.Literal{Value: ir.LiteralF32(2.0)}},
			{Kind: ir.ExprCompose{Type: 1, Components: []ir.ExpressionHandle{0, 1}}},
		},
		Functions: []ir.Function{{
			Name:   "make",
			Result: &ir.FunctionResult{Type: 1},
			Expressions: []ir.Expression{
				{Kind: ir.Literal{Value: ir.LiteralF32(3.0)}},
				{Kind: ir.Literal{Value: ir.LiteralF32(4.0)}},
				{Kind: ir.ExprCompose{Type: 1, Components: []ir.ExpressionHandle{0, 1}}},
			},
			Body: []ir.Statement{
				{Kind: ir.StmtEmit{Range: ir.Range{Start: 2, End: 3}}},
				{Kind: ir.StmtReturn{Value: &ret}},
			},
		}},
	})
	mustContainMSL(t, code, "constant type_1 array = type_1 {{{1.0}, {2.0}}};")
	mustContainMSL(t, code, "type_1 {{{3.0}, {4.0}}}")
	verifyMSLWithXcrun(t, code)
}
