package data

import (
	"context"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// chatSupplyCandidate is the offer/provider join row scanned for console chat
// target selection. Unlike supplyCandidate it carries no balance column:
// unmetered chat never reads provider balances.
type chatSupplyCandidate struct {
	SupplyModelOffer
	ProviderProtocol, BaseURL, APIKeyEncrypted string
	BaseURLs, ExposedProtocols                 []byte
}

// SelectChatSupply picks the direct provider target console chat streams from.
// Eligible offers are enabled, sit on an enabled provider with a configured
// upstream key, and carry a positive weight; the highest weight wins and ties
// break on the lowest offer ID so selection is stable. Offers whose protocol
// list or provider base URLs do not cover the request protocol are skipped.
// Chat is an unmetered playground: no reservation, budget, or ledger writes.
func (r *supplyRepo) SelectChatSupply(ctx context.Context, modelSlug, protocol string) (*biz.ChatSupplyTarget, error) {
	return r.selectChatSupply(ctx, modelSlug, protocol, 0)
}

// SelectChatSupplyForProvider pins console chat to one supply provider.
func (r *supplyRepo) SelectChatSupplyForProvider(ctx context.Context, modelSlug, protocol string, providerID int64) (*biz.ChatSupplyTarget, error) {
	return r.selectChatSupply(ctx, modelSlug, protocol, providerID)
}

func (r *supplyRepo) selectChatSupply(ctx context.Context, modelSlug, protocol string, providerID int64) (*biz.ChatSupplyTarget, error) {
	q := r.data.primaryDB().WithContext(ctx).
		Table("supply_model_offers AS o").
		Select("o.*, p.protocol AS provider_protocol, p.base_url, p.base_urls, p.api_key_encrypted, m.exposed_protocols").
		Joins("JOIN supply_models AS m ON m.id = o.model_id").
		Joins("JOIN supply_providers AS p ON p.id = o.provider_id").
		Where("m.slug = ? AND o.enabled = true AND p.enabled = true AND o.weight > 0 AND p.api_key_encrypted <> ''", modelSlug)
	if providerID > 0 {
		q = q.Where("o.provider_id = ?", providerID)
	}
	var rows []chatSupplyCandidate
	err := q.Order("o.weight DESC, o.id ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		c := &rows[i]
		exposed, err := decodeExposedProtocols(c.ExposedProtocols)
		if err != nil {
			return nil, err
		}
		chosenProtocol := strings.TrimSpace(protocol)
		if chosenProtocol == "" {
			chosenProtocol = playgroundProtocolForOffer(c)
		}
		if chosenProtocol == "" || !supplyPublicProtocolAllowed(exposed, chosenProtocol) {
			continue
		}
		provider := SupplyProvider{Protocol: c.ProviderProtocol, BaseURL: c.BaseURL, BaseURLs: c.BaseURLs}
		baseURL := supplyBaseURLForProtocol(provider, chosenProtocol)
		if baseURL == "" || !supplyOfferProtocol(c.Protocols, c.ProviderProtocol, chosenProtocol) {
			continue
		}
		key, err := r.crypt.Decrypt(c.APIKeyEncrypted)
		if err != nil {
			return nil, err
		}
		return &biz.ChatSupplyTarget{
			ProviderID:    c.ProviderID,
			OfferID:       c.ID,
			Protocol:      chosenProtocol,
			BaseURL:       baseURL,
			APIKey:        key,
			UpstreamModel: c.UpstreamModel,
		}, nil
	}
	return nil, apierr.New(apierr.ModelNotAvailable,
		"no enabled provider offer is available for this model; ask an administrator to connect a supplier")
}

func defaultRequestProtocolForFamily(family string) string {
	switch supplyProtocolFamily(family) {
	case "anthropic":
		return "anthropic_messages"
	case "gemini":
		return "gemini_generate_content"
	default:
		return "openai_chat_completions"
	}
}

// playgroundProtocolForOffer picks the wire protocol console chat forwards with
// when the caller does not pin one. Prefer the provider family's native
// protocol, then the offer's listed protocols, skipping any family that has no
// base URL.
func playgroundProtocolForOffer(c *chatSupplyCandidate) string {
	if c == nil {
		return ""
	}
	provider := SupplyProvider{Protocol: c.ProviderProtocol, BaseURL: c.BaseURL, BaseURLs: c.BaseURLs}
	exposed, err := decodeExposedProtocols(c.ExposedProtocols)
	if err != nil {
		return ""
	}
	listed := decodeAllowedModels(c.Protocols)
	ordered := append([]string{defaultRequestProtocolForFamily(c.ProviderProtocol)}, listed...)
	seen := make(map[string]struct{}, len(ordered))
	for _, protocol := range ordered {
		if _, ok := seen[protocol]; ok {
			continue
		}
		seen[protocol] = struct{}{}
		if !supplyPublicProtocolAllowed(exposed, protocol) || !supplyOfferProtocol(c.Protocols, c.ProviderProtocol, protocol) {
			continue
		}
		if supplyBaseURLForProtocol(provider, protocol) == "" {
			continue
		}
		return protocol
	}
	return ""
}
