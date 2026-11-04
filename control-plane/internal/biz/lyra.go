package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	LyraProtocolChat      = "openai_chat_completions"
	LyraProtocolResponses = "openai_responses"
	LyraProtocolAnthropic = "anthropic_messages"
	lyraRouterPrompt      = "Classify the user's task. Return only a JSON object with exactly these fields: task_type (general, coding, math, writing, analysis, translation, or unknown), difficulty (low, medium, high, or unknown), continuity (continuation, new_task, or unknown), preferred_capabilities (an array of coding, math, writing, analysis, translation, reasoning, general, or text), and uncertainty (low, medium, or high). Do not output a model ID or an answer."
)

var lyraSuffixPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,118}$`)

type LyraComposition struct {
	CandidateModels  []string `json:"candidate_models"`
	SynthesizerModel string   `json:"synthesizer_model"`
}

type LyraModel struct {
	Slug                 string                     `json:"slug"`
	Name                 string                     `json:"name"`
	Description          string                     `json:"description"`
	Mode                 string                     `json:"mode"`
	Enabled              bool                       `json:"enabled"`
	Version              int                        `json:"version"`
	APIProtocols         []string                   `json:"api_protocols"`
	CandidateModels      []string                   `json:"candidate_models,omitempty"`
	SynthesizerModel     string                     `json:"synthesizer_model,omitempty"`
	ProtocolCompositions map[string]LyraComposition `json:"protocol_compositions,omitempty"`
	RouterModels         map[string]string          `json:"router_models,omitempty"`
	Definition           json.RawMessage            `json:"-"`
}

type LyraCandidate struct {
	Model           string   `json:"model"`
	Description     string   `json:"description"`
	APIProtocols    []string `json:"api_protocols"`
	ModalityInput   []string `json:"modality_input"`
	ModalityOutput  []string `json:"modality_output"`
	Capabilities    []string `json:"capabilities"`
	ContextWindow   int64    `json:"context_window"`
	MaxInputTokens  int64    `json:"max_input_tokens"`
	MaxOutputTokens int64    `json:"max_output_tokens"`
	InputUSDPer1M   string   `json:"input_usd_per_1m"`
	OutputUSDPer1M  string   `json:"output_usd_per_1m"`
}

type LyraRepo interface {
	ListLyraModels(context.Context) ([]LyraModel, error)
	GetLyraModel(context.Context, string) (*LyraModel, error)
	UpsertLyraModel(context.Context, LyraModel) (*LyraModel, error)
	SetLyraModelStatus(context.Context, string, bool) (*LyraModel, error)
	AvailableLyraCandidates(context.Context) (map[string][]LyraCandidate, error)
	EnabledLyraDefinitions(context.Context) (map[string]json.RawMessage, map[string][]string, error)
	SaveLyraExecution(context.Context, LyraExecutionReport) error
	ListLyraExecutions(context.Context, *int64, int, int) ([]LyraExecutionView, int64, error)
	GetLyraExecution(context.Context, *int64, string) (*LyraExecutionView, error)
	LyraVersion(context.Context, string, int) (*LyraVersion, error)
}

type LyraExecutionUsage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type LyraExecutionReport struct {
	APIKeyID        int64              `json:"api_key_id"`
	ParentRequestID string             `json:"parent_request_id"`
	ExecutionID     string             `json:"execution_id"`
	Status          string             `json:"status"`
	AttemptCount    int64              `json:"attempt_count"`
	Usage           LyraExecutionUsage `json:"usage"`
	DurationMS      int64              `json:"duration_ms"`
	ModelID         string             `json:"model_id"`
	ModelVersion    int                `json:"model_version"`
	Metadata        struct {
		Mode string `json:"mode"`
	} `json:"metadata"`
	Raw json.RawMessage `json:"-"`
}

type LyraExecutionView struct {
	ExecutionID  string          `json:"execution_id"`
	Model        string          `json:"model"`
	Mode         string          `json:"mode"`
	Status       string          `json:"status"`
	APIKeyID     string          `json:"api_key_id"`
	ActorUserID  string          `json:"actor_user_id"`
	StartedAt    time.Time       `json:"started_at"`
	FinishedAt   *time.Time      `json:"finished_at"`
	InputTokens  int64           `json:"input_tokens"`
	OutputTokens int64           `json:"output_tokens"`
	TotalTokens  int64           `json:"total_tokens"`
	CostUSD      string          `json:"cost_usd"`
	ReportJSON   json.RawMessage `json:"report_json,omitempty"`
}

type LyraVersion struct {
	Slug       string          `json:"slug"`
	Version    int             `json:"version"`
	Enabled    bool            `json:"enabled"`
	Definition json.RawMessage `json:"definition"`
}

type LyraUsecase struct {
	repo     LyraRepo
	identity *IdentityUsecase
	cache    PlatformAPIKeyRefresher
}

func NewLyraUsecase(repo LyraRepo, identity *IdentityUsecase, cache PlatformAPIKeyRefresher) *LyraUsecase {
	return &LyraUsecase{repo: repo, identity: identity, cache: cache}
}

func (uc *LyraUsecase) List(ctx context.Context, userID int64) ([]LyraModel, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	return uc.repo.ListLyraModels(ctx)
}
func (uc *LyraUsecase) Detail(ctx context.Context, userID int64, slug string) (*LyraModel, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	return uc.repo.GetLyraModel(ctx, lyraSlug(slug))
}
func (uc *LyraUsecase) Upsert(ctx context.Context, userID int64, in LyraModel) (*LyraModel, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	in.Slug = lyraSlug(in.Slug)
	if !lyraSuffixPattern.MatchString(strings.TrimPrefix(in.Slug, "lyra/")) || len(in.Slug) > 128 || strings.TrimSpace(in.Name) == "" || len(in.Name) > 128 || len(in.Description) > 4096 {
		return nil, apierr.New(apierr.ValidationFailed, "invalid Lyra model identity")
	}
	available, err := uc.repo.AvailableLyraCandidates(ctx)
	if err != nil {
		return nil, err
	}
	if err := prepareLyraModel(&in, available); err != nil {
		return nil, err
	}
	stored, err := uc.repo.UpsertLyraModel(ctx, in)
	if err != nil {
		return nil, err
	}
	if err := uc.cache.RefreshPlatform(ctx); err != nil {
		return stored, fmt.Errorf("refresh Lyra gateway projection: %w", err)
	}
	return stored, nil
}
func (uc *LyraUsecase) SetStatus(ctx context.Context, userID int64, slug string, enabled bool) (*LyraModel, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	stored, err := uc.repo.SetLyraModelStatus(ctx, lyraSlug(slug), enabled)
	if err != nil {
		return nil, err
	}
	if err := uc.cache.RefreshPlatform(ctx); err != nil {
		return stored, fmt.Errorf("refresh Lyra gateway projection: %w", err)
	}
	return stored, nil
}

func (uc *LyraUsecase) SaveExecution(ctx context.Context, report LyraExecutionReport) error {
	return uc.repo.SaveLyraExecution(ctx, report)
}

func (uc *LyraUsecase) Executions(ctx context.Context, userID int64, offset, limit int) ([]LyraExecutionView, int64, error) {
	scope, err := uc.identity.ResolveUserScope(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	var actor *int64
	if !scope.AllUsers {
		actor = &scope.ActorUserID
	}
	return uc.repo.ListLyraExecutions(ctx, actor, offset, limit)
}

func (uc *LyraUsecase) ExecutionDetail(ctx context.Context, userID int64, executionID string) (*LyraExecutionView, error) {
	scope, err := uc.identity.ResolveUserScope(ctx, userID)
	if err != nil {
		return nil, err
	}
	var actor *int64
	if !scope.AllUsers {
		actor = &scope.ActorUserID
	}
	return uc.repo.GetLyraExecution(ctx, actor, executionID)
}

func (uc *LyraUsecase) Version(ctx context.Context, slug string, version int) (*LyraVersion, error) {
	return uc.repo.LyraVersion(ctx, lyraSlug(slug), version)
}
func lyraSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "lyra/") {
		return raw
	}
	return "lyra/" + raw
}
func validLyraProtocol(p string) bool {
	return p == LyraProtocolChat || p == LyraProtocolResponses || p == LyraProtocolAnthropic
}
func distinctLyraModels(models []string, valid map[string]bool) error {
	seen := map[string]bool{}
	for _, model := range models {
		if model == "" || strings.TrimSpace(model) != model || strings.HasPrefix(strings.ToLower(model), "lyra/") || !valid[model] || seen[model] {
			return apierr.New(apierr.ValidationFailed, "Lyra model requires distinct available atomic models")
		}
		seen[model] = true
	}
	return nil
}
func prepareLyraModel(in *LyraModel, available map[string][]LyraCandidate) error {
	if len(in.APIProtocols) == 0 || len(in.APIProtocols) > 3 {
		return apierr.New(apierr.ValidationFailed, "api_protocols must contain one to three protocols")
	}
	seen := map[string]bool{}
	for _, protocol := range in.APIProtocols {
		if !validLyraProtocol(protocol) || seen[protocol] {
			return apierr.New(apierr.ValidationFailed, "invalid or duplicate Lyra protocol")
		}
		seen[protocol] = true
	}
	switch in.Mode {
	case "composition":
		if len(in.ProtocolCompositions) != len(in.APIProtocols) {
			return apierr.New(apierr.ValidationFailed, "each protocol needs a composition")
		}
		for protocol, composition := range in.ProtocolCompositions {
			if !seen[protocol] || len(composition.CandidateModels) > 4 {
				return apierr.New(apierr.ValidationFailed, "invalid protocol composition")
			}
			valid := availableLyraModels(available[protocol])
			if err := distinctLyraModels(composition.CandidateModels, valid); err != nil {
				return err
			}
			if !valid[composition.SynthesizerModel] || strings.HasPrefix(composition.SynthesizerModel, "lyra/") {
				return apierr.New(apierr.ValidationFailed, "synthesizer is unavailable for protocol")
			}
		}
		in.RouterModels = nil
	case "auto":
		if len(in.RouterModels) != len(in.APIProtocols) {
			return apierr.New(apierr.ValidationFailed, "each protocol needs a router")
		}
		allCandidates := map[string]bool{}
		for protocol, router := range in.RouterModels {
			candidates := availableLyraModels(available[protocol])
			if !seen[protocol] || !candidates[router] {
				return apierr.New(apierr.ValidationFailed, "router is unavailable for protocol")
			}
			if len(candidates) > 256 {
				return apierr.New(apierr.ValidationFailed, "auto supports at most 256 distinct candidates per protocol")
			}
			for model := range candidates {
				allCandidates[model] = true
			}
		}
		if len(allCandidates) > 256 {
			return apierr.New(apierr.ValidationFailed, "auto supports at most 256 distinct candidates across protocols")
		}
		in.ProtocolCompositions = nil
	default:
		return apierr.New(apierr.ValidationFailed, "mode must be composition or auto")
	}
	// Version and definition are minted by the repository in one transaction.
	return nil
}
func availableLyraModels(candidates []LyraCandidate) map[string]bool {
	allowed := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		allowed[candidate.Model] = true
	}
	return allowed
}

// BuildLyraDefinition snapshots only eligible atomic models; a later supply change
// cannot silently expand an older version's candidate set.
func BuildLyraDefinition(in LyraModel, version int, available map[string][]LyraCandidate) (json.RawMessage, error) {
	if err := prepareLyraModel(&in, available); err != nil {
		return nil, err
	}
	var definition any
	if in.Mode == "composition" {
		definition = struct {
			Version              int                        `json:"version"`
			Source               string                     `json:"source"`
			ProtocolCompositions map[string]LyraComposition `json:"protocol_compositions"`
		}{version, "custom", in.ProtocolCompositions}
	} else {
		candidatesByName := map[string]LyraCandidate{}
		for _, protocol := range in.APIProtocols {
			for _, candidate := range available[protocol] {
				existing, ok := candidatesByName[candidate.Model]
				if ok {
					existing.APIProtocols = appendUniqueLyraProtocol(existing.APIProtocols, protocol)
					candidatesByName[candidate.Model] = existing
				} else {
					candidate.APIProtocols = []string{protocol}
					candidatesByName[candidate.Model] = candidate
				}
			}
		}
		names := make([]string, 0, len(candidatesByName))
		for name := range candidatesByName {
			names = append(names, name)
		}
		sort.Strings(names)
		candidates := make([]LyraCandidate, 0, len(names))
		for _, name := range names {
			candidates = append(candidates, candidatesByName[name])
		}
		candidateJSON, err := json.Marshal(candidates)
		if err != nil {
			return nil, err
		}
		snapshot := sha256.Sum256(candidateJSON)
		promptHash := sha256.Sum256([]byte(lyraRouterPrompt))
		definition = map[string]any{
			"version": version, "source": "official", "mode": "auto_v1", "snapshot_hash": hex.EncodeToString(snapshot[:]),
			"max_attempts": 3, "execution_timeout_ms": 120000,
			"auto": map[string]any{"schema_version": 5, "candidate_source": "workspace_available", "candidate_models": candidates, "router_models": in.RouterModels, "max_attempts": 3,
				"routing_policy": map[string]any{"version": 1, "profile": "balanced", "fallback_enabled": true, "session_affinity_enabled": true},
				"prompts":        map[string]any{"router": map[string]any{"id": "lyra-auto-router", "version": 1, "content": lyraRouterPrompt, "content_hash": hex.EncodeToString(promptHash[:])}},
			},
		}
	}
	return json.Marshal(definition)
}
func appendUniqueLyraProtocol(protocols []string, protocol string) []string {
	for _, existing := range protocols {
		if existing == protocol {
			return protocols
		}
	}
	return append(protocols, protocol)
}
