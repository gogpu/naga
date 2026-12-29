// Copyright 2026 The GoGPU Authors
// SPDX-License-Identifier: MIT

package codegen

import (
	"fmt"
	"strings"

	"github.com/gogpu/naga/internal/unsupported"
	"github.com/gogpu/naga/ir"
)

// This file writes ray queries as metal::raytracing::intersection_query, whose
// next / commit / abort methods are WGSL's proceed / confirm, generate /
// terminate. It follows Rust naga's back/msl/ray.rs.

const (
	rtNamespace = Namespace + "raytracing"

	// rayQueryTypeName is the MSL type of a ray_query variable.
	rayQueryTypeName = rtNamespace + "::intersection_query<" + rtNamespace + "::instancing, " + rtNamespace + "::triangle_data>"

	// rayIntersectionFunction is the name of the helpers that build a
	// RayIntersection, followed by _true (committed) or _false (candidate).
	rayIntersectionFunction = "ray_query_get_intersection"

	// The prefixes of the variables that track a ray query, followed by the
	// name of the ray_query variable.
	rayQueryTrackerPrefix     = "naga_query_init_tracker_for_"
	rayQueryTMaxTrackerPrefix = "naga_query_tmax_tracker_for_"
)

// rayReservedPrefixes are the prefixes a WGSL name must not have in the output.
var rayReservedPrefixes = [...]string{rayIntersectionFunction, rayQueryTrackerPrefix, rayQueryTMaxTrackerPrefix}

// The states of the tracker variable (Rust naga's back::RayQueryPoint).
const (
	rayQueryInitialized       = 1
	rayQueryProceeded         = 2
	rayQueryFinishedTraversal = 4
)

// The ray flags the writer reads (Rust naga's back::RayFlag).
const (
	rayFlagOpaque              = 0x01
	rayFlagNoOpaque            = 0x02
	rayFlagTerminateOnFirstHit = 0x04
	rayFlagCullOpaque          = 0x40
	rayFlagCullNoOpaque        = 0x80
)

// The values of RayIntersection.kind (Rust naga's RayQueryIntersection).
const (
	rayIntersectionTriangle  = 1
	rayIntersectionGenerated = 2
	rayIntersectionAABB      = 3
)

// rayContainsFlags tests that every bit of flags is set in expr.
func rayContainsFlags(expr string, flags uint32) string {
	return fmt.Sprintf("((%s & %d) == %d)", expr, flags, flags)
}

// rayNotFinite tests that the float expr is an infinity or a NaN.
func rayNotFinite(expr string) string {
	return rayContainsFlags("as_type<uint>("+expr+")", 0x7f800000)
}

// rayIsNaN tests that the float expr is a NaN.
func rayIsNaN(expr string) string {
	return "(" + rayNotFinite(expr) + " && ((as_type<uint>(" + expr + ") & 0x7fffff) != 0))"
}

// rayHasCandidate tests that the query of tracker is between a proceed that
// returned true and the end of the traversal.
func rayHasCandidate(tracker string) string {
	return rayContainsFlags(tracker, rayQueryProceeded) + " && !" + rayContainsFlags(tracker, rayQueryFinishedTraversal)
}

// rayQueryVariable returns the MSL name of the ray_query variable that query
// refers to. A ray query can be neither a function argument nor part of a
// composite, so the expression is always a local variable.
func (w *Writer) rayQueryVariable(query ir.ExpressionHandle) (string, error) {
	if w.currentFunction != nil && int(query) < len(w.currentFunction.Expressions) {
		if local, ok := w.currentFunction.Expressions[query].Kind.(ir.ExprLocalVariable); ok {
			if name, ok := w.localNames[uint32(local.Variable)]; ok {
				return name, nil
			}
		}
	}
	return "", unsupported.Errorf("a ray query that is not a local variable")
}

// writeRayQueryTrackers declares the tracker variables of the local variable
// name if it is a ray query.
func (w *Writer) writeRayQueryTrackers(typeHandle ir.TypeHandle, name string) {
	if w.options.SkipRayQueryInitTracking || int(typeHandle) >= len(w.module.Types) {
		return
	}
	if _, ok := w.module.Types[typeHandle].Inner.(ir.RayQueryType); !ok {
		return
	}
	w.WriteLine("uint %s%s = 0u;", rayQueryTrackerPrefix, name)
	w.WriteLine("float %s%s = 0.0;", rayQueryTMaxTrackerPrefix, name)
}

