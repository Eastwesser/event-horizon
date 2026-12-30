package tracing

import "os"

// ConfigForEnv builds OTLP config from standard Event Horizon env vars.
func ConfigForEnv(serviceName string) Config {
	endpoint := os.Getenv("JAEGER_ENDPOINT")
	if endpoint == "" {
		endpoint = "localhost:4317"
	}
	env := os.Getenv("ENVIRONMENT")
	if env == "" {
		env = "development"
	}
	return Config{
		ServiceName: serviceName,
		Endpoint:    endpoint,
		Environment: env,
		Insecure:    true,
		SampleRatio: SampleRatioFromEnv(),
	}
}