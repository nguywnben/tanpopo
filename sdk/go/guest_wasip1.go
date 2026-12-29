//go:build wasip1

// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package tanpopo

import (
	"context"
	"unsafe"
)

// GuestHandler is the author-registered handler invoked by the Wasm
// exports below. Set it from an init() in the guest main package:
//
//	func init() { tanpopo.GuestHandler = MyHandler{} }
var GuestHandler any

// Bump arenas backing tanpopo_alloc and slice outputs. The host writes
// inputs through tanpopo_alloc pointers and reads outputs from the
// packed (ptr,len) result, both inside this module's linear memory.
// Arenas start with reserved capacity so growth (which would move the
// backing store under host-held pointers) is rare; see CR R2 optional.
var (
	inArena  = make([]byte, 0, 4<<20)
	inOffset int
	outArena = make([]byte, 0, 4<<20)
)

func growArena(arena []byte, need int) []byte {
	if cap(arena) >= need {
		// Extend within reserved capacity: backing store (and thus
		// every host-held pointer into it) stays put.
		return arena[:need]
	}
	grown := make([]byte, need)
	copy(grown, arena)
	return grown
}

//go:wasmexport tanpopo_alloc
func tanpopoAlloc(n int32) int32 {
	if n <= 0 {
		inArena = growArena(inArena, 1)
		return int32(uintptr(unsafe.Pointer(&inArena[0])))
	}
	inArena = growArena(inArena, inOffset+int(n))
	ptr := int32(uintptr(unsafe.Pointer(&inArena[inOffset])))
	inOffset += int(n)
	return ptr
}

func sliceExport(op string, ptr, length int32) int64 {
	var input []byte
	if length > 0 {
		input = unsafe.Slice((*byte)(unsafe.Pointer(uintptr(ptr))), int(length))
	}
	// CR R2: trap on handler error instead of emitting "null" (which
	// the host unmarshals as a silent zero-value output). A panicking
	// guest surfaces as a host ExecutionFault for quarantine triage.
	if GuestHandler == nil {
		panic("tanpopo-sdk: no GuestHandler registered")
	}
	out, err := Handle(context.Background(), GuestHandler, op, input)
	if err != nil {
		panic(err.Error())
	}
	outArena = growArena(outArena, len(out))
	copy(outArena, out)
	outPtr := uint32(uintptr(unsafe.Pointer(&outArena[0])))
	return (int64(outPtr) << 32) | int64(uint32(len(out)))
}

//go:wasmexport transform
func exportTransform(ptr, length int32) int64 { return sliceExport("transform_request", ptr, length) }

//go:wasmexport transform_request
func exportTransformRequest(ptr, length int32) int64 {
	return sliceExport("transform_request", ptr, length)
}

//go:wasmexport build_validation_probe
func exportBuildValidationProbe(ptr, length int32) int64 {
	return sliceExport("build_validation_probe", ptr, length)
}

//go:wasmexport verify_validation_result
func exportVerifyValidationResult(ptr, length int32) int64 {
	return sliceExport("verify_validation_result", ptr, length)
}

//go:wasmexport transform_response
func exportTransformResponse(ptr, length int32) int64 {
	return sliceExport("transform_response", ptr, length)
}

//go:wasmexport transform_stream_chunk
func exportTransformStreamChunk(ptr, length int32) int64 {
	return sliceExport("transform_stream_chunk", ptr, length)
}

//go:wasmexport normalize_error
func exportNormalizeError(ptr, length int32) int64 {
	return sliceExport("normalize_error", ptr, length)
}

//go:wasmexport extract_usage
func exportExtractUsage(ptr, length int32) int64 { return sliceExport("extract_usage", ptr, length) }

//go:wasmexport inspect_native_request
func exportInspectNativeRequest(ptr, length int32) int64 {
	return sliceExport("inspect_native_request", ptr, length)
}

//go:wasmexport evaluate_guardrail
func exportEvaluateGuardrail(ptr, length int32) int64 {
	return sliceExport("evaluate_guardrail", ptr, length)
}

//go:wasmexport discover_models
func exportDiscoverModels(ptr, length int32) int64 {
	return sliceExport("discover_models", ptr, length)
}

//go:wasmexport evaluate_auth
func exportEvaluateAuth(ptr, length int32) int64 { return sliceExport("evaluate_auth", ptr, length) }

//go:wasmexport evaluate_stream_window
func exportEvaluateStreamWindow(ptr, length int32) int64 {
	return sliceExport("evaluate_stream_window", ptr, length)
}

//go:wasmexport score_candidates
func exportScoreCandidates(ptr, length int32) int64 {
	return sliceExport("score_candidates", ptr, length)
}

//go:wasmexport transform_context
func exportTransformContext(ptr, length int32) int64 {
	return sliceExport("transform_context", ptr, length)
}

//go:wasmexport export_telemetry_batch
func exportTelemetry(ptr, length int32) int64 {
	return sliceExport("export_telemetry_batch", ptr, length)
}

//go:wasmexport format_notification
func exportNotification(ptr, length int32) int64 {
	return sliceExport("format_notification", ptr, length)
}

//go:wasmexport parse_catalog_feed
func exportParseCatalogFeed(ptr, length int32) int64 {
	return sliceExport("parse_catalog_feed", ptr, length)
}

//go:wasmexport invoke_tool_connector
func exportToolConnector(ptr, length int32) int64 {
	return sliceExport("invoke_tool_connector", ptr, length)
}

//go:wasmexport evaluate_agent_middleware
func exportAgentMiddleware(ptr, length int32) int64 {
	return sliceExport("evaluate_agent_middleware", ptr, length)
}

//go:wasmexport cancel_execution
func exportCancel(ptr, length int32) int64 { return sliceExport("cancel_execution", ptr, length) }
