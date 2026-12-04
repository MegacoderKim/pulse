package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/MegacoderKim/pulse/telemetry"
)

type ctxKey string

const requestIDKey ctxKey = "pulse_request_id"

// RequestIDFromContext returns the request ID assigned to ctx, or "".
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey).(string); ok {
		return v
	}
	return ""
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int
	wroteHeader bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if sr.wroteHeader {
		return
	}
	sr.wroteHeader = true
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if !sr.wroteHeader {
		sr.WriteHeader(http.StatusOK)
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.bytes += n
	return n, err
}

func (sr *statusRecorder) Flush() {
	if fl, ok := sr.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

func withOperationalMiddleware(logger *slog.Logger, obs telemetry.Observer, auth Authenticator, devMode bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		reqID := r.Header.Get("X-Request-ID")
		if reqID == "" {
			reqID = newRequestID()
		}
		w.Header().Set("X-Request-ID", reqID)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		defer func() {
			if pv := recover(); pv != nil {
				logger.Error("pulse: panic recovered",
					"request_id", reqID,
					"method", r.Method,
					"path", r.URL.Path,
					"panic", fmt.Sprint(pv),
					"stack", string(debug.Stack()),
				)
				if !rec.wroteHeader {
					if devMode {
						http.Error(rec, fmt.Sprintf("Internal error (request %s): %v", reqID, pv), http.StatusInternalServerError)
					} else {
						http.Error(rec, fmt.Sprintf("Internal Server Error (request %s)", reqID), http.StatusInternalServerError)
					}
				}
			}

			dur := time.Since(start)
			if obs != nil {
				obs.RecordHTTPRequest(r.Method, r.URL.Path, rec.status, dur)
			}

			logger.Info("http request",
				"request_id", reqID,
				"method", r.Method,
				"path", r.URL.Path,
				"status", rec.status,
				"bytes", rec.bytes,
				"duration_ms", float64(dur.Microseconds())/1000.0,
			)
		}()

		ctx := context.WithValue(r.Context(), requestIDKey, reqID)
		if auth != nil {
			p, err := auth(r)
			if err != nil {
				http.Error(rec, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if p != nil {
				ctx = WithPrincipal(ctx, p)
			}
		}
		r = r.WithContext(ctx)

		next.ServeHTTP(rec, r)
	})
}
