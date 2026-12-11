// Package doris implements the Doris 4.1 Stream Load session-log writer.
package doris

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lush/blowball/pkg/model"
)

const (
	// SessionLogTable is the fixed event table created by deploy/doris DDL.
	SessionLogTable         = "session_event_log"
	streamLoadTimeout       = 60 * time.Second
	streamLoadResponseLimit = 1 << 20
)

var sessionLogLocation = time.FixedZone("UTC+8", 8*60*60)

// Config contains only the Doris FE connection and writer credentials.
type Config struct {
	Endpoint string
	Database string
	Username string
	Password string
}

// StreamLoadFailureKind classifies retry logging without deciding queue ack;
// every non-success remains pending regardless of kind.
type StreamLoadFailureKind string

const (
	StreamLoadFailureTemporary StreamLoadFailureKind = "temporary"
	StreamLoadFailurePermanent StreamLoadFailureKind = "permanent"
	StreamLoadFailureUnknown   StreamLoadFailureKind = "unknown"
)

// StreamLoadError preserves the Doris status and stable batch label.
type StreamLoadError struct {
	Kind    StreamLoadFailureKind
	Label   string
	Status  string
	Message string
	Err     error
}

func (e *StreamLoadError) Error() string {
	if e == nil {
		return ""
	}
	message := e.Message
	if message == "" && e.Err != nil {
		message = e.Err.Error()
	}
	return fmt.Sprintf("doris stream load %s (%s, label=%s): %s", e.Kind, e.Status, e.Label, message)
}

// Unwrap retains the transport/decode cause for errors.Is/As.
func (e *StreamLoadError) Unwrap() error { return e.Err }

// StreamLoader performs one atomic NDJSON Stream Load per call.
type StreamLoader struct {
	cfg  Config
	http *http.Client
}

// NewStreamLoader constructs a writer. Redirects preserve cluster credentials
// because FE commonly redirects Stream Load to a BE; HTTPS downgrade is denied.
func NewStreamLoader(cfg Config) *StreamLoader {
	client := &http.Client{Timeout: streamLoadTimeout}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("doris stream load: too many redirects")
		}
		if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
			return fmt.Errorf("doris stream load: HTTPS downgrade redirect refused")
		}
		req.SetBasicAuth(cfg.Username, cfg.Password)
		return nil
	}
	return &StreamLoader{cfg: cfg, http: client}
}

// CloseIdleConnections releases keep-alive transport resources after the Doris
// flusher has stopped accepting writes.
func (s *StreamLoader) CloseIdleConnections() {
	if s != nil && s.http != nil {
		s.http.CloseIdleConnections()
	}
}

// StreamLoad writes one ordered event batch with a stable idempotency label.
// Success returns nil; a retry also succeeds when Doris explicitly reports the
// existing label's job as FINISHED (committed and visible).
func (s *StreamLoader) StreamLoad(ctx context.Context, label string, events []model.SessionLogEvent) error {
	if len(events) == 0 {
		return nil
	}
	body, err := encodeSessionLogNDJSON(events)
	if err != nil {
		return &StreamLoadError{Kind: StreamLoadFailurePermanent, Label: label, Status: "EncodeError", Err: err}
	}
	endpoint := strings.TrimRight(s.cfg.Endpoint, "/") + "/api/" + url.PathEscape(s.cfg.Database) + "/" + SessionLogTable + "/_stream_load"
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(body))
	if err != nil {
		return &StreamLoadError{Kind: StreamLoadFailurePermanent, Label: label, Status: "RequestError", Err: err}
	}
	req.SetBasicAuth(s.cfg.Username, s.cfg.Password)
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("Expect", "100-continue")
	req.Header.Set("format", "json")
	req.Header.Set("read_json_by_line", "true")
	req.Header.Set("strict_mode", "true")
	req.Header.Set("max_filter_ratio", "0")
	req.Header.Set("label", label)

	resp, err := s.http.Do(req)
	if err != nil {
		return &StreamLoadError{Kind: StreamLoadFailureUnknown, Label: label, Status: "TransportUnknown", Err: err}
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, streamLoadResponseLimit))
	if err != nil {
		return &StreamLoadError{Kind: StreamLoadFailureUnknown, Label: label, Status: "ResponseUnknown", Err: err}
	}
	var result struct {
		Status            string `json:"Status"`
		Message           string `json:"Message"`
		Label             string `json:"Label"`
		ExistingJobStatus string `json:"ExistingJobStatus"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = json.Unmarshal(responseBody, &result) // status classification must not depend on a JSON error body.
		kind := StreamLoadFailurePermanent
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			kind = StreamLoadFailureTemporary
		}
		return &StreamLoadError{Kind: kind, Label: label, Status: resp.Status, Message: result.Message}
	}
	if err := json.Unmarshal(responseBody, &result); err != nil {
		return &StreamLoadError{Kind: StreamLoadFailureUnknown, Label: label, Status: "MalformedResponse", Err: err}
	}
	if result.Status == "Success" ||
		(result.Status == "Label Already Exists" && result.ExistingJobStatus == "FINISHED") {
		return nil
	}
	kind := StreamLoadFailurePermanent
	switch result.Status {
	case "Publish Timeout", "Label Already Exists", "", "Unknown":
		kind = StreamLoadFailureUnknown
	case "Fail":
		kind = StreamLoadFailurePermanent
	default:
		kind = StreamLoadFailureUnknown
	}
	return &StreamLoadError{Kind: kind, Label: label, Status: result.Status, Message: result.Message}
}

func encodeSessionLogNDJSON(events []model.SessionLogEvent) ([]byte, error) {
	var body bytes.Buffer
	for _, event := range events {
		row, err := sessionLogRow(event)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		body.Write(encoded)
		body.WriteByte('\n')
	}
	return body.Bytes(), nil
}

func sessionLogRow(event model.SessionLogEvent) (map[string]any, error) {
	raw, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		return nil, err
	}
	for _, key := range []string{"event_time", "start_time", "first_output_time", "end_time"} {
		value, ok := row[key].(string)
		if !ok || value == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return nil, fmt.Errorf("session log %s: %w", key, err)
		}
		row[key] = parsed.In(sessionLogLocation).Format("2006-01-02 15:04:05.000")
	}
	return row, nil
}
