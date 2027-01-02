//! Official Rust guest SDK for Tanpopo extensions (FEAT-102, TP-IMP-0086).
//!
//! Zero dependencies by design: guests compile to `wasm32-unknown-unknown`
//! or `wasm32-wasip1` with no crates.io supply chain. Message shapes mirror
//! the host `internal/extension/port` JSON contracts 1:1, secret slots are
//! referenced by name only ([`HostSecretRef`] has no value field), and the
//! [`guest`] module exports the canonical slice ABI the wazero host calls:
//! `(ptr, len) -> i64` packed slices plus `tanpopo_alloc`.
//!
//! Authors implement [`GuestHandler`] (payloads stay raw JSON so guests
//! parse only the fields they need via [`extract_string_field`] /
//! [`extract_int_field`], or add their own serde stack locally) and register
//! it with [`guest::register`].

pub mod guest;

/// Authoring SDK release stamped at pack time.
pub const SDK_VERSION: &str = "1.1.0";
/// Canonical guest ABI implemented by this SDK.
pub const ABI_VERSION: &str = "1.1";
/// Legacy ABI bridged at the host boundary.
pub const ABI_VERSION_LEGACY: &str = "1.0";

/// The 12 canonical extension categories (REC-02B-04).
pub const CATEGORIES: [&str; 12] = [
    "PROVIDER_ADAPTER",
    "AUTH_PROVIDER",
    "ROUTING_STRATEGY",
    "GUARDRAIL_PROCESSOR",
    "CACHE_STRATEGY",
    "CONTEXT_TRANSFORMER",
    "TELEMETRY_EXPORTER",
    "NOTIFICATION_SINK",
    "CATALOG_FEED",
    "TOOL_CONNECTOR",
    "AGENT_MIDDLEWARE",
    "SOLUTION_PACK",
];

/// Operations Tier-TS-JSSnapshot must not bind (Rust guests are unaffected;
/// consumed by dual-tier TypeScript tooling parity checks).
pub const HOT_CHUNK_OPS: [&str; 2] = ["score_candidates", "transform_stream_chunk"];

/// Usage accuracy values (host FinOps contract).
pub const USAGE_ACCURACY_EXACT: &str = "USAGE_ACCURACY_EXACT";

/// The 20 canonical operation names dispatched by [`dispatch`].
pub const OPERATIONS: [&str; 20] = [
    "build_validation_probe",
    "verify_validation_result",
    "transform_request",
    "transform_response",
    "transform_stream_chunk",
    "normalize_error",
    "extract_usage",
    "inspect_native_request",
    "discover_models",
    "evaluate_auth",
    "score_candidates",
    "evaluate_guardrail",
    "evaluate_stream_window",
    "transform_context",
    "export_telemetry_batch",
    "format_notification",
    "parse_catalog_feed",
    "invoke_tool_connector",
    "evaluate_agent_middleware",
    "cancel_execution",
];

fn is_prohibited_cookie(field: &str) -> bool {
    field.eq_ignore_ascii_case("cookie") || field.eq_ignore_ascii_case("set-cookie")
}

fn has_control(s: &str) -> bool {
    s.chars().any(|c| (c as u32) < 0x20 || c == '\u{7f}')
}

/// A vault secret slot referenced by name only. There is deliberately no
/// value field: raw secret extraction is unrepresentable through this API.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct HostSecretRef {
    pub slot_name: String,
}

impl HostSecretRef {
    pub fn new(slot_name: &str) -> Self {
        Self { slot_name: slot_name.to_string() }
    }

    pub fn header_injection(&self, field_name: &str, value_prefix: &str) -> CredentialInjectInstruction {
        CredentialInjectInstruction {
            secret_slot_name: self.slot_name.clone(),
            target_location: "CREDENTIAL_TARGET_LOCATION_HEADER".to_string(),
            field_name: field_name.to_string(),
            value_prefix: value_prefix.to_string(),
            crypto_sign: None,
        }
    }

