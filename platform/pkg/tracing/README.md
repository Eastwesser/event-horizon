# Shared OTLP tracing (`platform/pkg/tracing`)

Jaeger (OTLP gRPC) setup used by gateway and gRPC microservices.

## Env

| Variable | Default (local) | Purpose |
|----------|-----------------|--------|
| `JAEGER_ENDPOINT` | `localhost:4317` | OTLP gRPC host:port (`jaeger:4317` in compose) |
| `ENVIRONMENT` | `development` | Resource attribute; `production` lowers default sample rate |
| `OTEL_TRACES_SAMPLER` | _(empty → parentbased_traceidratio)_ | `always_on`, `always_off`, `traceidratio` |
| `OTEL_TRACES_SAMPLER_ARG` | — | Head sample ratio `0..1` (OpenTelemetry standard) |
| `OTEL_TRACE_SAMPLE_RATIO` | — | Project alias for ratio when `OTEL_TRACES_SAMPLER_ARG` unset |

## Sampling policy (OBS-TRACE-2)

- **Local / dev:** ratio **1.0** — every trace in Jaeger on `localhost` (no prod DNS required).
- **`ENVIRONMENT=production`:** ratio **0.1** unless overridden.
- **Distributed traces:** `ParentBased(TraceIDRatioBased)` so child spans follow an sampled root.

## Usage

```go
shutdown, err := tracing.Init(ctx, tracing.ConfigForEnv("inventory"))
```

On exporter failure, services log a warning and continue without OTLP.