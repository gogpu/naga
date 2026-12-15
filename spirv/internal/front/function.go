package front

import (
	"sort"

	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/spirv/internal/spvenums"
)

// parseFunction parses one OpFunction through OpFunctionEnd into
// Module.Functions, and records the entry point that uses it for its wrapper.
func (p *parser) parseFunction() error {
	p.lookupExpression = make(map[uint32]lookupExpression)

	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	funID, err := p.next()
	if err != nil {
		return err
	}
	if _, ok := p.lookupFunction[funID]; ok {
		return errDuplicateFunction(funID)
	}
	// The function control word is not carried into the IR.
	if _, err := p.next(); err != nil {
		return err
	}
	funTypeID, err := p.next()
	if err != nil {
		return err
	}

	funType, ok := p.lookupFunctionType[funTypeID]
	if !ok {
		return errInvalidID(funTypeID)
	}
	if funType.returnTypeID != resultTypeID {
		return errWrongFunctionResultType(resultTypeID)
	}

	dec := p.takeDecoration(funID)
	fn := ir.Function{Name: dec.name, NamePresent: dec.namePresent()}
	if !(p.hasVoidType && p.voidTypeID == resultTypeID) {
		result, err := p.typeLookup(resultTypeID)
		if err != nil {
			return err
		}
		fn.Result = &ir.FunctionResult{Type: result.handle}
	}

	type parameter struct {
		id     uint32
		typeID uint32
	}
	parameters := make([]parameter, 0, len(funType.parameterTypeIDs))
	for _, parameterTypeID := range funType.parameterTypeIDs {
		inst, err := p.nextInstruction()
		if err != nil {
			return err
		}
		if inst.op != spvenums.OpFunctionParameter || inst.wc != 3 {
			return errInvalidParameter(inst.op)
		}
		typeID, err := p.next()
		if err != nil {
			return err
		}
		id, err := p.next()
		if err != nil {
			return err
		}
		if typeID != parameterTypeID {
			return errWrongFunctionArgumentType(typeID)
		}
		if _, isSampledImage := p.sampledImageTypes[typeID]; isSampledImage {
			// naga IR has no sampled-image argument type; a combined sampler
			// cannot be split across a call boundary.
			return errCombinedSamplerParameter(funID)
		}
		ty, err := p.typeLookup(typeID)
		if err != nil {
			return err
		}
		argumentDec := p.takeDecoration(id)
		fn.Arguments = append(fn.Arguments, ir.FunctionArgument{Name: argumentDec.name, NamePresent: argumentDec.namePresent(), Type: ty.handle})
		parameters = append(parameters, parameter{id: id, typeID: typeID})
	}

	// The function is a node of the call graph before its body adds edges,
	// as in Rust naga: the node order decides the order of Module.Functions.
	p.callGraph.addNode(callNode{id: funID})

	fs := &functionState{
		id:           funID,
		fn:           &fn,
		blocks:       make(map[uint32]ir.Block),
		bodyForLabel: make(map[uint32]int),
		mergers:      make(map[uint32]mergeBlockInformation),
		bodies:       []body{{parent: 0}},
	}
	if err := p.makeExpressionStorage(fs); err != nil {
		return err
	}
	// Rust naga appends a function's argument expressions after the module's
	// globals and constants (make_expression_storage, then parse_function); the
	// IR reference comparison sees that order.
	for i, param := range parameters {
		handle := appendExpression(&fn, ir.ExprFunctionArgument{Index: uint32(i)})
		p.lookupExpression[param.id] = lookupExpression{handle: handle, typeID: param.typeID}
	}
	fs.parameterSampling = make([]samplingFlags, len(fn.Arguments))

	// The function's blocks: OpLabel starts one, OpFunctionEnd closes the
	// function.
parameters:
	for {
		inst, err := p.nextInstruction()
		if err != nil {
			return err
		}
		switch inst.op {
		case spvenums.OpLine:
			if err := inst.expect(4); err != nil {
				return err
			}
			for range 3 {
				if _, err := p.next(); err != nil {
					return err
				}
			}
		case spvenums.OpLabel:
			if err := inst.expect(2); err != nil {
				return err
			}
			blockID, err := p.next()
			if err != nil {
				return err
			}
			if err := p.nextBlock(blockID, fs); err != nil {
				return err
			}
		case spvenums.OpFunctionEnd:
			if err := inst.expect(1); err != nil {
				return err
			}
			break parameters
		case spvenums.OpExtInst:
			// Only an ignorable non-semantic instruction may appear here.
			if _, err := inst.expectAtLeast(4); err != nil {
				return err
			}
			if _, err := p.next(); err != nil { // result type
				return err
			}
			if _, err := p.next(); err != nil { // result id
				return err
			}
			setID, err := p.next()
			if err != nil {
				return err
			}
			if !p.hasExtNonSemantic || setID != p.extNonSemanticID {
				return errUnsupportedInstruction(p.state, inst.op)
			}
			for range inst.wc - 4 {
				if _, err := p.next(); err != nil {
					return err
				}
			}
		default:
			return errUnsupportedInstruction(p.state, inst.op)
		}
	}

	if err := p.appendPhiStores(fs); err != nil {
		return err
	}
	if err := fs.checkLabelsDefined(); err != nil {
		return err
	}
	body, err := fs.lower()
	if err != nil {
		return err
	}
	fn.Body = body

	handle := ir.FunctionHandle(len(p.module.Functions))
	p.module.Functions = append(p.module.Functions, fn)
	p.lookupFunction[funID] = lookupFunction{handle: handle, typeID: funTypeID, parameterSampling: fs.parameterSampling}
	if _, ok := p.entryPoints[funID]; ok {
		p.deferredEntryPoints = append(p.deferredEntryPoints, funID)
	}
	return nil
}

// makeExpressionStorage puts the module's globals and constants into the
// function's expression arena, so that instructions can refer to them by id
// from the start, as Rust naga's make_expression_storage. The ids are visited
// in ascending order, so the arena is reproducible from run to run.
//
// The arenas of all functions together are bounded by maxStorageExpressions,
// checked before this function's arena grows. Every expression the arena starts
// with counts: one per global, one per constant, and one more for the sampler
// half a combined image sampler splits into.
func (p *parser) makeExpressionStorage(fs *functionState) error {
	stored := len(p.lookupVariable) + len(p.lookupConstant)
	for _, variable := range p.lookupVariable {
		if variable.sampler != nil {
			stored++
		}
	}
	p.storageExpressions += stored
	if p.storageExpressions > maxStorageExpressions {
		return errTooManyStorageExpressions(p.storageExpressions)
	}
	variableIDs := make([]uint32, 0, len(p.lookupVariable))
	for id := range p.lookupVariable {
		variableIDs = append(variableIDs, id)
	}
	sort.Slice(variableIDs, func(i, j int) bool { return variableIDs[i] < variableIDs[j] })
	for _, id := range variableIDs {
		variable := p.lookupVariable[id]
		handle := appendExpression(fs.fn, ir.ExprGlobalVariable{Variable: variable.handle})
		p.lookupExpression[id] = lookupExpression{handle: handle, typeID: variable.typeID}
		if variable.sampler != nil {
			// The sampler half of a combined image sampler has no SPIR-V id of
			// its own; its expression is created here so a load of the
			// variable can yield the pair without an expression in an Emit.
			if fs.combinedSamplerExpr == nil {
				fs.combinedSamplerExpr = make(map[ir.GlobalVariableHandle]ir.ExpressionHandle)
			}
			fs.combinedSamplerExpr[variable.handle] = appendExpression(fs.fn, ir.ExprGlobalVariable{Variable: *variable.sampler})
		}
	}

	constantIDs := make([]uint32, 0, len(p.lookupConstant))
	for id := range p.lookupConstant {
		constantIDs = append(constantIDs, id)
	}
	sort.Slice(constantIDs, func(i, j int) bool { return constantIDs[i] < constantIDs[j] })
	for _, id := range constantIDs {
		constant := p.lookupConstant[id]
		handle := appendExpression(fs.fn, constant.kind.expressionKind())
		p.lookupExpression[id] = lookupExpression{handle: handle, typeID: constant.typeID}
	}
	return nil
}

// appendPhiStores emits the stores that complete every phi: each predecessor
// block gets a store of its value into the phi's local variable, spilling the
// value to a temporary when it is out of scope there (Rust naga's phi
// processing in parse_function).
func (p *parser) appendPhiStores(fs *functionState) error {
	for _, phi := range fs.phis {
		phiPointer := appendExpression(fs.fn, ir.ExprLocalVariable{Variable: phi.local})
		for _, source := range phi.expressions {
			lookup, ok := p.lookupExpression[source.id]
			if !ok {
				return errInvalidID(source.id)
			}
			// The stores go at the end of the predecessor, so it has to be a
			// block of this function; Rust naga panics otherwise.
			if _, ok := fs.blocks[source.blockID]; !ok {
				return errInvalidPhiPredecessor(source.blockID)
			}
			predecessorBody, ok := fs.bodyForLabel[source.blockID]
			if !ok {
				predecessorBody = 0
			}
			sourceBody := 0
			if idx, ok := fs.bodyForLabel[lookup.blockID]; ok {
				sourceBody = idx
			}
			value := lookup.handle
			if !isParent(predecessorBody, sourceBody, fs) {
				ty, err := p.typeLookup(lookup.typeID)
				if err != nil {
					return err
				}
				fs.fn.LocalVars = append(fs.fn.LocalVars, ir.LocalVariable{Type: ty.handle})
				local := ir.LocalVariableHandle(len(fs.fn.LocalVars) - 1)
				pointer := appendExpression(fs.fn, ir.ExprLocalVariable{Variable: local})

				start := len(fs.fn.Expressions)
				value = appendExpression(fs.fn, ir.ExprLoad{Pointer: pointer})
				emit := ir.Statement{Kind: ir.StmtEmit{Range: ir.Range{
					Start: ir.ExpressionHandle(start),
					End:   ir.ExpressionHandle(len(fs.fn.Expressions)),
				}}}
				predecessor := fs.blocks[source.blockID]
				predecessor = append(predecessor, emit)
				fs.blocks[source.blockID] = predecessor

				defining := fs.blocks[lookup.blockID]
				defining = append(defining, ir.Statement{Kind: ir.StmtStore{Pointer: pointer, Value: lookup.handle}})
				fs.blocks[lookup.blockID] = defining
			}
			predecessor := fs.blocks[source.blockID]
			predecessor = append(predecessor, ir.Statement{Kind: ir.StmtStore{Pointer: phiPointer, Value: value}})
			fs.blocks[source.blockID] = predecessor
		}
	}
	return nil
}