    pub fn crypto_sign_injection(&self, field_name: &str, spec: HostCryptoSignSpec) -> CredentialInjectInstruction {
        CredentialInjectInstruction {
            secret_slot_name: self.slot_name.clone(),
            target_location: "CREDENTIAL_TARGET_LOCATION_HOST_CRYPTO_SIGN".to_string(),
            field_name: field_name.to_string(),
            value_prefix: String::new(),
            crypto_sign: Some(spec),
        }
    }
}

/// Host-executed signing instruction (vault-sealed key, never in guest RAM).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct HostCryptoSignSpec {
    pub algorithm: String,
    pub output_encoding: String,
    pub aws_region: String,
    pub aws_service: String,
}

impl HostCryptoSignSpec {
    pub fn hmac_sha256(output_encoding: &str) -> Self {
        Self {
            algorithm: "SIGNING_ALGORITHM_HMAC_SHA256".to_string(),
            output_encoding: output_encoding.to_string(),
            aws_region: String::new(),
            aws_service: String::new(),
        }
    }

    pub fn aws_sigv4(region: &str, service: &str, output_encoding: &str) -> Self {
        Self {
            algorithm: "SIGNING_ALGORITHM_AWS_SIGV4".to_string(),
            output_encoding: output_encoding.to_string(),
            aws_region: region.to_string(),
            aws_service: service.to_string(),
        }
    }
}

/// Credential injection bound to an approved secret slot.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct CredentialInjectInstruction {
    pub secret_slot_name: String,
    pub target_location: String,
    pub field_name: String,
    pub value_prefix: String,
    pub crypto_sign: Option<HostCryptoSignSpec>,
}

impl CredentialInjectInstruction {
    /// Mirrors the host DEC-004 cookie ban and framing rules.
    pub fn validate(&self) -> Result<(), String> {
        if self.secret_slot_name.trim().is_empty() {
            return Err("secret_slot_name is required".to_string());
        }
        if self.field_name.trim().is_empty() {
            return Err("field_name is required".to_string());
        }
        if is_prohibited_cookie(self.field_name.trim()) {
            return Err(format!("header {:?} is forbidden by DEC-004", self.field_name));
        }
        if has_control(&self.field_name) || has_control(&self.value_prefix) {
            return Err("control characters are forbidden in credential instruction".to_string());
        }
        match self.target_location.as_str() {
            "CREDENTIAL_TARGET_LOCATION_HEADER" => Ok(()),
            "CREDENTIAL_TARGET_LOCATION_HOST_CRYPTO_SIGN" => {
                if self.crypto_sign.is_none() {
                    return Err("crypto_sign is required when target_location is HOST_CRYPTO_SIGN".to_string());
                }
                Ok(())
            }
            "CREDENTIAL_TARGET_LOCATION_QUERY_PARAM" => {
                if self.field_name.contains(['=', '&', '?', '#', ' ', '\t']) {
                    return Err(format!("invalid query param field_name {:?}", self.field_name));
                }
                Ok(())
            }
            other => Err(format!("unsupported credential target_location {other:?}")),
        }
    }

    pub fn to_json(&self) -> String {
        let mut out = format!(
            "{{\"secret_slot_name\":{},\"target_location\":{},\"field_name\":{}",
            json_string(&self.secret_slot_name),
            json_string(&self.target_location),
            json_string(&self.field_name)
        );
        if !self.value_prefix.is_empty() {
            out.push_str(&format!(",\"value_prefix\":{}", json_string(&self.value_prefix)));
        }
        if let Some(spec) = &self.crypto_sign {
            out.push_str(&format!(
                ",\"crypto_sign\":{{\"algorithm\":{},\"output_encoding\":{}}}",
                json_string(&spec.algorithm),
                json_string(&spec.output_encoding)
            ));
        }
        out.push('}');
        out
    }
}

