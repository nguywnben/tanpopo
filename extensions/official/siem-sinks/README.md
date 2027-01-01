# @tanpopo/siem-sinks (FEAT-117)

Declarative `TELEMETRY_EXPORTER` descriptor package for the
enterprise OCSF SIEM / FOCUS warehouse sinks. `sinks.json`
describes the four host-native sender mechanisms implemented in
`internal/notification` (`NewBearerSinkSender`,
`NewDatadogSinkSender`, `NewSplunkHECSender`,
`SinkSender.SendFocusRows`): generic bearer OCSF JSON batch,
Datadog Logs, Splunk HEC envelope, Snowflake FOCUS SQL REST.

The package declares no secret slots and no egress hosts:
endpoints and credentials are operator-configured per destination
and brokered by the host; durable cursor advancement follows the
host-native sinkstore (advance only after 2xx ACK). Parity is
asserted by `TestPand179BuiltinPackagePayloads`
(internal/extension/builtin).