// writeRayQuery writes a ray query statement.
func (w *Writer) writeRayQuery(rayQuery ir.StmtRayQuery) error {
	name, err := w.rayQueryVariable(rayQuery.Query)
	if err != nil {
		return err
	}
	switch f := rayQuery.Fun.(type) {
	case ir.RayQueryBegin:
		if !w.options.SkipRayQueryInitTracking {
			w.WriteLine("%s%s = 0u;", rayQueryTrackerPrefix, name)
		}
		return nil
	case ir.RayQueryInitialize:
		return w.writeRayQueryInitialize(name, f)
	case ir.RayQueryProceed:
		w.writeRayQueryProceed(name, f)
		return nil
	case ir.RayQueryGenerateIntersection:
		return w.writeRayQueryGenerateIntersection(name, f)
	case ir.RayQueryConfirmIntersection:
		w.writeRayQueryConfirmIntersection(name)
		return nil
	case ir.RayQueryTerminate:
		w.writeRayQueryTerminate(name)
		return nil
	default:
		return unsupported.Errorf("unsupported ray query function: %T", rayQuery.Fun)
	}
}

// writeRayQueryInitialize writes rayQueryInitialize. With tracking, an invalid
// ray leaves the query as it was: Metal does not document what reset does with
// one.
func (w *Writer) writeRayQueryInitialize(name string, f ir.RayQueryInitialize) error {
	if err := w.bakeRayDesc(f.Descriptor); err != nil {
		return err
	}
	descType := w.getExpressionTypeHandle(f.Descriptor)
	if descType == nil {
		return fmt.Errorf("the ray descriptor has no RayDesc type")
	}
	tracking := !w.options.SkipRayQueryInitTracking

	// A block, so that these names do not conflict with the shader's.
	w.WriteLine("{")
	w.PushIndent()
	w.WriteIndent()
	w.write("%s desc = ", w.getTypeName(*descType))
	if err := w.writeExpression(f.Descriptor); err != nil {
		return err
	}
	w.write(";\n")
	w.WriteLine("%s::intersection_params params;", rtNamespace)

	w.WriteLine("%s::opacity_cull_mode cull_mode = ", rtNamespace)
	w.WriteLine("    (desc.flags & %d) != 0 ? %s::opacity_cull_mode::opaque : (", rayFlagCullOpaque, rtNamespace)
	w.WriteLine("        (desc.flags & %d) != 0 ? %s::opacity_cull_mode::non_opaque : %s::opacity_cull_mode::none",
		rayFlagCullNoOpaque, rtNamespace, rtNamespace)
	w.WriteLine("    );")
	w.WriteLine("params.set_opacity_cull_mode(cull_mode);")
	if tracking {
		w.WriteLine("bool force_opacity = cull_mode == %s::opacity_cull_mode::none;", rtNamespace)
		w.WriteLine("if (force_opacity) {")
		w.PushIndent()
	}
	w.WriteLine("params.force_opacity(")
	w.WriteLine("    (desc.flags & %d) != 0 ? %s::forced_opacity::opaque : (", rayFlagOpaque, rtNamespace)
	w.WriteLine("        (desc.flags & %d) != 0 ? %s::forced_opacity::non_opaque : %s::forced_opacity::none",
		rayFlagNoOpaque, rtNamespace, rtNamespace)
	w.WriteLine("    )")
	w.WriteLine(");")
	if tracking {
		w.PopIndent()
		w.WriteLine("}")
	}
	w.WriteLine("params.accept_any_intersection((desc.flags & %d) != 0);", rayFlagTerminateOnFirstHit)
	w.WriteLine("%s::ray ray = %s::ray(desc.origin, desc.dir, desc.tmin, desc.tmax);", rtNamespace, rtNamespace)

	if tracking {
		var invalid []string
		for _, field := range []string{"origin.x", "origin.y", "origin.z", "dir.x", "dir.y", "dir.z", "tmin"} {
			invalid = append(invalid, rayNotFinite("desc."+field))
		}
		// tmax can be infinite.
		invalid = append(invalid, rayIsNaN("desc.tmax"))
		w.WriteLine("bool invalid_nan_infs = %s;", strings.Join(invalid, " || "))
		w.WriteLine("bool invalid_t = (desc.tmin > desc.tmax) || (desc.tmin < 0.0);")
		w.WriteLine("bool invalid_dir = %sall(%sabs(desc.dir) == 0.0);", Namespace, Namespace)
		w.WriteLine("if (!(invalid_dir || invalid_t || invalid_nan_infs)) {")
		w.PushIndent()
	}
	w.WriteIndent()
	w.write("%s.reset(ray,", name)
	if err := w.writeExpression(f.AccelerationStructure); err != nil {
		return err
	}
	w.write(", desc.cull_mask, params);\n")
	if tracking {
		w.WriteLine("%s%s = %d;", rayQueryTrackerPrefix, name, rayQueryInitialized)
		w.WriteLine("%s%s = desc.tmax;", rayQueryTMaxTrackerPrefix, name)
		w.PopIndent()
		w.WriteLine("}")
	}
	w.PopIndent()
	w.WriteLine("}")
	return nil
}

