package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Adrian102022/Deskathon/backend/internal/auth"
	"github.com/Adrian102022/Deskathon/backend/internal/domain"
	"github.com/Adrian102022/Deskathon/backend/internal/store"
)

const (
	ssePageSize       = 50
	sseRetryMillis    = 3000
	sseMaxPagesPerRun = 200
)

type sseStreamState struct {
	cursor         string
	lastSeq        int64
	lastRuntimeSig string
	seenIDs        map[string]struct{}
}

func newSSEStreamState(initialCursor string) *sseStreamState {
	// Never initialize lastSeq from an untrusted client Last-Event-ID prefix:
	// a foreign or tampered cursor (e.g. "999:<other-case-uuid>") is resolved
	// authoritatively by PostgreSQL scoped to (case_id, id). lastSeq advances
	// strictly from events verified and emitted for this owned case.
	return &sseStreamState{
		cursor:  initialCursor,
		lastSeq: 0,
		seenIDs: make(map[string]struct{}),
	}
}

func (s *sseStreamState) shouldEmit(ev domain.ActivityEvent) bool {
	if ev.StreamSeq > 0 && ev.StreamSeq <= s.lastSeq {
		return false
	}
	if _, dup := s.seenIDs[ev.ID]; dup {
		return false
	}
	return true
}

func (s *sseStreamState) markEmitted(ev domain.ActivityEvent) {
	if ev.StreamSeq > s.lastSeq {
		s.lastSeq = ev.StreamSeq
	}
	// Bound fallback map memory on very long-lived streams; stream_seq handles O(1) dedupe once active.
	if len(s.seenIDs) >= 4096 {
		clear(s.seenIDs)
	}
	s.seenIDs[ev.ID] = struct{}{}
	s.cursor = ev.Cursor()
}

func handleCaseEventsSSE(cases store.CaseRepository, broker *EventBroker, pollInterval, heartbeatInterval time.Duration) http.Handler {
	if pollInterval <= 0 {
		pollInterval = time.Second
	}
	if heartbeatInterval <= 0 {
		heartbeatInterval = 15 * time.Second
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := RequestIDFromContext(r.Context())
		subject, ok := auth.SubjectFromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "Inicia sesión para consultar los eventos.", reqID)
			return
		}

		caseID, err := domain.ValidateUUID(r.PathValue("id"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_case_id", "El identificador del expediente no es válido.", reqID)
			return
		}

		if cases == nil {
			writeError(w, http.StatusServiceUnavailable, "unavailable", "El servicio de expedientes no está disponible.", reqID)
			return
		}

		rawCursor := r.Header.Get("Last-Event-ID")
		if rawCursor == "" {
			rawCursor = r.URL.Query().Get("after")
		}
		parsedCursor, err := domain.ParseEventCursor(rawCursor)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "El cursor de eventos no es válido.", reqID)
			return
		}
		initialCursor := ""
		if !parsedCursor.Empty() {
			if parsedCursor.Seq > 0 {
				initialCursor = fmt.Sprintf("%d:%s", parsedCursor.Seq, parsedCursor.EventID)
			} else {
				initialCursor = parsedCursor.EventID
			}
		}

		// Subscribe BEFORE querying initial history so events committed during the initial
		// snapshot/drain window trigger an immediate wakeup instead of being missed until poll.
		var wakeup <-chan struct{}
		if broker != nil {
			var unsubscribe func()
			wakeup, unsubscribe = broker.Subscribe(caseID)
			defer unsubscribe()
		}

		// Verify strict ownership before upgrading to SSE stream.
		initialRuntime, err := cases.GetCaseRuntime(r.Context(), caseID, subject.UserID)
		if err != nil {
			writeCaseError(w, err, reqID)
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, "streaming_unsupported", "El servidor no soporta streaming de eventos.", reqID)
			return
		}

		// Clear global write deadline so long-lived SSE streams stay open safely.
		rc := http.NewResponseController(w)
		_ = rc.SetWriteDeadline(time.Time{})

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		if _, err := fmt.Fprintf(w, "retry: %d\n\n", sseRetryMillis); err != nil {
			return
		}

		state := newSSEStreamState(initialCursor)
		state.lastRuntimeSig = runtimeSignature(initialRuntime)
		if err := writeSSEEvent(w, "", "case.updated", initialRuntime); err != nil {
			return
		}

		// Drain initial history / full backlog from Last-Event-ID immediately.
		if !drainPendingEvents(r, w, cases, caseID, subject.UserID, state, initialCursor != "") {
			return
		}
		flusher.Flush()

		pollTicker := time.NewTicker(pollInterval)
		defer pollTicker.Stop()
		hbTicker := time.NewTicker(heartbeatInterval)
		defer hbTicker.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-hbTicker.C:
				if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
					return
				}
				flusher.Flush()
			case <-wakeup:
				if !flushUpdates(r, w, flusher, cases, caseID, subject.UserID, state) {
					return
				}
			case <-pollTicker.C:
				if !flushUpdates(r, w, flusher, cases, caseID, subject.UserID, state) {
					return
				}
			}
		}
	})
}

