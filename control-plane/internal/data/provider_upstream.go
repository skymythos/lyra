package data

import (
	"context"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type providerUpstreamRepo struct {
	data         *Data
	crypt        *configcrypt.Manager
	log          *log.Helper
	allowedHosts string
}

// NewProviderUpstreamRepo builds the provider-upstream repository.
func NewProviderUpstreamRepo(data *Data, crypt *configcrypt.Manager, dataConf *conf.Data, logger log.Logger) (biz.ProviderUpstreamRepo, error) {
	allowedHosts := ""
	if dataConf != nil {
		allowedHosts = dataConf.ProviderUpstreamAllowedHosts
	}
	r := &providerUpstreamRepo{data: data, crypt: crypt, log: log.NewHelper(logger), allowedHosts: allowedHosts}
	if err := r.encryptLegacySecrets(context.Background()); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *providerUpstreamRepo) encryptLegacySecrets(ctx context.Context) error {
	var rows []ProviderUpstream
	if err := r.data.primaryDB().WithContext(ctx).Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		if err := biz.ValidateProviderUpstreamBaseURL(rows[i].BaseURL, r.allowedHosts); err != nil {
			return err
		}
		if rows[i].APIKey == "" || configcrypt.IsCiphertext(rows[i].APIKey) {
			continue
		}
		ciphertext, err := r.crypt.Encrypt(rows[i].APIKey)
		if err != nil {
			return err
		}
		if err := r.data.primaryDB().WithContext(ctx).Model(&ProviderUpstream{}).
			Where("family = ? AND api_key = ?", rows[i].Family, rows[i].APIKey).
			Update("api_key", ciphertext).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *providerUpstreamRepo) toBizProviderUpstream(m *ProviderUpstream) (biz.ProviderUpstream, error) {
	apiKey, err := r.crypt.Decrypt(m.APIKey)
	if err != nil {
		return biz.ProviderUpstream{}, err
	}
	return biz.ProviderUpstream{
		Family:    m.Family,
		BaseURL:   m.BaseURL,
		APIKey:    apiKey,
		UpdatedAt: m.UpdatedAt,
	}, nil
}

func (r *providerUpstreamRepo) Get(ctx context.Context, family string) (*biz.ProviderUpstream, error) {
	var m ProviderUpstream
	err := r.data.primaryDB().WithContext(ctx).Where("family = ?", family).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := r.toBizProviderUpstream(&m)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *providerUpstreamRepo) List(ctx context.Context) ([]biz.ProviderUpstream, error) {
	var rows []ProviderUpstream
	if err := r.data.primaryDB().WithContext(ctx).Order("family").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.ProviderUpstream, 0, len(rows))
	for i := range rows {
		row, err := r.toBizProviderUpstream(&rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

func (r *providerUpstreamRepo) Upsert(ctx context.Context, up biz.ProviderUpstream) error {
	encryptedAPIKey, err := r.crypt.Encrypt(up.APIKey)
	if err != nil {
		return err
	}
	now := time.Now()
	m := &ProviderUpstream{
		Family:    up.Family,
		BaseURL:   up.BaseURL,
		APIKey:    encryptedAPIKey,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return r.data.primaryDB().WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "family"}},
		DoUpdates: clause.Assignments(map[string]any{"base_url": up.BaseURL, "api_key": encryptedAPIKey, "updated_at": now}),
	}).Create(m).Error
}
