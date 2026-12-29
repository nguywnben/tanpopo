//! Canonical slice-ABI guest exports for `wasm32-unknown-unknown` and
//! `wasm32-wasip1` guests: `(ptr, len) -> i64` packed slices plus the
//! optional `tanpopo_alloc(len) -> ptr` bump allocator the wazero host
//! calls to place inputs. Register the author handler once from `init()`
//! (or lazily before the first call); handler errors trap (panic) so
//! the host records an ExecutionFault instead of a silent zero result
//! (CR R2).

use std::cell::{Cell, RefCell};

use crate::{dispatch, handle_envelope, GuestHandler};

thread_local! {
    static HANDLER: RefCell<Option<&'static dyn GuestHandler>> = const { RefCell::new(None) };
    static IN_ARENA: RefCell<Vec<u8>> = const { RefCell::new(Vec::new()) };
    static IN_OFFSET: Cell<usize> = const { Cell::new(0) };
    static OUT_ARENA: RefCell<Vec<u8>> = const { RefCell::new(Vec::new()) };
}

/// Register the guest handler invoked by every slice export.
pub fn register(handler: &'static dyn GuestHandler) {
    HANDLER.with(|h| *h.borrow_mut() = Some(handler));
}

fn arena_ptr(arena: &[u8], offset: usize) -> i32 {
    (arena.as_ptr() as usize + offset) as u32 as i32
}

/// Slice-ABI allocator: bump-allocates `n` bytes in guest linear memory
/// and returns their offset for the host to write the input payload.
#[no_mangle]
pub extern "C" fn tanpopo_alloc(n: i32) -> i32 {
    let want = if n <= 0 { 1usize } else { n as usize };
    IN_ARENA.with(|arena| {
        let mut arena = arena.borrow_mut();
        // Reserve the full guest arena once so the backing base never
        // moves under pointers already handed to the host (guests are
        // capped at 16 MiB linear memory by the host).
        if arena.capacity() == 0 {
            arena.reserve(16 * 1024 * 1024);
        }
        let offset = IN_OFFSET.get();
        if arena.len() < offset + want {
            arena.resize(offset + want, 0);
        }
        IN_OFFSET.set(offset + want);
        arena_ptr(&arena, offset)
    })
}

fn pack(ptr: &[u8], offset: usize, len: u32) -> i64 {
    let p = arena_ptr(ptr, offset) as u32 as u64;
    ((p << 32) | len as u64) as i64
}

fn copy_out(bytes: &[u8]) -> i64 {
    OUT_ARENA.with(|arena| {
        let mut arena = arena.borrow_mut();
        arena.clear();
        arena.extend_from_slice(bytes);
        pack(&arena, 0, bytes.len() as u32)
    })
}

fn read_input(ptr: i32, len: i32) -> String {
    if len <= 0 || ptr < 0 {
        return String::new();
    }
    let raw = ptr as u32 as usize;
    let bytes = unsafe { std::slice::from_raw_parts(raw as *const u8, len as usize) };
    String::from_utf8_lossy(bytes).into_owned()
}

fn with_handler<R>(f: impl FnOnce(&dyn GuestHandler) -> R) -> Option<R> {
    HANDLER.with(|h| {
        let guard = h.borrow();
        guard.as_ref().map(|handler| f(*handler))
    })
}

fn slice_call(op: &str, ptr: i32, len: i32) -> i64 {
    let payload = read_input(ptr, len);
    let out = with_handler(|h| dispatch(h, op, &payload))
        .expect("tanpopo-sdk: no GuestHandler registered")
        .unwrap_or_else(|e| panic!("tanpopo-sdk: handler error for {op}: {e}"));
    copy_out(out.as_bytes())
}

fn slice_call_transform(ptr: i32, len: i32) -> i64 {
    let payload = read_input(ptr, len);
    let out = with_handler(|h| handle_envelope(h, "transform_request", &payload))
        .expect("tanpopo-sdk: no GuestHandler registered")
        .unwrap_or_else(|e| panic!("tanpopo-sdk: handler error: {e}"));
    copy_out(out.as_bytes())
}

macro_rules! slice_export {
    ($name:ident, $op:literal) => {
        #[no_mangle]
        pub extern "C" fn $name(ptr: i32, len: i32) -> i64 {
            slice_call($op, ptr, len)
        }
    };
}

#[no_mangle]
pub extern "C" fn transform(ptr: i32, len: i32) -> i64 {
    slice_call_transform(ptr, len)
}

slice_export!(transform_request, "transform_request");
slice_export!(build_validation_probe, "build_validation_probe");
slice_export!(verify_validation_result, "verify_validation_result");
slice_export!(transform_response, "transform_response");
slice_export!(transform_stream_chunk, "transform_stream_chunk");
slice_export!(normalize_error, "normalize_error");
slice_export!(extract_usage, "extract_usage");
slice_export!(inspect_native_request, "inspect_native_request");
slice_export!(discover_models, "discover_models");
slice_export!(evaluate_auth, "evaluate_auth");
slice_export!(score_candidates, "score_candidates");
slice_export!(evaluate_guardrail, "evaluate_guardrail");
slice_export!(evaluate_stream_window, "evaluate_stream_window");
slice_export!(transform_context, "transform_context");
slice_export!(export_telemetry_batch, "export_telemetry_batch");
slice_export!(format_notification, "format_notification");
slice_export!(parse_catalog_feed, "parse_catalog_feed");
slice_export!(invoke_tool_connector, "invoke_tool_connector");
slice_export!(evaluate_agent_middleware, "evaluate_agent_middleware");
slice_export!(cancel_execution, "cancel_execution");

#[cfg(test)]
mod tests {
    use super::*;
    use crate::json_string;

    struct Echo;
    impl GuestHandler for Echo {
        fn transform_request(&self, payload: &str) -> Result<String, String> {
            let model = crate::extract_string_field(payload, "model").unwrap_or_default();
            Ok(format!("{{\"model\":{}}}", json_string(&model)))
        }
    }

    #[test]
    fn alloc_bump_allocates_monotonic_offsets() {
        let a = tanpopo_alloc(16);
        let b = tanpopo_alloc(16);
        assert_ne!(a, 0);
        assert_eq!((b as u32).wrapping_sub(a as u32), 16);
    }

    // Raw-pointer roundtrip is only meaningful on 32-bit targets (wasm32),
    // where guest offsets are absolute addresses. On 64-bit hosts the
    // truncated i32 offsets must never be dereferenced.
    #[cfg(target_pointer_width = "32")]
    #[test]
    fn slice_abi_roundtrip() {
        register(&Echo);
        let input = br#"{"model":"m7"}"#;
        let ptr = tanpopo_alloc(input.len() as i32);
        assert!(ptr > 0);
        // Simulate the host writing the payload into guest memory.
        let dst = unsafe { std::slice::from_raw_parts_mut(ptr as u32 as usize as *mut u8, input.len()) };
        dst.copy_from_slice(input);
        let packed = transform_request(ptr, input.len() as i32);
        let out_ptr = ((packed >> 32) as u32) as usize;
        let out_len = (packed as u32) as usize;
        let out = unsafe { std::slice::from_raw_parts(out_ptr as *const u8, out_len) };
        assert_eq!(String::from_utf8_lossy(out), "{\"model\":\"m7\"}");
    }
}