// bakeRayDesc writes the ray descriptor into a local variable if no emit
// statement did: Rust naga's descriptor is always in an emit range before the
// statement, the IR here may emit it after.
func (w *Writer) bakeRayDesc(descriptor ir.ExpressionHandle) error {
	if _, ok := w.namedExpressions[descriptor]; ok {
		return nil
	}
	return w.bakeExpression(descriptor)
}

func (w *Writer) writeRayQueryProceed(name string, f ir.RayQueryProceed) {
	result := fmt.Sprintf("_e%d", f.Result)
	w.namedExpressions[f.Result] = result
	w.WriteLine("bool %s = false;", result)
	if w.options.SkipRayQueryInitTracking {
		w.WriteLine("%s = %s.next();", result, name)
		return
	}
	tracker := rayQueryTrackerPrefix + name
	w.WriteLine("if (%s && !%s) {", rayContainsFlags(tracker, rayQueryInitialized), rayContainsFlags(tracker, rayQueryFinishedTraversal))
	w.PushIndent()
	w.WriteLine("%s = %s.next();", result, name)
	w.WriteLine("%s = %s | (%s ? %d: %d);", tracker, tracker, result,
		rayQueryProceeded, rayQueryProceeded|rayQueryFinishedTraversal)
	w.PopIndent()
	w.WriteLine("}")
}

// writeRayQueryGenerateIntersection writes rayQueryGenerateIntersection. With
// tracking it does nothing unless the candidate is an AABB and the distance is
// between the ray's minimum and the closest committed hit.
func (w *Writer) writeRayQueryGenerateIntersection(name string, f ir.RayQueryGenerateIntersection) error {
	tracking := !w.options.SkipRayQueryInitTracking
	if tracking {
		w.WriteLine("if (%s){", rayHasCandidate(rayQueryTrackerPrefix+name))
	} else {
		w.WriteLine("{")
	}
	w.PushIndent()
	w.WriteIndent()
	w.write("float t = ")
	if err := w.writeExpression(f.HitT); err != nil {
		return err
	}
	w.write(";\n")
	if tracking {
		w.WriteLine("float current_max_t = %s%s;", rayQueryTMaxTrackerPrefix, name)
		w.WriteLine("if (%s.get_committed_intersection_type() != %s::intersection_type::none) {", name, rtNamespace)
		w.WriteLine("    current_max_t = %s.get_committed_distance();", name)
		w.WriteLine("}")
		w.WriteLine("if (%s.get_candidate_intersection_type() == %s::intersection_type::bounding_box && (%s.get_ray_min_distance() <= t) && (t <= current_max_t)) {",
			name, rtNamespace, name)
		w.PushIndent()
	}
	w.WriteLine("%s.commit_bounding_box_intersection(t);", name)
	if tracking {
		w.PopIndent()
		w.WriteLine("}")
	}
	w.PopIndent()
	w.WriteLine("}")
	return nil
}

// writeRayQueryConfirmIntersection writes rayQueryConfirmIntersection. With
// tracking it does nothing unless the candidate is a triangle.
func (w *Writer) writeRayQueryConfirmIntersection(name string) {
	tracking := !w.options.SkipRayQueryInitTracking
	if tracking {
		w.WriteLine("if (%s) {", rayHasCandidate(rayQueryTrackerPrefix+name))
		w.WriteLine("    if (%s.get_candidate_intersection_type() == %s::intersection_type::triangle) {", name, rtNamespace)
	}
	// Rust naga does not indent this line.
	w.WriteLine("%s.commit_triangle_intersection();", name)
	if tracking {
		w.WriteLine("    }")
		w.WriteLine("}")
	}
}

func (w *Writer) writeRayQueryTerminate(name string) {
	if w.options.SkipRayQueryInitTracking {
		w.WriteLine("%s.abort();", name)
		return
	}
	w.WriteLine("if (%s) {", rayHasCandidate(rayQueryTrackerPrefix+name))
	w.WriteLine("    %s.abort();", name)
	w.WriteLine("}")
}

