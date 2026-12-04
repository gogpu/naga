package codegen

import "testing"

// An entry point taking a struct argument beside an argument of its own
// @location flattens both into one [[stage_in]] struct, in argument order, and
// passes the struct's builtins as named parameters, as Rust naga does.
func TestEntryPointStructArgumentBesideALocationArgument(t *testing.T) {
	const src = `
struct Corner {
	@location(0) position: vec2f,
	@location(1) shade: f32,
	@builtin(vertex_index) index: u32,
}

@vertex
fn corner(corner: Corner, @location(2) layer: i32, @builtin(instance_index) instance: u32) -> @builtin(position) vec4f {
	return vec4f(corner.position * corner.shade, f32(layer) + f32(corner.index + instance), 1);
}
`
	code := compileWGSL(t, src)
	mustContainMSL(t, code, `struct cornerInput {
    metal::float2 position [[attribute(0)]];
    float shade [[attribute(1)]];
    int layer [[attribute(2)]];
};`)
	mustContainMSL(t, code, ", uint index [[vertex_id]]\n")
	mustContainMSL(t, code, "const Corner corner_1 = { varyings.position, varyings.shade, index };\n")
	mustContainMSL(t, code, "const auto layer = varyings.layer;\n")
}

// A fragment entry point taking a direct @location argument before a struct
// argument keeps the argument order in its [[stage_in]] struct.
func TestEntryPointLocationArgumentBeforeAStructArgument(t *testing.T) {
	const src = `
struct Surface {
	@location(1) uv: vec2f,
	@builtin(front_facing) front: bool,
}

@fragment
fn paint(@location(0) tint: vec4f, surface: Surface) -> @location(0) vec4f {
	return select(tint, vec4f(surface.uv, 0, 1), surface.front);
}
`
	code := compileWGSL(t, src)
	mustContainMSL(t, code, `struct paintInput {
    metal::float4 tint [[user(loc0), center_perspective]];
    metal::float2 uv [[user(loc1), center_perspective]];
};`)
	mustContainMSL(t, code, ", bool front [[front_facing]]\n")
	mustContainMSL(t, code, "const Surface surface = { varyings.uv, front };\n")
}