/// JSON-escape and quote a string.
pub fn json_string(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// Outbound HTTP spec executed by the host via SSRFGuard + BlindBroker.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct UpstreamHttpSpec {
    pub method: String,
    pub target_url: String,
    pub safe_headers: Vec<(String, String)>,
    pub body_bytes: Vec<u8>,
    pub credential_injections: Vec<CredentialInjectInstruction>,
    pub timeout_override_ms: i32,
}

impl UpstreamHttpSpec {
    /// Mirrors host validation: scheme/host URL shape, DEC-004 cookie
    /// ban, and framing/Authorization bans in safe_headers.
    pub fn validate(&self) -> Result<(), String> {
        if self.method.trim().is_empty() || has_control(&self.method) {
            return Err("valid HTTP method is required".to_string());
        }
        let url = self.target_url.trim();
        let rest = url
            .strip_prefix("https://")
            .or_else(|| url.strip_prefix("http://"))
            .ok_or_else(|| format!("invalid target_url {url:?}"))?;
        let host = rest.split(['/', '?', '#']).next().unwrap_or("");
        if host.is_empty() || host.contains('@') {
            return Err(format!("invalid target_url {url:?}"));
        }
        if self.timeout_override_ms < 0 {
            return Err("timeout_override_ms cannot be negative".to_string());
        }
        for (k, v) in &self.safe_headers {
            if has_control(k) || has_control(v) {
                return Err(format!("invalid header {k:?}"));
            }
            if is_prohibited_cookie(k.trim()) {
                return Err(format!("header {k:?} is forbidden in safe_headers by DEC-004"));
            }
            if k.eq_ignore_ascii_case("authorization") {
                return Err(format!("header {k:?} is forbidden in safe_headers"));
            }
        }
        for inj in &self.credential_injections {
            inj.validate()?;
        }
        Ok(())
    }
}

/// Non-text billing units. ABI >= 1.1 guests use integer millis only;
/// the deprecated float-second wire fields are intentionally absent.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct MediaUsage {
    pub audio_input_millis: u64,
    pub audio_output_millis: u64,
    pub video_duration_millis: u64,
    pub tts_utf8_chars: u64,
    pub search_grounding_queries: u64,
    pub raw_cost_override_pico_str: String,
    pub image_count: i32,
    pub image_pixels: i64,
    pub document_pages: i32,
    pub rerank_search_units: i32,
}

impl MediaUsage {
    pub fn to_json(&self) -> String {
        format!(
            "{{\"audio_input_millis\":{},\"audio_output_millis\":{},\"video_duration_millis\":{},\"tts_utf8_chars\":{},\"search_grounding_queries\":{},\"raw_cost_override_pico_str\":{},\"image_count\":{},\"image_pixels\":{},\"document_pages\":{},\"rerank_search_units\":{}}}",
            self.audio_input_millis,
            self.audio_output_millis,
            self.video_duration_millis,
            self.tts_utf8_chars,
            self.search_grounding_queries,
            json_string(&self.raw_cost_override_pico_str),
            self.image_count,
            self.image_pixels,
            self.document_pages,
            self.rerank_search_units
        )
    }
}

/// Find `"key"` followed by `:` and return the value start index.
fn value_start(json: &str, key: &str) -> Option<usize> {
    let needle = format!("\"{key}\"");
    let at = json.find(&needle)?;
    let rest = &json[at + needle.len()..];
    let colon = rest.find(':')?;
    let mut idx = at + needle.len() + colon + 1;
    let bytes = json.as_bytes();
    while idx < bytes.len() && matches!(bytes[idx], b' ' | b'\t' | b'\n' | b'\r') {
        idx += 1;
    }
    Some(idx)
}

