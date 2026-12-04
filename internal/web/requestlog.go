package web

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

const (
	logMessage    = "request"
	logMethod     = "method"
	logPath       = "path"
	logStatus     = "status"
	logDuration   = "duration_ms"
	logCanceled   = "canceled"
	logResults    = "results"
	maxLogPath    = 200
	maxLogQuery   = 200
	maxLogFormat  = 32
	maxLogCats    = 100
	pathHealthz   = "/healthz"
	pathReadyz    = "/readyz"
	statusUnknown = 0
)

type requestLogKey struct{}

// requestLog collects the /search fields that only the handler knows. Its
// setters are no-ops on nil so routes without search fields can share code.
type requestLog struct {
	query, format, categories string
	hasCategories             bool
	pageno                    int
	results                   int
	hasResults                bool
}

func requestLogFrom(ctx context.Context) *requestLog {
	rl, _ := ctx.Value(requestLogKey{}).(*requestLog)
	return rl
}

func (rl *requestLog) setParams(query, format string, categories *string) {
	if rl == nil {
		return
	}
	rl.query = clip(query, maxLogQuery)
	rl.format = clip(format, maxLogFormat)
	if rl.format == "" {
		rl.format = formatHTML
	}
	if categories != nil {
		rl.categories, rl.hasCategories = clip(*categories, maxLogCats), true
	}
}

func (rl *requestLog) setPageno(n int) {
	if rl != nil {
		rl.pageno = n
	}
}

func (rl *requestLog) setResults(n int) {
	if rl != nil {
		rl.results, rl.hasResults = n, true
	}
}

// clip cuts s to at most n runes without splitting UTF-8 sequences.
func clip(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == statusUnknown {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == statusUnknown {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// logRequests emits one record per request. It never logs client addresses,
// headers or error text, and the query is a plain string attr so slog quotes it.
func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		var rl *requestLog
		if r.URL.Path == searchPath {
			rl = &requestLog{}
			r = r.WithContext(context.WithValue(r.Context(), requestLogKey{}, rl))
		}
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)

		if sw.status == http.StatusOK && (r.URL.Path == pathHealthz || r.URL.Path == pathReadyz) {
			return
		}
		attrs := []slog.Attr{
			slog.String(logMethod, r.Method),
			slog.String(logPath, clip(r.URL.Path, maxLogPath)),
			slog.Int(logStatus, sw.status),
			slog.Int64(logDuration, time.Since(start).Milliseconds()),
		}
		if sw.status == statusUnknown && r.Context().Err() != nil {
			attrs = append(attrs, slog.Bool(logCanceled, true))
		}
		if rl != nil {
			attrs = rl.appendTo(attrs)
		}
		level := slog.LevelInfo
		if sw.status >= http.StatusInternalServerError {
			level = slog.LevelWarn
		}
		logger.LogAttrs(r.Context(), level, logMessage, attrs...)
	})
}

func (rl *requestLog) appendTo(attrs []slog.Attr) []slog.Attr {
	if rl.format != "" {
		attrs = append(attrs, slog.String(paramFormat, rl.format))
	}
	if rl.hasCategories {
		attrs = append(attrs, slog.String(paramCats, rl.categories))
	}
	if rl.pageno > 0 {
		attrs = append(attrs, slog.Int(paramPageno, rl.pageno))
	}
	if rl.hasResults {
		attrs = append(attrs, slog.Int(logResults, rl.results))
	}
	if rl.format != "" {
		attrs = append(attrs, slog.String(paramQuery, rl.query))
	}
	return attrs
}
