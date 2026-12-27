// firstLeadingBit of run-time u32 and i32 values at 0 and at the edges; the same bits read as u32 and as i32.
// WGSL: unsigned, the index of the most significant 1 bit (-1 for 0); signed, the index of the most significant
// bit that differs from the sign bit (-1 for 0 and for -1).
// u32 0, 1, 0x80000000, 0xFFFFFFFE, 0xFFFFFFFF -> -1, 0, 31, 31, 31
// i32 0, 1, INT_MIN, -2, -1                     -> -1, 0, 30, 0, -1
@group(0) @binding(0) var<storage, read> src: array<u32, 5>;
@group(0) @binding(1) var<storage, read_write> dst: array<u32>;

@compute @workgroup_size(1)
fn main() {
    for (var i = 0u; i < 5u; i++) {
        dst[i] = firstLeadingBit(src[i]);
        dst[5u + i] = bitcast<u32>(firstLeadingBit(bitcast<i32>(src[i])));
    }
}
