package tracing

import (
	"testing"
)

func TestSampleRatioFromEnv_explicit(t *testing.T) {
	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "0.25")
	t.Setenv("OTEL_TRACE_SAMPLE_RATIO", "")
	if got := SampleRatioFromEnv(); got != 0.25 {
		t.Fatalf("ratio=%v want 0.25", got)
	}
}

func TestSampleRatioFromEnv_productionDefault(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "")
	t.Setenv("OTEL_TRACE_SAMPLE_RATIO", "")
	if got := SampleRatioFromEnv(); got != 0.1 {
		t.Fatalf("ratio=%v want 0.1", got)
	}
}

func TestSampleRatioFromEnv_localDefault(t *testing.T) {
	t.Setenv("ENVIRONMENT", "development")
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "")
	t.Setenv("OTEL_TRACE_SAMPLE_RATIO", "")
	if got := SampleRatioFromEnv(); got != 1.0 {
		t.Fatalf("ratio=%v want 1.0", got)
	}
}