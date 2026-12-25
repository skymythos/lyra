package data

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

const (
	lyraContentMaxBytes    = 256 * 1024
	lyraContentMaxTTL      = 24 * 60 * 60
	lyraContentReadTimeout = 150 * time.Millisecond
	lyraContentReadScript  = `
local ttl = redis.call('PTTL', KEYS[1])
if ttl <= 0 or ttl > tonumber(ARGV[1]) then
    return nil
end
local size = redis.call('STRLEN', KEYS[1])
if size == 0 or size > tonumber(ARGV[2]) then
    return nil
end
return {ttl, redis.call('GET', KEYS[1])}
`
)

type lyraContentSnapshot struct {
	APIKeyID        *int64          `json:"api_key_id"`
	ExecutionID     *string         `json:"execution_id"`
	ParentRequestID *string         `json:"parent_request_id"`
	RequestID       *string         `json:"request_id"`
	Model           *string         `json:"model"`
	Role            *string         `json:"role"`
	Request         json.RawMessage `json:"request"`
	Output          *string         `json:"output"`
	Redacted        *bool           `json:"redacted"`
	OriginalRequest json.RawMessage `json:"original_request"`
	Candidates      json.RawMessage `json:"candidates"`
}

type lyraContentCandidateSnapshot struct {
	RequestID *string `json:"request_id"`
	Model     *string `json:"model"`
	Output    *string `json:"output"`
}

func (r *logsRepo) lyraContent(ctx context.Context, row *logRow) *biz.LogLyraContent {
	ttlSeconds := int64(r.data.lyraContentCaptureTTLSeconds)
	if ttlSeconds <= 0 || ttlSeconds > lyraContentMaxTTL || r.data.lyraContentRedis == nil ||
		row.APIKeyID <= 0 || row.LyraExecutionID == nil || strings.TrimSpace(*row.LyraExecutionID) == "" ||
		row.LyraParentRequestID == nil || strings.TrimSpace(*row.LyraParentRequestID) == "" ||
		strings.TrimSpace(row.RequestID) == "" || row.RequestID == *row.LyraParentRequestID || strings.TrimSpace(row.Model) == "" {
		return nil
	}

	key := "lyra:content:v1:" + strconv.FormatInt(row.APIKeyID, 10) + ":" + *row.LyraExecutionID + ":" + row.RequestID
	readCtx, cancel := context.WithTimeout(ctx, lyraContentReadTimeout)
	defer cancel()
	startedAt := time.Now()
	result, err := r.data.lyraContentRedis.Eval(readCtx, lyraContentReadScript, []string{key}, ttlSeconds*1000, lyraContentMaxBytes).Slice()
	if err != nil || readCtx.Err() != nil || len(result) != 2 {
		return nil
	}
	ttlMillis, ok := result[0].(int64)
	if !ok || ttlMillis <= 0 || ttlMillis > ttlSeconds*1000 {
		return nil
	}
	raw, ok := result[1].(string)
	if !ok || len(raw) == 0 || len(raw) > lyraContentMaxBytes {
		return nil
	}
	expiresAt := startedAt.Add(time.Duration(ttlMillis) * time.Millisecond)
	if !expiresAt.After(time.Now()) {
		return nil
	}
	content := parseLyraContent([]byte(raw), row)
	if content == nil || readCtx.Err() != nil || !expiresAt.After(time.Now()) {
		return nil
	}
	content.ExpiresAt = expiresAt.UTC().Format(time.RFC3339Nano)
	return content
}

func parseLyraContent(raw []byte, row *logRow) *biz.LogLyraContent {
	var snapshot lyraContentSnapshot
	if !decodeExactJSONObject(raw, &snapshot, lyraContentSnapshotField) || snapshot.APIKeyID == nil || *snapshot.APIKeyID != row.APIKeyID ||
		snapshot.ExecutionID == nil || *snapshot.ExecutionID != *row.LyraExecutionID ||
		snapshot.ParentRequestID == nil || *snapshot.ParentRequestID != *row.LyraParentRequestID ||
		snapshot.RequestID == nil || *snapshot.RequestID != row.RequestID ||
		snapshot.Model == nil || *snapshot.Model != row.Model || snapshot.Role == nil ||
		(*snapshot.Role != "panel" && *snapshot.Role != "synthesizer") ||
		snapshot.Output == nil || snapshot.Redacted == nil || !nonEmptyJSONObject(snapshot.Request) {
		return nil
	}

	content := &biz.LogLyraContent{
		Request: snapshot.Request, RequestJSON: string(snapshot.Request),
		Output: *snapshot.Output, Redacted: *snapshot.Redacted,
	}
	if snapshot.OriginalRequest != nil {
		if !nonEmptyJSONObject(snapshot.OriginalRequest) {
			return nil
		}
		originalJSON := string(snapshot.OriginalRequest)
		content.OriginalRequest = snapshot.OriginalRequest
		content.OriginalRequestJSON = &originalJSON
	}
	if snapshot.Candidates != nil {
		var snapshots []json.RawMessage
		if json.Unmarshal(snapshot.Candidates, &snapshots) != nil || snapshots == nil {
			return nil
		}
		candidates := make([]biz.LogLyraContentCandidate, 0, len(snapshots))
		for _, raw := range snapshots {
			var candidate lyraContentCandidateSnapshot
			if !decodeExactJSONObject(raw, &candidate, lyraContentCandidateField) ||
				candidate.RequestID == nil || strings.TrimSpace(*candidate.RequestID) == "" ||
				candidate.Model == nil || strings.TrimSpace(*candidate.Model) == "" || candidate.Output == nil {
				return nil
			}
			candidates = append(candidates, biz.LogLyraContentCandidate{
				RequestID: *candidate.RequestID, Model: *candidate.Model, Output: *candidate.Output,
			})
		}
		content.Candidates = &candidates
	}
	return content
}

func lyraContentSnapshotField(field string) bool {
	switch field {
	case "api_key_id", "execution_id", "parent_request_id", "request_id", "model", "role", "request", "output", "redacted", "original_request", "candidates":
		return true
	default:
		return false
	}
}

func lyraContentCandidateField(field string) bool {
	return field == "request_id" || field == "model" || field == "output"
}

func decodeExactJSONObject(raw []byte, target any, allowed func(string) bool) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return false
	}
	seen := make(map[string]struct{})
	for decoder.More() {
		token, err := decoder.Token()
		field, ok := token.(string)
		if err != nil || !ok || !allowed(field) {
			return false
		}
		if _, exists := seen[field]; exists {
			return false
		}
		seen[field] = struct{}{}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return false
		}
	}
	token, err = decoder.Token()
	return err == nil && token == json.Delim('}') && decoder.Decode(new(any)) == io.EOF && json.Unmarshal(raw, target) == nil
}

func nonEmptyJSONObject(raw json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(raw, &object) == nil && len(object) > 0
}
