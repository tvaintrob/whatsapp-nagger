// Package analytics emits structured product events via OpenTelemetry's
// Logs API, exporting over OTLP/HTTP to a configured backend (Elastic
// Cloud in production).
//
// Design intent:
//   - Vendor-portable: switching backends later changes the OTLP endpoint
//     and headers, not the call sites in the rest of the bot.
//   - Privacy-preserving: every identifier passed in is expected to be
//     pre-redacted (use redact.JID / redact.Phone before populating
//     attributes). The typed event functions make accidental PII leakage
//     visible in code review.
//   - Graceful no-op: when OTEL_EXPORTER_OTLP_ENDPOINT is unset, Init
//     returns a no-op emitter so the rest of the bot doesn't need to
//     check whether analytics is configured.
package analytics

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	otellog "go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
)

// Init wires the OTel logs SDK to an OTLP/HTTP exporter and sets a
// global logger provider. If OTEL_EXPORTER_OTLP_ENDPOINT is empty, the
// returned shutdown func is a no-op and Track calls become no-ops.
//
// Returns a shutdown func — call before process exit to flush pending
// events. Safe to call multiple times.
func Init(ctx context.Context, serviceName, serviceVersion string) (shutdown func(context.Context) error, err error) {
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")
	if endpoint == "" {
		slog.Info("analytics disabled (OTEL_EXPORTER_OTLP_ENDPOINT not set)")
		return func(context.Context) error { return nil }, nil
	}

	exporter, err := otlploghttp.New(ctx) // picks up env vars (endpoint, headers, etc.) automatically
	if err != nil {
		return nil, fmt.Errorf("otlp log exporter: %w", err)
	}

	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName(serviceName),
			semconv.ServiceVersion(serviceVersion),
		),
	)
	if err != nil {
		return nil, fmt.Errorf("otel resource: %w", err)
	}

	provider := sdklog.NewLoggerProvider(
		sdklog.WithResource(res),
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter,
			sdklog.WithExportInterval(5*time.Second),
			sdklog.WithExportMaxBatchSize(64),
		)),
	)
	global.SetLoggerProvider(provider)

	slog.Info("analytics enabled",
		slog.String("endpoint", endpoint),
		slog.String("service", serviceName),
		slog.String("version", serviceVersion),
	)

	return provider.Shutdown, nil
}

// logger is the package-level OTel logger used for emitting product
// events. Reads from the global provider so it works with or without
// Init (without → no-op).
func logger() otellog.Logger {
	return global.GetLoggerProvider().Logger("nagger.analytics")
}

// emit is the one private channel through which all product events
// reach the OTel logs SDK. Keeping it private + typed-event-functions
// public stops a careless caller from passing arbitrary text (including
// user content) as an attribute.
//
// Universal attributes (group/actor/turn metadata) come from the
// TurnContext stashed in ctx — populated once at the dispatcher entry
// or at the top of a scheduler tick. Per-event attributes are appended
// after, so a typed event function only ever specifies its own fields.
func emit(ctx context.Context, eventAction, outcome string, attrs ...otellog.KeyValue) {
	var rec otellog.Record
	rec.SetTimestamp(time.Now())
	rec.SetSeverity(otellog.SeverityInfo)
	rec.SetBody(otellog.StringValue(eventAction))
	rec.AddAttributes(
		otellog.String("event.action", eventAction),
		otellog.String("event.kind", "event"),
		otellog.String("event.outcome", outcome),
	)
	if tc, ok := turnCtx(ctx); ok {
		if tc.TurnID != "" {
			rec.AddAttributes(otellog.String("turn.id", tc.TurnID))
		}
		if tc.AgentKind != "" {
			rec.AddAttributes(otellog.String("agent.kind", tc.AgentKind))
		}
		if tc.GroupIDHash != "" {
			rec.AddAttributes(otellog.String("group.id", tc.GroupIDHash))
		}
		if tc.GroupLang != "" {
			rec.AddAttributes(otellog.String("group.lang", tc.GroupLang))
		}
		rec.AddAttributes(
			otellog.Bool("group.financial", tc.GroupFinancial),
			otellog.Int("group.participant_count", tc.ParticipantCount),
			otellog.Int("group.tasks_pending_count", tc.TasksPendingCount),
			otellog.Int64("turn.lock_wait_ms", tc.LockWaitMs),
		)
		if tc.ActorIDHash != "" {
			rec.AddAttributes(otellog.String("actor.id", tc.ActorIDHash))
		}
	}
	rec.AddAttributes(attrs...)
	logger().Emit(ctx, rec)
}