// writeRayQueryGetIntersection writes the call of the helper that builds the
// RayIntersection of a ray query.
func (w *Writer) writeRayQueryGetIntersection(e ir.ExprRayQueryGetIntersection) error {
	if w.module.SpecialTypes.RayIntersection == nil {
		return fmt.Errorf("RayIntersection type not found in module SpecialTypes")
	}
	name, err := w.rayQueryVariable(e.Query)
	if err != nil {
		return err
	}
	w.registerRayIntersectionHelper(e.Committed)
	w.write("%s_%t(%s", rayIntersectionFunction, e.Committed, name)
	if !w.options.SkipRayQueryInitTracking {
		w.write(", %s%s", rayQueryTrackerPrefix, name)
	}
	w.write(")")
	return nil
}

func (w *Writer) registerRayIntersectionHelper(committed bool) {
	for i, existing := range w.rayIntersectionHelpers {
		if existing == committed {
			w.noteHelperUse(w.rayIntersectionHelpersUse, i)
			return
		}
	}
	w.rayIntersectionHelpers = append(w.rayIntersectionHelpers, committed)
	w.rayIntersectionHelpersUse = append(w.rayIntersectionHelpersUse, w.newHelperUse())
}

// writeRayIntersectionHelper writes the function that builds the committed or
// the candidate RayIntersection of a ray query. The fields the query has no
// value for stay zero.
func (w *Writer) writeRayIntersectionHelper(committed bool) {
	kind := "candidate"
	if committed {
		kind = "committed"
	}
	intersection := w.getTypeName(*w.module.SpecialTypes.RayIntersection)
	tracking := !w.options.SkipRayQueryInitTracking

	w.WriteLine("%s %s_%t(%s intersector", intersection, rayIntersectionFunction, committed, rayQueryTypeName)
	if tracking {
		w.WriteLine(", uint intersector_tracker")
	}
	w.WriteLine(") {")
	w.PushIndent()
	w.WriteLine("%s intersection = %s {};", intersection, intersection)
	if tracking {
		if committed {
			w.WriteLine("if (%s) {", rayContainsFlags("intersector_tracker", rayQueryFinishedTraversal))
		} else {
			w.WriteLine("if (%s) {", rayHasCandidate("intersector_tracker"))
		}
		w.PushIndent()
	}

	w.WriteLine("%s::intersection_type ty = intersector.get_%s_intersection_type();", rtNamespace, kind)
	w.WriteLine("if (ty == %s::intersection_type::triangle) {", rtNamespace)
	w.PushIndent()
	w.WriteLine("intersection.kind = %d;", rayIntersectionTriangle)
	if !committed {
		w.WriteLine("intersection.t = intersector.get_candidate_triangle_distance();")
	}
	w.WriteLine("intersection.barycentrics = intersector.get_%s_triangle_barycentric_coord();", kind)
	w.WriteLine("intersection.front_face = intersector.is_%s_triangle_front_facing();", kind)
	w.PopIndent()
	w.WriteLine("} else if (ty == %s::intersection_type::bounding_box) {", rtNamespace)
	boxKind := rayIntersectionAABB
	if committed {
		boxKind = rayIntersectionGenerated
	}
	w.WriteLine("    intersection.kind = %d;", boxKind)
	w.WriteLine("}")

	w.WriteLine("if (ty != %s::intersection_type::none) {", rtNamespace)
	w.PushIndent()
	if committed {
		w.WriteLine("intersection.t = intersector.get_committed_distance();")
	}
	// Metal has no accessor for sbt_record_offset.
	w.WriteLine("intersection.instance_custom_data = intersector.get_%s_user_instance_id();", kind)
	w.WriteLine("intersection.instance_index = intersector.get_%s_instance_id();", kind)
	w.WriteLine("intersection.geometry_index = intersector.get_%s_geometry_id();", kind)
	w.WriteLine("intersection.primitive_index = intersector.get_%s_primitive_id();", kind)
	w.WriteLine("intersection.object_to_world = intersector.get_%s_object_to_world_transform();", kind)
	w.WriteLine("intersection.world_to_object = intersector.get_%s_world_to_object_transform();", kind)
	w.PopIndent()
	w.WriteLine("}")

	if tracking {
		w.PopIndent()
		w.WriteLine("}")
	}
	w.WriteLine("return intersection;")
	w.PopIndent()
	w.WriteLine("}")
}