/// Scan one JSON string literal starting at `start` (quote position),
/// returning the decoded value and end index (past closing quote).
fn scan_string(json: &str, start: usize) -> Option<(String, usize)> {
    let bytes = json.as_bytes();
    if bytes.get(start) != Some(&b'"') {
        return None;
    }
    let mut out = String::new();
    let mut i = start + 1;
    while i < bytes.len() {
        match bytes[i] {
            b'"' => return Some((out, i + 1)),
            b'\\' => {
                i += 1;
                match *bytes.get(i)? {
                    b'"' => out.push('"'),
                    b'\\' => out.push('\\'),
                    b'/' => out.push('/'),
                    b'n' => out.push('\n'),
                    b'r' => out.push('\r'),
                    b't' => out.push('\t'),
                    b'b' => out.push('\u{8}'),
                    b'f' => out.push('\u{c}'),
                    b'u' => {
                        let hex = json.get(i + 1..i + 5)?;
                        let cp = u32::from_str_radix(hex, 16).ok()?;
                        out.push(char::from_u32(cp).unwrap_or('\u{fffd}'));
                        i += 4;
                    }
                    other => out.push(other as char),
                }
                i += 1;
            }
            _ => {
                // Copy one UTF-8 char.
                let ch_len = utf8_len(bytes[i]);
                let end = (i + ch_len).min(bytes.len());
                out.push_str(&json[i..end]);
                i = end;
            }
        }
    }
    None
}

fn utf8_len(first: u8) -> usize {
    if first < 0x80 {
        1
    } else if first >= 0xF0 {
        4
    } else if first >= 0xE0 {
        3
    } else {
        2
    }
}

/// Extract a string field by key (minimal zero-dependency JSON reader;
/// keys are matched literally, escapes in values are decoded).
pub fn extract_string_field(json: &str, key: &str) -> Option<String> {
    let start = value_start(json, key)?;
    scan_string(json, start).map(|(v, _)| v)
}

/// Extract an integer field by key.
pub fn extract_int_field(json: &str, key: &str) -> Option<i64> {
    let start = value_start(json, key)?;
    let bytes = json.as_bytes();
    let mut i = start;
    let mut neg = false;
    if bytes.get(i) == Some(&b'-') {
        neg = true;
        i += 1;
    }
    let digits_start = i;
    let mut val: i64 = 0;
    while i < bytes.len() && bytes[i].is_ascii_digit() {
        val = val.checked_mul(10)?.checked_add((bytes[i] - b'0') as i64)?;
        i += 1;
    }
    if i == digits_start {
        return None;
    }
    Some(if neg { -val } else { val })
}

/// Slice one balanced JSON value starting at `start`.
fn balanced_value(json: &str, start: usize) -> Option<&str> {
    let bytes = json.as_bytes();
    match *bytes.get(start)? {
        b'"' => scan_string(json, start).map(|(_, end)| &json[start..end]),
        b'{' | b'[' => {
            let mut depth = 0i32;
            let mut i = start;
            let mut in_str = false;
            let mut esc = false;
            while i < bytes.len() {
                let b = bytes[i];
                if in_str {
                    if esc {
                        esc = false;
                    } else if b == b'\\' {
                        esc = true;
                    } else if b == b'"' {
                        in_str = false;
                    }
                } else {
                    match b {
                        b'"' => in_str = true,
                        b'{' | b'[' => depth += 1,
                        b'}' | b']' => {
                            depth -= 1;
                            if depth == 0 {
                                return Some(&json[start..=i]);
                            }
                        }
                        _ => {}
                    }
                }
                i += 1;
            }
            None
        }
        _ => {
            let mut i = start;
            while i < bytes.len() && !matches!(bytes[i], b',' | b'}' | b']' | b'\n') {
                i += 1;
            }
            Some(json[start..i].trim())
        }
    }
}

/// Split a canonical envelope `{"op": "...", "input": {...}}`.
pub fn envelope_parts(payload: &str) -> Option<(String, &str)> {
    let op = extract_string_field(payload, "op")?;
    let start = value_start(payload, "input")?;
    let input = balanced_value(payload, start)?;
    Some((op, input))
}