func flushUpdates(
	r *http.Request,
	w http.ResponseWriter,
	flusher http.Flusher,
	cases store.CaseRepository,
	caseID, ownerID string,
	state *sseStreamState,
) bool {
	if r.Context().Err() != nil {
		return false
	}

	rt, err := cases.GetCaseRuntime(r.Context(), caseID, ownerID)
	if err != nil {
		return !errors.Is(err, domain.ErrNotFound) && r.Context().Err() == nil
	}

	dirty := false
	sig := runtimeSignature(rt)
	if sig != state.lastRuntimeSig {
		if err := writeSSEEvent(w, "", "case.updated", rt); err != nil {
			return false
		}
		state.lastRuntimeSig = sig
		dirty = true
	}

	emitted, ok := drainPendingEventsCount(r, w, cases, caseID, ownerID, state, true)
	if !ok {
		return false
	}
	if emitted > 0 {
		dirty = true
	}

	if dirty {
		flusher.Flush()
	}
	return true
}

func drainPendingEvents(
	r *http.Request,
	w http.ResponseWriter,
	cases store.CaseRepository,
	caseID, ownerID string,
	state *sseStreamState,
	drainAllPages bool,
) bool {
	_, ok := drainPendingEventsCount(r, w, cases, caseID, ownerID, state, drainAllPages)
	return ok
}

func drainPendingEventsCount(
	r *http.Request,
	w http.ResponseWriter,
	cases store.CaseRepository,
	caseID, ownerID string,
	state *sseStreamState,
	drainAllPages bool,
) (int, bool) {
	totalEmitted := 0
	for page := 0; page < sseMaxPagesPerRun; page++ {
		if r.Context().Err() != nil {
			return totalEmitted, false
		}
		events, err := cases.ListActivityEvents(r.Context(), caseID, ownerID, state.cursor, ssePageSize)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) || r.Context().Err() != nil {
				return totalEmitted, false
			}
			// Transient DB read error: stop this cycle and retry on next poll/wakeup.
			return totalEmitted, true
		}

		advanced := false
		for _, ev := range events {
			if !state.shouldEmit(ev) {
				// Advance cursor safely even if deduplicated.
				if ev.StreamSeq > state.lastSeq {
					state.lastSeq = ev.StreamSeq
				}
				continue
			}
			if err := writeSSEEvent(w, ev.Cursor(), "activity.created", ev); err != nil {
				return totalEmitted, false
			}
			state.markEmitted(ev)
			totalEmitted++
			advanced = true
		}

		if !drainAllPages || len(events) < ssePageSize || !advanced {
			break
		}
	}
	return totalEmitted, true
}

func runtimeSignature(rt domain.CaseRuntime) string {
	return fmt.Sprintf("%s|%t|%t|%d|%d|%d|%d|%d|%d|%d",
		rt.Status, rt.Paused, rt.HasActiveRun,
		rt.PendingTasks, rt.RunningTasks, rt.CompletedTasks, rt.TotalTasks,
		rt.PendingApprovals, rt.PendingInfoRequests, rt.UpdatedAt.UnixNano(),
	)
}

func writeSSEEvent(w http.ResponseWriter, id, eventName string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if id != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
		return err
	}
	return nil
}
