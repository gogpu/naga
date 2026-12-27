// firstLeadingBit of the first-leading-bit-rt values as literals: naga's constant evaluator computes them.
@group(0) @binding(0) var<storage, read_write> dst: array<u32>;

@compute @workgroup_size(1)
fn main() {
    dst[0] = firstLeadingBit(0u);
    dst[1] = firstLeadingBit(1u);
    dst[2] = firstLeadingBit(0x80000000u);
    dst[3] = firstLeadingBit(0xFFFFFFFEu);
    dst[4] = firstLeadingBit(0xFFFFFFFFu);
    dst[5] = bitcast<u32>(firstLeadingBit(0i));
    dst[6] = bitcast<u32>(firstLeadingBit(1i));
    dst[7] = bitcast<u32>(firstLeadingBit(i32(-2147483647 - 1)));
    dst[8] = bitcast<u32>(firstLeadingBit(-2i));
    dst[9] = bitcast<u32>(firstLeadingBit(-1i));
}