fn unsupported(op: &str) -> Result<String, String> {
    Err(format!("unsupported operation: {op}"))
}

/// Guest handler contract. Every method defaults to a fail-closed
/// unsupported error; authors override the operations their manifest
/// declares. Payloads and results are canonical JSON text.
pub trait GuestHandler {
    fn build_validation_probe(&self, _payload: &str) -> Result<String, String> {
        unsupported("build_validation_probe")
    }
    fn verify_validation_result(&self, _payload: &str) -> Result<String, String> {
        unsupported("verify_validation_result")
    }
    fn transform_request(&self, _payload: &str) -> Result<String, String> {
        unsupported("transform_request")
    }
    fn transform_response(&self, _payload: &str) -> Result<String, String> {
        unsupported("transform_response")
    }
    fn transform_stream_chunk(&self, _payload: &str) -> Result<String, String> {
        unsupported("transform_stream_chunk")
    }
    fn normalize_error(&self, _payload: &str) -> Result<String, String> {
        unsupported("normalize_error")
    }
    fn extract_usage(&self, _payload: &str) -> Result<String, String> {
        unsupported("extract_usage")
    }
    fn inspect_native_request(&self, _payload: &str) -> Result<String, String> {
        unsupported("inspect_native_request")
    }
    fn discover_models(&self, _payload: &str) -> Result<String, String> {
        unsupported("discover_models")
    }
    fn evaluate_auth(&self, _payload: &str) -> Result<String, String> {
        unsupported("evaluate_auth")
    }
    fn score_candidates(&self, _payload: &str) -> Result<String, String> {
        unsupported("score_candidates")
    }
    fn evaluate_guardrail(&self, _payload: &str) -> Result<String, String> {
        unsupported("evaluate_guardrail")
    }
    fn evaluate_stream_window(&self, _payload: &str) -> Result<String, String> {
        unsupported("evaluate_stream_window")
    }
    fn transform_context(&self, _payload: &str) -> Result<String, String> {
        unsupported("transform_context")
    }
    fn export_telemetry_batch(&self, _payload: &str) -> Result<String, String> {
        unsupported("export_telemetry_batch")
    }
    fn format_notification(&self, _payload: &str) -> Result<String, String> {
        unsupported("format_notification")
    }
    fn parse_catalog_feed(&self, _payload: &str) -> Result<String, String> {
        unsupported("parse_catalog_feed")
    }
    fn invoke_tool_connector(&self, _payload: &str) -> Result<String, String> {
        unsupported("invoke_tool_connector")
    }
    fn evaluate_agent_middleware(&self, _payload: &str) -> Result<String, String> {
        unsupported("evaluate_agent_middleware")
    }
    fn cancel_execution(&self, _payload: &str) -> Result<String, String> {
        unsupported("cancel_execution")
    }
}

/// Dispatch one operation name + bare input JSON to the handler.
pub fn dispatch<H: GuestHandler + ?Sized>(h: &H, op: &str, payload: &str) -> Result<String, String> {
    match op {
        "build_validation_probe" => h.build_validation_probe(payload),
        "verify_validation_result" => h.verify_validation_result(payload),
        "transform_request" => h.transform_request(payload),
        "transform_response" => h.transform_response(payload),
        "transform_stream_chunk" => h.transform_stream_chunk(payload),
        "normalize_error" => h.normalize_error(payload),
        "extract_usage" => h.extract_usage(payload),
        "inspect_native_request" => h.inspect_native_request(payload),
        "discover_models" => h.discover_models(payload),
        "evaluate_auth" => h.evaluate_auth(payload),
        "score_candidates" => h.score_candidates(payload),
        "evaluate_guardrail" => h.evaluate_guardrail(payload),
        "evaluate_stream_window" => h.evaluate_stream_window(payload),
        "transform_context" => h.transform_context(payload),
        "export_telemetry_batch" => h.export_telemetry_batch(payload),
        "format_notification" => h.format_notification(payload),
        "parse_catalog_feed" => h.parse_catalog_feed(payload),
        "invoke_tool_connector" => h.invoke_tool_connector(payload),
        "evaluate_agent_middleware" => h.evaluate_agent_middleware(payload),
        "cancel_execution" => h.cancel_execution(payload),
        other => unsupported(other),
    }
}

