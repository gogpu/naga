package irutil

import (
	"maps"
	"slices"
	"testing"

	"github.com/gogpu/naga/ir"
)

// TestUsedGlobals follows Rust naga's analyzer (valid/analyzer.rs): an
// Access or AccessIndex chain passes its own use down to the global it is
// built on, and its base alone is no use; every other reference to a global
// is one, from an expression of the arena, a statement or a name.
func TestUsedGlobals(t *testing.T) {
	g0 := ir.Expression{Kind: ir.ExprGlobalVariable{Variable: 0}}
	g1 := ir.Expression{Kind: ir.ExprGlobalVariable{Variable: 1}}
	ptr := func(h ir.ExpressionHandle) *ir.ExpressionHandle { return &h }
	for _, c := range []struct {
		name string
		fn   ir.Function
		want []ir.GlobalVariableHandle
	}{
		{"an expression for a global that nothing uses", ir.Function{
			Expressions: []ir.Expression{g0},
		}, nil},
		{"a chain that nothing uses", ir.Function{
			Expressions: []ir.Expression{g0, {Kind: ir.ExprAccessIndex{Base: 0, Index: 1}}},
		}, nil},
		{"a two-link chain that nothing uses", ir.Function{
			Expressions: []ir.Expression{g0,
				{Kind: ir.ExprAccessIndex{Base: 0, Index: 1}},
				{Kind: ir.ExprAccessIndex{Base: 1, Index: 2}}},
		}, nil},
		{"a load through a two-link chain", ir.Function{
			Expressions: []ir.Expression{g0,
				{Kind: ir.ExprAccessIndex{Base: 0, Index: 1}},
				{Kind: ir.ExprAccessIndex{Base: 1, Index: 2}},
				{Kind: ir.ExprLoad{Pointer: 2}}},
		}, []ir.GlobalVariableHandle{0}},
		{"a load no statement reaches", ir.Function{
			Expressions: []ir.Expression{g0, {Kind: ir.ExprLoad{Pointer: 0}}},
		}, []ir.GlobalVariableHandle{0}},
		{"a store through a chain whose index reads another global", ir.Function{
			Expressions: []ir.Expression{g0, g1,
				{Kind: ir.ExprLoad{Pointer: 1}},
				{Kind: ir.ExprAccess{Base: 0, Index: 2}},
				{Kind: ir.Literal{Value: ir.LiteralF32(1)}}},
			Body: []ir.Statement{{Kind: ir.StmtStore{Pointer: 3, Value: 4}}},
		}, []ir.GlobalVariableHandle{0, 1}},
		{"an atomic through a chain", ir.Function{
			Expressions: []ir.Expression{g0,
				{Kind: ir.ExprAccessIndex{Base: 0, Index: 0}},
				{Kind: ir.Literal{Value: ir.LiteralU32(1)}}},
			Body: []ir.Statement{{Kind: ir.StmtAtomic{Pointer: 1, Fun: ir.AtomicAdd{}, Value: 2}}},
		}, []ir.GlobalVariableHandle{0}},
		{"a named chain", ir.Function{
			Expressions:      []ir.Expression{g0, {Kind: ir.ExprAccessIndex{Base: 0, Index: 1}}},
			NamedExpressions: map[ir.ExpressionHandle]string{1: "p"},
		}, []ir.GlobalVariableHandle{0}},
		{"a named global", ir.Function{
			Expressions:      []ir.Expression{g0},
			NamedExpressions: map[ir.ExpressionHandle]string{0: "_"},
		}, []ir.GlobalVariableHandle{0}},
		{"a sample of an image and a sampler", ir.Function{
			Expressions: []ir.Expression{g0, g1,
				{Kind: ir.ExprZeroValue{Type: 0}},
				{Kind: ir.ExprImageSample{Image: 0, Sampler: 1, Coordinate: 2, Level: ir.SampleLevelZero{}}}},
		}, []ir.GlobalVariableHandle{0, 1}},
		{"a local initialized from a global's load", ir.Function{
			Expressions: []ir.Expression{g0, {Kind: ir.ExprLoad{Pointer: 0}}},
			LocalVars:   []ir.LocalVariable{{Name: "l", Init: ptr(1)}},
		}, []ir.GlobalVariableHandle{0}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := slices.Sorted(maps.Keys(UsedGlobals(&c.fn)))
			if !slices.Equal(got, c.want) {
				t.Errorf("UsedGlobals = %v, want %v", got, c.want)
			}
		})
	}
}