// lookupExpr returns the expression table entry of an id.
func (p *parser) lookupExpr(id uint32) (lookupExpression, error) {
	lookup, ok := p.lookupExpression[id]
	if !ok {
		return lookupExpression{}, errInvalidID(id)
	}
	return lookup, nil
}

// handle returns the expression an id is referred to by in the current body.
func (p *parser) handleOf(id uint32, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int) (ir.ExpressionHandle, error) {
	lookup, err := p.lookupExpr(id)
	if err != nil {
		return 0, err
	}
	return p.getExprHandle(id, lookup, fs, consumer, block, bodyIdx)
}

// storeExpression records the expression one instruction produced.
func (p *parser) storeExpression(id, typeID uint32, blockID uint32, handle ir.ExpressionHandle) {
	p.lookupExpression[id] = lookupExpression{handle: handle, typeID: typeID, blockID: blockID}
}

// flushBeforeStatement puts the expressions collected so far into an Emit
// statement before a statement that uses them.
func flushBeforeStatement(consumer *emitter, expressions []ir.Expression, block *ir.Block) {
	if statement, ok := consumer.finish(expressions); ok {
		*block = append(*block, statement)
	}
}

// blockInstruction handles one instruction inside OpLabel. It reports whether
// the instruction ended the block, and the terminating statement if it has
// one.
func (p *parser) blockInstruction(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) (bool, *ir.Statement, error) {
	switch inst.op {
	case spvenums.OpLine:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		for range 3 {
			if _, err := p.next(); err != nil {
				return false, nil, err
			}
		}
	case spvenums.OpNoLine:
		if err := inst.expect(1); err != nil {
			return false, nil, err
		}
	case spvenums.OpUndef:
		if err := inst.expect(3); err != nil {
			return false, nil, err
		}
		typeID, err := p.next()
		if err != nil {
			return false, nil, err
		}
		id, err := p.next()
		if err != nil {
			return false, nil, err
		}
		ty, err := p.typeLookup(typeID)
		if err != nil {
			return false, nil, err
		}
		// A zero value is a pre-emit expression: it ends the Emit range of the
		// instructions before it. Rust naga leaves it inside the range, which
		// its own validator then rejects; the IR here has to validate.
		flushBeforeStatement(consumer, fs.fn.Expressions, block)
		p.storeExpression(id, typeID, blockID, appendExpression(fs.fn, ir.ExprZeroValue{Type: ty.handle}))
		consumer.startWith(fs.fn.Expressions)
	case spvenums.OpVariable:
		return false, nil, p.localVariable(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpAccessChain, spvenums.OpInBoundsAccessChain:
		return false, nil, p.accessChain(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpCompositeExtract:
		return false, nil, p.compositeExtract(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpCompositeConstruct:
		return false, nil, p.compositeConstruct(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpLoad:
		return false, nil, p.load(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpStore:
		return false, nil, p.store(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpCopyObject:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		typeID, err := p.next()
		if err != nil {
			return false, nil, err
		}
		id, err := p.next()
		if err != nil {
			return false, nil, err
		}
		operandID, err := p.next()
		if err != nil {
			return false, nil, err
		}
		handle, err := p.handleOf(operandID, fs, consumer, block, bodyIdx)
		if err != nil {
			return false, nil, err
		}
		p.storeExpression(id, typeID, blockID, handle)
		// A copy of a row-major pointer carries what the chain learned: the
		// transposed value a load reads and the matrix a store translates by.
		if override, ok := fs.loadOverrides[operandID]; ok {
			fs.setLoadOverride(id, override)
		}
		if pointer, ok := fs.rowMajorPointers[operandID]; ok {
			fs.setRowMajorPointer(id, pointer)
		}
	case spvenums.OpSNegate, spvenums.OpFNegate:
		return false, nil, p.unaryOp(inst, fs, consumer, block, bodyIdx, blockID, ir.UnaryNegate, true)
	case spvenums.OpLogicalNot:
		return false, nil, p.unaryOp(inst, fs, consumer, block, bodyIdx, blockID, ir.UnaryLogicalNot, false)
	case spvenums.OpNot:
		return false, nil, p.unaryOp(inst, fs, consumer, block, bodyIdx, blockID, ir.UnaryBitwiseNot, false)
	case spvenums.OpIAdd, spvenums.OpISub, spvenums.OpIMul,
		spvenums.OpBitwiseOr, spvenums.OpBitwiseXor, spvenums.OpBitwiseAnd,
		spvenums.OpSDiv, spvenums.OpSRem,
		spvenums.OpIEqual, spvenums.OpINotEqual:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		op, err := mapBinaryOperator(inst.op)
		if err != nil {
			return false, nil, err
		}
		anchor := signAnchorResult
		if inst.op == spvenums.OpIEqual || inst.op == spvenums.OpINotEqual {
			anchor = signAnchorOperand
		}
		return false, nil, p.binaryOpSignAdjusted(fs, consumer, block, bodyIdx, blockID, op, anchor)
	case spvenums.OpFAdd, spvenums.OpFSub, spvenums.OpFMul,
		spvenums.OpUDiv, spvenums.OpFDiv, spvenums.OpUMod, spvenums.OpFRem,
		spvenums.OpLogicalOr, spvenums.OpLogicalAnd,
		spvenums.OpFOrdEqual, spvenums.OpFUnordEqual, spvenums.OpFOrdNotEqual, spvenums.OpFUnordNotEqual,
		spvenums.OpFOrdLessThan, spvenums.OpFUnordLessThan, spvenums.OpFOrdGreaterThan, spvenums.OpFUnordGreaterThan,
		spvenums.OpFOrdLessThanEqual, spvenums.OpFUnordLessThanEqual,
		spvenums.OpFOrdGreaterThanEqual, spvenums.OpFUnordGreaterThanEqual,
		spvenums.OpLogicalEqual, spvenums.OpLogicalNotEqual,
		spvenums.OpVectorTimesScalar, spvenums.OpVectorTimesMatrix,
		spvenums.OpMatrixTimesScalar, spvenums.OpMatrixTimesVector, spvenums.OpMatrixTimesMatrix:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		op, err := mapBinaryOperator(inst.op)
		if err != nil {
			return false, nil, err
		}
		return false, nil, p.binaryOp(fs, consumer, block, bodyIdx, blockID, op)
	case spvenums.OpSMod:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.signedModulo(fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpFMod:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.floatModulo(fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpShiftLeftLogical, spvenums.OpShiftRightLogical, spvenums.OpShiftRightArithmetic:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.shiftOp(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpSGreaterThan, spvenums.OpSGreaterThanEqual, spvenums.OpSLessThan, spvenums.OpSLessThanEqual:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		op, err := mapBinaryOperator(inst.op)
		if err != nil {
			return false, nil, err
		}
		return false, nil, p.intComparison(fs, consumer, block, bodyIdx, blockID, op, ir.ScalarSint)
	case spvenums.OpUGreaterThan, spvenums.OpUGreaterThanEqual, spvenums.OpULessThan, spvenums.OpULessThanEqual:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		op, err := mapBinaryOperator(inst.op)
		if err != nil {
			return false, nil, err
		}
		return false, nil, p.intComparison(fs, consumer, block, bodyIdx, blockID, op, ir.ScalarUint)
	case spvenums.OpAny, spvenums.OpAll, spvenums.OpIsNan, spvenums.OpIsInf,
		spvenums.OpIsFinite, spvenums.OpIsNormal:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		return false, nil, p.relational(fs, consumer, block, bodyIdx, blockID, inst.op)
	case spvenums.OpSelect:
		if err := inst.expect(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.selectExpr(fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpVectorShuffle:
		if _, err := inst.expectAtLeast(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.vectorShuffle(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpBitcast, spvenums.OpConvertSToF, spvenums.OpConvertUToF,
		spvenums.OpConvertFToU, spvenums.OpConvertFToS, spvenums.OpFConvert,
		spvenums.OpUConvert, spvenums.OpSConvert:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		return false, nil, p.convertExpr(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpTranspose:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		return false, nil, p.transpose(fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpDot:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.mathBinary(fs, consumer, block, bodyIdx, blockID, ir.MathDot)
	case spvenums.OpExtInst:
		if _, err := inst.expectAtLeast(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.extInst(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpDPdxCoarse:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeX, ir.DerivativeCoarse)
	case spvenums.OpDPdyCoarse:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeY, ir.DerivativeCoarse)
	case spvenums.OpFwidthCoarse:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeWidth, ir.DerivativeCoarse)
	case spvenums.OpDPdxFine:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeX, ir.DerivativeFine)
	case spvenums.OpDPdyFine:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeY, ir.DerivativeFine)
	case spvenums.OpFwidthFine:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeWidth, ir.DerivativeFine)
	case spvenums.OpDPdx:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeX, ir.DerivativeNone)
	case spvenums.OpDPdy:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeY, ir.DerivativeNone)
	case spvenums.OpFwidth:
		return false, nil, p.derivative(inst, fs, consumer, block, bodyIdx, blockID, ir.DerivativeWidth, ir.DerivativeNone)
	case spvenums.OpSampledImage:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageCouple(inst)
	case spvenums.OpImage:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageUncouple(inst, fs, blockID)
	case spvenums.OpImageWrite:
		return false, nil, p.parseImageWrite(inst, fs, consumer, block, bodyIdx)
	case spvenums.OpImageFetch, spvenums.OpImageRead:
		if _, err := inst.expectAtLeast(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageLoad(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageSampleImplicitLod, spvenums.OpImageSampleExplicitLod:
		if _, err := inst.expectAtLeast(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageSample(inst, samplingOptions{}, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageSampleProjImplicitLod, spvenums.OpImageSampleProjExplicitLod:
		if _, err := inst.expectAtLeast(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageSample(inst, samplingOptions{project: true}, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageSampleDrefImplicitLod, spvenums.OpImageSampleDrefExplicitLod:
		if _, err := inst.expectAtLeast(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageSample(inst, samplingOptions{compare: true}, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageSampleProjDrefImplicitLod, spvenums.OpImageSampleProjDrefExplicitLod:
		if _, err := inst.expectAtLeast(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageSample(inst, samplingOptions{compare: true, project: true}, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageGather:
		if _, err := inst.expectAtLeast(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageSample(inst, samplingOptions{gather: true}, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageDrefGather:
		if _, err := inst.expectAtLeast(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageSample(inst, samplingOptions{gather: true, compare: true}, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageQuerySize:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageQuerySize(inst, false, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageQuerySizeLod:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.parseImageQuerySize(inst, true, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpImageQueryLevels:
		return false, nil, p.parseImageQueryOther(inst, ir.ImageQueryNumLevels{}, fs, blockID)
	case spvenums.OpImageQuerySamples:
		return false, nil, p.parseImageQueryOther(inst, ir.ImageQueryNumSamples{}, fs, blockID)
	case spvenums.OpAtomicLoad:
		if err := inst.expect(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.atomicLoad(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpAtomicStore:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.atomicStore(inst, fs, consumer, block, bodyIdx)
	case spvenums.OpAtomicIIncrement, spvenums.OpAtomicIDecrement:
		if err := inst.expect(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.atomicIncrement(inst, inst.op == spvenums.OpAtomicIDecrement, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpAtomicCompareExchange:
		if err := inst.expect(9); err != nil {
			return false, nil, err
		}
		return false, nil, p.atomicCompareExchange(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpAtomicExchange, spvenums.OpAtomicIAdd, spvenums.OpAtomicISub,
		spvenums.OpAtomicSMin, spvenums.OpAtomicUMin, spvenums.OpAtomicSMax, spvenums.OpAtomicUMax,
		spvenums.OpAtomicAnd, spvenums.OpAtomicOr, spvenums.OpAtomicXor, spvenums.OpAtomicFAddEXT:
		if err := inst.expect(7); err != nil {
			return false, nil, err
		}
		fun, err := mapAtomicFunction(inst.op)
		if err != nil {
			return false, nil, err
		}
		return false, nil, p.atomicValue(inst, fun, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpArrayLength:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.arrayLength(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpCompositeInsert:
		if _, err := inst.expectAtLeast(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.compositeInsert(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformElect:
		if err := inst.expect(4); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupElect(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformBallot:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupBallot(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformInverseBallot, spvenums.OpGroupNonUniformBallotFindLSB,
		spvenums.OpGroupNonUniformBallotFindMSB:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupBallotBit(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformBallotBitExtract, spvenums.OpGroupNonUniformBallotBitCount:
		if err := inst.expect(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupBallotBit(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformAll, spvenums.OpGroupNonUniformAny, spvenums.OpGroupNonUniformAllEqual:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupCollective(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformIAdd, spvenums.OpGroupNonUniformFAdd,
		spvenums.OpGroupNonUniformIMul, spvenums.OpGroupNonUniformFMul,
		spvenums.OpGroupNonUniformSMax, spvenums.OpGroupNonUniformUMax, spvenums.OpGroupNonUniformFMax,
		spvenums.OpGroupNonUniformSMin, spvenums.OpGroupNonUniformUMin, spvenums.OpGroupNonUniformFMin,
		spvenums.OpGroupNonUniformBitwiseAnd, spvenums.OpGroupNonUniformBitwiseOr, spvenums.OpGroupNonUniformBitwiseXor,
		spvenums.OpGroupNonUniformLogicalAnd, spvenums.OpGroupNonUniformLogicalOr, spvenums.OpGroupNonUniformLogicalXor:
		// Six words, or seven for the ClusteredReduce form with its Cluster
		// Size operand; subgroupCollective checks the exact count once it has
		// read the group operation.
		if _, err := inst.expectAtLeast(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupCollective(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformBroadcastFirst:
		if err := inst.expect(5); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupGather(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpGroupNonUniformBroadcast, spvenums.OpGroupNonUniformShuffle,
		spvenums.OpGroupNonUniformShuffleDown, spvenums.OpGroupNonUniformShuffleUp,
		spvenums.OpGroupNonUniformShuffleXor, spvenums.OpGroupNonUniformQuadBroadcast,
		spvenums.OpGroupNonUniformQuadSwap:
		if err := inst.expect(6); err != nil {
			return false, nil, err
		}
		return false, nil, p.subgroupGather(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpFunctionCall:
		return false, nil, p.functionCall(inst, fs, consumer, block, bodyIdx, blockID)
	case spvenums.OpControlBarrier:
		return false, nil, p.controlBarrier(inst, fs, consumer, block)
	case spvenums.OpMemoryBarrier:
		return false, nil, p.memoryBarrier(inst, fs, consumer, block)
	case spvenums.OpReturn:
		if err := inst.expect(1); err != nil {
			return false, nil, err
		}
		return true, &ir.Statement{Kind: ir.StmtReturn{}}, nil
	case spvenums.OpReturnValue:
		if err := inst.expect(2); err != nil {
			return false, nil, err
		}
		valueID, err := p.next()
		if err != nil {
			return false, nil, err
		}
		value, err := p.handleOf(valueID, fs, consumer, block, bodyIdx)
		if err != nil {
			return false, nil, err
		}
		return true, &ir.Statement{Kind: ir.StmtReturn{Value: &value}}, nil
	case spvenums.OpKill:
		if err := inst.expect(1); err != nil {
			return false, nil, err
		}
		return true, &ir.Statement{Kind: ir.StmtKill{}}, nil
	case spvenums.OpUnreachable:
		if err := inst.expect(1); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	default:
		return false, nil, errUnsupportedInstruction(p.state, inst.op)
	}
	return false, nil, nil
}

// localVariable parses OpVariable inside a function: a local variable, with an
// optional constant initializer.
func (p *parser) localVariable(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	if _, err := inst.expectAtLeast(4); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	// The storage class of a function variable is always Function.
	if _, err := p.next(); err != nil {
		return err
	}
	// The variable and its initializer are pre-emit expressions: they end the
	// Emit range of the instructions before them, as Rust naga flushes its
	// emitter here.
	flushBeforeStatement(consumer, fs.fn.Expressions, block)
	var init *ir.ExpressionHandle
	if inst.wc > 4 {
		if err := inst.expect(5); err != nil {
			return err
		}
		initID, err := p.next()
		if err != nil {
			return err
		}
		constant, err := p.constantLookup(initID)
		if err != nil {
			return err
		}
		handle := appendExpression(fs.fn, constant.kind.expressionKind())
		init = &handle
	}
	dec := p.takeDecoration(resultID)
	lookupType, err := p.typeLookup(resultTypeID)
	if err != nil {
		return err
	}
	ty := lookupType.handle
	if pointer, ok := p.module.Types[ty].Inner.(ir.PointerType); ok {
		ty = pointer.Base
	}
	fs.fn.LocalVars = append(fs.fn.LocalVars, ir.LocalVariable{Name: dec.name, NamePresent: dec.namePresent(), Type: ty, Init: init})
	local := ir.LocalVariableHandle(len(fs.fn.LocalVars) - 1)
	handle := appendExpression(fs.fn, ir.ExprLocalVariable{Variable: local})
	p.storeExpression(resultID, resultTypeID, blockID, handle)
	consumer.startWith(fs.fn.Expressions)
	return nil
}

// accessChain parses OpAccessChain: a chain of struct, matrix, vector and
// array accesses. A chain that reaches a row-major matrix member remembers a
// load override (Rust naga's lookup_load_override, front/spv/next_block.rs):
// the OpLoad that reads the pointer yields a transposed value, because the IR
// is column-major only.
func (p *parser) accessChain(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	if _, err := inst.expectAtLeast(4); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	baseID, err := p.next()
	if err != nil {
		return err
	}
	base, err := p.lookupExpr(baseID)
	if err != nil {
		return err
	}
	baseType, err := p.typeLookup(base.typeID)
	if err != nil {
		return err
	}
	baseHandle, err := p.getExprHandle(baseID, base, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}

	// An AccessChain result type is a pointer, but a pointer to an image or a
	// sampler is already dereferenced while its type is parsed, except through
	// a binding array.
	currentTypeID := base.typeID
	if _, isBindingArray := p.module.Types[baseType.handle].Inner.(ir.BindingArrayType); !isBindingArray {
		if !baseType.hasBase {
			return errInvalidAccessType(base.typeID)
		}
		currentTypeID = baseType.baseID
	}

	handle := baseHandle
	override, hasOverride := fs.loadOverrides[baseID]
	// A store since the base's chain was parsed may have overwritten the
	// side-loaded value: read the memory again before the chain indexes it.
	if hasOverride && override.loaded && override.stale {
		override, err = p.rowMajorValue(fs, baseID)
		if err != nil {
			return err
		}
		fs.setLoadOverride(baseID, override)
	}
	// rowMajor is what the chain learns about the row-major matrix it crosses: a
	// store through the pointer it produces, and a re-read after one, translate
	// from it.
	var rowMajor rowMajorPointer
	var hasRowMajor bool
	for range inst.wc - 4 {
		indexID, err := p.next()
		if err != nil {
			return err
		}
		index, err := p.lookupExpr(indexID)
		if err != nil {
			return err
		}
		indexHandle, err := p.getExprHandle(indexID, index, fs, consumer, block, bodyIdx)
		if err != nil {
			return err
		}
		indexValue, hasIndex := p.resolveIndex(fs, index)

		currentType, err := p.typeLookup(currentTypeID)
		if err != nil {
			return err
		}
		switch inner := p.module.Types[currentType.handle].Inner.(type) {
		case ir.StructType:
			if !hasIndex || int(indexValue) >= len(inner.Members) {
				return errInvalidAccess
			}
			member, ok := p.lookupMember[lookupMemberKey{handle: currentType.handle, member: indexValue}]
			if !ok {
				return errInvalidAccessType(currentTypeID)
			}
			// Rust naga records the built-ins an access chain reaches so the
			// wrapper can drop the gl_PerVertex members a shader never writes
			// (front/spv/next_block.rs, gl_per_vertex_builtin_access).
			if binding := inner.Members[indexValue].Binding; binding != nil {
				if builtin, ok := (*binding).(ir.BuiltinBinding); ok {
					p.glPerVertexBuiltinAccess[builtin.Builtin] = struct{}{}
				}
			}
			handle = appendExpression(fs.fn, ir.ExprAccessIndex{Base: handle, Index: indexValue})
			if member.rowMajor {
				var matrix *ir.MatrixType
				override, matrix, hasOverride, err = p.rowMajorOverride(fs, member.typeID, handle)
				if err != nil {
					return err
				}
				if matrix != nil {
					rowMajor = rowMajorPointer{matrix: *matrix, pointee: pointeeMatrix, matrixPointer: handle}
					hasRowMajor = true
				}
			} else {
				// Rust resets the override on a member that is not row-major
				// (front/spv/next_block.rs:348-350).
				override, hasOverride = loadOverride{}, false
			}
			currentTypeID = member.typeID
		case ir.MatrixType:
			var next loadOverride
			var hasNext bool
			// An index inside a row-major matrix reads the column from the
			// transposed value, not from the pointer (Rust naga,
			// front/spv/next_block.rs:353-387).
			if hasOverride && override.loaded {
				if !hasIndex {
					return errInvalidAccess
				}
				next = loadOverride{loaded: true, handle: appendExpression(fs.fn, ir.ExprAccessIndex{Base: override.handle, Index: indexValue})}
				hasNext = true
				rowMajor = rowMajorPointer{
					matrix:        inner,
					pointee:       pointeeColumn,
					matrixPointer: handle,
					column:        rowMajorAccess{index: indexValue},
				}
				hasRowMajor = true
			}
			if hasIndex {
				handle = appendExpression(fs.fn, ir.ExprAccessIndex{Base: handle, Index: indexValue})
			} else {
				handle = appendExpression(fs.fn, ir.ExprAccess{Base: handle, Index: indexHandle})
			}
			if !currentType.hasBase {
				return errInvalidAccessType(currentTypeID)
			}
			currentTypeID = currentType.baseID
			override, hasOverride = next, hasNext
		default:
			element := appendExpression(fs.fn, ir.ExprAccess{Base: handle, Index: indexHandle})
			var next loadOverride
			var hasNext bool
			if hasOverride {
				if override.loaded {
					// The index goes deeper inside the transposed value: it
					// selects one scalar of the column.
					next = loadOverride{loaded: true, handle: appendExpression(fs.fn, ir.ExprAccess{Base: override.handle, Index: indexHandle})}
					rowMajor.pointee = pointeeElement
					rowMajor.component = rowMajorAccess{computed: indexHandle, isComputed: true}
				} else {
					// The pending index selects a matrix out of an array of
					// row-major matrices: load that element and transpose it
					// (Rust naga, front/spv/next_block.rs:401-434). A member
					// array of anything else is invalid SPIR-V.
					if !currentType.hasBase {
						return errInvalidAccessType(currentTypeID)
					}
					elementType, err := p.typeLookup(currentType.baseID)
					if err != nil {
						return err
					}
					matrix, isMatrix := p.module.Types[elementType.handle].Inner.(ir.MatrixType)
					if !isMatrix {
						return errInvalidAccessType(currentTypeID)
					}
					loaded := appendExpression(fs.fn, ir.ExprLoad{Pointer: element})
					next = loadOverride{loaded: true, handle: appendExpression(fs.fn, ir.ExprMath{Fun: ir.MathTranspose, Arg: loaded})}
					rowMajor = rowMajorPointer{matrix: matrix, pointee: pointeeMatrix, matrixPointer: element}
					hasRowMajor = true
				}
				hasNext = true
			}
			handle = element
			if !currentType.hasBase {
				return errInvalidAccessType(currentTypeID)
			}
			currentTypeID = currentType.baseID
			override, hasOverride = next, hasNext
		}
	}
	if hasOverride {
		fs.setLoadOverride(resultID, override)
	}
	if hasRowMajor {
		fs.setRowMajorPointer(resultID, rowMajor)
	}
	p.storeExpression(resultID, resultTypeID, blockID, handle)
	return nil
}

// rowMajorOverride is the override a row-major matrix member leaves for the
// load that reads it: the transposed value when the member is the matrix
// itself, and the matrix type a store needs, or a pending override that the
// array index in front of it resolves (Rust naga's LookupLoadOverride,
// front/spv/mod.rs:394).
func (p *parser) rowMajorOverride(fs *functionState, memberTypeID uint32, handle ir.ExpressionHandle) (loadOverride, *ir.MatrixType, bool, error) {
	memberType, err := p.typeLookup(memberTypeID)
	if err != nil {
		return loadOverride{}, nil, false, err
	}
	if matrix, isMatrix := p.module.Types[memberType.handle].Inner.(ir.MatrixType); isMatrix {
		loaded := appendExpression(fs.fn, ir.ExprLoad{Pointer: handle})
		override := loadOverride{loaded: true, handle: appendExpression(fs.fn, ir.ExprMath{Fun: ir.MathTranspose, Arg: loaded})}
		return override, &matrix, true, nil
	}
	return loadOverride{}, nil, true, nil
}

// resolveIndex returns the constant value an index expression holds, if it is
// a plain integer constant reference.
func (p *parser) resolveIndex(fs *functionState, index lookupExpression) (uint32, bool) {
	if int(index.handle) >= len(fs.fn.Expressions) {
		return 0, false
	}
	reference, ok := fs.fn.Expressions[index.handle].Kind.(ir.ExprConstant)
	if !ok {
		return 0, false
	}
	return p.literalConstantValue(reference.Constant)
}

// literalConstantValue resolves a constant to its integer literal value.
func (p *parser) literalConstantValue(constant ir.ConstantHandle) (uint32, bool) {
	if int(constant) >= len(p.module.Constants) {
		return 0, false
	}
	init := p.module.Constants[constant].Init
	if int(init) >= len(p.module.GlobalExpressions) {
		return 0, false
	}
	literal, ok := p.module.GlobalExpressions[init].Kind.(ir.Literal)
	if !ok {
		return 0, false
	}
	switch value := literal.Value.(type) {
	case ir.LiteralU32:
		return uint32(value), true
	case ir.LiteralI32:
		return uint32(value), true
	}
	return 0, false
}

// compositeExtract parses OpCompositeExtract: access indices from a constant.
func (p *parser) compositeExtract(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	if _, err := inst.expectAtLeast(4); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	baseID, err := p.next()
	if err != nil {
		return err
	}
	base, err := p.lookupExpr(baseID)
	if err != nil {
		return err
	}
	handle, err := p.getExprHandle(baseID, base, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	typeID := base.typeID
	for range inst.wc - 4 {
		index, err := p.next()
		if err != nil {
			return err
		}
		typeLookup, err := p.typeLookup(typeID)
		if err != nil {
			return err
		}
		switch p.module.Types[typeLookup.handle].Inner.(type) {
		case ir.StructType:
			member, ok := p.lookupMember[lookupMemberKey{handle: typeLookup.handle, member: index}]
			if !ok {
				return errInvalidAccessType(typeID)
			}
			typeID = member.typeID
		case ir.ArrayType, ir.VectorType, ir.MatrixType:
			if !typeLookup.hasBase {
				return errInvalidAccessType(typeID)
			}
			typeID = typeLookup.baseID
		default:
			return errUnsupportedType(typeLookup.handle)
		}
		handle = appendExpression(fs.fn, ir.ExprAccessIndex{Base: handle, Index: index})
	}
	p.storeExpression(resultID, resultTypeID, blockID, handle)
	return nil
}

// arrayLength parses OpArrayLength: the length of a runtime-sized array at a
// member of a storage buffer, Rust naga's next_block arm.
func (p *parser) arrayLength(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	structureID, err := p.next()
	if err != nil {
		return err
	}
	memberIndex, err := p.next()
	if err != nil {
		return err
	}
	structure, err := p.handleOf(structureID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	member := appendExpression(fs.fn, ir.ExprAccessIndex{Base: structure, Index: memberIndex})
	length := appendExpression(fs.fn, ir.ExprArrayLength{Array: member})
	p.storeExpression(resultID, resultTypeID, blockID, length)
	return nil
}

// compositeInsert parses OpCompositeInsert: the IR has no insert expression,
// so the value is composed anew with the object in place, Rust naga's
// insert_composite.
func (p *parser) compositeInsert(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	id, err := p.next()
	if err != nil {
		return err
	}
	objectID, err := p.next()
	if err != nil {
		return err
	}
	compositeID, err := p.next()
	if err != nil {
		return err
	}
	selections := make([]uint32, 0, int(inst.wc)-5)
	for range int(inst.wc) - 5 {
		index, err := p.next()
		if err != nil {
			return err
		}
		selections = append(selections, index)
	}
	object, err := p.handleOf(objectID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	root, err := p.handleOf(compositeID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	handle, err := p.insertComposite(fs, root, resultTypeID, object, selections)
	if err != nil {
		return err
	}
	p.storeExpression(id, resultTypeID, blockID, handle)
	return nil
}

// insertComposite returns the composite root with object placed at the path
// selections. Every level rebuilds its composite from its components, which is
// what the IR has instead of an insert.
func (p *parser) insertComposite(fs *functionState, root ir.ExpressionHandle, rootTypeID uint32, object ir.ExpressionHandle, selections []uint32) (ir.ExpressionHandle, error) {
	if len(selections) == 0 {
		return object, nil
	}
	selection := selections[0]
	rootLookup, err := p.typeLookup(rootTypeID)
	if err != nil {
		return 0, err
	}
	var count int
	var childTypeID uint32
	switch t := p.module.Types[rootLookup.handle].Inner.(type) {
	case ir.StructType:
		member, ok := p.lookupMember[lookupMemberKey{handle: rootLookup.handle, member: selection}]
		if !ok {
			return 0, errInvalidAccessType(rootTypeID)
		}
		count = len(t.Members)
		childTypeID = member.typeID
	case ir.ArrayType:
		if t.Size.Constant == nil {
			// A runtime-sized array is not a composite type (Rust).
			return 0, errInvalidAccessType(rootTypeID)
		}
		if !rootLookup.hasBase {
			return 0, errInvalidAccessType(rootTypeID)
		}
		count = int(*t.Size.Constant)
		childTypeID = rootLookup.baseID
	case ir.VectorType:
		if !rootLookup.hasBase {
			return 0, errInvalidAccessType(rootTypeID)
		}
		count = int(t.Size)
		childTypeID = rootLookup.baseID
	case ir.MatrixType:
		if !rootLookup.hasBase {
			return 0, errInvalidAccessType(rootTypeID)
		}
		count = int(t.Columns)
		childTypeID = rootLookup.baseID
	default:
		return 0, errInvalidAccessType(rootTypeID)
	}
	// Untrusted input must not amplify: Rust naga rebuilds composites without
	// a bound, so every insert into a large composite costs its whole size.
	// The budget is the module's, not the instruction's: many inserts into one
	// shared composite would otherwise multiply.
	p.compositeInsertExpressions += count
	if p.compositeInsertExpressions > maxCompositeInsertExpressions {
		return 0, errTooManyCompositeInsertComponents
	}
	if int(selection) >= count {
		return 0, errInvalidAccessIndex(selection)
	}
	components := make([]ir.ExpressionHandle, count)
	for index := range count {
		components[index] = appendExpression(fs.fn, ir.ExprAccessIndex{Base: root, Index: uint32(index)})
	}
	element, err := p.insertComposite(fs, components[selection], childTypeID, object, selections[1:])
	if err != nil {
		return 0, err
	}
	components[selection] = element
	return appendExpression(fs.fn, ir.ExprCompose{Type: rootLookup.handle, Components: components}), nil
}

// compositeConstruct parses OpCompositeConstruct, detecting the splat form.
func (p *parser) compositeConstruct(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	if _, err := inst.expectAtLeast(3); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	components := make([]ir.ExpressionHandle, 0, inst.wc-3)
	for range inst.wc - 3 {
		componentID, err := p.next()
		if err != nil {
			return err
		}
		handle, err := p.handleOf(componentID, fs, consumer, block, bodyIdx)
		if err != nil {
			return err
		}
		components = append(components, handle)
	}
	ty, err := p.typeLookup(resultTypeID)
	if err != nil {
		return err
	}
	var expression ir.ExpressionKind = ir.ExprCompose{Type: ty.handle, Components: components}
	if vector, ok := p.module.Types[ty.handle].Inner.(ir.VectorType); ok &&
		len(components) == int(vector.Size) && allEqual(components) {
		expression = ir.ExprSplat{Size: vector.Size, Value: components[0]}
	}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// allEqual reports whether every handle equals the first.
func allEqual(handles []ir.ExpressionHandle) bool {
	for _, handle := range handles[1:] {
		if handle != handles[0] {
			return false
		}
	}
	return true
}

// load parses OpLoad. An image or a sampler is not loaded: the handle is
// passed through, as in Rust naga.
func (p *parser) load(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	if _, err := inst.expectAtLeast(4); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	pointerID, err := p.next()
	if err != nil {
		return err
	}
	if inst.wc != 4 {
		if err := inst.expect(5); err != nil {
			return err
		}
		// The memory access operand is ignored.
		if _, err := p.next(); err != nil {
			return err
		}
	}
	pointer, err := p.lookupExpr(pointerID)
	if err != nil {
		return err
	}
	pointerHandle, err := p.getExprHandle(pointerID, pointer, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	// A load of a combined image sampler variable yields the image and the
	// sampler halves at once (design §12); the value is the image.
	if global, ok := fs.fn.Expressions[pointerHandle].Kind.(ir.ExprGlobalVariable); ok {
		if sampler, ok := fs.combinedSamplerExpr[global.Variable]; ok {
			p.lookupSampledImage[resultID] = lookupSampledImage{image: pointerHandle, sampler: sampler}
			p.storeExpression(resultID, resultTypeID, blockID, pointerHandle)
			return nil
		}
	}
	// A pointer that reached a row-major matrix carries the transposed value
	// the access chain side-loaded, and the load yields it instead of reading
	// the column-major layout (Rust naga, front/spv/next_block.rs:750-759). A
	// pending override means the load reads a whole array of row-major
	// matrices, which no single expression can transpose element-wise: Rust
	// falls back to a plain load here, and so does this frontend.
	if override, ok := fs.loadOverrides[pointerID]; ok && override.loaded {
		if override.stale {
			// A store since the chain was parsed may have overwritten the
			// side-loaded value: read the memory again.
			override, err = p.rowMajorValue(fs, pointerID)
			if err != nil {
				return err
			}
			fs.setLoadOverride(pointerID, override)
		}
		p.storeExpression(resultID, resultTypeID, blockID, override.handle)
		return nil
	}
	pointerType, err := p.typeLookup(pointer.typeID)
	if err != nil {
		return err
	}
	handle := pointerHandle
	switch p.module.Types[pointerType.handle].Inner.(type) {
	case ir.ImageType, ir.SamplerType:
	default:
		handle = appendExpression(fs.fn, ir.ExprLoad{Pointer: pointerHandle})
	}
	p.storeExpression(resultID, resultTypeID, blockID, handle)
	return nil
}

// store parses OpStore.
func (p *parser) store(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	if _, err := inst.expectAtLeast(3); err != nil {
		return err
	}
	pointerID, err := p.next()
	if err != nil {
		return err
	}
	valueID, err := p.next()
	if err != nil {
		return err
	}
	if inst.wc != 3 {
		if err := inst.expect(4); err != nil {
			return err
		}
		// The memory access operand is ignored.
		if _, err := p.next(); err != nil {
			return err
		}
	}
	pointer, err := p.handleOf(pointerID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	value, err := p.handleOf(valueID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	if override, ok := fs.loadOverrides[pointerID]; ok {
		return p.rowMajorStore(fs, pointerID, pointer, value, override, consumer, block)
	}
	flushBeforeStatement(consumer, fs.fn.Expressions, block)
	*block = append(*block, ir.Statement{Kind: ir.StmtStore{Pointer: pointer, Value: value}})
	consumer.startWith(fs.fn.Expressions)
	return nil
}

// storePair is one store a row-major translation emits.
type storePair struct {
	pointer ir.ExpressionHandle
	value   ir.ExpressionHandle
}

// appendStores flushes the expressions the stores need and appends them.
func appendStores(consumer *emitter, fs *functionState, block *ir.Block, pairs []storePair) {
	flushBeforeStatement(consumer, fs.fn.Expressions, block)
	for _, pair := range pairs {
		*block = append(*block, ir.Statement{Kind: ir.StmtStore{Pointer: pair.pointer, Value: pair.value}})
	}
	consumer.startWith(fs.fn.Expressions)
}

// rowMajorStore writes a value through a pointer that reached a row-major
// matrix. The IR has only column-major matrices, so the memory of a row-major
// matrix is the IR's transposed matrix: a whole-matrix store writes
// Transpose(value) there, and a store to a column or to a single element writes
// the SPIR-V element [c][r] at the IR element [r][c] — the access indices are
// reversed. The translation applies to square matrices only: the transpose maps
// the two layouts onto each other only when the row and column counts are
// equal. Rust naga writes the value untransposed (front/spv/next_block.rs:
// 771-793), so a shader does not read back what it wrote; the SPIR-V spec
// (RowMajor, OpStore) decides.
func (p *parser) rowMajorStore(fs *functionState, pointerID uint32, pointer, value ir.ExpressionHandle, override loadOverride, consumer *emitter, block *ir.Block) error {
	rowMajor, ok := fs.rowMajorPointers[pointerID]
	if !ok || !override.loaded {
		// A whole array of row-major matrices would need every element
		// transposed on its own: the IR has no such store.
		return errStoreRowMajorArray
	}
	if rowMajor.matrix.Columns != rowMajor.matrix.Rows {
		return errStoreRowMajorNonSquare
	}
	switch rowMajor.pointee {
	case pointeeMatrix:
		transposed := appendExpression(fs.fn, ir.ExprMath{Fun: ir.MathTranspose, Arg: value})
		appendStores(consumer, fs, block, []storePair{{pointer: pointer, value: transposed}})
	case pointeeColumn:
		// One store per component: a column of a row-major matrix is strided
		// in memory, so no single pointer reaches it.
		pairs := make([]storePair, rowMajor.matrix.Rows)
		for row := range rowMajor.matrix.Rows {
			columnPointer := appendExpression(fs.fn, ir.ExprAccessIndex{Base: rowMajor.matrixPointer, Index: uint32(row)})
			pairs[row] = storePair{
				pointer: p.rowMajorIndex(fs, columnPointer, rowMajor.column),
				value:   appendExpression(fs.fn, ir.ExprAccessIndex{Base: value, Index: uint32(row)}),
			}
		}
		appendStores(consumer, fs, block, pairs)
	case pointeeElement:
		element := p.rowMajorElement(fs, rowMajor)
		appendStores(consumer, fs, block, []storePair{{pointer: element, value: value}})
	}
	// The store may have overwritten the memory any side-loaded row-major value
	// was read from: a later load must read it again.
	p.invalidateRowMajorValues(fs)
	return nil
}

// rowMajorIndex applies an access to a pointer or a composite value.
func (p *parser) rowMajorIndex(fs *functionState, base ir.ExpressionHandle, access rowMajorAccess) ir.ExpressionHandle {
	if access.isComputed {
		return appendExpression(fs.fn, ir.ExprAccess{Base: base, Index: access.computed})
	}
	return appendExpression(fs.fn, ir.ExprAccessIndex{Base: base, Index: access.index})
}

// rowMajorElement returns the pointer to the IR element the SPIR-V scalar
// [column][component] of a row-major matrix occupies: IR element [component]
// [column], because the memory of a row-major matrix is the IR's transposed
// matrix.
func (p *parser) rowMajorElement(fs *functionState, rowMajor rowMajorPointer) ir.ExpressionHandle {
	return p.rowMajorIndex(fs, p.rowMajorIndex(fs, rowMajor.matrixPointer, rowMajor.component), rowMajor.column)
}

// rowMajorTransposed loads the matrix a row-major pointer chain reached and
// transposes it: the value the shader sees.
func (p *parser) rowMajorTransposed(fs *functionState, rowMajor rowMajorPointer) ir.ExpressionHandle {
	loaded := appendExpression(fs.fn, ir.ExprLoad{Pointer: rowMajor.matrixPointer})
	return appendExpression(fs.fn, ir.ExprMath{Fun: ir.MathTranspose, Arg: loaded})
}

// rowMajorValue returns the value a load of a row-major pointer reads now: a
// store invalidated the side-loaded value, so the memory is read again — in the
// same shape the access chain side-loaded, from the pointer the chain reached.
func (p *parser) rowMajorValue(fs *functionState, pointerID uint32) (loadOverride, error) {
	rowMajor, ok := fs.rowMajorPointers[pointerID]
	if !ok {
		return loadOverride{}, errInvalidAccess
	}
	switch rowMajor.pointee {
	case pointeeMatrix:
		return loadOverride{loaded: true, handle: p.rowMajorTransposed(fs, rowMajor)}, nil
	case pointeeColumn:
		return loadOverride{loaded: true, handle: p.rowMajorIndex(fs, p.rowMajorTransposed(fs, rowMajor), rowMajor.column)}, nil
	case pointeeElement:
		column := p.rowMajorIndex(fs, p.rowMajorTransposed(fs, rowMajor), rowMajor.column)
		return loadOverride{loaded: true, handle: p.rowMajorIndex(fs, column, rowMajor.component)}, nil
	}
	return loadOverride{}, nil
}

// invalidateRowMajorValues marks every side-loaded row-major value stale: a
// store may have written the memory any of them was read from, and a later load
// through a row-major pointer must read the memory again.
func (p *parser) invalidateRowMajorValues(fs *functionState) {
	for id, override := range fs.loadOverrides {
		if override.loaded {
			override.stale = true
			fs.setLoadOverride(id, override)
		}
	}
}

// unaryOp parses a unary operation. A sign-adjusted one casts the operand to
// the result's scalar kind when the types differ, as Rust naga does.
func (p *parser) unaryOp(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, op ir.UnaryOperator, signAdjusted bool) error {
	if err := inst.expect(4); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	operandID, err := p.next()
	if err != nil {
		return err
	}
	operand, err := p.lookupExpr(operandID)
	if err != nil {
		return err
	}
	handle, err := p.getExprHandle(operandID, operand, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	if signAdjusted && operand.typeID != resultTypeID {
		resultType, err := p.typeLookup(resultTypeID)
		if err != nil {
			return err
		}
		kind, ok := scalarKind(p.module.Types[resultType.handle].Inner)
		if !ok {
			return errInvalidAsType(resultType.handle)
		}
		handle = appendExpression(fs.fn, ir.ExprAs{Expr: handle, Kind: kind})
	}
	expression := ir.ExprUnary{Op: op, Expr: handle}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// signAnchor says which type the operands of a binary operation are cast to.
type signAnchor uint8

const (
	signAnchorResult signAnchor = iota
	signAnchorOperand
)

// binaryOp parses a binary operation without sign adjustment.
func (p *parser) binaryOp(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, op ir.BinaryOperator) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	left, err := p.handleOf(leftID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	right, err := p.handleOf(rightID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	op = p.componentwiseLogicalOp(op, resultTypeID)
	expression := ir.ExprBinary{Op: op, Left: left, Right: right}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// componentwiseLogicalOp maps OpLogicalAnd and OpLogicalOr on bool vectors
// to the IR's componentwise And and InclusiveOr: the IR's LogicalAnd and
// LogicalOr take scalars only (Rust naga's typifier). Rust naga's frontend
// maps them to LogicalAnd and LogicalOr regardless, which its own validator
// rejects for vectors.
func (p *parser) componentwiseLogicalOp(op ir.BinaryOperator, resultTypeID uint32) ir.BinaryOperator {
	if op != ir.BinaryLogicalAnd && op != ir.BinaryLogicalOr {
		return op
	}
	result, ok := p.lookupType[resultTypeID]
	if !ok {
		return op
	}
	if _, vector := p.module.Types[result.handle].Inner.(ir.VectorType); !vector {
		return op
	}
	if op == ir.BinaryLogicalAnd {
		return ir.BinaryAnd
	}
	return ir.BinaryInclusiveOr
}

// binaryOpSignAdjusted parses a binary operation whose operands are cast to
// the result's (or the first operand's) scalar kind when their types differ.
func (p *parser) binaryOpSignAdjusted(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, op ir.BinaryOperator, anchor signAnchor) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	leftLookup, err := p.lookupExpr(leftID)
	if err != nil {
		return err
	}
	left, err := p.getExprHandle(leftID, leftLookup, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	rightLookup, err := p.lookupExpr(rightID)
	if err != nil {
		return err
	}
	right, err := p.getExprHandle(rightID, rightLookup, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}

	expectedTypeID := resultTypeID
	if anchor == signAnchorOperand {
		expectedTypeID = leftLookup.typeID
	}
	expectedType, err := p.typeLookup(expectedTypeID)
	if err != nil {
		return err
	}
	kind, ok := scalarKind(p.module.Types[expectedType.handle].Inner)
	if !ok {
		return errInvalidAsType(expectedType.handle)
	}
	if leftLookup.typeID != expectedTypeID {
		left = appendExpression(fs.fn, ir.ExprAs{Expr: left, Kind: kind})
	}
	if rightLookup.typeID != expectedTypeID {
		right = appendExpression(fs.fn, ir.ExprAs{Expr: right, Kind: kind})
	}
	expression := ir.ExprBinary{Op: op, Left: left, Right: right}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// intComparison parses a signed or unsigned integer comparison: both operands
// are cast to the comparison's kind when they differ from it.
func (p *parser) intComparison(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, op ir.BinaryOperator, kind ir.ScalarKind) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	leftLookup, err := p.lookupExpr(leftID)
	if err != nil {
		return err
	}
	left, err := p.getExprHandle(leftID, leftLookup, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	rightLookup, err := p.lookupExpr(rightID)
	if err != nil {
		return err
	}
	right, err := p.getExprHandle(rightID, rightLookup, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	leftKind, err := p.expressionScalarKind(leftLookup.typeID)
	if err != nil {
		return err
	}
	if leftKind != kind {
		left = appendExpression(fs.fn, ir.ExprAs{Expr: left, Kind: kind})
	}
	rightKind, err := p.expressionScalarKind(rightLookup.typeID)
	if err != nil {
		return err
	}
	if rightKind != kind {
		right = appendExpression(fs.fn, ir.ExprAs{Expr: right, Kind: kind})
	}
	expression := ir.ExprBinary{Op: op, Left: left, Right: right}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// expressionScalarKind returns the scalar kind of an expression's type.
func (p *parser) expressionScalarKind(typeID uint32) (ir.ScalarKind, error) {
	ty, err := p.typeLookup(typeID)
	if err != nil {
		return 0, err
	}
	kind, ok := scalarKind(p.module.Types[ty.handle].Inner)
	if !ok {
		return 0, errInvalidAsType(ty.handle)
	}
	return kind, nil
}

// shiftOp parses a shift: the shift amount is always converted to unsigned.
func (p *parser) shiftOp(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	op, err := mapBinaryOperator(inst.op)
	if err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	left, err := p.handleOf(leftID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	right, err := p.handleOf(rightID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	right = appendExpression(fs.fn, ir.ExprAs{Expr: right, Kind: ir.ScalarUint})
	expression := ir.ExprBinary{Op: op, Left: left, Right: right}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// signedModulo parses OpSMod as x - y * int(floor(float(x) / float(y))), as
// Rust naga does.
func (p *parser) signedModulo(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	left, err := p.handleOf(leftID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	right, err := p.handleOf(rightID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	resultType, err := p.typeLookup(resultTypeID)
	if err != nil {
		return err
	}
	scalar, ok := scalarOf(p.module.Types[resultType.handle].Inner)
	if !ok {
		return errInvalidAsType(resultType.handle)
	}
	kind := scalar.Kind
	// The convert width is the scalar width. Deviation from Rust naga, which
	// passes the type's byte size (next_block.rs, the SMod arm): 12 for a
	// vec3<i32>, an invalid width that fails validation.
	width := scalar.Width
	leftCast := appendExpression(fs.fn, ir.ExprAs{Expr: left, Kind: ir.ScalarFloat, Convert: &width})
	rightCast := appendExpression(fs.fn, ir.ExprAs{Expr: right, Kind: ir.ScalarFloat, Convert: &width})
	division := appendExpression(fs.fn, ir.ExprBinary{Op: ir.BinaryDivide, Left: leftCast, Right: rightCast})
	floor := appendExpression(fs.fn, ir.ExprMath{Fun: ir.MathFloor, Arg: division})
	cast := appendExpression(fs.fn, ir.ExprAs{Expr: floor, Kind: kind, Convert: &width})
	multiply := appendExpression(fs.fn, ir.ExprBinary{Op: ir.BinaryMultiply, Left: cast, Right: right})
	subtract := appendExpression(fs.fn, ir.ExprBinary{Op: ir.BinarySubtract, Left: left, Right: multiply})
	p.storeExpression(resultID, resultTypeID, blockID, subtract)
	return nil
}

// floatModulo parses OpFMod as x - y * floor(x / y).
func (p *parser) floatModulo(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	left, err := p.handleOf(leftID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	right, err := p.handleOf(rightID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	division := appendExpression(fs.fn, ir.ExprBinary{Op: ir.BinaryDivide, Left: left, Right: right})
	floor := appendExpression(fs.fn, ir.ExprMath{Fun: ir.MathFloor, Arg: division})
	multiply := appendExpression(fs.fn, ir.ExprBinary{Op: ir.BinaryMultiply, Left: floor, Right: right})
	subtract := appendExpression(fs.fn, ir.ExprBinary{Op: ir.BinarySubtract, Left: left, Right: multiply})
	p.storeExpression(resultID, resultTypeID, blockID, subtract)
	return nil
}

// relational parses OpAny, OpAll, OpIsNan and OpIsInf.
func (p *parser) relational(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, op spvenums.Op) error {
	fun, err := mapRelationalFunction(op)
	if err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	argumentID, err := p.next()
	if err != nil {
		return err
	}
	argument, err := p.handleOf(argumentID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	expression := ir.ExprRelational{Fun: fun, Argument: argument}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// selectExpr parses OpSelect.
func (p *parser) selectExpr(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	conditionID, err := p.next()
	if err != nil {
		return err
	}
	acceptID, err := p.next()
	if err != nil {
		return err
	}
	rejectID, err := p.next()
	if err != nil {
		return err
	}
	condition, err := p.handleOf(conditionID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	accept, err := p.handleOf(acceptID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	reject, err := p.handleOf(rejectID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	expression := ir.ExprSelect{Condition: condition, Accept: accept, Reject: reject}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// vectorShuffle parses OpVectorShuffle into a swizzle where it is one, and into
// an access-and-compose otherwise, as Rust naga does.
func (p *parser) vectorShuffle(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	firstID, err := p.next()
	if err != nil {
		return err
	}
	secondID, err := p.next()
	if err != nil {
		return err
	}
	firstLookup, err := p.lookupExpr(firstID)
	if err != nil {
		return err
	}
	firstType, err := p.typeLookup(firstLookup.typeID)
	if err != nil {
		return err
	}
	first, ok := p.module.Types[firstType.handle].Inner.(ir.VectorType)
	if !ok {
		return errInvalidInnerType(firstLookup.typeID)
	}
	firstHandle, err := p.getExprHandle(firstID, firstLookup, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	secondLookup, err := p.lookupExpr(secondID)
	if err != nil {
		return err
	}
	secondType, err := p.typeLookup(secondLookup.typeID)
	if err != nil {
		return err
	}
	second, ok := p.module.Types[secondType.handle].Inner.(ir.VectorType)
	if !ok {
		return errInvalidInnerType(secondLookup.typeID)
	}
	secondHandle, err := p.getExprHandle(secondID, secondLookup, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}

	count := inst.wc - 5
	indices := make([]uint32, 0, count)
	maxComponent := uint32(0)
	for range count {
		index, err := p.next()
		if err != nil {
			return err
		}
		if index == ^uint32(0) {
			// Undefined components read as X.
			index = 0
		}
		maxComponent = max(maxComponent, index)
		indices = append(indices, index)
	}

	// The result of a shuffle is a vector, which holds at most four
	// components in the IR. Rust does not look at the result type on the
	// swizzle path; refusing a non-vector here only rejects invalid SPIR-V.
	resultType, err := p.typeLookup(resultTypeID)
	if err != nil {
		return err
	}
	if _, ok := p.module.Types[resultType.handle].Inner.(ir.VectorType); !ok {
		return errInvalidInnerType(resultTypeID)
	}

	var expression ir.ExpressionKind
	if maxComponent < uint32(first.Size) {
		// Rust naga maps every size beyond three to four.
		size := ir.Vec4
		switch len(indices) {
		case 2:
			size = ir.Vec2
		case 3:
			size = ir.Vec3
		}
		pattern := [4]ir.SwizzleComponent{ir.SwizzleX, ir.SwizzleX, ir.SwizzleX, ir.SwizzleX}
		// Rust zips the pattern with the indices, so components past the
		// fourth are dropped (next_block.rs, the VectorShuffle arm).
		for i, index := range indices[:min(len(indices), len(pattern))] {
			switch index {
			case 0:
				pattern[i] = ir.SwizzleX
			case 1:
				pattern[i] = ir.SwizzleY
			case 2:
				pattern[i] = ir.SwizzleZ
			default:
				pattern[i] = ir.SwizzleW
			}
		}
		expression = ir.ExprSwizzle{Size: size, Vector: firstHandle, Pattern: pattern}
	} else {
		components := make([]ir.ExpressionHandle, 0, len(indices))
		for _, index := range indices {
			switch {
			case index < uint32(first.Size):
				components = append(components, appendExpression(fs.fn, ir.ExprAccessIndex{Base: firstHandle, Index: index}))
			case index < uint32(first.Size)+uint32(second.Size):
				components = append(components, appendExpression(fs.fn, ir.ExprAccessIndex{Base: secondHandle, Index: index - uint32(first.Size)}))
			default:
				return errInvalidAccessIndex(index)
			}
		}
		expression = ir.ExprCompose{Type: resultType.handle, Components: components}
	}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// convertExpr parses OpBitcast and the Convert* instructions into an As
// expression.
func (p *parser) convertExpr(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	valueID, err := p.next()
	if err != nil {
		return err
	}
	value, err := p.handleOf(valueID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	resultType, err := p.typeLookup(resultTypeID)
	if err != nil {
		return err
	}
	scalar, ok := scalarOf(p.module.Types[resultType.handle].Inner)
	if !ok {
		return errInvalidAsType(resultType.handle)
	}
	as := ir.ExprAs{Expr: value, Kind: scalar.Kind}
	switch {
	case scalar.Kind == ir.ScalarBool:
		width := uint8(1)
		as.Convert = &width
	case inst.op == spvenums.OpBitcast:
	default:
		width := scalar.Width
		as.Convert = &width
	}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, as))
	return nil
}

// transpose parses OpTranspose.
func (p *parser) transpose(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	matrixID, err := p.next()
	if err != nil {
		return err
	}
	matrix, err := p.handleOf(matrixID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	expression := ir.ExprMath{Fun: ir.MathTranspose, Arg: matrix}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// mathBinary parses a two-argument math function written as its own
// instruction, OpDot.
func (p *parser) mathBinary(fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, fun ir.MathFunction) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	leftID, err := p.next()
	if err != nil {
		return err
	}
	rightID, err := p.next()
	if err != nil {
		return err
	}
	left, err := p.handleOf(leftID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	right, err := p.handleOf(rightID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	expression := ir.ExprMath{Fun: fun, Arg: left, Arg1: &right}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// extInst parses OpExtInst of the GLSL.std.450 set into a math function.
func (p *parser) extInst(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	setID, err := p.next()
	if err != nil {
		return err
	}
	if p.hasExtNonSemantic && setID == p.extNonSemanticID {
		for range inst.wc - 4 {
			if _, err := p.next(); err != nil {
				return err
			}
		}
		return nil
	}
	if !p.hasExtGLSLID || setID != p.extGLSLID {
		return errUnsupportedExtInstSet(setID)
	}
	instructionID, err := p.next()
	if err != nil {
		return err
	}
	fun, err := mapGlslStd450(spvenums.GlslStd450(instructionID))
	if err != nil {
		return err
	}
	argumentCount := mathArgumentCount(fun)
	if err := inst.expect(5 + uint16(argumentCount)); err != nil {
		return err
	}
	kind, signed := glslStd450Signedness(spvenums.GlslStd450(instructionID))
	arguments := make([]ir.ExpressionHandle, 0, argumentCount)
	for range argumentCount {
		argumentID, err := p.next()
		if err != nil {
			return err
		}
		lookup, err := p.lookupExpr(argumentID)
		if err != nil {
			return err
		}
		handle, err := p.getExprHandle(argumentID, lookup, fs, consumer, block, bodyIdx)
		if err != nil {
			return err
		}
		if signed {
			if handle, err = p.castToKind(fs, handle, lookup.typeID, kind); err != nil {
				return err
			}
		}
		arguments = append(arguments, handle)
	}
	expression := ir.ExprMath{Fun: fun, Arg: arguments[0]}
	if len(arguments) > 1 {
		expression.Arg1 = &arguments[1]
	}
	if len(arguments) > 2 {
		expression.Arg2 = &arguments[2]
	}
	if len(arguments) > 3 {
		expression.Arg3 = &arguments[3]
	}
	result := appendExpression(fs.fn, expression)
	if signed {
		resultKind, err := p.expressionScalarKind(resultTypeID)
		if err != nil {
			return err
		}
		if resultKind != kind {
			result = appendExpression(fs.fn, ir.ExprAs{Expr: result, Kind: resultKind})
		}
	}
	p.storeExpression(resultID, resultTypeID, blockID, result)
	return nil
}

// glslStd450Signedness is the integer kind a GLSL.std.450 instruction reads
// its operands as, if it is one whose name gives it: SMin compares as
// signed, UMin as unsigned, whatever the signedness of the operand and
// result types, which SPIR-V lets differ (naga's own SPIR-V writes UMin of
// a signed index for a restricted access).
func glslStd450Signedness(op spvenums.GlslStd450) (ir.ScalarKind, bool) {
	switch op {
	case spvenums.GlslStd450SAbs, spvenums.GlslStd450SSign, spvenums.GlslStd450SMin,
		spvenums.GlslStd450SMax, spvenums.GlslStd450SClamp, spvenums.GlslStd450FindSMsb:
		return ir.ScalarSint, true
	case spvenums.GlslStd450UMin, spvenums.GlslStd450UMax, spvenums.GlslStd450UClamp,
		spvenums.GlslStd450FindUMsb:
		return ir.ScalarUint, true
	}
	return 0, false
}

// castToKind bitcasts handle, an expression of type typeID, to kind if its
// scalar kind is another.
func (p *parser) castToKind(fs *functionState, handle ir.ExpressionHandle, typeID uint32, kind ir.ScalarKind) (ir.ExpressionHandle, error) {
	have, err := p.expressionScalarKind(typeID)
	if err != nil || have == kind {
		return handle, err
	}
	return appendExpression(fs.fn, ir.ExprAs{Expr: handle, Kind: kind}), nil
}

// derivative parses one of the OpDPdx family.
func (p *parser) derivative(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32, axis ir.DerivativeAxis, control ir.DerivativeControl) error {
	if err := inst.expect(4); err != nil {
		return err
	}
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	argumentID, err := p.next()
	if err != nil {
		return err
	}
	argument, err := p.handleOf(argumentID, fs, consumer, block, bodyIdx)
	if err != nil {
		return err
	}
	expression := ir.ExprDerivative{Axis: axis, Control: control, Expr: argument}
	p.storeExpression(resultID, resultTypeID, blockID, appendExpression(fs.fn, expression))
	return nil
}

// functionCall parses OpFunctionCall (Rust naga's next_block.rs arm). The
// callee may not be parsed yet, so the call and its result hold a placeholder
// handle that patchCalls replaces once every function is parsed.
func (p *parser) functionCall(inst instruction, fs *functionState, consumer *emitter, block *ir.Block, bodyIdx int, blockID uint32) error {
	argumentCount, err := inst.expectAtLeast(4)
	if err != nil {
		return err
	}
	offset := uint32(p.instOffset)
	resultTypeID, err := p.next()
	if err != nil {
		return err
	}
	resultID, err := p.next()
	if err != nil {
		return err
	}
	calleeID, err := p.next()
	if err != nil {
		return err
	}
	arguments := make([]ir.ExpressionHandle, 0, argumentCount)
	argumentTypeIDs := make([]uint32, 0, argumentCount)
	for range argumentCount {
		argumentID, err := p.next()
		if err != nil {
			return err
		}
		lookup, err := p.lookupExpr(argumentID)
		if err != nil {
			return err
		}
		handle, err := p.getExprHandle(argumentID, lookup, fs, consumer, block, bodyIdx)
		if err != nil {
			return err
		}
		arguments = append(arguments, handle)
		argumentTypeIDs = append(argumentTypeIDs, lookup.typeID)
	}

	flushBeforeStatement(consumer, fs.fn.Expressions, block)
	function := p.addCall(callNode{id: fs.id}, deferredCall{
		callee:          calleeID,
		argumentTypeIDs: argumentTypeIDs,
		resultTypeID:    resultTypeID,
		offset:          offset,
	})
	var result *ir.ExpressionHandle
	if !(p.hasVoidType && p.voidTypeID == resultTypeID) {
		handle := appendExpression(fs.fn, ir.ExprCallResult{Function: function})
		p.storeExpression(resultID, resultTypeID, blockID, handle)
		result = &handle
	}
	*block = append(*block, ir.Statement{Kind: ir.StmtCall{
		Function:  function,
		Arguments: arguments,
		Result:    result,
	}})
	consumer.startWith(fs.fn.Expressions)
	return nil
}

// controlBarrier parses OpControlBarrier. Only a workgroup or subgroup
// execution scope is expressible in the IR; another scope is a warning and
// no statement, as in Rust naga.
func (p *parser) controlBarrier(inst instruction, fs *functionState, consumer *emitter, block *ir.Block) error {
	if err := inst.expect(4); err != nil {
		return err
	}
	execScopeID, err := p.next()
	if err != nil {
		return err
	}
	if _, err := p.next(); err != nil { // memory scope
		return err
	}
	semanticsID, err := p.next()
	if err != nil {
		return err
	}
	execScope, err := p.constantValue(execScopeID, errInvalidBarrierScope)
	if err != nil {
		return err
	}
	semantics, err := p.constantValue(semanticsID, errInvalidBarrierMemorySemantics)
	if err != nil {
		return err
	}
	if execScope != uint32(spvenums.ScopeWorkgroup) && execScope != uint32(spvenums.ScopeSubgroup) {
		p.warnf("Unsupported barrier execution scope: %d", execScope)
		return nil
	}
	flags := barrierFlags(0, semantics)
	flushBeforeStatement(consumer, fs.fn.Expressions, block)
	*block = append(*block, ir.Statement{Kind: ir.StmtControlBarrier{Flags: flags}})
	consumer.startWith(fs.fn.Expressions)
	return nil
}

// memoryBarrier parses OpMemoryBarrier.
func (p *parser) memoryBarrier(inst instruction, fs *functionState, consumer *emitter, block *ir.Block) error {
	if err := inst.expect(3); err != nil {
		return err
	}
	scopeID, err := p.next()
	if err != nil {
		return err
	}
	semanticsID, err := p.next()
	if err != nil {
		return err
	}
	scope, err := p.constantValue(scopeID, errInvalidBarrierScope)
	if err != nil {
		return err
	}
	semantics, err := p.constantValue(semanticsID, errInvalidBarrierMemorySemantics)
	if err != nil {
		return err
	}
	var flags ir.BarrierFlags
	switch spvenums.Scope(scope) {
	case spvenums.ScopeDevice:
		flags = ir.BarrierStorage
	case spvenums.ScopeWorkgroup:
		flags = ir.BarrierWorkGroup
	case spvenums.ScopeSubgroup:
		flags = ir.BarrierSubGroup
	}
	flags = barrierFlags(flags, semantics)
	flushBeforeStatement(consumer, fs.fn.Expressions, block)
	*block = append(*block, ir.Statement{Kind: ir.StmtMemoryBarrier{Flags: flags}})
	consumer.startWith(fs.fn.Expressions)
	return nil
}

// barrierFlags sets the flags the memory semantics word names.
func barrierFlags(flags ir.BarrierFlags, semantics uint32) ir.BarrierFlags {
	if semantics&uint32(spvenums.MemorySemanticsUniformMemory) != 0 {
		flags |= ir.BarrierStorage
	}
	if semantics&uint32(spvenums.MemorySemanticsWorkgroupMemory) != 0 {
		flags |= ir.BarrierWorkGroup
	}
	if semantics&uint32(spvenums.MemorySemanticsSubgroupMemory) != 0 {
		flags |= ir.BarrierSubGroup
	}
	if semantics&uint32(spvenums.MemorySemanticsImageMemory) != 0 {
		flags |= ir.BarrierTexture
	}
	return flags
}

// constantValue resolves a barrier operand constant to its integer value.
func (p *parser) constantValue(id uint32, errorFor func(uint32) *Error) (uint32, error) {
	constant, err := p.constantLookup(id)
	if err != nil {
		return 0, err
	}
	if constant.kind.constant != nil {
		if value, ok := p.literalConstantValue(*constant.kind.constant); ok {
			return value, nil
		}
	}
	return 0, errorFor(id)
}
