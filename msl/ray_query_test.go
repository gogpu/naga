// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package msl_test

import (
	"strings"
	"testing"

	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/msl"
	"github.com/gogpu/naga/valid"
	"github.com/gogpu/naga/wgsl"
)

const rayQueryLoopSource = `enable wgpu_ray_query;
@group(0) @binding(0) var acc: acceleration_structure;
@group(0) @binding(1) var<storage, read_write> out: array<u32>;
@compute @workgroup_size(1)
fn main() {
    for (var i = 0u; i < 4u; i++) {
        var naga_query_init_tracker_for_q = i;
        var q: ray_query;
        rayQueryInitialize(&q, acc, RayDesc(0u, 0xFFu, 0.1, 100.0, vec3<f32>(), vec3<f32>(0.0, 0.0, 1.0)));
        while (rayQueryProceed(&q)) {
            if (rayQueryGetCandidateIntersection(&q).kind == RAY_QUERY_INTERSECTION_AABB) {
                rayQueryGenerateIntersection(&q, 5.0);
            } else {
                rayQueryConfirmIntersection(&q);
                rayQueryTerminate(&q);
            }
        }
        out[i] = rayQueryGetCommittedIntersection(&q).kind + naga_query_init_tracker_for_q;
    }
}`

func compileRayQuery(t *testing.T, skipTracking bool) string {
	t.Helper()
	module, _, err := wgsl.Parse(rayQueryLoopSource, wgsl.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	opts := msl.DefaultOptions()
	opts.LangVersion = msl.Version2_4
	opts.FakeMissingBindings = true
	opts.SkipRayQueryInitTracking = skipTracking
	out, _, err := msl.Compile(module, opts)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRayQueryMethods: every ray query function is a method of Metal's
// intersection_query, so a candidate can be examined, committed or refused.
func TestRayQueryMethods(t *testing.T) {
	for _, skip := range []bool{false, true} {
		out := compileRayQuery(t, skip)
		for _, want := range []string{
			"metal::raytracing::intersection_query<", "q.reset(ray,", "q.next()",
			"q.commit_bounding_box_intersection(t)", "q.commit_triangle_intersection()", "q.abort()",
			"ray_query_get_intersection_false(q", "ray_query_get_intersection_true(q",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("skip tracking %t: no %q in\n%s", skip, want, out)
			}
		}
	}
}

// TestRayQueryTracking: a query declared in a loop starts each iteration
// uninitialized, and a WGSL variable cannot take the name of a tracker.
func TestRayQueryTracking(t *testing.T) {
	out := compileRayQuery(t, false)
	for _, want := range []string{
		"    uint naga_query_init_tracker_for_q = 0u;\n",
		"            naga_query_init_tracker_for_q = 0u;\n",
		"uint gen_naga_query_init_tracker_for_q",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	out = compileRayQuery(t, true)
	if strings.Contains(strings.ReplaceAll(out, "gen_naga_query", ""), "naga_query_") || strings.Contains(out, "invalid_dir") {
		t.Errorf("tracking code in\n%s", out)
	}
}

// TestRayQueryGenerateComputedDistance: a hit distance that is computed in the
// call is in scope of the statement.
func TestRayQueryGenerateComputedDistance(t *testing.T) {
	module, _, err := wgsl.Parse(`enable wgpu_ray_query;
@compute @workgroup_size(1)
fn main(@builtin(global_invocation_id) id: vec3<u32>) {
    let x = f32(id.x);
    var q: ray_query;
    rayQueryGenerateIntersection(&q, -x - sqrt(x));
}`, wgsl.ParseOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := valid.Validate(module, valid.Options{Capabilities: valid.CapAll}); err != nil {
		t.Error(err)
	}
}

// TestRayQueryNotLocal: the trackers belong to a local variable, so any other
// query expression is refused rather than written without them.
func TestRayQueryNotLocal(t *testing.T) {
	module := &ir.Module{
		Types: []ir.Type{{Inner: ir.ScalarType{Kind: ir.ScalarSint, Width: 4}}},
		Functions: []ir.Function{{
			Name:        "f",
			Expressions: []ir.Expression{{Kind: ir.ExprZeroValue{Type: 0}}},
			Body:        []ir.Statement{{Kind: ir.StmtRayQuery{Query: 0, Fun: ir.RayQueryTerminate{}}}},
		}},
	}
	if _, _, err := msl.Compile(module, msl.DefaultOptions()); err == nil || !strings.Contains(err.Error(), "ray query") {
		t.Errorf("error %v, want one about the ray query", err)
	}
}
