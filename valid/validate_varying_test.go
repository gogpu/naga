package valid_test

import (
	"testing"

	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/valid"
)

// locationModule is a vertex entry point whose arguments are the types in
// argTypes, each at its own @location, and whose result is @builtin(position).
// It is the shape the GLSL and WGSL frontends lower a location varying to.
func locationModule(argTypes ...ir.TypeInner) *ir.Module {
	types := make([]ir.Type, 0, len(argTypes)+1)
	args := make([]ir.FunctionArgument, 0, len(argTypes))
	for i, inner := range argTypes {
		loc := ir.Binding(ir.LocationBinding{Location: uint32(i)})
		args = append(args, ir.FunctionArgument{Name: "in", Type: ir.TypeHandle(len(types)), Binding: &loc})
		types = append(types, ir.Type{Inner: inner})
	}
	position := ir.Binding(ir.BuiltinBinding{Builtin: ir.BuiltinPosition})
	resultType := ir.TypeHandle(len(types))
	types = append(types, ir.Type{Inner: testVec4})
	return &ir.Module{
		Types: types,
		EntryPoints: []ir.EntryPoint{{
			Name:  "vs",
			Stage: ir.StageVertex,
			Function: ir.Function{
				Name:      "vs",
				Arguments: args,
				Result:    &ir.FunctionResult{Type: resultType, Binding: &position},
			},
		}},
	}
}

// TestMatrixLocationVaryingRejected is card P1-IR-036: only a numeric scalar
// or vector may hold a user-defined entry point input or output. Rust naga
// checks the type against TypeFlags::IO_SHAREABLE (valid/interface.rs
// VaryingContext::validate_impl 733-739, VaryingError::NotIOShareableType).
// A matrix used to validate here and then broke every text backend: MSL
// writes an attribute and HLSL a LOCn semantic that neither accepts.
func TestMatrixLocationVaryingRejected(t *testing.T) {
	const want = "Only numeric scalars and vectors are allowed"
	matrix := ir.MatrixType{Columns: ir.Vec4, Rows: ir.Vec4, Scalar: testF32}

	t.Run("ir", func(t *testing.T) {
		expectRejected(t, locationModule(matrix), valid.Options{Capabilities: valid.CapAll}, want)
	})
	t.Run("glsl", func(t *testing.T) {
		expectRejected(t, parseGLSL(t, `#version 450
layout(location = 2) in mat4 inst;
void main() {
    gl_Position = vec4(inst[0].x);
}`), valid.Options{Capabilities: valid.CapAll}, want)
	})
}

// TestLocationVaryingTypesAccepted keeps the legal location types valid: a
// numeric scalar, vectors of f32 and, with the capability, of f16.
func TestLocationVaryingTypesAccepted(t *testing.T) {
	f16 := ir.ScalarType{Kind: ir.ScalarFloat, Width: 2}
	vec2f16 := ir.VectorType{Size: ir.Vec2, Scalar: f16}

	t.Run("ir", func(t *testing.T) {
		expectValid(t, locationModule(testF32, testVec3, vec2f16), valid.Options{Capabilities: valid.CapAll})
	})
	t.Run("glsl", func(t *testing.T) {
		expectValid(t, parseGLSL(t, `#version 450
layout(location = 2) in vec4 inst;
void main() {
    gl_Position = inst;
}`), valid.Options{Capabilities: valid.CapAll})
	})
}

// The missing-binding checks port Rust naga's VaryingError::MissingBinding
// and MemberMissingBinding (valid/interface.rs:83-86,
// VaryingContext::validate:853-914): every entry point argument and result
// must carry a binding, every struct member must as well, and the first
// member without one is reported.

// hasErrorText reports whether texts contains want exactly.
func hasErrorText(texts []string, want string) bool {
	for _, text := range texts {
		if text == want {
			return true
		}
	}
	return false
}

