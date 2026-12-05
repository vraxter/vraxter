package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	vraxterv1 "github.com/vraxter/core/pkg/api/v1"
)

// handleTelemetrySSE streams live Trust Kernel telemetry over Server-Sent Events
// by bridging gRPC EventService.SubscribeTelemetry without any direct disk I/O.
func (b *BFF) handleTelemetrySSE(w http.ResponseWriter, r *http.Request, _ *webSession) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ctx := r.Context()
	stream, err := b.eventCli.SubscribeTelemetry(ctx, &vraxterv1.SubscribeTelemetryRequest{
		TenantId: b.cfg.TenantID, VerticalId: b.cfg.VerticalID,
	})
	if err != nil {
		_, _ = fmt.Fprintf(w, "event: status\ndata: {\"connected\":false,\"error\":%q}\n\n", err.Error())
		flusher.Flush()
		return
	}

	_, _ = fmt.Fprintf(w, "event: status\ndata: {\"connected\":true,\"tenant_id\":%q,\"vertical_id\":%q}\n\n",
		b.cfg.TenantID, b.cfg.VerticalID)
	flusher.Flush()

	type streamItem struct {
		ev  *vraxterv1.TelemetryEvent
		err error
	}
	ch := make(chan streamItem, 16)
	go func() {
		defer close(ch)
		for {
			resp, rErr := stream.Recv()
			if rErr != nil {
				select {
				case ch <- streamItem{err: rErr}:
				case <-ctx.Done():
				}
				return
			}
			select {
			case ch <- streamItem{ev: resp.GetEvent()}:
			case <-ctx.Done():
				return
			}
		}
	}()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case item, open := <-ch:
			if !open || item.err != nil {
				if item.err != nil && item.err != io.EOF {
					_, _ = fmt.Fprintf(w, "event: status\ndata: {\"connected\":false,\"error\":%q}\n\n", item.err.Error())
					flusher.Flush()
				}
				return
			}
			if item.ev == nil {
				continue
			}
			payload, _ := json.Marshal(map[string]any{
				"id":          item.ev.GetId(),
				"kind":        item.ev.GetKind(),
				"tenant_id":   item.ev.GetTenantId(),
				"vertical_id": item.ev.GetVerticalId(),
				"event_id":    item.ev.GetEventId(),
				"proposal_id": item.ev.GetProposalId(),
				"decision_id": item.ev.GetDecisionId(),
				"details":     json.RawMessage(item.ev.GetDetailsJson()),
				"timestamp":   b.now().UTC().Format(time.RFC3339),
			})
			_, _ = fmt.Fprintf(w, "event: telemetry\ndata: %s\n\n", payload)
			flusher.Flush()
		}
	}
}