/// Dispatch an envelope payload, falling back to `default_op` for bare
/// input JSON (dedicated exports). The shared `transform` export passes
/// `default_op = "transform_request"`.
pub fn handle_envelope<H: GuestHandler + ?Sized>(h: &H, default_op: &str, payload: &str) -> Result<String, String> {
    match envelope_parts(payload) {
        Some((op, input)) => dispatch(h, &op, input),
        None => dispatch(h, default_op, payload),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    struct Echo;
    impl GuestHandler for Echo {
        fn transform_request(&self, payload: &str) -> Result<String, String> {
            let model = extract_string_field(payload, "model").unwrap_or_default();
            Ok(format!("{{\"model\":{}}}", json_string(&model)))
        }
    }

    #[test]
    fn cookie_injection_rejected_case_insensitive() {
        let bad = HostSecretRef::new("api_key").header_injection("cOoKiE", "");
        assert!(bad.validate().unwrap_err().contains("DEC-004"));
        let good = HostSecretRef::new("api_key").header_injection("Authorization", "Bearer ");
        assert!(good.validate().is_ok());
        assert!(good.to_json().contains("\"secret_slot_name\":\"api_key\""));
        assert!(!good.to_json().contains("\"value\":"));
    }

    #[test]
    fn spec_validate_rejects_bad_url_and_cookie_header() {
        let mut spec = UpstreamHttpSpec {
            method: "POST".to_string(),
            target_url: "https://api.example.com/v1/chat".to_string(),
            ..Default::default()
        };
        assert!(spec.validate().is_ok());
        spec.target_url = "ftp://api.example.com".to_string();
        assert!(spec.validate().is_err());
        spec.target_url = "https://user:pw@api.example.com".to_string();
        assert!(spec.validate().is_err());
        spec.target_url = "https://api.example.com".to_string();
        spec.safe_headers = vec![("Cookie".to_string(), "x".to_string())];
        assert!(spec.validate().is_err());
    }

    #[test]
    fn envelope_unwrap_and_dispatch() {
        let env = "{\"op\":\"transform_request\",\"input\":{\"model\":\"m1\",\"nested\":{\"a\":1}}}";
        let (op, input) = envelope_parts(env).expect("envelope");
        assert_eq!(op, "transform_request");
        assert!(input.contains("\"nested\""));
        let out = handle_envelope(&Echo, "transform_request", env).expect("dispatch");
        assert_eq!(out, "{\"model\":\"m1\"}");
        assert!(dispatch(&Echo, "no_such_op", "{}").is_err());
        assert!(dispatch(&Echo, "evaluate_auth", "{}").unwrap_err().contains("unsupported"));
    }

    #[test]
    fn extract_helpers_decode_escapes() {
        let json = "{\"name\":\"a\\\"b\\n\",\"count\":-42}";
        assert_eq!(extract_string_field(json, "name").as_deref(), Some("a\"b\n"));
        assert_eq!(extract_int_field(json, "count"), Some(-42));
        assert_eq!(extract_int_field(json, "missing"), None);
    }

    #[test]
    fn media_usage_json_has_no_float_seconds() {
        let usage = MediaUsage { audio_input_millis: 1236, ..Default::default() };
        let json = usage.to_json();
        assert!(json.contains("\"audio_input_millis\":1236"));
        assert!(!json.contains("seconds"));
    }
}

