package tracing

import (
	"os"
	"strconv"
	"strings"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// SampleRatioFromEnv resolves head sampling ratio (0..1).
// Precedence: OTEL_TRACES_SAMPLER_ARG → OTEL_TRACE_SAMPLE_RATIO → production 0.1 → default 1.0 (local dev).
func SampleRatioFromEnv() float64 {
	for _, key := range []string{"OTEL_TRACES_SAMPLER_ARG", "OTEL_TRACE_SAMPLE_RATIO"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return clampRatio(f)
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("ENVIRONMENT")), "production") {
		return 0.1
	}
	return 1.0
}

func clampRatio(f float64) float64 {
	if f < 0 {
		return 0
	}
	if f > 1 {
		return 1
	}
	return f
}

func samplerFromEnv(ratio float64) sdktrace.Sampler {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("OTEL_TRACES_SAMPLER"))) {
	case "always_on":
		return sdktrace.AlwaysSample()
	case "always_off":
		return sdktrace.NeverSample()
	case "traceidratio", "parentbased_traceidratio", "":
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))
	default:
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))
	}
}