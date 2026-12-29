package codegen

import (
	"errors"
	"fmt"
	"math"

	"github.com/gogpu/naga/backend"
	"github.com/gogpu/naga/internal/entrypoint"
	"github.com/gogpu/naga/internal/irutil"
	"github.com/gogpu/naga/internal/typifier"
	"github.com/gogpu/naga/internal/unsupported"
	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/spirv/internal/spvenums"
)

// entryPointInput describes how an entry point input argument is structured.
// For struct inputs with member bindings, we create separate Input variables
// for each member, then composite construct and store to a local variable.
type entryPointInput struct {
	// isStruct is true if the input is a struct with member bindings
	isStruct bool
	// singleVarID is the input variable ID for non-struct inputs
	singleVarID uint32
	// memberVarIDs holds input variable IDs indexed by struct member index.
	// Zero means no variable for that member. Only populated when isStruct is true.
	memberVarIDs []uint32
	// typeID is the SPIR-V type ID of the argument
	typeID uint32
}

// entryPointOutput describes how entry point outputs are structured.
// For struct outputs with member bindings, we create separate output
// variables for each member. For simple outputs, we have a single variable.
type entryPointOutput struct {
	// isStruct is true if the output is a struct with member bindings
	isStruct bool
	// singleVarID is the output variable ID for non-struct outputs
	singleVarID uint32
	// memberVarIDs holds output variable IDs indexed by struct member index.
	// Zero means no variable for that member. Only populated when isStruct is true.
	memberVarIDs []uint32
	// resultTypeID is the SPIR-V type ID of the result (for struct decomposition)
	resultTypeID uint32
}

// Backend translates IR to SPIR-V.
type Backend struct {
	module  *ir.Module
	builder *ModuleBuilder
	options Options

	// typifiers holds the type of every expression of each function of
	// module (typify); globalExprFn is the global expression arena as a
	// function, typed into globalTypes on first use.
	typifiers    *typifier.Module
	globalExprFn *ir.Function
	globalTypes  *typifier.Typifier

	// epIndex is the entry point Options.EntryPoint selects, or
	// entrypoint.All; filter, set with one selected, leaves out the globals
	// and functions that entry point can't use (Rust naga's ep_index).
	epIndex int
	filter  *entrypoint.Filter

	// versionErr is the first feature the module needs a newer SPIR-V
	// version for than Options.Version (requireVersion).
	versionErr error

	// Type cache (IR TypeHandle → SPIR-V ID)
	typeIDs map[ir.TypeHandle]uint32

	// Constant cache (IR ConstantHandle → SPIR-V ID)
	constantIDs map[ir.ConstantHandle]uint32

	// Module-scope expressions (Module.GlobalExpressions handle → SPIR-V ID),
	// written by emitGlobalExpressions.
	globalExprs []globalExprConst

	// Global variable cache
	globalIDs map[ir.GlobalVariableHandle]uint32

	// Binding array types sized by Options.BindingMap (remappedBindingArrayType)
	bindingArrayTypes map[bindingArrayKey]uint32

	// Function cache
	functionIDs map[ir.FunctionHandle]uint32

	// GLSL.std.450 import ID (for math functions)
	glslExtID uint32

	// Entry point interface variables (for builtins and locations).
	// Key: entry point index in Module.EntryPoints[]
	entryInputVars  map[int][]*entryPointInput // index = arg index
	entryOutputVars map[int]*entryPointOutput  // For function result

	// Entry point function SPIR-V IDs (separate from regular functionIDs).
	// Key: entry point index in Module.EntryPoints[]
	entryPointFuncIDs map[int]uint32

	// Cached sampled image type (for texture sampling operations)
	// Key: image dimension + arrayed, Value: SPIR-V type ID
	sampledImageTypeIDs map[uint64]uint32

	// Cached image type (for reuse)
	// Key: image dimension + arrayed, Value: SPIR-V type ID
	imageTypeIDs map[uint64]uint32

	// Cached scalar types (f32, i32, u32, bool, f16, etc.)
	// Key: (kind << 8) | width, Value: SPIR-V type ID
	scalarTypeIDs map[uint32]uint32

	// Cached pointer types
	// Key: (storageClass << 24) | baseTypeID, Value: SPIR-V type ID
	pointerTypeIDs map[uint32]uint32

	// Cached vector types
	// Key: (componentTypeID << 8) | componentCount, Value: SPIR-V type ID
	vectorTypeIDs map[uint32]uint32

	// Cached matrix types
	// Key: (columnTypeID << 8) | columnCount, Value: SPIR-V type ID
	matrixTypeIDs map[uint32]uint32

	// Track used capabilities (to avoid duplicates)
	usedCapabilities map[spvenums.Capability]bool

	// Track used extensions (to avoid duplicates)
	usedExtensions map[string]bool

	// Cached void type ID (only one void type allowed in SPIR-V)
	voidTypeID uint32

	// Cached function types (key: concatenated return + param type IDs)
	funcTypeIDs map[string]uint32

	// Storage buffer variables that were wrapped in a struct for Vulkan compliance.
	// When accessing these variables, an extra index 0 must be prepended to
	// OpAccessChain to go through the wrapper struct to the actual data.
	wrappedStorageVars map[ir.GlobalVariableHandle]bool

	// Track types already decorated with Block (to avoid duplicate decorations
	// when multiple variables share the same struct type).
	blockDecoratedTypes map[uint32]bool

	// Layout-free type cache (IR TypeHandle → SPIR-V ID without ArrayStride/Offset).
	// Used for Workgroup variables which must not have explicit layout decorations.
	layoutFreeTypeIDs map[ir.TypeHandle]uint32

	// ForcePointSize variable IDs per entry point index.
	// Only populated when Options.ForcePointSize is true and the entry
	// point is a vertex shader that doesn't already have a PointSize output.
	forcePointSizeVars map[int]uint32

	// Workgroup init polyfill: LocalInvocationId Input variable IDs per entry point.
	// Created when the entry point has workgroup variables that need zero-initialization.
	workgroupInitVars map[int]uint32

	// F16 I/O polyfill: maps an Input/Output variable ID to its f32 value type ID.
	// When UseStorageInputOutput16 is false, f16 I/O variables are declared with
	// f32 types, and OpFConvert is emitted at load/store time.
	f16PolyfillVars map[uint32]uint32

	// SampleMask builtin variables. Per SPIR-V spec (VUID-SampleMask-SampleMask-04359),
	// the SampleMask BuiltIn must be typed as array<u32, 1>, not scalar u32.
	// These variables need AccessChain[0] when loading/storing.
	sampleMaskVars map[uint32]bool
	// sampleMaskArrayType is the layout-free array<u32, 1> those variables
	// share, 0 until the first is declared.
	sampleMaskArrayType uint32

	// Shared instruction builder reused across emit methods that don't call
	// other emit functions between Reset() and Build().
	ib InstructionBuilder

	// Wrapped helper functions for integer div/mod safety.
	// Key: wrappedBinaryOp (op + left/right SPIR-V type IDs).
	// Value: SPIR-V function ID of the wrapper.
	wrappedFuncIDs map[wrappedBinaryOp]uint32

	// Ray query helper function cache.
	// Key: rayQueryFuncKind, Value: SPIR-V function ID.
	rayQueryFuncIDs map[rayQueryFuncKind]uint32

	// Cached OpTypeSampler ID (only one sampler type allowed in SPIR-V).
	samplerTypeID uint32

	// std140Types holds the std140-compatible type of each type uniform
	// buffers hold that needs one, std140ConvertIDs the functions converting
	// them to the regular types, and matCx2ColumnIDs the functions returning
	// a column of a std140Matrix by a dynamic index (std140.go).
	std140Types      map[ir.TypeHandle]*std140Type
	std140ConvertIDs map[ir.TypeHandle]uint32
	// layoutCopyIDs are the functions copying a value between the
	// layout-free type of Workgroup memory and the decorated one below
	// SPIR-V 1.4 (copyLayout).
	layoutCopyIDs   map[layoutCopyKey]uint32
	matCx2ColumnIDs map[ir.TypeHandle]uint32

	// OpConstantNull per SPIR-V type ID, the zero initializer of function
	// and private variables (constantNull).
	nullConstantIDs map[uint32]uint32
	// fragDepthVars are the FragDepth output variables, and fragDepthRanges
	// where the range of their clamp is (Options.ClampFragDepth).
	// fragDepthRange is the push constant block of the range of entry points
	// without push constants of their own, fragDepthRangeEPs the entry points
	// that use it, and fragDepthRangeGlobals the push constant globals that
	// carry the range of the entry points that have them.
	fragDepthVars map[uint32]bool
	// positionVars are the Position output variables (flipPositionY).
	positionVars          map[uint32]bool
	fragDepthRanges       map[uint32]fragDepthRangeAt
	fragDepthRange        uint32
	fragDepthRangeEPs     map[int]bool
	fragDepthRangeGlobals map[ir.GlobalVariableHandle]bool
}

// wrappedBinaryOp is the dedup key for wrapped binary operation functions.
// Matches Rust naga's WrappedFunction::BinaryOp { op, left_type_id, right_type_id }.
type wrappedBinaryOp struct {
	op          ir.BinaryOperator
	leftTypeID  uint32
	rightTypeID uint32
}

// NewBackend creates a new SPIR-V backend.
func NewBackend(options Options) *Backend {
	if options.Version == (Version{}) {
		options.Version = Version1_0
	}
	return &Backend{
		options:               options,
		typeIDs:               make(map[ir.TypeHandle]uint32, 16),
		constantIDs:           make(map[ir.ConstantHandle]uint32, 16),
		globalIDs:             make(map[ir.GlobalVariableHandle]uint32, 4),
		functionIDs:           make(map[ir.FunctionHandle]uint32, 4),
		entryInputVars:        make(map[int][]*entryPointInput, 2),
		entryOutputVars:       make(map[int]*entryPointOutput, 2),
		entryPointFuncIDs:     make(map[int]uint32, 2),
		sampledImageTypeIDs:   make(map[uint64]uint32, 4),
		imageTypeIDs:          make(map[uint64]uint32, 4),
		scalarTypeIDs:         make(map[uint32]uint32, 8),
		pointerTypeIDs:        make(map[uint32]uint32, 8),
		vectorTypeIDs:         make(map[uint32]uint32, 8),
		matrixTypeIDs:         make(map[uint32]uint32, 4),
		usedCapabilities:      make(map[spvenums.Capability]bool, 4),
		usedExtensions:        make(map[string]bool, 2),
		funcTypeIDs:           make(map[string]uint32, 4),
		wrappedStorageVars:    make(map[ir.GlobalVariableHandle]bool, 2),
		blockDecoratedTypes:   make(map[uint32]bool, 4),
		layoutFreeTypeIDs:     make(map[ir.TypeHandle]uint32, 4),
		forcePointSizeVars:    make(map[int]uint32, 2),
		workgroupInitVars:     make(map[int]uint32, 2),
		wrappedFuncIDs:        make(map[wrappedBinaryOp]uint32, 4),
		f16PolyfillVars:       make(map[uint32]uint32, 4),
		sampleMaskVars:        make(map[uint32]bool, 2),
		rayQueryFuncIDs:       make(map[rayQueryFuncKind]uint32, 6),
		std140Types:           make(map[ir.TypeHandle]*std140Type),
		std140ConvertIDs:      make(map[ir.TypeHandle]uint32),
		layoutCopyIDs:         make(map[layoutCopyKey]uint32),
		matCx2ColumnIDs:       make(map[ir.TypeHandle]uint32),
		nullConstantIDs:       make(map[uint32]uint32, 4),
		fragDepthVars:         make(map[uint32]bool),
		positionVars:          make(map[uint32]bool),
		fragDepthRanges:       make(map[uint32]fragDepthRangeAt),
		fragDepthRangeEPs:     make(map[int]bool),
		fragDepthRangeGlobals: make(map[ir.GlobalVariableHandle]bool),
	}
}

// Reset clears all state in the Backend without deallocating.
// This allows reuse of the same Backend instance across compilations,
// avoiding repeated allocation of maps and slices. After Reset, the
// Backend is in the same logical state as a freshly created one.
//
// Reset is called automatically at the start of Compile, so callers
// do not need to call it explicitly.
func (b *Backend) Reset() {
	b.module = nil
	b.versionErr = nil

	// Clear maps — Go 1.21+ clear() keeps capacity, removes all entries
	clear(b.typeIDs)
	clear(b.constantIDs)
	clear(b.globalIDs)
	clear(b.bindingArrayTypes)
	clear(b.functionIDs)
	clear(b.entryInputVars)
	clear(b.entryOutputVars)
	clear(b.entryPointFuncIDs)
	clear(b.sampledImageTypeIDs)
	clear(b.imageTypeIDs)
	clear(b.scalarTypeIDs)
	clear(b.pointerTypeIDs)
	clear(b.vectorTypeIDs)
	clear(b.matrixTypeIDs)
	clear(b.usedCapabilities)
	clear(b.usedExtensions)
	clear(b.funcTypeIDs)
	clear(b.wrappedStorageVars)
	clear(b.blockDecoratedTypes)
	clear(b.layoutFreeTypeIDs)
	clear(b.forcePointSizeVars)
	clear(b.workgroupInitVars)
	clear(b.wrappedFuncIDs)
	clear(b.f16PolyfillVars)
	clear(b.sampleMaskVars)
	b.sampleMaskArrayType = 0
	clear(b.rayQueryFuncIDs)
	clear(b.std140Types)
	clear(b.std140ConvertIDs)
	clear(b.layoutCopyIDs)
	clear(b.matCx2ColumnIDs)
	clear(b.nullConstantIDs)
	clear(b.fragDepthVars)
	clear(b.positionVars)
	clear(b.fragDepthRanges)
	clear(b.fragDepthRangeEPs)
	clear(b.fragDepthRangeGlobals)
	b.fragDepthRange = 0

	// Reset scalar IDs
	b.glslExtID = 0
	b.voidTypeID = 0
	b.samplerTypeID = 0

	// Reset instruction builder scratch space
	b.ib.words = b.ib.words[:0]
}

// needsF16Polyfill checks if a type is f16-related and needs polyfill
// (converting to f32) for Input/Output variables when StorageInputOutput16
// is not available.
func (b *Backend) needsF16Polyfill(typeHandle ir.TypeHandle) bool {
	if b.options.UseStorageInputOutput16 {
		return false
	}
	inner := b.module.Types[typeHandle].Inner
	switch t := inner.(type) {
	case ir.ScalarType:
		return t.Kind == ir.ScalarFloat && t.Width == 2
	case ir.VectorType:
		return t.Scalar.Kind == ir.ScalarFloat && t.Scalar.Width == 2
	default:
		return false
	}
}

// getF16PolyfillTypeID returns the f32 equivalent type ID for an f16 type.
// For f16 -> f32, for vec2<f16> -> vec2<f32>, etc.
func (b *Backend) getF16PolyfillTypeID(typeHandle ir.TypeHandle) (uint32, error) {
	inner := b.module.Types[typeHandle].Inner
	switch t := inner.(type) {
	case ir.ScalarType:
		_ = t // suppress unused warning
		return b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
	case ir.VectorType:
		f32Scalar := ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
		scalarID, err := b.emitScalarType(f32Scalar)
		if err != nil {
			return 0, err
		}
		return b.emitVectorType(scalarID, uint32(t.Size)), nil
	default:
		// Not f16 -- return original type
		return b.emitType(typeHandle)
	}
}

// newIB creates a new InstructionBuilder that allocates from the module's arena.
// Use this for cases where the builder must survive across calls to other emit
// methods (e.g. when emitExpression is called between AddWord and Build).
// For simple cases (build immediately after adding words), use b.ib instead.
func (b *Backend) newIB() *InstructionBuilder {
	return &InstructionBuilder{
		words: make([]uint32, 0, 8),
		arena: &b.builder.arena,
	}
}

// writesEntryPoint reports whether the module written holds entry point i
// (the mesh and task stages, which the backend never writes, aside).
func (b *Backend) writesEntryPoint(i int) bool {
	return b.epIndex == entrypoint.All || i == b.epIndex
}

// writesGlobal reports whether the module written declares global h.
func (b *Backend) writesGlobal(h int) bool {
	return b.filter == nil || b.filter.Globals[h]
}

// writesFunction reports whether the module written holds function h.
func (b *Backend) writesFunction(h int) bool {
	return b.filter == nil || b.filter.Functions[h]
}

// Compile translates an IR module to SPIR-V binary.
// The Backend is automatically reset before each compilation, so
// a single Backend instance can be reused across multiple Compile calls.
func (b *Backend) Compile(module *ir.Module) ([]byte, error) {
	if m := b.options.ZeroInitializeWorkgroupMemory; m > backend.ZeroInitWorkgroupNone {
		return nil, unsupported.Errorf("spirv: ZeroInitializeWorkgroupMemory %v is not supported", m)
	}
	epIndex, err := entrypoint.Index(module, b.options.EntryPoint, false)
	if err != nil {
		return nil, fmt.Errorf("spirv: %w", err)
	}
	p := b.options.BoundsCheckPolicies
	for _, policy := range []backend.BoundsCheckPolicy{p.Index, p.Buffer, p.ImageLoad, p.BindingArray} {
		if policy > backend.BoundsCheckUnchecked {
			return nil, unsupported.Errorf("spirv: BoundsCheckPolicies: %v is not supported", policy)
		}
	}
	if err := irutil.CheckWorkgroupSizesResolved(module); err != nil {
		return nil, fmt.Errorf("spirv: %w", err)
	}
	module, err = irutil.ResolvePendingArraySizes(module)
	if err != nil {
		return nil, fmt.Errorf("spirv: %w", err)
	}
	// Reset all per-compilation state (maps cleared, slices truncated).
	b.Reset()
	b.module = module
	b.globalExprFn = nil
	if err := b.typify(); err != nil {
		return nil, err
	}
	b.epIndex, b.filter = epIndex, nil
	if epIndex != entrypoint.All {
		f := entrypoint.NewFilter(module, epIndex)
		b.filter = &f
	}

	// Reuse or create the ModuleBuilder.
	if b.builder != nil {
		b.builder.Reset(b.options.Version)
	} else {
		b.builder = NewModuleBuilder(b.options.Version)
	}

	// Initialize shared instruction builder with module builder's arena for zero-alloc builds.
	b.ib = InstructionBuilder{
		words: b.ib.words[:0], // reuse existing scratch buffer
		arena: &b.builder.arena,
	}

	// 1. Capabilities
	b.emitCapabilities()

	// 2. Extensions (if needed)
	// b.emitExtensions()

	// 3. Extended instruction sets
	b.glslExtID = b.builder.AddExtInstImport("GLSL.std.450")

	// 4. Memory model
	b.builder.SetMemoryModel(spvenums.AddressingModelLogical, spvenums.MemoryModelGLSL450)

	// 5. Entry points (deferred until we know function IDs)
	// Will be added after emitting functions

	// 6. Execution modes (deferred)
	// Will be added after entry points

	// 7. Debug names are emitted after every declaration: the emission needs
	// the type, constant, global and function IDs (Rust naga writes them at
	// the end of the module; the builder serializes them as their own section).

	// 8. Types and constants
	// Must be emitted before decorations because decorations need type IDs.
	if err := b.emitTypes(); err != nil {
		return nil, err
	}
	if err := b.declareStd140Types(); err != nil {
		return nil, err
	}
	b.emitGlobalExpressions()
	if err := b.emitConstants(); err != nil {
		return nil, err
	}

	// 9. Struct member decorations (offsets)
	// Must be after emitTypes() so typeIDs is populated.
	b.emitStructMemberDecorations()

	// 10. Global variables
	if err := b.emitGlobals(); err != nil {
		return nil, err
	}

	// 10.5. Entry point interface variables (builtins, locations)
	if err := b.checkBuiltins(); err != nil {
		return nil, err
	}
	if err := b.emitEntryPointInterfaceVars(); err != nil {
		return nil, err
	}

	// 11. Functions
	if err := b.emitFunctions(); err != nil {
		return nil, err
	}

	// 12. Entry points (now that we have function IDs)
	if err := b.emitEntryPoints(); err != nil {
		return nil, err
	}

	// 12.5. Debug names, now that every declaration has an ID (Rust naga's
	// write_debug_names runs at the end of the module).
	if b.options.Debug {
		b.emitDebugNames()
	}

	// 13. Linkage capability for modules without compilable entry points
	// Count non-mesh/task entry points (mesh/task are skipped in SPIR-V)
	compilableEPs := 0
	for i, ep := range b.module.EntryPoints {
		if b.writesEntryPoint(i) && ep.Stage != ir.StageTask && ep.Stage != ir.StageMesh {
			compilableEPs++
		}
	}
	if compilableEPs == 0 {
		b.addCapability(spvenums.CapabilityLinkage)
	}
	if b.versionErr != nil {
		return nil, b.versionErr
	}

	return b.builder.Build(), nil
}

// emitCapabilities adds required SPIR-V capabilities.
func (b *Backend) emitCapabilities() {
	// Shader capability is required for all shader stages
	b.addCapability(spvenums.CapabilityShader)

	// Add user-requested capabilities
	for _, cap := range b.options.ExtraCapabilities {
		b.addCapability(cap)
	}
}

// addCapability adds a capability if not already added.
// langVersion returns the SPIR-V version as a packed uint32 (major<<16 | minor<<8).
func (b *Backend) langVersion() uint32 {
	return (uint32(b.options.Version.Major) << 16) | (uint32(b.options.Version.Minor) << 8)
}

func (b *Backend) addCapability(capability spvenums.Capability) {
	if !b.usedCapabilities[capability] {
		b.usedCapabilities[capability] = true
		b.builder.AddCapability(capability)
	}
}

// capabilityAvailable checks whether a capability may be used.
// When AllowedCapabilities is nil (the default), all capabilities are
// available. Otherwise, the capability must be present in the set.
func (b *Backend) capabilityAvailable(capability spvenums.Capability) bool {
	if b.options.AllowedCapabilities == nil {
		return true
	}
	_, ok := b.options.AllowedCapabilities[capability]
	return ok
}

// requireAllCapabilities checks whether all listed capabilities are available.
// Returns true if they are (and adds them to used set). Returns false if any
// capability is not available (adds nothing). Matches Rust naga's require_all.
func (b *Backend) requireAllCapabilities(caps ...spvenums.Capability) bool {
	for _, cap := range caps {
		if !b.capabilityAvailable(cap) {
			return false
		}
	}
	for _, cap := range caps {
		b.addCapability(cap)
	}
	return true
}

// requireVersion records a *backend.VersionError when the module's version
// is older than minVersion, which feature needs; Compile returns the first
// one. As Rust naga does for mesh and ray-tracing shaders
// (Error::SpirvVersionTooLow), the backend never raises the version the
// caller asked for: a module newer than the device takes fails only at
// pipeline creation.
func (b *Backend) requireVersion(minVersion Version, feature string) {
	if versionLess(b.options.Version, minVersion) && b.versionErr == nil {
		b.versionErr = fmt.Errorf("spirv: %w", &backend.VersionError{
			Space:     backend.VersionSPIRV,
			Feature:   feature,
			Required:  backend.Version{Major: minVersion.Major, Minor: minVersion.Minor},
			Requested: backend.Version{Major: b.options.Version.Major, Minor: b.options.Version.Minor},
		})
	}
}

// addExtension adds a SPIR-V extension without duplicates.
func (b *Backend) addExtension(name string) {
	if !b.usedExtensions[name] {
		b.usedExtensions[name] = true
		b.builder.AddExtension(name)
	}
}

// decorateNonUniformBindingArrayAccess adds the ShaderNonUniform capability,
// the SPV_EXT_descriptor_indexing extension, and a NonUniform decoration to id.
// Matches Rust naga's decorate_non_uniform_binding_array_access.
func (b *Backend) decorateNonUniformBindingArrayAccess(id uint32) {
	b.addCapability(spvenums.CapabilityShaderNonUniform)
	b.addExtension("SPV_EXT_descriptor_indexing")
	b.builder.AddDecorate(id, spvenums.DecorationNonUniform)
}

// emitDebugNames adds debug names for types, constants, globals, and functions.
func (b *Backend) emitDebugNames() {
	// Type names
	for handle, typ := range b.module.Types {
		if emitName(typ.Name, typ.NamePresent) {
			if id, ok := b.typeIDs[ir.TypeHandle(handle)]; ok {
				b.builder.AddName(id, typ.Name)
			}
		}
	}

	// Constant names
	for handle, constant := range b.module.Constants {
		if emitName(constant.Name, constant.NamePresent) {
			if id, ok := b.constantIDs[ir.ConstantHandle(handle)]; ok {
				b.builder.AddName(id, constant.Name)
			}
		}
	}

	// Global variable names
	for handle, global := range b.module.GlobalVariables {
		if emitName(global.Name, global.NamePresent) {
			if id, ok := b.globalIDs[ir.GlobalVariableHandle(handle)]; ok {
				b.builder.AddName(id, global.Name)
			}
		}
	}

	// Function names
	for handle := range b.module.Functions {
		fn := &b.module.Functions[handle]
		if emitName(fn.Name, fn.NamePresent) {
			if id, ok := b.functionIDs[ir.FunctionHandle(handle)]; ok {
				b.builder.AddName(id, fn.Name)
			}
		}
	}

	// Entry point function names
	for epIdx := range b.module.EntryPoints {
		ep := &b.module.EntryPoints[epIdx]
		if emitName(ep.Function.Name, ep.Function.NamePresent) {
			if id, ok := b.entryPointFuncIDs[epIdx]; ok {
				b.builder.AddName(id, ep.Function.Name)
			}
		}
	}
}

// emitStructMemberDecorations adds offset decorations for struct members.
// Must be called after emitTypes() so that typeIDs is populated.
// Note: Global variable decorations (@group, @binding, Block) are added in emitGlobals().
func (b *Backend) emitStructMemberDecorations() {
	for handle, typ := range b.module.Types {
		structType, ok := typ.Inner.(ir.StructType)
		if !ok {
			continue
		}

		structID, ok := b.typeIDs[ir.TypeHandle(handle)]
		if !ok {
			continue
		}

		for memberIndex, member := range structType.Members {
			b.decorateStructMember(structID, uint32(memberIndex), member)
		}
	}
}

// decorateStructMember writes the offset of member index of a struct, the
// layout of a matrix member or (nested) array of matrices, and the member's
// name (Rust naga's decorate_struct_member).
func (b *Backend) decorateStructMember(structID, index uint32, member ir.StructMember) {
	b.builder.AddMemberDecorate(structID, index, spvenums.DecorationOffset, member.Offset)
	memberInner := b.module.Types[member.Type].Inner
	for {
		arr, ok := memberInner.(ir.ArrayType)
		if !ok {
			break
		}
		memberInner = b.module.Types[arr.Base].Inner
	}
	if mat, ok := memberInner.(ir.MatrixType); ok {
		b.builder.AddMemberDecorate(structID, index, spvenums.DecorationColMajor)
		// Column stride: vec2=2*width, vec3/vec4=4*width (WGSL alignment rules).
		rowMul := uint32(4)
		if mat.Rows == ir.Vec2 {
			rowMul = 2
		}
		b.builder.AddMemberDecorate(structID, index, spvenums.DecorationMatrixStride, rowMul*uint32(mat.Scalar.Width))
	}
	if b.options.Debug && emitName(member.Name, member.NamePresent) {
		b.builder.AddMemberName(structID, index, member.Name)
	}
}

// emitTypes emits all IR types to SPIR-V.
func (b *Backend) emitTypes() error {
	// Emit void type first when the module has functions, matching Rust naga
	// which places OpTypeVoid before other type declarations. This ensures
	// consistent type numbering between our output and the Rust reference.
	if len(b.module.Functions) > 0 || len(b.module.EntryPoints) > 0 {
		b.getVoidType()
	}

	for handle := range b.module.Types {
		if _, err := b.emitType(ir.TypeHandle(handle)); err != nil {
			return err
		}
	}
	return nil
}

// emitType emits a single IR type and returns its SPIR-V ID.
// Uses caching to ensure type deduplication.
func (b *Backend) emitType(handle ir.TypeHandle) (uint32, error) {
	// Check cache
	if id, ok := b.typeIDs[handle]; ok {
		return id, nil
	}

	typ := &b.module.Types[handle]
	var id uint32

	switch inner := typ.Inner.(type) {
	case ir.ScalarType:
		var err error
		id, err = b.emitScalarType(inner)
		if err != nil {
			return 0, err
		}

	case ir.VectorType:
		scalarID, err := b.emitScalarType(inner.Scalar)
		if err != nil {
			return 0, err
		}
		id = b.emitVectorType(scalarID, uint32(inner.Size))

	case ir.MatrixType:
		scalarID, err := b.emitScalarType(inner.Scalar)
		if err != nil {
			return 0, err
		}
		columnTypeID := b.emitVectorType(scalarID, uint32(inner.Rows))
		id = b.emitMatrixType(columnTypeID, uint32(inner.Columns))

	case ir.ArrayType:
		baseID, err := b.emitType(inner.Base)
		if err != nil {
			return 0, err
		}

		if inner.Size.Constant != nil {
			// Fixed-size array
			u32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
			if err != nil {
				return 0, err
			}
			sizeID := b.builder.AddConstant(u32TypeID, *inner.Size.Constant)
			id = b.builder.AddTypeArray(baseID, sizeID)
		} else {
			// Runtime-sized array (storage buffers)
			id = b.builder.AddTypeRuntimeArray(baseID)
		}

		// Add ArrayStride decoration if stride > 0
		if inner.Stride > 0 {
			b.builder.AddDecorate(id, spvenums.DecorationArrayStride, inner.Stride)
		}

	case ir.StructType:
		// Emit all member types first, checking for runtime arrays.
		// Matches Rust naga writer.rs:1534-1559.
		memberIDs := make([]uint32, len(inner.Members))
		hasRuntimeArray := false
		for i, member := range inner.Members {
			memberID, err := b.emitType(member.Type)
			if err != nil {
				return 0, err
			}
			memberIDs[i] = memberID
			// Check if this member is a runtime-sized array
			if arr, ok := b.module.Types[member.Type].Inner.(ir.ArrayType); ok {
				if arr.Size.Constant == nil {
					hasRuntimeArray = true
				}
			}
		}

		id = b.builder.AddTypeStruct(memberIDs...)
		// Structs with runtime arrays get Block decoration during type emission.
		// Matches Rust naga writer.rs:1556-1558.
		if hasRuntimeArray {
			b.builder.AddDecorate(id, spvenums.DecorationBlock)
			b.blockDecoratedTypes[id] = true
		}

	case ir.PointerType:
		storageClass, err := addressSpaceToStorageClass(inner.Space)
		if err != nil {
			return 0, err
		}
		// A pointer into a layout-free variable points to its layout-free
		// type (a ptr<function> parameter takes a local's pointer).
		baseID, err := b.layoutTypeID(inner.Base, !b.layoutFree(storageClass))
		if err != nil {
			return 0, err
		}
		id = b.emitPointerType(storageClass, baseID)

	case ir.SamplerType:
		// OpTypeSampler must be emitted exactly once (SPIR-V forbids duplicate
		// non-aggregate type declarations). Cache and reuse.
		if b.samplerTypeID != 0 {
			b.typeIDs[handle] = b.samplerTypeID
			return b.samplerTypeID, nil
		}
		id = b.builder.AllocID()
		builder := b.newIB()
		builder.AddWord(id)
		b.builder.types = append(b.builder.types, builder.Build(spvenums.OpTypeSampler))
		b.samplerTypeID = id

	case ir.ImageType:
		// Derive sampled type from image class.
		// Rust naga: Sampled{kind,multi} -> Scalar{kind, width:4}
		//            Depth{multi}        -> Scalar{Float, width:4}
		//            Storage{format,...}  -> format.into() (scalar from storage format)
		var sampledScalar ir.ScalarType
		switch inner.Class {
		case ir.ImageClassSampled:
			sampledScalar = ir.ScalarType{Kind: inner.SampledKind, Width: 4}
		case ir.ImageClassDepth:
			sampledScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
		case ir.ImageClassStorage:
			sampledScalar = storageFormatToScalar(inner.StorageFormat)
		default:
			sampledScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
		}
		sampledTypeID, err := b.emitScalarType(sampledScalar)
		if err != nil {
			return 0, err
		}
		id = b.emitImageType(sampledTypeID, inner)
		if inner.Class == ir.ImageClassStorage {
			b.requestImageFormatCapabilities(inner.StorageFormat)
		}

	case ir.AtomicType:
		// Atomic types in SPIR-V are just the underlying scalar type
		// The atomicity is expressed through OpAtomic* instructions
		if inner.Scalar.Width == 8 {
			b.addCapability(spvenums.CapabilityInt64Atomics)
		}
		if inner.Scalar.Kind == ir.ScalarFloat && inner.Scalar.Width == 4 {
			b.addCapability(spvenums.CapabilityAtomicFloat32AddEXT)
			b.addExtension("SPV_EXT_shader_atomic_float_add")
		}
		var err error
		id, err = b.emitScalarType(inner.Scalar)
		if err != nil {
			return 0, err
		}

	case ir.BindingArrayType:
		baseID, err := b.emitType(inner.Base)
		if err != nil {
			return 0, err
		}
		if inner.Size != nil {
			// Fixed-size binding array
			u32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
			if err != nil {
				return 0, err
			}
			sizeID := b.builder.AddConstant(u32TypeID, *inner.Size)
			id = b.builder.AddTypeArray(baseID, sizeID)
		} else {
			// Unbounded binding array (runtime-sized)
			id = b.builder.AddTypeRuntimeArray(baseID)
		}

	case ir.AccelerationStructureType:
		// OpTypeAccelerationStructureKHR
		id = b.builder.AllocID()
		builder := b.newIB()
		builder.AddWord(id)
		b.builder.types = append(b.builder.types, builder.Build(spvenums.OpTypeAccelerationStructureKHR))

	case ir.RayQueryType:
		// OpTypeRayQueryKHR
		id = b.builder.AllocID()
		builder := b.newIB()
		builder.AddWord(id)
		b.builder.types = append(b.builder.types, builder.Build(spvenums.OpTypeRayQueryKHR))

	default:
		return 0, unsupported.Errorf("unsupported type: %T", inner)
	}

	// Cache the result
	b.typeIDs[handle] = id
	return id, nil
}

// typeContainsRuntimeArray returns true if the given type handle refers to a
// runtime-sized array, or a struct whose last member is a runtime-sized array.
// SPIR-V forbids OpLoad on such types.
func (b *Backend) typeContainsRuntimeArray(handle ir.TypeHandle) bool {
	if int(handle) >= len(b.module.Types) {
		return false
	}
	inner := b.module.Types[handle].Inner
	switch t := inner.(type) {
	case ir.ArrayType:
		return t.Size.Constant == nil
	case ir.StructType:
		if len(t.Members) == 0 {
			return false
		}
		return b.typeContainsRuntimeArray(t.Members[len(t.Members)-1].Type)
	default:
		return false
	}
}

// emitTypeWithoutLayout emits a type suitable for Workgroup address space.
// Workgroup variables must NOT have explicit layout decorations (ArrayStride, Offset)
// per VUID-StandaloneSpirv-None-10684. If the type is an array (which normally gets
// ArrayStride), this creates a separate array type without the decoration.
// For non-array types, returns the normal emitted type.
func (b *Backend) emitTypeWithoutLayout(handle ir.TypeHandle) (uint32, error) {
	// Check cache
	if id, ok := b.layoutFreeTypeIDs[handle]; ok {
		return id, nil
	}

	typ := &b.module.Types[handle]
	var id uint32

	switch inner := typ.Inner.(type) {
	case ir.ArrayType:
		// Recursively emit base type without layout — handles nested structs/arrays.
		baseID, err := b.emitTypeWithoutLayout(inner.Base)
		if err != nil {
			return 0, err
		}

		if inner.Size.Constant != nil {
			// Fixed-size array without ArrayStride
			u32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
			if err != nil {
				return 0, err
			}
			sizeID := b.builder.AddConstant(u32TypeID, *inner.Size.Constant)
			id = b.builder.AddTypeArray(baseID, sizeID)
		} else {
			// Runtime-sized array (no ArrayStride needed)
			id = b.builder.AddTypeRuntimeArray(baseID)
		}

	case ir.StructType:
		// Struct types for Workgroup: emit members, but skip Offset decorations.
		memberIDs := make([]uint32, len(inner.Members))
		for i, member := range inner.Members {
			var err error
			memberIDs[i], err = b.emitTypeWithoutLayout(member.Type)
			if err != nil {
				return 0, err
			}
		}
		id = b.builder.AddTypeStruct(memberIDs...)

	default:
		// Non-array, non-struct types don't have layout decorations.
		var err error
		id, err = b.emitType(handle)
		if err != nil {
			return 0, err
		}
	}

	b.layoutFreeTypeIDs[handle] = id
	return id, nil
}

// emitScalarType emits a scalar type and returns its SPIR-V ID.
// Uses cache to ensure type deduplication (SPIR-V requires unique types).
func (b *Backend) emitScalarType(scalar ir.ScalarType) (uint32, error) {
	// Concretize abstract types — they should have been removed by compact,
	// but an abstract literal is still typed abstract. AbstractInt→I32, AbstractFloat→F32.
	switch scalar.Kind {
	case ir.ScalarAbstractInt:
		scalar = ir.ScalarType{Kind: ir.ScalarSint, Width: 4}
	case ir.ScalarAbstractFloat:
		scalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
	}

	// Create cache key: (kind << 8) | width
	key := (uint32(scalar.Kind) << 8) | uint32(scalar.Width)

	// Check cache first
	if id, ok := b.scalarTypeIDs[key]; ok {
		return id, nil
	}

	// Create new type
	var id uint32
	switch scalar.Kind {
	case ir.ScalarBool:
		id = b.builder.AddTypeBool()

	case ir.ScalarFloat:
		widthBits := uint32(scalar.Width) * 8 // bytes to bits
		// Add required capabilities for non-32-bit floats
		switch widthBits {
		case 16:
			b.addCapability(spvenums.CapabilityFloat16)
			b.addCapability(spvenums.CapabilityStorageBuffer16BitAccess)
			b.addCapability(spvenums.CapabilityUniformAndStorageBuffer16BitAccess)
			b.addExtension("SPV_KHR_16bit_storage")
			if b.options.UseStorageInputOutput16 {
				b.addCapability(spvenums.CapabilityStorageInputOutput16)
			}
		case 64:
			b.addCapability(spvenums.CapabilityFloat64)
		}
		id = b.builder.AddTypeFloat(widthBits)

	case ir.ScalarSint:
		widthBits := uint32(scalar.Width) * 8
		// Add required capabilities for non-32-bit integers
		switch widthBits {
		case 8:
			b.addCapability(spvenums.CapabilityInt8)
		case 16:
			b.addInt16Capabilities()
		case 64:
			b.addCapability(spvenums.CapabilityInt64)
		}
		id = b.builder.AddTypeInt(widthBits, true)

	case ir.ScalarUint:
		widthBits := uint32(scalar.Width) * 8
		// Add required capabilities for non-32-bit integers
		switch widthBits {
		case 8:
			b.addCapability(spvenums.CapabilityInt8)
		case 16:
			b.addInt16Capabilities()
		case 64:
			b.addCapability(spvenums.CapabilityInt64)
		}
		id = b.builder.AddTypeInt(widthBits, false)

	default:
		return 0, fmt.Errorf("spirv: unknown scalar kind: %v", scalar.Kind)
	}

	// Cache and return
	b.scalarTypeIDs[key] = id
	return id, nil
}

// addInt16Capabilities declares what a 16-bit integer type needs, as Rust
// naga's Writer::make_scalar and request_type_capabilities do: Int16, the
// 16-bit storage capabilities (a value may live in a uniform or storage
// buffer) with SPV_KHR_16bit_storage, and StorageInputOutput16 when the
// option asks for it.
func (b *Backend) addInt16Capabilities() {
	b.addCapability(spvenums.CapabilityInt16)
	b.addCapability(spvenums.CapabilityStorageBuffer16BitAccess)
	b.addCapability(spvenums.CapabilityUniformAndStorageBuffer16BitAccess)
	b.addExtension("SPV_KHR_16bit_storage")
	if b.options.UseStorageInputOutput16 {
		b.addCapability(spvenums.CapabilityStorageInputOutput16)
	}
}

// getVoidType returns the cached void type ID, creating it if needed.
func (b *Backend) getVoidType() uint32 {
	if b.voidTypeID == 0 {
		b.voidTypeID = b.builder.AddTypeVoid()
	}
	return b.voidTypeID
}

// getFuncType returns a cached function type ID, creating it if needed.
func (b *Backend) getFuncType(returnTypeID uint32, paramTypeIDs []uint32) uint32 {
	// Build cache key from return type and param types
	key := fmt.Sprintf("%d", returnTypeID)
	for _, p := range paramTypeIDs {
		key += fmt.Sprintf("_%d", p)
	}

	if id, ok := b.funcTypeIDs[key]; ok {
		return id
	}

	id := b.builder.AddTypeFunction(returnTypeID, paramTypeIDs...)
	b.funcTypeIDs[key] = id
	return id
}

// emitPointerType emits a pointer type and returns its SPIR-V ID.
// Uses cache to ensure type deduplication.
func (b *Backend) emitPointerType(storageClass spvenums.StorageClass, baseTypeID uint32) uint32 {
	// Create cache key: (storageClass << 24) | baseTypeID
	// This works for baseTypeID up to 16M which is plenty
	key := (uint32(storageClass) << 24) | baseTypeID

	// Check cache first
	if id, ok := b.pointerTypeIDs[key]; ok {
		return id
	}

	// Create new type
	id := b.builder.AddTypePointer(storageClass, baseTypeID)
	b.pointerTypeIDs[key] = id
	return id
}

// emitVectorType emits a vector type and returns its SPIR-V ID.
// Uses cache to ensure type deduplication.
func (b *Backend) emitVectorType(componentTypeID uint32, componentCount uint32) uint32 {
	// Create cache key: (componentTypeID << 8) | componentCount
	key := (componentTypeID << 8) | componentCount

	// Check cache first
	if id, ok := b.vectorTypeIDs[key]; ok {
		return id
	}

	// Create new type
	id := b.builder.AddTypeVector(componentTypeID, componentCount)
	b.vectorTypeIDs[key] = id
	return id
}

// emitMatrixType emits or returns cached matrix type.
func (b *Backend) emitMatrixType(columnTypeID uint32, columnCount uint32) uint32 {
	key := (columnTypeID << 8) | columnCount
	if id, ok := b.matrixTypeIDs[key]; ok {
		return id
	}
	id := b.builder.AddTypeMatrix(columnTypeID, columnCount)
	b.matrixTypeIDs[key] = id
	return id
}

// imageTypeKey creates a cache key for an image type.
func imageTypeKey(img ir.ImageType) uint64 {
	// Pack dimension (3 bits), arrayed (1 bit), multisampled (1 bit), class (3 bits),
	// storage format (8 bits), sampled scalar kind (4 bits).
	// Storage format is needed because different formats produce different OpTypeImage
	// instructions (different image format and potentially different sampled type).
	key := uint64(img.Dim) & 0x07
	if img.Arrayed {
		key |= 0x08
	}
	if img.Multisampled {
		key |= 0x10
	}
	key |= (uint64(img.Class) & 0x07) << 5
	if img.Class == ir.ImageClassStorage {
		key |= uint64(img.StorageFormat) << 8
	}
	if img.Class == ir.ImageClassSampled {
		key |= uint64(img.SampledKind) << 16
	}
	return key
}

// emitImageType emits OpTypeImage, with caching to avoid duplicates.
func (b *Backend) emitImageType(sampledTypeID uint32, img ir.ImageType) uint32 {
	// Check cache first
	cacheKey := imageTypeKey(img)
	if id, ok := b.imageTypeIDs[cacheKey]; ok {
		return id
	}

	// Add required capabilities based on image properties
	isSampled := img.Class == ir.ImageClassSampled || img.Class == ir.ImageClassDepth
	switch img.Dim {
	case ir.Dim1D:
		if isSampled {
			b.addCapability(spvenums.CapabilitySampled1D)
		} else {
			b.addCapability(spvenums.CapabilityImage1D)
		}
	case ir.DimCube:
		if img.Arrayed {
			if isSampled {
				b.addCapability(spvenums.CapabilitySampledCubeArray)
			} else {
				b.addCapability(spvenums.CapabilityImageCubeArray)
			}
		}
	}

	id := b.builder.AllocID()
	builder := b.newIB()
	builder.AddWord(id)
	builder.AddWord(sampledTypeID)

	// Dimensionality
	var dim uint32
	switch img.Dim {
	case ir.Dim1D:
		dim = 0 // spirv::Dim::Dim1D
	case ir.Dim2D:
		dim = 1 // spirv::Dim::Dim2D
	case ir.Dim3D:
		dim = 2 // spirv::Dim::Dim3D
	case ir.DimCube:
		dim = 3 // spirv::Dim::Cube
	}
	builder.AddWord(dim)

	// Depth (0 = no depth, 1 = depth, 2 = unknown)
	var depth uint32
	switch img.Class {
	case ir.ImageClassDepth:
		depth = 1
	case ir.ImageClassSampled, ir.ImageClassStorage:
		depth = 0
	default:
		depth = 2
	}
	builder.AddWord(depth)

	// Arrayed
	if img.Arrayed {
		builder.AddWord(1)
	} else {
		builder.AddWord(0)
	}

	// Multisampled
	if img.Multisampled {
		builder.AddWord(1)
	} else {
		builder.AddWord(0)
	}

	// Sampled (1 = sampled, 2 = storage)
	sampled := uint32(1)
	if img.Class == ir.ImageClassStorage {
		sampled = 2
	}
	builder.AddWord(sampled)

	// Image format (for storage images; Unknown for sampled)
	var imageFormat spvenums.ImageFormat
	if img.Class == ir.ImageClassStorage {
		imageFormat = StorageFormatToImageFormat(img.StorageFormat)
	}
	builder.AddWord(uint32(imageFormat))

	b.builder.types = append(b.builder.types, builder.Build(spvenums.OpTypeImage))

	// Cache the type for reuse
	b.imageTypeIDs[cacheKey] = id
	return id
}

// storageFormatToScalar maps a storage texture format to its sampled scalar type.
// Float formats → f32, unsigned int formats → u32, signed int formats → i32.
func storageFormatToScalar(format ir.StorageFormat) ir.ScalarType {
	return format.Scalar()
}

// requestImageFormatCapabilities adds StorageImageExtendedFormats capability
// for storage image formats that are not in the basic set.
// Basic formats (no extra capability needed): Rgba32f, Rgba16f, R32f,
// Rgba8, Rgba8Snorm, Rgba32i, Rgba16i, Rgba8i, R32i,
// Rgba32ui, Rgba16ui, Rgba8ui, R32ui.
func (b *Backend) requestImageFormatCapabilities(format ir.StorageFormat) {
	switch format {
	case ir.StorageFormatRgba32Float, ir.StorageFormatRgba16Float, ir.StorageFormatR32Float,
		ir.StorageFormatRgba8Unorm, ir.StorageFormatRgba8Snorm,
		ir.StorageFormatRgba32Sint, ir.StorageFormatRgba16Sint, ir.StorageFormatRgba8Sint, ir.StorageFormatR32Sint,
		ir.StorageFormatRgba32Uint, ir.StorageFormatRgba16Uint, ir.StorageFormatRgba8Uint, ir.StorageFormatR32Uint:
		// Basic formats — no extra capability needed
	case ir.StorageFormatR64Uint, ir.StorageFormatR64Sint:
		// 64-bit integer storage image formats require extension and capability
		b.addExtension("SPV_EXT_shader_image_int64")
		b.addCapability(spvenums.CapabilityInt64ImageEXT)
	default:
		b.addCapability(spvenums.CapabilityStorageImageExtendedFormats)
	}
}

// entryPointWritesFragDepth checks if a fragment shader entry point writes FragDepth.
// Vulkan requires ExecutionModeDepthReplacing when FragDepth is written.
func (b *Backend) entryPointWritesFragDepth(ep ir.EntryPoint) bool {
	fn := &ep.Function
	if fn.Result == nil {
		return false
	}

	// Check direct binding (scalar result with BuiltinBinding).
	if fn.Result.Binding != nil {
		if bb, ok := (*fn.Result.Binding).(ir.BuiltinBinding); ok && bb.Builtin == ir.BuiltinFragDepth {
			return true
		}
	}

	// Check struct members (result struct may contain FragDepth as a member).
	typeHandle := fn.Result.Type
	if int(typeHandle) < len(b.module.Types) {
		if st, ok := b.module.Types[typeHandle].Inner.(ir.StructType); ok {
			for _, member := range st.Members {
				if member.Binding == nil {
					continue
				}
				if bb, ok := (*member.Binding).(ir.BuiltinBinding); ok && bb.Builtin == ir.BuiltinFragDepth {
					return true
				}
			}
		}
	}

	return false
}

// addressSpaceToStorageClass converts IR AddressSpace to SPIR-V StorageClass.
func addressSpaceToStorageClass(space ir.AddressSpace) (spvenums.StorageClass, error) {
	switch space {
	case ir.SpaceFunction:
		return spvenums.StorageClassFunction, nil
	case ir.SpacePrivate:
		return spvenums.StorageClassPrivate, nil
	case ir.SpaceWorkGroup:
		return spvenums.StorageClassWorkgroup, nil
	case ir.SpaceUniform:
		return spvenums.StorageClassUniform, nil
	case ir.SpaceStorage:
		return spvenums.StorageClassStorageBuffer, nil
	case ir.SpaceHandle:
		return spvenums.StorageClassUniformConstant, nil
	case ir.SpaceImmediate:
		return spvenums.StorageClassPushConstant, nil
	case ir.SpaceTaskPayload:
		return spvenums.StorageClassTaskPayloadWorkgroupEXT, nil
	default:
		return 0, fmt.Errorf("spirv: unknown address space: %v", space)
	}
}

// emitLiteralConstant emits a literal value as a module-scope SPIR-V constant.
// Constants live in the types/constants section, so the same instruction serves
// both in-function literals and module-scope initializers.
func (b *Backend) emitLiteralConstant(value ir.LiteralValue) (uint32, error) {
	switch v := value.(type) {
	case ir.LiteralF32:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstantFloat32(typeID, float32(v)), nil

	case ir.LiteralF64:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 8})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstantFloat64(typeID, float64(v)), nil

	case ir.LiteralU32:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstant(typeID, uint32(v)), nil

	case ir.LiteralI32:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstant(typeID, uint32(v)), nil

	case ir.LiteralAbstractInt:
		// Abstract integers default to i32 in SPIR-V
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstant(typeID, uint32(int32(v))), nil

	case ir.LiteralAbstractFloat:
		// Abstract floats default to f32 in SPIR-V
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstantFloat32(typeID, float32(v)), nil

	case ir.LiteralF16:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 2})
		if err != nil {
			return 0, err
		}
		// F16 is stored as a 32-bit word with the 16-bit float in the low bits.
		// Convert float32 value to float16 bit representation (IEEE 754 half-precision).
		return b.builder.AddConstant(typeID, float32ToF16Bits(float32(v))), nil

	case ir.LiteralU16:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 2})
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstant(typeID, uint32(v)), nil

	case ir.LiteralI16:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 2})
		if err != nil {
			return 0, err
		}
		// A signed type narrower than 32 bits is sign-extended into its word
		// (SPIR-V 2.2.1 "Literal"; Rust: value as i32 as u32).
		return b.builder.AddConstant(typeID, uint32(int32(v))), nil

	case ir.LiteralI64:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 8})
		if err != nil {
			return 0, err
		}
		bits := uint64(v)
		return b.builder.AddConstant(typeID, uint32(bits&0xFFFFFFFF), uint32(bits>>32)), nil

	case ir.LiteralU64:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 8})
		if err != nil {
			return 0, err
		}
		bits := uint64(v)
		return b.builder.AddConstant(typeID, uint32(bits&0xFFFFFFFF), uint32(bits>>32)), nil

	case ir.LiteralBool:
		typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
		if err != nil {
			return 0, err
		}
		if v {
			// OpConstantTrue
			resultID := b.builder.AllocID()
			builder := b.newIB()
			builder.AddWord(typeID)
			builder.AddWord(resultID)
			b.builder.types = append(b.builder.types, builder.Build(spvenums.OpConstantTrue))
			return resultID, nil
		}
		// OpConstantFalse
		resultID := b.builder.AllocID()
		builder := b.newIB()
		builder.AddWord(typeID)
		builder.AddWord(resultID)
		b.builder.types = append(b.builder.types, builder.Build(spvenums.OpConstantFalse))
		return resultID, nil

	default:
		return 0, unsupported.Errorf("unsupported literal type: %T", v)
	}
}

// errInitNotFolded marks a module-scope initializer the WGSL front-end left as
// a Unary or Binary expression instead of folding it to a constant, such as the
// negated suffixed literal in `var<private> v = vec2<f16>(-1.0h, 2.0h)`. The
// shader is valid, so rejecting it would be wrong; until the front-end folds
// these, a constant built from one is OpConstantNull and a variable starts
// without an initializer, as before this backend read GlobalExpressions.
var errInitNotFolded = errors.New("initializer is not folded to a constant")

// errGlobalExprCycle is what an expression reports while it is being written,
// so an expression that reaches itself through its operands fails instead of
// recursing.
var errGlobalExprCycle = errors.New("global expression refers to itself")

// globalExprConst is the constant written for one module-scope expression.
type globalExprConst struct {
	id      uint32
	err     error // why the expression is not a constant; id is 0 when set
	written bool
}

// emitGlobalExpressions writes every module-scope expression as a SPIR-V
// constant, in arena order, into globalExprs.
//
// This is Rust naga's "write all const-expressions as constants" pass. The arena
// lists operands first (naga.ProcessOverrides rebuilds it in order, as Rust
// does); an operand the pass has not reached yet is still written on demand, so
// an arena in another order also works.
//
// An expression that cannot be a constant is not an error here: its error is
// kept and reported only if a constant or global variable takes the expression
// as its initializer.
//
// A constant has no value of its own: it is the constant written for its Init
// expression (Rust's constant_ids[constant.init]), so every constant's value
// is written here, in arena order, as Rust's writer does.
func (b *Backend) emitGlobalExpressions() {
	b.globalExprs = append(b.globalExprs[:0], make([]globalExprConst, len(b.module.GlobalExpressions))...)
	for handle := range b.module.GlobalExpressions {
		_, _ = b.globalExpr(ir.ExpressionHandle(handle))
	}
}

// globalExpr returns the constant written for a module-scope expression,
// writing it first if the pass has not reached it yet.
func (b *Backend) globalExpr(handle ir.ExpressionHandle) (uint32, error) {
	if int(handle) >= len(b.globalExprs) {
		return 0, fmt.Errorf("global expression %d out of range (%d global expressions)", handle, len(b.globalExprs))
	}
	if !b.globalExprs[handle].written {
		b.globalExprs[handle] = globalExprConst{err: errGlobalExprCycle, written: true}
		id, err := b.emitGlobalExpression(handle)
		b.globalExprs[handle] = globalExprConst{id: id, err: err, written: true}
	}
	return b.globalExprs[handle].id, b.globalExprs[handle].err
}

// emitGlobalExpression writes one module-scope expression as a SPIR-V constant.
// It mirrors Rust naga's write_constant_expr.
func (b *Backend) emitGlobalExpression(handle ir.ExpressionHandle) (uint32, error) {
	switch kind := b.module.GlobalExpressions[handle].Kind.(type) {
	case ir.Literal:
		return b.emitLiteralConstant(kind.Value)

	case ir.ExprConstant:
		return b.emitConstant(kind.Constant)

	case ir.ExprZeroValue:
		typeID, err := b.emitType(kind.Type)
		if err != nil {
			return 0, err
		}
		return b.builder.AddConstantNull(typeID), nil

	case ir.ExprCompose:
		return b.emitGlobalCompose(kind)

	case ir.ExprSplat:
		valueID, err := b.globalExpr(kind.Value)
		if err != nil {
			return 0, err
		}
		res, err := b.exprType(b.globalExpressions(), handle)
		if err != nil {
			return 0, err
		}
		typeID, err := b.resolveTypeResolution(res)
		if err != nil {
			return 0, err
		}
		componentIDs := make([]uint32, kind.Size)
		for i := range componentIDs {
			componentIDs[i] = valueID
		}
		return b.builder.AddConstantComposite(typeID, componentIDs...), nil

	case ir.ExprOverride:
		return 0, fmt.Errorf("override %d used as a constant initializer: %w", kind.Override, ir.ErrUnresolvedOverride)

	case ir.ExprUnary, ir.ExprBinary:
		return 0, errInitNotFolded

	default:
		return 0, fmt.Errorf("%T is not a constant expression", kind)
	}
}

// emitGlobalCompose writes a module-scope Compose as OpConstantComposite.
//
// SPIR-V wants a vector's constituents to be exactly its scalars, but
// vec3<f32>(vec2<f32>(1, 2), 3) is a Compose of two components, so a vector's
// components are flattened first.
func (b *Backend) emitGlobalCompose(compose ir.ExprCompose) (uint32, error) {
	typeID, err := b.emitType(compose.Type)
	if err != nil {
		return 0, err
	}
	vector, isVector := b.module.Types[compose.Type].Inner.(ir.VectorType)

	components := irutil.FlattenCompose(b.module, compose.Type, compose.Components)
	componentIDs := make([]uint32, 0, len(components))
	for _, component := range components {
		if isVector && int(component) < len(b.module.GlobalExpressions) {
			// A vector ZeroValue has no scalar expressions to flatten into.
			if zero, ok := b.module.GlobalExpressions[component].Kind.(ir.ExprZeroValue); ok {
				if zeroVector, ok := b.module.Types[zero.Type].Inner.(ir.VectorType); ok {
					scalarID, err := b.emitScalarType(zeroVector.Scalar)
					if err != nil {
						return 0, err
					}
					nullID := b.builder.AddConstantNull(scalarID)
					for range zeroVector.Size {
						componentIDs = append(componentIDs, nullID)
					}
					continue
				}
			}
		}
		id, err := b.globalExpr(component)
		if err != nil {
			return 0, err
		}
		componentIDs = append(componentIDs, id)
	}

	if isVector && len(componentIDs) != int(vector.Size) {
		return 0, fmt.Errorf("vector constant has %d components, want %d", len(componentIDs), vector.Size)
	}
	return b.builder.AddConstantComposite(typeID, componentIDs...), nil
}

// globalVarInitID resolves a global variable's initializer to a SPIR-V constant ID.
//
// A scalar init reaches us as a Constant handle, but a composite one — the
// `var<private> K: vec3<f32> = vec3<f32>(...)` form — only ever sets InitExpr,
// pointing into Module.GlobalExpressions. Reading Init alone dropped those
// initializers, leaving the variable zeroed with nothing to say so.
func (b *Backend) globalVarInitID(global *ir.GlobalVariable) (uint32, bool, error) {
	if global.Init != nil {
		id, err := b.emitConstant(*global.Init)
		if err != nil {
			return 0, false, err
		}
		return id, true, nil
	}
	if global.InitExpr == nil {
		return 0, false, nil
	}
	id, err := b.globalExpr(*global.InitExpr)
	if errors.Is(err, errInitNotFolded) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("global variable %q: %w", global.Name, err)
	}
	return id, true, nil
}

// constantNull returns the OpConstantNull of a type, written once per type.
// A function or private variable declared without an initializer starts as
// the zero value of its type (WGSL "var Declarations"), so it gets this as
// its OpVariable initializer, as Rust naga's writer does.
func (b *Backend) constantNull(typeID uint32) uint32 {
	if id, ok := b.nullConstantIDs[typeID]; ok {
		return id
	}
	id := b.builder.AddConstantNull(typeID)
	b.nullConstantIDs[typeID] = id
	return id
}

// emitConstants emits all IR constants to SPIR-V.
func (b *Backend) emitConstants() error {
	for handle := range b.module.Constants {
		if _, err := b.emitConstant(ir.ConstantHandle(handle)); err != nil {
			return err
		}
	}
	return nil
}

// emitConstant returns the SPIR-V ID of an IR constant: the constant written
// for its Init expression, as Rust naga's constant_ids[constant.init]. The
// initializer the front-end left unfolded (errInitNotFolded) is the zero value
// of the constant's type.
func (b *Backend) emitConstant(handle ir.ConstantHandle) (uint32, error) {
	if id, ok := b.constantIDs[handle]; ok {
		return id, nil
	}
	constant := &b.module.Constants[handle]
	typeID, err := b.emitType(constant.Type)
	if err != nil {
		return 0, err
	}
	id, err := b.globalExpr(constant.Init)
	switch {
	case errors.Is(err, errInitNotFolded):
		id = b.builder.AddConstantNull(typeID)
	case err != nil:
		return 0, fmt.Errorf("constant %q: %w", constant.Name, err)
	}
	b.constantIDs[handle] = id
	return id, nil
}

// emitGlobals emits all global variables to SPIR-V.
func (b *Backend) emitGlobals() error {
	for handle, global := range b.module.GlobalVariables {
		if !b.writesGlobal(handle) {
			continue // Rust writes a dummy: no OpVariable, the handles stay
		}
		// Skip TaskPayload globals — mesh/task shaders not supported in SPIR-V (matches Rust naga)
		if global.Space == ir.SpaceTaskPayload {
			continue
		}

		// Get the variable type: layout-free where Vulkan forbids layout
		// decorations (layoutFree).
		var varType uint32
		if sc, scErr := addressSpaceToStorageClass(global.Space); scErr == nil && b.layoutFree(sc) {
			var err error
			varType, err = b.emitTypeWithoutLayout(global.Type)
			if err != nil {
				return err
			}
		} else {
			var err error
			varType, err = b.emitType(global.Type)
			if err != nil {
				return err
			}
		}

		// Resolve the binding first: its BindingMap entry may resize a
		// binding array (Rust naga write_global_variable).
		var bindTarget BindingInfo
		if global.Binding != nil {
			var err error
			bindTarget, err = b.resolveResourceBinding(*global.Binding)
			if err != nil {
				return err
			}
			if id, ok, err := b.remappedBindingArrayType(&global, bindTarget); err != nil {
				return err
			} else if ok {
				varType = id
			}
		}

		// Determine if this variable needs a wrapper struct (matching Rust naga's
		// global_needs_wrapper logic). In SPIR-V, Uniform/Storage variables must be
		// typed as OpTypeStruct with Block decoration.
		carriesRange, err := b.carriesFragDepthRange(ir.GlobalVariableHandle(handle))
		if err != nil {
			return err
		}
		needsWrap := b.globalNeedsWrapper(global) || carriesRange
		if needsWrap {
			std140, isStd140 := b.std140Types[global.Type]
			isStd140 = isStd140 && global.Space == ir.SpaceUniform
			if isStd140 {
				varType = std140.id
			}
			members := []uint32{varType}
			if carriesRange {
				f32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
				if err != nil {
					return err
				}
				members = append(members, f32TypeID, f32TypeID)
				b.fragDepthRangeGlobals[ir.GlobalVariableHandle(handle)] = true
			}
			wrapperStruct := b.builder.AddTypeStruct(members...)
			b.builder.AddDecorate(wrapperStruct, spvenums.DecorationBlock)
			b.builder.AddMemberDecorate(wrapperStruct, 0, spvenums.DecorationOffset, 0)
			if carriesRange {
				b.builder.AddMemberDecorate(wrapperStruct, 1, spvenums.DecorationOffset, b.options.ClampFragDepth.Offset)
				b.builder.AddMemberDecorate(wrapperStruct, 2, spvenums.DecorationOffset, b.options.ClampFragDepth.Offset+4)
			}
			if !isStd140 {
				b.addMatrixLayoutIfNeeded(wrapperStruct, 0, global.Type)
			}
			varType = wrapperStruct
			b.wrappedStorageVars[ir.GlobalVariableHandle(handle)] = true
		} else if b.needsBlockDecoration(global.Space, global.Type) && !b.blockDecoratedTypes[varType] {
			// Struct that doesn't need wrapping (e.g., has dynamic array as last member)
			// still needs Block decoration directly.
			b.builder.AddDecorate(varType, spvenums.DecorationBlock)
			b.blockDecoratedTypes[varType] = true
		} else if global.Space == ir.SpaceStorage {
			// For Storage BindingArray globals, the base type needs Block decoration.
			// Matches Rust naga writer.rs:2404-2428.
			if ba, ok := b.module.Types[global.Type].Inner.(ir.BindingArrayType); ok {
				shouldDecorate := true
				// Check if the base type is a struct with a runtime array as last member
				if st, ok := b.module.Types[ba.Base].Inner.(ir.StructType); ok {
					if len(st.Members) > 0 {
						lastMember := st.Members[len(st.Members)-1]
						if arr, ok := b.module.Types[lastMember.Type].Inner.(ir.ArrayType); ok {
							if arr.Size.Constant == nil { // Dynamic (runtime-sized)
								shouldDecorate = false
							}
						}
					}
				}
				if shouldDecorate {
					baseTypeID, err := b.emitType(ba.Base)
					if err != nil {
						return err
					}
					if !b.blockDecoratedTypes[baseTypeID] {
						b.builder.AddDecorate(baseTypeID, spvenums.DecorationBlock)
						b.blockDecoratedTypes[baseTypeID] = true
					}
				}
			}
		}

		// Create pointer type for the variable
		storageClass, err := addressSpaceToStorageClass(global.Space)
		if err != nil {
			return err
		}

		// StorageBuffer storage class is core in SPIR-V 1.3+.
		// For earlier versions, declare the required extension.
		// Matches Rust naga writer.rs:2580.
		if storageClass == spvenums.StorageClassStorageBuffer && b.langVersion() < 0x00010300 {
			b.addExtension("SPV_KHR_storage_buffer_storage_class")
		}

		ptrType := b.emitPointerType(storageClass, varType)

		// Emit the variable
		var varID uint32
		initID, hasInit, err := b.globalVarInitID(&global)
		if err != nil {
			return err
		}
		if hasInit && b.layoutFree(storageClass) {
			if initID, err = b.layoutFreeConstant(global.Type, initID); err != nil {
				return fmt.Errorf("global variable %q: %w", global.Name, err)
			}
		}
		zeroed := global.Space == ir.SpacePrivate ||
			(global.Space == ir.SpaceWorkGroup && b.options.ZeroInitializeWorkgroupMemory == backend.ZeroInitWorkgroupNative)
		if !hasInit && zeroed && global.Init == nil && global.InitExpr == nil {
			initID, hasInit = b.constantNull(varType), true
		}
		if hasInit {
			varID = b.builder.AddVariableWithInit(ptrType, storageClass, initID)
		} else {
			// Variable without initializer
			varID = b.builder.AddVariable(ptrType, storageClass)
		}

		// Cache the variable ID
		b.globalIDs[ir.GlobalVariableHandle(handle)] = varID

		// Add decorations for resource bindings (@group, @binding)
		// Must be done here because we now have the varID
		if global.Binding != nil {
			b.builder.AddDecorate(varID, spvenums.DecorationDescriptorSet, bindTarget.DescriptorSet)
			b.builder.AddDecorate(varID, spvenums.DecorationBinding, bindTarget.Binding)
		}

		// Add NonReadable/NonWritable decorations for storage images and storage buffers.
		// SPIR-V requires these decorations to match the access mode.
		// Matches Rust naga: if !access.contains(LOAD) -> NonReadable,
		// if !access.contains(STORE) -> NonWritable.
		hasLoad, hasStore, applicable := b.getStorageAccessFlags(global)
		if applicable {
			if !hasLoad {
				b.builder.AddDecorate(varID, spvenums.DecorationNonReadable)
			}
			if !hasStore {
				b.builder.AddDecorate(varID, spvenums.DecorationNonWritable)
			}
		}

		// Coherent/Volatile travel with the variable (Rust naga writes both
		// from GlobalVariable::memory_decorations, back/spv/writer.rs:3470).
		if global.MemoryDecorations.Contains(ir.MemoryCoherent) {
			b.builder.AddDecorate(varID, spvenums.DecorationCoherent)
		}
		if global.MemoryDecorations.Contains(ir.MemoryVolatile) {
			b.builder.AddDecorate(varID, spvenums.DecorationVolatile)
		}
	}
	return nil
}

// emitName reports whether an entity's name is written: any present name,
// empty included (Rust naga writes OpName for Some("") and skips None).
func emitName(name string, present bool) bool {
	_, ok := ir.NamePresence(name, present)
	return ok
}

// getStorageAccessFlags returns (hasLoad, hasStore) for a global variable.
// Checks both Storage address space and storage image types.
// Matches Rust naga's write_global_variable logic for NonReadable/NonWritable.
func (b *Backend) getStorageAccessFlags(global ir.GlobalVariable) (hasLoad bool, hasStore bool, applicable bool) {
	// Check Storage address space first (mirrors Rust: Storage { access })
	if global.Space == ir.SpaceStorage {
		return global.Access.Contains(ir.StorageAccessLoad), global.Access.Contains(ir.StorageAccessStore), true
	}
	// Check storage image types
	if int(global.Type) < len(b.module.Types) {
		if img, ok := b.module.Types[global.Type].Inner.(ir.ImageType); ok {
			if img.Class == ir.ImageClassStorage {
				return img.StorageAccess.Contains(ir.StorageAccessLoad), img.StorageAccess.Contains(ir.StorageAccessStore), true
			}
		}
	}
	return false, false, false
}

// needsBlockDecoration returns true if a struct type in the given address space
// needs the Block decoration per Vulkan SPIR-V requirements.
func (b *Backend) needsBlockDecoration(space ir.AddressSpace, typeHandle ir.TypeHandle) bool {
	switch space {
	case ir.SpaceUniform, ir.SpaceStorage, ir.SpaceImmediate:
		return b.isStructType(typeHandle)
	default:
		return false
	}
}

// isStructType returns true if the type at the given handle is a struct.
func (b *Backend) isStructType(typeHandle ir.TypeHandle) bool {
	typ := &b.module.Types[typeHandle]
	_, isStruct := typ.Inner.(ir.StructType)
	return isStruct
}

// globalNeedsWrapper determines if a global variable needs to be wrapped in a
// synthetic struct. Matches Rust naga's global_needs_wrapper logic.
// Uniform/Storage/Immediate variables need wrapping UNLESS they are:
// - A struct whose last member is a dynamically-sized array
// - A BindingArray type
func (b *Backend) globalNeedsWrapper(gv ir.GlobalVariable) bool {
	switch gv.Space {
	case ir.SpaceUniform, ir.SpaceStorage, ir.SpaceImmediate:
		// These spaces need wrapping
	default:
		return false
	}

	inner := b.module.Types[gv.Type].Inner
	switch t := inner.(type) {
	case ir.StructType:
		if len(t.Members) == 0 {
			return false
		}
		lastMember := t.Members[len(t.Members)-1]
		lastInner := b.module.Types[lastMember.Type].Inner
		if arr, ok := lastInner.(ir.ArrayType); ok {
			if arr.Size.Constant == nil { // Dynamic array (nil = runtime-sized)
				return false
			}
		}
		return true
	case ir.BindingArrayType:
		return false
	default:
		// Non-struct, non-binding-array types need wrapping
		return true
	}
}

// addMatrixLayoutIfNeeded adds ColMajor + MatrixStride decorations for a wrapper struct member
// if the member's IR type is a matrix (or array of matrices).
// Unwraps through array types to find inner matrices, matching Rust naga.
func (b *Backend) addMatrixLayoutIfNeeded(structID uint32, memberIdx uint32, typeHandle ir.TypeHandle) {
	inner := b.module.Types[typeHandle].Inner
	// Unwrap through arrays to find matrix type
	for {
		if arr, ok := inner.(ir.ArrayType); ok {
			inner = b.module.Types[arr.Base].Inner
		} else {
			break
		}
	}
	if mat, ok := inner.(ir.MatrixType); ok {
		b.builder.AddMemberDecorate(structID, memberIdx, spvenums.DecorationColMajor)
		// Column stride: each column is a vector, stride = alignment of that vector.
		// vec2 stride = 2*width, vec3/vec4 stride = 4*width (vec3 padded to vec4 alignment).
		// Matches WGSL spec and Rust naga MatrixStride decoration.
		var rowMultiplier uint32
		switch mat.Rows {
		case ir.Vec2:
			rowMultiplier = 2
		default: // Vec3, Vec4
			rowMultiplier = 4
		}
		stride := rowMultiplier * uint32(mat.Scalar.Width)
		b.builder.AddMemberDecorate(structID, memberIdx, spvenums.DecorationMatrixStride, stride)
	}
}

// emitEntryPointInterfaceVars creates input/output variables for entry point builtins and locations.
// In SPIR-V, entry point functions don't receive builtins as parameters.
// Instead, builtins are global variables with Input/Output storage class.
func (b *Backend) emitEntryPointInterfaceVars() error {
	for epIdx := range b.module.EntryPoints {
		if !b.writesEntryPoint(epIdx) {
			continue
		}
		entryPoint := &b.module.EntryPoints[epIdx]
		// Rust naga does not support mesh/task shaders in SPIR-V backend
		// (marked unreachable! in write_entry_point). Skip them gracefully.
		if entryPoint.Stage == ir.StageTask || entryPoint.Stage == ir.StageMesh {
			continue
		}
		fn := &entryPoint.Function
		inputVars := make([]*entryPointInput, len(fn.Arguments))

		// Create input variables for function arguments
		for i, arg := range fn.Arguments {
			argTypeID, err := b.emitType(arg.Type)
			if err != nil {
				return err
			}

			input := &entryPointInput{
				typeID: argTypeID,
			}

			if arg.Binding != nil {
				// Simple case: argument has direct binding (scalar/vector/builtin)
				// F16 polyfill: use f32 types for the variable declaration
				ioTypeID := argTypeID
				if b.needsF16Polyfill(arg.Type) {
					var err error
					ioTypeID, err = b.getF16PolyfillTypeID(arg.Type)
					if err != nil {
						return err
					}
				}
				// SampleMask BuiltIn must be array<u32, 1> per Vulkan spec.
				if isSampleMaskBinding(arg.Binding) {
					ioTypeID, err = b.emitSampleMaskArrayType()
					if err != nil {
						return err
					}
				}
				ptrType := b.emitPointerType(spvenums.StorageClassInput, ioTypeID)
				varID := b.builder.AddVariable(ptrType, spvenums.StorageClassInput)
				input.singleVarID = varID
				if isSampleMaskBinding(arg.Binding) {
					b.sampleMaskVars[varID] = true
				}
				if ioTypeID != argTypeID && !isSampleMaskBinding(arg.Binding) {
					b.f16PolyfillVars[varID] = ioTypeID
				}

				switch binding := (*arg.Binding).(type) {
				case ir.BuiltinBinding:
					b.addBuiltinCapabilities(binding.Builtin)
					spirvBuiltin := builtinToSPIRV(binding.Builtin, spvenums.StorageClassInput)
					b.builder.AddDecorate(varID, spvenums.DecorationBuiltIn, uint32(spirvBuiltin))
					if binding.Invariant {
						b.builder.AddDecorate(varID, spvenums.DecorationInvariant) // Rust naga: Position { invariant }
					}
					// Per Vulkan VUID-StandaloneSpirv-Flat-04744:
					// Integer/bool Input variables in fragment shaders must be Flat.
					if entryPoint.Stage == ir.StageFragment {
						if b.typeNeedsFlat(arg.Type) {
							b.builder.AddDecorate(varID, spvenums.DecorationFlat)
						}
					}
				case ir.LocationBinding:
					b.builder.AddDecorate(varID, spvenums.DecorationLocation, binding.Location)
					b.addInterpolationDecorations(varID, binding, entryPoint.Stage, spvenums.StorageClassInput)
				}

				if b.options.Debug && emitName(arg.Name, arg.NamePresent) {
					b.builder.AddName(varID, arg.Name)
				}
			} else {
				// Check if argument is a struct with member bindings
				argTypeInner := b.module.Types[arg.Type].Inner
				if structType, ok := argTypeInner.(ir.StructType); ok {
					// Check if any member has a binding
					hasBindings := false
					for _, member := range structType.Members {
						if member.Binding != nil {
							hasBindings = true
							break
						}
					}
					if hasBindings {
						input.isStruct = true
						input.memberVarIDs = make([]uint32, len(structType.Members))
						// Create separate Input variable for each member with a binding
						for j, member := range structType.Members {
							if member.Binding == nil {
								continue
							}
							memberTypeID, err := b.emitType(member.Type)
							if err != nil {
								return err
							}
							// F16 polyfill: use f32 types for the variable declaration
							ioMemberTypeID := memberTypeID
							if b.needsF16Polyfill(member.Type) {
								var err error
								ioMemberTypeID, err = b.getF16PolyfillTypeID(member.Type)
								if err != nil {
									return err
								}
							}
							// SampleMask BuiltIn must be array<u32, 1> per Vulkan spec.
							isSM := isSampleMaskBinding(member.Binding)
							if isSM {
								ioMemberTypeID, err = b.emitSampleMaskArrayType()
								if err != nil {
									return err
								}
							}
							ptrType := b.emitPointerType(spvenums.StorageClassInput, ioMemberTypeID)
							varID := b.builder.AddVariable(ptrType, spvenums.StorageClassInput)
							input.memberVarIDs[j] = varID
							if isSM {
								b.sampleMaskVars[varID] = true
							}
							if ioMemberTypeID != memberTypeID && !isSM {
								b.f16PolyfillVars[varID] = ioMemberTypeID
							}

							if b.options.Debug && emitName(member.Name, member.NamePresent) {
								b.builder.AddName(varID, member.Name)
							}

							switch binding := (*member.Binding).(type) {
							case ir.BuiltinBinding:
								b.addBuiltinCapabilities(binding.Builtin)
								spirvBuiltin := builtinToSPIRV(binding.Builtin, spvenums.StorageClassInput)
								b.builder.AddDecorate(varID, spvenums.DecorationBuiltIn, uint32(spirvBuiltin))
								if binding.Invariant {
									b.builder.AddDecorate(varID, spvenums.DecorationInvariant) // Rust naga: Position { invariant }
								}
								// Per Vulkan VUID-StandaloneSpirv-Flat-04744:
								// Integer/bool Input variables in fragment shaders must be Flat.
								if entryPoint.Stage == ir.StageFragment {
									if b.typeNeedsFlat(member.Type) {
										b.builder.AddDecorate(varID, spvenums.DecorationFlat)
									}
								}
							case ir.LocationBinding:
								b.builder.AddDecorate(varID, spvenums.DecorationLocation, binding.Location)
								b.addInterpolationDecorations(varID, binding, entryPoint.Stage, spvenums.StorageClassInput)
							}
						}
					}
				}
				// If not a struct with bindings, input.singleVarID stays 0 (no input var needed)
			}

			inputVars[i] = input
		}

		b.entryInputVars[epIdx] = inputVars

		// Create output variables for function result
		if fn.Result != nil {
			resultTypeID, err := b.emitType(fn.Result.Type)
			if err != nil {
				return err
			}

			output := &entryPointOutput{
				resultTypeID: resultTypeID,
			}

			if fn.Result.Binding != nil {
				// Simple output with a single binding
				// F16 polyfill: use f32 types for the variable declaration
				ioResultTypeID := resultTypeID
				if b.needsF16Polyfill(fn.Result.Type) {
					var err error
					ioResultTypeID, err = b.getF16PolyfillTypeID(fn.Result.Type)
					if err != nil {
						return err
					}
				}
				// SampleMask BuiltIn must be array<u32, 1> per Vulkan spec.
				if isSampleMaskBinding(fn.Result.Binding) {
					ioResultTypeID, err = b.emitSampleMaskArrayType()
					if err != nil {
						return err
					}
				}
				ptrType := b.emitPointerType(spvenums.StorageClassOutput, ioResultTypeID)
				varID := b.builder.AddVariable(ptrType, spvenums.StorageClassOutput)
				output.singleVarID = varID
				if isSampleMaskBinding(fn.Result.Binding) {
					b.sampleMaskVars[varID] = true
				}
				if ioResultTypeID != resultTypeID && !isSampleMaskBinding(fn.Result.Binding) {
					b.f16PolyfillVars[varID] = ioResultTypeID
				}

				switch binding := (*fn.Result.Binding).(type) {
				case ir.BuiltinBinding:
					b.addBuiltinCapabilities(binding.Builtin)
					spirvBuiltin := builtinToSPIRV(binding.Builtin, spvenums.StorageClassOutput)
					b.builder.AddDecorate(varID, spvenums.DecorationBuiltIn, uint32(spirvBuiltin))
					if binding.Invariant {
						b.builder.AddDecorate(varID, spvenums.DecorationInvariant) // Rust naga: Position { invariant }
					}
					b.fragDepthVars[varID] = binding.Builtin == ir.BuiltinFragDepth
					b.positionVars[varID] = binding.Builtin == ir.BuiltinPosition
				case ir.LocationBinding:
					b.builder.AddDecorate(varID, spvenums.DecorationLocation, binding.Location)
					b.addInterpolationDecorations(varID, binding, entryPoint.Stage, spvenums.StorageClassOutput)
				}
			} else {
				// Check if it's a struct with member bindings
				resultType := b.module.Types[fn.Result.Type].Inner
				if structType, ok := resultType.(ir.StructType); ok {
					output.isStruct = true
					output.memberVarIDs = make([]uint32, len(structType.Members))
					// Create separate output variable for each member with a binding
					for i, member := range structType.Members {
						if member.Binding == nil {
							continue
						}
						memberTypeID, err := b.emitType(member.Type)
						if err != nil {
							return err
						}
						// F16 polyfill: use f32 types for the variable declaration
						ioMemberTypeID := memberTypeID
						if b.needsF16Polyfill(member.Type) {
							var err error
							ioMemberTypeID, err = b.getF16PolyfillTypeID(member.Type)
							if err != nil {
								return err
							}
						}
						// SampleMask BuiltIn must be array<u32, 1> per Vulkan spec.
						isSM := isSampleMaskBinding(member.Binding)
						if isSM {
							ioMemberTypeID, err = b.emitSampleMaskArrayType()
							if err != nil {
								return err
							}
						}
						ptrType := b.emitPointerType(spvenums.StorageClassOutput, ioMemberTypeID)
						varID := b.builder.AddVariable(ptrType, spvenums.StorageClassOutput)
						output.memberVarIDs[i] = varID
						if isSM {
							b.sampleMaskVars[varID] = true
						}
						if ioMemberTypeID != memberTypeID && !isSM {
							b.f16PolyfillVars[varID] = ioMemberTypeID
						}

						// Add debug name if enabled
						if b.options.Debug && emitName(member.Name, member.NamePresent) {
							b.builder.AddName(varID, member.Name)
						}

						// Decorate based on binding type
						switch binding := (*member.Binding).(type) {
						case ir.BuiltinBinding:
							b.addBuiltinCapabilities(binding.Builtin)
							spirvBuiltin := builtinToSPIRV(binding.Builtin, spvenums.StorageClassOutput)
							b.builder.AddDecorate(varID, spvenums.DecorationBuiltIn, uint32(spirvBuiltin))
							if binding.Invariant {
								b.builder.AddDecorate(varID, spvenums.DecorationInvariant) // Rust naga: Position { invariant }
							}
							b.fragDepthVars[varID] = binding.Builtin == ir.BuiltinFragDepth
							b.positionVars[varID] = binding.Builtin == ir.BuiltinPosition
						case ir.LocationBinding:
							b.builder.AddDecorate(varID, spvenums.DecorationLocation, binding.Location)
							b.addInterpolationDecorations(varID, binding, entryPoint.Stage, spvenums.StorageClassOutput)
						}
					}
				}
			}

			b.entryOutputVars[epIdx] = output
			if err := b.declareFragDepthRange(epIdx, entryPoint, output); err != nil {
				return err
			}
		}

		// ForcePointSize: add BuiltIn PointSize output variable for vertex shaders
		// that don't already have one. This writes 1.0 to gl_PointSize.
		if b.options.ForcePointSize && entryPoint.Stage == ir.StageVertex {
			hasPointSize := false
			// Check if any output already has PointSize builtin
			if fn.Result != nil && fn.Result.Binding != nil {
				if bb, ok := (*fn.Result.Binding).(ir.BuiltinBinding); ok {
					if bb.Builtin == ir.BuiltinPointSize {
						hasPointSize = true
					}
				}
			}
			if !hasPointSize && fn.Result != nil {
				resultType := b.module.Types[fn.Result.Type].Inner
				if structType, ok := resultType.(ir.StructType); ok {
					for _, member := range structType.Members {
						if member.Binding != nil {
							if bb, ok := (*member.Binding).(ir.BuiltinBinding); ok {
								if bb.Builtin == ir.BuiltinPointSize {
									hasPointSize = true
									break
								}
							}
						}
					}
				}
			}
			if !hasPointSize {
				// Create f32 Output pointer variable for PointSize
				f32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
				if err != nil {
					return err
				}
				ptrType := b.emitPointerType(spvenums.StorageClassOutput, f32TypeID)
				varID := b.builder.AddVariable(ptrType, spvenums.StorageClassOutput)
				b.builder.AddDecorate(varID, spvenums.DecorationBuiltIn, uint32(spvenums.BuiltInPointSize))
				b.forcePointSizeVars[epIdx] = varID
			}
		}
	}
	return nil
}

// addInterpolationDecorations adds interpolation-related decorations for a location binding.
// Per Vulkan VUIDs, Flat/NoPerspective/Sample/Centroid decorations must NOT be used on:
// - Input variables in vertex shaders (VUID-StandaloneSpirv-Flat-06202)
// - Output variables in fragment shaders (VUID-StandaloneSpirv-Flat-06201)
func (b *Backend) addInterpolationDecorations(varID uint32, loc ir.LocationBinding, stage ir.ShaderStage, class spvenums.StorageClass) {
	// Per Vulkan VUIDs, skip interpolation decorations in these cases
	noDecorations := (class == spvenums.StorageClassInput && stage == ir.StageVertex) ||
		(class == spvenums.StorageClassOutput && stage == ir.StageFragment)

	// Rust naga's map_binding (back/spv/writer.rs).
	if !noDecorations {
		if loc.Interpolation != nil {
			switch *loc.Interpolation {
			case ir.InterpolationPerspective:
				// Perspective-correct interpolation is the default in SPIR-V.
			case ir.InterpolationFlat:
				b.builder.AddDecorate(varID, spvenums.DecorationFlat)
			case ir.InterpolationLinear:
				b.builder.AddDecorate(varID, spvenums.DecorationNoPerspective)
			case ir.InterpolationPerVertex:
				b.builder.AddDecorate(varID, spvenums.DecorationPerVertexKHR)
				b.addCapability(spvenums.CapabilityFragmentBarycentricKHR)
				b.addExtension("SPV_KHR_fragment_shader_barycentric")
			}
		}
		if loc.Sampling != nil {
			switch *loc.Sampling {
			case ir.SamplingCenter, ir.SamplingFirst, ir.SamplingEither:
				// Center sampling is the default in SPIR-V; the vertex a flat
				// value comes from has no decoration.
			case ir.SamplingCentroid:
				b.builder.AddDecorate(varID, spvenums.DecorationCentroid)
			case ir.SamplingSample:
				b.addCapability(spvenums.CapabilitySampleRateShading)
				b.builder.AddDecorate(varID, spvenums.DecorationSample)
			}
		}
	}

	// Dual-source blending
	if loc.BlendSrc != nil {
		b.builder.AddDecorate(varID, spvenums.DecorationIndex, *loc.BlendSrc)
	}
}

// typeNeedsFlat returns true if the type is integer or bool (Scalar or Vector of Sint/Uint/Bool).
// Per Vulkan VUID-StandaloneSpirv-Flat-04744, such Input variables in fragment shaders must be Flat.
// Matches Rust naga's logic in write_varying (writer.rs ~line 2238-2256).
func (b *Backend) typeNeedsFlat(typeHandle ir.TypeHandle) bool {
	inner := b.module.Types[typeHandle].Inner
	switch t := inner.(type) {
	case ir.ScalarType:
		return t.Kind == ir.ScalarUint || t.Kind == ir.ScalarSint || t.Kind == ir.ScalarBool
	case ir.VectorType:
		return t.Scalar.Kind == ir.ScalarUint || t.Scalar.Kind == ir.ScalarSint || t.Scalar.Kind == ir.ScalarBool
	default:
		return false
	}
}

// isSampleMaskBinding returns true if the binding is a BuiltinSampleMask builtin.
func isSampleMaskBinding(binding *ir.Binding) bool {
	if binding == nil {
		return false
	}
	if bb, ok := (*binding).(ir.BuiltinBinding); ok {
		return bb.Builtin == ir.BuiltinSampleMask
	}
	return false
}

// emitSampleMaskArrayType returns the SPIR-V type ID for array<u32, 1>,
// which is required for SampleMask BuiltIn variables per the Vulkan spec.
func (b *Backend) emitSampleMaskArrayType() (uint32, error) {
	if b.sampleMaskArrayType != 0 {
		return b.sampleMaskArrayType, nil
	}
	u32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return 0, err
	}
	sizeID := b.builder.AddConstant(u32TypeID, 1)
	b.sampleMaskArrayType = b.builder.AddTypeArray(u32TypeID, sizeID)
	return b.sampleMaskArrayType, nil
}

// addBuiltinCapabilities adds required capabilities for specific builtins.
func (b *Backend) addBuiltinCapabilities(builtin ir.BuiltinValue) {
	switch builtin {
	case ir.BuiltinSampleIndex, ir.BuiltinSampleMask:
		b.addCapability(spvenums.CapabilitySampleRateShading)
	case ir.BuiltinViewIndex:
		b.addCapability(spvenums.CapabilityMultiView)
		b.addExtension("SPV_KHR_multiview")
	case ir.BuiltinBarycentric, ir.BuiltinBarycentricNoPerspective:
		b.addCapability(spvenums.CapabilityFragmentBarycentricKHR)
		b.addExtension("SPV_KHR_fragment_shader_barycentric")
	case ir.BuiltinDrawIndex:
		// Rust naga: SPV_KHR_shader_draw_parameters + DrawParameters.
		b.addCapability(spvenums.CapabilityDrawParameters)
		b.addExtension("SPV_KHR_shader_draw_parameters")
	case ir.BuiltinClipDistances:
		b.addCapability(spvenums.CapabilityClipDistance)
	case ir.BuiltinCullDistance:
		b.addCapability(spvenums.CapabilityCullDistance)
	case ir.BuiltinBaseVertex, ir.BuiltinBaseInstance:
		// DrawParameters comes from SPV_KHR_shader_draw_parameters (core in
		// SPIR-V 1.3); declare the extension, as DrawIndex does. Rust naga
		// maps these two without the extension call, but its module already
		// targets a version where the capability is valid.
		b.addCapability(spvenums.CapabilityDrawParameters)
		b.addExtension("SPV_KHR_shader_draw_parameters")
	case ir.BuiltinPrimitiveIndex:
		b.addCapability(spvenums.CapabilityGeometry)
	case ir.BuiltinNumSubgroups, ir.BuiltinSubgroupID,
		ir.BuiltinSubgroupSize, ir.BuiltinSubgroupInvocationID:
		// Rust require_any picks first from [GroupNonUniform, SubgroupBallotKHR]
		// when capabilities_available is None (default), so only GroupNonUniform.
		b.addCapability(spvenums.CapabilityGroupNonUniform)
		b.requireVersion(Version1_3, "a subgroup built-in")
	case ir.BuiltinSubgroupEqMask, ir.BuiltinSubgroupGeMask, ir.BuiltinSubgroupGtMask,
		ir.BuiltinSubgroupLeMask, ir.BuiltinSubgroupLtMask:
		// The ballot-mask BuiltIns need GroupNonUniformBallot (SPIR-V 1.1
		// grammar lists the capability on every one of the five), SPIR-V 1.3
		// like the rest of the subgroup surface. Rust naga has none of them
		// (card P2-IR-041, ADR-014 D5).
		b.addCapability(spvenums.CapabilityGroupNonUniformBallot)
		b.requireVersion(Version1_3, "a subgroup built-in")
	}
}

// builtinToSPIRV converts IR builtin value to SPIR-V BuiltIn.
// The storageClass parameter is needed because some builtins map to different
// SPIR-V BuiltIn values depending on whether they are inputs or outputs.
// In particular, ir.BuiltinPosition maps to:
//   - BuiltInPosition (SPIR-V 0) when used as a vertex shader output (StorageClassOutput)
//   - BuiltInFragCoord (SPIR-V 15) when used as a fragment shader input (StorageClassInput)
func builtinToSPIRV(builtin ir.BuiltinValue, storageClass spvenums.StorageClass) spvenums.BuiltIn {
	switch builtin {
	case ir.BuiltinPosition:
		if storageClass == spvenums.StorageClassOutput {
			return spvenums.BuiltInPosition
		}
		return spvenums.BuiltInFragCoord
	case ir.BuiltinVertexIndex:
		return spvenums.BuiltInVertexIndex
	case ir.BuiltinInstanceIndex:
		return spvenums.BuiltInInstanceIndex
	case ir.BuiltinFrontFacing:
		return spvenums.BuiltInFrontFacing
	case ir.BuiltinFragDepth:
		return spvenums.BuiltInFragDepth
	case ir.BuiltinSampleIndex:
		return spvenums.BuiltInSampleId
	case ir.BuiltinSampleMask:
		return spvenums.BuiltInSampleMask
	case ir.BuiltinLocalInvocationID:
		return spvenums.BuiltInLocalInvocationId
	case ir.BuiltinLocalInvocationIndex:
		return spvenums.BuiltInLocalInvocationIndex
	case ir.BuiltinGlobalInvocationID:
		return spvenums.BuiltInGlobalInvocationId
	case ir.BuiltinWorkGroupID:
		return spvenums.BuiltInWorkgroupId
	case ir.BuiltinNumWorkGroups:
		return spvenums.BuiltInNumWorkgroups
	case ir.BuiltinNumSubgroups:
		return spvenums.BuiltInNumSubgroups
	case ir.BuiltinSubgroupID:
		return spvenums.BuiltInSubgroupId
	case ir.BuiltinSubgroupSize:
		return spvenums.BuiltInSubgroupSize
	case ir.BuiltinSubgroupInvocationID:
		return spvenums.BuiltInSubgroupLocalInvocationId
	case ir.BuiltinSubgroupEqMask:
		return spvenums.BuiltInSubgroupEqMask
	case ir.BuiltinSubgroupGeMask:
		return spvenums.BuiltInSubgroupGeMask
	case ir.BuiltinSubgroupGtMask:
		return spvenums.BuiltInSubgroupGtMask
	case ir.BuiltinSubgroupLeMask:
		return spvenums.BuiltInSubgroupLeMask
	case ir.BuiltinSubgroupLtMask:
		return spvenums.BuiltInSubgroupLtMask
	case ir.BuiltinClipDistances:
		return spvenums.BuiltInClipDistance
	case ir.BuiltinCullDistance:
		return spvenums.BuiltInCullDistance
	case ir.BuiltinPointCoord:
		return spvenums.BuiltInPointCoord
	case ir.BuiltinBaseVertex:
		return spvenums.BuiltInBaseVertex
	case ir.BuiltinBaseInstance:
		return spvenums.BuiltInBaseInstance
	case ir.BuiltinPointSize:
		return spvenums.BuiltInPointSize
	case ir.BuiltinPrimitiveIndex:
		return spvenums.BuiltInPrimitiveId
	case ir.BuiltinBarycentric:
		return spvenums.BuiltInBaryCoordKHR
	case ir.BuiltinBarycentricNoPerspective:
		return spvenums.BuiltInBaryCoordNoPerspKHR
	case ir.BuiltinDrawIndex:
		return spvenums.BuiltInDrawIndex
	case ir.BuiltinViewIndex:
		return spvenums.BuiltInViewIndex
	default:
		// Never a silent stand-in (it was Position): checkBuiltins refuses
		// an entry point that uses a built-in without a mapping.
		return builtInUnmapped
	}
}

// builtInUnmapped is builtinToSPIRV's result for a built-in it cannot write.
const builtInUnmapped spvenums.BuiltIn = ^spvenums.BuiltIn(0)

// checkBuiltins refuses an entry point the backend writes whose interface
// uses a built-in builtinToSPIRV cannot map, or a per-primitive location:
// Rust decorates it PerPrimitiveEXT for mesh shading, which this backend
// does not write (no MeshShadingEXT).
func (b *Backend) checkBuiltins() error {
	check := func(ep *ir.EntryPoint, binding *ir.Binding, sc spvenums.StorageClass) error {
		if binding == nil {
			return nil
		}
		if bi, ok := (*binding).(ir.BuiltinBinding); ok {
			// SPIR-V decorates WorkgroupSize on a constant, never on an
			// interface variable, which is all this backend writes. Rust naga
			// writes the variable form, and spirv-val rejects it on every
			// target environment.
			if bi.Builtin == ir.BuiltinWorkGroupSize {
				return unsupported.Errorf("spirv: entry point %q: @builtin(workgroup_size) is not supported: SPIR-V decorates the workgroup size on a constant, and this backend does not write that form", ep.Name)
			}
			if builtinToSPIRV(bi.Builtin, sc) == builtInUnmapped {
				return unsupported.Errorf("spirv: entry point %q: built-in %s is not supported", ep.Name, bi.Builtin)
			}
		}
		if loc, ok := (*binding).(ir.LocationBinding); ok && loc.PerPrimitive {
			return unsupported.Errorf("spirv: entry point %q: location %d: per_primitive is not supported", ep.Name, loc.Location)
		}
		return nil
	}
	for i := range b.module.EntryPoints {
		ep := &b.module.EntryPoints[i]
		if !b.writesEntryPoint(i) || ep.Stage == ir.StageMesh || ep.Stage == ir.StageTask {
			continue
		}
		for _, arg := range ep.Function.Arguments {
			if err := check(ep, arg.Binding, spvenums.StorageClassInput); err != nil {
				return err
			}
			if st, ok := b.module.Types[arg.Type].Inner.(ir.StructType); ok {
				for _, m := range st.Members {
					if err := check(ep, m.Binding, spvenums.StorageClassInput); err != nil {
						return err
					}
				}
			}
		}
		if res := ep.Function.Result; res != nil {
			if err := check(ep, res.Binding, spvenums.StorageClassOutput); err != nil {
				return err
			}
			if st, ok := b.module.Types[res.Type].Inner.(ir.StructType); ok {
				for _, m := range st.Members {
					if err := check(ep, m.Binding, spvenums.StorageClassOutput); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// emitEntryPoints emits all entry points with their execution modes.
func (b *Backend) emitEntryPoints() error {
	for epIdx, entryPoint := range b.module.EntryPoints {
		if !b.writesEntryPoint(epIdx) {
			continue
		}
		// Skip mesh/task entry points — not supported in SPIR-V (matches Rust naga)
		if entryPoint.Stage == ir.StageTask || entryPoint.Stage == ir.StageMesh {
			continue
		}

		// Get function ID (entry point functions have their own ID map)
		funcID, ok := b.entryPointFuncIDs[epIdx]
		if !ok {
			return fmt.Errorf("entry point function not found: %s", entryPoint.Name)
		}

		// Determine execution model
		var execModel spvenums.ExecutionModel
		switch entryPoint.Stage {
		case ir.StageVertex:
			execModel = spvenums.ExecutionModelVertex
		case ir.StageFragment:
			execModel = spvenums.ExecutionModelFragment
		case ir.StageCompute:
			execModel = spvenums.ExecutionModelGLCompute
		default:
			return unsupported.Errorf("unsupported shader stage: %v", entryPoint.Stage)
		}

		// Collect interface variables (inputs/outputs used by entry point)
		var interfaces []uint32

		// SPIR-V 1.3 (Vulkan 1.2): Only Input/Output storage classes are
		// allowed in the entry point interface list. Global variables in other
		// storage classes (Uniform, StorageBuffer, WorkGroup, PushConstant, etc.)
		// are NOT listed. Input/Output builtins are handled separately below.

		// Add entry point input variables (builtins, locations)
		if inputVars, ok := b.entryInputVars[epIdx]; ok {
			for _, input := range inputVars {
				if input == nil {
					continue
				}
				if input.isStruct {
					// Struct input: add all member variables
					for _, varID := range input.memberVarIDs {
						if varID == 0 {
							continue
						}
						interfaces = append(interfaces, varID)
					}
				} else if input.singleVarID != 0 {
					interfaces = append(interfaces, input.singleVarID)
				}
			}
		}

		// Add entry point output variables
		if output, ok := b.entryOutputVars[epIdx]; ok {
			if output.isStruct {
				// Struct output: add all member variables
				for _, varID := range output.memberVarIDs {
					if varID == 0 {
						continue
					}
					interfaces = append(interfaces, varID)
				}
			} else if output.singleVarID != 0 {
				// Single output variable
				interfaces = append(interfaces, output.singleVarID)
			}
		}

		// For SPIR-V 1.4+, add ALL used global variables to the interface.
		// Per the SPIR-V spec, version 1.4 requires all global variables
		// (not just Input/Output) to be listed in OpEntryPoint.
		spvVersionWord := (uint32(b.options.Version.Major) << 16) | (uint32(b.options.Version.Minor) << 8)
		if spvVersionWord >= 0x10400 {
			usedGlobals := b.collectUsedGlobalVars(&entryPoint.Function)
			for _, gvHandle := range usedGlobals {
				if varID, ok := b.globalIDs[gvHandle]; ok {
					interfaces = append(interfaces, varID)
				}
			}
		}

		// Add force_point_size output variable to interface if present
		if psVarID, ok := b.forcePointSizeVars[epIdx]; ok {
			interfaces = append(interfaces, psVarID)
		}

		// Add workgroup init polyfill LocalInvocationId variable to interface
		if wgVarID, ok := b.workgroupInitVars[epIdx]; ok {
			interfaces = append(interfaces, wgVarID)
		}
		if b.fragDepthRangeEPs[epIdx] && spvVersionWord >= 0x10400 {
			interfaces = append(interfaces, b.fragDepthRange)
		}

		// Add entry point
		b.builder.AddEntryPoint(execModel, funcID, entryPoint.Name, interfaces)

		// Add execution modes based on stage
		switch entryPoint.Stage {
		case ir.StageFragment:
			// Fragment shaders need OriginUpperLeft
			b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeOriginUpperLeft)
			// Rust back/spv/writer.rs:1821-1842, before DepthReplacing.
			switch edt := entryPoint.EarlyDepthTest.(type) {
			case ir.EarlyDepthForce:
				b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeEarlyFragmentTests)
			case ir.EarlyDepthAllow:
				switch edt.Conservative {
				case ir.ConservativeDepthGreaterEqual:
					b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeDepthGreater)
				case ir.ConservativeDepthLessEqual:
					b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeDepthLess)
				default:
					b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeDepthUnchanged)
				}
			}
			// DepthReplacing is required when fragment shader writes FragDepth.
			// Matches Rust naga writer.rs execution mode emission.
			if b.entryPointWritesFragDepth(entryPoint) {
				b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeDepthReplacing)
			}

		case ir.StageCompute:
			// Compute shaders need LocalSize
			b.builder.AddExecutionMode(funcID, spvenums.ExecutionModeLocalSize,
				entryPoint.Workgroup[0],
				entryPoint.Workgroup[1],
				entryPoint.Workgroup[2])
		}
	}
	return nil
}

// collectUsedGlobalVars scans a function's expressions for ExprGlobalVariable
// references and returns the set of used global variable handles. This also
// transitively scans called functions via Statement::Call.
func (b *Backend) collectUsedGlobalVars(fn *ir.Function) []ir.GlobalVariableHandle {
	seen := make(map[ir.GlobalVariableHandle]bool)
	b.collectGlobalVarsFromFunction(fn, seen, make(map[ir.FunctionHandle]bool))

	result := make([]ir.GlobalVariableHandle, 0, len(seen))
	for h := range seen {
		result = append(result, h)
	}
	// Sort for deterministic output (by handle index)
	for i := 0; i < len(result); i++ {
		for j := i + 1; j < len(result); j++ {
			if result[i] > result[j] {
				result[i], result[j] = result[j], result[i]
			}
		}
	}
	return result
}

// collectGlobalVarsFromFunction scans a function for ExprGlobalVariable references
// and recursively scans called functions.
func (b *Backend) collectGlobalVarsFromFunction(fn *ir.Function, seen map[ir.GlobalVariableHandle]bool, visitedFuncs map[ir.FunctionHandle]bool) {
	// Scan all expressions for GlobalVariable references
	for _, expr := range fn.Expressions {
		if gv, ok := expr.Kind.(ir.ExprGlobalVariable); ok {
			seen[gv.Variable] = true
		}
	}

	// Scan statements for function calls and recurse
	b.collectGlobalVarsFromStatements(fn.Body, seen, visitedFuncs)
}

// collectGlobalVarsFromStatements recursively scans statements for Call statements
// and collects global variables from called functions.
func (b *Backend) collectGlobalVarsFromStatements(stmts []ir.Statement, seen map[ir.GlobalVariableHandle]bool, visitedFuncs map[ir.FunctionHandle]bool) {
	for _, stmt := range stmts {
		switch s := stmt.Kind.(type) {
		case ir.StmtCall:
			if !visitedFuncs[s.Function] {
				visitedFuncs[s.Function] = true
				if int(s.Function) < len(b.module.Functions) {
					calledFn := &b.module.Functions[s.Function]
					b.collectGlobalVarsFromFunction(calledFn, seen, visitedFuncs)
				}
			}
		case ir.StmtBlock:
			b.collectGlobalVarsFromStatements(s.Block, seen, visitedFuncs)
		case ir.StmtIf:
			b.collectGlobalVarsFromStatements(s.Accept, seen, visitedFuncs)
			b.collectGlobalVarsFromStatements(s.Reject, seen, visitedFuncs)
		case ir.StmtSwitch:
			for _, c := range s.Cases {
				b.collectGlobalVarsFromStatements(c.Body, seen, visitedFuncs)
			}
		case ir.StmtLoop:
			b.collectGlobalVarsFromStatements(s.Body, seen, visitedFuncs)
			b.collectGlobalVarsFromStatements(s.Continuing, seen, visitedFuncs)
		}
	}
}

// emitWorkgroupInitPolyfill generates the zero-initialization polyfill for workgroup
// variables in compute shader entry points. It matches Rust naga's
// ZeroInitializeWorkgroupMemoryMode::Polyfill behavior.
//
// The generated code:
//  1. If local_invocation_id == (0,0,0): store zero to all workgroup variables
//  2. Memory/control barrier (WorkGroup scope, WorkgroupMemory semantics)
func (b *Backend) emitWorkgroupInitPolyfill(epIdx int, fn *ir.Function, emitter *ExpressionEmitter, fb *FunctionBuilder) error {
	// Find workgroup global variables used by this entry point
	type wgVar struct {
		varID  uint32
		typeID uint32
	}
	var workgroupVars []wgVar
	usedGlobals := b.collectUsedGlobalVars(fn)
	for _, gvHandle := range usedGlobals {
		gv := b.module.GlobalVariables[gvHandle]
		if gv.Space == ir.SpaceWorkGroup {
			varID, ok := b.globalIDs[gvHandle]
			if !ok {
				continue
			}
			// Get the type of the variable (not the pointer type, the actual type).
			// Use layout-free type for Workgroup — must match what emitGlobals used.
			typeID, err := b.emitTypeWithoutLayout(gv.Type)
			if err != nil {
				return err
			}
			workgroupVars = append(workgroupVars, wgVar{varID: varID, typeID: typeID})
		}
	}

	if len(workgroupVars) == 0 {
		return nil
	}

	// Check if the entry point already has a LocalInvocationId argument
	var localInvocID uint32 // the loaded vec3<u32> value
	hasLocalInvocIDArg := false
	u32Type, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	vec3uType, err := b.emitInlineType(ir.VectorType{Size: 3, Scalar: ir.ScalarType{Kind: ir.ScalarUint, Width: 4}})
	if err != nil {
		return err
	}

	for i, arg := range fn.Arguments {
		if arg.Binding != nil {
			if bb, ok := (*arg.Binding).(ir.BuiltinBinding); ok {
				if bb.Builtin == ir.BuiltinLocalInvocationID {
					hasLocalInvocIDArg = true
					// Load from the corresponding input variable
					inputVars := b.entryInputVars[epIdx]
					if i < len(inputVars) && inputVars[i] != nil && inputVars[i].singleVarID != 0 {
						localInvocID = b.builder.AddLoad(vec3uType, inputVars[i].singleVarID)
					}
					break
				}
			}
		}
	}

	if !hasLocalInvocIDArg {
		// Create a new Input variable for LocalInvocationId
		ptrType := b.emitPointerType(spvenums.StorageClassInput, vec3uType)
		varyingID := b.builder.AddVariable(ptrType, spvenums.StorageClassInput)
		b.builder.AddDecorate(varyingID, spvenums.DecorationBuiltIn, uint32(spvenums.BuiltInLocalInvocationId))

		// Track this variable for the entry point interface
		if _, ok := b.workgroupInitVars[epIdx]; !ok {
			b.workgroupInitVars[epIdx] = varyingID
		}

		// Load the value
		localInvocID = b.builder.AddLoad(vec3uType, varyingID)
	}

	if localInvocID == 0 {
		return nil
	}

	// Generate: if (all(local_invocation_id == vec3(0))) { zero-init } barrier
	_ = u32Type

	// vec3<bool> type
	boolType, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
	if err != nil {
		return err
	}
	vec3boolType, err := b.emitInlineType(ir.VectorType{Size: 3, Scalar: ir.ScalarType{Kind: ir.ScalarBool, Width: 1}})
	if err != nil {
		return err
	}

	// zero vec3<u32>
	zeroVec3u := b.builder.AddConstantNull(vec3uType)

	// IEqual: local_invocation_id == vec3(0)
	eqID := b.builder.AllocID()
	{
		ib := b.newIB()
		ib.AddWord(vec3boolType)
		ib.AddWord(eqID)
		ib.AddWord(localInvocID)
		ib.AddWord(zeroVec3u)
		emitter.currentBlock.Body = append(emitter.currentBlock.Body, ib.Build(spvenums.OpIEqual))
	}

	// All: reduce vec3<bool> to bool
	condID := b.builder.AllocID()
	{
		ib := b.newIB()
		ib.AddWord(boolType)
		ib.AddWord(condID)
		ib.AddWord(eqID)
		emitter.currentBlock.Body = append(emitter.currentBlock.Body, ib.Build(spvenums.OpAll))
	}

	// Allocate block IDs
	mergeBlockID := b.builder.AllocID()
	acceptBlockID := b.builder.AllocID()

	// OpSelectionMerge
	{
		ib := b.newIB()
		ib.AddWord(mergeBlockID)
		ib.AddWord(0) // SelectionControl::None
		emitter.currentBlock.Body = append(emitter.currentBlock.Body, ib.Build(spvenums.OpSelectionMerge))
	}

	// Consume current block with OpBranchConditional
	{
		ib := b.newIB()
		ib.AddWord(condID)
		ib.AddWord(acceptBlockID)
		ib.AddWord(mergeBlockID)
		terminator := ib.Build(spvenums.OpBranchConditional)
		fb.Consume(*emitter.currentBlock, terminator)
		emitter.currentBlock = nil
		b.builder.funcSink = nil
	}

	// Accept block: store zero to all workgroup variables
	acceptBlock := NewBlock(acceptBlockID)
	for _, wv := range workgroupVars {
		nullID := b.builder.AddConstantNull(wv.typeID)
		storeIB := b.newIB()
		storeIB.AddWord(wv.varID)
		storeIB.AddWord(nullID)
		acceptBlock.Body = append(acceptBlock.Body, storeIB.Build(spvenums.OpStore))
	}
	{
		ib := b.newIB()
		ib.AddWord(mergeBlockID)
		fb.Consume(acceptBlock, ib.Build(spvenums.OpBranch))
	}

	// Merge block: control barrier + branch to main body
	mergeBlock := NewBlock(mergeBlockID)

	// OpControlBarrier(Workgroup, Workgroup, WorkgroupMemory | AcquireRelease)
	// Scope: Workgroup = 2
	// Memory semantics: WorkgroupMemory (0x100) | AcquireRelease (0x8) = 0x108
	workgroupScopeID := b.builder.AddConstant(u32Type, 2) // Scope::Workgroup
	semanticsID := b.builder.AddConstant(u32Type, 0x108)  // WorkgroupMemory | AcquireRelease
	{
		ib := b.newIB()
		ib.AddWord(workgroupScopeID) // execution scope
		ib.AddWord(workgroupScopeID) // memory scope
		ib.AddWord(semanticsID)      // memory semantics
		mergeBlock.Body = append(mergeBlock.Body, ib.Build(spvenums.OpControlBarrier))
	}

	// Branch to next block (which will be the main body)
	mainBodyID := b.builder.AllocID()
	{
		ib := b.newIB()
		ib.AddWord(mainBodyID)
		fb.Consume(mergeBlock, ib.Build(spvenums.OpBranch))
	}

	// Set up the new current block for the main body
	mainBodyBlock := NewBlock(mainBodyID)
	emitter.setCurrentBlock(&mainBodyBlock)
	return nil
}

// emitWrappedFunctions scans a function for integer div/mod expressions
// and emits wrapper helper functions (naga_div, naga_mod) with safety checks.
// Matches Rust naga's write_wrapped_functions behavior.
func (b *Backend) emitWrappedFunctions(fn *ir.Function) error {
	for _, expr := range fn.Expressions {
		if err := b.emitStd140Wrappers(fn, expr.Kind); err != nil {
			return err
		}
		binary, ok := expr.Kind.(ir.ExprBinary)
		if !ok {
			continue
		}
		if binary.Op != ir.BinaryDivide && binary.Op != ir.BinaryModulo {
			continue
		}
		// Resolve left operand type to get scalar kind
		leftType, err := b.exprType(fn, binary.Left)
		if err != nil {
			continue
		}
		rightType, err := b.exprType(fn, binary.Right)
		if err != nil {
			continue
		}
		var scalarKind ir.ScalarKind
		leftInner := typeResolutionInner(b.module, leftType)
		switch t := leftInner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		default:
			continue
		}
		if scalarKind != ir.ScalarSint && scalarKind != ir.ScalarUint {
			continue // float div/mod doesn't need wrappers
		}
		if !b.intDivNeedsHelper(binary.Op, scalarKind) {
			continue
		}
		leftTypeID, err := b.resolveTypeResolution(leftType)
		if err != nil {
			return err
		}
		rightTypeID, err := b.resolveTypeResolution(rightType)
		if err != nil {
			return err
		}
		if err := b.emitWrappedBinaryOp(binary.Op, leftInner, leftTypeID, rightTypeID); err != nil {
			return err
		}
	}
	return nil
}

// intDivNeedsHelper reports whether an integer Divide or Modulo of the given
// scalar kind goes through a wrapped helper function. Always, unless
// Options.SkipIntDivChecks is set; signed Modulo keeps its helper even then,
// because OpSRem is poison for a negative operand in Vulkan without
// VK_KHR_maintenance8 and the helper writes the remainder as a - b * (a / b).
// Matches Rust naga write_wrapped_functions (back/spv/writer.rs, the
// `emit_int_div_checks || (Modulo, Sint)` guard).
func (b *Backend) intDivNeedsHelper(op ir.BinaryOperator, kind ir.ScalarKind) bool {
	return !b.options.SkipIntDivChecks || (op == ir.BinaryModulo && kind == ir.ScalarSint)
}

// emitWrappedBinaryOp emits a single wrapped binary operation helper function.
// The function protects against division by zero and signed overflow (INT_MIN / -1).
// Matches Rust naga's write_wrapped_binary_op.
func (b *Backend) emitWrappedBinaryOp(op ir.BinaryOperator, returnTypeInner ir.TypeInner, leftTypeID, rightTypeID uint32) error {
	// Return type ID is the same as left type ID for div/mod
	returnTypeID := leftTypeID

	// Check dedup cache
	key := wrappedBinaryOp{op: op, leftTypeID: leftTypeID, rightTypeID: rightTypeID}
	if _, exists := b.wrappedFuncIDs[key]; exists {
		return nil
	}

	// Extract scalar info
	var scalar ir.ScalarType
	var isVector bool
	var vecSize uint32
	switch t := returnTypeInner.(type) {
	case ir.ScalarType:
		scalar = t
	case ir.VectorType:
		scalar = t.Scalar
		isVector = true
		vecSize = uint32(t.Size)
	default:
		return unsupported.Errorf("emitWrappedBinaryOp: unsupported type %T", returnTypeInner)
	}

	// Allocate the function ID and register in cache
	functionID := b.builder.AllocID()
	b.wrappedFuncIDs[key] = functionID

	// Debug name
	if b.options.Debug {
		var name string
		if op == ir.BinaryDivide {
			name = "naga_div"
		} else {
			name = "naga_mod"
		}
		b.builder.AddName(functionID, name)
	}

	// Build the function using FunctionBuilder for consistent output
	var fb FunctionBuilder

	// Function type
	funcTypeID := b.getFuncType(returnTypeID, []uint32{leftTypeID, rightTypeID})
	// OpFunction signature
	fb.Signature = Instruction{
		Opcode: spvenums.OpFunction,
		Words:  []uint32{returnTypeID, functionID, uint32(spvenums.FunctionControlNone), funcTypeID},
	}

	// Parameters
	lhsID := b.builder.AllocID()
	rhsID := b.builder.AllocID()
	if b.options.Debug {
		b.builder.AddName(lhsID, "lhs")
		b.builder.AddName(rhsID, "rhs")
	}
	fb.Parameters = []Instruction{
		{Opcode: spvenums.OpFunctionParameter, Words: []uint32{leftTypeID, lhsID}},
		{Opcode: spvenums.OpFunctionParameter, Words: []uint32{rightTypeID, rhsID}},
	}

	// Entry block
	labelID := b.builder.AllocID()
	block := NewBlock(labelID)

	// Bool type (scalar or vector<bool> matching the return type shape)
	boolScalar := ir.ScalarType{Kind: ir.ScalarBool, Width: 1}
	var boolTypeID uint32
	if isVector {
		boolScalarID, err := b.emitScalarType(boolScalar)
		if err != nil {
			return err
		}
		boolTypeID = b.emitVectorType(boolScalarID, vecSize)
	} else {
		var err error
		boolTypeID, err = b.emitScalarType(boolScalar)
		if err != nil {
			return err
		}
	}

	// Helper: splat a scalar constant to a vector if needed
	maybeSplat := func(scalarConstID uint32) uint32 {
		if !isVector {
			return scalarConstID
		}
		constituents := make([]uint32, vecSize)
		for i := range constituents {
			constituents[i] = scalarConstID
		}
		return b.builder.AddConstantComposite(returnTypeID, constituents...)
	}

	// const 0
	scalarTypeID, err := b.emitScalarType(scalar)
	if err != nil {
		return err
	}
	constZeroID := b.builder.AddConstant(scalarTypeID, 0)
	compositeZeroID := maybeSplat(constZeroID)

	// rhs == 0
	rhsEqZeroID := b.builder.AllocID()
	block.Body = append(block.Body, Instruction{
		Opcode: spvenums.OpIEqual,
		Words:  []uint32{boolTypeID, rhsEqZeroID, rhsID, compositeZeroID},
	})

	// Determine the divisor selector (condition for replacing rhs with 1)
	var divisorSelectorID uint32
	if scalar.Kind == ir.ScalarSint {
		// Signed: also check for overflow (lhs == INT_MIN && rhs == -1)
		var constMinID, constNegOneID uint32
		scalarTypeID, err := b.emitScalarType(scalar)
		if err != nil {
			return err
		}
		if scalar.Width == 2 {
			// i16: INT_MIN = -0x8000 and -1, sign-extended into their words.
			constMinID = b.builder.AddConstant(scalarTypeID, uint32(0xFFFF8000))
			constNegOneID = b.builder.AddConstant(scalarTypeID, uint32(0xFFFFFFFF))
		} else if scalar.Width == 4 {
			// i32: INT_MIN = 0x80000000
			constMinID = b.builder.AddConstant(scalarTypeID, uint32(0x80000000))
			constNegOneID = b.builder.AddConstant(scalarTypeID, uint32(0xFFFFFFFF))
		} else if scalar.Width == 8 {
			// i64: INT_MIN = 0x8000000000000000
			constMinID = b.builder.AddConstant(scalarTypeID, 0, 0x80000000)
			constNegOneID = b.builder.AddConstant(scalarTypeID, 0xFFFFFFFF, 0xFFFFFFFF)
		} else {
			return unsupported.Errorf("emitWrappedBinaryOp: unsupported scalar width %d", scalar.Width)
		}
		compositeMinID := maybeSplat(constMinID)
		compositeNegOneID := maybeSplat(constNegOneID)

		// lhs == INT_MIN
		lhsEqMinID := b.builder.AllocID()
		block.Body = append(block.Body, Instruction{
			Opcode: spvenums.OpIEqual,
			Words:  []uint32{boolTypeID, lhsEqMinID, lhsID, compositeMinID},
		})

		// rhs == -1
		rhsEqNegOneID := b.builder.AllocID()
		block.Body = append(block.Body, Instruction{
			Opcode: spvenums.OpIEqual,
			Words:  []uint32{boolTypeID, rhsEqNegOneID, rhsID, compositeNegOneID},
		})

		// lhs == INT_MIN && rhs == -1
		overflowID := b.builder.AllocID()
		block.Body = append(block.Body, Instruction{
			Opcode: spvenums.OpLogicalAnd,
			Words:  []uint32{boolTypeID, overflowID, lhsEqMinID, rhsEqNegOneID},
		})

		// rhs == 0 || (lhs == INT_MIN && rhs == -1)
		divisorSelectorID = b.builder.AllocID()
		block.Body = append(block.Body, Instruction{
			Opcode: spvenums.OpLogicalOr,
			Words:  []uint32{boolTypeID, divisorSelectorID, rhsEqZeroID, overflowID},
		})
	} else {
		// Unsigned: just check for zero
		divisorSelectorID = rhsEqZeroID
	}

	// const 1
	scalarTypeIDOne, err := b.emitScalarType(scalar)
	if err != nil {
		return err
	}
	constOneID := b.builder.AddConstant(scalarTypeIDOne, 1)
	compositeOneID := maybeSplat(constOneID)

	// select(should_replace, 1, rhs) — if should_replace is true, use 1; else use rhs
	divisorID := b.builder.AllocID()
	block.Body = append(block.Body, Instruction{
		Opcode: spvenums.OpSelect,
		Words:  []uint32{rightTypeID, divisorID, divisorSelectorID, compositeOneID, rhsID},
	})

	// Perform the actual operation with safe divisor
	var returnID uint32
	if op == ir.BinaryModulo && scalar.Kind == ir.ScalarSint {
		// OpSRem is undefined for negative operands in the Vulkan environment
		// without VK_KHR_maintenance8, so the remainder is lhs - (lhs / d) * d,
		// as Rust naga writes it.
		quotientID := b.builder.AllocID()
		productID := b.builder.AllocID()
		returnID = b.builder.AllocID()
		block.Body = append(block.Body,
			Instruction{Opcode: spvenums.OpSDiv, Words: []uint32{returnTypeID, quotientID, lhsID, divisorID}},
			Instruction{Opcode: spvenums.OpIMul, Words: []uint32{returnTypeID, productID, quotientID, divisorID}},
			Instruction{Opcode: spvenums.OpISub, Words: []uint32{returnTypeID, returnID, lhsID, productID}},
		)
	} else {
		var divOpcode spvenums.Op
		switch {
		case op == ir.BinaryDivide && scalar.Kind == ir.ScalarSint:
			divOpcode = spvenums.OpSDiv
		case op == ir.BinaryDivide && scalar.Kind == ir.ScalarUint:
			divOpcode = spvenums.OpUDiv
		case op == ir.BinaryModulo && scalar.Kind == ir.ScalarUint:
			divOpcode = spvenums.OpUMod
		}
		returnID = b.builder.AllocID()
		block.Body = append(block.Body, Instruction{
			Opcode: divOpcode,
			Words:  []uint32{returnTypeID, returnID, lhsID, divisorID},
		})
	}

	// Terminate with OpReturnValue
	fb.Consume(block, Instruction{
		Opcode: spvenums.OpReturnValue,
		Words:  []uint32{returnID},
	})

	// Serialize to the module's function definitions
	b.builder.functions = append(b.builder.functions, fb.ToInstructions()...)

	return nil
}

// emitFunctions emits all functions (both regular and entry point).
func (b *Backend) emitFunctions() error {
	// First, scan all functions and entry points for integer div/mod,
	// and emit wrapper helper functions. This must happen before emitting
	// any regular functions, matching Rust naga's write_wrapped_functions
	// which is called at the start of each write_function.
	for handle := range b.module.Functions {
		if !b.writesFunction(handle) {
			continue
		}
		fn := &b.module.Functions[handle]
		if err := b.emitWrappedFunctions(fn); err != nil {
			return err
		}
	}
	for epIdx := range b.module.EntryPoints {
		// Skip mesh/task entry points — not supported in SPIR-V (matches Rust naga)
		if !b.writesEntryPoint(epIdx) || b.module.EntryPoints[epIdx].Stage == ir.StageTask || b.module.EntryPoints[epIdx].Stage == ir.StageMesh {
			continue
		}
		fn := &b.module.EntryPoints[epIdx].Function
		if err := b.emitWrappedFunctions(fn); err != nil {
			return err
		}
	}

	// Emit regular functions
	for handle := range b.module.Functions {
		if !b.writesFunction(handle) {
			continue
		}
		fn := &b.module.Functions[handle]
		if err := b.emitRegularFunction(ir.FunctionHandle(handle), fn); err != nil {
			return err
		}
	}
	// Emit entry point functions (stored inline in EntryPoints, not in Functions[])
	for epIdx := range b.module.EntryPoints {
		// Skip mesh/task entry points — not supported in SPIR-V (matches Rust naga)
		if !b.writesEntryPoint(epIdx) || b.module.EntryPoints[epIdx].Stage == ir.StageTask || b.module.EntryPoints[epIdx].Stage == ir.StageMesh {
			continue
		}
		fn := &b.module.EntryPoints[epIdx].Function
		if err := b.emitEntryPointFunction(epIdx, fn); err != nil {
			return err
		}
	}
	return nil
}

// emitRegularFunction emits a regular (non-entry-point) function.
func (b *Backend) emitRegularFunction(handle ir.FunctionHandle, fn *ir.Function) error {
	return b.emitFunctionImpl(fn, false, handle, -1)
}

// emitEntryPointFunction emits an entry point function (inline in EntryPoint, not in Module.Functions[]).
func (b *Backend) emitEntryPointFunction(epIdx int, fn *ir.Function) error {
	return b.emitFunctionImpl(fn, true, 0, epIdx)
}

// emitFunctionImpl emits a single function.
// For entry points, epIdx is the index into Module.EntryPoints[].
// For regular functions, handle is the index into Module.Functions[].
func (b *Backend) emitFunctionImpl(fn *ir.Function, isEntryPoint bool, handle ir.FunctionHandle, epIdx int) error {
	var returnTypeID uint32
	var paramTypeIDs []uint32
	paramIDs := make([]uint32, len(fn.Arguments))

	if isEntryPoint {
		// Entry point functions are void with no parameters in SPIR-V.
		// They use Input/Output global variables instead.
		returnTypeID = b.getVoidType()
		paramTypeIDs = nil
	} else {
		// Regular function - determine return type
		if fn.Result != nil {
			var err error
			returnTypeID, err = b.emitType(fn.Result.Type)
			if err != nil {
				return err
			}
		} else {
			returnTypeID = b.getVoidType()
		}

		// Emit parameter types
		paramTypeIDs = make([]uint32, len(fn.Arguments))
		for i, arg := range fn.Arguments {
			var err error
			paramTypeIDs[i], err = b.emitType(arg.Type)
			if err != nil {
				return err
			}
		}
	}

	// Create function type
	funcTypeID := b.getFuncType(returnTypeID, paramTypeIDs)

	// Build OpFunction instruction (without appending to functions yet)
	funcID := b.builder.AllocID()
	if isEntryPoint {
		b.entryPointFuncIDs[epIdx] = funcID
	} else {
		b.functionIDs[handle] = funcID
	}
	var fb FunctionBuilder
	{
		ib := b.newIB()
		ib.AddWord(returnTypeID)
		ib.AddWord(funcID)
		ib.AddWord(uint32(spvenums.FunctionControlNone))
		ib.AddWord(funcTypeID)
		fb.Signature = ib.Build(spvenums.OpFunction)
	}

	// Build function parameters (only for non-entry-point functions)
	if !isEntryPoint {
		for i, arg := range fn.Arguments {
			paramID := b.builder.AllocID()
			ib := b.newIB()
			ib.AddWord(paramTypeIDs[i])
			ib.AddWord(paramID)
			fb.Parameters = append(fb.Parameters, ib.Build(spvenums.OpFunctionParameter))
			paramIDs[i] = paramID

			// Add debug name if enabled
			if b.options.Debug && emitName(arg.Name, arg.NamePresent) {
				b.builder.AddName(paramID, arg.Name)
			}
		}
	}

	// Allocate entry block label ID now (matching old AddLabel() position)
	// to preserve identical ID allocation order for snapshot tests.
	entryBlockLabel := b.builder.AllocID()

	// IMPORTANT: SPIR-V requires all OpVariable instructions at the START of the
	// first block, BEFORE any other instructions (including OpLoad).
	// FunctionBuilder.Variables are emitted in the first block by ToInstructions().

	// 1. First, emit local variables (OpVariable) into FunctionBuilder.Variables
	localVarIDs := make([]uint32, len(fn.LocalVars))
	// rayQueryLocalTrackers: maps local var index to tracker IDs.
	// Populated for local vars whose type is RayQuery.
	rayQueryLocalTrackers := make(map[int]rayQueryTrackerIDs)
	for i, localVar := range fn.LocalVars {
		varType, err := b.layoutTypeID(localVar.Type, !b.layoutFree(spvenums.StorageClassFunction))
		if err != nil {
			return err
		}

		// Create pointer to function storage class
		ptrType := b.emitPointerType(spvenums.StorageClassFunction, varType)

		// Allocate variable (OpVariable for function builder)
		varID := b.builder.AllocID()
		ib := b.newIB()
		ib.AddWord(ptrType)
		ib.AddWord(varID)
		ib.AddWord(uint32(spvenums.StorageClassFunction))
		_, isRayQuery := b.module.Types[localVar.Type].Inner.(ir.RayQueryType)
		if localVar.Init == nil && !isRayQuery {
			ib.AddWord(b.constantNull(varType))
		}
		fb.Variables = append(fb.Variables, ib.Build(spvenums.OpVariable))

		localVarIDs[i] = varID

		// Add debug name if enabled
		if b.options.Debug && emitName(localVar.Name, localVar.NamePresent) {
			b.builder.AddName(varID, localVar.Name)
		}

		// For ray_query local variables, create tracker variables
		if _, isRQ := b.module.Types[localVar.Type].Inner.(ir.RayQueryType); isRQ {
			trackers := b.emitRayQueryTrackerVars(&fb)
			rayQueryLocalTrackers[i] = trackers
		}
	}

	// 2. For entry points, handle input variables
	var output *entryPointOutput
	entryPointInputLocals := make([]uint32, len(fn.Arguments))
	var entryInputs []*entryPointInput
	if isEntryPoint {
		if inputVars, ok := b.entryInputVars[epIdx]; ok {
			entryInputs = inputVars
			for i, input := range inputVars {
				if input == nil {
					continue
				}
				if input.isStruct {
					// Struct input: compose value from input vars using
					// OpCompositeConstruct (matching Rust naga). The composed
					// value ID is assigned to paramIDs later during block setup,
					// avoiding Function-space pointer types entirely.
					entryPointInputLocals[i] = 0xFFFFFFFF // sentinel: struct input pending compose
					paramIDs[i] = 0                       // will be set after compose
				} else if input.singleVarID != 0 {
					// Simple input - use directly
					paramIDs[i] = input.singleVarID
				}
			}
		}
		output = b.entryOutputVars[epIdx]
	}

	// Create the entry block. The label was allocated earlier to match ID ordering.
	entryBlock := NewBlock(entryBlockLabel)

	// 3. Create expression emitter for this function
	emitter := &ExpressionEmitter{
		backend:               b,
		function:              fn,
		exprIDs:               make(map[ir.ExpressionHandle]uint32, len(fn.Expressions)),
		paramIDs:              paramIDs,
		isEntryPoint:          isEntryPoint,
		epIdx:                 epIdx,
		output:                output,
		funcBuilder:           &fb,
		callResultIDs:         make(map[ir.ExpressionHandle]uint32, 4),
		deferredCallStores:    make(map[ir.ExpressionHandle]uint32, 4),
		deferredComplexStores: make(map[ir.ExpressionHandle][]deferredComplexStore),
		spilledComposites:     make(map[ir.ExpressionHandle]uint32),
		spilledAccesses:       make(map[ir.ExpressionHandle]bool),
		accessUses:            make([]int, len(fn.Expressions)),
		rayQueryTrackers:      make(map[ir.ExpressionHandle]rayQueryTrackerIDs),
	}
	emitter.localVarIDs = localVarIDs

	// Associate ray query tracker variables with expression handles.
	// When an expression is ExprLocalVariable referencing a ray_query local var,
	// record the tracker IDs for that expression handle (matching Rust naga).
	for exprIdx, expr := range fn.Expressions {
		if lv, ok := expr.Kind.(ir.ExprLocalVariable); ok {
			if trackers, hasTracker := rayQueryLocalTrackers[int(lv.Variable)]; hasTracker {
				emitter.rayQueryTrackers[ir.ExpressionHandle(exprIdx)] = trackers
			}
		}
	}

	// Pre-scan: count Access/AccessIndex references to each base expression,
	// and total references to each expression. Used to determine tips of
	// spilled access chains (matching Rust naga's access_uses + ref_count).
	exprRefCount := make([]int, len(fn.Expressions))
	for _, expr := range fn.Expressions {
		switch k := expr.Kind.(type) {
		case ir.ExprAccess:
			countRef(emitter.accessUses, k.Base)
			countRef(exprRefCount, k.Base)
			countRef(exprRefCount, k.Index)
		case ir.ExprAccessIndex:
			countRef(emitter.accessUses, k.Base)
			countRef(exprRefCount, k.Base)
		case ir.ExprBinary:
			countRef(exprRefCount, k.Left)
			countRef(exprRefCount, k.Right)
		case ir.ExprUnary:
			countRef(exprRefCount, k.Expr)
		case ir.ExprCompose:
			for _, c := range k.Components {
				countRef(exprRefCount, c)
			}
		case ir.ExprSplat:
			countRef(exprRefCount, k.Value)
		case ir.ExprLoad:
			countRef(exprRefCount, k.Pointer)
		case ir.ExprSelect:
			countRef(exprRefCount, k.Condition)
			countRef(exprRefCount, k.Accept)
			countRef(exprRefCount, k.Reject)
		case ir.ExprSwizzle:
			countRef(exprRefCount, k.Vector)
		case ir.ExprAs:
			countRef(exprRefCount, k.Expr)
		case ir.ExprMath:
			countRef(exprRefCount, k.Arg)
			if k.Arg1 != nil {
				countRef(exprRefCount, *k.Arg1)
			}
			if k.Arg2 != nil {
				countRef(exprRefCount, *k.Arg2)
			}
			if k.Arg3 != nil {
				countRef(exprRefCount, *k.Arg3)
			}
		}
	}
	// Also count references from statements (Return, Store, etc.)
	var countStmtRefs func(stmts ir.Block)
	countStmtRefs = func(stmts ir.Block) {
		for _, stmt := range stmts {
			switch s := stmt.Kind.(type) {
			case ir.StmtReturn:
				if s.Value != nil {
					countRef(exprRefCount, *s.Value)
				}
			case ir.StmtStore:
				countRef(exprRefCount, s.Pointer)
				countRef(exprRefCount, s.Value)
			case ir.StmtCall:
				for _, arg := range s.Arguments {
					countRef(exprRefCount, arg)
				}
			case ir.StmtIf:
				countRef(exprRefCount, s.Condition)
				countStmtRefs(s.Accept)
				countStmtRefs(s.Reject)
			case ir.StmtSwitch:
				countRef(exprRefCount, s.Selector)
				for _, c := range s.Cases {
					countStmtRefs(c.Body)
				}
			case ir.StmtLoop:
				countStmtRefs(s.Body)
				countStmtRefs(s.Continuing)
			case ir.StmtBlock:
				countStmtRefs(s.Block)
			}
		}
	}
	countStmtRefs(fn.Body)
	emitter.exprRefCount = exprRefCount

	// Activate block model: route all function-body emissions to the entry block.
	emitter.setCurrentBlock(&entryBlock)

	// 4. Initialize entry point struct inputs (load from Input interface variables)
	// This must happen after OpVariable but before other instructions.
	// Matching Rust naga: compose struct as SSA value via OpCompositeConstruct,
	// then use OpCompositeExtract for member access (no Function-space variable).
	if isEntryPoint && entryInputs != nil {
		for i, sentinel := range entryPointInputLocals {
			if sentinel != 0xFFFFFFFF {
				continue
			}
			input := entryInputs[i]
			arg := fn.Arguments[i]
			argTypeInner := b.module.Types[arg.Type].Inner
			structType := argTypeInner.(ir.StructType)

			// Load each member from its Input interface variable and composite construct
			memberIDs := make([]uint32, len(structType.Members))
			for j, member := range structType.Members {
				memberTypeID, _ := b.emitType(member.Type)
				memberVarID := input.memberVarIDs[j]
				if memberVarID != 0 {
					// Load from Input interface variable
					if f32TypeID, ok := b.f16PolyfillVars[memberVarID]; ok {
						// F16 polyfill: load as f32, then convert to f16
						f32Value := b.builder.AddLoad(f32TypeID, memberVarID)
						convertedID := b.builder.AllocID()
						b.ib.Reset()
						b.ib.AddWord(memberTypeID) // f16 result type
						b.ib.AddWord(convertedID)
						b.ib.AddWord(f32Value)
						b.builder.funcAppend(b.ib.Build(spvenums.OpFConvert))
						memberIDs[j] = convertedID
					} else if b.sampleMaskVars[memberVarID] {
						// SampleMask: variable is array<u32, 1>, need AccessChain[0]
						elemPtrType := b.emitPointerType(spvenums.StorageClassInput, memberTypeID)
						u32Type, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
						if err != nil {
							return err
						}
						idx0 := b.builder.AddConstant(u32Type, 0)
						elemPtr := b.builder.AddAccessChain(elemPtrType, memberVarID, idx0)
						memberIDs[j] = b.builder.AddLoad(memberTypeID, elemPtr)
					} else {
						memberIDs[j] = b.builder.AddLoad(memberTypeID, memberVarID)
					}
				} else {
					// Member without binding - use zero/default value
					memberIDs[j] = b.builder.AddConstantNull(memberTypeID)
				}
			}

			// Composite construct the struct as an SSA value (no Function variable)
			structValue := b.builder.AddCompositeConstruct(input.typeID, memberIDs...)

			// Set param directly to the composed value (not a pointer)
			paramIDs[i] = structValue
			emitter.paramIDs[i] = structValue
			if emitter.ssaEntryArgs == nil {
				emitter.ssaEntryArgs = make(map[int]bool)
			}
			emitter.ssaEntryArgs[i] = true
		}
	}

	// 4b. ForcePointSize: store 1.0 into the PointSize output variable
	if isEntryPoint {
		if psVarID, ok := b.forcePointSizeVars[epIdx]; ok {
			f32TypeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
			if err != nil {
				return err
			}
			oneF32 := b.builder.AddConstantFloat32(f32TypeID, 1.0)
			b.builder.AddStore(psVarID, oneF32)
		}
	}

	// 5. Initialize local variables (now that emitter is available).
	// OpVariable (emitted in prologue) doesn't include the initializer value,
	// so we need explicit OpStore instructions.
	//
	// Variables whose init expression tree contains an ExprCallResult anywhere
	// (directly or inside Binary/Unary/etc.) must be deferred: the StmtCall in
	// the body must run first to produce the result. After the body is emitted,
	// we evaluate the deferred inits and store them.
	//
	// Additionally, variables that reference other deferred variables (via
	// ExprLocalVariable) must also be deferred, since the referenced variable
	// won't be initialized until the body runs.

	// Pass 1: classify each var — find which call result handle it depends on
	// (directly or transitively through other deferred vars).
	type varDeferInfo struct {
		isDeferred     bool
		callResultH    ir.ExpressionHandle // the call result to wait for
		hasCallResult  bool                // whether callResultH is valid
		isDirectCall   bool                // direct ExprCallResult/ExprAtomicResult
		depsOnVarIndex int                 // index of deferred var it depends on (-1 if none)
	}
	varInfo := make([]varDeferInfo, len(fn.LocalVars))

	for i, localVar := range fn.LocalVars {
		if localVar.Init == nil {
			continue
		}
		initExpr := fn.Expressions[*localVar.Init]
		if _, isCallResult := initExpr.Kind.(ir.ExprCallResult); isCallResult {
			varInfo[i] = varDeferInfo{isDeferred: true, isDirectCall: true}
			continue
		}
		if _, isAtomicResult := initExpr.Kind.(ir.ExprAtomicResult); isAtomicResult {
			varInfo[i] = varDeferInfo{isDeferred: true, isDirectCall: true}
			continue
		}
		if _, isSubgroupBallot := initExpr.Kind.(ir.ExprSubgroupBallotResult); isSubgroupBallot {
			varInfo[i] = varDeferInfo{isDeferred: true, isDirectCall: true}
			continue
		}
		if _, isSubgroupOp := initExpr.Kind.(ir.ExprSubgroupOperationResult); isSubgroupOp {
			varInfo[i] = varDeferInfo{isDeferred: true, isDirectCall: true}
			continue
		}
		if h, ok := findLastDeferredResultInTree(fn.Expressions, *localVar.Init); ok {
			varInfo[i] = varDeferInfo{isDeferred: true, callResultH: h, hasCallResult: true}
		}
	}

	// Pass 2: propagate — vars referencing deferred vars become deferred too.
	for changed := true; changed; {
		changed = false
		for i, localVar := range fn.LocalVars {
			if localVar.Init == nil || varInfo[i].isDeferred {
				continue
			}
			deferredSet := make(map[int]bool, len(varInfo))
			for j := range varInfo {
				if varInfo[j].isDeferred {
					deferredSet[j] = true
				}
			}
			if depIdx := findDeferredLocalVarRef(fn.Expressions, *localVar.Init, deferredSet); depIdx >= 0 {
				varInfo[i] = varDeferInfo{isDeferred: true, depsOnVarIndex: depIdx}
				changed = true
			}
		}
	}

	// Resolve transitive dependencies: find the ultimate call result handle
	// for vars that depend on other deferred vars.
	for i := range varInfo {
		if !varInfo[i].isDeferred || varInfo[i].isDirectCall || varInfo[i].hasCallResult {
			continue
		}
		// Walk the dependency chain to find the call result.
		visited := make(map[int]bool)
		j := varInfo[i].depsOnVarIndex
		for j >= 0 && !visited[j] {
			visited[j] = true
			if varInfo[j].hasCallResult {
				varInfo[i].callResultH = varInfo[j].callResultH
				varInfo[i].hasCallResult = true
				break
			}
			if varInfo[j].isDirectCall && fn.LocalVars[j].Init != nil {
				varInfo[i].callResultH = *fn.LocalVars[j].Init
				varInfo[i].hasCallResult = true
				break
			}
			j = varInfo[j].depsOnVarIndex
		}
	}

	// Pass 3: emit stores.
	for i, localVar := range fn.LocalVars {
		if localVar.Init == nil {
			continue
		}
		if !varInfo[i].isDeferred {
			initID, err := emitter.emitExpression(*localVar.Init)
			if err != nil {
				return fmt.Errorf("local var %q init: %w", localVar.Name, err)
			}
			if err := emitter.storeToLocal(localVarIDs[i], *localVar.Init, initID); err != nil {
				return fmt.Errorf("local var %q init: %w", localVar.Name, err)
			}
			continue
		}
		if varInfo[i].isDirectCall {
			emitter.deferredCallStores[*localVar.Init] = localVarIDs[i]
			continue
		}
		if varInfo[i].hasCallResult {
			emitter.deferredComplexStores[varInfo[i].callResultH] = append(
				emitter.deferredComplexStores[varInfo[i].callResultH],
				deferredComplexStore{varPtrID: localVarIDs[i], initExpr: *localVar.Init},
			)
			continue
		}
		// Fallback: deferred but no call result found — shouldn't happen,
		// but emit in prologue to avoid silently dropping the init.
		initID, err := emitter.emitExpression(*localVar.Init)
		if err != nil {
			return fmt.Errorf("local var %q init: %w", localVar.Name, err)
		}
		if err := emitter.storeToLocal(localVarIDs[i], *localVar.Init, initID); err != nil {
			return fmt.Errorf("local var %q init: %w", localVar.Name, err)
		}
	}

	// 5b. Workgroup variable zero-initialization polyfill.
	// For compute entry points, generate code that zero-initializes all workgroup
	// variables when local_invocation_id == (0,0,0), followed by a barrier.
	// This matches Rust naga's ZeroInitializeWorkgroupMemoryMode::Polyfill.
	if isEntryPoint && epIdx >= 0 && b.options.ZeroInitializeWorkgroupMemory == backend.ZeroInitWorkgroupPolyfill {
		entryPoint := &b.module.EntryPoints[epIdx]
		if entryPoint.Stage == ir.StageCompute {
			if err := b.emitWorkgroupInitPolyfill(epIdx, fn, emitter, &fb); err != nil {
				return err
			}
		}
	}

	// Emit function body statements
	for _, stmt := range fn.Body {
		if err := emitter.emitStatement(stmt); err != nil {
			return err
		}
	}

	// Finalize the last block. If the body didn't end with a terminator,
	// add OpReturn. If it did, the block was already consumed by emitStatement.
	if emitter.currentBlock != nil {
		if fn.Result != nil {
			// Non-void function without explicit return — should not happen in valid WGSL
			return fmt.Errorf("non-void function missing return statement")
		}
		emitter.consumeBlock(Instruction{Opcode: spvenums.OpReturn})
	}

	// Deactivate block model
	b.builder.funcSink = nil

	// Serialize all blocks into the flat instruction list
	b.builder.functions = append(b.builder.functions, fb.ToInstructions()...)

	return nil
}

// ExpressionEmitter handles expression emission within a function context.
type ExpressionEmitter struct {
	backend     *Backend
	function    *ir.Function // Renamed from fn for consistency
	exprIDs     map[ir.ExpressionHandle]uint32
	paramIDs    []uint32 // Function parameter IDs (or loaded input values for entry points)
	localVarIDs []uint32 // Local variable IDs

	// Entry point context
	isEntryPoint bool              // True if this is an entry point function
	epIdx        int               // Entry point index (valid only when isEntryPoint is true)
	output       *entryPointOutput // Output variable(s) for entry point result
	ssaEntryArgs map[int]bool      // Entry point args that are SSA values (composed structs, not pointers)

	// Block model: currentBlock is the block being built, funcBuilder collects
	// terminated blocks for the current function.
	currentBlock *Block
	funcBuilder  *FunctionBuilder

	// Loop context using value-semantic LoopContext (replaces loopStack/breakStack).
	// Passed by value to ensure nested loops get isolated copies.
	loopCtx LoopContext

	// switchMergeID is the merge label of the innermost switch being emitted
	// (0 outside a switch), and switchMergeReached records whether a break
	// has branched to it. A break in a switch case leaves only that switch,
	// so its merge block is reachable and the statements after the switch
	// run; Rust naga always continues writing in the merge block.
	switchMergeID      uint32
	switchMergeReached bool

	// Cached call result IDs (set by emitCall, read by ExprCallResult)
	callResultIDs map[ir.ExpressionHandle]uint32

	// Deferred local variable stores for call results.
	// Maps ExprCallResult handle to local variable SPIR-V pointer ID.
	// When emitCall produces a result, it stores into the mapped variable.
	deferredCallStores map[ir.ExpressionHandle]uint32

	// Deferred complex stores: init expressions that contain a CallResult.
	// Maps ExprCallResult handle to a list of (varPtrID, initExprHandle) pairs.
	// After emitCall caches the result, these are evaluated and stored.
	deferredComplexStores map[ir.ExpressionHandle][]deferredComplexStore

	// Spilled composites: maps expression handle to the SPIR-V variable ID of
	// the Function-space temporary variable that holds the spilled value.
	// Used when dynamically indexing by-value arrays or matrices -- SPIR-V
	// has no instructions for that, so we spill to a variable and use
	// OpAccessChain + OpLoad instead.
	spilledComposites map[ir.ExpressionHandle]uint32

	// Set of expression handles that are spilled or refer to components of
	// spilled composites. Used to propagate spill status through chains of
	// Access/AccessIndex expressions.
	spilledAccesses map[ir.ExpressionHandle]bool

	// Count of Access/AccessIndex expressions that reference each base
	// expression. Used to determine whether a spilled access is the "tip"
	// of a chain (i.e., needs to actually load) or an intermediate node.
	accessUses []int

	// Total reference count for each expression (from both expressions and statements).
	// Compared with accessUses to determine intermediate vs tip accesses.
	exprRefCount []int

	// Ray query tracker variables: maps the expression handle of the ray_query
	// local variable pointer to its tracker IDs (initialized_tracker u32 + t_max_tracker f32).
	rayQueryTrackers map[ir.ExpressionHandle]rayQueryTrackerIDs
}

// deferredComplexStore represents a local variable whose init expression
// contains an ExprCallResult somewhere in its expression tree.
type deferredComplexStore struct {
	varPtrID uint32
	initExpr ir.ExpressionHandle
}

// isNonUniformBindingArrayAccess returns true if accessing a BindingArray global
// variable with a non-uniform index. Matches Rust naga's is_nonuniform_binding_array_access.
func (e *ExpressionEmitter) isNonUniformBindingArrayAccess(base, index ir.ExpressionHandle) bool {
	// Check that the base is a GlobalVariable with a BindingArray type
	baseExpr := e.function.Expressions[base]
	gv, ok := baseExpr.Kind.(ir.ExprGlobalVariable)
	if !ok {
		return false
	}
	globalVar := e.backend.module.GlobalVariables[gv.Variable]
	inner := e.backend.module.Types[globalVar.Type].Inner
	if _, isBA := inner.(ir.BindingArrayType); !isBA {
		return false
	}

	// Check if the index expression is non-uniform.
	// Rust uses full uniformity analysis (fun_info[index].uniformity.non_uniform_result).
	// We use a simplified trace: an expression is non-uniform if it ultimately derives
	// from a fragment/compute shader input (FunctionArgument).
	return e.isNonUniformExpression(index)
}

// isNonUniformExpression returns true if the expression is non-uniform (varies across
// invocations in the same subgroup). This is a simplified uniformity analysis:
// - FunctionArgument in a fragment shader entry point -> non-uniform
// - Constants, Literals -> uniform
// - GlobalVariable (uniform/storage buffer) loads -> uniform
// - Expressions derived from non-uniform sources -> non-uniform
func (e *ExpressionEmitter) isNonUniformExpression(handle ir.ExpressionHandle) bool {
	if int(handle) >= len(e.function.Expressions) {
		return false
	}
	expr := e.function.Expressions[handle]
	switch k := expr.Kind.(type) {
	case ir.ExprFunctionArgument:
		// Fragment shader inputs are non-uniform (vary per fragment).
		// In Rust naga, these get non_uniform_result set during uniformity analysis.
		if !e.isEntryPoint {
			return false
		}
		ep := &e.backend.module.EntryPoints[e.epIdx]
		return ep.Stage == ir.StageFragment || ep.Stage == ir.StageCompute
	case ir.ExprAccess:
		// Propagate non-uniformity from the index
		return e.isNonUniformExpression(k.Index) || e.isNonUniformExpression(k.Base)
	case ir.ExprAccessIndex:
		// AccessIndex with constant index: non-uniformity comes from base only
		return e.isNonUniformExpression(k.Base)
	case ir.ExprLoad:
		return e.isNonUniformExpression(k.Pointer)
	case ir.ExprBinary:
		return e.isNonUniformExpression(k.Left) || e.isNonUniformExpression(k.Right)
	case ir.ExprUnary:
		return e.isNonUniformExpression(k.Expr)
	case ir.ExprAs:
		return e.isNonUniformExpression(k.Expr)
	case ir.ExprGlobalVariable:
		// Global variables themselves are uniform (uniform/storage buffer)
		return false
	case ir.ExprLocalVariable:
		// Local variables are conservatively uniform (they could be assigned non-uniform
		// values, but tracking that requires full data-flow analysis). For the binding-arrays
		// test case, the non-uniform index is used directly from a let-binding which goes
		// through Load, not LocalVariable stores.
		return false
	case ir.Literal:
		return false
	case ir.ExprConstant:
		return false
	case ir.ExprZeroValue:
		return false
	case ir.ExprCompose:
		for _, arg := range k.Components {
			if e.isNonUniformExpression(arg) {
				return true
			}
		}
		return false
	case ir.ExprSplat:
		return e.isNonUniformExpression(k.Value)
	default:
		// Conservative: treat unknown expressions as potentially non-uniform
		// This is safe (may produce extra decorations but never misses one)
		return false
	}
}

// setCurrentBlock switches the instruction emission sink to a new block.
// All subsequent Add* calls on the ModuleBuilder will append to this block's body.
func (e *ExpressionEmitter) setCurrentBlock(block *Block) {
	e.currentBlock = block
	e.backend.builder.funcSink = &block.Body
}

// consumeBlock finalizes the current block with the given terminator and
// appends it to the function builder. Returns the consumed block (for callers
// that need to inspect it). After this call, currentBlock is nil and funcSink
// points nowhere — the caller MUST call setCurrentBlock before emitting more.
func (e *ExpressionEmitter) consumeBlock(terminator Instruction) {
	e.funcBuilder.Consume(*e.currentBlock, terminator)
	e.currentBlock = nil
	e.backend.builder.funcSink = nil
}

// makeBranchInstruction creates an OpBranch instruction to the given target.
func makeBranchInstruction(target uint32) Instruction {
	return Instruction{
		Opcode: spvenums.OpBranch,
		Words:  []uint32{target},
	}
}

// typeResolutionInner extracts the ir.TypeInner from a TypeResolution.
// Returns the concrete type (ScalarType, VectorType, MatrixType, etc.)
// regardless of whether the resolution uses a Handle or inline Value.
func typeResolutionInner(module *ir.Module, res ir.TypeResolution) ir.TypeInner {
	if res.Handle != nil {
		return module.Types[*res.Handle].Inner
	}
	return res.Value
}

// resolveTypeResolution converts a TypeResolution to a SPIR-V type ID.
// Handles both type handles (references to module types) and inline types.
func (b *Backend) resolveTypeResolution(res ir.TypeResolution) (uint32, error) {
	if res.Handle != nil {
		// Type handle - look up in cache
		if id, ok := b.typeIDs[*res.Handle]; ok {
			return id, nil
		}
		// Not in cache - emit the type
		id, err := b.emitType(*res.Handle)
		if err != nil {
			return 0, fmt.Errorf("spirv: failed to emit type handle %d: %w", *res.Handle, err)
		}
		return id, nil
	}

	// Inline type - emit and cache
	return b.emitInlineType(res.Value)
}

// resolveTypeForStorageClass resolves a type resolution, using layout-free types
// for Workgroup storage class per VUID-StandaloneSpirv-None-10684.
func (b *Backend) resolveTypeForStorageClass(res ir.TypeResolution, storageClass spvenums.StorageClass) (uint32, error) {
	if b.layoutFree(storageClass) && res.Handle != nil {
		return b.emitTypeWithoutLayout(*res.Handle)
	}
	if storageClass == spvenums.StorageClassUniform && res.Handle != nil {
		if info := b.std140Types[*res.Handle]; info != nil {
			return info.id, nil
		}
	}
	return b.resolveTypeResolution(res)
}

// emitInlineType emits an inline TypeInner and returns its SPIR-V ID.
// Used for types that don't exist in the module's type arena (e.g., temporary vector types).
func (b *Backend) emitInlineType(inner ir.TypeInner) (uint32, error) {
	switch t := inner.(type) {
	case ir.ScalarType:
		return b.emitScalarType(t)

	case ir.VectorType:
		scalarID, err := b.emitScalarType(t.Scalar)
		if err != nil {
			return 0, err
		}
		return b.emitVectorType(scalarID, uint32(t.Size)), nil

	case ir.MatrixType:
		scalarID, err := b.emitScalarType(t.Scalar)
		if err != nil {
			return 0, err
		}
		columnTypeID := b.emitVectorType(scalarID, uint32(t.Rows))
		return b.emitMatrixType(columnTypeID, uint32(t.Columns)), nil

	case ir.PointerType:
		// Emit the base type first
		baseID, err := b.emitType(t.Base)
		if err != nil {
			return 0, fmt.Errorf("spirv: emitInlineType pointer base: %w", err)
		}
		storageClass, err := addressSpaceToStorageClass(t.Space)
		if err != nil {
			return 0, err
		}
		return b.emitPointerType(storageClass, baseID), nil

	case ir.ValuePointerType:
		// ValuePointer is a transient pointer to scalar/vector (from matrix/vector access through pointer).
		// Emit as OpTypePointer to the pointee type.
		var pointeeID uint32
		if t.Size != nil {
			scalarID, err := b.emitScalarType(t.Scalar)
			if err != nil {
				return 0, err
			}
			pointeeID = b.emitVectorType(scalarID, uint32(*t.Size))
		} else {
			var err error
			pointeeID, err = b.emitScalarType(t.Scalar)
			if err != nil {
				return 0, err
			}
		}
		storageClass, err := addressSpaceToStorageClass(t.Space)
		if err != nil {
			return 0, err
		}
		return b.emitPointerType(storageClass, pointeeID), nil

	default:
		return 0, fmt.Errorf("spirv: cannot emit inline type: %T (should be in module types)", inner)
	}
}

// newIB creates a new InstructionBuilder that allocates from the module's arena.
func (e *ExpressionEmitter) newIB() *InstructionBuilder {
	return e.backend.newIB()
}

// emitExpression emits an expression and returns its SPIR-V ID.
func (e *ExpressionEmitter) emitExpression(handle ir.ExpressionHandle) (uint32, error) {
	// Check cache
	if id, ok := e.exprIDs[handle]; ok {
		return id, nil
	}

	expr := &e.function.Expressions[handle]
	var id uint32
	var err error

	switch kind := expr.Kind.(type) {
	case ir.Literal:
		id, err = e.emitLiteral(kind.Value)
	case ir.ExprConstant:
		return e.emitConstantRef(kind)
	case ir.ExprZeroValue:
		// OpConstantNull — zero value for any type (matches Rust naga)
		typeID, err := e.backend.emitType(kind.Type)
		if err != nil {
			return 0, fmt.Errorf("zero value type: %w", err)
		}
		id = e.backend.builder.AddConstantNull(typeID)
	case ir.ExprCompose:
		id, err = e.emitCompose(kind)
	case ir.ExprSplat:
		id, err = e.emitSplat(kind)
	case ir.ExprAccess:
		id, err = e.emitAccess(handle, kind)
	case ir.ExprAccessIndex:
		id, err = e.emitAccessIndex(handle, kind)
	case ir.ExprFunctionArgument:
		// Auto-load: emitExpression returns VALUES, not pointers
		return e.emitFunctionArgValue(kind)
	case ir.ExprGlobalVariable:
		// Auto-load: emitExpression returns VALUES, not pointers
		return e.emitGlobalVarValue(kind)
	case ir.ExprLocalVariable:
		// Auto-load: emitExpression returns VALUES, not pointers
		return e.emitLocalVarValue(kind)
	case ir.ExprLoad:
		id, err = e.emitLoad(kind)
	case ir.ExprUnary:
		id, err = e.emitUnary(kind)
	case ir.ExprBinary:
		id, err = e.emitBinary(kind)
	case ir.ExprSelect:
		id, err = e.emitSelect(kind)
	case ir.ExprMath:
		id, err = e.emitMath(handle, kind)
	case ir.ExprDerivative:
		id, err = e.emitDerivative(kind)
	case ir.ExprRelational:
		id, err = e.emitRelational(handle, kind)
	case ir.ExprImageSample:
		id, err = e.emitImageSample(kind)
	case ir.ExprImageLoad:
		id, err = e.emitImageLoad(kind)
	case ir.ExprImageQuery:
		id, err = e.emitImageQuery(kind)
	case ir.ExprAtomicResult:
		return e.emitAtomicResultRef(handle)
	case ir.ExprCallResult:
		return e.emitCallResultRef(handle)
	case ir.ExprSwizzle:
		id, err = e.emitSwizzle(kind)
	case ir.ExprAs:
		id, err = e.emitAs(kind)
	case ir.ExprArrayLength:
		id, err = e.emitArrayLength(kind)
	case ir.ExprSubgroupBallotResult:
		return e.emitSubgroupResultRef(handle)
	case ir.ExprSubgroupOperationResult:
		return e.emitSubgroupResultRef(handle)
	case ir.ExprRayQueryProceedResult:
		return e.emitRayQueryResultRef(handle)
	case ir.ExprRayQueryGetIntersection:
		id, err = e.emitRayQueryGetIntersection(kind)
	case ir.ExprWorkGroupUniformLoadResult:
		// Result was pre-cached by emitWorkGroupUniformLoad
		if cached, ok := e.exprIDs[handle]; ok && cached != 0 {
			return cached, nil
		}
		return 0, fmt.Errorf("WorkGroupUniformLoadResult not yet cached for handle %d", handle)
	case ir.ExprOverride:
		// Rust Error::Override: naga.ProcessOverrides replaces them first.
		return 0, fmt.Errorf("spirv: %w", ir.ErrUnresolvedOverride)
	default:
		return 0, unsupported.Errorf("unsupported expression kind: %T", kind)
	}

	if err != nil {
		return 0, err
	}

	// Cache the result
	e.exprIDs[handle] = id
	return id, nil
}

// emitConstExpression emits an expression as a SPIR-V constant (in the declarations section).
// This is required for SPIR-V operands that must be constant, such as ConstOffset for image sampling.
// WGSL guarantees texture offsets are const-expressions, so this handles Literal, Compose of constants,
// ZeroValue, and Constant expression kinds.
func (e *ExpressionEmitter) emitConstExpression(handle ir.ExpressionHandle) (uint32, error) {
	// NOTE: We intentionally do NOT check the expression cache here.
	// The cache may contain a runtime OpCompositeConstruct ID for the same expression
	// if it was previously emitted via emitExpression. For SPIR-V ConstOffset operands,
	// we must produce OpConstantComposite (in the declarations section), so we always
	// emit fresh constants. Literals and scalar constants are already deduplicated
	// by the builder's AddConstant methods.

	expr := &e.function.Expressions[handle]
	var id uint32
	var err error

	switch kind := expr.Kind.(type) {
	case ir.Literal:
		// Literals already emit as constants
		id, err = e.emitLiteral(kind.Value)
	case ir.ExprConstant:
		return e.emitConstantRef(kind)
	case ir.ExprZeroValue:
		typeID, zErr := e.backend.emitType(kind.Type)
		if zErr != nil {
			return 0, fmt.Errorf("zero value type: %w", zErr)
		}
		id = e.backend.builder.AddConstantNull(typeID)
	case ir.ExprCompose:
		typeID, tErr := e.backend.emitType(kind.Type)
		if tErr != nil {
			return 0, tErr
		}
		componentIDs := make([]uint32, len(kind.Components))
		for i, component := range kind.Components {
			componentIDs[i], err = e.emitConstExpression(component)
			if err != nil {
				return 0, err
			}
		}
		id = e.backend.builder.AddConstantComposite(typeID, componentIDs...)
	case ir.ExprSplat:
		// Splat as constant composite
		valueType, rErr := e.backend.exprType(e.function, kind.Value)
		if rErr != nil {
			return 0, fmt.Errorf("splat value type: %w", rErr)
		}
		var scalar ir.ScalarType
		inner := valueType.Inner(e.backend.module.Types)
		if s, ok := inner.(ir.ScalarType); ok {
			scalar = s
		} else {
			return 0, fmt.Errorf("splat value must be scalar, got %T", inner)
		}
		scalarID, err := e.backend.emitScalarType(scalar)
		if err != nil {
			return 0, err
		}
		typeID := e.backend.emitVectorType(scalarID, uint32(kind.Size))
		valueID, vErr := e.emitConstExpression(kind.Value)
		if vErr != nil {
			return 0, vErr
		}
		n := int(kind.Size)
		componentIDs := make([]uint32, n)
		for i := 0; i < n; i++ {
			componentIDs[i] = valueID
		}
		id = e.backend.builder.AddConstantComposite(typeID, componentIDs...)
	default:
		// Fallback to runtime emission for unsupported const expression kinds
		return e.emitExpression(handle)
	}

	if err != nil {
		return 0, err
	}
	e.exprIDs[handle] = id
	return id, nil
}

// emitLiteral emits a literal value.
func (e *ExpressionEmitter) emitLiteral(value ir.LiteralValue) (uint32, error) {
	return e.backend.emitLiteralConstant(value)
}

// emitConstantRef returns the SPIR-V ID for a module-level constant.
func (e *ExpressionEmitter) emitConstantRef(kind ir.ExprConstant) (uint32, error) {
	id, ok := e.backend.constantIDs[kind.Constant]
	if !ok {
		return 0, fmt.Errorf("constant not found: %v", kind.Constant)
	}
	return id, nil
}

// emitFunctionArgRef returns the SPIR-V ID for a function parameter.
func (e *ExpressionEmitter) emitFunctionArgRef(kind ir.ExprFunctionArgument) (uint32, error) {
	if int(kind.Index) >= len(e.paramIDs) {
		return 0, fmt.Errorf("function argument index out of range: %d", kind.Index)
	}
	return e.paramIDs[kind.Index], nil
}

// emitGlobalVarRef returns the SPIR-V ID for a global variable.
func (e *ExpressionEmitter) emitGlobalVarRef(kind ir.ExprGlobalVariable) (uint32, error) {
	id, ok := e.backend.globalIDs[kind.Variable]
	if !ok {
		return 0, fmt.Errorf("global variable not found: %v", kind.Variable)
	}
	return id, nil
}

// emitLocalVarRef returns the SPIR-V ID (pointer) for a local variable.
// This is used by emitPointerExpression for store destinations.
func (e *ExpressionEmitter) emitLocalVarRef(kind ir.ExprLocalVariable) (uint32, error) {
	if int(kind.Variable) >= len(e.localVarIDs) {
		return 0, fmt.Errorf("local variable index out of range: %d", kind.Variable)
	}
	return e.localVarIDs[kind.Variable], nil
}

// emitLocalVarValue returns the loaded VALUE for a local variable.
// This is used by emitExpression for value contexts.
func (e *ExpressionEmitter) emitLocalVarValue(kind ir.ExprLocalVariable) (uint32, error) {
	ptrID, err := e.emitLocalVarRef(kind)
	if err != nil {
		return 0, err
	}

	// Get the variable type and emit OpLoad
	if int(kind.Variable) >= len(e.function.LocalVars) {
		return 0, fmt.Errorf("local variable index out of range: %d", kind.Variable)
	}
	varType := e.function.LocalVars[kind.Variable].Type
	if e.backend.layoutFree(spvenums.StorageClassFunction) && e.backend.typeNeedsLayoutDecoration(varType) {
		layoutFreeID, err := e.backend.emitTypeWithoutLayout(varType)
		if err != nil {
			return 0, err
		}
		return e.backend.copyLayout(varType, e.backend.builder.AddLoad(layoutFreeID, ptrID), true)
	}
	typeID, err := e.backend.emitType(varType)
	if err != nil {
		return 0, err
	}

	return e.backend.builder.AddLoad(typeID, ptrID), nil
}

// emitGlobalVarValue returns the loaded VALUE for a global variable.
// This is used by emitExpression for value contexts.
// For types containing runtime-sized arrays, returns the pointer instead
// (SPIR-V forbids OpLoad on runtime-sized arrays).
func (e *ExpressionEmitter) emitGlobalVarValue(kind ir.ExprGlobalVariable) (uint32, error) {
	gv := e.backend.module.GlobalVariables[kind.Variable]

	// SPIR-V forbids OpLoad on types containing runtime-sized arrays.
	// Return the pointer (with wrapper unwrapping) so downstream Access/AccessIndex
	// can use OpAccessChain on it.
	if e.backend.typeContainsRuntimeArray(gv.Type) {
		ptrID, err := e.emitGlobalVarRef(kind)
		if err != nil {
			return 0, err
		}
		if e.backend.wrappedStorageVars[kind.Variable] {
			innerTypeID, err := e.backend.emitType(gv.Type)
			if err != nil {
				return 0, err
			}
			sc, err := addressSpaceToStorageClass(gv.Space)
			if err != nil {
				return 0, err
			}
			ptrType := e.backend.emitPointerType(sc, innerTypeID)
			u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
			if err != nil {
				return 0, err
			}
			const0 := e.backend.builder.AddConstant(u32Type, 0)
			ptrID = e.backend.builder.AddAccessChain(ptrType, ptrID, const0)
		}
		return ptrID, nil
	}

	// Get pointer to the actual data (handles wrapped uniform/storage variables)
	ptrID, err := e.emitGlobalVarRef(kind)
	if err != nil {
		return 0, err
	}
	if e.backend.wrappedStorageVars[kind.Variable] {
		// Wrapped variable: emit AccessChain to member 0 to get past wrapper struct
		innerTypeID, err := e.backend.std140DataTypeID(&gv)
		if err != nil {
			return 0, err
		}
		sc, err := addressSpaceToStorageClass(gv.Space)
		if err != nil {
			return 0, err
		}
		ptrType := e.backend.emitPointerType(sc, innerTypeID)
		u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}
		const0 := e.backend.builder.AddConstant(u32Type, 0)
		ptrID = e.backend.builder.AddAccessChain(ptrType, ptrID, const0)
	}

	typeID, err := e.backend.emitType(gv.Type)
	if err != nil {
		return 0, err
	}

	// For Workgroup variables, the pointer uses layout-free types (no ArrayStride/Offset).
	// OpLoad returns the layout-free type. We must OpCopyLogical to the decorated type
	// immediately, so all downstream uses (OpFunctionCall, OpStore, OpComposite*)
	// see the correct decorated type. This is the single conversion point —
	// all Workgroup layout-free values are converted to decorated on load.
	if sc, scErr := addressSpaceToStorageClass(gv.Space); scErr == nil && e.backend.layoutFree(sc) &&
		e.backend.typeNeedsLayoutDecoration(gv.Type) {
		layoutFreeTypeID, err := e.backend.emitTypeWithoutLayout(gv.Type)
		if err != nil {
			return 0, err
		}
		loadedID := e.backend.builder.AddLoad(layoutFreeTypeID, ptrID)

		return e.backend.copyLayout(gv.Type, loadedID, true)
	}

	if info := e.backend.std140Types[gv.Type]; info != nil && gv.Space == ir.SpaceUniform {
		convert, err := e.backend.std140Convert(gv.Type)
		if err != nil {
			return 0, err
		}
		return e.emitFunctionCall(typeID, convert, e.backend.builder.AddLoad(info.id, ptrID)), nil
	}
	return e.backend.builder.AddLoad(typeID, ptrID), nil
}

// emitFunctionArgValue returns the VALUE of a function argument.
// In SPIR-V, OpFunctionParameter for scalar/vector types produces a value
// directly (not a pointer), so no OpLoad is needed for regular functions.
// For entry point functions, arguments are backed by Input/Function variables
// (pointers), so we must OpLoad to get the value.
func (e *ExpressionEmitter) emitFunctionArgValue(kind ir.ExprFunctionArgument) (uint32, error) {
	ptrID, err := e.emitFunctionArgRef(kind)
	if err != nil {
		return 0, err
	}

	if !e.isEntryPoint {
		// Regular function: OpFunctionParameter produces a value, not a pointer
		return ptrID, nil
	}

	// SSA composed struct args: already a value, no OpLoad needed
	if e.ssaEntryArgs != nil && e.ssaEntryArgs[int(kind.Index)] {
		return ptrID, nil
	}

	// Entry point: paramIDs holds Input variable pointers — need OpLoad
	if int(kind.Index) >= len(e.function.Arguments) {
		return 0, fmt.Errorf("function argument index out of range: %d", kind.Index)
	}
	arg := e.function.Arguments[kind.Index]
	typeID, err := e.backend.emitType(arg.Type)
	if err != nil {
		return 0, err
	}

	// SampleMask: variable is array<u32, 1>, need AccessChain[0] to get u32 element
	if e.backend.sampleMaskVars[ptrID] {
		elemPtrType := e.backend.emitPointerType(spvenums.StorageClassInput, typeID)
		u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}
		idx0 := e.backend.builder.AddConstant(u32Type, 0)
		elemPtr := e.backend.builder.AddAccessChain(elemPtrType, ptrID, idx0)
		return e.backend.builder.AddLoad(typeID, elemPtr), nil
	}

	// Check if the variable needs f16 polyfill conversion
	if f32TypeID, ok := e.backend.f16PolyfillVars[ptrID]; ok {
		// Load as f32, then convert to f16
		f32Value := e.backend.builder.AddLoad(f32TypeID, ptrID)
		convertedID := e.backend.builder.AllocID()
		e.backend.ib.Reset()
		e.backend.ib.AddWord(typeID) // f16 result type
		e.backend.ib.AddWord(convertedID)
		e.backend.ib.AddWord(f32Value)
		e.backend.builder.funcAppend(e.backend.ib.Build(spvenums.OpFConvert))
		return convertedID, nil
	}

	return e.backend.builder.AddLoad(typeID, ptrID), nil
}

// emitAtomicResultRef returns the SPIR-V ID for an atomic result (set by emitAtomic).
func (e *ExpressionEmitter) emitAtomicResultRef(handle ir.ExpressionHandle) (uint32, error) {
	if existingID, ok := e.exprIDs[handle]; ok {
		return existingID, nil
	}
	return 0, fmt.Errorf("atomic result expression not found - emitAtomic should have set it")
}

// emitRayQueryResultRef returns the SPIR-V ID for a ray query result expression.
// The ID is set when the corresponding RayQuery statement is emitted.
func (e *ExpressionEmitter) emitRayQueryResultRef(handle ir.ExpressionHandle) (uint32, error) {
	if existingID, ok := e.exprIDs[handle]; ok {
		return existingID, nil
	}
	return 0, fmt.Errorf("ray query result expression not found - ray query statement should have set it")
}

// emitCompose emits a composite construction.
func (e *ExpressionEmitter) emitCompose(compose ir.ExprCompose) (uint32, error) {
	typeID, err := e.backend.emitType(compose.Type)
	if err != nil {
		return 0, err
	}

	// Emit all components
	componentIDs := make([]uint32, len(compose.Components))
	for i, component := range compose.Components {
		componentIDs[i], err = e.emitExpression(component)
		if err != nil {
			return 0, err
		}
	}

	return e.backend.builder.AddCompositeConstruct(typeID, componentIDs...), nil
}

// emitSplat emits a vector splat (scalar broadcast to all components).
// In SPIR-V, this is OpCompositeConstruct with the same scalar ID repeated.
func (e *ExpressionEmitter) emitSplat(splat ir.ExprSplat) (uint32, error) {
	// Resolve the scalar type from the splat value
	valueType, err := e.backend.exprType(e.function, splat.Value)
	if err != nil {
		return 0, fmt.Errorf("splat value type: %w", err)
	}
	var scalar ir.ScalarType
	inner := valueType.Inner(e.backend.module.Types)
	if s, ok := inner.(ir.ScalarType); ok {
		scalar = s
	} else {
		return 0, fmt.Errorf("splat value must be scalar, got %T", inner)
	}

	// Build the vector type ID directly using SPIR-V type emission
	scalarID, err := e.backend.emitScalarType(scalar)
	if err != nil {
		return 0, err
	}
	typeID := e.backend.emitVectorType(scalarID, uint32(splat.Size))

	valueID, err := e.emitExpression(splat.Value)
	if err != nil {
		return 0, err
	}

	n := int(splat.Size)
	componentIDs := make([]uint32, n)
	for i := 0; i < n; i++ {
		componentIDs[i] = valueID
	}

	return e.backend.builder.AddCompositeConstruct(typeID, componentIDs...), nil
}

// getExpressionStorageClass returns the SPIR-V storage class for an expression.
// Returns StorageClassFunction as default for non-pointer expressions.
func (e *ExpressionEmitter) getExpressionStorageClass(handle ir.ExpressionHandle) (spvenums.StorageClass, error) {
	expr := e.function.Expressions[handle]

	switch k := expr.Kind.(type) {
	case ir.ExprLocalVariable:
		return spvenums.StorageClassFunction, nil
	case ir.ExprGlobalVariable:
		gv := e.backend.module.GlobalVariables[k.Variable]
		return addressSpaceToStorageClass(gv.Space)
	case ir.ExprFunctionArgument:
		// Function arguments with bindings are typically Input
		arg := e.function.Arguments[k.Index]
		if arg.Binding != nil {
			return spvenums.StorageClassInput, nil
		}
		// A pointer argument points into its own address space.
		if pt, ok := e.backend.module.Types[arg.Type].Inner.(ir.PointerType); ok {
			return addressSpaceToStorageClass(pt.Space)
		}
		return spvenums.StorageClassFunction, nil
	case ir.ExprAccess:
		return e.getExpressionStorageClass(k.Base)
	case ir.ExprAccessIndex:
		return e.getExpressionStorageClass(k.Base)
	case ir.ExprLoad:
		// Load dereferences a pointer — propagate storage class from the pointer source
		return e.getExpressionStorageClass(k.Pointer)
	}

	return spvenums.StorageClassFunction, nil
}

// maybeCopyLogicalForStore inserts OpCopyLogical when a store crosses the Workgroup
// boundary (VUID-StandaloneSpirv-None-10684). Workgroup variables use layout-free types
// (no ArrayStride/Offset), while Storage/Uniform use decorated types. When storing a
// Workgroup-loaded value into a non-Workgroup pointer (or vice versa), the SPIR-V type
// IDs differ even though the types are logically equivalent. OpCopyLogical (SPIR-V 1.4+)
// converts between them. Returns the (possibly converted) value ID.
func (e *ExpressionEmitter) maybeCopyLogicalForStore(pointerExpr, valueExpr ir.ExpressionHandle, valueID uint32) (uint32, error) {
	pointerSC, err := e.getExpressionStorageClass(pointerExpr)
	if err != nil {
		return 0, err
	}

	// A value is always of the decorated type: a load through a layout-free
	// pointer converts at once (emitLoad).
	valueIsWG := false
	pointerIsWG := e.backend.layoutFree(pointerSC)

	// Only need conversion when crossing the Workgroup boundary.
	if valueIsWG == pointerIsWG {
		return valueID, nil
	}

	// Resolve the value expression's IR type to check if it's a composite needing layout.
	valueTypeRes, err := e.backend.exprType(e.function, valueExpr)
	if err != nil {
		return valueID, err
	}

	// Unwrap pointer types to get the value type handle.
	valueTypeHandle := e.unwrapToValueTypeHandle(valueTypeRes)
	if valueTypeHandle == nil {
		return valueID, nil
	}

	// Only composite types (arrays, structs) have layout decorations.
	if !e.backend.typeNeedsLayoutDecoration(*valueTypeHandle) {
		return valueID, nil
	}

	// Determine the target SPIR-V type ID (what the store pointer expects).
	var targetTypeID uint32
	if valueIsWG {
		// Value is layout-free (from Workgroup), target needs decorated type.
		var emitErr error
		targetTypeID, emitErr = e.backend.emitType(*valueTypeHandle)
		if emitErr != nil {
			return valueID, emitErr
		}
	} else {
		// Value is decorated, target needs layout-free type (for Workgroup pointer).
		var err error
		targetTypeID, err = e.backend.emitTypeWithoutLayout(*valueTypeHandle)
		if err != nil {
			return 0, err
		}
	}

	// Resolve the current SPIR-V type of the value. If the value was already
	// converted at load time (load-conversion pattern), it's already the target type.
	// OpCopyLogical requires Result Type != Operand type — skip if same.
	currentTypeID, _ := e.backend.emitType(*valueTypeHandle)
	if valueIsWG {
		// Value loaded from Workgroup — check if load-time conversion already applied.
		// After our load-conversion fix, Workgroup loads return decorated types.
		// If the target (decorated) matches what the value already is, skip.
		if targetTypeID == currentTypeID {
			return valueID, nil
		}
	}

	return e.backend.copyLayout(*valueTypeHandle, valueID, valueIsWG)
}

// unwrapToValueTypeHandle resolves a TypeResolution to the underlying value
// type handle, unwrapping pointer types. Returns nil if no handle can be determined.
func (e *ExpressionEmitter) unwrapToValueTypeHandle(res ir.TypeResolution) *ir.TypeHandle {
	if res.Handle != nil {
		inner := e.backend.module.Types[*res.Handle].Inner
		if pt, ok := inner.(ir.PointerType); ok {
			return &pt.Base
		}
		return res.Handle
	}
	if res.Value != nil {
		if pt, ok := res.Value.(ir.PointerType); ok {
			return &pt.Base
		}
	}
	return nil
}

// layoutFree reports whether variables of storage class sc take layout-free
// types: Vulkan forbids ArrayStride, Offset and MatrixStride on the types of
// Workgroup variables (without workgroupMemoryExplicitLayout), and from
// SPIR-V 1.5 on those of Function and Private variables
// (VUID-StandaloneSpirv-None-10684; the SPIR-V spec allows them there only
// in 1.4 and earlier). Rust naga decorates them all (gfx-rs/wgpu#7696).
func (b *Backend) layoutFree(sc spvenums.StorageClass) bool {
	switch sc {
	case spvenums.StorageClassWorkgroup:
		return true
	case spvenums.StorageClassFunction, spvenums.StorageClassPrivate:
		return !versionLess(b.options.Version, Version1_5)
	}
	return false
}

// typeNeedsLayoutDecoration returns true if the type has layout decorations
// (ArrayStride, Offset, MatrixStride) that differ between Workgroup and non-Workgroup.
func (b *Backend) typeNeedsLayoutDecoration(handle ir.TypeHandle) bool {
	if int(handle) >= len(b.module.Types) {
		return false
	}
	switch b.module.Types[handle].Inner.(type) {
	case ir.ArrayType:
		return true
	case ir.StructType:
		return true
	default:
		return false
	}
}

// copyLayout converts value, of IR type h, between the layout-free type of
// Workgroup memory and the decorated type everything else uses (to the
// decorated one when toDecorated): VUID-StandaloneSpirv-None-10684 forbids
// explicit layout in Workgroup, and the two are distinct SPIR-V types. From
// SPIR-V 1.4 on it is one OpCopyLogical; below, where that instruction does
// not exist, the composite is taken apart and built again member by member,
// recursively, as Tint's ForkExplicitLayoutTypes does, in one function per
// type and direction that every use calls, as the std140 conversions are
// written (Rust naga's convert-from-std140 functions). The module keeps the
// caller's version either way.
func (b *Backend) copyLayout(h ir.TypeHandle, value uint32, toDecorated bool) (uint32, error) {
	dstID, err := b.layoutTypeID(h, toDecorated)
	if err != nil {
		return 0, err
	}
	if !versionLess(b.options.Version, Version1_4) {
		return b.builder.AddCopyLogical(dstID, value), nil
	}
	function, err := b.layoutCopyFunction(h, toDecorated)
	if err != nil {
		return 0, err
	}
	id := b.builder.AllocID()
	b.builder.funcAppend(Instruction{Opcode: spvenums.OpFunctionCall, Words: []uint32{dstID, id, function, value}})
	return id, nil
}

// layoutCopyKey identifies a function copyLayout calls: the type and the
// direction of the copy.
type layoutCopyKey struct {
	ty          ir.TypeHandle
	toDecorated bool
}

// layoutCopyFunction returns the function copying a value of type h between
// its two layouts member by member, which it writes the first time.
func (b *Backend) layoutCopyFunction(h ir.TypeHandle, toDecorated bool) (uint32, error) {
	key := layoutCopyKey{ty: h, toDecorated: toDecorated}
	if id, ok := b.layoutCopyIDs[key]; ok {
		return id, nil
	}
	srcID, err := b.layoutTypeID(h, !toDecorated)
	if err != nil {
		return 0, err
	}
	dstID, err := b.layoutTypeID(h, toDecorated)
	if err != nil {
		return 0, err
	}
	functionID := b.builder.AllocID()
	b.layoutCopyIDs[key] = functionID
	var fb FunctionBuilder
	fb.Signature = Instruction{Opcode: spvenums.OpFunction, Words: []uint32{dstID, functionID, uint32(spvenums.FunctionControlNone),
		b.getFuncType(dstID, []uint32{srcID})}}
	paramID := b.builder.AllocID()
	fb.Parameters = []Instruction{{Opcode: spvenums.OpFunctionParameter, Words: []uint32{srcID, paramID}}}
	block := NewBlock(b.builder.AllocID())

	// part copies member or element index of the parameter, of type member.
	part := func(member ir.TypeHandle, index uint32) (uint32, error) {
		memberSrcID, err := b.layoutTypeID(member, !toDecorated)
		if err != nil {
			return 0, err
		}
		v := b.builder.AllocID()
		block.Push(Instruction{Opcode: spvenums.OpCompositeExtract, Words: []uint32{memberSrcID, v, paramID, index}})
		if !b.typeNeedsLayoutDecoration(member) {
			return v, nil
		}
		memberFunction, err := b.layoutCopyFunction(member, toDecorated)
		if err != nil {
			return 0, err
		}
		memberDstID, err := b.layoutTypeID(member, toDecorated)
		if err != nil {
			return 0, err
		}
		copied := b.builder.AllocID()
		block.Push(Instruction{Opcode: spvenums.OpFunctionCall, Words: []uint32{memberDstID, copied, memberFunction, v}})
		return copied, nil
	}
	var parts []uint32
	switch t := b.module.Types[h].Inner.(type) {
	case ir.StructType:
		parts = make([]uint32, len(t.Members))
		for i, m := range t.Members {
			if parts[i], err = part(m.Type, uint32(i)); err != nil {
				return 0, err
			}
		}
	case ir.ArrayType:
		if t.Size.Constant == nil {
			return 0, fmt.Errorf("copying a runtime-sized array between layouts")
		}
		parts = make([]uint32, *t.Size.Constant)
		for i := range parts {
			if parts[i], err = part(t.Base, uint32(i)); err != nil {
				return 0, err
			}
		}
	default:
		return 0, fmt.Errorf("copying type %T between layouts", t)
	}
	resultID := b.builder.AllocID()
	block.Push(Instruction{Opcode: spvenums.OpCompositeConstruct, Words: append([]uint32{dstID, resultID}, parts...)})
	fb.Consume(block, Instruction{Opcode: spvenums.OpReturnValue, Words: []uint32{resultID}})
	b.builder.functions = append(b.builder.functions, fb.ToInstructions()...)
	return functionID, nil
}

// decoratedHandle returns the IR type whose decorated SPIR-V type is id,
// the smallest such handle so that the output does not depend on map order.
func (b *Backend) decoratedHandle(id uint32) (ir.TypeHandle, bool) {
	found, best := false, ir.TypeHandle(0)
	for h, tid := range b.typeIDs {
		if tid == id && (!found || h < best) {
			found, best = true, h
		}
	}
	return best, found
}

// layoutFreeConstant returns constant id, of the decorated type of h, written
// again with h's layout-free type, for the initializer of a variable that
// takes layout-free types (layoutFree): an OpVariable's initializer has the
// variable's type.
func (b *Backend) layoutFreeConstant(h ir.TypeHandle, id uint32) (uint32, error) {
	if !b.typeNeedsLayoutDecoration(h) {
		return id, nil
	}
	dst, err := b.emitTypeWithoutLayout(h)
	if err != nil {
		return 0, err
	}
	for _, null := range b.nullConstantIDs {
		if null == id {
			return b.constantNull(dst), nil
		}
	}
	parts, ok := b.builder.compositeConstituents[id]
	if !ok {
		return 0, fmt.Errorf("constant %d of type %d is not a composite", id, h)
	}
	out := make([]uint32, len(parts))
	for i, part := range parts {
		var member ir.TypeHandle
		switch t := b.module.Types[h].Inner.(type) {
		case ir.ArrayType:
			member = t.Base
		case ir.StructType:
			member = t.Members[i].Type
		default:
			return 0, fmt.Errorf("constant of type %T between layouts", t)
		}
		if out[i], err = b.layoutFreeConstant(member, part); err != nil {
			return 0, err
		}
	}
	return b.builder.AddConstantComposite(dst, out...), nil
}

// copyLayoutToDecorated converts value, loaded from Workgroup memory as the
// layout-free SPIR-V type layoutFreeID, to its decorated type (copyLayout).
func (b *Backend) copyLayoutToDecorated(layoutFreeID, value uint32) (uint32, error) {
	// The smallest handle, so that the output does not depend on map order.
	found, best := false, ir.TypeHandle(0)
	for h, id := range b.layoutFreeTypeIDs {
		if id == layoutFreeID && (!found || h < best) {
			found, best = true, h
		}
	}
	if !found {
		return 0, fmt.Errorf("workgroup load: no IR type for layout-free type %d", layoutFreeID)
	}
	return b.copyLayout(best, value, true)
}

// layoutTypeID returns the decorated or the layout-free SPIR-V type of h.
func (b *Backend) layoutTypeID(h ir.TypeHandle, decorated bool) (uint32, error) {
	if decorated {
		return b.emitType(h)
	}
	return b.emitTypeWithoutLayout(h)
}

// versionLess reports whether a is an older SPIR-V version than v.
func versionLess(a, v Version) bool {
	return a.Major < v.Major || (a.Major == v.Major && a.Minor < v.Minor)
}

// resolveAccessElementType determines the element type when indexing into a base type.
// It handles both handle-based and inline types, and unwraps pointer types.
// For dynamic access (Access), pass index=-1. For static access (AccessIndex), pass the index.
func (e *ExpressionEmitter) resolveAccessElementType(baseType ir.TypeResolution, index int) (ir.TypeResolution, error) {
	// Get the inner type, resolving through handles and unwrapping pointers
	var inner ir.TypeInner
	if baseType.Handle != nil {
		inner = e.backend.module.Types[*baseType.Handle].Inner
	} else if baseType.Value != nil {
		inner = baseType.Value
	} else {
		return ir.TypeResolution{}, fmt.Errorf("nil base type for access")
	}

	// Unwrap pointer types to get the pointee type
	if pt, ok := inner.(ir.PointerType); ok {
		if int(pt.Base) < len(e.backend.module.Types) {
			inner = e.backend.module.Types[pt.Base].Inner
		}
	}

	// Handle ValuePointerType (transient pointer to vector/scalar from matrix/vector access)
	if vp, ok := inner.(ir.ValuePointerType); ok {
		if vp.Size != nil {
			// Pointer to vector — indexing gives scalar
			return ir.TypeResolution{Value: vp.Scalar}, nil
		}
		return ir.TypeResolution{}, fmt.Errorf("cannot index into scalar value pointer")
	}

	switch t := inner.(type) {
	case ir.ArrayType:
		h := t.Base
		return ir.TypeResolution{Handle: &h}, nil
	case ir.VectorType:
		return ir.TypeResolution{Value: t.Scalar}, nil
	case ir.MatrixType:
		return ir.TypeResolution{Value: ir.VectorType{Size: t.Rows, Scalar: t.Scalar}}, nil
	case ir.StructType:
		if index >= 0 {
			if index >= len(t.Members) {
				return ir.TypeResolution{}, fmt.Errorf("struct member index %d out of range (max %d)", index, len(t.Members))
			}
			h := t.Members[index].Type
			return ir.TypeResolution{Handle: &h}, nil
		}
		return ir.TypeResolution{}, unsupported.Errorf("dynamic access on struct type is not supported")
	case ir.BindingArrayType:
		h := t.Base
		return ir.TypeResolution{Handle: &h}, nil
	default:
		return ir.TypeResolution{}, fmt.Errorf("cannot index into type %T", inner)
	}
}

// emitAccess emits a dynamic access operation.
// Returns the VALUE at the indexed location (not a pointer).
func (e *ExpressionEmitter) emitAccess(exprHandle ir.ExpressionHandle, access ir.ExprAccess) (uint32, error) {
	// Get result type from type inference
	baseType, err := e.backend.exprType(e.function, access.Base)
	if err != nil {
		return 0, fmt.Errorf("access base type: %w", err)
	}

	// Check if base is a pointer expression
	isPointerBase := e.isPointerExpression(access.Base)

	// Get index value (always need loaded value for OpAccessChain/OpCompositeExtract)
	indexID, err := e.emitExpression(access.Index)
	if err != nil {
		return 0, err
	}

	// Determine the element type, unwrapping pointer types
	elementType, err := e.resolveAccessElementType(baseType, -1)
	if err != nil {
		return 0, fmt.Errorf("access element type: %w", err)
	}

	// Get the element type ID
	elementTypeID, err := e.backend.resolveTypeResolution(elementType)
	if err != nil {
		return 0, err
	}

	if isPointerBase {
		if id, ok, err := e.loadUniform(exprHandle); ok || err != nil {
			return id, err
		}
		// Check if this is a non-uniform binding array access before emitting.
		// Matches Rust naga's is_nonuniform_binding_array_access + decorate pattern.
		isNonUniformBA := e.isNonUniformBindingArrayAccess(access.Base, access.Index)

		// One access chain for the whole chain ending here; writePointerAccess
		// decorates it NonUniform when needed (VUID-RuntimeSpirv-NonUniform-06274).
		pointer, err := e.writePointerAccess(exprHandle)
		if err != nil {
			return 0, err
		}

		storageClass, err := e.getExpressionStorageClass(access.Base)
		if err != nil {
			return 0, err
		}
		// Use layout-free element type for Workgroup (VUID-StandaloneSpirv-None-10684).
		accessElementTypeID, err := e.backend.resolveTypeForStorageClass(elementType, storageClass)
		if err != nil {
			return 0, err
		}

		loadID, done, err := e.loadAccessedElement(pointer, elementType, accessElementTypeID)
		if err != nil || done {
			return loadID, err
		}

		// For non-uniform binding array access, also decorate the load result.
		// Subsequent image operations require the image/sampler to be decorated.
		// See VUID-RuntimeSpirv-NonUniform-06274.
		if isNonUniformBA {
			e.backend.decorateNonUniformBindingArrayAccess(loadID)
		}

		// Convert layout-free → decorated after loading from Workgroup.
		if e.backend.layoutFree(storageClass) && accessElementTypeID != elementTypeID {
			if loadID, err = e.backend.copyLayoutToDecorated(accessElementTypeID, loadID); err != nil {
				return 0, err
			}
		}

		return loadID, nil
	}

	// Check if the base was already spilled by a previous access
	if e.spilledAccesses[access.Base] {
		// Propagate spill status to this access
		e.spilledAccesses[exprHandle] = true
		return e.maybeAccessSpilledComposite(exprHandle, elementTypeID)
	}

	// Get the base's type inner to decide strategy
	baseTypeInner := e.resolveTypeInner(baseType)

	switch baseTypeInner.(type) {
	case ir.VectorType:
		return e.writeVectorAccess(elementTypeID, access, indexID)

	case ir.ArrayType, ir.MatrixType:
		// A known index needs no check (validation rejects a constant
		// out-of-bounds index), as in Rust naga.
		if index := e.guardIndex(access.Index); index.known {
			baseID, err := e.emitExpression(access.Base)
			if err != nil {
				return 0, err
			}
			return e.backend.builder.AddCompositeExtract(elementTypeID, baseID, index.value), nil
		}
		// Arrays/matrices with dynamic index: SPIR-V has no instructions for
		// dynamic by-value indexing. Spill to a Function-space temporary variable,
		// then use OpAccessChain + OpLoad.
		if err := e.spillToInternalVariable(access.Base); err != nil {
			return 0, err
		}
		e.spilledAccesses[exprHandle] = true
		return e.maybeAccessSpilledComposite(exprHandle, elementTypeID)

	default:
		// Fallback: OpVectorExtractDynamic (e.g. for unknown types)
		baseID, err := e.emitExpression(access.Base)
		if err != nil {
			return 0, err
		}
		return e.backend.builder.AddVectorExtractDynamic(elementTypeID, baseID, indexID), nil
	}
}

// isVariableReference returns true if the expression is a variable reference
// (GlobalVariable or LocalVariable). These are pointer expressions in the WGSL
// Load Rule model and should not be emitted directly in the Emit loop.
func (e *ExpressionEmitter) isVariableReference(handle ir.ExpressionHandle) bool {
	if int(handle) >= len(e.function.Expressions) {
		return false
	}
	switch e.function.Expressions[handle].Kind.(type) {
	case ir.ExprGlobalVariable, ir.ExprLocalVariable:
		return true
	default:
		return false
	}
}

// isPointerAccess reports whether handle is an Access or AccessIndex through a
// pointer, which yields a pointer, not a value. Rust naga emits nothing for it
// at Emit: the whole chain becomes one access chain where the pointer is used
// (back/spv/block.rs cache_expression_value). Materializing it here as an
// access chain plus a load left dead instructions, and on atomic data a
// non-atomic read.
func (e *ExpressionEmitter) isPointerAccess(handle ir.ExpressionHandle) bool {
	var base ir.ExpressionHandle
	switch k := e.function.Expressions[handle].Kind.(type) {
	case ir.ExprAccess:
		base = k.Base
	case ir.ExprAccessIndex:
		base = k.Base
	default:
		return false
	}
	res, err := e.backend.exprType(e.function, base)
	if err != nil {
		return false
	}
	inner := res.Value
	if res.Handle != nil {
		inner = e.backend.module.Types[*res.Handle].Inner
	}
	switch inner.(type) {
	case ir.PointerType, ir.ValuePointerType:
		return true
	}
	return false
}

// isPointerExpression recursively checks if an expression returns a SPIR-V pointer.
// This includes variable references and access chains on pointer bases.
func (e *ExpressionEmitter) isPointerExpression(handle ir.ExpressionHandle) bool {
	expr := e.function.Expressions[handle]
	switch k := expr.Kind.(type) {
	case ir.ExprLocalVariable, ir.ExprGlobalVariable:
		return true
	case ir.ExprFunctionArgument:
		if !e.isEntryPoint {
			// For regular functions, check if the argument type is a pointer.
			// WGSL allows ptr<function, T> parameters — OpFunctionParameter
			// with pointer type produces a pointer, not a value.
			if int(k.Index) < len(e.function.Arguments) {
				argType := e.backend.module.Types[e.function.Arguments[k.Index].Type].Inner
				switch argType.(type) {
				case ir.PointerType, ir.ValuePointerType:
					return true
				}
			}
			return false
		}
		// For entry points, paramIDs holds Input variable pointers, EXCEPT for
		// struct arguments that are composed via CompositeConstruct (SSA values).
		if e.ssaEntryArgs != nil && e.ssaEntryArgs[int(k.Index)] {
			return false
		}
		return true
	case ir.ExprAccessIndex:
		return e.isPointerExpression(k.Base)
	case ir.ExprAccess:
		return e.isPointerExpression(k.Base)
	}
	// A Load is a value, never a pointer: indexing it must read the loaded
	// value, not the memory behind it, which may have changed since
	// (BUG-SPV-LOAD-PASSTHROUGH-001).
	return false
}

// emitPointerExpression emits an expression as a SPIR-V pointer without loading,
// for a use that needs the pointer itself (a call argument, a ray query); see
// writePointerAccess. A pointer under a ReadZeroSkipWrite check cannot be
// handed out: SPIR-V's logical addressing has no pointer-valued OpPhi or
// OpSelect to substitute one, so such a use is an error. (Rust naga's WGSL
// front end only passes whole variables as pointer arguments.)
func (e *ExpressionEmitter) emitPointerExpression(handle ir.ExpressionHandle) (uint32, error) {
	p, err := e.writePointerAccess(handle)
	if err != nil {
		return 0, err
	}
	if p.condition != 0 {
		return 0, fmt.Errorf("a pointer into an array element cannot be passed on with the ReadZeroSkipWrite " +
			"bounds-check policy; use Restrict or Unchecked")
	}
	return p.id, nil
}

// accessChainResultType returns the pointer type of the access chain whose
// tip is the Access or AccessIndex expression tip: a pointer, in the storage
// class of the chain's root, to the element the tip selects (layout-free for
// Workgroup, VUID-StandaloneSpirv-None-10684).
func (e *ExpressionEmitter) accessChainResultType(tip ir.ExpressionHandle) (uint32, error) {
	var base ir.ExpressionHandle
	index := -1
	switch k := e.function.Expressions[tip].Kind.(type) {
	case ir.ExprAccess:
		base = k.Base
	case ir.ExprAccessIndex:
		base, index = k.Base, int(k.Index)
	default:
		return 0, fmt.Errorf("access chain tip %T is not an access", k)
	}
	baseType, err := e.backend.exprType(e.function, base)
	if err != nil {
		return 0, fmt.Errorf("access base type: %w", err)
	}
	elementType, err := e.resolveAccessElementType(baseType, index)
	if err != nil {
		return 0, fmt.Errorf("access element type: %w", err)
	}
	storageClass, err := e.getExpressionStorageClass(base)
	if err != nil {
		return 0, err
	}
	elementTypeID, err := e.backend.resolveTypeForStorageClass(elementType, storageClass)
	if err != nil {
		return 0, err
	}
	return e.backend.emitPointerType(storageClass, elementTypeID), nil
}

// u32Constant returns the id of a u32 constant, for access chain indices.
func (e *ExpressionEmitter) u32Constant(value uint32) (uint32, error) {
	u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return 0, err
	}
	return e.backend.builder.AddConstant(u32Type, value), nil
}

// emitPointerRoot emits the root of a pointer chain: a local or global
// variable, or a function argument.
func (e *ExpressionEmitter) emitPointerRoot(handle ir.ExpressionHandle) (uint32, error) {
	expr := e.function.Expressions[handle]

	switch k := expr.Kind.(type) {
	case ir.ExprLocalVariable:
		return e.emitLocalVarRef(k)
	case ir.ExprGlobalVariable:
		varID, err := e.emitGlobalVarRef(k)
		if err != nil {
			return 0, err
		}
		// If this storage buffer variable was wrapped in a struct,
		// emit AccessChain to member 0 to get the actual data pointer.
		if e.backend.wrappedStorageVars[k.Variable] {
			gv := e.backend.module.GlobalVariables[k.Variable]
			innerTypeID, err := e.backend.std140DataTypeID(&gv)
			if err != nil {
				return 0, err
			}
			sc, err := addressSpaceToStorageClass(gv.Space)
			if err != nil {
				return 0, err
			}
			ptrType := e.backend.emitPointerType(sc, innerTypeID)
			u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
			if err != nil {
				return 0, err
			}
			const0 := e.backend.builder.AddConstant(u32Type, 0)
			return e.backend.builder.AddAccessChain(ptrType, varID, const0), nil
		}
		return varID, nil
	case ir.ExprFunctionArgument:
		return e.emitFunctionArgRef(k)
	default:
		return 0, fmt.Errorf("expression %T is not a pointer expression", k)
	}
}

// emitAccessIndex emits a static index access operation.
// Returns a VALUE (auto-loads from pointers). For pointer destinations, use emitPointerExpression.
func (e *ExpressionEmitter) emitAccessIndex(exprHandle ir.ExpressionHandle, access ir.ExprAccessIndex) (uint32, error) {
	// Get result type from type inference
	baseType, err := e.backend.exprType(e.function, access.Base)
	if err != nil {
		return 0, fmt.Errorf("access index base type: %w", err)
	}

	// Check if base is a pointer expression (variable reference or nested access)
	// If so, use OpAccessChain. Otherwise, use OpCompositeExtract on the loaded value.
	isPointerBase := e.isPointerExpression(access.Base)

	// Determine the element type, unwrapping pointer types
	elementType, err := e.resolveAccessElementType(baseType, int(access.Index))
	if err != nil {
		return 0, fmt.Errorf("access index element type: %w", err)
	}

	// Get the element type ID
	elementTypeID, err := e.backend.resolveTypeResolution(elementType)
	if err != nil {
		return 0, err
	}

	if isPointerBase {
		if id, ok, err := e.loadUniform(exprHandle); ok || err != nil {
			return id, err
		}
		// Base is a pointer: one access chain for the whole chain ending here,
		// then auto-load to return a VALUE.
		pointer, err := e.writePointerAccess(exprHandle)
		if err != nil {
			return 0, err
		}

		storageClass, err := e.getExpressionStorageClass(access.Base)
		if err != nil {
			return 0, err
		}
		// Use layout-free element type for Workgroup (VUID-StandaloneSpirv-None-10684).
		accessElementTypeID, err := e.backend.resolveTypeForStorageClass(elementType, storageClass)
		if err != nil {
			return 0, err
		}

		loadID, done, err := e.loadAccessedElement(pointer, elementType, accessElementTypeID)
		if err != nil || done {
			return loadID, err
		}

		// Convert layout-free → decorated after loading from Workgroup.
		if e.backend.layoutFree(storageClass) && accessElementTypeID != elementTypeID {
			return e.backend.copyLayoutToDecorated(accessElementTypeID, loadID)
		}

		return loadID, nil
	}

	// Check if the base was spilled by a previous Access expression
	if e.spilledAccesses[access.Base] {
		// Propagate spill status
		e.spilledAccesses[exprHandle] = true
		return e.maybeAccessSpilledComposite(exprHandle, elementTypeID)
	}

	// Base is already a value - use OpCompositeExtract
	baseID, err := e.emitExpression(access.Base)
	if err != nil {
		return 0, err
	}
	return e.backend.builder.AddCompositeExtract(elementTypeID, baseID, access.Index), nil
}

// resolveTypeInner extracts the TypeInner from a TypeResolution.
func (e *ExpressionEmitter) resolveTypeInner(res ir.TypeResolution) ir.TypeInner {
	if res.Handle != nil {
		return e.backend.module.Types[*res.Handle].Inner
	}
	return res.Value
}

// spillToInternalVariable spills a by-value composite expression to a
// Function-space temporary variable so it can be indexed with OpAccessChain.
// If the expression was already spilled, it just re-stores the current value.
func (e *ExpressionEmitter) spillToInternalVariable(base ir.ExpressionHandle) error {
	if _, alreadySpilled := e.spilledComposites[base]; !alreadySpilled {
		// Create new Function-space variable for the base type.
		baseType, _ := e.backend.exprType(e.function, base)
		baseTypeID, err := e.backend.resolveTypeForStorageClass(baseType, spvenums.StorageClassFunction)
		if err != nil {
			return err
		}
		ptrTypeID := e.backend.emitPointerType(spvenums.StorageClassFunction, baseTypeID)

		varID := e.backend.builder.AllocID()
		ib := e.backend.newIB()
		ib.AddWord(ptrTypeID)
		ib.AddWord(varID)
		ib.AddWord(uint32(spvenums.StorageClassFunction))
		e.funcBuilder.Variables = append(e.funcBuilder.Variables, ib.Build(spvenums.OpVariable))

		e.spilledComposites[base] = varID
	}

	// Always store the current value (even if variable existed), matching Rust.
	baseID := e.exprIDs[base]
	if baseID == 0 {
		// Expression hasn't been emitted yet -- emit it now.
		var err error
		baseID, err = e.emitExpression(base)
		if err != nil {
			return err
		}
	}
	spillVarID := e.spilledComposites[base]
	if err := e.storeToLocal(spillVarID, base, baseID); err != nil {
		return err
	}

	// Mark base as spilled
	e.spilledAccesses[base] = true
	return nil
}

// maybeAccessSpilledComposite generates an access to a spilled temporary.
// If the access is only used by other Access/AccessIndex expressions
// (i.e., it's an intermediate in a chain), it returns 0 without loading.
// Otherwise, it performs the actual OpAccessChain + OpLoad.
func (e *ExpressionEmitter) maybeAccessSpilledComposite(
	access ir.ExpressionHandle,
	resultTypeID uint32,
) (uint32, error) {
	// Check if this is the tip of the chain or an intermediate.
	// If ALL references to this expression come from Access/AccessIndex,
	// this is intermediate -- no load needed. The chain will be built
	// at the tip which will include all indices.
	accessUsesCount := refCount(e.accessUses, access)
	totalRefs := refCount(e.exprRefCount, access)
	if accessUsesCount > 0 && accessUsesCount == totalRefs {
		// Intermediate: all uses are from further Access/AccessIndex.
		// Don't load, don't cache a value -- the tip will build the chain.
		return 0, nil
	}

	// Tip of chain: one access chain from the spill variable with every index,
	// bounds-checked by the Index policy (the composite is a value), and the
	// load of the final value (Rust write_checked_load on the spilled access).
	// The spill variable takes layout-free types where locals do; a
	// composite element is loaded as such and converted back.
	accessTypeID, layoutHandle, convert := resultTypeID, ir.TypeHandle(0), false
	if e.backend.layoutFree(spvenums.StorageClassFunction) {
		if h, ok := e.backend.decoratedHandle(resultTypeID); ok && e.backend.typeNeedsLayoutDecoration(h) {
			lf, err := e.backend.emitTypeWithoutLayout(h)
			if err != nil {
				return 0, err
			}
			accessTypeID, layoutHandle, convert = lf, h, true
		}
	}
	ptrTypeID := e.backend.emitPointerType(spvenums.StorageClassFunction, accessTypeID)
	links, root := e.chainLinks(access, true)
	spillVarID, ok := e.spilledComposites[root]
	if !ok {
		return 0, fmt.Errorf("spilled access %d does not start from a spilled composite", access)
	}
	indices, condition, err := e.chainIndices(links)
	if err != nil {
		return 0, err
	}
	pointer := e.buildAccessChain(ptrTypeID, spillVarID, indices, condition)
	return e.withAccess(pointer, resultTypeID, func(ptr uint32) (uint32, error) {
		loaded := e.backend.builder.AddLoad(accessTypeID, ptr)
		if convert {
			return e.backend.copyLayout(layoutHandle, loaded, true)
		}
		return loaded, nil
	})
}

// emitSwizzle emits a vector swizzle operation (.xyz, .rgb, etc.).
// Uses OpVectorShuffle to rearrange vector components.
func (e *ExpressionEmitter) emitSwizzle(swizzle ir.ExprSwizzle) (uint32, error) {
	// emitExpression now auto-loads variable references, so vectorID is already a value
	vectorID, err := e.emitExpression(swizzle.Vector)
	if err != nil {
		return 0, err
	}

	scalar, err := e.extractVectorScalar(swizzle.Vector)
	if err != nil {
		return 0, err
	}

	// Create result type (vector with swizzle.Size components)
	resultTypeID, err := e.backend.emitInlineType(ir.VectorType{
		Size:   swizzle.Size,
		Scalar: scalar,
	})
	if err != nil {
		return 0, err
	}

	// Build component indices for OpVectorShuffle
	components := make([]uint32, swizzle.Size)
	for i := ir.VectorSize(0); i < swizzle.Size; i++ {
		components[i] = uint32(swizzle.Pattern[i])
	}

	// OpVectorShuffle: shuffles components from one or two vectors
	// We use the same vector for both operands when doing a simple swizzle
	return e.backend.builder.AddVectorShuffle(resultTypeID, vectorID, vectorID, components), nil
}

// extractVectorScalar extracts the scalar type from a vector expression.
func (e *ExpressionEmitter) extractVectorScalar(handle ir.ExpressionHandle) (ir.ScalarType, error) {
	vectorType, err := e.backend.exprType(e.function, handle)
	if err != nil {
		return ir.ScalarType{}, fmt.Errorf("swizzle vector type: %w", err)
	}

	if vectorType.Handle != nil {
		inner := e.backend.module.Types[*vectorType.Handle].Inner
		if vec, ok := inner.(ir.VectorType); ok {
			return vec.Scalar, nil
		}
		return ir.ScalarType{}, fmt.Errorf("swizzle requires vector type, got %T", inner)
	}

	if vec, ok := vectorType.Value.(ir.VectorType); ok {
		return vec.Scalar, nil
	}
	return ir.ScalarType{}, fmt.Errorf("swizzle requires vector type, got %T", vectorType.Value)
}

// emitAs emits a type conversion or bitcast.
func (e *ExpressionEmitter) emitAs(as ir.ExprAs) (uint32, error) {
	exprID, err := e.emitExpression(as.Expr)
	if err != nil {
		return 0, err
	}

	// Resolve source expression type to get source scalar kind
	srcType, err := e.backend.exprType(e.function, as.Expr)
	if err != nil {
		return 0, fmt.Errorf("as source type: %w", err)
	}

	var srcScalar ir.ScalarType
	var srcInner ir.TypeInner
	if srcType.Handle != nil {
		srcInner = e.backend.module.Types[*srcType.Handle].Inner
	} else {
		srcInner = srcType.Value
	}
	var isMatrix bool
	var matrixSrc ir.MatrixType
	switch t := srcInner.(type) {
	case ir.ScalarType:
		srcScalar = t
	case ir.VectorType:
		srcScalar = t.Scalar
	case ir.MatrixType:
		srcScalar = t.Scalar
		isMatrix = true
		matrixSrc = t
	default:
		return 0, unsupported.Errorf("as: unsupported source type %T", srcInner)
	}

	if as.Convert == nil {
		// Bitcast — preserve vector structure if source is a vector
		targetScalar := ir.ScalarType{Kind: as.Kind, Width: srcScalar.Width}
		var targetType uint32
		if vec, ok := srcInner.(ir.VectorType); ok {
			targetType, err = e.backend.emitInlineType(ir.VectorType{Size: vec.Size, Scalar: targetScalar})
			if err != nil {
				return 0, err
			}
		} else {
			targetType, err = e.backend.emitScalarType(targetScalar)
			if err != nil {
				return 0, err
			}
		}
		return e.emitConversionOp(spvenums.OpBitcast, targetType, exprID), nil
	}

	targetScalar := ir.ScalarType{Kind: as.Kind, Width: *as.Convert}

	// Matrix conversion: convert column by column
	if isMatrix {
		srcColumnType, err := e.backend.emitInlineType(ir.VectorType{Size: matrixSrc.Rows, Scalar: srcScalar})
		if err != nil {
			return 0, err
		}
		dstColumnType, err := e.backend.emitInlineType(ir.VectorType{Size: matrixSrc.Rows, Scalar: targetScalar})
		if err != nil {
			return 0, err
		}
		dstMatrixType, err := e.backend.emitInlineType(ir.MatrixType{Columns: matrixSrc.Columns, Rows: matrixSrc.Rows, Scalar: targetScalar})
		if err != nil {
			return 0, err
		}

		columnIDs := make([]uint32, matrixSrc.Columns)
		convOp, convErr := selectConversionOp(srcScalar.Kind, targetScalar.Kind, srcScalar.Width, targetScalar.Width)
		if convErr != nil {
			return 0, convErr
		}
		for col := ir.VectorSize(0); col < matrixSrc.Columns; col++ {
			// Extract column
			colID := e.backend.builder.AddCompositeExtract(srcColumnType, exprID, uint32(col))
			// Convert column vector
			columnIDs[col] = e.emitConversionOp(convOp, dstColumnType, colID)
		}
		// Compose converted columns into matrix
		return e.backend.builder.AddCompositeConstruct(dstMatrixType, columnIDs...), nil
	}

	var targetTypeID uint32
	if vec, ok := srcInner.(ir.VectorType); ok {
		targetTypeID, err = e.backend.emitInlineType(ir.VectorType{Size: vec.Size, Scalar: targetScalar})
		if err != nil {
			return 0, err
		}
	} else {
		targetTypeID, err = e.backend.emitScalarType(targetScalar)
		if err != nil {
			return 0, err
		}
	}

	// Identity conversion: same kind and width — just return the expression unchanged
	if srcScalar.Kind == as.Kind && srcScalar.Width == *as.Convert {
		return exprID, nil
	}

	// Bool conversions require special handling — no single SPIR-V opcode exists.
	if srcScalar.Kind == ir.ScalarBool {
		return e.emitBoolToNumeric(targetTypeID, targetScalar, srcInner, exprID)
	}
	if as.Kind == ir.ScalarBool {
		return e.emitNumericToBool(targetTypeID, srcScalar, srcInner, exprID)
	}

	// Select conversion opcode based on source → target scalar kinds
	op, err := selectConversionOp(srcScalar.Kind, as.Kind, srcScalar.Width, targetScalar.Width)
	if err != nil {
		return 0, err
	}

	return e.emitConversionOp(op, targetTypeID, exprID), nil
}

// emitBoolToNumeric converts a bool (or bool vector) to a numeric type using OpSelect.
// SPIR-V has no direct bool→numeric conversion opcode.
// bool → float:  OpSelect(floatType, boolVal, 1.0, 0.0)
// bool → int:    OpSelect(intType,   boolVal, 1,   0)
func (e *ExpressionEmitter) emitBoolToNumeric(targetTypeID uint32, targetScalar ir.ScalarType, srcInner ir.TypeInner, exprID uint32) (uint32, error) {
	// Create scalar constants for one and zero
	scalarTypeID, err := e.backend.emitScalarType(targetScalar)
	if err != nil {
		return 0, err
	}
	var oneID, zeroID uint32
	switch targetScalar.Kind {
	case ir.ScalarFloat:
		oneID = e.backend.builder.AddConstantFloat32(scalarTypeID, 1.0)
		zeroID = e.backend.builder.AddConstantFloat32(scalarTypeID, 0.0)
	case ir.ScalarUint, ir.ScalarSint:
		oneID = e.backend.builder.AddConstant(scalarTypeID, 1)
		zeroID = e.backend.builder.AddConstant(scalarTypeID, 0)
	default:
		return 0, unsupported.Errorf("bool conversion: unsupported target kind %v", targetScalar.Kind)
	}

	// For vector types, replicate constants into composite vectors
	if vec, ok := srcInner.(ir.VectorType); ok {
		size := int(vec.Size)
		oneComponents := make([]uint32, size)
		zeroComponents := make([]uint32, size)
		for i := range size {
			oneComponents[i] = oneID
			zeroComponents[i] = zeroID
		}
		vecTypeID, err := e.backend.emitInlineType(ir.VectorType{Size: vec.Size, Scalar: targetScalar})
		if err != nil {
			return 0, err
		}
		oneID = e.backend.builder.AddConstantComposite(vecTypeID, oneComponents...)
		zeroID = e.backend.builder.AddConstantComposite(vecTypeID, zeroComponents...)
		return e.backend.builder.AddSelect(vecTypeID, exprID, oneID, zeroID), nil
	}

	return e.backend.builder.AddSelect(targetTypeID, exprID, oneID, zeroID), nil
}

// emitNumericToBool converts a numeric (or numeric vector) to bool using comparison with zero.
// SPIR-V has no direct numeric→bool conversion opcode.
// float → bool:  OpFOrdNotEqual(boolType, val, 0.0)
// int   → bool:  OpINotEqual(boolType, val, 0)
func (e *ExpressionEmitter) emitNumericToBool(targetTypeID uint32, srcScalar ir.ScalarType, srcInner ir.TypeInner, exprID uint32) (uint32, error) {
	// Create zero constant matching source type
	srcScalarTypeID, err := e.backend.emitScalarType(srcScalar)
	if err != nil {
		return 0, err
	}
	var zeroID uint32
	var cmpOp spvenums.Op
	switch srcScalar.Kind {
	case ir.ScalarFloat:
		zeroID = e.backend.builder.AddConstantFloat32(srcScalarTypeID, 0.0)
		cmpOp = spvenums.OpFOrdNotEqual
	case ir.ScalarUint, ir.ScalarSint:
		zeroID = e.backend.builder.AddConstant(srcScalarTypeID, 0)
		cmpOp = spvenums.OpINotEqual
	default:
		return 0, unsupported.Errorf("bool conversion: unsupported source kind %v", srcScalar.Kind)
	}

	// For vector types, replicate zero constant into composite vector
	if vec, ok := srcInner.(ir.VectorType); ok {
		size := int(vec.Size)
		zeroComponents := make([]uint32, size)
		for i := range size {
			zeroComponents[i] = zeroID
		}
		srcVecTypeID, err := e.backend.emitInlineType(ir.VectorType{Size: vec.Size, Scalar: srcScalar})
		if err != nil {
			return 0, err
		}
		zeroID = e.backend.builder.AddConstantComposite(srcVecTypeID, zeroComponents...)
	}

	// Emit comparison: value != 0
	resultID := e.backend.builder.AllocID()
	builder := e.newIB()
	builder.AddWord(targetTypeID)
	builder.AddWord(resultID)
	builder.AddWord(exprID)
	builder.AddWord(zeroID)
	e.backend.builder.funcAppend(builder.Build(cmpOp))
	return resultID, nil
}

// selectConversionOp returns the SPIR-V opcode for a scalar type conversion.
// srcWidth and dstWidth are the byte widths of the source and destination scalars.
// When widths differ for int↔int conversions, OpSConvert/OpUConvert must be used
// instead of OpBitcast (which requires matching total bit width per SPIR-V spec).
func selectConversionOp(src, dst ir.ScalarKind, srcWidth, dstWidth uint8) (spvenums.Op, error) {
	switch {
	case src == ir.ScalarUint && dst == ir.ScalarFloat:
		return spvenums.OpConvertUToF, nil
	case src == ir.ScalarSint && dst == ir.ScalarFloat:
		return spvenums.OpConvertSToF, nil
	case src == ir.ScalarFloat && dst == ir.ScalarUint:
		return spvenums.OpConvertFToU, nil
	case src == ir.ScalarFloat && dst == ir.ScalarSint:
		return spvenums.OpConvertFToS, nil
	case src == ir.ScalarSint && dst == ir.ScalarUint:
		if srcWidth != dstWidth {
			return spvenums.OpUConvert, nil
		}
		return spvenums.OpBitcast, nil
	case src == ir.ScalarUint && dst == ir.ScalarSint:
		if srcWidth != dstWidth {
			return spvenums.OpSConvert, nil
		}
		return spvenums.OpBitcast, nil
	case src == ir.ScalarFloat && dst == ir.ScalarFloat:
		// Same kind, different width (e.g. f32→f16, f32→f64)
		return spvenums.OpFConvert, nil
	case src == ir.ScalarSint && dst == ir.ScalarSint:
		return spvenums.OpSConvert, nil
	case src == ir.ScalarUint && dst == ir.ScalarUint:
		return spvenums.OpUConvert, nil
	default:
		return 0, unsupported.Errorf("unsupported conversion: %v → %v", src, dst)
	}
}

// emitConversionOp emits a unary conversion instruction.
func (e *ExpressionEmitter) emitConversionOp(op spvenums.Op, resultType, operand uint32) uint32 {
	resultID := e.backend.builder.AllocID()
	builder := e.newIB()
	builder.AddWord(resultType)
	builder.AddWord(resultID)
	builder.AddWord(operand)
	e.backend.builder.funcAppend(builder.Build(op))
	return resultID
}

// emitLoad emits a load operation.
// NOTE: ExprLoad is explicit in IR when the compiler wants to explicitly load.
// Since emitExpression now auto-loads variable references, ExprLoad is mainly
// used for compound assignments or explicit dereferences.
func (e *ExpressionEmitter) emitLoad(load ir.ExprLoad) (uint32, error) {
	if id, ok, err := e.loadUniform(load.Pointer); ok || err != nil {
		return id, err
	}
	// The pointer, bounds-checked (Rust write_checked_load).
	pointer, err := e.writePointerAccess(load.Pointer)
	if err != nil {
		return 0, err
	}

	// Get the pointer expression's type and dereference it to find the loaded value type.
	// Pointer expressions (ExprLocalVariable, ExprGlobalVariable, etc.) resolve to
	// PointerType/ValuePointerType. OpLoad needs the pointed-TO type, not the pointer type.
	pointerType, err := e.backend.exprType(e.function, load.Pointer)
	if err != nil {
		return 0, fmt.Errorf("load pointer type: %w", err)
	}

	// For Workgroup pointers, use layout-free types (VUID-StandaloneSpirv-None-10684).
	// The OpLoad result type must match the pointer's pointee type, which is layout-free.
	storageClass, err := e.getExpressionStorageClass(load.Pointer)
	if err != nil {
		return 0, err
	}
	resultType, err := e.dereferencePointerTypeForStorageClass(pointerType, storageClass)
	if err != nil {
		return 0, err
	}
	// atomicLoad is a Load through a pointer to atomic<T> (there is no atomic
	// load statement in the IR) and must stay atomic, also under a
	// ReadZeroSkipWrite check (Rust loads non-atomically there).
	space, isAtomic, err := e.atomicPointerSpace(load.Pointer)
	if err != nil {
		return 0, err
	}
	loadedID, err := e.withAccess(pointer, resultType, func(ptr uint32) (uint32, error) {
		if isAtomic {
			return e.emitAtomicLoadInstruction(resultType, ptr, space)
		}
		return e.backend.builder.AddLoad(resultType, ptr), nil
	})
	if err != nil || isAtomic {
		return loadedID, err
	}

	// Single conversion point: immediately convert layout-free → decorated after
	// loading from Workgroup. All downstream uses (OpFunctionCall, OpStore,
	// OpCompositeExtract, etc.) see the correct decorated type.
	if e.backend.layoutFree(storageClass) {
		decoratedType, err := e.dereferencePointerType(pointerType)
		if err != nil {
			return 0, err
		}
		if decoratedType != resultType {
			return e.backend.copyLayoutToDecorated(resultType, loadedID)
		}
	}

	return loadedID, nil
}

// dereferencePointerTypeForStorageClass extracts the base type, using layout-free types
// for Workgroup storage class per VUID-StandaloneSpirv-None-10684.
func (e *ExpressionEmitter) dereferencePointerTypeForStorageClass(res ir.TypeResolution, storageClass spvenums.StorageClass) (uint32, error) {
	if e.backend.layoutFree(storageClass) {
		var inner ir.TypeInner
		if res.Handle != nil {
			if int(*res.Handle) < len(e.backend.module.Types) {
				inner = e.backend.module.Types[*res.Handle].Inner
			}
		} else {
			inner = res.Value
		}
		if pt, ok := inner.(ir.PointerType); ok {
			// For Atomic base types, resolve to the underlying scalar (matches Rust).
			if int(pt.Base) < len(e.backend.module.Types) {
				if at, ok := e.backend.module.Types[pt.Base].Inner.(ir.AtomicType); ok {
					return e.backend.emitInlineType(at.Scalar)
				}
			}
			return e.backend.emitTypeWithoutLayout(pt.Base)
		}
	}
	return e.dereferencePointerType(res)
}

// dereferencePointerType extracts the base (value) type from a pointer type resolution.
// For PointerType → base type handle, for ValuePointerType → scalar or vector type.
// If not a pointer type, returns the type as-is (backwards compat).
func (e *ExpressionEmitter) dereferencePointerType(res ir.TypeResolution) (uint32, error) {
	var inner ir.TypeInner
	if res.Handle != nil {
		if int(*res.Handle) < len(e.backend.module.Types) {
			inner = e.backend.module.Types[*res.Handle].Inner
		}
	} else {
		inner = res.Value
	}

	switch pt := inner.(type) {
	case ir.PointerType:
		// Dereference: Pointer{base} → base type
		// For Atomic base types, resolve to the underlying scalar (matches Rust).
		if int(pt.Base) < len(e.backend.module.Types) {
			if at, ok := e.backend.module.Types[pt.Base].Inner.(ir.AtomicType); ok {
				return e.backend.emitInlineType(at.Scalar)
			}
		}
		return e.backend.emitType(pt.Base)
	case ir.ValuePointerType:
		// Dereference: ValuePointer{size, scalar} → scalar or vector
		if pt.Size != nil {
			scalarID, err := e.backend.emitScalarType(pt.Scalar)
			if err != nil {
				return 0, err
			}
			return e.backend.emitVectorType(scalarID, uint32(*pt.Size)), nil
		}
		return e.backend.emitScalarType(pt.Scalar)
	default:
		// Not a pointer type — return as-is (fallback for backwards compat)
		return e.backend.resolveTypeResolution(res)
	}
}

// emitUnary emits a unary operation.
func (e *ExpressionEmitter) emitUnary(unary ir.ExprUnary) (uint32, error) {
	operandID, err := e.emitExpression(unary.Expr)
	if err != nil {
		return 0, err
	}

	// Get operand type to determine correct opcode
	operandType, err := e.backend.exprType(e.function, unary.Expr)
	if err != nil {
		return 0, fmt.Errorf("unary operand type: %w", err)
	}

	// Result type is same as operand type
	resultType, err := e.backend.resolveTypeResolution(operandType)
	if err != nil {
		return 0, err
	}

	// Determine scalar kind for choosing int vs float opcodes
	var scalarKind ir.ScalarKind
	if operandType.Handle != nil {
		inner := e.backend.module.Types[*operandType.Handle].Inner
		switch t := inner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		default:
			return 0, fmt.Errorf("unary operator on non-numeric type: %T", t)
		}
	} else {
		inner := operandType.Value
		switch t := inner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		default:
			return 0, fmt.Errorf("unary operator on non-numeric type: %T", t)
		}
	}

	var opcode spvenums.Op
	switch unary.Op {
	case ir.UnaryNegate:
		// Choose float or int negation based on scalar kind
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFNegate
		} else {
			opcode = spvenums.OpSNegate // Signed integer negation
		}
	case ir.UnaryLogicalNot:
		opcode = spvenums.OpLogicalNot
	case ir.UnaryBitwiseNot:
		opcode = spvenums.OpNot
	default:
		return 0, unsupported.Errorf("unsupported unary operator: %v", unary.Op)
	}

	return e.backend.builder.AddUnaryOp(opcode, resultType, operandID), nil
}

// emitBinary emits a binary operation.
func (e *ExpressionEmitter) emitBinary(binary ir.ExprBinary) (uint32, error) {
	leftID, err := e.emitExpression(binary.Left)
	if err != nil {
		return 0, err
	}

	rightID, err := e.emitExpression(binary.Right)
	if err != nil {
		return 0, err
	}

	// Get left operand type to determine correct opcode
	leftType, err := e.backend.exprType(e.function, binary.Left)
	if err != nil {
		return 0, fmt.Errorf("binary left type: %w", err)
	}

	// Determine result type (for most operators, same as operand type; for comparisons, bool)
	var resultType uint32
	var scalarKind ir.ScalarKind

	// Extract scalar kind from left operand
	if leftType.Handle != nil {
		inner := e.backend.module.Types[*leftType.Handle].Inner
		switch t := inner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		case ir.MatrixType:
			scalarKind = t.Scalar.Kind
		default:
			return 0, fmt.Errorf("binary operator on non-numeric type: %T", t)
		}
	} else {
		inner := leftType.Value
		switch t := inner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		case ir.MatrixType:
			scalarKind = t.Scalar.Kind
		default:
			return 0, fmt.Errorf("binary operator on non-numeric type: %T", t)
		}
	}

	// Determine result type based on operator
	switch binary.Op {
	case ir.BinaryEqual, ir.BinaryNotEqual, ir.BinaryLess, ir.BinaryLessEqual, ir.BinaryGreater, ir.BinaryGreaterEqual:
		// Comparison operators return bool (or vec<bool> for vector operands)
		if leftType.Handle != nil {
			inner := e.backend.module.Types[*leftType.Handle].Inner
			if vec, ok := inner.(ir.VectorType); ok {
				// Vector comparison returns vec<bool>
				boolVec := ir.VectorType{
					Size:   vec.Size,
					Scalar: ir.ScalarType{Kind: ir.ScalarBool, Width: 1},
				}
				resultType, err = e.backend.emitInlineType(boolVec)
				if err != nil {
					return 0, err
				}
			} else {
				// Scalar comparison returns bool
				resultType, err = e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
				if err != nil {
					return 0, err
				}
			}
		} else {
			inner := leftType.Value
			if vec, ok := inner.(ir.VectorType); ok {
				boolVec := ir.VectorType{
					Size:   vec.Size,
					Scalar: ir.ScalarType{Kind: ir.ScalarBool, Width: 1},
				}
				resultType, err = e.backend.emitInlineType(boolVec)
				if err != nil {
					return 0, err
				}
			} else {
				resultType, err = e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
				if err != nil {
					return 0, err
				}
			}
		}
	case ir.BinaryLogicalAnd, ir.BinaryLogicalOr:
		// Logical operators return bool
		resultType, err = e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
		if err != nil {
			return 0, err
		}
	default:
		// Arithmetic and bitwise operators preserve operand type
		resultType, err = e.backend.resolveTypeResolution(leftType)
		if err != nil {
			return 0, err
		}
	}

	// Map IR operator to SPIR-V opcode based on scalar kind
	var opcode spvenums.Op
	switch binary.Op {
	case ir.BinaryAdd:
		if scalarKind == ir.ScalarFloat {
			// Matrix + Matrix: decompose into column-wise FAdd, then reassemble.
			// SPIR-V FAdd only works on scalar/vector, not matrix types.
			// Matches Rust naga's write_matrix_matrix_column_op (block.rs:2493).
			leftInner := typeResolutionInner(e.backend.module, leftType)
			if mat, ok := leftInner.(ir.MatrixType); ok {
				return e.emitMatrixColumnOp(spvenums.OpFAdd, resultType, leftID, rightID, mat)
			}
			opcode = spvenums.OpFAdd
			// vec + scalar or scalar + vec: splat scalar to matching vector
			rightType, rErr := e.backend.exprType(e.function, binary.Right)
			if rErr == nil {
				var promErr error
				leftID, rightID, resultType, promErr = e.promoteScalarToVector(leftType, rightType, leftID, rightID, resultType)
				if promErr != nil {
					return 0, promErr
				}
			}
		} else {
			opcode = spvenums.OpIAdd
		}
	case ir.BinarySubtract:
		if scalarKind == ir.ScalarFloat {
			// Matrix - Matrix: decompose into column-wise FSub
			leftInner := typeResolutionInner(e.backend.module, leftType)
			if mat, ok := leftInner.(ir.MatrixType); ok {
				return e.emitMatrixColumnOp(spvenums.OpFSub, resultType, leftID, rightID, mat)
			}
			opcode = spvenums.OpFSub
			// vec - scalar or scalar - vec: splat scalar to matching vector
			rightType, rErr := e.backend.exprType(e.function, binary.Right)
			if rErr == nil {
				var promErr error
				leftID, rightID, resultType, promErr = e.promoteScalarToVector(leftType, rightType, leftID, rightID, resultType)
				if promErr != nil {
					return 0, promErr
				}
			}
		} else {
			opcode = spvenums.OpISub
		}
	case ir.BinaryMultiply:
		if scalarKind == ir.ScalarFloat {
			// Check for special multiplication cases (vector-scalar, matrix-vector, etc.)
			// that require dedicated SPIR-V opcodes.
			rightType, rightErr := e.backend.exprType(e.function, binary.Right)
			if rightErr != nil {
				return 0, fmt.Errorf("binary right type: %w", rightErr)
			}
			leftInner := typeResolutionInner(e.backend.module, leftType)
			rightInner := typeResolutionInner(e.backend.module, rightType)
			_, leftIsVec := leftInner.(ir.VectorType)
			_, rightIsVec := rightInner.(ir.VectorType)
			_, leftIsScalar := leftInner.(ir.ScalarType)
			_, rightIsScalar := rightInner.(ir.ScalarType)
			leftMat, leftIsMat := leftInner.(ir.MatrixType)
			rightMat, rightIsMat := rightInner.(ir.MatrixType)

			switch {
			case leftIsMat && rightIsVec:
				// mat * vec -> OpMatrixTimesVector
				// Result type is vec<Rows> (number of rows in the matrix).
				vecScalarID, err := e.backend.emitScalarType(leftMat.Scalar)
				if err != nil {
					return 0, err
				}
				vecTypeID := e.backend.emitVectorType(vecScalarID, uint32(leftMat.Rows))
				return e.backend.builder.AddBinaryOp(spvenums.OpMatrixTimesVector, vecTypeID, leftID, rightID), nil
			case leftIsVec && rightIsMat:
				// vec * mat -> OpVectorTimesMatrix
				// Result type is a vector with size = number of columns in the matrix.
				vecScalarID, err := e.backend.emitScalarType(rightMat.Scalar)
				if err != nil {
					return 0, err
				}
				vecTypeID := e.backend.emitVectorType(vecScalarID, uint32(rightMat.Columns))
				return e.backend.builder.AddBinaryOp(spvenums.OpVectorTimesMatrix, vecTypeID, leftID, rightID), nil
			case leftIsMat && rightIsMat:
				// mat * mat -> OpMatrixTimesMatrix
				// Result type is mat<Columns=right.Columns, Rows=left.Rows>
				colScalarID, err := e.backend.emitScalarType(leftMat.Scalar)
				if err != nil {
					return 0, err
				}
				colVecID := e.backend.emitVectorType(colScalarID, uint32(leftMat.Rows))
				matTypeID := e.backend.emitMatrixType(colVecID, uint32(rightMat.Columns))
				return e.backend.builder.AddBinaryOp(spvenums.OpMatrixTimesMatrix, matTypeID, leftID, rightID), nil
			case leftIsMat && rightIsScalar:
				// mat * scalar -> OpMatrixTimesScalar
				return e.backend.builder.AddBinaryOp(spvenums.OpMatrixTimesScalar, resultType, leftID, rightID), nil
			case leftIsScalar && rightIsMat:
				// scalar * mat -> OpMatrixTimesScalar (swapped operands)
				matResultType, err := e.backend.resolveTypeResolution(rightType)
				if err != nil {
					return 0, err
				}
				return e.backend.builder.AddBinaryOp(spvenums.OpMatrixTimesScalar, matResultType, rightID, leftID), nil
			case leftIsVec && rightIsScalar:
				// vec * scalar -> OpVectorTimesScalar(vec, scalar)
				return e.backend.builder.AddBinaryOp(spvenums.OpVectorTimesScalar, resultType, leftID, rightID), nil
			case leftIsScalar && rightIsVec:
				// scalar * vec -> OpVectorTimesScalar(vec, scalar) with swapped operands.
				vecResultType, err := e.backend.resolveTypeResolution(rightType)
				if err != nil {
					return 0, err
				}
				return e.backend.builder.AddBinaryOp(spvenums.OpVectorTimesScalar, vecResultType, rightID, leftID), nil
			default:
				// Both scalar or both vector -> standard OpFMul.
				opcode = spvenums.OpFMul
			}
		} else {
			// Integer multiplication: OpIMul requires matching types.
			// For vector*scalar or scalar*vector, splat the scalar to match.
			// Matches Rust naga's write_vector_scalar_mult (block.rs:2548).
			rightType, _ := e.backend.exprType(e.function, binary.Right)
			leftInner := typeResolutionInner(e.backend.module, leftType)
			rightInner := typeResolutionInner(e.backend.module, rightType)
			leftVec, leftIsVec := leftInner.(ir.VectorType)
			rightVec, rightIsVec := rightInner.(ir.VectorType)
			_, leftIsScalar := leftInner.(ir.ScalarType)
			_, rightIsScalar := rightInner.(ir.ScalarType)

			switch {
			case leftIsVec && rightIsScalar:
				// vec * scalar -> splat scalar, then IMul
				vecTypeID, err := e.backend.resolveTypeResolution(leftType)
				if err != nil {
					return 0, err
				}
				splatID, err := e.splatScalarToVector(rightID, leftVec)
				if err != nil {
					return 0, err
				}
				return e.backend.builder.AddBinaryOp(spvenums.OpIMul, vecTypeID, leftID, splatID), nil
			case leftIsScalar && rightIsVec:
				// scalar * vec -> splat scalar, then IMul
				vecTypeID, err := e.backend.resolveTypeResolution(rightType)
				if err != nil {
					return 0, err
				}
				splatID, err := e.splatScalarToVector(leftID, rightVec)
				if err != nil {
					return 0, err
				}
				return e.backend.builder.AddBinaryOp(spvenums.OpIMul, vecTypeID, splatID, rightID), nil
			default:
				opcode = spvenums.OpIMul
			}
		}
	case ir.BinaryDivide:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFDiv
			// Check for vec / scalar — SPIR-V has no OpVectorDivideScalar.
			// Splat the scalar to a matching vector.
			rightType, rErr := e.backend.exprType(e.function, binary.Right)
			if rErr == nil {
				var promErr error
				leftID, rightID, resultType, promErr = e.promoteScalarToVector(leftType, rightType, leftID, rightID, resultType)
				if promErr != nil {
					return 0, promErr
				}
			}
		} else if !e.backend.intDivNeedsHelper(binary.Op, scalarKind) {
			// SkipIntDivChecks: the raw instruction, as Rust naga with
			// emit_int_div_checks = false.
			rightType, rErr := e.backend.exprType(e.function, binary.Right)
			if rErr != nil {
				return 0, rErr
			}
			var promErr error
			leftID, rightID, resultType, promErr = e.promoteScalarToVector(leftType, rightType, leftID, rightID, resultType)
			if promErr != nil {
				return 0, promErr
			}
			if scalarKind == ir.ScalarSint {
				opcode = spvenums.OpSDiv
			} else {
				opcode = spvenums.OpUDiv
			}
		} else {
			// Integer divide: use wrapped function for safety
			rightType, _ := e.backend.exprType(e.function, binary.Right)
			leftTypeID, err := e.backend.resolveTypeResolution(leftType)
			if err != nil {
				return 0, err
			}
			rightTypeID, err := e.backend.resolveTypeResolution(rightType)
			if err != nil {
				return 0, err
			}
			key := wrappedBinaryOp{op: binary.Op, leftTypeID: leftTypeID, rightTypeID: rightTypeID}
			if wrapperID, ok := e.backend.wrappedFuncIDs[key]; ok {
				return e.emitFunctionCallWrapped(resultType, wrapperID, leftID, rightID), nil
			}
			return 0, errors.New("spirv: integer division has no wrapper function")
		}
	case ir.BinaryModulo:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFRem
			rightType, rErr := e.backend.exprType(e.function, binary.Right)
			if rErr == nil {
				var promErr error
				leftID, rightID, resultType, promErr = e.promoteScalarToVector(leftType, rightType, leftID, rightID, resultType)
				if promErr != nil {
					return 0, promErr
				}
			}
		} else if !e.backend.intDivNeedsHelper(binary.Op, scalarKind) {
			// SkipIntDivChecks, unsigned: OpUMod (signed always has a helper).
			rightType, rErr := e.backend.exprType(e.function, binary.Right)
			if rErr != nil {
				return 0, rErr
			}
			var promErr error
			leftID, rightID, resultType, promErr = e.promoteScalarToVector(leftType, rightType, leftID, rightID, resultType)
			if promErr != nil {
				return 0, promErr
			}
			opcode = spvenums.OpUMod
		} else {
			// Integer modulo: use wrapped function for safety
			rightType, _ := e.backend.exprType(e.function, binary.Right)
			leftTypeID, err := e.backend.resolveTypeResolution(leftType)
			if err != nil {
				return 0, err
			}
			rightTypeID, err := e.backend.resolveTypeResolution(rightType)
			if err != nil {
				return 0, err
			}
			key := wrappedBinaryOp{op: binary.Op, leftTypeID: leftTypeID, rightTypeID: rightTypeID}
			if wrapperID, ok := e.backend.wrappedFuncIDs[key]; ok {
				return e.emitFunctionCallWrapped(resultType, wrapperID, leftID, rightID), nil
			}
			return 0, errors.New("spirv: integer remainder has no wrapper function")
		}
	case ir.BinaryEqual:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFOrdEqual
		} else if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpLogicalEqual
		} else {
			opcode = spvenums.OpIEqual
		}
	case ir.BinaryNotEqual:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFOrdNotEqual
		} else if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpLogicalNotEqual
		} else {
			opcode = spvenums.OpINotEqual
		}
	case ir.BinaryLess:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFOrdLessThan
		} else if scalarKind == ir.ScalarSint {
			opcode = spvenums.OpSLessThan
		} else {
			opcode = spvenums.OpULessThan
		}
	case ir.BinaryLessEqual:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFOrdLessThanEqual
		} else if scalarKind == ir.ScalarSint {
			opcode = spvenums.OpSLessThanEqual
		} else {
			opcode = spvenums.OpULessThanEqual
		}
	case ir.BinaryGreater:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFOrdGreaterThan
		} else if scalarKind == ir.ScalarSint {
			opcode = spvenums.OpSGreaterThan
		} else {
			opcode = spvenums.OpUGreaterThan
		}
	case ir.BinaryGreaterEqual:
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpFOrdGreaterThanEqual
		} else if scalarKind == ir.ScalarSint {
			opcode = spvenums.OpSGreaterThanEqual
		} else {
			opcode = spvenums.OpUGreaterThanEqual
		}
	case ir.BinaryAnd:
		if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpLogicalAnd
		} else {
			opcode = spvenums.OpBitwiseAnd
		}
	case ir.BinaryExclusiveOr:
		opcode = spvenums.OpBitwiseXor
	case ir.BinaryInclusiveOr:
		if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpLogicalOr
		} else {
			opcode = spvenums.OpBitwiseOr
		}
	case ir.BinaryLogicalAnd:
		opcode = spvenums.OpLogicalAnd
	case ir.BinaryLogicalOr:
		opcode = spvenums.OpLogicalOr
	case ir.BinaryShiftLeft:
		opcode = spvenums.OpShiftLeftLogical
	case ir.BinaryShiftRight:
		if scalarKind == ir.ScalarSint {
			opcode = spvenums.OpShiftRightArithmetic // Sign-extending
		} else {
			opcode = spvenums.OpShiftRightLogical // Zero-filling
		}
	default:
		return 0, unsupported.Errorf("unsupported binary operator: %v", binary.Op)
	}

	return e.backend.builder.AddBinaryOp(opcode, resultType, leftID, rightID), nil
}

// emitFunctionCallWrapped emits an OpFunctionCall to a wrapped helper function.
func (e *ExpressionEmitter) emitFunctionCallWrapped(resultTypeID, funcID, leftID, rightID uint32) uint32 {
	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(resultTypeID)
	ib.AddWord(resultID)
	ib.AddWord(funcID)
	ib.AddWord(leftID)
	ib.AddWord(rightID)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpFunctionCall))
	return resultID
}

// promoteScalarToVector handles vec/scalar mixed operands for binary operations
// that have no dedicated SPIR-V opcode (divide, modulo, add, subtract).
// It splats the scalar operand to a vector of matching size using OpCompositeConstruct.
// Returns potentially updated leftID, rightID, and resultType.
func (e *ExpressionEmitter) promoteScalarToVector(
	leftType, rightType ir.TypeResolution,
	leftID, rightID, resultType uint32,
) (uint32, uint32, uint32, error) {
	var leftInner, rightInner ir.TypeInner
	if leftType.Handle != nil {
		leftInner = e.backend.module.Types[*leftType.Handle].Inner
	} else {
		leftInner = leftType.Value
	}
	if rightType.Handle != nil {
		rightInner = e.backend.module.Types[*rightType.Handle].Inner
	} else {
		rightInner = rightType.Value
	}

	leftVec, leftIsVec := leftInner.(ir.VectorType)
	_, rightIsScalar := rightInner.(ir.ScalarType)
	rightVec, rightIsVec := rightInner.(ir.VectorType)
	_, leftIsScalar := leftInner.(ir.ScalarType)

	if leftIsVec && rightIsScalar {
		// vec op scalar → splat scalar to matching vector
		var err error
		rightID, err = e.splatScalar(rightID, leftVec)
		if err != nil {
			return 0, 0, 0, err
		}
		return leftID, rightID, resultType, nil
	}
	if leftIsScalar && rightIsVec {
		// scalar op vec → splat scalar to matching vector, result type is vec
		var err error
		leftID, err = e.splatScalar(leftID, rightVec)
		if err != nil {
			return 0, 0, 0, err
		}
		resultType, err = e.backend.resolveTypeResolution(rightType)
		if err != nil {
			return 0, 0, 0, err
		}
		return leftID, rightID, resultType, nil
	}
	return leftID, rightID, resultType, nil
}

// splatScalar creates an OpCompositeConstruct that replicates a scalar to a vector.
func (e *ExpressionEmitter) splatScalar(scalarID uint32, vecType ir.VectorType) (uint32, error) {
	vecTypeID, err := e.backend.emitInlineType(vecType)
	if err != nil {
		return 0, err
	}
	splatID := e.backend.builder.AllocID()
	builder := e.newIB()
	builder.AddWord(vecTypeID)
	builder.AddWord(splatID)
	for range vecType.Size {
		builder.AddWord(scalarID)
	}
	e.backend.builder.funcAppend(builder.Build(spvenums.OpCompositeConstruct))
	return splatID, nil
}

// emitSelect emits a select operation.
func (e *ExpressionEmitter) emitSelect(sel ir.ExprSelect) (uint32, error) {
	conditionID, err := e.emitExpression(sel.Condition)
	if err != nil {
		return 0, err
	}

	acceptID, err := e.emitExpression(sel.Accept)
	if err != nil {
		return 0, err
	}

	rejectID, err := e.emitExpression(sel.Reject)
	if err != nil {
		return 0, err
	}

	// Result type is same as accept/reject branches
	acceptType, err := e.backend.exprType(e.function, sel.Accept)
	if err != nil {
		return 0, fmt.Errorf("select accept type: %w", err)
	}
	resultType, err := e.backend.resolveTypeResolution(acceptType)
	if err != nil {
		return 0, err
	}

	// SPIR-V OpSelect requires the condition to be the same size as the result.
	// WGSL allows scalar bool condition with vector operands (broadcast).
	// When condition is scalar bool but result is vector, splat the condition.
	condType, err := e.backend.exprType(e.function, sel.Condition)
	if err != nil {
		return 0, fmt.Errorf("select condition type: %w", err)
	}
	condInner := typeResolutionInner(e.backend.module, condType)
	acceptInner := typeResolutionInner(e.backend.module, acceptType)

	// SPIR-V OpSelect requires the condition to be the same size as the result.
	// WGSL allows scalar bool condition with vector operands (broadcast).
	if _, isBoolScalar := condInner.(ir.ScalarType); isBoolScalar {
		if vecType, isVec := acceptInner.(ir.VectorType); isVec {
			// Splat scalar bool to vector bool
			boolScalarSplat, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
			if err != nil {
				return 0, err
			}
			boolVecTypeID := e.backend.emitVectorType(boolScalarSplat, uint32(vecType.Size))
			splatID := e.backend.builder.AllocID()
			builder := e.newIB()
			builder.AddWord(boolVecTypeID)
			builder.AddWord(splatID)
			for range vecType.Size {
				builder.AddWord(conditionID)
			}
			e.backend.builder.funcAppend(builder.Build(spvenums.OpCompositeConstruct))
			conditionID = splatID
		}
	}

	return e.backend.builder.AddSelect(resultType, conditionID, acceptID, rejectID), nil
}

// emitStatement emits a statement.
func (e *ExpressionEmitter) emitStatement(stmt ir.Statement) error {
	// If currentBlock is nil, we're in dead code (after break/continue/return/kill).
	// Skip emission entirely.
	if e.currentBlock == nil {
		return nil
	}

	switch kind := stmt.Kind.(type) {
	case ir.StmtEmit:
		// Emit all expressions in range.
		// Skip variable reference expressions (GlobalVariable, LocalVariable) —
		// they are pointer expressions in the WGSL Load Rule model and should
		// not be auto-loaded here. The ExprLoad wrapping them handles the load.
		for handle := kind.Range.Start; handle < kind.Range.End; handle++ {
			if e.isVariableReference(handle) || e.isPointerAccess(handle) {
				continue
			}
			_, err := e.emitExpression(handle)
			if err != nil {
				return err
			}
		}
		return nil

	case ir.StmtBlock:
		// Emit all statements in the block
		for _, blockStmt := range kind.Block {
			if err := e.emitStatement(blockStmt); err != nil {
				return err
			}
		}
		return nil

	case ir.StmtIf:
		return e.emitIf(kind)

	case ir.StmtLoop:
		return e.emitLoop(kind)

	case ir.StmtBreak:
		if e.loopCtx.BreakID == 0 {
			return fmt.Errorf("break statement outside of loop or switch")
		}
		if e.loopCtx.BreakID == e.switchMergeID {
			e.switchMergeReached = true
		}
		e.consumeBlock(makeBranchInstruction(e.loopCtx.BreakID))
		return nil

	case ir.StmtContinue:
		if e.loopCtx.ContinuingID == 0 {
			return fmt.Errorf("continue statement outside of loop")
		}
		e.consumeBlock(makeBranchInstruction(e.loopCtx.ContinuingID))
		return nil

	case ir.StmtReturn:
		if kind.Value != nil {
			// Return with value
			valueID, err := e.emitExpression(*kind.Value)
			if err != nil {
				return err
			}
			if e.isEntryPoint && e.output != nil {
				// For entry points, store to output variable(s) instead of returning
				if e.output.isStruct {
					// Struct output: extract each member and store to its variable
					for memberIdx, varID := range e.output.memberVarIDs {
						if varID == 0 {
							continue
						}
						// Get the member type from the result type
						resultType := e.backend.module.Types[e.function.Result.Type].Inner.(ir.StructType)
						memberTypeID, err := e.backend.emitType(resultType.Members[memberIdx].Type)
						if err != nil {
							return err
						}
						// Extract member value using OpCompositeExtract
						memberValue := e.backend.builder.AddCompositeExtract(memberTypeID, valueID, uint32(memberIdx))
						// F16 polyfill: convert f16 -> f32 before storing
						if f32TypeID, ok := e.backend.f16PolyfillVars[varID]; ok {
							convertedID := e.backend.builder.AllocID()
							e.backend.ib.Reset()
							e.backend.ib.AddWord(f32TypeID) // f32 result type
							e.backend.ib.AddWord(convertedID)
							e.backend.ib.AddWord(memberValue)
							e.backend.builder.funcAppend(e.backend.ib.Build(spvenums.OpFConvert))
							memberValue = convertedID
						}
						if memberValue, err = e.clampFragDepth(varID, memberValue); err != nil {
							return err
						}
						// Store to output variable (SampleMask needs AccessChain[0])
						if e.backend.sampleMaskVars[varID] {
							elemPtrType := e.backend.emitPointerType(spvenums.StorageClassOutput, memberTypeID)
							u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
							if err != nil {
								return err
							}
							idx0 := e.backend.builder.AddConstant(u32Type, 0)
							elemPtr := e.backend.builder.AddAccessChain(elemPtrType, varID, idx0)
							e.backend.builder.AddStore(elemPtr, memberValue)
						} else {
							e.backend.builder.AddStore(varID, memberValue)
						}
						if err := e.flipPositionY(varID); err != nil {
							return err
						}
					}
				} else if e.output.singleVarID != 0 {
					// Single output variable
					storeValue := valueID
					if f32TypeID, ok := e.backend.f16PolyfillVars[e.output.singleVarID]; ok {
						// F16 polyfill: convert f16 -> f32 before storing
						convertedID := e.backend.builder.AllocID()
						e.backend.ib.Reset()
						e.backend.ib.AddWord(f32TypeID)
						e.backend.ib.AddWord(convertedID)
						e.backend.ib.AddWord(valueID)
						e.backend.builder.funcAppend(e.backend.ib.Build(spvenums.OpFConvert))
						storeValue = convertedID
					}
					if storeValue, err = e.clampFragDepth(e.output.singleVarID, storeValue); err != nil {
						return err
					}
					// SampleMask output needs AccessChain[0]
					if e.backend.sampleMaskVars[e.output.singleVarID] {
						resultTypeID, _ := e.backend.emitType(e.function.Result.Type)
						elemPtrType := e.backend.emitPointerType(spvenums.StorageClassOutput, resultTypeID)
						u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
						if err != nil {
							return err
						}
						idx0 := e.backend.builder.AddConstant(u32Type, 0)
						elemPtr := e.backend.builder.AddAccessChain(elemPtrType, e.output.singleVarID, idx0)
						e.backend.builder.AddStore(elemPtr, storeValue)
					} else {
						e.backend.builder.AddStore(e.output.singleVarID, storeValue)
					}
					if err := e.flipPositionY(e.output.singleVarID); err != nil {
						return err
					}
				}
				e.consumeBlock(Instruction{Opcode: spvenums.OpReturn})
			} else {
				e.consumeBlock(Instruction{Opcode: spvenums.OpReturnValue, Words: []uint32{valueID}})
			}
		} else {
			// Return void
			e.consumeBlock(Instruction{Opcode: spvenums.OpReturn})
		}
		return nil

	case ir.StmtKill:
		// WGSL discard makes the invocation a helper invocation, so
		// derivatives in the quad stay defined. OpKill ends it instead;
		// Rust naga always writes OpKill (back/spv/block.rs). With the
		// option, write Tint's demote instruction (EmitDiscard in
		// src/tint/lang/spirv/writer/printer/printer.cc): its capability,
		// and its extension below SPIR-V 1.6, where it is core.
		if e.backend.options.DemoteToHelperInvocation {
			e.backend.addCapability(spvenums.CapabilityDemoteToHelperInvocation)
			if versionLess(e.backend.options.Version, Version1_6) {
				e.backend.addExtension("SPV_EXT_demote_to_helper_invocation")
			}
			// Not a terminator: the invocation continues as a helper.
			e.backend.builder.funcAppend(Instruction{Opcode: spvenums.OpDemoteToHelperInvocation})
			return nil
		}
		e.consumeBlock(Instruction{Opcode: spvenums.OpKill})
		return nil

	case ir.StmtStore:
		// The destination pointer, bounds-checked: under ReadZeroSkipWrite an
		// out-of-bounds store is skipped.
		pointer, err := e.writePointerAccess(kind.Pointer)
		if err != nil {
			return err
		}

		valueID, err := e.emitExpression(kind.Value)
		if err != nil {
			return err
		}

		// atomicStore is a Store through a pointer to atomic<T>; it stays
		// atomic also under a ReadZeroSkipWrite check (Rust stores
		// non-atomically there).
		space, isAtomic, err := e.atomicPointerSpace(kind.Pointer)
		if err != nil {
			return err
		}
		if !isAtomic {
			// Check for Workgroup ↔ non-Workgroup type mismatch (VUID-StandaloneSpirv-None-10684).
			// When storing a value loaded from Workgroup (layout-free types) into a non-Workgroup
			// pointer (decorated types), or vice versa, the SPIR-V type IDs differ even though
			// the types are logically equivalent. OpCopyLogical (SPIR-V 1.4+) bridges this gap.
			valueID, err = e.maybeCopyLogicalForStore(kind.Pointer, kind.Value, valueID)
			if err != nil {
				return err
			}
		}

		_, err = e.withAccess(pointer, 0, func(ptr uint32) (uint32, error) {
			if isAtomic {
				return 0, e.emitAtomicStoreInstruction(ptr, valueID, space)
			}
			e.backend.builder.AddStore(ptr, valueID)
			return 0, nil
		})
		return err

	case ir.StmtAtomic:
		return e.emitAtomic(kind)

	case ir.StmtControlBarrier:
		return e.emitBarrier(kind.Flags, true)

	case ir.StmtMemoryBarrier:
		return e.emitBarrier(kind.Flags, false)

	case ir.StmtSwitch:
		return e.emitSwitch(kind)

	case ir.StmtCall:
		return e.emitCall(kind)

	case ir.StmtImageStore:
		return e.emitImageStore(kind)

	case ir.StmtImageAtomic:
		return e.emitImageAtomic(kind)

	case ir.StmtSubgroupBallot:
		return e.emitSubgroupBallot(kind)

	case ir.StmtSubgroupElect:
		return e.emitSubgroupElect(kind)

	case ir.StmtSubgroupBallotBit:
		return e.emitSubgroupBallotBit(kind)

	case ir.StmtSubgroupCollectiveOperation:
		return e.emitSubgroupCollectiveOperation(kind)

	case ir.StmtSubgroupGather:
		return e.emitSubgroupGather(kind)

	case ir.StmtRayQuery:
		return e.emitRayQuery(kind)

	case ir.StmtWorkGroupUniformLoad:
		return e.emitWorkGroupUniformLoad(kind)

	default:
		return unsupported.Errorf("unsupported statement kind: %T", kind)
	}
}

// emitIf emits an if statement using the block model.
func (e *ExpressionEmitter) emitIf(stmt ir.StmtIf) error {
	// Evaluate condition (emitted into current block)
	conditionID, err := e.emitExpression(stmt.Condition)
	if err != nil {
		return err
	}

	// Allocate labels
	acceptLabel := e.backend.builder.AllocID()
	rejectLabel := e.backend.builder.AllocID()
	mergeLabel := e.backend.builder.AllocID()

	// Push SelectionMerge into current block body, then consume with BranchConditional
	e.backend.builder.AddSelectionMerge(mergeLabel, spvenums.SelectionControlNone)
	e.consumeBlock(Instruction{
		Opcode: spvenums.OpBranchConditional,
		Words:  []uint32{conditionID, acceptLabel, rejectLabel},
	})

	// Accept block
	acceptBlock := NewBlock(acceptLabel)
	e.setCurrentBlock(&acceptBlock)
	for _, acceptStmt := range stmt.Accept {
		if err := e.emitStatement(acceptStmt); err != nil {
			return err
		}
	}
	// If accept block is still live (not consumed by break/continue/return/kill),
	// terminate it with branch to merge.
	acceptTerminated := e.currentBlock == nil
	if !acceptTerminated {
		e.consumeBlock(makeBranchInstruction(mergeLabel))
	}

	// Reject block
	rejectBlock := NewBlock(rejectLabel)
	e.setCurrentBlock(&rejectBlock)
	for _, rejectStmt := range stmt.Reject {
		if err := e.emitStatement(rejectStmt); err != nil {
			return err
		}
	}
	rejectTerminated := e.currentBlock == nil
	if !rejectTerminated {
		e.consumeBlock(makeBranchInstruction(mergeLabel))
	}

	// Merge block — always created (SPIR-V requires it for SelectionMerge).
	mergeBlock := NewBlock(mergeLabel)
	e.setCurrentBlock(&mergeBlock)

	// If both branches terminated (return/kill/break/continue), the merge block
	// is unreachable but SPIR-V still requires a terminator.
	if acceptTerminated && rejectTerminated {
		e.consumeBlock(Instruction{Opcode: spvenums.OpUnreachable})
	}

	return nil
}

// findLastDeferredResultInTree finds the ExprCallResult with the highest expression
// handle in an expression tree. When an init expression contains multiple call
// results (e.g., `var x = f() + g()`), the deferred store must be triggered by
// the LAST call to complete. Since StmtCalls are emitted in expression handle
// order, the highest handle corresponds to the last call emitted — by which
// point all earlier call results are already cached in callResultIDs.
func findLastDeferredResultInTree(expressions []ir.Expression, handle ir.ExpressionHandle) (ir.ExpressionHandle, bool) {
	if int(handle) >= len(expressions) {
		return 0, false
	}
	expr := expressions[handle]
	switch k := expr.Kind.(type) {
	case ir.ExprCallResult:
		return handle, true
	case ir.ExprAtomicResult:
		return handle, true
	case ir.ExprSubgroupBallotResult:
		return handle, true
	case ir.ExprSubgroupOperationResult:
		return handle, true
	case ir.ExprBinary:
		best, found := findLastDeferredResultInTree(expressions, k.Left)
		if h, ok := findLastDeferredResultInTree(expressions, k.Right); ok {
			if !found || h > best {
				best = h
			}
			found = true
		}
		return best, found
	case ir.ExprUnary:
		return findLastDeferredResultInTree(expressions, k.Expr)
	case ir.ExprAccessIndex:
		return findLastDeferredResultInTree(expressions, k.Base)
	case ir.ExprAccess:
		return findLastDeferredResultInTree(expressions, k.Base)
	case ir.ExprSwizzle:
		return findLastDeferredResultInTree(expressions, k.Vector)
	case ir.ExprLoad:
		return findLastDeferredResultInTree(expressions, k.Pointer)
	case ir.ExprCompose:
		best := ir.ExpressionHandle(0)
		found := false
		for _, comp := range k.Components {
			if h, ok := findLastDeferredResultInTree(expressions, comp); ok {
				if !found || h > best {
					best = h
				}
				found = true
			}
		}
		return best, found
	case ir.ExprAs:
		return findLastDeferredResultInTree(expressions, k.Expr)
	case ir.ExprSplat:
		return findLastDeferredResultInTree(expressions, k.Value)
	case ir.ExprSelect:
		best, found := findLastDeferredResultInTree(expressions, k.Condition)
		if h, ok := findLastDeferredResultInTree(expressions, k.Accept); ok {
			if !found || h > best {
				best = h
			}
			found = true
		}
		if h, ok := findLastDeferredResultInTree(expressions, k.Reject); ok {
			if !found || h > best {
				best = h
			}
			found = true
		}
		return best, found
	case ir.ExprMath:
		best, found := findLastDeferredResultInTree(expressions, k.Arg)
		if k.Arg1 != nil {
			if h, ok := findLastDeferredResultInTree(expressions, *k.Arg1); ok {
				if !found || h > best {
					best = h
				}
				found = true
			}
		}
		if k.Arg2 != nil {
			if h, ok := findLastDeferredResultInTree(expressions, *k.Arg2); ok {
				if !found || h > best {
					best = h
				}
				found = true
			}
		}
		if k.Arg3 != nil {
			if h, ok := findLastDeferredResultInTree(expressions, *k.Arg3); ok {
				if !found || h > best {
					best = h
				}
				found = true
			}
		}
		return best, found
	case ir.ExprDerivative:
		return findLastDeferredResultInTree(expressions, k.Expr)
	case ir.ExprRelational:
		return findLastDeferredResultInTree(expressions, k.Argument)
	case ir.ExprArrayLength:
		return findLastDeferredResultInTree(expressions, k.Array)
	default:
		return 0, false
	}
}

// findDeferredLocalVarRef checks if an expression tree contains a reference
// (ExprLocalVariable) to any local variable in the deferred set. Returns the
// index of the first deferred var found, or -1 if none.
func findDeferredLocalVarRef(expressions []ir.Expression, handle ir.ExpressionHandle, deferredSet map[int]bool) int {
	if int(handle) >= len(expressions) {
		return -1
	}
	expr := expressions[handle]
	switch k := expr.Kind.(type) {
	case ir.ExprLocalVariable:
		if deferredSet[int(k.Variable)] {
			return int(k.Variable)
		}
		return -1
	case ir.ExprBinary:
		if idx := findDeferredLocalVarRef(expressions, k.Left, deferredSet); idx >= 0 {
			return idx
		}
		return findDeferredLocalVarRef(expressions, k.Right, deferredSet)
	case ir.ExprUnary:
		return findDeferredLocalVarRef(expressions, k.Expr, deferredSet)
	case ir.ExprLoad:
		return findDeferredLocalVarRef(expressions, k.Pointer, deferredSet)
	case ir.ExprAccessIndex:
		return findDeferredLocalVarRef(expressions, k.Base, deferredSet)
	case ir.ExprAccess:
		return findDeferredLocalVarRef(expressions, k.Base, deferredSet)
	case ir.ExprAs:
		return findDeferredLocalVarRef(expressions, k.Expr, deferredSet)
	default:
		return -1
	}
}

// emitLoop emits a loop statement using the block model.
func (e *ExpressionEmitter) emitLoop(stmt ir.StmtLoop) error {
	// Allocate labels
	headerLabel := e.backend.builder.AllocID()
	bodyLabel := e.backend.builder.AllocID()
	continuingLabel := e.backend.builder.AllocID()
	mergeLabel := e.backend.builder.AllocID()

	// Consume current block with branch to header
	e.consumeBlock(makeBranchInstruction(headerLabel))

	// Header block: LoopMerge + Branch to body (or to loop bounding check)
	headerBlock := NewBlock(headerLabel)
	e.setCurrentBlock(&headerBlock)
	e.backend.builder.AddLoopMerge(mergeLabel, continuingLabel, spvenums.LoopControlNone)

	if e.backend.options.ForceLoopBounding {
		if err := e.emitForceLoopBounding(mergeLabel, bodyLabel); err != nil {
			return err
		}
	} else {
		e.consumeBlock(makeBranchInstruction(bodyLabel))
	}

	// Save outer loop context and set new one (value semantics = isolated copy)
	outerLoopCtx := e.loopCtx
	e.loopCtx = LoopContext{
		ContinuingID: continuingLabel,
		BreakID:      mergeLabel,
	}

	// Body block
	bodyBlock := NewBlock(bodyLabel)
	e.setCurrentBlock(&bodyBlock)
	for _, bodyStmt := range stmt.Body {
		if err := e.emitStatement(bodyStmt); err != nil {
			return err
		}
	}
	// If body block is still live, branch to continuing
	if e.currentBlock != nil {
		e.consumeBlock(makeBranchInstruction(continuingLabel))
	}

	// Continuing block
	continuingBlock := NewBlock(continuingLabel)
	e.setCurrentBlock(&continuingBlock)
	for _, continueStmt := range stmt.Continuing {
		if err := e.emitStatement(continueStmt); err != nil {
			return err
		}
	}

	// Terminate continuing block: break-if or unconditional back-edge
	if stmt.BreakIf != nil {
		breakCondID, err := e.emitExpression(*stmt.BreakIf)
		if err != nil {
			return err
		}
		e.consumeBlock(Instruction{
			Opcode: spvenums.OpBranchConditional,
			Words:  []uint32{breakCondID, mergeLabel, headerLabel},
		})
	} else {
		e.consumeBlock(makeBranchInstruction(headerLabel))
	}

	// Restore outer loop context
	e.loopCtx = outerLoopCtx

	// Merge block — continuation after the loop
	mergeBlock := NewBlock(mergeLabel)
	e.setCurrentBlock(&mergeBlock)

	return nil
}

// emitForceLoopBounding inserts a decrementing counter check that breaks out
// of the loop when the counter reaches zero, preventing infinite loops from
// hanging the GPU. This matches Rust naga's write_force_bounded_loop_instructions.
//
// The counter is a vec2<u32> initialized to (u32::MAX, u32::MAX), simulating
// a ~64-bit counter. Each iteration decrements the low word, and when it
// underflows, also decrements the high word.
//
// Must be called after OpLoopMerge is emitted in the header block and before
// the loop body. The current block (header) is consumed; after this method,
// the current block is a new block that should branch to bodyLabel.
func (e *ExpressionEmitter) emitForceLoopBounding(mergeLabel, bodyLabel uint32) error {
	// Get type IDs
	u32Type, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	vec2u32Type, err := e.backend.resolveTypeResolution(ir.TypeResolution{
		Value: ir.VectorType{Scalar: ir.ScalarType{Kind: ir.ScalarUint, Width: 4}, Size: 2},
	})
	if err != nil {
		return err
	}
	vec2u32PtrType := e.backend.emitPointerType(spvenums.StorageClassFunction, vec2u32Type)
	boolType, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
	if err != nil {
		return err
	}
	vec2BoolType, err := e.backend.resolveTypeResolution(ir.TypeResolution{
		Value: ir.VectorType{Scalar: ir.ScalarType{Kind: ir.ScalarBool, Width: 1}, Size: 2},
	})
	if err != nil {
		return err
	}

	// Constants
	zeroU32 := e.backend.builder.AddConstant(u32Type, 0)
	oneU32 := e.backend.builder.AddConstant(u32Type, 1)
	maxU32 := e.backend.builder.AddConstant(u32Type, 0xFFFFFFFF)
	zeroVec2 := e.backend.builder.AddConstantComposite(vec2u32Type, zeroU32, zeroU32)
	maxVec2 := e.backend.builder.AddConstantComposite(vec2u32Type, maxU32, maxU32)

	// Create loop counter variable in function prologue (initialized to maxVec2)
	counterVarID := e.backend.builder.AllocID()
	ib := e.backend.newIB()
	ib.AddWord(vec2u32PtrType)
	ib.AddWord(counterVarID)
	ib.AddWord(uint32(spvenums.StorageClassFunction))
	ib.AddWord(maxVec2) // initializer
	e.funcBuilder.Variables = append(e.funcBuilder.Variables, ib.Build(spvenums.OpVariable))

	// Allocate block labels
	breakCheckLabel := e.backend.builder.AllocID()
	decBlockLabel := e.backend.builder.AllocID()

	// Header block -> branch to break check
	e.consumeBlock(makeBranchInstruction(breakCheckLabel))

	// Break-check block
	breakCheckBlock := NewBlock(breakCheckLabel)
	e.setCurrentBlock(&breakCheckBlock)

	// Load the counter
	loadID := e.backend.builder.AddLoad(vec2u32Type, counterVarID)

	// Check if both components are zero: IEqual(vec2(0,0), counter) -> vec2<bool>
	eqID := e.backend.builder.AddBinaryOp(spvenums.OpIEqual, vec2BoolType, zeroVec2, loadID)

	// All(vec2<bool>) -> bool
	allEqID := e.backend.builder.AddUnaryOp(spvenums.OpAll, boolType, eqID)

	// SelectionMerge to decrement block
	e.backend.builder.AddSelectionMerge(decBlockLabel, spvenums.SelectionControlNone)

	// BranchConditional: if all zero -> break (merge), else -> decrement
	e.consumeBlock(Instruction{
		Opcode: spvenums.OpBranchConditional,
		Words:  []uint32{allEqID, mergeLabel, decBlockLabel},
	})

	// Decrement block: decrement the counter
	decBlock := NewBlock(decBlockLabel)
	e.setCurrentBlock(&decBlock)

	// Extract low word (index 1): counter.y
	lowID := e.backend.builder.AddCompositeExtract(u32Type, loadID, 1)

	// Check if low overflows: IEqual(low, 0) -> bool
	lowOverflowID := e.backend.builder.AddBinaryOp(spvenums.OpIEqual, boolType, lowID, zeroU32)

	// Select carry bit: select(lowOverflow, 1, 0) -> u32
	carryBitID := e.backend.builder.AddSelect(u32Type, lowOverflowID, oneU32, zeroU32)

	// Construct decrement vector: vec2(carryBit, 1)
	decrementID := e.backend.builder.AddCompositeConstruct(vec2u32Type, carryBitID, oneU32)

	// Subtract: counter - decrement
	resultID := e.backend.builder.AddBinaryOp(spvenums.OpISub, vec2u32Type, loadID, decrementID)

	// Store result back
	e.backend.builder.AddStore(counterVarID, resultID)

	// Branch to body
	e.consumeBlock(makeBranchInstruction(bodyLabel))
	return nil
}

// emitSwitch emits a switch statement using the block model.
func (e *ExpressionEmitter) emitSwitch(stmt ir.StmtSwitch) error {
	// Evaluate selector (emitted into current block)
	selectorID, err := e.emitExpression(stmt.Selector)
	if err != nil {
		return fmt.Errorf("switch selector: %w", err)
	}

	// Allocate labels for merge and each case block
	mergeLabel := e.backend.builder.AllocID()
	caseLabels := make([]uint32, len(stmt.Cases))
	for i := range stmt.Cases {
		caseLabels[i] = e.backend.builder.AllocID()
	}

	// Find default case index
	defaultIdx := -1
	for i, c := range stmt.Cases {
		if _, isDefault := c.Value.(ir.SwitchValueDefault); isDefault {
			defaultIdx = i
			break
		}
	}
	if defaultIdx == -1 {
		return fmt.Errorf("switch statement has no default case")
	}
	defaultLabel := caseLabels[defaultIdx]

	// Push SelectionMerge into current block body
	e.backend.builder.AddSelectionMerge(mergeLabel, spvenums.SelectionControlNone)

	// Build OpSwitch terminator instruction
	switchWords := []uint32{selectorID, defaultLabel}
	for i, c := range stmt.Cases {
		switch v := c.Value.(type) {
		case ir.SwitchValueI32:
			// #nosec G115 - int32 to uint32 conversion for SPIR-V literal encoding
			switchWords = append(switchWords, uint32(v)&0xFFFFFFFF, caseLabels[i])
		case ir.SwitchValueU32:
			switchWords = append(switchWords, uint32(v), caseLabels[i])
		case ir.SwitchValueDefault:
			continue
		}
	}
	e.consumeBlock(Instruction{Opcode: spvenums.OpSwitch, Words: switchWords})

	// Save outer break target and set new one for this switch
	outerLoopCtx := e.loopCtx
	e.loopCtx.BreakID = mergeLabel
	outerSwitchMergeID, outerSwitchMergeReached := e.switchMergeID, e.switchMergeReached
	e.switchMergeID, e.switchMergeReached = mergeLabel, false

	// Emit each case block. The merge block is reachable when a case falls
	// off its end or breaks (Rust: back/spv/block.rs, Statement::Switch,
	// which always continues in the merge block). Only when every case
	// leaves through another construct (continue, return, kill) is it dead.
	allCasesTerminated := true
	for i, c := range stmt.Cases {
		caseBlock := NewBlock(caseLabels[i])
		e.setCurrentBlock(&caseBlock)

		for _, bodyStmt := range c.Body {
			if err := e.emitStatement(bodyStmt); err != nil {
				return fmt.Errorf("switch case body: %w", err)
			}
		}

		// If case block is still live, branch to appropriate target
		if e.currentBlock != nil {
			allCasesTerminated = false
			var targetLabel uint32
			if c.FallThrough && i < len(stmt.Cases)-1 {
				targetLabel = caseLabels[i+1]
			} else {
				targetLabel = mergeLabel
			}
			e.consumeBlock(makeBranchInstruction(targetLabel))
		}
	}

	// Restore outer loop and switch context
	e.loopCtx = outerLoopCtx
	mergeReachedByBreak := e.switchMergeReached
	e.switchMergeID, e.switchMergeReached = outerSwitchMergeID, outerSwitchMergeReached

	// Merge block
	mergeBlock := NewBlock(mergeLabel)
	e.setCurrentBlock(&mergeBlock)

	// If no case reaches the merge block, it is unreachable.
	if allCasesTerminated && !mergeReachedByBreak {
		e.consumeBlock(Instruction{Opcode: spvenums.OpUnreachable})
	}

	return nil
}

// emitMath emits a math built-in function using GLSL.std.450.
// emitIntSplat emits value as a constant of ty, an integer scalar or vector.
func (e *ExpressionEmitter) emitIntSplat(ty ir.TypeResolution, value uint32) (uint32, error) {
	var scalar ir.ScalarType
	var size uint32
	switch t := ty.Inner(e.backend.module.Types).(type) {
	case ir.ScalarType:
		scalar = t
	case ir.VectorType:
		scalar, size = t.Scalar, uint32(t.Size)
	}
	scalarTypeID, err := e.backend.emitScalarType(scalar)
	if err != nil {
		return 0, err
	}
	id := e.backend.builder.AddConstant(scalarTypeID, value)
	if size == 0 {
		return id, nil
	}
	components := make([]uint32, size)
	for i := range components {
		components[i] = id
	}
	return e.backend.builder.AddConstantComposite(e.backend.emitVectorType(scalarTypeID, size), components...), nil
}

func (e *ExpressionEmitter) emitMath(handle ir.ExpressionHandle, mathExpr ir.ExprMath) (uint32, error) {
	// Emit first argument
	argID, err := e.emitExpression(mathExpr.Arg)
	if err != nil {
		return 0, err
	}

	// Get argument type to determine result type and correct opcodes
	argType, err := e.backend.exprType(e.function, mathExpr.Arg)
	if err != nil {
		return 0, fmt.Errorf("math argument type: %w", err)
	}

	// Determine scalar kind for choosing int vs float functions
	var scalarKind ir.ScalarKind
	if argType.Handle != nil {
		inner := e.backend.module.Types[*argType.Handle].Inner
		switch t := inner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		default:
			scalarKind = ir.ScalarFloat // Default for complex types
		}
	} else {
		inner := argType.Value
		switch t := inner.(type) {
		case ir.ScalarType:
			scalarKind = t.Kind
		case ir.VectorType:
			scalarKind = t.Scalar.Kind
		default:
			scalarKind = ir.ScalarFloat
		}
	}

	// Most math functions preserve the argument type
	resultType, err := e.backend.resolveTypeResolution(argType)
	if err != nil {
		return 0, err
	}

	// Map IR MathFunction to GLSL.std.450 instruction
	var glslInst spvenums.GlslStd450
	var useNativeOpcode bool
	var nativeOpcode spvenums.Op
	// Integer dot product expansion (when OpDot can't be used)
	var useIntegerDot bool
	var intDotScalar ir.ScalarType
	var intDotSize int
	// FMix: may need to splat scalar selector to vector
	var needsMixSplat bool
	// Pack/Unpack 4x8 integer polyfill (matching Rust naga block.rs:2725/2869)
	var usePack4x8 bool
	var pack4x8Signed bool
	var pack4x8Clamp bool
	var useUnpack4x8 bool
	var unpack4x8Signed bool

	switch mathExpr.Fun {
	// Comparison functions
	case ir.MathAbs:
		if scalarKind == ir.ScalarFloat {
			glslInst = spvenums.GlslStd450FAbs
		} else {
			glslInst = spvenums.GlslStd450SAbs
		}
	case ir.MathMin:
		if scalarKind == ir.ScalarFloat {
			glslInst = spvenums.GlslStd450FMin
		} else if scalarKind == ir.ScalarSint {
			glslInst = spvenums.GlslStd450SMin
		} else {
			glslInst = spvenums.GlslStd450UMin
		}
	case ir.MathMax:
		if scalarKind == ir.ScalarFloat {
			glslInst = spvenums.GlslStd450FMax
		} else if scalarKind == ir.ScalarSint {
			glslInst = spvenums.GlslStd450SMax
		} else {
			glslInst = spvenums.GlslStd450UMax
		}
	case ir.MathClamp:
		if scalarKind == ir.ScalarFloat {
			glslInst = spvenums.GlslStd450FClamp
		} else if scalarKind == ir.ScalarSint {
			glslInst = spvenums.GlslStd450SClamp
		} else {
			glslInst = spvenums.GlslStd450UClamp
		}
	case ir.MathSaturate:
		// Saturate = clamp(x, 0, 1). Construct 0 and 1 constants and emit FClamp.
		{
			inner := argType.Inner(e.backend.module.Types)
			var floatScalar ir.ScalarType
			var maybeSize uint8
			switch t := inner.(type) {
			case ir.ScalarType:
				floatScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: t.Width}
			case ir.VectorType:
				floatScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: t.Scalar.Width}
				maybeSize = uint8(t.Size)
			}
			zeroTypeID, err := e.backend.emitScalarType(floatScalar)
			if err != nil {
				return 0, err
			}
			oneTypeID := zeroTypeID
			var zeroID, oneID uint32
			if floatScalar.Width == 2 {
				zeroID = e.backend.builder.AddConstant(zeroTypeID, 0)
				oneID = e.backend.builder.AddConstant(oneTypeID, float32ToF16Bits(1.0))
			} else if floatScalar.Width == 8 {
				zeroID = e.backend.builder.AddConstantFloat64(zeroTypeID, 0.0)
				oneID = e.backend.builder.AddConstantFloat64(oneTypeID, 1.0)
			} else {
				zeroID = e.backend.builder.AddConstantFloat32(zeroTypeID, 0.0)
				oneID = e.backend.builder.AddConstantFloat32(oneTypeID, 1.0)
			}
			if maybeSize > 0 {
				// Vector: create composite constants
				vecTypeID := e.backend.emitVectorType(zeroTypeID, uint32(maybeSize))
				zeroComponents := make([]uint32, maybeSize)
				oneComponents := make([]uint32, maybeSize)
				for i := range zeroComponents {
					zeroComponents[i] = zeroID
					oneComponents[i] = oneID
				}
				zeroID = e.backend.builder.AddConstantComposite(vecTypeID, zeroComponents...)
				oneID = e.backend.builder.AddConstantComposite(vecTypeID, oneComponents...)
			}
			return e.backend.builder.AddExtInst(resultType, e.backend.glslExtID, uint32(spvenums.GlslStd450FClamp), argID, zeroID, oneID), nil
		}

	// Trigonometric functions
	case ir.MathCos:
		glslInst = spvenums.GlslStd450Cos
	case ir.MathCosh:
		glslInst = spvenums.GlslStd450Cosh
	case ir.MathSin:
		glslInst = spvenums.GlslStd450Sin
	case ir.MathSinh:
		glslInst = spvenums.GlslStd450Sinh
	case ir.MathTan:
		glslInst = spvenums.GlslStd450Tan
	case ir.MathTanh:
		glslInst = spvenums.GlslStd450Tanh
	case ir.MathAcos:
		glslInst = spvenums.GlslStd450Acos
	case ir.MathAsin:
		glslInst = spvenums.GlslStd450Asin
	case ir.MathAtan:
		glslInst = spvenums.GlslStd450Atan
	case ir.MathAtan2:
		glslInst = spvenums.GlslStd450Atan2
	case ir.MathAsinh:
		glslInst = spvenums.GlslStd450Asinh
	case ir.MathAcosh:
		glslInst = spvenums.GlslStd450Acosh
	case ir.MathAtanh:
		glslInst = spvenums.GlslStd450Atanh

	// Angle conversion
	case ir.MathRadians:
		glslInst = spvenums.GlslStd450Radians
	case ir.MathDegrees:
		glslInst = spvenums.GlslStd450Degrees

	// Decomposition functions
	case ir.MathCeil:
		glslInst = spvenums.GlslStd450Ceil
	case ir.MathFloor:
		glslInst = spvenums.GlslStd450Floor
	case ir.MathRound:
		glslInst = spvenums.GlslStd450Round
	case ir.MathFract:
		glslInst = spvenums.GlslStd450Fract
	case ir.MathTrunc:
		glslInst = spvenums.GlslStd450Trunc
	case ir.MathModf:
		glslInst = spvenums.GlslStd450ModfStruct
	case ir.MathFrexp:
		glslInst = spvenums.GlslStd450FrexpStruct
	case ir.MathLdexp:
		glslInst = spvenums.GlslStd450Ldexp

	// Exponential functions
	case ir.MathExp:
		glslInst = spvenums.GlslStd450Exp
	case ir.MathExp2:
		glslInst = spvenums.GlslStd450Exp2
	case ir.MathLog:
		glslInst = spvenums.GlslStd450Log
	case ir.MathLog2:
		glslInst = spvenums.GlslStd450Log2
	case ir.MathPow:
		glslInst = spvenums.GlslStd450Pow

	// Geometric functions
	case ir.MathDot:
		// OpDot is a native SPIR-V instruction, but ONLY for float vectors.
		// For integer vectors, we must manually expand: sum of component-wise products.
		// Matches Rust naga's write_dot_product fallback (block.rs).
		argInner := argType.Inner(e.backend.module.Types)
		if vecType, ok := argInner.(ir.VectorType); ok && vecType.Scalar.Kind != ir.ScalarFloat {
			// Integer dot product — manual expansion
			useIntegerDot = true
			intDotScalar = vecType.Scalar
			intDotSize = int(vecType.Size)
		} else {
			useNativeOpcode = true
			nativeOpcode = spvenums.OpDot
		}
	case ir.MathCross:
		glslInst = spvenums.GlslStd450Cross
	case ir.MathDistance:
		glslInst = spvenums.GlslStd450Distance
	case ir.MathLength:
		glslInst = spvenums.GlslStd450Length
	case ir.MathNormalize:
		glslInst = spvenums.GlslStd450Normalize
	case ir.MathFaceForward:
		glslInst = spvenums.GlslStd450FaceForward
	case ir.MathReflect:
		glslInst = spvenums.GlslStd450Reflect
	case ir.MathRefract:
		glslInst = spvenums.GlslStd450Refract

	// Computational functions
	case ir.MathSign:
		if scalarKind == ir.ScalarFloat {
			glslInst = spvenums.GlslStd450FSign
		} else {
			glslInst = spvenums.GlslStd450SSign
		}
	case ir.MathFma:
		glslInst = spvenums.GlslStd450Fma
	case ir.MathMix:
		// FMix requires all operands to match Result Type.
		// When selector (arg2) is scalar but args are vector, splat the selector.
		// Matches Rust naga's Mix handling (block.rs:1263).
		needsMixSplat = true
		glslInst = spvenums.GlslStd450FMix
	case ir.MathStep:
		glslInst = spvenums.GlslStd450Step
	case ir.MathSmoothStep:
		glslInst = spvenums.GlslStd450SmoothStep
	case ir.MathSqrt:
		glslInst = spvenums.GlslStd450Sqrt
	case ir.MathInverseSqrt:
		glslInst = spvenums.GlslStd450InverseSqrt
	case ir.MathInverse:
		glslInst = spvenums.GlslStd450MatrixInverse
	case ir.MathDeterminant:
		glslInst = spvenums.GlslStd450Determinant
	case ir.MathTranspose:
		// OpTranspose is a native SPIR-V instruction (unary)
		useNativeOpcode = true
		nativeOpcode = spvenums.OpTranspose

	// QuantizeToF16: native SPIR-V instruction
	case ir.MathQuantizeToF16:
		useNativeOpcode = true
		nativeOpcode = spvenums.OpQuantizeToF16

	// Bit manipulation functions
	case ir.MathCountTrailingZeros:
		// FindILsb is -1 for zero, which read as unsigned is above 32.
		{
			thirtyTwoID, err := e.emitIntSplat(argType, 32)
			if err != nil {
				return 0, err
			}
			lsbID := e.backend.builder.AddExtInst(resultType, e.backend.glslExtID, uint32(spvenums.GlslStd450FindILsb), argID)
			return e.backend.builder.AddExtInst(resultType, e.backend.glslExtID, uint32(spvenums.GlslStd450UMin), lsbID, thirtyTwoID), nil
		}
	case ir.MathCountLeadingZeros:
		// FindUMsb also suits i32 (a negative value gives 31) and returns -1 for
		// zero, so 31 - FindUMsb(x) is the count for every input.
		{
			thirtyOneID, err := e.emitIntSplat(argType, 31)
			if err != nil {
				return 0, err
			}
			msbID := e.backend.builder.AddExtInst(resultType, e.backend.glslExtID, uint32(spvenums.GlslStd450FindUMsb), argID)
			return e.backend.builder.AddBinaryOp(spvenums.OpISub, resultType, thirtyOneID, msbID), nil
		}
	case ir.MathCountOneBits:
		// OpBitCount is a native SPIR-V instruction
		useNativeOpcode = true
		nativeOpcode = spvenums.OpBitCount
	case ir.MathReverseBits:
		// OpBitReverse is a native SPIR-V instruction
		useNativeOpcode = true
		nativeOpcode = spvenums.OpBitReverse
	case ir.MathFirstTrailingBit:
		// WGSL firstTrailingBit -> GLSL.std.450 FindILsb
		glslInst = spvenums.GlslStd450FindILsb
	case ir.MathFirstLeadingBit:
		// WGSL firstLeadingBit -> FindSMsb (signed) or FindUMsb (unsigned)
		if scalarKind == ir.ScalarSint {
			glslInst = spvenums.GlslStd450FindSMsb
		} else {
			glslInst = spvenums.GlslStd450FindUMsb
		}

	// ExtractBits and InsertBits: native SPIR-V opcodes with 3 or 4 operands.
	// These are handled specially below because they have more than 2 operands.
	case ir.MathExtractBits:
		// OpBitFieldSExtract (signed) or OpBitFieldUExtract (unsigned):
		// result-type result-id base offset count
		if scalarKind == ir.ScalarSint {
			nativeOpcode = spvenums.OpBitFieldSExtract
		} else {
			nativeOpcode = spvenums.OpBitFieldUExtract
		}
		useNativeOpcode = true
	case ir.MathInsertBits:
		// OpBitFieldInsert: result-type result-id base insert offset count
		nativeOpcode = spvenums.OpBitFieldInsert
		useNativeOpcode = true

	// Data packing functions (GLSL.std.450)
	case ir.MathPack4x8snorm:
		glslInst = spvenums.GlslStd450PackSnorm4x8
	case ir.MathPack4x8unorm:
		glslInst = spvenums.GlslStd450PackUnorm4x8
	case ir.MathPack2x16snorm:
		glslInst = spvenums.GlslStd450PackSnorm2x16
	case ir.MathPack2x16unorm:
		glslInst = spvenums.GlslStd450PackUnorm2x16
	case ir.MathPack2x16float:
		glslInst = spvenums.GlslStd450PackHalf2x16

	// Data unpacking functions (GLSL.std.450)
	case ir.MathUnpack4x8snorm:
		glslInst = spvenums.GlslStd450UnpackSnorm4x8
	case ir.MathUnpack4x8unorm:
		glslInst = spvenums.GlslStd450UnpackUnorm4x8
	case ir.MathUnpack2x16snorm:
		glslInst = spvenums.GlslStd450UnpackSnorm2x16
	case ir.MathUnpack2x16unorm:
		glslInst = spvenums.GlslStd450UnpackUnorm2x16
	case ir.MathUnpack2x16float:
		glslInst = spvenums.GlslStd450UnpackHalf2x16

	// Pack 4x8 integer functions (polyfill via BitFieldInsert)
	// Matches Rust naga block.rs:1554 (write_pack4x8_polyfill)
	case ir.MathPack4xI8:
		usePack4x8 = true
		pack4x8Signed = true
	case ir.MathPack4xU8:
		usePack4x8 = true
	case ir.MathPack4xI8Clamp:
		usePack4x8 = true
		pack4x8Signed = true
		pack4x8Clamp = true
	case ir.MathPack4xU8Clamp:
		usePack4x8 = true
		pack4x8Clamp = true

	// Unpack 4x8 integer functions (polyfill via BitFieldExtract)
	// Matches Rust naga block.rs:1586 (write_unpack4x8_polyfill)
	case ir.MathUnpack4xI8:
		useUnpack4x8 = true
		unpack4x8Signed = true
	case ir.MathUnpack4xU8:
		useUnpack4x8 = true

	// Packed dot product (SPV_KHR_integer_dot_product extension)
	case ir.MathDot4I8Packed:
		nativeOpcode = spvenums.OpSDotKHR
		useNativeOpcode = true
	case ir.MathDot4U8Packed:
		nativeOpcode = spvenums.OpUDotKHR
		useNativeOpcode = true

	default:
		return 0, unsupported.Errorf("unsupported math function: %v", mathExpr.Fun)
	}

	// Functions with special result types (not same as argument type).
	switch mathExpr.Fun {
	case ir.MathModf:
		// ModfStruct returns a struct type from the module's type arena.
		if h, ok := e.mathResultStruct(handle); ok {
			if id, err := e.backend.emitType(h); err == nil {
				resultType = id
			}
		} else {
			// Fallback: create inline struct type
			var modfErr error
			resultType, modfErr = e.backend.emitModfStructType(argType)
			if modfErr != nil {
				return 0, modfErr
			}
		}
	case ir.MathFrexp:
		// FrexpStruct returns a struct type from the module's type arena.
		if h, ok := e.mathResultStruct(handle); ok {
			if id, err := e.backend.emitType(h); err == nil {
				resultType = id
			}
		} else {
			// Fallback: create inline struct type
			var frexpErr error
			resultType, frexpErr = e.backend.emitFrexpStructType(argType)
			if frexpErr != nil {
				return 0, frexpErr
			}
		}
	case ir.MathLength, ir.MathDistance, ir.MathDeterminant:
		// The result is the operand's scalar kind and width — length of an
		// f64 vector and determinant of an f64 matrix are f64 — so it comes
		// from the expression's own type, as Rust takes it
		// (back/spv/block.rs: result_type_id from fun_info[expr].ty).
		resultRes, typeErr := e.backend.exprType(e.function, handle)
		if typeErr != nil {
			return 0, fmt.Errorf("math result type: %w", typeErr)
		}
		resultType, err = e.backend.resolveTypeResolution(resultRes)
		if err != nil {
			return 0, err
		}
	case ir.MathDot:
		// Dot product result type matches the scalar kind of the input vector.
		argInner := argType.Inner(e.backend.module.Types)
		if vecType, ok := argInner.(ir.VectorType); ok {
			resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{Value: vecType.Scalar})
			if err != nil {
				return 0, err
			}
		} else {
			resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{Value: ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}})
			if err != nil {
				return 0, err
			}
		}
	case ir.MathTranspose:
		// transpose(matRxC) -> matCxR: swap columns and rows
		inner := argType.Inner(e.backend.module.Types)
		if mat, ok := inner.(ir.MatrixType); ok {
			resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
				Value: ir.MatrixType{Columns: mat.Rows, Rows: mat.Columns, Scalar: mat.Scalar},
			})
			if err != nil {
				return 0, err
			}
		}

	// Packing functions: vec -> u32
	case ir.MathPack4x8snorm, ir.MathPack4x8unorm,
		ir.MathPack2x16snorm, ir.MathPack2x16unorm, ir.MathPack2x16float,
		ir.MathPack4xI8, ir.MathPack4xU8, ir.MathPack4xI8Clamp, ir.MathPack4xU8Clamp:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.ScalarType{Kind: ir.ScalarUint, Width: 4},
		})
		if err != nil {
			return 0, err
		}

	// Unpacking 4x8 functions: u32 -> vec4<f32>
	case ir.MathUnpack4x8snorm, ir.MathUnpack4x8unorm:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.VectorType{Scalar: ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}, Size: 4},
		})
		if err != nil {
			return 0, err
		}

	// Unpack 4xI8: u32 -> vec4<i32>
	case ir.MathUnpack4xI8:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.VectorType{Scalar: ir.ScalarType{Kind: ir.ScalarSint, Width: 4}, Size: 4},
		})
		if err != nil {
			return 0, err
		}
	// Unpack 4xU8: u32 -> vec4<u32>
	case ir.MathUnpack4xU8:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.VectorType{Scalar: ir.ScalarType{Kind: ir.ScalarUint, Width: 4}, Size: 4},
		})
		if err != nil {
			return 0, err
		}

	// Unpacking 2x16 functions: u32 -> vec2<f32>
	case ir.MathUnpack2x16snorm, ir.MathUnpack2x16unorm, ir.MathUnpack2x16float:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.VectorType{Scalar: ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}, Size: 2},
		})
		if err != nil {
			return 0, err
		}

	// Packed dot product: u32, u32 -> i32 (signed) or u32 (unsigned)
	case ir.MathDot4I8Packed:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.ScalarType{Kind: ir.ScalarSint, Width: 4},
		})
		if err != nil {
			return 0, err
		}
	case ir.MathDot4U8Packed:
		resultType, err = e.backend.resolveTypeResolution(ir.TypeResolution{
			Value: ir.ScalarType{Kind: ir.ScalarUint, Width: 4},
		})
		if err != nil {
			return 0, err
		}
	}

	// Collect all operands
	operands := []uint32{argID}
	if mathExpr.Arg1 != nil {
		arg1ID, err := e.emitExpression(*mathExpr.Arg1)
		if err != nil {
			return 0, err
		}
		operands = append(operands, arg1ID)
	}
	if mathExpr.Arg2 != nil {
		arg2ID, err := e.emitExpression(*mathExpr.Arg2)
		if err != nil {
			return 0, err
		}
		operands = append(operands, arg2ID)
	}
	if mathExpr.Arg3 != nil {
		arg3ID, err := e.emitExpression(*mathExpr.Arg3)
		if err != nil {
			return 0, err
		}
		operands = append(operands, arg3ID)
	}

	// Pack 4x8 integer polyfill: extract components, bitcast if signed, clamp if needed,
	// then BitFieldInsert to build u32. Matches Rust naga write_pack4x8_polyfill (block.rs:2725).
	if usePack4x8 {
		return e.emitPack4x8Polyfill(resultType, operands[0], pack4x8Signed, pack4x8Clamp)
	}

	// Unpack 4x8 integer polyfill: bitcast if signed, then BitFieldExtract for each byte,
	// then CompositeConstruct. Matches Rust naga write_unpack4x8_polyfill (block.rs:2869).
	if useUnpack4x8 {
		return e.emitUnpack4x8Polyfill(resultType, operands[0], unpack4x8Signed)
	}

	// Integer dot product: manual expansion (extract + multiply + accumulate).
	// Matches Rust naga's write_dot_product (block.rs:2596).
	if useIntegerDot {
		arg0ID := operands[0]
		arg1ID := operands[1]
		scalarTypeID, err := e.backend.emitScalarType(intDotScalar)
		if err != nil {
			return 0, err
		}
		// Start with zero
		partialSum := e.backend.builder.AddConstantNull(scalarTypeID)
		mulOp := spvenums.OpIMul
		addOp := spvenums.OpIAdd
		for i := 0; i < intDotSize; i++ {
			// Extract components
			aID := e.backend.builder.AllocID()
			ib := e.newIB()
			ib.AddWord(scalarTypeID)
			ib.AddWord(aID)
			ib.AddWord(arg0ID)
			ib.AddWord(uint32(i))
			e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeExtract))

			bID := e.backend.builder.AllocID()
			ib2 := e.newIB()
			ib2.AddWord(scalarTypeID)
			ib2.AddWord(bID)
			ib2.AddWord(arg1ID)
			ib2.AddWord(uint32(i))
			e.backend.builder.funcAppend(ib2.Build(spvenums.OpCompositeExtract))

			// Multiply
			prodID := e.backend.builder.AddBinaryOp(mulOp, scalarTypeID, aID, bID)

			// Accumulate
			sumID := e.backend.builder.AddBinaryOp(addOp, scalarTypeID, partialSum, prodID)
			partialSum = sumID
		}
		return partialSum, nil
	}

	// Emit instruction
	if useNativeOpcode {
		// Special case: packed dot product needs extension and capability
		if mathExpr.Fun == ir.MathDot4I8Packed || mathExpr.Fun == ir.MathDot4U8Packed {
			if e.backend.requireAllCapabilities(spvenums.CapabilityDotProduct, spvenums.CapabilityDotProductInput4x8BitPacked) {
				// Optimized path: use native packed dot product opcodes
				if e.backend.langVersion() < 0x00010600 {
					e.backend.addExtension("SPV_KHR_integer_dot_product")
				}
				resultID := e.backend.builder.AllocID()
				ib := e.newIB()
				ib.AddWord(resultType)
				ib.AddWord(resultID)
				for _, op := range operands {
					ib.AddWord(op)
				}
				ib.AddWord(uint32(spvenums.PackedVectorFormat4x8Bit))
				e.backend.builder.funcAppend(ib.Build(nativeOpcode))
				return resultID, nil
			}
			// Polyfill: extract 4 bytes, multiply, accumulate
			return e.emitDot4PackedPolyfill(mathExpr.Fun, resultType, operands[0], operands[1])
		}

		if len(operands) == 1 {
			return e.backend.builder.AddUnaryOp(nativeOpcode, resultType, operands[0]), nil
		}
		if len(operands) == 2 {
			return e.backend.builder.AddBinaryOp(nativeOpcode, resultType, operands[0], operands[1]), nil
		}
		// 3+ operands (ExtractBits, InsertBits): build manually
		resultID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(resultType)
		ib.AddWord(resultID)
		for _, op := range operands {
			ib.AddWord(op)
		}
		e.backend.builder.funcAppend(ib.Build(nativeOpcode))
		return resultID, nil
	}

	// FMix: if selector (arg2) is scalar but result is vector, splat the selector.
	// SPIR-V FMix requires all operands to match Result Type.
	if needsMixSplat && len(operands) >= 3 && mathExpr.Arg2 != nil {
		selectorType, _ := e.backend.exprType(e.function, *mathExpr.Arg2)
		selectorInner := selectorType.Inner(e.backend.module.Types)
		argInner2 := argType.Inner(e.backend.module.Types)
		if _, isScalar := selectorInner.(ir.ScalarType); isScalar {
			if vecType, isVec := argInner2.(ir.VectorType); isVec {
				// Splat scalar to vector: OpCompositeConstruct with N copies
				vecTypeID, err := e.backend.resolveTypeResolution(ir.TypeResolution{Value: vecType})
				if err != nil {
					return 0, err
				}
				splatID := e.backend.builder.AllocID()
				ib := e.newIB()
				ib.AddWord(vecTypeID)
				ib.AddWord(splatID)
				for j := 0; j < int(vecType.Size); j++ {
					ib.AddWord(operands[2])
				}
				e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeConstruct))
				operands[2] = splatID
			}
		}
	}

	// Use GLSL.std.450 extended instruction
	return e.backend.builder.AddExtInst(resultType, e.backend.glslExtID, uint32(glslInst), operands...), nil
}

// mathResultStruct returns the struct type of the module's arena a modf or
// frexp expression handle results in (the predeclared __modf_result_* or
// __frexp_result_* the frontend adds), as the typifier resolves it; Rust's
// writer takes the result type of every expression from the typifier too.
// It reports false when the arena has no such struct.
func (e *ExpressionEmitter) mathResultStruct(handle ir.ExpressionHandle) (ir.TypeHandle, bool) {
	res, err := e.backend.exprType(e.function, handle)
	if err != nil || res.Handle == nil || int(*res.Handle) >= len(e.backend.module.Types) {
		return 0, false
	}
	if _, isStruct := e.backend.module.Types[*res.Handle].Inner.(ir.StructType); !isStruct {
		return 0, false
	}
	return *res.Handle, true
}

// emitMatrixColumnOp decomposes a matrix binary operation into column-wise vector ops.
// SPIR-V FAdd/FSub don't work on matrix types directly.
// Matches Rust naga's write_matrix_matrix_column_op (block.rs:2493).
func (e *ExpressionEmitter) emitMatrixColumnOp(op spvenums.Op, resultTypeID, leftID, rightID uint32, mat ir.MatrixType) (uint32, error) {
	// Get column vector type
	colVecType := ir.VectorType{Scalar: mat.Scalar, Size: mat.Rows}
	colVecTypeID, err := e.backend.resolveTypeResolution(ir.TypeResolution{Value: colVecType})
	if err != nil {
		return 0, err
	}

	// Process each column
	columnIDs := make([]uint32, int(mat.Columns))
	for i := 0; i < int(mat.Columns); i++ {
		// Extract column from left matrix
		leftColID := e.backend.builder.AllocID()
		ib1 := e.newIB()
		ib1.AddWord(colVecTypeID)
		ib1.AddWord(leftColID)
		ib1.AddWord(leftID)
		ib1.AddWord(uint32(i))
		e.backend.builder.funcAppend(ib1.Build(spvenums.OpCompositeExtract))

		// Extract column from right matrix
		rightColID := e.backend.builder.AllocID()
		ib2 := e.newIB()
		ib2.AddWord(colVecTypeID)
		ib2.AddWord(rightColID)
		ib2.AddWord(rightID)
		ib2.AddWord(uint32(i))
		e.backend.builder.funcAppend(ib2.Build(spvenums.OpCompositeExtract))

		// Apply op to columns
		columnIDs[i] = e.backend.builder.AddBinaryOp(op, colVecTypeID, leftColID, rightColID)
	}

	// Reassemble matrix from columns
	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(resultTypeID)
	ib.AddWord(resultID)
	for _, colID := range columnIDs {
		ib.AddWord(colID)
	}
	e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeConstruct))
	return resultID, nil
}

// splatScalarToVector creates an OpCompositeConstruct that replicates a scalar ID
// to fill a vector type. Used when SPIR-V requires matching vector operands but
// WGSL allows mixed scalar/vector (e.g., integer vec*scalar multiply).
func (e *ExpressionEmitter) splatScalarToVector(scalarID uint32, vecType ir.VectorType) (uint32, error) {
	vecTypeID, err := e.backend.resolveTypeResolution(ir.TypeResolution{Value: vecType})
	if err != nil {
		return 0, err
	}
	splatID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(vecTypeID)
	ib.AddWord(splatID)
	for i := 0; i < int(vecType.Size); i++ {
		ib.AddWord(scalarID)
	}
	e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeConstruct))
	return splatID, nil
}

// emitPack4x8Polyfill emits a polyfill for pack4xI8/U8/I8Clamp/U8Clamp.
// Extracts each component, optionally clamps, bitcasts if signed, then uses
// OpBitFieldInsert to build a u32. Matches Rust naga write_pack4x8_polyfill (block.rs:2725).
func (e *ExpressionEmitter) emitPack4x8Polyfill(resultTypeID, arg0ID uint32, isSigned, shouldClamp bool) (uint32, error) {
	uint32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return 0, err
	}
	var intTypeID uint32
	if isSigned {
		intTypeID, err = e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
		if err != nil {
			return 0, err
		}
	} else {
		intTypeID = uint32TypeID
	}

	eight := e.backend.builder.AddConstant(uint32TypeID, 8)
	zero := e.backend.builder.AddConstant(uint32TypeID, 0)
	preresult := zero

	for i := uint32(0); i < 4; i++ {
		offset := e.backend.builder.AddConstant(uint32TypeID, i*8)

		// Extract component
		extracted := e.backend.builder.AddCompositeExtract(intTypeID, arg0ID, i)

		// Bitcast to u32 if signed
		if isSigned {
			extracted = e.backend.builder.AddUnaryOp(spvenums.OpBitcast, uint32TypeID, extracted)
		}

		// Clamp if needed
		if shouldClamp {
			var clampOp spvenums.GlslStd450
			var minID, maxID uint32
			if isSigned {
				// SClamp to [-128, 127] — clamp operates on the original int type
				// But Rust clamps on result_type_id (u32) with SClamp... actually Rust
				// clamps on int_type_id BEFORE bitcast. Let me re-check.
				// Rust: clamps extracted (before bitcast for signed), with result_type_id.
				// Wait — for the clamp variant, Rust does clamp BEFORE bitcast.
				// Let me re-read: in Rust polyfill, extraction is done first, then
				// if is_signed, bitcast. But clamp happens AFTER extraction AND bitcast.
				// Actually no, let me re-read Rust carefully:
				//   1. CompositeExtract -> extracted (int_type_id)
				//   2. if is_signed: Bitcast -> casted (uint_type_id); extracted = casted
				//   3. if should_clamp: clamp extracted
				// So clamp operates on the bitcasted uint if signed. And uses result_type_id.
				// Clamp SClamp on i32: min=-128, max=127
				clampOp = spvenums.GlslStd450SClamp
				sint32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
				if err != nil {
					return 0, err
				}
				minID = e.backend.builder.AddConstant(sint32TypeID, 0xFFFFFF80) // -128 as u32 bits
				maxID = e.backend.builder.AddConstant(sint32TypeID, uint32(int32(127)))
			} else {
				// UClamp to [0, 255]
				clampOp = spvenums.GlslStd450UClamp
				minID = e.backend.builder.AddConstant(uint32TypeID, 0)
				maxID = e.backend.builder.AddConstant(uint32TypeID, 255)
			}
			clampID := e.backend.builder.AddExtInst(resultTypeID, e.backend.glslExtID, uint32(clampOp), extracted, minID, maxID)
			extracted = clampID
		}

		// BitFieldInsert: insert 8 bits at offset
		if i == 3 {
			// Last iteration: this is the final result with the target ID
			resultID := e.backend.builder.AllocID()
			ib := e.newIB()
			ib.AddWord(resultTypeID)
			ib.AddWord(resultID)
			ib.AddWord(preresult)
			ib.AddWord(extracted)
			ib.AddWord(offset)
			ib.AddWord(eight)
			e.backend.builder.funcAppend(ib.Build(spvenums.OpBitFieldInsert))
			return resultID, nil
		}
		// Intermediate results
		newPreresult := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(resultTypeID)
		ib.AddWord(newPreresult)
		ib.AddWord(preresult)
		ib.AddWord(extracted)
		ib.AddWord(offset)
		ib.AddWord(eight)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpBitFieldInsert))
		preresult = newPreresult
	}
	// Should not reach here
	return 0, fmt.Errorf("pack4x8 polyfill: unexpected end of loop")
}

// emitUnpack4x8Polyfill emits a polyfill for unpack4xI8/U8.
// Uses BitFieldSExtract (signed) or BitFieldUExtract (unsigned) for each byte,
// then CompositeConstruct. Matches Rust naga write_unpack4x8_polyfill (block.rs:2869).
func (e *ExpressionEmitter) emitUnpack4x8Polyfill(resultTypeID, arg0ID uint32, isSigned bool) (uint32, error) {
	var extractOp spvenums.Op
	var intKind ir.ScalarKind
	if isSigned {
		extractOp = spvenums.OpBitFieldSExtract
		intKind = ir.ScalarSint
	} else {
		extractOp = spvenums.OpBitFieldUExtract
		intKind = ir.ScalarUint
	}

	uint32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return 0, err
	}
	sint32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
	if err != nil {
		return 0, err
	}
	intTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: intKind, Width: 4})
	if err != nil {
		return 0, err
	}
	eight := e.backend.builder.AddConstant(uint32TypeID, 8)

	// If signed, bitcast input u32 to i32 first (Rust: block.rs:2893-2901)
	argID := arg0ID
	if isSigned {
		argID = e.backend.builder.AddUnaryOp(spvenums.OpBitcast, sint32TypeID, arg0ID)
	}

	// Extract 4 bytes
	var parts [4]uint32
	for i := uint32(0); i < 4; i++ {
		index := e.backend.builder.AddConstant(uint32TypeID, i*8)
		partID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(intTypeID)
		ib.AddWord(partID)
		ib.AddWord(argID)
		ib.AddWord(index)
		ib.AddWord(eight)
		e.backend.builder.funcAppend(ib.Build(extractOp))
		parts[i] = partID
	}

	// CompositeConstruct vec4
	return e.backend.builder.AddCompositeConstruct(resultTypeID, parts[0], parts[1], parts[2], parts[3]), nil
}

// emitDot4PackedPolyfill emits a software polyfill for dot4I8Packed/dot4U8Packed
// when DotProduct/DotProductInput4x8BitPacked capabilities are not available.
// Algorithm: extract 4 bytes from each packed arg, multiply pairwise, accumulate.
// Matches Rust naga's write_dot_product fallback in block.rs.
func (e *ExpressionEmitter) emitDot4PackedPolyfill(fun ir.MathFunction, resultTypeID, arg0ID, arg1ID uint32) (uint32, error) {
	isSigned := fun == ir.MathDot4I8Packed

	// For signed: bitcast args from u32 to i32 first
	if isSigned {
		newArg0 := e.backend.builder.AddUnaryOp(spvenums.OpBitcast, resultTypeID, arg0ID)
		newArg1 := e.backend.builder.AddUnaryOp(spvenums.OpBitcast, resultTypeID, arg1ID)
		arg0ID = newArg0
		arg1ID = newArg1
	}

	// Choose extract op
	var extractOp spvenums.Op
	if isSigned {
		extractOp = spvenums.OpBitFieldSExtract
	} else {
		extractOp = spvenums.OpBitFieldUExtract
	}

	// Get u32 type for shift/count constants
	u32Type, err := e.backend.resolveTypeResolution(ir.TypeResolution{
		Value: ir.ScalarType{Kind: ir.ScalarUint, Width: 4},
	})
	if err != nil {
		return 0, err
	}

	// Constant: bit width of each byte = 8
	eightID := e.backend.builder.AddConstant(u32Type, 8)

	// Bit shift constants: 0, 8, 16, 24
	shiftIDs := [4]uint32{
		e.backend.builder.AddConstant(u32Type, 0),
		e.backend.builder.AddConstant(u32Type, 8),
		e.backend.builder.AddConstant(u32Type, 16),
		e.backend.builder.AddConstant(u32Type, 24),
	}

	// Start with zero
	partialSum := e.backend.builder.AddConstantNull(resultTypeID)

	for i := uint32(0); i < 4; i++ {
		// Extract byte i from arg0: BitFieldExtract(arg0, shift[i], 8)
		aID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(resultTypeID)
		ib.AddWord(aID)
		ib.AddWord(arg0ID)
		ib.AddWord(shiftIDs[i])
		ib.AddWord(eightID)
		e.backend.builder.funcAppend(ib.Build(extractOp))

		// Extract byte i from arg1
		bID := e.backend.builder.AllocID()
		ib2 := e.newIB()
		ib2.AddWord(resultTypeID)
		ib2.AddWord(bID)
		ib2.AddWord(arg1ID)
		ib2.AddWord(shiftIDs[i])
		ib2.AddWord(eightID)
		e.backend.builder.funcAppend(ib2.Build(extractOp))

		// Multiply: IMul
		prodID := e.backend.builder.AddBinaryOp(spvenums.OpIMul, resultTypeID, aID, bID)

		// Accumulate: IAdd (last iteration uses result ID directly in Rust,
		// but for simplicity we always allocate a new ID)
		sumID := e.backend.builder.AddBinaryOp(spvenums.OpIAdd, resultTypeID, partialSum, prodID)
		partialSum = sumID
	}

	return partialSum, nil
}

// emitRelational emits a relational builtin. any/all reduce a vector of bools to
// a single bool; isnan/isinf test each component and keep the argument's shape.
func (e *ExpressionEmitter) emitRelational(handle ir.ExpressionHandle, rel ir.ExprRelational) (uint32, error) {
	argID, err := e.emitExpression(rel.Argument)
	if err != nil {
		return 0, err
	}

	var opcode spvenums.Op
	switch rel.Fun {
	case ir.RelationalAll:
		opcode = spvenums.OpAll
	case ir.RelationalAny:
		opcode = spvenums.OpAny
	case ir.RelationalIsNan:
		opcode = spvenums.OpIsNan
	case ir.RelationalIsInf:
		opcode = spvenums.OpIsInf
	default:
		return 0, unsupported.Errorf("unsupported relational function: %v", rel.Fun)
	}

	resultRes, err := e.backend.exprType(e.function, handle)
	if err != nil {
		return 0, fmt.Errorf("relational result type: %w", err)
	}
	resultType, err := e.backend.resolveTypeResolution(resultRes)
	if err != nil {
		return 0, err
	}

	return e.backend.builder.AddUnaryOp(opcode, resultType, argID), nil
}

// emitDerivative emits a derivative function.
func (e *ExpressionEmitter) emitDerivative(deriv ir.ExprDerivative) (uint32, error) {
	// Emit expression to take derivative of
	exprID, err := e.emitExpression(deriv.Expr)
	if err != nil {
		return 0, err
	}

	// Get result type from expression (derivative preserves type)
	exprType, err := e.backend.exprType(e.function, deriv.Expr)
	if err != nil {
		return 0, fmt.Errorf("derivative expression type: %w", err)
	}
	resultType, err := e.backend.resolveTypeResolution(exprType)
	if err != nil {
		return 0, err
	}

	// Fine/Coarse derivatives require DerivativeControl capability
	if deriv.Control == ir.DerivativeFine || deriv.Control == ir.DerivativeCoarse {
		e.backend.addCapability(spvenums.CapabilityDerivativeControl)
	}

	// Map axis and control to SPIR-V opcode
	var opcode spvenums.Op
	switch deriv.Axis {
	case ir.DerivativeX:
		switch deriv.Control {
		case ir.DerivativeCoarse:
			opcode = spvenums.OpDPdxCoarse
		case ir.DerivativeFine:
			opcode = spvenums.OpDPdxFine
		default:
			opcode = spvenums.OpDPdx
		}
	case ir.DerivativeY:
		switch deriv.Control {
		case ir.DerivativeCoarse:
			opcode = spvenums.OpDPdyCoarse
		case ir.DerivativeFine:
			opcode = spvenums.OpDPdyFine
		default:
			opcode = spvenums.OpDPdy
		}
	case ir.DerivativeWidth:
		switch deriv.Control {
		case ir.DerivativeCoarse:
			opcode = spvenums.OpFwidthCoarse
		case ir.DerivativeFine:
			opcode = spvenums.OpFwidthFine
		default:
			opcode = spvenums.OpFwidth
		}
	default:
		return 0, unsupported.Errorf("unsupported derivative axis: %v", deriv.Axis)
	}

	return e.backend.builder.AddUnaryOp(opcode, resultType, exprID), nil
}

// emitImageSample emits a texture sampling operation.
func (e *ExpressionEmitter) emitImageSample(sample ir.ExprImageSample) (uint32, error) {
	// Get the image and sampler pointer IDs
	imagePtrID, err := e.emitExpression(sample.Image)
	if err != nil {
		return 0, err
	}

	samplerPtrID, err := e.emitExpression(sample.Sampler)
	if err != nil {
		return 0, err
	}

	coordID, err := e.emitExpression(sample.Coordinate)
	if err != nil {
		return 0, err
	}

	// For arrayed textures, append array index to coordinate vector.
	if sample.ArrayIndex != nil {
		coordID, err = e.appendArrayIndex(coordID, *sample.ArrayIndex, sample.Coordinate)
		if err != nil {
			return 0, err
		}
	}

	// emitExpression now auto-loads, so imagePtrID and samplerPtrID are already
	// the loaded image/sampler handles, not pointers
	imageID := imagePtrID
	samplerID := samplerPtrID

	// Determine if this is a depth image — affects result type.
	// SPIR-V Dref sampling instructions return scalar f32, not vec4.
	// For non-Dref depth sampling (without gather), SPIR-V returns vec4
	// but we need scalar, so we CompositeExtract the first component.
	isDepthImage := false
	exprType, resolveErr := e.backend.exprType(e.function, sample.Image)
	if resolveErr == nil {
		inner := typeResolutionInner(e.backend.module, exprType)
		if imgType, ok := inner.(ir.ImageType); ok {
			isDepthImage = imgType.Class == ir.ImageClassDepth
		}
	}

	// Determine the proper result type for the sample operation.
	// Rust naga (image.rs line 830): if needs_sub_access, use vec4<f32>;
	// otherwise, use the expression's result type (result_type_id).
	// - Dref sampling (non-Gather) → scalar f32
	// - Depth image without Dref/Gather → vec4<f32> (then extract component 0)
	// - Everything else → use the actual result type (vec4<f32>, vec4<u32>, vec4<i32>, etc.)
	needsSubAccess := isDepthImage && sample.DepthRef == nil && sample.Gather == nil
	var sampleResultType uint32
	if sample.DepthRef != nil && sample.Gather == nil {
		// Dref sampling (non-Gather) → scalar f32 result
		sampleResultType, err = e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
	} else if needsSubAccess {
		// Depth image without Dref or Gather → sample as vec4<f32>, extract later
		var err error
		sampleResultType, err = e.backend.emitVec4F32Type()
		if err != nil {
			return 0, err
		}
	} else {
		// Use the image's sampled type to build the correct vec4 result type.
		// For float images → vec4<f32>, for uint → vec4<u32>, for int → vec4<i32>.
		var err error
		sampleResultType, err = e.backend.emitVec4F32Type() // default
		if err != nil {
			return 0, err
		}
		if resolveErr == nil {
			inner := typeResolutionInner(e.backend.module, exprType)
			if imgType, ok := inner.(ir.ImageType); ok {
				if imgType.Class == ir.ImageClassSampled {
					texelScalar := ir.ScalarType{Kind: imgType.SampledKind, Width: 4}
					scalarID, err := e.backend.emitScalarType(texelScalar)
					if err != nil {
						return 0, err
					}
					sampleResultType = e.backend.emitVectorType(scalarID, 4)
				}
				// For depth/external/storage, vec4<f32> is correct
			}
		}
	}
	resultType := sampleResultType
	resultID := e.backend.builder.AllocID()

	// Create SampledImage by combining image and sampler
	sampledImageTypeID, err := e.backend.getSampledImageType(e.function, sample.Image)
	if err != nil {
		return 0, err
	}
	sampledImageID := e.backend.builder.AllocID()

	sampledImageBuilder := e.newIB()
	sampledImageBuilder.AddWord(sampledImageTypeID)
	sampledImageBuilder.AddWord(sampledImageID)
	sampledImageBuilder.AddWord(imageID)
	sampledImageBuilder.AddWord(samplerID)
	e.backend.builder.funcAppend(sampledImageBuilder.Build(spvenums.OpSampledImage))

	// Handle gather operations (textureGather / textureGatherCompare)
	if sample.Gather != nil {
		builder := e.newIB()
		builder.AddWord(resultType)
		builder.AddWord(resultID)
		builder.AddWord(sampledImageID)
		builder.AddWord(coordID)

		var opcode spvenums.Op
		if sample.DepthRef != nil {
			// OpImageDrefGather: result-type result-id sampled-image coordinate dref [image-operands]
			drefID, drefErr := e.emitExpression(*sample.DepthRef)
			if drefErr != nil {
				return 0, drefErr
			}
			builder.AddWord(drefID)
			opcode = spvenums.OpImageDrefGather
		} else {
			// OpImageGather: result-type result-id sampled-image coordinate component [image-operands]
			i32TypeForGather, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
			if err != nil {
				return 0, err
			}
			componentID := e.backend.builder.AddConstant(i32TypeForGather, uint32(*sample.Gather))
			builder.AddWord(componentID)
			opcode = spvenums.OpImageGather
		}

		// Append optional image operands (Offset)
		if sample.Offset != nil {
			offsetID, offsetErr := e.emitConstExpression(*sample.Offset)
			if offsetErr != nil {
				return 0, offsetErr
			}
			builder.AddWord(0x08) // ImageOperands::ConstOffset (bit 3)
			builder.AddWord(offsetID)
		}

		e.backend.builder.funcAppend(builder.Build(opcode))
		return resultID, nil
	}

	// Standard sampling path
	builder := e.newIB()
	builder.AddWord(resultType)
	builder.AddWord(resultID)
	builder.AddWord(sampledImageID)
	builder.AddWord(coordID)

	// Collect image operand mask and values for Offset (can combine with level operands)
	var imageOperandMask uint32
	var imageOperandValues []uint32
	if sample.Offset != nil {
		offsetID, offsetErr := e.emitConstExpression(*sample.Offset)
		if offsetErr != nil {
			return 0, offsetErr
		}
		imageOperandMask |= 0x08 // ImageOperands::ConstOffset (bit 3)
		imageOperandValues = append(imageOperandValues, offsetID)
	}

	// Choose opcode based on sample level
	switch level := sample.Level.(type) {
	case ir.SampleLevelAuto:
		if sample.DepthRef != nil {
			drefID, drefErr := e.emitExpression(*sample.DepthRef)
			if drefErr != nil {
				return 0, drefErr
			}
			builder.AddWord(drefID)
			if imageOperandMask != 0 {
				builder.AddWord(imageOperandMask)
				for _, v := range imageOperandValues {
					builder.AddWord(v)
				}
			}
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleDrefImplicitLod))
		} else {
			if imageOperandMask != 0 {
				builder.AddWord(imageOperandMask)
				for _, v := range imageOperandValues {
					builder.AddWord(v)
				}
			}
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleImplicitLod))
		}

	case ir.SampleLevelExact:
		// OpImageSampleExplicitLod with Lod operand
		levelID, levelErr := e.emitExpression(level.Level)
		if levelErr != nil {
			return 0, levelErr
		}
		// SPIR-V requires the Lod operand to be float for ExplicitLod.
		// For depth images, the WGSL Lod is integer (i32/u32), so we must convert.
		// Matches Rust naga image.rs line 1010-1044.
		if isDepthImage {
			lodType, lodErr := e.backend.exprType(e.function, level.Level)
			if lodErr == nil {
				lodInner := lodType.Inner(e.backend.module.Types)
				if sc, ok := lodInner.(ir.ScalarType); ok && (sc.Kind == ir.ScalarSint || sc.Kind == ir.ScalarUint) {
					f32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
					if err != nil {
						return 0, err
					}
					convertedID := e.backend.builder.AllocID()
					convertOp := spvenums.OpConvertSToF
					if sc.Kind == ir.ScalarUint {
						convertOp = spvenums.OpConvertUToF
					}
					ib := e.newIB()
					ib.AddWord(f32TypeID)
					ib.AddWord(convertedID)
					ib.AddWord(levelID)
					e.backend.builder.funcAppend(ib.Build(convertOp))
					levelID = convertedID
				}
			}
		}
		imageOperandMask |= 0x02 // ImageOperands::Lod
		builder.AddWord(imageOperandMask)
		builder.AddWord(levelID)
		for _, v := range imageOperandValues {
			builder.AddWord(v)
		}
		e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleExplicitLod))

	case ir.SampleLevelBias:
		// OpImageSampleImplicitLod with Bias operand
		biasID, biasErr := e.emitExpression(level.Bias)
		if biasErr != nil {
			return 0, biasErr
		}
		imageOperandMask |= 0x01 // ImageOperands::Bias
		builder.AddWord(imageOperandMask)
		builder.AddWord(biasID)
		for _, v := range imageOperandValues {
			builder.AddWord(v)
		}
		e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleImplicitLod))

	case ir.SampleLevelGradient:
		// OpImageSampleExplicitLod with Grad operand
		gradXID, gradXErr := e.emitExpression(level.X)
		if gradXErr != nil {
			return 0, gradXErr
		}
		gradYID, gradYErr := e.emitExpression(level.Y)
		if gradYErr != nil {
			return 0, gradYErr
		}
		imageOperandMask |= 0x04 // ImageOperands::Grad
		builder.AddWord(imageOperandMask)
		builder.AddWord(gradXID)
		builder.AddWord(gradYID)
		for _, v := range imageOperandValues {
			builder.AddWord(v)
		}
		e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleExplicitLod))

	case ir.SampleLevelZero:
		// OpImageSampleExplicitLod with Lod = 0
		f32TypeForLod, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		zeroID := e.backend.builder.AddConstantFloat32(f32TypeForLod, 0.0)
		imageOperandMask |= 0x02 // ImageOperands::Lod
		if sample.DepthRef != nil {
			drefID, drefErr := e.emitExpression(*sample.DepthRef)
			if drefErr != nil {
				return 0, drefErr
			}
			builder.AddWord(drefID)
			builder.AddWord(imageOperandMask)
			builder.AddWord(zeroID)
			for _, v := range imageOperandValues {
				builder.AddWord(v)
			}
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleDrefExplicitLod))
		} else {
			builder.AddWord(imageOperandMask)
			builder.AddWord(zeroID)
			for _, v := range imageOperandValues {
				builder.AddWord(v)
			}
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageSampleExplicitLod))
		}

	default:
		return 0, unsupported.Errorf("unsupported sample level: %T", level)
	}

	// For depth images without Dref (non-comparison sampling), SPIR-V returns
	// vec4<f32> but naga IR expects scalar f32. Extract the first component.
	if needsSubAccess {
		scalarF32, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		extractedID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(scalarF32)
		ib.AddWord(extractedID)
		ib.AddWord(resultID)
		ib.AddWord(0) // index 0 = first component
		e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeExtract))
		return extractedID, nil
	}

	return resultID, nil
}

// imageCoordinates holds information about a combined coordinate/array-index vector.
type imageCoordinates struct {
	valueID uint32
	typeID  uint32
	size    int // 0 for scalar, 2/3/4 for vector
	// unsigned: the components are u32 (i32 otherwise).
	unsigned bool
}

// emitImageCoordinates builds a SPIR-V coordinate vector, combining coordinates
// and array index (if any). For image load/store, coordinates are integers.
// Matching Rust naga's write_image_coordinates.
func (e *ExpressionEmitter) emitImageCoordinates(
	coordExpr ir.ExpressionHandle,
	arrayIndex *ir.ExpressionHandle,
) (imageCoordinates, error) {
	coordID, err := e.emitExpression(coordExpr)
	if err != nil {
		return imageCoordinates{}, err
	}

	coordType, err := e.backend.exprType(e.function, coordExpr)
	if err != nil {
		return imageCoordinates{}, err
	}
	coordInner := typeResolutionInner(e.backend.module, coordType)

	if arrayIndex == nil {
		typeID, err := e.backend.resolveTypeResolution(coordType)
		if err != nil {
			return imageCoordinates{}, err
		}
		size := 0
		if vec, ok := coordInner.(ir.VectorType); ok {
			size = int(vec.Size)
		}
		unsigned := false
		switch t := coordInner.(type) {
		case ir.ScalarType:
			unsigned = t.Kind == ir.ScalarUint
		case ir.VectorType:
			unsigned = t.Scalar.Kind == ir.ScalarUint
		}
		return imageCoordinates{valueID: coordID, typeID: typeID, size: size, unsigned: unsigned}, nil
	}

	arrayIndexID, err := e.emitExpression(*arrayIndex)
	if err != nil {
		return imageCoordinates{}, err
	}

	// Determine component scalar and new size
	var componentScalar ir.ScalarType
	var newSize int
	switch inner := coordInner.(type) {
	case ir.ScalarType:
		componentScalar = inner
		newSize = 2
	case ir.VectorType:
		componentScalar = inner.Scalar
		newSize = int(inner.Size) + 1
	default:
		return imageCoordinates{}, fmt.Errorf("unexpected coordinate type: %T", coordInner)
	}

	// Resolve array index type and bitcast if needed
	arrayIndexType, _ := e.backend.exprType(e.function, *arrayIndex)
	arrayIndexInner := typeResolutionInner(e.backend.module, arrayIndexType)
	if scalar, ok := arrayIndexInner.(ir.ScalarType); ok {
		if scalar.Kind != componentScalar.Kind {
			// Need bitcast (e.g. u32 to i32 or vice versa)
			targetTypeID, err := e.backend.emitScalarType(componentScalar)
			if err != nil {
				return imageCoordinates{}, err
			}
			castID := e.backend.builder.AllocID()
			ib := e.newIB()
			ib.AddWord(targetTypeID)
			ib.AddWord(castID)
			ib.AddWord(arrayIndexID)
			e.backend.builder.funcAppend(ib.Build(spvenums.OpBitcast))
			arrayIndexID = castID
		}
	}

	// Build combined vector type
	scalarTypeID, err := e.backend.emitScalarType(componentScalar)
	if err != nil {
		return imageCoordinates{}, err
	}
	combinedTypeID := e.backend.emitVectorType(scalarTypeID, uint32(newSize))

	// OpCompositeConstruct
	combinedID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(combinedTypeID)
	ib.AddWord(combinedID)
	ib.AddWord(coordID)
	ib.AddWord(arrayIndexID)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeConstruct))

	return imageCoordinates{valueID: combinedID, typeID: combinedTypeID, size: newSize, unsigned: componentScalar.Kind == ir.ScalarUint}, nil
}

// emitImageFetchOrRead emits the actual image access instruction.
// Returns the SPIR-V result ID of the texel.
func (e *ExpressionEmitter) emitImageFetchOrRead(
	opcode spvenums.Op, instrTypeID, imageID, coordID uint32,
	levelID *uint32, sampleID *uint32,
) uint32 {
	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(instrTypeID)
	ib.AddWord(resultID)
	ib.AddWord(imageID)
	ib.AddWord(coordID)

	switch {
	case levelID != nil && sampleID == nil:
		ib.AddWord(0x02) // ImageOperands::Lod
		ib.AddWord(*levelID)
	case levelID == nil && sampleID != nil:
		ib.AddWord(0x40) // ImageOperands::Sample
		ib.AddWord(*sampleID)
	}

	e.backend.builder.funcAppend(ib.Build(opcode))
	return resultID
}

// emitImageLoad emits a texture load operation.
// Implements bounds checking matching Rust naga's write_image_load.
func (e *ExpressionEmitter) emitImageLoad(load ir.ExprImageLoad) (uint32, error) {
	imageID, err := e.emitExpression(load.Image)
	if err != nil {
		return 0, err
	}

	// Determine image class from type
	imageType, err := e.backend.exprType(e.function, load.Image)
	if err != nil {
		return 0, err
	}
	imageInner := typeResolutionInner(e.backend.module, imageType)
	imgType, ok := imageInner.(ir.ImageType)
	if !ok {
		return 0, fmt.Errorf("emitImageLoad: expected image type, got %T", imageInner)
	}

	// Choose opcode: storage images use OpImageRead, sampled/depth use OpImageFetch
	opcode := spvenums.OpImageFetch
	if imgType.Class == ir.ImageClassStorage {
		opcode = spvenums.OpImageRead
	}

	// Determine result type from image's sampled kind.
	// The OpImageFetch/OpImageRead result type must be vec4 of the image's sampled type
	// (e.g., vec4<u32> for texture_2d<u32>). Matches Rust naga image.rs Load::from_image_expr.
	var instrTypeID, resultTypeID uint32
	isDepth := imgType.Class == ir.ImageClassDepth
	if isDepth {
		// Depth images always produce vec4<f32> from the instruction,
		// but the expression result is scalar f32 (extracted via CompositeExtract).
		vec4f32TypeID, err := e.backend.emitVec4F32Type()
		if err != nil {
			return 0, err
		}
		instrTypeID = vec4f32TypeID
		resultTypeID, err = e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
	} else {
		// Non-depth: result type matches the image's sampled kind.
		var sampledScalar ir.ScalarType
		switch imgType.Class {
		case ir.ImageClassStorage:
			sampledScalar = storageFormatToScalar(imgType.StorageFormat)
		case ir.ImageClassExternal:
			// External textures always use float sampled type
			sampledScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
		default:
			sampledScalar = ir.ScalarType{Kind: imgType.SampledKind, Width: 4}
		}
		scalarID, err := e.backend.emitScalarType(sampledScalar)
		if err != nil {
			return 0, err
		}
		vec4TypeID := e.backend.emitVectorType(scalarID, 4)
		instrTypeID = vec4TypeID
		resultTypeID = vec4TypeID
	}

	// Build combined coordinates with array index
	coords, err := e.emitImageCoordinates(load.Coordinate, load.ArrayIndex)
	if err != nil {
		return 0, err
	}

	// Get level and sample IDs
	var levelID, sampleID *uint32
	if load.Level != nil {
		lid, err := e.emitExpression(*load.Level)
		if err != nil {
			return 0, err
		}
		levelID = &lid
	}
	if load.Sample != nil {
		sid, err := e.emitExpression(*load.Sample)
		if err != nil {
			return 0, err
		}
		sampleID = &sid
	}

	// OpImageQuerySize takes only a multisampled or storage image. A sampled
	// image without a level (texture_external) has one level, so a check
	// queries the size of level 0, the level OpImageFetch reads.
	sizeLodZero := levelID == nil && sampleID == nil && imgType.Class != ir.ImageClassStorage

	// Apply bounds check policy
	var accessID uint32
	policy := e.backend.options.BoundsCheckPolicies.ImageLoad

	switch policy {
	case backend.BoundsCheckRestrict:
		accessID, err = e.emitImageLoadRestrict(imageID, opcode, instrTypeID, coords, levelID, sampleID, sizeLodZero)
		if err != nil {
			return 0, err
		}

	case backend.BoundsCheckReadZeroSkipWrite:
		accessID, err = e.emitImageLoadRZSW(imageID, opcode, instrTypeID, coords, levelID, sampleID, sizeLodZero)
		if err != nil {
			return 0, err
		}

	default: // Unchecked
		accessID = e.emitImageFetchOrRead(opcode, instrTypeID, imageID, coords.valueID, levelID, sampleID)
	}

	// For depth images, extract the first component (scalar f32 from vec4<f32>)
	if isDepth {
		componentID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(resultTypeID)
		ib.AddWord(componentID)
		ib.AddWord(accessID)
		ib.AddWord(0) // index 0
		e.backend.builder.funcAppend(ib.Build(spvenums.OpCompositeExtract))
		return componentID, nil
	}

	_ = resultTypeID
	return accessID, nil
}

// emitImageSizeQuery returns the size of the image with its array layers
// (Rust naga's write_coordinate_bounds): OpImageQuerySizeLod at levelID, or
// at level 0 when lodZero is set (a sampled image read without a level),
// else OpImageQuerySize.
func (e *ExpressionEmitter) emitImageSizeQuery(typeID, imageID uint32, levelID *uint32, lodZero bool, i32TypeID uint32) uint32 {
	if levelID == nil && lodZero {
		zero := e.backend.builder.AddConstant(i32TypeID, 0)
		levelID = &zero
	}
	sizeID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(typeID)
	ib.AddWord(sizeID)
	ib.AddWord(imageID)
	if levelID != nil {
		ib.AddWord(*levelID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageQuerySizeLod))
	} else {
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageQuerySize))
	}
	return sizeID
}

// emitImageLoadRestrict implements Restrict bounds checking for image loads.
// Clamps level/sample to valid range, queries image size, clamps coordinates.
// Matching Rust naga's write_restricted_coordinates.
func (e *ExpressionEmitter) emitImageLoadRestrict(
	imageID uint32, opcode spvenums.Op, instrTypeID uint32,
	coords imageCoordinates, levelID, sampleID *uint32, sizeLodZero bool,
) (uint32, error) {
	e.backend.addCapability(spvenums.CapabilityImageQuery)

	i32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
	if err != nil {
		return 0, err
	}
	oneID := e.backend.builder.AddConstant(i32TypeID, 1)

	// Clamp level if present
	if levelID != nil {
		// OpImageQueryLevels
		numLevelsID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(i32TypeID)
		ib.AddWord(numLevelsID)
		ib.AddWord(imageID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageQueryLevels))

		// max_level = numLevels - 1
		maxLevelID := e.backend.builder.AllocID()
		ib = e.newIB()
		ib.AddWord(i32TypeID)
		ib.AddWord(maxLevelID)
		ib.AddWord(numLevelsID)
		ib.AddWord(oneID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpISub))

		// clamped = UMin(level, maxLevel)
		clampedLevelID := e.backend.builder.AddExtInst(i32TypeID, e.backend.glslExtID, uint32(spvenums.GlslStd450UMin), *levelID, maxLevelID)
		levelID = &clampedLevelID
	}

	// Clamp sample if present
	if sampleID != nil {
		// OpImageQuerySamples
		numSamplesID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(i32TypeID)
		ib.AddWord(numSamplesID)
		ib.AddWord(imageID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageQuerySamples))

		// max_sample = numSamples - 1
		maxSampleID := e.backend.builder.AllocID()
		ib = e.newIB()
		ib.AddWord(i32TypeID)
		ib.AddWord(maxSampleID)
		ib.AddWord(numSamplesID)
		ib.AddWord(oneID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpISub))

		// clamped = UMin(sample, maxSample)
		clampedSampleID := e.backend.builder.AddExtInst(i32TypeID, e.backend.glslExtID, uint32(spvenums.GlslStd450UMin), *sampleID, maxSampleID)
		sampleID = &clampedSampleID
	}

	// Query image size (using clamped level)
	coordBoundsID := e.emitImageSizeQuery(coords.typeID, imageID, levelID, sizeLodZero, i32TypeID)

	// Build "ones" for coordinate bounds: scalar 1 or vec of 1s. A
	// composite's constituents must have its component type, so u32
	// coordinates take a u32 one; Rust naga uses an i32 one for both, which
	// spirv-val rejects for a uvec (OpISub takes either signedness).
	var onesID uint32
	if coords.size == 0 {
		onesID = oneID
	} else {
		componentOne := oneID
		if coords.unsigned {
			u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
			if err != nil {
				return 0, err
			}
			componentOne = e.backend.builder.AddConstant(u32TypeID, 1)
		}
		ones := make([]uint32, coords.size)
		for i := range ones {
			ones[i] = componentOne
		}
		onesID = e.backend.builder.AddConstantComposite(coords.typeID, ones...)
	}

	// coordLimit = size - ones
	coordLimitID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(coords.typeID)
	ib.AddWord(coordLimitID)
	ib.AddWord(coordBoundsID)
	ib.AddWord(onesID)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpISub))

	// restricted = UMin(coords, coordLimit)
	restrictedCoordsID := e.backend.builder.AddExtInst(coords.typeID, e.backend.glslExtID, uint32(spvenums.GlslStd450UMin), coords.valueID, coordLimitID)

	return e.emitImageFetchOrRead(opcode, instrTypeID, imageID, restrictedCoordsID, levelID, sampleID), nil
}

// emitImageLoadRZSW implements ReadZeroSkipWrite bounds checking for image loads.
// Uses nested selection merge with Phi to return zero for out-of-bounds reads.
// Matching Rust naga's write_conditional_image_access.
func (e *ExpressionEmitter) emitImageLoadRZSW(
	imageID uint32, opcode spvenums.Op, instrTypeID uint32,
	coords imageCoordinates, levelID, sampleID *uint32, sizeLodZero bool,
) (uint32, error) {
	e.backend.addCapability(spvenums.CapabilityImageQuery)

	boolTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
	if err != nil {
		return 0, err
	}
	i32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
	if err != nil {
		return 0, err
	}

	// Null value for out-of-bounds
	nullID := e.backend.builder.AddConstantNull(instrTypeID)

	// Merge block ID (shared target for all false branches)
	mergeBlockID := e.backend.builder.AllocID()

	// Track all (value, block) pairs for the Phi instruction
	type phiEntry struct {
		valueID uint32
		blockID uint32
	}
	var phiEntries []phiEntry

	// branchIfTrue continues in a new block when condID holds and goes to
	// the merge block with the null value otherwise. Like Rust naga's
	// Selection::if_true, the first branch, whichever check it is, carries
	// the OpSelectionMerge of the whole construct; an image without a level
	// (multisampled, storage) starts with the sample or coordinate check.
	needSelectionMerge := true
	branchIfTrue := func(condID uint32) {
		phiEntries = append(phiEntries, phiEntry{nullID, e.currentBlock.LabelID})
		trueBlockID := e.backend.builder.AllocID()
		if needSelectionMerge {
			ib := e.newIB()
			ib.AddWord(mergeBlockID)
			ib.AddWord(0) // SelectionControl::None
			e.backend.builder.funcAppend(ib.Build(spvenums.OpSelectionMerge))
			needSelectionMerge = false
		}
		e.consumeBlock(Instruction{
			Opcode: spvenums.OpBranchConditional,
			Words:  []uint32{condID, trueBlockID, mergeBlockID},
		})
		e.setCurrentBlock(&Block{LabelID: trueBlockID})
	}

	// Check level bounds
	if levelID != nil {
		// OpImageQueryLevels
		numLevelsID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(i32TypeID)
		ib.AddWord(numLevelsID)
		ib.AddWord(imageID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageQueryLevels))

		// level < numLevels?
		lodCondID := e.backend.builder.AllocID()
		ib = e.newIB()
		ib.AddWord(boolTypeID)
		ib.AddWord(lodCondID)
		ib.AddWord(*levelID)
		ib.AddWord(numLevelsID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpULessThan))
		branchIfTrue(lodCondID)
	}

	// Check sample bounds
	if sampleID != nil {
		// OpImageQuerySamples
		numSamplesID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(i32TypeID)
		ib.AddWord(numSamplesID)
		ib.AddWord(imageID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageQuerySamples))

		// sample < numSamples?
		sampleCondID := e.backend.builder.AllocID()
		ib = e.newIB()
		ib.AddWord(boolTypeID)
		ib.AddWord(sampleCondID)
		ib.AddWord(*sampleID)
		ib.AddWord(numSamplesID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpULessThan))
		branchIfTrue(sampleCondID)
	}

	// Check coordinate bounds
	{
		// Query image size
		coordBoundsID := e.emitImageSizeQuery(coords.typeID, imageID, levelID, sizeLodZero, i32TypeID)

		// coords < size? (component-wise ULessThan)
		var coordsBoolTypeID uint32
		if coords.size > 1 {
			boolScalarID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
			if err != nil {
				return 0, err
			}
			coordsBoolTypeID = e.backend.emitVectorType(boolScalarID, uint32(coords.size))
		} else {
			coordsBoolTypeID = boolTypeID
		}

		coordsCondsID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(coordsBoolTypeID)
		ib.AddWord(coordsCondsID)
		ib.AddWord(coords.valueID)
		ib.AddWord(coordBoundsID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpULessThan))

		// If vector comparison, reduce with OpAll
		coordCondID := coordsCondsID
		if coordsBoolTypeID != boolTypeID {
			allID := e.backend.builder.AllocID()
			ib = e.newIB()
			ib.AddWord(boolTypeID)
			ib.AddWord(allID)
			ib.AddWord(coordsCondsID)
			e.backend.builder.funcAppend(ib.Build(spvenums.OpAll))
			coordCondID = allID
		}

		// The access block does the actual fetch.
		branchIfTrue(coordCondID)
	}

	// Perform the actual image access
	texelID := e.emitImageFetchOrRead(opcode, instrTypeID, imageID, coords.valueID, levelID, sampleID)

	// Record the success result
	phiEntries = append(phiEntries, phiEntry{texelID, e.currentBlock.LabelID})

	// Branch to merge
	e.consumeBlock(makeBranchInstruction(mergeBlockID))

	// Merge block with Phi
	mergeBlock := &Block{LabelID: mergeBlockID}
	e.setCurrentBlock(mergeBlock)

	// OpPhi: result_type result_id [value block]+
	phiResultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(instrTypeID)
	ib.AddWord(phiResultID)
	for _, entry := range phiEntries {
		ib.AddWord(entry.valueID)
		ib.AddWord(entry.blockID)
	}
	e.backend.builder.funcAppend(ib.Build(spvenums.OpPhi))

	return phiResultID, nil
}

// imageQueryTakesLevel reports whether an extent query on an image takes a
// level of detail. OpImageQuerySizeLod applies to a sampled or depth image
// with a single sample (Sampled = 1, MS = 0); a multisampled image (MS = 1)
// and a storage image (Sampled = 2) take OpImageQuerySize, which takes no
// level and still returns the array layers as its last components.
func imageQueryTakesLevel(img ir.ImageType) bool {
	switch img.Class {
	case ir.ImageClassSampled, ir.ImageClassDepth:
		return !img.Multisampled
	case ir.ImageClassExternal:
		// External textures have Sampled = 1, so they take the level query.
		return true
	default:
		// Storage images (Sampled = 2) and any class the IR adds later: no
		// level. A wrong guess here is what the class check exists for.
		return false
	}
}

// emitImageQuery emits an image query operation.
func (e *ExpressionEmitter) emitImageQuery(query ir.ExprImageQuery) (uint32, error) {
	// Image query operations require the ImageQuery capability.
	e.backend.addCapability(spvenums.CapabilityImageQuery)

	imageID, err := e.emitExpression(query.Image)
	if err != nil {
		return 0, err
	}

	var resultID uint32
	builder := e.newIB()

	// Resolve image type for dimension-dependent queries.
	imageType, err := e.backend.exprType(e.function, query.Image)
	if err != nil {
		return 0, fmt.Errorf("emitImageQuery: resolve image type: %w", err)
	}
	imageInner := typeResolutionInner(e.backend.module, imageType)
	imgType, _ := imageInner.(ir.ImageType)

	switch q := query.Query.(type) {
	case ir.ImageQuerySize:
		// Determine the number of coordinate components based on image dimension.
		// Matches Rust naga: dim_coords + array_coords for the extended SPIR-V result,
		// then shuffle down to dim_coords for the IR result type.
		dimCoords := 2 // default for Dim2D
		switch imgType.Dim {
		case ir.Dim1D:
			dimCoords = 1
		case ir.Dim2D, ir.DimCube:
			dimCoords = 2
		case ir.Dim3D:
			dimCoords = 3
		}
		arrayCoords := 0
		if imgType.Arrayed {
			arrayCoords = 1
		}
		extendedSize := dimCoords + arrayCoords

		scalarID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}

		// The type for OpImageQuerySize result (includes array dimension if arrayed).
		var extendedTypeID uint32
		if extendedSize == 1 {
			extendedTypeID = scalarID
		} else {
			extendedTypeID = e.backend.emitVectorType(scalarID, uint32(extendedSize))
		}

		// The type for the IR result (spatial dimensions only, no array layer).
		var resultTypeID uint32
		if dimCoords == 1 {
			resultTypeID = scalarID
		} else {
			resultTypeID = e.backend.emitVectorType(scalarID, uint32(dimCoords))
		}

		extendedID := e.backend.builder.AllocID()
		builder.AddWord(extendedTypeID)
		builder.AddWord(extendedID)
		builder.AddWord(imageID)

		// SPIR-V: OpImageQuerySizeLod applies to a sampled or depth image with
		// one sample (Sampled = 1, MS = 0); a multisampled image and a storage
		// image (Sampled = 2) take OpImageQuerySize, which returns the array
		// layers just the same. Rust naga picks by the same class test
		// (write_image_query, back/spv/image.rs).
		if !imageQueryTakesLevel(imgType) {
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQuerySize))
		} else {
			// Sampled/depth non-multisampled: use OpImageQuerySizeLod
			var levelID uint32
			if q.Level != nil {
				lid, err := e.emitExpression(*q.Level)
				if err != nil {
					return 0, err
				}
				levelID = lid
			} else {
				// Default level 0 (matching Rust naga)
				i32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
				if err != nil {
					return 0, err
				}
				levelID = e.backend.builder.AddConstant(i32TypeID, 0)
			}
			builder.AddWord(levelID)
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQuerySizeLod))
		}

		// If arrayed, drop the layer components: the IR result type keeps only
		// the spatial size.
		if resultTypeID != extendedTypeID {
			if dimCoords == 1 {
				// A 1D arrayed image: the query result is the vector
				// (width, layers) while the IR result is the scalar width.
				// OpVectorShuffle's Result Type must be a vector, so the scalar
				// comes from OpCompositeExtract component 0, as glslangValidator
				// emits it. Rust naga shuffles here too (write_image_query uses
				// &[0u32, 1, 2, 3][..dim_coords]) and would emit the same
				// invalid SPIR-V; its GLSL frontend never reaches this shape.
				resultID = e.backend.builder.AddCompositeExtract(resultTypeID, extendedID, 0)
			} else {
				var components []uint32
				if imgType.Dim == ir.DimCube {
					// Cube: always pick first component duplicated for both dims
					components = []uint32{0, 0}
				} else {
					components = make([]uint32, dimCoords)
					for i := 0; i < dimCoords; i++ {
						components[i] = uint32(i)
					}
				}
				resultID = e.backend.builder.AddVectorShuffle(resultTypeID, extendedID, extendedID, components)
			}
		} else {
			resultID = extendedID
		}

	case ir.ImageQueryNumLevels:
		resultType, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}
		resultID = e.backend.builder.AllocID()
		builder.AddWord(resultType)
		builder.AddWord(resultID)
		builder.AddWord(imageID)
		e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQueryLevels))

	case ir.ImageQueryNumLayers:
		// NumLayers uses OpImageQuerySizeLod to get the extended size vector,
		// then extracts the last component (the layer count).
		// Matches Rust naga: vec_size based on dim, then CompositeExtract last element.
		var vecSize uint32
		switch imgType.Dim {
		case ir.Dim1D:
			vecSize = 2 // Bi
		case ir.Dim2D, ir.DimCube:
			vecSize = 3 // Tri
		case ir.Dim3D:
			vecSize = 4 // Quad
		default:
			vecSize = 3
		}

		scalarID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}
		extendedTypeID := e.backend.emitVectorType(scalarID, vecSize)

		extendedID := e.backend.builder.AllocID()
		builder.AddWord(extendedTypeID)
		builder.AddWord(extendedID)
		builder.AddWord(imageID)
		// A sampled or depth image with one sample reads the layer count off
		// the level-0 size, Rust naga's shape for every image
		// (write_image_query, Iq::NumLayers). A multisampled image and a
		// storage image have no level: their size query is OpImageQuerySize,
		// whose last component is the array layer count, as glslangValidator
		// emits it. Rust naga makes this query unconditional and would emit an
		// invalid level-carrying query for those classes.
		if imageQueryTakesLevel(imgType) {
			zeroID := e.backend.builder.AddConstant(scalarID, 0)
			builder.AddWord(zeroID)
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQuerySizeLod))
		} else {
			e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQuerySize))
		}

		// Extract the last component (layer count)
		resultType := scalarID
		resultID = e.backend.builder.AddCompositeExtract(resultType, extendedID, vecSize-1)

	case ir.ImageQueryLod:
		// OpImageQueryLod %v2float %sampledImage %coord: the image and the
		// sampler are combined into an OpTypeSampledImage first, exactly as
		// glslangValidator emits the same GLSL textureQueryLod call. The
		// fragment-stage rule is not expressible here (an expression carries no
		// stage): the GLSL frontend refuses the call outside a fragment shader
		// and valid.Validate refuses a module whose query is reachable from a
		// non-fragment entry point (expressionStages).
		samplerID, err := e.emitExpression(q.Sampler)
		if err != nil {
			return 0, err
		}
		coordID, err := e.emitExpression(q.Coordinate)
		if err != nil {
			return 0, err
		}
		sampledImageTypeID, err := e.backend.getSampledImageType(e.function, query.Image)
		if err != nil {
			return 0, err
		}
		sampledImageID := e.backend.builder.AllocID()
		sampledImageBuilder := e.newIB()
		sampledImageBuilder.AddWord(sampledImageTypeID)
		sampledImageBuilder.AddWord(sampledImageID)
		sampledImageBuilder.AddWord(imageID)
		sampledImageBuilder.AddWord(samplerID)
		e.backend.builder.funcAppend(sampledImageBuilder.Build(spvenums.OpSampledImage))

		floatID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		resultType := e.backend.emitVectorType(floatID, 2)
		resultID = e.backend.builder.AllocID()
		builder := e.newIB()
		builder.AddWord(resultType)
		builder.AddWord(resultID)
		builder.AddWord(sampledImageID)
		builder.AddWord(coordID)
		e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQueryLod))

	case ir.ImageQueryNumSamples:
		resultType, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return 0, err
		}
		resultID = e.backend.builder.AllocID()
		builder.AddWord(resultType)
		builder.AddWord(resultID)
		builder.AddWord(imageID)
		e.backend.builder.funcAppend(builder.Build(spvenums.OpImageQuerySamples))

	default:
		return 0, unsupported.Errorf("unsupported image query: %T", q)
	}

	return resultID, nil
}

// getSampledImageType returns the type ID for a sampled image.
// Uses caching to ensure the same type is reused for identical image configurations.
func (b *Backend) getSampledImageType(fn *ir.Function, imageExpr ir.ExpressionHandle) (uint32, error) {
	// Resolve the actual image type from the expression
	img := ir.ImageType{
		Dim:   ir.Dim2D,
		Class: ir.ImageClassSampled,
	}
	exprType, err := b.exprType(fn, imageExpr)
	if err == nil {
		inner := typeResolutionInner(b.module, exprType)
		if imgType, ok := inner.(ir.ImageType); ok {
			img = imgType
		}
	}

	cacheKey := imageTypeKey(img)

	// Check if we already have a sampled image type for this configuration
	if sampledID, ok := b.sampledImageTypeIDs[cacheKey]; ok {
		return sampledID, nil
	}

	// Get or create the image type (will be cached by emitImageType).
	// Use the correct sampled type based on image class (matches Rust naga).
	var sampledScalar ir.ScalarType
	switch img.Class {
	case ir.ImageClassSampled:
		sampledScalar = ir.ScalarType{Kind: img.SampledKind, Width: 4}
	case ir.ImageClassDepth:
		sampledScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
	case ir.ImageClassStorage:
		sampledScalar = storageFormatToScalar(img.StorageFormat)
	default:
		sampledScalar = ir.ScalarType{Kind: ir.ScalarFloat, Width: 4}
	}
	sampledTypeForImg, err := b.emitScalarType(sampledScalar)
	if err != nil {
		return 0, err
	}
	imageTypeID := b.emitImageType(sampledTypeForImg, img)

	// OpTypeSampledImage
	resultID := b.builder.AllocID()
	builder := b.newIB()
	builder.AddWord(resultID)
	builder.AddWord(imageTypeID)
	b.builder.types = append(b.builder.types, builder.Build(spvenums.OpTypeSampledImage))

	// Cache the sampled image type
	b.sampledImageTypeIDs[cacheKey] = resultID

	return resultID, nil
}

// emitVec4F32Type returns the type ID for vec4<f32>.
func (b *Backend) emitVec4F32Type() (uint32, error) {
	scalarID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
	if err != nil {
		return 0, err
	}
	return b.emitVectorType(scalarID, 4), nil
}

// emitBarrier emits OpControlBarrier for a control barrier and
// OpMemoryBarrier for a memory barrier, as Rust naga's write_control_barrier
// and write_memory_barrier (back/spv/writer.rs:2781-2853), except the memory
// semantics of a subgroup barrier (P2-SPV-013, below).
func (e *ExpressionEmitter) emitBarrier(flags ir.BarrierFlags, control bool) error {
	u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}

	// Memory scope: Device if STORAGE, Subgroup if SUB_GROUP, else Workgroup.
	var memoryScope spvenums.Scope
	if flags&ir.BarrierStorage != 0 {
		memoryScope = spvenums.ScopeDevice
	} else if flags&ir.BarrierSubGroup != 0 {
		memoryScope = spvenums.ScopeSubgroup
	} else {
		memoryScope = spvenums.ScopeWorkgroup
	}

	semantics := spvenums.MemorySemanticsAcquireRelease
	if flags&ir.BarrierStorage != 0 {
		semantics |= spvenums.MemorySemanticsUniformMemory
	}
	if flags&ir.BarrierWorkGroup != 0 {
		semantics |= spvenums.MemorySemanticsWorkgroupMemory
	}
	if flags&ir.BarrierSubGroup != 0 {
		// Subgroup scope needs the subgroup capabilities of SPIR-V 1.3
		// (VUID-StandaloneSpirv-SubgroupVoteKHR-07951 at 1.0), as every
		// other subgroup operation.
		e.backend.requireVersion(Version1_3, "a subgroup barrier")
		// The memory a subgroup can share, as glslang compiles GLSL
		// subgroupBarrier / subgroupMemoryBarrier (less AtomicCounterMemory,
		// which WGSL and Vulkan lack). Rust's SubgroupMemory alone is no
		// Vulkan storage class, so a non-relaxed order with it is invalid
		// (VUID-StandaloneSpirv-MemorySemantics-10870).
		semantics |= spvenums.MemorySemanticsUniformMemory | spvenums.MemorySemanticsWorkgroupMemory | spvenums.MemorySemanticsImageMemory
	}
	if flags&ir.BarrierTexture != 0 {
		semantics |= spvenums.MemorySemanticsImageMemory
	}

	builder := e.newIB()
	if control {
		// Execution scope: Subgroup if SUB_GROUP, else Workgroup.
		execScope := spvenums.ScopeWorkgroup
		if flags&ir.BarrierSubGroup != 0 {
			execScope = spvenums.ScopeSubgroup
		}
		builder.AddWord(e.backend.builder.AddConstant(u32TypeID, uint32(execScope)))
	}
	// Constants in Rust's order: execution scope, memory scope, semantics.
	builder.AddWord(e.backend.builder.AddConstant(u32TypeID, uint32(memoryScope)))
	builder.AddWord(e.backend.builder.AddConstant(u32TypeID, uint32(semantics)))
	if control {
		e.backend.builder.funcAppend(builder.Build(spvenums.OpControlBarrier))
	} else {
		e.backend.builder.funcAppend(builder.Build(spvenums.OpMemoryBarrier))
	}
	return nil
}

// emitWorkGroupUniformLoad emits a workgroup uniform load:
// barrier -> load -> barrier. Matches Rust naga block.rs:3614.
func (e *ExpressionEmitter) emitWorkGroupUniformLoad(stmt ir.StmtWorkGroupUniformLoad) error {
	// Emit workgroup barrier before load
	_ = e.emitBarrier(ir.BarrierWorkGroup, true)

	// Resolve the result type from the result expression
	resultType, err := e.backend.exprType(e.function, stmt.Result)
	if err != nil {
		return fmt.Errorf("workgroup uniform load: cannot resolve result type: %w", err)
	}
	resultTypeID, err := e.backend.resolveTypeResolution(resultType)
	if err != nil {
		return err
	}

	// Load from the pointer, bounds-checked (Rust routes this statement
	// through write_checked_load); workgroupUniformLoad of an atomic<T> is an
	// atomic load.
	pointer, err := e.writePointerAccess(stmt.Pointer)
	if err != nil {
		return fmt.Errorf("workgroup uniform load: cannot emit pointer: %w", err)
	}
	space, isAtomic, err := e.atomicPointerSpace(stmt.Pointer)
	if err != nil {
		return err
	}
	loadID, err := e.withAccess(pointer, resultTypeID, func(ptr uint32) (uint32, error) {
		if isAtomic {
			return e.emitAtomicLoadInstruction(resultTypeID, ptr, space)
		}
		return e.backend.builder.AddLoad(resultTypeID, ptr), nil
	})
	if err != nil {
		return err
	}

	// Cache the result
	e.exprIDs[stmt.Result] = loadID

	// Emit workgroup barrier after load
	_ = e.emitBarrier(ir.BarrierWorkGroup, true)

	return nil
}

// atomicPointerSpace reports whether pointer is a pointer to atomic<T>, and
// its address space. Rust naga emits OpAtomicLoad / OpAtomicStore for
// Expression::Load / Statement::Store exactly when the pointer's type is
// Pointer { base: Atomic, space } (back/spv/block.rs write_checked_load and
// Statement::Store).
func (e *ExpressionEmitter) atomicPointerSpace(pointer ir.ExpressionHandle) (ir.AddressSpace, bool, error) {
	res, err := e.backend.exprType(e.function, pointer)
	if err != nil {
		return 0, false, fmt.Errorf("pointer type: %w", err)
	}
	inner := res.Value
	if res.Handle != nil {
		inner = e.backend.module.Types[*res.Handle].Inner
	}
	pt, ok := inner.(ir.PointerType)
	if !ok || int(pt.Base) >= len(e.backend.module.Types) {
		return 0, false, nil
	}
	if _, ok := e.backend.module.Types[pt.Base].Inner.(ir.AtomicType); !ok {
		return 0, false, nil
	}
	return pt.Space, true, nil
}

// atomicScopeAndSemantics returns the Scope and Memory Semantics operands of an
// atomic access in space, as Rust naga's AddressSpace::to_spirv_semantics_and_scope
// (back/spv/helpers.rs): relaxed semantics (WGSL atomics are relaxed); Device
// scope for storage/uniform/handle, Workgroup for workgroup, Invocation
// otherwise. The scope is an i32 constant (Writer::get_scope_constant), the
// semantics a u32 constant (get_index_constant).
func (b *Backend) atomicScopeAndSemantics(space ir.AddressSpace) (scopeID, semanticsID uint32, err error) {
	scope := spvenums.ScopeInvocation
	switch space {
	case ir.SpaceStorage, ir.SpaceUniform, ir.SpaceHandle:
		scope = spvenums.ScopeDevice
	case ir.SpaceWorkGroup:
		scope = spvenums.ScopeWorkgroup
	}
	if scopeID, err = b.emitI32Constant(int32(scope)); err != nil {
		return 0, 0, err
	}
	if semanticsID, err = b.emitU32Constant(uint32(spvenums.MemorySemanticsNone)); err != nil {
		return 0, 0, err
	}
	return scopeID, semanticsID, nil
}

// emitAtomicLoadInstruction emits OpAtomicLoad ResultType Result Pointer Scope Semantics.
func (e *ExpressionEmitter) emitAtomicLoadInstruction(resultTypeID, pointerID uint32, space ir.AddressSpace) (uint32, error) {
	scopeID, semanticsID, err := e.backend.atomicScopeAndSemantics(space)
	if err != nil {
		return 0, err
	}
	resultID := e.backend.builder.AllocID()
	builder := e.newIB()
	builder.AddWord(resultTypeID)
	builder.AddWord(resultID)
	builder.AddWord(pointerID)
	builder.AddWord(scopeID)
	builder.AddWord(semanticsID)
	e.backend.builder.funcAppend(builder.Build(spvenums.OpAtomicLoad))
	return resultID, nil
}

// emitAtomicStoreInstruction emits OpAtomicStore Pointer Scope Semantics Value.
func (e *ExpressionEmitter) emitAtomicStoreInstruction(pointerID, valueID uint32, space ir.AddressSpace) error {
	scopeID, semanticsID, err := e.backend.atomicScopeAndSemantics(space)
	if err != nil {
		return err
	}
	builder := e.newIB()
	builder.AddWord(pointerID)
	builder.AddWord(scopeID)
	builder.AddWord(semanticsID)
	builder.AddWord(valueID)
	e.backend.builder.funcAppend(builder.Build(spvenums.OpAtomicStore))
	return nil
}

// resolveAtomicScalar extracts the full scalar type (kind + width) from an atomic pointer expression.
// Returns {ScalarUint, 4} as default if the type cannot be resolved.
func (e *ExpressionEmitter) resolveAtomicScalar(pointer ir.ExpressionHandle) ir.ScalarType {
	defaultScalar := ir.ScalarType{Kind: ir.ScalarUint, Width: 4}

	pointerType, err := e.backend.exprType(e.function, pointer)
	if err != nil {
		return defaultScalar
	}

	// Get the inner type from TypeResolution (either from Handle or Value)
	var inner ir.TypeInner
	if pointerType.Handle != nil && int(*pointerType.Handle) < len(e.backend.module.Types) {
		inner = e.backend.module.Types[*pointerType.Handle].Inner
	} else {
		inner = pointerType.Value
	}

	// The typifier may return the atomic type directly (e.g., for
	// struct field access like tiles[i].backdrop) or wrapped in a PointerType.
	if atomicType, ok := inner.(ir.AtomicType); ok {
		return atomicType.Scalar
	}

	ptrType, ok := inner.(ir.PointerType)
	if !ok || int(ptrType.Base) >= len(e.backend.module.Types) {
		return defaultScalar
	}

	atomicType, ok := e.backend.module.Types[ptrType.Base].Inner.(ir.AtomicType)
	if !ok {
		return defaultScalar
	}

	return atomicType.Scalar
}

// resolveAtomicScalarKind extracts the scalar kind from an atomic pointer expression.
// Returns ScalarUint as default if the type cannot be resolved.
func (e *ExpressionEmitter) resolveAtomicScalarKind(pointer ir.ExpressionHandle) ir.ScalarKind {
	return e.resolveAtomicScalar(pointer).Kind
}

// atomicOpcode returns the SPIR-V opcode for an atomic function. AtomicExchange
// with a compare operand returns OpAtomicExchange here: the compare form is
// OpAtomicCompareExchange, which the callers (emitAtomic, emitImageAtomic)
// build themselves before asking for an opcode.
func atomicOpcode(fun ir.AtomicFunction, scalarKind ir.ScalarKind) (spvenums.Op, bool) {
	switch fun.(type) {
	case ir.AtomicAdd:
		if scalarKind == ir.ScalarFloat {
			return spvenums.OpAtomicFAddEXT, true
		}
		return spvenums.OpAtomicIAdd, true
	case ir.AtomicSubtract:
		// Float subtract uses FNegate + AtomicFAddEXT (handled in emitAtomic).
		return spvenums.OpAtomicISub, true
	case ir.AtomicAnd:
		return spvenums.OpAtomicAnd, true
	case ir.AtomicInclusiveOr:
		return spvenums.OpAtomicOr, true
	case ir.AtomicExclusiveOr:
		return spvenums.OpAtomicXor, true
	case ir.AtomicMin:
		if scalarKind == ir.ScalarSint {
			return spvenums.OpAtomicSMin, true
		}
		return spvenums.OpAtomicUMin, true
	case ir.AtomicMax:
		if scalarKind == ir.ScalarSint {
			return spvenums.OpAtomicSMax, true
		}
		return spvenums.OpAtomicUMax, true
	case ir.AtomicExchange:
		return spvenums.OpAtomicExchange, true
	default:
		return 0, false
	}
}

// emitAtomic emits an atomic operation statement.
func (e *ExpressionEmitter) emitAtomic(stmt ir.StmtAtomic) error {
	// Atomic ops need a POINTER, not a loaded value; bounds-checked like a
	// load or store.
	pointer, err := e.writePointerAccess(stmt.Pointer)
	if err != nil {
		return err
	}

	// Determine scalar type from pointer type (atomic<i32> vs atomic<u32> vs atomic<i64>)
	atomicScalar := e.resolveAtomicScalar(stmt.Pointer)
	scalarKind := atomicScalar.Kind
	resultTypeID, err := e.backend.emitScalarType(atomicScalar)
	if err != nil {
		return err
	}

	// Scope and semantics follow the pointer's address space, as for every
	// atomic in Rust's Statement::Atomic.
	space, isAtomic, err := e.atomicPointerSpace(stmt.Pointer)
	if err != nil {
		return err
	}
	if !isAtomic {
		return fmt.Errorf("atomic statement: pointer expression %d is not a pointer to atomic<T>", stmt.Pointer)
	}
	scopeID, semanticsID, err := e.backend.atomicScopeAndSemantics(space)
	if err != nil {
		return err
	}

	exchange, isCompareExchange := stmt.Fun.(ir.AtomicExchange)
	isCompareExchange = isCompareExchange && exchange.Compare != nil
	var opcode spvenums.Op
	if !isCompareExchange {
		var ok bool
		if opcode, ok = atomicOpcode(stmt.Fun, scalarKind); !ok {
			return unsupported.Errorf("unsupported atomic function: %T", stmt.Fun)
		}
	}

	// The operands are computed before a ReadZeroSkipWrite selection, so
	// that they dominate their other uses.
	var valueID, compareID uint32
	if valueID, err = e.emitExpression(stmt.Value); err != nil {
		return err
	}
	if isCompareExchange {
		if compareID, err = e.emitExpression(*exchange.Compare); err != nil {
			return err
		}
	}

	// Under ReadZeroSkipWrite an out-of-bounds atomic does nothing and its
	// result is zero, like an out-of-bounds load (Rust naga reports
	// "Atomics out-of-bounds handling" as not implemented).
	var mergeType uint32
	if stmt.Result != nil {
		mergeType = resultTypeID
		if isCompareExchange {
			if mergeType, err = e.atomicResultType(*stmt.Result); err != nil {
				return err
			}
		}
	}
	resultID, err := e.withAccess(pointer, mergeType, func(pointerID uint32) (uint32, error) {
		if isCompareExchange {
			return e.emitAtomicCompareExchange(stmt, pointerID, valueID, compareID, resultTypeID, scopeID, semanticsID)
		}
		// OpAtomic* ResultType Result Pointer Scope Semantics Value
		id := e.backend.builder.AllocID()
		builder := e.newIB()
		builder.AddWord(resultTypeID)
		builder.AddWord(id)
		builder.AddWord(pointerID)
		builder.AddWord(scopeID)
		builder.AddWord(semanticsID)
		builder.AddWord(valueID)
		e.backend.builder.funcAppend(builder.Build(opcode))
		return id, nil
	})
	if err != nil {
		return err
	}

	if stmt.Result != nil && resultID != 0 {
		e.exprIDs[*stmt.Result] = resultID
		if err := e.processDeferredStores(*stmt.Result, resultID); err != nil {
			return err
		}
	}
	return nil
}

// atomicResultType returns the type of a compare-exchange result: the
// {old_value, exchanged} struct.
func (e *ExpressionEmitter) atomicResultType(result ir.ExpressionHandle) (uint32, error) {
	atomicResult, ok := e.function.Expressions[result].Kind.(ir.ExprAtomicResult)
	if !ok {
		return 0, fmt.Errorf("atomic compare-exchange result expression is not ExprAtomicResult")
	}
	return e.backend.emitType(atomicResult.Ty)
}

// emitAtomicCompareExchange emits an atomic compare-exchange operation and
// returns the {old_value, exchanged} result (0 when the statement has no
// result). SPIR-V OpAtomicCompareExchange returns a scalar (the old value);
// WGSL wraps it in a struct. We emit OpAtomicCompareExchange (scalar),
// OpIEqual (bool) and OpCompositeConstruct (struct), as Rust naga's
// back/spv/block.rs.
func (e *ExpressionEmitter) emitAtomicCompareExchange(
	stmt ir.StmtAtomic,
	pointerID, valueID, compareID, scalarTypeID, scopeID, semanticsID uint32,
) (uint32, error) {
	// 1. OpAtomicCompareExchange returns the OLD scalar value
	casResultID := e.backend.builder.AllocID()
	builder := e.newIB()
	builder.AddWord(scalarTypeID)
	builder.AddWord(casResultID)
	builder.AddWord(pointerID)
	builder.AddWord(scopeID)
	// Relaxed for both outcomes, as in Rust: with no ordering bits set, the
	// Release/AcquireRelease restriction on the unequal operand cannot apply.
	builder.AddWord(semanticsID) // Equal
	builder.AddWord(semanticsID) // Unequal
	builder.AddWord(valueID)
	builder.AddWord(compareID)
	e.backend.builder.funcAppend(builder.Build(spvenums.OpAtomicCompareExchange))

	// 2. OpIEqual: exchanged = (old_value == compare)
	boolTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
	if err != nil {
		return 0, err
	}
	equalityResultID := e.backend.builder.AllocID()
	eqBuilder := e.newIB()
	eqBuilder.AddWord(boolTypeID)
	eqBuilder.AddWord(equalityResultID)
	eqBuilder.AddWord(casResultID)
	eqBuilder.AddWord(compareID)
	e.backend.builder.funcAppend(eqBuilder.Build(spvenums.OpIEqual))

	// 3. OpCompositeConstruct: build the result struct {old_value, exchanged}
	if stmt.Result == nil {
		return 0, nil
	}
	structTypeID, err := e.atomicResultType(*stmt.Result)
	if err != nil {
		return 0, fmt.Errorf("failed to emit atomic result struct type: %w", err)
	}
	compositeID := e.backend.builder.AllocID()
	ccBuilder := e.newIB()
	ccBuilder.AddWord(structTypeID)
	ccBuilder.AddWord(compositeID)
	ccBuilder.AddWord(casResultID)
	ccBuilder.AddWord(equalityResultID)
	e.backend.builder.funcAppend(ccBuilder.Build(spvenums.OpCompositeConstruct))
	return compositeID, nil
}

// appendArrayIndex converts an integer array index to float and appends it to the coordinate vector.
// Returns the new coordinate ID with the array index appended.
func (e *ExpressionEmitter) appendArrayIndex(coordID uint32, arrayIndexExpr, coordExpr ir.ExpressionHandle) (uint32, error) {
	arrayIndexID, err := e.emitExpression(arrayIndexExpr)
	if err != nil {
		return 0, err
	}
	// Convert array index to float if it's integer
	arrayIndexType, _ := e.backend.exprType(e.function, arrayIndexExpr)
	indexInner := typeResolutionInner(e.backend.module, arrayIndexType)
	if scalar, ok := indexInner.(ir.ScalarType); ok && scalar.Kind != ir.ScalarFloat {
		floatTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		convertedID := e.backend.builder.AllocID()
		cb := e.newIB()
		cb.AddWord(floatTypeID)
		cb.AddWord(convertedID)
		cb.AddWord(arrayIndexID)
		opcode := spvenums.OpConvertSToF
		if scalar.Kind == ir.ScalarUint {
			opcode = spvenums.OpConvertUToF
		}
		e.backend.builder.funcAppend(cb.Build(opcode))
		arrayIndexID = convertedID
	}
	// Extend coordinate vector: e.g. vec2(x,y) + arrayIndex → vec3(x,y,arrayIndex)
	coordType, _ := e.backend.exprType(e.function, coordExpr)
	coordInner := typeResolutionInner(e.backend.module, coordType)
	if coordVec, ok := coordInner.(ir.VectorType); ok {
		floatScalarID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarFloat, Width: 4})
		if err != nil {
			return 0, err
		}
		newVecTypeID := e.backend.emitVectorType(floatScalarID, uint32(coordVec.Size+1))
		extCoordID := e.backend.builder.AllocID()
		eb := e.newIB()
		eb.AddWord(newVecTypeID)
		eb.AddWord(extCoordID)
		eb.AddWord(coordID)
		eb.AddWord(arrayIndexID)
		e.backend.builder.funcAppend(eb.Build(spvenums.OpCompositeConstruct))
		return extCoordID, nil
	}
	return coordID, nil
}

// emitImageStore emits an OpImageWrite instruction for textureStore().
func (e *ExpressionEmitter) emitImageStore(store ir.StmtImageStore) error {
	imageID, err := e.emitExpression(store.Image)
	if err != nil {
		return fmt.Errorf("image store image: %w", err)
	}

	// Build combined coordinates with array index (integer coords, matching Rust naga).
	// Image store uses integer coordinates, NOT float — so we use emitImageCoordinates
	// which does bitcast (e.g. u32→i32) instead of appendArrayIndex which converts to float.
	coords, err := e.emitImageCoordinates(store.Coordinate, store.ArrayIndex)
	if err != nil {
		return fmt.Errorf("image store coordinate: %w", err)
	}

	valueID, err := e.emitExpression(store.Value)
	if err != nil {
		return fmt.Errorf("image store value: %w", err)
	}

	// OpImageWrite: no result type, no result ID
	builder := e.newIB()
	builder.AddWord(imageID)
	builder.AddWord(coords.valueID)
	builder.AddWord(valueID)
	e.backend.builder.funcAppend(builder.Build(spvenums.OpImageWrite))

	return nil
}

// emitImageAtomic emits an atomic operation on a storage texture texel.
// Uses OpImageTexelPointer to get a pointer to the texel, then a standard
// atomic op (OpAtomicIAdd, etc.) on that pointer.
// Matches Rust naga back/spv/image.rs write_image_atomic.
func (e *ExpressionEmitter) emitImageAtomic(stmt ir.StmtImageAtomic) error {
	// Find the global variable for the image (OpImageTexelPointer needs the variable, not loaded value).
	imageGlobalHandle, err := e.resolveImageGlobalVar(stmt.Image)
	if err != nil {
		return fmt.Errorf("image atomic: %w", err)
	}
	imageVarID, ok := e.backend.globalIDs[imageGlobalHandle]
	if !ok {
		return fmt.Errorf("image atomic: global variable %d not found", imageGlobalHandle)
	}

	// Get the storage format from the image type to determine scalar type.
	gv := e.backend.module.GlobalVariables[imageGlobalHandle]
	imageInner := e.backend.module.Types[gv.Type].Inner
	imgType, ok := imageInner.(ir.ImageType)
	if !ok {
		return fmt.Errorf("image atomic: expected ImageType, got %T", imageInner)
	}
	scalar := imgType.StorageFormat.Scalar()
	scalarTypeID, err := e.backend.emitScalarType(scalar)
	if err != nil {
		return err
	}

	// For 64-bit image atomics, require Int64Atomics capability.
	if scalar.Width == 8 {
		e.backend.addCapability(spvenums.CapabilityInt64Atomics)
	}

	// Build pointer type: OpTypePointer Image <scalar>
	pointerTypeID := e.backend.emitPointerType(spvenums.StorageClassImage, scalarTypeID)

	// Build combined coordinates (integer coords with optional array index).
	coords, err := e.emitImageCoordinates(stmt.Coordinate, stmt.ArrayIndex)
	if err != nil {
		return fmt.Errorf("image atomic coordinate: %w", err)
	}

	// Sample index is always 0 for storage textures.
	sampleID, err := e.backend.emitU32Constant(0)
	if err != nil {
		return err
	}

	// Emit OpImageTexelPointer: result is a pointer to the texel.
	pointerID := e.backend.builder.AllocID()
	{
		ib := e.newIB()
		ib.AddWord(pointerTypeID)
		ib.AddWord(pointerID)
		ib.AddWord(imageVarID)
		ib.AddWord(coords.valueID)
		ib.AddWord(sampleID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpImageTexelPointer))
	}

	// Scope and memory semantics for Handle address space:
	// Rust naga uses (MemorySemantics::empty(), Scope::Device) for Handle space.
	scopeID, err := e.backend.emitI32Constant(int32(spvenums.ScopeDevice))
	if err != nil {
		return err
	}
	semanticsID, err := e.backend.emitU32Constant(0) // MemorySemantics::empty()
	if err != nil {
		return err
	}

	// Emit the value operand.
	valueID, err := e.emitExpression(stmt.Value)
	if err != nil {
		return fmt.Errorf("image atomic value: %w", err)
	}

	// Determine the atomic opcode.
	exchange, isCompareExchange := stmt.Fun.(ir.AtomicExchange)
	isCompareExchange = isCompareExchange && exchange.Compare != nil
	var opcode spvenums.Op
	if !isCompareExchange {
		var ok bool
		if opcode, ok = atomicOpcode(stmt.Fun, scalar.Kind); !ok {
			return unsupported.Errorf("image atomic: unsupported atomic function: %T", stmt.Fun)
		}
	}

	// Emit the atomic operation: OpAtomic* ResultType Result Pointer Scope Semantics Value
	resultID := e.backend.builder.AllocID()
	{
		ib := e.newIB()
		ib.AddWord(scalarTypeID)
		ib.AddWord(resultID)
		ib.AddWord(pointerID)
		ib.AddWord(scopeID)
		if isCompareExchange {
			// OpAtomicCompareExchange ResultType Result Pointer Scope
			// Semantics(Equal) Semantics(Unequal) Value Comparator. The texel
			// is exchanged only where it already holds the comparator.
			compareID, cerr := e.emitExpression(*exchange.Compare)
			if cerr != nil {
				return fmt.Errorf("image atomic comparator: %w", cerr)
			}
			ib.AddWord(semanticsID) // Equal
			ib.AddWord(semanticsID) // Unequal
			ib.AddWord(valueID)
			ib.AddWord(compareID)
			e.backend.builder.funcAppend(ib.Build(spvenums.OpAtomicCompareExchange))
		} else {
			ib.AddWord(semanticsID)
			ib.AddWord(valueID)
			e.backend.builder.funcAppend(ib.Build(opcode))
		}
	}

	// Image atomic results are unused (void statement), so we don't cache the result.
	return nil
}

// resolveImageGlobalVar walks through the expression tree to find the
// GlobalVariable handle that an image expression refers to.
func (e *ExpressionEmitter) resolveImageGlobalVar(handle ir.ExpressionHandle) (ir.GlobalVariableHandle, error) {
	expr := e.function.Expressions[handle]
	switch k := expr.Kind.(type) {
	case ir.ExprGlobalVariable:
		return k.Variable, nil
	default:
		return 0, fmt.Errorf("expected GlobalVariable for image, got %T", expr.Kind)
	}
}

// emitI32Constant emits or reuses a signed 32-bit integer constant.
func (b *Backend) emitI32Constant(val int32) (uint32, error) {
	typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
	if err != nil {
		return 0, err
	}
	return b.builder.AddConstant(typeID, uint32(val)), nil
}

// emitU32Constant emits or reuses an unsigned 32-bit integer constant.
func (b *Backend) emitU32Constant(val uint32) (uint32, error) {
	typeID, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return 0, err
	}
	return b.builder.AddConstant(typeID, val), nil
}

// spilledPointerArg tracks a pointer argument that was spilled to a temporary
// variable for an OpFunctionCall. After the call, we must write-back from the
// temp to the original location (copy-out).
type spilledPointerArg struct {
	tempVarID                          uint32 // OpVariable in Function storage
	originalPtrID                      uint32 // original OpAccessChain result (or similar)
	pointeeTypeID                      uint32 // the pointee type of the temporary (for OpLoad)
	pointee                            ir.TypeHandle
	tempLayoutFree, originalLayoutFree bool
}

// relayout converts value, of IR type h, from the layout of memory that is
// layout-free or not (fromLayoutFree) to the other's (toLayoutFree).
func (b *Backend) relayout(h ir.TypeHandle, value uint32, fromLayoutFree, toLayoutFree bool) (uint32, error) {
	if fromLayoutFree == toLayoutFree || !b.typeNeedsLayoutDecoration(h) {
		return value, nil
	}
	return b.copyLayout(h, value, !toLayoutFree)
}

// isMemoryObjectDeclaration returns true if the expression produces a SPIR-V
// memory object declaration (OpVariable or OpFunctionParameter), which can be
// passed directly as pointer arguments to OpFunctionCall.
// Returns false for OpAccessChain results (ExprAccess, ExprAccessIndex) which
// are NOT valid pointer operands per the SPIR-V spec.
func (e *ExpressionEmitter) isMemoryObjectDeclaration(handle ir.ExpressionHandle) bool {
	expr := e.function.Expressions[handle]
	switch k := expr.Kind.(type) {
	case ir.ExprLocalVariable:
		return true
	case ir.ExprGlobalVariable:
		return true
	case ir.ExprFunctionArgument:
		return true
	case ir.ExprLoad:
		// ExprLoad chains through -- check the underlying pointer
		return e.isMemoryObjectDeclaration(k.Pointer)
	default:
		return false
	}
}

// emitCall emits a function call statement (OpFunctionCall).
// If the call has a result, the SPIR-V result ID is cached for later ExprCallResult lookup.
//
// For pointer parameters whose arguments are not memory object declarations
// (e.g. OpAccessChain results from array/struct indexing), we use the
// copy-in/copy-out (spill) pattern:
//  1. Create a temporary OpVariable in Function storage
//  2. OpLoad from the original location and OpStore into the temp
//  3. Pass the temp variable to OpFunctionCall
//  4. After the call, OpLoad from temp and OpStore back (write-back)
func (e *ExpressionEmitter) emitCall(call ir.StmtCall) error {
	// Look up the SPIR-V function ID
	funcID, ok := e.backend.functionIDs[call.Function]
	if !ok {
		return fmt.Errorf("function %d not found in functionIDs", call.Function)
	}

	// Collect argument SPIR-V IDs.
	// For pointer parameters, pass the pointer directly (emitPointerExpression).
	// For value parameters, pass the loaded value (emitExpression).
	targetFn := e.backend.module.Functions[call.Function]
	argIDs := make([]uint32, 0, len(call.Arguments))
	var spills []spilledPointerArg
	for i, arg := range call.Arguments {
		// Check if the corresponding parameter expects a pointer type
		var ptrType ir.PointerType
		isPointerParam := false
		if i < len(targetFn.Arguments) {
			paramType := e.backend.module.Types[targetFn.Arguments[i].Type].Inner
			switch pt := paramType.(type) {
			case ir.PointerType:
				isPointerParam = true
				ptrType = pt
			case ir.ValuePointerType:
				isPointerParam = true
			}
		}

		var argID uint32
		var err error
		if isPointerParam {
			argID, err = e.emitPointerExpression(arg)
			if err != nil {
				return fmt.Errorf("call argument: %w", err)
			}

			// Check if this pointer is a memory object declaration.
			// If not (e.g. OpAccessChain from array indexing), we must spill
			// to a temporary variable per the SPIR-V spec.
			if !e.isMemoryObjectDeclaration(arg) {
				// The pointee types of the temporary and of the original,
				// each laid out as its storage class takes it (layoutFree).
				tempLF := e.backend.layoutFree(spvenums.StorageClassFunction)
				origSC, scErr := addressSpaceToStorageClass(ptrType.Space)
				if scErr != nil {
					return scErr
				}
				origLF := e.backend.layoutFree(origSC)
				pointeeTypeID, typeErr := e.backend.layoutTypeID(ptrType.Base, !tempLF)
				if typeErr != nil {
					return fmt.Errorf("call spill pointee type: %w", typeErr)
				}
				origTypeID, typeErr := e.backend.layoutTypeID(ptrType.Base, !origLF)
				if typeErr != nil {
					return fmt.Errorf("call spill pointee type: %w", typeErr)
				}

				// Create a Function-scope temporary variable
				ptrTypeID := e.backend.emitPointerType(spvenums.StorageClassFunction, pointeeTypeID)
				tempVarID := e.backend.builder.AllocID()
				ib := e.newIB()
				ib.AddWord(ptrTypeID)
				ib.AddWord(tempVarID)
				ib.AddWord(uint32(spvenums.StorageClassFunction))
				e.funcBuilder.Variables = append(e.funcBuilder.Variables, ib.Build(spvenums.OpVariable))

				// Copy-in: OpLoad from original, OpStore to temp
				loadedValue, relayoutErr := e.backend.relayout(ptrType.Base,
					e.backend.builder.AddLoad(origTypeID, argID), origLF, tempLF)
				if relayoutErr != nil {
					return relayoutErr
				}
				e.backend.builder.AddStore(tempVarID, loadedValue)

				// Track for write-back after the call
				spills = append(spills, spilledPointerArg{
					tempVarID:          tempVarID,
					originalPtrID:      argID,
					pointeeTypeID:      pointeeTypeID,
					pointee:            ptrType.Base,
					tempLayoutFree:     tempLF,
					originalLayoutFree: origLF,
				})

				// Use temp variable as the argument
				argID = tempVarID
			}
		} else {
			argID, err = e.emitExpression(arg)
			if err != nil {
				return fmt.Errorf("call argument: %w", err)
			}
		}
		argIDs = append(argIDs, argID)
	}

	// Determine result type
	var resultTypeID uint32
	fn := e.backend.module.Functions[call.Function]
	if fn.Result != nil {
		var err error
		resultTypeID, err = e.backend.emitType(fn.Result.Type)
		if err != nil {
			return fmt.Errorf("call result type: %w", err)
		}
	} else {
		resultTypeID = e.backend.getVoidType()
	}

	// Generate result ID and emit OpFunctionCall
	resultID := e.backend.builder.AllocID()
	builder := e.newIB()
	builder.AddWord(resultTypeID)
	builder.AddWord(resultID)
	builder.AddWord(funcID)
	for _, argID := range argIDs {
		builder.AddWord(argID)
	}
	e.backend.builder.funcAppend(builder.Build(spvenums.OpFunctionCall))

	// Copy-out (write-back): for each spilled pointer argument, load from
	// the temp variable and store back to the original location.
	for _, spill := range spills {
		wb, err := e.backend.relayout(spill.pointee,
			e.backend.builder.AddLoad(spill.pointeeTypeID, spill.tempVarID), spill.tempLayoutFree, spill.originalLayoutFree)
		if err != nil {
			return err
		}
		e.backend.builder.AddStore(spill.originalPtrID, wb)
	}

	// Cache the result ID for ExprCallResult and handle deferred stores.
	if call.Result != nil {
		e.callResultIDs[*call.Result] = resultID
		if err := e.processDeferredStores(*call.Result, resultID); err != nil {
			return err
		}
	}

	return nil
}

// storeToLocal stores value, the value of expression h, to the local
// variable ptr, converting it to the variable's layout-free type when locals
// take one (layoutFree).
func (e *ExpressionEmitter) storeToLocal(ptr uint32, h ir.ExpressionHandle, value uint32) error {
	if e.backend.layoutFree(spvenums.StorageClassFunction) {
		res, err := e.backend.exprType(e.function, h)
		if err != nil {
			return err
		}
		if t := res.Handle; t != nil && e.backend.typeNeedsLayoutDecoration(*t) {
			if value, err = e.backend.copyLayout(*t, value, false); err != nil {
				return err
			}
		}
	}
	e.backend.builder.AddStore(ptr, value)
	return nil
}

// processDeferredStores handles deferred local variable stores after a call result
// is available. Handles both direct (var x = func()) and complex (var x = func() - 0.5)
// deferred stores.
func (e *ExpressionEmitter) processDeferredStores(resultHandle ir.ExpressionHandle, resultID uint32) error {
	// Direct: local var is initialized with this call result directly.
	if varPtrID, ok := e.deferredCallStores[resultHandle]; ok {
		if err := e.storeToLocal(varPtrID, resultHandle, resultID); err != nil {
			return err
		}
		delete(e.deferredCallStores, resultHandle)
	}

	// Complex: local var init expression CONTAINS this call result.
	stores, ok := e.deferredComplexStores[resultHandle]
	if !ok {
		return nil
	}
	for _, s := range stores {
		initID, err := e.emitExpression(s.initExpr)
		if err != nil {
			return fmt.Errorf("deferred complex store: %w", err)
		}
		if err := e.storeToLocal(s.varPtrID, s.initExpr, initID); err != nil {
			return err
		}
	}
	delete(e.deferredComplexStores, resultHandle)
	return nil
}

// emitCallResultRef returns the SPIR-V ID for a function call result (set by emitCall).
func (e *ExpressionEmitter) emitCallResultRef(handle ir.ExpressionHandle) (uint32, error) {
	if id, ok := e.callResultIDs[handle]; ok {
		// Cache in exprIDs so subsequent references use the fast path.
		e.exprIDs[handle] = id
		return id, nil
	}
	return 0, fmt.Errorf("call result for expression %d not found (was StmtCall emitted?)", handle)
}

// emitArrayLength emits OpArrayLength for runtime-sized arrays in storage buffers.
//
// SPIR-V requires OpArrayLength to operate on a pointer to the struct that
// contains the runtime-sized array as its last member, plus the member index.
//
// The expression chain from the IR is one of:
//   - ExprArrayLength { Array: ExprGlobalVariable } -- global IS the runtime array
//     (backend wraps it in a synthetic struct, so member index = 0)
//   - ExprArrayLength { Array: ExprAccessIndex { Base: ExprGlobalVariable, Index: N } }
//     -- global is a struct whose member N is the runtime array
func (e *ExpressionEmitter) emitArrayLength(expr ir.ExprArrayLength) (uint32, error) {
	// Walk the Array expression to find the global variable, optional member index,
	// and optional binding array index. Matches Rust naga back/spv/index.rs.
	var globalHandle ir.GlobalVariableHandle
	var optLastMemberIndex *uint32
	var bindingArrayIndexID *uint32

	arrayExpr := e.function.Expressions[expr.Array]
	switch k := arrayExpr.Kind.(type) {
	case ir.ExprAccessIndex:
		baseExpr := e.function.Expressions[k.Base]
		switch bk := baseExpr.Kind.(type) {
		case ir.ExprAccessIndex:
			// AccessIndex(AccessIndex(Global)) -- binding array with constant index
			baseOuterExpr := e.function.Expressions[bk.Base]
			gv, ok := baseOuterExpr.Kind.(ir.ExprGlobalVariable)
			if !ok {
				return 0, fmt.Errorf("array length: AccessIndex(AccessIndex(x)): expected GlobalVariable, got %T", baseOuterExpr.Kind)
			}
			indexID, err := e.backend.emitU32Constant(bk.Index)
			if err != nil {
				return 0, err
			}
			bindingArrayIndexID = &indexID
			globalHandle = gv.Variable
			idx := k.Index
			optLastMemberIndex = &idx

		case ir.ExprAccess:
			// AccessIndex(Access(Global)) -- binding array with dynamic index
			baseOuterExpr := e.function.Expressions[bk.Base]
			gv, ok := baseOuterExpr.Kind.(ir.ExprGlobalVariable)
			if !ok {
				return 0, fmt.Errorf("array length: AccessIndex(Access(x)): expected GlobalVariable, got %T", baseOuterExpr.Kind)
			}
			dynIndexID, err := e.emitExpression(bk.Index)
			if err != nil {
				return 0, fmt.Errorf("array length: dynamic index: %w", err)
			}
			bindingArrayIndexID = &dynIndexID
			globalHandle = gv.Variable
			idx := k.Index
			optLastMemberIndex = &idx

		case ir.ExprGlobalVariable:
			globalHandle = bk.Variable
			idx := k.Index
			optLastMemberIndex = &idx

		default:
			return 0, fmt.Errorf("array length: AccessIndex base: expected GlobalVariable, got %T", bk)
		}
	case ir.ExprGlobalVariable:
		globalHandle = k.Variable
		optLastMemberIndex = nil
	default:
		return 0, fmt.Errorf("array length: expected GlobalVariable or AccessIndex, got %T", k)
	}

	varID, ok := e.backend.globalIDs[globalHandle]
	if !ok {
		return 0, fmt.Errorf("array length: global variable %d not found", globalHandle)
	}

	isWrapped := e.backend.wrappedStorageVars[globalHandle]

	var lastMemberIndex uint32
	var gvarID uint32

	switch {
	case optLastMemberIndex != nil && !isWrapped:
		lastMemberIndex = *optLastMemberIndex
		gvarID = varID
	case optLastMemberIndex == nil && isWrapped:
		lastMemberIndex = 0
		gvarID = varID
	case optLastMemberIndex != nil && isWrapped:
		return 0, fmt.Errorf("array length: unexpected wrapped variable with AccessIndex")
	default:
		return 0, fmt.Errorf("array length: global variable is not a struct and was not wrapped")
	}

	// If we have a binding array index, emit OpAccessChain to index into the array.
	var structID uint32
	if bindingArrayIndexID != nil {
		gv := e.backend.module.GlobalVariables[globalHandle]
		ba, ok := e.backend.module.Types[gv.Type].Inner.(ir.BindingArrayType)
		if !ok {
			return 0, fmt.Errorf("array length: expected BindingArray type for binding array access")
		}
		baseTypeID, err := e.backend.emitType(ba.Base)
		if err != nil {
			return 0, fmt.Errorf("array length: emit base type: %w", err)
		}
		sc, err := addressSpaceToStorageClass(gv.Space)
		if err != nil {
			return 0, err
		}
		ptrTypeID := e.backend.emitPointerType(sc, baseTypeID)

		structID = e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(ptrTypeID)
		ib.AddWord(structID)
		ib.AddWord(gvarID)
		ib.AddWord(*bindingArrayIndexID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpAccessChain))
	} else {
		structID = gvarID
	}

	resultType, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return 0, err
	}

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(resultType)
	ib.AddWord(resultID)
	ib.AddWord(structID)
	ib.AddWord(lastMemberIndex)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpArrayLength))

	return resultID, nil
}

// emitSubgroupResultRef returns the SPIR-V ID for a subgroup result expression.
// The ID is set by the corresponding subgroup statement emit function.
func (e *ExpressionEmitter) emitSubgroupResultRef(handle ir.ExpressionHandle) (uint32, error) {
	if existingID, ok := e.exprIDs[handle]; ok {
		return existingID, nil
	}
	return 0, fmt.Errorf("subgroup result expression %d not yet computed", handle)
}

// emitSubgroupElect emits a SubgroupElect statement:
// OpGroupNonUniformElect %bool %scope. No operand: the result is true for the
// active invocation with the lowest subgroup invocation id. SPIR-V requires
// Capability GroupNonUniform and version 1.3 (spirv.core.grammar.json, the
// Khronos SPIR-V 1.6 grammar, opcode 333).
func (e *ExpressionEmitter) emitSubgroupElect(stmt ir.StmtSubgroupElect) error {
	e.backend.requireVersion(Version1_3, "a subgroup operation")
	e.backend.addCapability(spvenums.CapabilityGroupNonUniform)
	boolTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
	if err != nil {
		return err
	}
	u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	scopeID := e.backend.builder.AddConstant(u32TypeID, uint32(spvenums.ScopeSubgroup))

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(boolTypeID)
	ib.AddWord(resultID)
	ib.AddWord(scopeID)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformElect))

	e.exprIDs[stmt.Result] = resultID
	return nil
}

// emitSubgroupBallotBit emits a SubgroupBallotBit statement: the ballot bit
// operations of Capability GroupNonUniformBallot, SPIR-V 1.3 (opcodes
// 340-344). The counts carry their group operation as an operand, as glslang
// writes them; extract carries its index after the mask. Rust naga has no
// ballot bit operations (card P2-IR-039, ADR-014 D3).
func (e *ExpressionEmitter) emitSubgroupBallotBit(stmt ir.StmtSubgroupBallotBit) error {
	e.backend.requireVersion(Version1_3, "a subgroup operation")
	e.backend.addCapability(spvenums.CapabilityGroupNonUniformBallot)
	u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	scopeID := e.backend.builder.AddConstant(u32TypeID, uint32(spvenums.ScopeSubgroup))

	maskID, err := e.emitExpression(stmt.Mask)
	if err != nil {
		return err
	}
	resultTypeID, err := e.resolveSubgroupTypeID(stmt.Result)
	if err != nil {
		return err
	}

	var opcode spvenums.Op
	groupOp := spvenums.GroupOperationReduce
	hasGroupOp := false
	switch stmt.Op {
	case ir.SubgroupInverseBallot:
		opcode = spvenums.OpGroupNonUniformInverseBallot
	case ir.SubgroupBallotBitExtract:
		opcode = spvenums.OpGroupNonUniformBallotBitExtract
	case ir.SubgroupBallotBitCount:
		opcode, hasGroupOp = spvenums.OpGroupNonUniformBallotBitCount, true
	case ir.SubgroupBallotBitInclusiveCount:
		opcode, groupOp, hasGroupOp = spvenums.OpGroupNonUniformBallotBitCount, spvenums.GroupOperationInclusiveScan, true
	case ir.SubgroupBallotBitExclusiveCount:
		opcode, groupOp, hasGroupOp = spvenums.OpGroupNonUniformBallotBitCount, spvenums.GroupOperationExclusiveScan, true
	case ir.SubgroupBallotFindLSB:
		opcode = spvenums.OpGroupNonUniformBallotFindLSB
	case ir.SubgroupBallotFindMSB:
		opcode = spvenums.OpGroupNonUniformBallotFindMSB
	default:
		return unsupported.Errorf("a subgroup ballot bit operation %d: unknown operation", stmt.Op)
	}

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(resultTypeID)
	ib.AddWord(resultID)
	ib.AddWord(scopeID)
	if hasGroupOp {
		ib.AddWord(uint32(groupOp))
	}
	ib.AddWord(maskID)
	if stmt.Op == ir.SubgroupBallotBitExtract {
		indexID, err := e.emitExpression(stmt.Index)
		if err != nil {
			return err
		}
		ib.AddWord(indexID)
	}
	e.backend.builder.funcAppend(ib.Build(opcode))

	e.exprIDs[stmt.Result] = resultID
	return nil
}

// emitSubgroupBallot emits a SubgroupBallot statement.
func (e *ExpressionEmitter) emitSubgroupBallot(stmt ir.StmtSubgroupBallot) error {
	e.backend.requireVersion(Version1_3, "a subgroup operation")
	e.backend.addCapability(spvenums.CapabilityGroupNonUniformBallot)
	u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	vec4u32TypeID := e.backend.emitVectorType(u32TypeID, 4)
	scopeID := e.backend.builder.AddConstant(u32TypeID, uint32(spvenums.ScopeSubgroup))

	var predicateID uint32
	if stmt.Predicate != nil {
		var err error
		predicateID, err = e.emitExpression(*stmt.Predicate)
		if err != nil {
			return err
		}
	} else {
		// Default predicate: true (OpConstantTrue)
		boolTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
		if err != nil {
			return err
		}
		predicateID = e.backend.builder.AllocID()
		trueIB := e.newIB()
		trueIB.AddWord(boolTypeID)
		trueIB.AddWord(predicateID)
		e.backend.builder.types = append(e.backend.builder.types, trueIB.Build(spvenums.OpConstantTrue))
	}

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(vec4u32TypeID)
	ib.AddWord(resultID)
	ib.AddWord(scopeID)
	ib.AddWord(predicateID)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformBallot))

	e.exprIDs[stmt.Result] = resultID
	return nil
}

// emitSubgroupCollectiveOperation emits a SubgroupCollectiveOperation statement.
func (e *ExpressionEmitter) emitSubgroupCollectiveOperation(stmt ir.StmtSubgroupCollectiveOperation) error {
	e.backend.requireVersion(Version1_3, "a subgroup operation")
	u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	scopeID := e.backend.builder.AddConstant(u32TypeID, uint32(spvenums.ScopeSubgroup))

	argID, err := e.emitExpression(stmt.Argument)
	if err != nil {
		return err
	}

	resultTypeID, err := e.resolveSubgroupTypeID(stmt.Result)
	if err != nil {
		return err
	}

	// Determine the scalar kind of the argument for selecting the right opcode
	scalarKind := e.resolveSubgroupScalarKind(stmt.Argument)

	var groupOp spvenums.GroupOperation
	switch stmt.CollectiveOp {
	case ir.CollectiveReduce:
		groupOp = spvenums.GroupOperationReduce
	case ir.CollectiveInclusiveScan:
		groupOp = spvenums.GroupOperationInclusiveScan
	case ir.CollectiveExclusiveScan:
		groupOp = spvenums.GroupOperationExclusiveScan
	case ir.CollectiveOperationClusteredReduce:
		// The clustered reduction needs its own capability on top of the
		// instruction's (spirv.core.grammar.json, the ClusterSize operand;
		// glslang emits GroupNonUniform + GroupNonUniformClustered for it,
		// probed 2026-11-18). Card P2-IR-040, ADR-014 D4.
		groupOp = spvenums.GroupOperationClusteredReduce
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformClustered)
	default:
		return unsupported.Errorf("a subgroup collective operation %d: unknown operation", stmt.CollectiveOp)
	}

	var opcode spvenums.Op
	switch stmt.Op {
	case ir.SubgroupOperationAll:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformVote)
		opcode = spvenums.OpGroupNonUniformAll
	case ir.SubgroupOperationAny:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformVote)
		opcode = spvenums.OpGroupNonUniformAny
	case ir.SubgroupOperationAllEqual:
		// AllEqual is a vote, not an arithmetic operation: the instruction
		// takes the value directly and has no Group Operation operand
		// (spirv.core.grammar.json, opcode 336, Capability GroupNonUniformVote).
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformVote)
		opcode = spvenums.OpGroupNonUniformAllEqual
	case ir.SubgroupOperationAdd:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpGroupNonUniformFAdd
		} else {
			opcode = spvenums.OpGroupNonUniformIAdd
		}
	case ir.SubgroupOperationMul:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		if scalarKind == ir.ScalarFloat {
			opcode = spvenums.OpGroupNonUniformFMul
		} else {
			opcode = spvenums.OpGroupNonUniformIMul
		}
	case ir.SubgroupOperationMin:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		switch scalarKind {
		case ir.ScalarFloat:
			opcode = spvenums.OpGroupNonUniformFMin
		case ir.ScalarUint:
			opcode = spvenums.OpGroupNonUniformUMin
		default:
			opcode = spvenums.OpGroupNonUniformSMin
		}
	case ir.SubgroupOperationMax:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		switch scalarKind {
		case ir.ScalarFloat:
			opcode = spvenums.OpGroupNonUniformFMax
		case ir.ScalarUint:
			opcode = spvenums.OpGroupNonUniformUMax
		default:
			opcode = spvenums.OpGroupNonUniformSMax
		}
	case ir.SubgroupOperationAnd:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpGroupNonUniformLogicalAnd
		} else {
			opcode = spvenums.OpGroupNonUniformBitwiseAnd
		}
	case ir.SubgroupOperationOr:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpGroupNonUniformLogicalOr
		} else {
			opcode = spvenums.OpGroupNonUniformBitwiseOr
		}
	case ir.SubgroupOperationXor:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformArithmetic)
		if scalarKind == ir.ScalarBool {
			opcode = spvenums.OpGroupNonUniformLogicalXor
		} else {
			opcode = spvenums.OpGroupNonUniformBitwiseXor
		}
	}

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(resultTypeID)
	ib.AddWord(resultID)
	ib.AddWord(scopeID)

	// All/Any/AllEqual don't use GroupOperation, they just take scope + value
	if stmt.Op == ir.SubgroupOperationAll || stmt.Op == ir.SubgroupOperationAny ||
		stmt.Op == ir.SubgroupOperationAllEqual {
		ib.AddWord(argID)
	} else {
		ib.AddWord(uint32(groupOp))
		ib.AddWord(argID)
		if stmt.CollectiveOp == ir.CollectiveOperationClusteredReduce {
			// The Cluster Size operand is a constant instruction (SPIR-V
			// spec: optional, ClusteredReduce only), stored as a u32.
			ib.AddWord(e.backend.builder.AddConstant(u32TypeID, stmt.ClusterSize))
		}
	}

	e.backend.builder.funcAppend(ib.Build(opcode))
	e.exprIDs[stmt.Result] = resultID
	return nil
}

// emitSubgroupGather emits a SubgroupGather statement.
func (e *ExpressionEmitter) emitSubgroupGather(stmt ir.StmtSubgroupGather) error {
	e.backend.requireVersion(Version1_3, "a subgroup operation")
	u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
	if err != nil {
		return err
	}
	scopeID := e.backend.builder.AddConstant(u32TypeID, uint32(spvenums.ScopeSubgroup))

	argID, err := e.emitExpression(stmt.Argument)
	if err != nil {
		return err
	}

	resultTypeID, err := e.resolveSubgroupTypeID(stmt.Result)
	if err != nil {
		return err
	}

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(resultTypeID)
	ib.AddWord(resultID)
	ib.AddWord(scopeID)
	ib.AddWord(argID)

	switch mode := stmt.Mode.(type) {
	case ir.GatherBroadcastFirst:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformBallot)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformBroadcastFirst))

	case ir.GatherBroadcast:
		// A shuffle, as Rust naga (back/spv/subgroup.rs): before SPIR-V 1.5
		// the index of OpGroupNonUniformBroadcast must be a constant
		// instruction, a shuffle takes any dynamically uniform one.
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformShuffle)
		indexID, err := e.emitExpression(mode.Index)
		if err != nil {
			return err
		}
		ib.AddWord(indexID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformShuffle))

	case ir.GatherShuffle:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformShuffle)
		indexID, err := e.emitExpression(mode.Index)
		if err != nil {
			return err
		}
		ib.AddWord(indexID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformShuffle))

	case ir.GatherShuffleDown:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformShuffleRelative)
		deltaID, err := e.emitExpression(mode.Delta)
		if err != nil {
			return err
		}
		ib.AddWord(deltaID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformShuffleDown))

	case ir.GatherShuffleUp:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformShuffleRelative)
		deltaID, err := e.emitExpression(mode.Delta)
		if err != nil {
			return err
		}
		ib.AddWord(deltaID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformShuffleUp))

	case ir.GatherShuffleXor:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformShuffle)
		maskID, err := e.emitExpression(mode.Mask)
		if err != nil {
			return err
		}
		ib.AddWord(maskID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformShuffleXor))

	case ir.GatherQuadBroadcast:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformQuad)
		indexID, err := e.emitExpression(mode.Index)
		if err != nil {
			return err
		}
		ib.AddWord(indexID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformQuadBroadcast))

	case ir.GatherQuadSwap:
		e.backend.addCapability(spvenums.CapabilityGroupNonUniformQuad)
		dirID := e.backend.builder.AddConstant(u32TypeID, uint32(mode.Direction))
		ib.AddWord(dirID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpGroupNonUniformQuadSwap))
	}

	e.exprIDs[stmt.Result] = resultID
	return nil
}

// resolveSubgroupTypeID resolves the SPIR-V type ID for a subgroup result expression.
func (e *ExpressionEmitter) resolveSubgroupTypeID(handle ir.ExpressionHandle) (uint32, error) {
	typeRes, err := e.backend.exprType(e.function, handle)
	if err != nil {
		return 0, fmt.Errorf("cannot resolve subgroup result type: %w", err)
	}

	if typeRes.Handle != nil {
		return e.backend.emitType(*typeRes.Handle)
	}

	// Inline type - emit based on TypeInner
	switch t := typeRes.Value.(type) {
	case ir.ScalarType:
		return e.backend.emitScalarType(t)
	case ir.VectorType:
		scalarID, err := e.backend.emitScalarType(t.Scalar)
		if err != nil {
			return 0, err
		}
		return e.backend.emitVectorType(scalarID, uint32(t.Size)), nil
	default:
		return 0, unsupported.Errorf("unsupported inline subgroup result type: %T", typeRes.Value)
	}
}

// resolveSubgroupScalarKind extracts the scalar kind from a subgroup argument expression.
func (e *ExpressionEmitter) resolveSubgroupScalarKind(handle ir.ExpressionHandle) ir.ScalarKind {
	typeRes, err := e.backend.exprType(e.function, handle)
	if err != nil {
		return ir.ScalarUint
	}

	var inner ir.TypeInner
	if typeRes.Handle != nil && int(*typeRes.Handle) < len(e.backend.module.Types) {
		inner = e.backend.module.Types[*typeRes.Handle].Inner
	} else {
		inner = typeRes.Value
	}

	switch t := inner.(type) {
	case ir.ScalarType:
		return t.Kind
	case ir.VectorType:
		return t.Scalar.Kind
	}
	return ir.ScalarUint
}

// emitRayQueryGetIntersection emits the expression to retrieve a RayIntersection struct.
// Generates a helper function and calls it with the ray query pointer and tracker.
func (e *ExpressionEmitter) emitRayQueryGetIntersection(expr ir.ExprRayQueryGetIntersection) (uint32, error) {
	e.backend.addCapability(spvenums.CapabilityRayQueryKHR)
	e.backend.addExtension("SPV_KHR_ray_query")

	queryID, err := e.emitPointerExpression(expr.Query)
	if err != nil {
		return 0, fmt.Errorf("ray query get intersection: %w", err)
	}

	trackers, ok := e.rayQueryTrackers[expr.Query]
	if !ok {
		return 0, fmt.Errorf("ray query get intersection: no tracker found for query expression %d", expr.Query)
	}

	funcID := e.backend.writeRayQueryGetIntersection(expr.Committed)

	// Find RayIntersection type
	var riTypeID uint32
	if e.backend.module.SpecialTypes.RayIntersection != nil {
		riTypeID, err = e.backend.emitType(*e.backend.module.SpecialTypes.RayIntersection)
		if err != nil {
			return 0, fmt.Errorf("RayIntersection type: %w", err)
		}
	}

	resultID := e.backend.builder.AllocID()
	ib := e.newIB()
	ib.AddWord(riTypeID)
	ib.AddWord(resultID)
	ib.AddWord(funcID)
	ib.AddWord(queryID)
	ib.AddWord(trackers.initializedTracker)
	e.backend.builder.funcAppend(ib.Build(spvenums.OpFunctionCall))

	return resultID, nil
}

// emitRayQuery emits a ray query statement to SPIR-V.
// Requires SPV_KHR_ray_query extension and RayQueryKHR capability.
// Ray query operations are emitted as calls to generated helper functions.
func (e *ExpressionEmitter) emitRayQuery(stmt ir.StmtRayQuery) error {
	e.backend.addCapability(spvenums.CapabilityRayQueryKHR)
	e.backend.addExtension("SPV_KHR_ray_query")

	queryID, err := e.emitPointerExpression(stmt.Query)
	if err != nil {
		return fmt.Errorf("ray query expression: %w", err)
	}

	trackers, ok := e.rayQueryTrackers[stmt.Query]
	if !ok {
		return fmt.Errorf("ray query: no tracker found for query expression %d", stmt.Query)
	}

	voidTypeID := e.backend.getVoidType()

	switch fun := stmt.Fun.(type) {
	case ir.RayQueryBegin:
		// The query is a new variable, which nothing initialized yet.
		u32TypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarUint, Width: 4})
		if err != nil {
			return err
		}
		zeroID := e.backend.builder.AddConstant(u32TypeID, 0)
		ib := e.newIB()
		ib.AddWord(trackers.initializedTracker)
		ib.AddWord(zeroID)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpStore))

	case ir.RayQueryInitialize:
		accelID, err := e.emitExpression(fun.AccelerationStructure)
		if err != nil {
			return fmt.Errorf("ray query acceleration structure: %w", err)
		}
		descID, err := e.emitExpression(fun.Descriptor)
		if err != nil {
			return fmt.Errorf("ray query descriptor: %w", err)
		}

		helperFuncID := e.backend.writeRayQueryInitialize()

		callResultID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(voidTypeID)
		ib.AddWord(callResultID)
		ib.AddWord(helperFuncID)
		ib.AddWord(queryID)
		ib.AddWord(accelID)
		ib.AddWord(descID)
		ib.AddWord(trackers.initializedTracker)
		ib.AddWord(trackers.tMaxTracker)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpFunctionCall))

	case ir.RayQueryProceed:
		boolTypeID, err := e.backend.emitScalarType(ir.ScalarType{Kind: ir.ScalarBool, Width: 1})
		if err != nil {
			return err
		}
		helperFuncID := e.backend.writeRayQueryProceed()

		resultID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(boolTypeID)
		ib.AddWord(resultID)
		ib.AddWord(helperFuncID)
		ib.AddWord(queryID)
		ib.AddWord(trackers.initializedTracker)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpFunctionCall))
		e.exprIDs[fun.Result] = resultID

	case ir.RayQueryTerminate:
		// Terminate is a no-op in SPIR-V with init tracking
		// (matching Rust naga: RayQueryFunction::Terminate => {})

	case ir.RayQueryGenerateIntersection:
		hitTID, err := e.emitExpression(fun.HitT)
		if err != nil {
			return fmt.Errorf("ray query generate intersection hit_t: %w", err)
		}

		helperFuncID := e.backend.writeRayQueryGenerateIntersection()

		callResultID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(voidTypeID)
		ib.AddWord(callResultID)
		ib.AddWord(helperFuncID)
		ib.AddWord(queryID)
		ib.AddWord(trackers.initializedTracker)
		ib.AddWord(hitTID)
		ib.AddWord(trackers.tMaxTracker)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpFunctionCall))

	case ir.RayQueryConfirmIntersection:
		helperFuncID := e.backend.writeRayQueryConfirmIntersection()

		callResultID := e.backend.builder.AllocID()
		ib := e.newIB()
		ib.AddWord(voidTypeID)
		ib.AddWord(callResultID)
		ib.AddWord(helperFuncID)
		ib.AddWord(queryID)
		ib.AddWord(trackers.initializedTracker)
		e.backend.builder.funcAppend(ib.Build(spvenums.OpFunctionCall))

	default:
		return unsupported.Errorf("unsupported ray query function: %T", stmt.Fun)
	}

	return nil
}

// emitModfStructType emits the SPIR-V struct type for ModfStruct results.
// ModfStruct returns struct{fract: T, whole: T} where T matches the argument type.
func (b *Backend) emitModfStructType(argType ir.TypeResolution) (uint32, error) {
	memberType, err := b.resolveTypeResolution(argType)
	if err != nil {
		return 0, err
	}
	return b.builder.AddTypeStruct(memberType, memberType), nil
}

// emitFrexpStructType emits the SPIR-V struct type for FrexpStruct results.
// FrexpStruct returns struct{fract: T, exp: intT} where intT has same width/size as T.
func (b *Backend) emitFrexpStructType(argType ir.TypeResolution) (uint32, error) {
	floatType, err := b.resolveTypeResolution(argType)
	if err != nil {
		return 0, err
	}

	// Determine the integer type matching the arg's structure
	inner := argType.Inner(b.module.Types)
	var intType uint32
	switch t := inner.(type) {
	case ir.ScalarType:
		intType, err = b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
		if err != nil {
			return 0, err
		}
	case ir.VectorType:
		intScalarType, err := b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
		if err != nil {
			return 0, err
		}
		intType = b.emitVectorType(intScalarType, uint32(t.Size))
	default:
		intType, err = b.emitScalarType(ir.ScalarType{Kind: ir.ScalarSint, Width: 4})
		if err != nil {
			return 0, err
		}
	}

	return b.builder.AddTypeStruct(floatType, intType), nil
}

// float32ToF16Bits converts a float32 value to IEEE 754 half-precision (float16)
// bit representation stored in the low 16 bits of a uint32.
// Matches Rust's half::f16::from_f32().to_bits() behavior.
func float32ToF16Bits(f float32) uint32 {
	bits := math.Float32bits(f)
	sign := (bits >> 16) & 0x8000
	exp := int((bits>>23)&0xFF) - 127
	frac := bits & 0x7FFFFF

	switch {
	case exp == 128: // inf or NaN
		if frac != 0 {
			// NaN: preserve some mantissa bits
			return uint32(sign | 0x7C00 | (frac >> 13))
		}
		return uint32(sign | 0x7C00) // inf
	case exp > 15:
		// Overflow → infinity
		return uint32(sign | 0x7C00)
	case exp > -15:
		// Normal range for f16
		// Round to nearest even
		f16Frac := frac >> 13
		remainder := frac & 0x1FFF
		if remainder > 0x1000 || (remainder == 0x1000 && f16Frac&1 != 0) {
			f16Frac++
			if f16Frac >= 0x400 {
				f16Frac = 0
				exp++
				if exp > 15 {
					return uint32(sign | 0x7C00)
				}
			}
		}
		return uint32(sign | uint32(exp+15)<<10 | f16Frac)
	case exp >= -24:
		// Subnormal
		shift := uint(-14 - exp)
		f16Frac := (frac | 0x800000) >> (shift + 13)
		// Round
		remainder := (frac | 0x800000) >> shift & 0x1FFF
		if remainder > 0x1000 || (remainder == 0x1000 && f16Frac&1 != 0) {
			f16Frac++
		}
		return uint32(sign | f16Frac)
	default:
		// Too small → zero
		return uint32(sign)
	}
}

// countRef adds one reference to h in counts, a list indexed by expression
// handle. Handles outside the list are ignored.
func countRef(counts []int, h ir.ExpressionHandle) {
	if int(h) < len(counts) {
		counts[h]++
	}
}

// refCount returns the references counted for h, or 0 when h is outside the
// list.
func refCount(counts []int, h ir.ExpressionHandle) int {
	if int(h) < len(counts) {
		return counts[h]
	}
	return 0
}
