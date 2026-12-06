package api

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"time"

	"hifihub/server/internal/audit"
)

func (a *API) listAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeErrorCode(w, http.StatusBadRequest, "audit_limit_invalid", "limit 必须是非负整数")
			return
		}
		limit = n
	}
	// scope and offset are read-only narrowing for the console drawer. An
	// unrecognised value means the whole log rather than a fresh error code.
	offset := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	scope := q.Get("scope")
	if scope != "ops" && scope != "telemetry" && scope != "all" {
		scope = ""
	}
	if q.Get("totals") != "1" {
		entries, err := a.aud.Page(audit.PageQuery{Limit: limit, Offset: offset, Scope: scope})
		if err != nil {
			writeServiceError(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, entries.Rows)
		return
	}
	// totals=1 is the paged envelope: the drawer needs to name the telemetry it
	// folds away instead of silently ending the list short of it.
	page, err := a.aud.Page(audit.PageQuery{Limit: limit, Offset: offset, Scope: scope, WithTotals: true})
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *API) exportAudit(w http.ResponseWriter, r *http.Request) {
	entries, err := a.aud.All()
	if err != nil {
		writeServiceError(w, http.StatusInternalServerError, err)
		return
	}
	switch r.URL.Query().Get("format") {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit.csv"`)
		w.WriteHeader(http.StatusOK)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "at", "actor", "ip", "action", "target", "detail", "result", "duration_ms"})
		for _, e := range entries {
			_ = cw.Write([]string{
				e.ID, time.Unix(e.At, 0).UTC().Format(time.RFC3339), e.Actor, e.IP,
				e.Action, e.Target, e.Detail, e.Result, strconv.FormatInt(e.DurationMS, 10),
			})
		}
		cw.Flush()
	case "", "json":
		w.Header().Set("Content-Disposition", `attachment; filename="audit.json"`)
		writeJSON(w, http.StatusOK, entries)
	default:
		writeErrorCode(w, http.StatusBadRequest, "audit_format_invalid", "format 仅支持 csv 或 json")
	}
}
