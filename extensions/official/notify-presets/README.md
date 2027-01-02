# @tanpopo/notify-presets (FEAT-116)

Declarative `NOTIFICATION_SINK` descriptor package carrying the
offline integration preset gallery. `presets.json` is generated
from the host-native Go catalog
(`internal/notification.DefaultIntegrationTemplates`) and must stay
byte-equivalent in content: `TestPand179BuiltinPackagePayloads`
(internal/extension/builtin) asserts the ID set matches the Go
catalog exactly.

The package declares no secret slots and no egress hosts: preset
credentials are sealed by the host wizard per destination and the
host dispatches sends. Regenerate `presets.json` whenever the Go
catalog changes (marshal `DefaultIntegrationTemplates()` as
indented JSON).
