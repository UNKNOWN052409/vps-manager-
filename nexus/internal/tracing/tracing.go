// Package tracing provides OpenTelemetry distributed tracing instrumentation
// for the Nexus VPS orchestration system.
//
// Usage:
//
//	shutdown, err := tracing.Init(context.Background(), "nexus-server", "0.1.0")
//	if err != nil { ... }
//	defer shutdown()
//
//	// HTTP middleware:
//	handler = tracing.Middleware("nexus-server")(handler)
//
//	// Manual spans:
//	ctx, span := tracing.Start(ctx, "operation-name")
//	defer span.End()
package tracing

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.24.0"
	"go.opentelemetry.io/otel/trace"
)

// env vars for OpenTelemetry configuration.
const (
	EnvOTLPEndpoint = "OTEL_EXPORTER_OTLP_ENDPOINT" // default: "http://localhost:4318"
	EnvOTLPHeaders  = "OTEL_EXPORTER_OTLP_HEADERS"  // "key1=value1,key2=value2"
	EnvServiceName  = "OTEL_SERVICE_NAME"           // default: program arg
	EnvTraceSample  = "OTEL_TRACES_SAMPLER_ARG"     // default: 1.0 (always sample)
)

// Init initializes OpenTelemetry with an OTLP HTTP exporter.
// Returns a shutdown function that flushes and shuts down the tracer provider.
// Pass the service name and version for resource attribution.
//
// If OTEL_EXPORTER_OTLP_ENDPOINT is empty, tracing is initialized in
// no-op mode (no export, but all instrumentation is safe to call).
func Init(ctx context.Context, serviceName, serviceVersion string) (func(), error) {
	endpoint := os.Getenv(EnvOTLPEndpoint)

	// Build resource with service metadata
	res, err := sdkresource.New(ctx,
		sdkresource.WithAttributes(
			semconv.ServiceName(serviceName),
			semconv.ServiceVersion(serviceVersion),
			semconv.DeploymentEnvironment(envOrDefault("ENV", "production")),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("tracing: create resource: %w", err)
	}

	var tracerProvider *sdktrace.TracerProvider

	if endpoint == "" {
		// No-op provider — safe to call Span() but does not export
		tracerProvider = sdktrace.NewTracerProvider(
			sdktrace.WithResource(res),
			sdktrace.WithSampler(sdktrace.NeverSample()),
		)
		slog.Info("OTEL endpoint not set, running in no-op mode")
	} else {
		// OTLP HTTP exporter
		opts := []otlptracehttp.Option{
			otlptracehttp.WithEndpointURL(endpoint),
			otlptracehttp.WithTimeout(10 * time.Second),
		}

		// Parse optional headers
		if headers := os.Getenv(EnvOTLPHeaders); headers != "" {
			opts = append(opts, otlptracehttp.WithHeaders(parseHeaders(headers)))
		}

		exp, err := otlptracehttp.New(ctx, opts...)
		if err != nil {
			return nil, fmt.Errorf("tracing: create OTLP exporter: %w", err)
		}

		// Sampling rate
		sampler := sdktrace.ParentBased(sdktrace.TraceIDRatioBased(sampleRate()))
		tracerProvider = sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(exp, sdktrace.WithBatchTimeout(5*time.Second)),
			sdktrace.WithResource(res),
			sdktrace.WithSampler(sampler),
		)
		slog.Info("OTLP exporter initialized", "endpoint", endpoint, "sample_rate", sampleRate())
	}

	// Set global tracer provider and propagator
	otel.SetTracerProvider(tracerProvider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	// Return shutdown function
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := tracerProvider.Shutdown(ctx); err != nil {
			slog.Error("Tracing shutdown error", "error", err)
		}
		slog.Info("Tracing flushed and shutdown")
	}, nil
}

// Start starts a new span with the given name, using the global tracer provider.
// Equivalent to:
//
//	tracer := otel.Tracer("nexus")
//	ctx, span := tracer.Start(ctx, name)
func Start(ctx context.Context, spanName string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	return otel.Tracer("nexus").Start(ctx, spanName, opts...)
}

// WithAttributes returns a span start option with the given attributes.
func WithAttributes(attrs ...attribute.KeyValue) trace.SpanStartOption {
	return trace.WithAttributes(attrs...)
}

// StringAttr creates a string attribute.
func StringAttr(key, value string) attribute.KeyValue {
	return attribute.String(key, value)
}

// Int64Attr creates an int64 attribute.
func Int64Attr(key string, value int64) attribute.KeyValue {
	return attribute.Int64(key, value)
}

// BoolAttr creates a boolean attribute.
func BoolAttr(key string, value bool) attribute.KeyValue {
	return attribute.Bool(key, value)
}

// sampleRate returns the configured trace sampling rate from env.
// Defaults to 1.0 (sample all traces).
func sampleRate() float64 {
	s := os.Getenv(EnvTraceSample)
	if s == "" {
		return 1.0
	}
	var rate float64
	if _, err := fmt.Sscanf(s, "%f", &rate); err != nil || rate < 0 || rate > 1 {
		return 1.0
	}
	return rate
}

// parseHeaders parses "key1=value1,key2=value2" into a map for OTLP auth.
func parseHeaders(raw string) map[string]string {
	result := make(map[string]string)
	current := 0
	for i := 0; i <= len(raw); i++ {
		if i == len(raw) || raw[i] == ',' {
			part := raw[current:i]
			for j := 0; j < len(part); j++ {
				if part[j] == '=' {
					result[part[:j]] = part[j+1:]
					break
				}
			}
			current = i + 1
		}
	}
	return result
}

// Middleware returns an HTTP middleware that creates a span for every request.
// The span is named after the HTTP method and path (e.g. "GET /api/workloads").
// Propagates trace context from incoming headers so distributed traces work across services.
func Middleware(serviceName string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Extract propagated trace context from headers
			ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
			spanName := r.Method + " " + r.URL.Path

			ctx, span := otel.Tracer(serviceName).Start(ctx, spanName,
				trace.WithAttributes(
					semconv.HTTPMethod(r.Method),
					semconv.HTTPRoute(r.URL.Path),
					semconv.NetHostName(r.Host),
					semconv.HTTPRequestContentLength(int(r.ContentLength)),
				),
			)
			defer span.End()

			// Wrap response writer to capture status code
			wrapped := &statusResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(wrapped, r.WithContext(ctx))

			span.SetAttributes(semconv.HTTPStatusCode(wrapped.statusCode))
			if wrapped.statusCode >= 400 {
				span.SetAttributes(semconv.HTTPResponseContentLength(0)) // mark as error
			}
		})
	}
}

// statusResponseWriter captures the HTTP status code for span attributes.
type statusResponseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (w *statusResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