// TestMissingBindingArgumentRejected is card P2-VALID-004: an argument
// without a binding beside a bound one is Rust's MissingBinding. Before the
// fix it validated, and MSL then used a varying that was never declared.
func TestMissingBindingArgumentRejected(t *testing.T) {
	const want = "Entry point arguments and return values must all have bindings"
	var loc ir.Binding = ir.LocationBinding{Location: 0}
	var position ir.Binding = ir.BuiltinBinding{Builtin: ir.BuiltinPosition}
	m := &ir.Module{
		Types: []ir.Type{{Inner: testF32}, {Inner: testVec4}},
		EntryPoints: []ir.EntryPoint{{
			Name:  "vs",
			Stage: ir.StageVertex,
			Function: ir.Function{
				Name: "vs",
				Arguments: []ir.FunctionArgument{
					{Name: "a", Type: 0, Binding: &loc},
					{Name: "x", Type: 0},
				},
				Result: &ir.FunctionResult{Type: 1, Binding: &position},
			},
		}},
	}
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestMissingBindingStructMemberRejected is the struct form of the same gap:
// a struct argument whose second member has no binding is Rust's
// MemberMissingBinding(1).
func TestMissingBindingStructMemberRejected(t *testing.T) {
	const want = "Struct member 1 is missing a binding"
	var loc ir.Binding = ir.LocationBinding{Location: 0}
	var position ir.Binding = ir.BuiltinBinding{Builtin: ir.BuiltinPosition}
	in := ir.StructType{Members: []ir.StructMember{
		{Name: "a", Type: 0, Offset: 0, Binding: &loc},
		{Name: "x", Type: 0, Offset: 4},
	}, Span: 8}
	m := &ir.Module{
		Types: []ir.Type{{Inner: testF32}, {Inner: testVec4}, {Inner: in}},
		EntryPoints: []ir.EntryPoint{{
			Name:  "vs",
			Stage: ir.StageVertex,
			Function: ir.Function{
				Name:      "vs",
				Arguments: []ir.FunctionArgument{{Name: "v", Type: 2}},
				Result:    &ir.FunctionResult{Type: 1, Binding: &position},
			},
		}},
	}
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestMissingBindingResultRejected covers the return value: validateVaryings
// passes fn.Result through the same check (valid/interface.rs:1436-1452).
func TestMissingBindingResultRejected(t *testing.T) {
	const want = "Entry point arguments and return values must all have bindings"
	m := &ir.Module{
		Types: []ir.Type{{Inner: testVec4}},
		EntryPoints: []ir.EntryPoint{{
			Name:  "fs",
			Stage: ir.StageFragment,
			Function: ir.Function{
				Name:   "fs",
				Result: &ir.FunctionResult{Type: 0},
			},
		}},
	}
	expectRejected(t, m, valid.Options{Capabilities: valid.CapAll}, want)
}

// TestBoundStructVaryingAccepted is the counter-case: a struct argument with
// every member bound stays valid.
func TestBoundStructVaryingAccepted(t *testing.T) {
	var loc0 ir.Binding = ir.LocationBinding{Location: 0}
	var loc1 ir.Binding = ir.LocationBinding{Location: 1}
	var position ir.Binding = ir.BuiltinBinding{Builtin: ir.BuiltinPosition}
	in := ir.StructType{Members: []ir.StructMember{
		{Name: "a", Type: 0, Offset: 0, Binding: &loc0},
		{Name: "b", Type: 0, Offset: 4, Binding: &loc1},
	}, Span: 8}
	m := &ir.Module{
		Types: []ir.Type{{Inner: testF32}, {Inner: testVec4}, {Inner: in}},
		EntryPoints: []ir.EntryPoint{{
			Name:  "vs",
			Stage: ir.StageVertex,
			Function: ir.Function{
				Name:      "vs",
				Arguments: []ir.FunctionArgument{{Name: "v", Type: 2}},
				Result:    &ir.FunctionResult{Type: 1, Binding: &position},
			},
		}},
	}
	expectValid(t, m, valid.Options{Capabilities: valid.CapAll})
}

// TestMissingBindingStopsAtFirstStructMember pins Rust's early return:
// VaryingContext::validate reports the first member without a binding and
// stops, so a later one is not named (valid/interface.rs:898-911).
func TestMissingBindingStopsAtFirstStructMember(t *testing.T) {
	var loc ir.Binding = ir.LocationBinding{Location: 0}
	var position ir.Binding = ir.BuiltinBinding{Builtin: ir.BuiltinPosition}
	in := ir.StructType{Members: []ir.StructMember{
		{Name: "a", Type: 0, Offset: 0, Binding: &loc},
		{Name: "x", Type: 0, Offset: 4},
		{Name: "y", Type: 0, Offset: 8},
	}, Span: 12}
	m := &ir.Module{
		Types: []ir.Type{{Inner: testF32}, {Inner: testVec4}, {Inner: in}},
		EntryPoints: []ir.EntryPoint{{
			Name:  "vs",
			Stage: ir.StageVertex,
			Function: ir.Function{
				Name:      "vs",
				Arguments: []ir.FunctionArgument{{Name: "v", Type: 2}},
				Result:    &ir.FunctionResult{Type: 1, Binding: &position},
			},
		}},
	}
	_, err := valid.Validate(m, valid.Options{Capabilities: valid.CapAll})
	if err == nil {
		t.Fatal("validated; want Struct member 1 is missing a binding")
	}
	texts := errorTexts(err)
	const first = `entry point "vs": argument 0: Struct member 1 is missing a binding`
	if !hasErrorText(texts, first) {
		t.Fatalf("errors %q; want %q", texts, first)
	}
	const second = `entry point "vs": argument 0: Struct member 2 is missing a binding`
	if hasErrorText(texts, second) {
		t.Errorf("errors %q; member 2 must not be reported after member 1", texts)
	}
}
