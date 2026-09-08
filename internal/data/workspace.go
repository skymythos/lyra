package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/go-kratos/kratos/v2/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type workspaceRepo struct {
	data              *Data
	cache             *APIKeyCacheWriter
	crypt             *configcrypt.Manager
	notificationCache biz.NotificationCache
	log               *log.Helper
	now               func() time.Time
}

// NewWorkspaceRepo builds the workspace repository.
func NewWorkspaceRepo(data *Data, cache *APIKeyCacheWriter, crypt *configcrypt.Manager, notificationCache biz.NotificationCache, logger log.Logger) biz.WorkspaceRepo {
	return &workspaceRepo{data: data, cache: cache, crypt: crypt, notificationCache: notificationCache, log: log.NewHelper(logger)}
}

func decodeAPIKeyDefaultLimits(raw []byte) *biz.APIKeyDefaultLimits {
	if len(raw) == 0 {
		return nil
	}
	var l biz.APIKeyDefaultLimits
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil
	}
	return &l
}

func decodeSettings(raw []byte) *biz.WorkspaceSettings {
	if len(raw) == 0 {
		return nil
	}
	var s biz.WorkspaceSettings
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil
	}
	s.BillingWindow = biz.WorkspaceCalendarMonth
	return &s
}

func toBizWorkspace(m *Workspace) *biz.Workspace {
	return &biz.Workspace{
		ID:                  m.ID,
		Type:                m.Type,
		Label:               m.Label,
		OwnerUserID:         m.OwnerUserID,
		Timezone:            biz.WorkspaceTimezoneOrDefault(m.Timezone),
		APIKeyDefaultLimits: decodeAPIKeyDefaultLimits(m.APIKeyDefaultLimits),
		Settings:            decodeSettings(m.Settings),
		CreatedAt:           m.CreatedAt,
		UpdatedAt:           m.UpdatedAt,
	}
}

func workspaceTimezoneForCreator(value string) string {
	return biz.WorkspaceTimezoneOrDefault(value)
}

// counters populates balance, month spend, api-key count, and member count.
func (r *workspaceRepo) counters(ctx context.Context, ws *biz.Workspace) {
	db := r.data.primaryDB().WithContext(ctx)
	var wallet Wallet
	if err := db.Where("workspace_id = ?", ws.ID).First(&wallet).Error; err == nil {
		ws.BalanceUsdCents = wallet.BalanceUsdCents
		ws.MonthSpendUsdCents = wallet.MonthSpendUsdCents
	}
	db.Model(&APIKey{}).Where("workspace_id = ? AND status = ?", ws.ID, "active").Count(&ws.APIKeyCount)
	db.Model(&WorkspaceMember{}).Where("workspace_id = ? AND status = ?", ws.ID, "active").Count(&ws.MemberCount)
}

func (r *workspaceRepo) ListForUser(ctx context.Context, userID int64) ([]*biz.Workspace, error) {
	db := r.data.primaryDB().WithContext(ctx)
	var members []WorkspaceMember
	if err := db.Where("user_id = ? AND status = ?", userID, "active").Find(&members).Error; err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return []*biz.Workspace{}, nil
	}
	roleByWS := make(map[int64]string, len(members))
	ids := make([]int64, 0, len(members))
	for _, m := range members {
		roleByWS[m.WorkspaceID] = m.Role
		ids = append(ids, m.WorkspaceID)
	}
	var rows []Workspace
	if err := db.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*biz.Workspace, 0, len(rows))
	for i := range rows {
		ws := toBizWorkspace(&rows[i])
		ws.Role = roleByWS[ws.ID]
		r.counters(ctx, ws)
		out = append(out, ws)
	}
	return out, nil
}

func (r *workspaceRepo) Get(ctx context.Context, workspaceID int64) (*biz.Workspace, error) {
	var m Workspace
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ws := toBizWorkspace(&m)
	r.counters(ctx, ws)
	return ws, nil
}

func (r *workspaceRepo) WorkspaceTimezone(ctx context.Context, workspaceID int64) (string, error) {
	var row struct {
		Timezone string
	}
	err := r.data.primaryDB().WithContext(ctx).
		Model(&Workspace{}).
		Select("timezone").
		Where("id = ?", workspaceID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return biz.WorkspaceTimezoneOrDefault(row.Timezone), nil
}

func (r *workspaceRepo) MemberRole(ctx context.Context, userID, workspaceID int64) (string, bool, error) {
	var m WorkspaceMember
	err := r.data.primaryDB().WithContext(ctx).
		Where("user_id = ? AND workspace_id = ? AND status = ?", userID, workspaceID, "active").
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return m.Role, true, nil
}

func (r *workspaceRepo) MemberRoleByID(ctx context.Context, workspaceID, memberID int64) (string, bool, error) {
	var row WorkspaceMember
	err := r.data.primaryDB().WithContext(ctx).
		Select("role").
		Where("id = ? AND workspace_id = ? AND status = ? AND removed_at IS NULL", memberID, workspaceID, biz.MemberActive).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return row.Role, true, nil
}

func (r *workspaceRepo) MemberAccess(ctx context.Context, userID, workspaceID int64) (*biz.WorkspaceAccess, error) {
	var row struct {
		MemberID    int64
		Role        string
		OwnerUserID int64
	}
	err := r.data.primaryDB().WithContext(ctx).Table("workspace_members AS wm").
		Select("wm.id AS member_id, wm.role, w.owner_user_id").
		Joins("JOIN workspaces AS w ON w.id = wm.workspace_id").
		Where("wm.user_id = ? AND wm.workspace_id = ? AND wm.status = ? AND wm.removed_at IS NULL", userID, workspaceID, biz.MemberActive).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.WorkspaceAccess{Role: row.Role, MemberID: row.MemberID, IsCreator: row.OwnerUserID == userID}, nil
}

func (r *workspaceRepo) Create(ctx context.Context, ws *biz.Workspace, ownerUserID int64, ownerEmail, ownerName string) (*biz.Workspace, error) {
	wsID := idcodec.New()
	memberID := idcodec.New()
	defaultKeyID := int64(0)
	now := time.Now()
	var creator User
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Select("id", "email", "name", "timezone").Where("id = ?", ownerUserID).Take(&creator).Error; err != nil {
			return err
		}
		row := &Workspace{
			ID:          wsID,
			Type:        ws.Type,
			Label:       ws.Label,
			OwnerUserID: ownerUserID,
			Timezone:    workspaceTimezoneForCreator(creator.Timezone),
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		role := biz.RoleOwner
		if ws.Type == biz.WorkspaceTypeEnterprise {
			role = biz.RoleAdmin
		}
		member := &WorkspaceMember{
			ID:          memberID,
			WorkspaceID: wsID,
			UserID:      &ownerUserID,
			Email:       creator.Email,
			Name:        &creator.Name,
			Role:        role,
			Status:      biz.MemberActive,
			JoinedAt:    &now,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := tx.Create(member).Error; err != nil {
			return err
		}
		wallet := newWorkspaceWallet(wsID, now)
		if err := tx.Create(wallet).Error; err != nil {
			return err
		}
		key, created, _, err := ensureMemberDefaultAPIKey(tx, wsID, memberID, ownerUserID, now)
		if err != nil {
			return err
		}
		if created {
			defaultKeyID = key.ID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if defaultKeyID != 0 && r.cache != nil {
		r.cache.OnAPIKeyChange(ctx, defaultKeyID)
	}
	ws.ID = wsID
	ws.OwnerEmail = creator.Email
	ws.OwnerName = creator.Name
	ws.Timezone = workspaceTimezoneForCreator(creator.Timezone)
	ws.CreatedAt = now
	ws.UpdatedAt = now
	return ws, nil
}

func (r *workspaceRepo) Update(ctx context.Context, workspaceID int64, fields map[string]any) (*biz.Workspace, error) {
	upd := map[string]any{"updated_at": time.Now()}
	affectsKeys := false
	for k, v := range fields {
		switch k {
		case "api_key_default_limits":
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			upd[k] = raw
		case "settings":
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			upd[k] = raw
			affectsKeys = true
		case "timezone":
			upd[k] = v
			affectsKeys = true
		default:
			upd[k] = v
		}
	}
	db := r.data.primaryDB().WithContext(ctx)
	var err error
	err = db.Model(&Workspace{}).Where("id = ?", workspaceID).Updates(upd).Error
	if err != nil {
		return nil, err
	}
	if affectsKeys {
		// A timezone update is not complete until the target local-day spend
		// projection and cfg invalidations are visible. Returning success while
		// Redis still serves the previous timezone would make the Workspace UI
		// and Gateway enforce different definitions of "today".
		if err := r.cache.RefreshWorkspace(ctx, workspaceID); err != nil {
			return nil, fmt.Errorf("refresh API key runtime state: %w", err)
		}
	}
	return r.Get(ctx, workspaceID)
}

func (r *workspaceRepo) CountEnterpriseOwned(ctx context.Context, userID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&Workspace{}).
		Where("owner_user_id = ? AND type = ?", userID, biz.WorkspaceTypeEnterprise).Count(&n).Error
	return n, err
}

func (r *workspaceRepo) ListMembers(ctx context.Context, workspaceID int64, query, status string, offset, limit int) ([]*biz.Member, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&WorkspaceMember{}).
		Where("workspace_id = ? AND removed_at IS NULL", workspaceID)
	if status != "" && status != "all" {
		db = db.Where("status = ?", status)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		db = db.Where("LOWER(name) LIKE ? OR LOWER(email) LIKE ? OR LOWER(role) LIKE ?", like, like, like)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []WorkspaceMember
	if err := db.Order("created_at ASC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	memberIDs := make([]int64, 0, len(rows))
	for i := range rows {
		memberIDs = append(memberIDs, rows[i].ID)
	}
	invitesByMember := make(map[int64]*biz.Invite, len(memberIDs))
	if len(memberIDs) > 0 {
		var invites []WorkspaceInvite
		if err := r.data.primaryDB().WithContext(ctx).
			Where("member_id IN ?", memberIDs).
			Order("created_at DESC").
			Find(&invites).Error; err != nil {
			return nil, 0, err
		}
		for i := range invites {
			if _, exists := invitesByMember[invites[i].MemberID]; !exists {
				invitesByMember[invites[i].MemberID] = toBizInvite(&invites[i])
			}
		}
	}
	out := make([]*biz.Member, 0, len(rows))
	for i := range rows {
		member := toBizMember(&rows[i])
		member.Invite = invitesByMember[member.ID]
		out = append(out, member)
	}
	if err := r.populateMemberMonthSpend(ctx, workspaceID, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (r *workspaceRepo) populateMemberMonthSpend(ctx context.Context, workspaceID int64, members []*biz.Member) error {
	if len(members) == 0 {
		return nil
	}
	var workspace Workspace
	if err := r.data.primaryDB().WithContext(ctx).
		Select("type", "timezone").
		Where("id = ?", workspaceID).
		Take(&workspace).Error; err != nil {
		return fmt.Errorf("resolve member spend workspace %d: %w", workspaceID, err)
	}
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	window, err := biz.ResolveWorkspaceMonth(now, workspace.Timezone)
	if err != nil {
		return fmt.Errorf("resolve member spend month for workspace %d: %w", workspaceID, err)
	}
	table, err := usageTableForType(workspace.Type)
	if err != nil {
		return fmt.Errorf("resolve member spend table for workspace %d: %w", workspaceID, err)
	}
	memberIDs := make([]int64, 0, len(members))
	for _, member := range members {
		memberIDs = append(memberIDs, member.ID)
	}
	type memberSpend struct {
		MemberID int64
		Cents    int64
	}
	var rows []memberSpend
	if err := r.data.primaryDB().WithContext(ctx).Table(table).
		Select(`member_id, LEAST(ROUND(COALESCE(SUM(cost_usd), 0) * 100), 9223372036854775807)::bigint AS cents`).
		Where("workspace_id = ? AND member_id IN ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled') AND ts >= ? AND ts < ?",
			workspaceID, memberIDs, window.RangeStart, window.RangeEnd).
		Group("member_id").
		Scan(&rows).Error; err != nil {
		return fmt.Errorf("query member spend for workspace %d: %w", workspaceID, err)
	}
	spendByMemberID := make(map[int64]int64, len(rows))
	for _, row := range rows {
		spendByMemberID[row.MemberID] = row.Cents
	}
	for _, member := range members {
		member.MonthSpendUsdCents = spendByMemberID[member.ID]
	}
	return nil
}

func toBizMember(m *WorkspaceMember) *biz.Member {
	bm := &biz.Member{
		ID:           m.ID,
		WorkspaceID:  m.WorkspaceID,
		Email:        m.Email,
		Role:         m.Role,
		Status:       m.Status,
		JoinedAt:     m.JoinedAt,
		LastActiveAt: m.LastActiveAt,
		RemovedAt:    m.RemovedAt,
	}
	if m.UserID != nil {
		bm.UserID = *m.UserID
	}
	if m.Name != nil {
		bm.Name = *m.Name
	}
	return bm
}

// GetMember returns a member row by (workspace_id, member_id).
func (r *workspaceRepo) GetMember(ctx context.Context, workspaceID, memberID int64) (*biz.Member, error) {
	var m WorkspaceMember
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND workspace_id = ?", memberID, workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizMember(&m), nil
}

// GetMemberByEmail returns a member row by (workspace_id, email).
func (r *workspaceRepo) GetMemberByEmail(ctx context.Context, workspaceID int64, email string) (*biz.Member, error) {
	var m WorkspaceMember
	err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ? AND email = ?", workspaceID, email).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizMember(&m), nil
}

func (r *workspaceRepo) CountActiveOwners(ctx context.Context, workspaceID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&WorkspaceMember{}).
		Where("workspace_id = ? AND role = ? AND status = ?", workspaceID, biz.RoleOwner, biz.MemberActive).
		Count(&n).Error
	return n, err
}

// CreateInvitedMember atomically writes the invited member row + invite token.
func (r *workspaceRepo) CreateInvitedMember(ctx context.Context, m *biz.Member, inv *biz.Invite) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := &WorkspaceMember{
			ID:          m.ID,
			WorkspaceID: m.WorkspaceID,
			Email:       m.Email,
			Role:        m.Role,
			Status:      m.Status,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if m.Name != "" {
			row.Name = &m.Name
		}
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		invRow := &WorkspaceInvite{
			ID:          inv.ID,
			WorkspaceID: inv.WorkspaceID,
			MemberID:    inv.MemberID,
			Email:       inv.Email,
			TokenHash:   inv.TokenHash,
			InvitedBy:   inv.InvitedBy,
			ExpiresAt:   inv.ExpiresAt,
			CreatedAt:   now,
		}
		return tx.Create(invRow).Error
	})
}

func (r *workspaceRepo) ReinviteRemovedMember(ctx context.Context, m *biz.Member, inv *biz.Invite) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		fields := map[string]any{
			"user_id": nil, "name": nil, "role": m.Role, "status": biz.MemberInvited,
			"invited_by": inv.InvitedBy, "joined_at": nil, "last_active_at": nil,
			"removed_at": nil, "updated_at": now,
		}
		if m.Name != "" {
			fields["name"] = m.Name
		}
		res := tx.Model(&WorkspaceMember{}).
			Where("id = ? AND workspace_id = ? AND removed_at IS NOT NULL", m.ID, m.WorkspaceID).
			Updates(fields)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("removed member changed before reinvite")
		}
		return tx.Create(&WorkspaceInvite{
			ID: inv.ID, WorkspaceID: inv.WorkspaceID, MemberID: inv.MemberID,
			Email: inv.Email, TokenHash: inv.TokenHash, InvitedBy: inv.InvitedBy,
			ExpiresAt: inv.ExpiresAt, CreatedAt: now,
		}).Error
	})
}

func (r *workspaceRepo) UpdateMember(ctx context.Context, workspaceID, memberID int64, fields map[string]any, roleChange *biz.MemberRoleChange) (*biz.Member, error) {
	var previousRole string
	var notificationUserID int64
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked WorkspaceMember
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND workspace_id = ?", memberID, workspaceID).
			Take(&locked).Error; err != nil {
			return err
		}
		if locked.RemovedAt != nil {
			return biz.ErrMemberLifecycleChanged
		}
		var ws Workspace
		if err := tx.Select("type", "owner_user_id", "label").Where("id = ?", locked.WorkspaceID).Take(&ws).Error; err != nil {
			return err
		}
		if ws.Type == biz.WorkspaceTypeEnterprise && locked.UserID != nil && *locked.UserID == ws.OwnerUserID {
			return biz.ErrMemberLifecycleChanged
		}
		if role, ok := fields["role"].(string); ok && role == biz.RoleOwner && locked.Status != biz.MemberActive {
			return biz.ErrMemberLifecycleChanged
		}
		newRole, hasRole := fields["role"].(string)
		if hasRole && newRole == locked.Role {
			return nil
		}
		previousRole = locked.Role
		updates := make(map[string]any, len(fields)+1)
		for key, value := range fields {
			updates[key] = value
		}
		updates["updated_at"] = time.Now()
		if err := tx.Model(&WorkspaceMember{}).
			Where("id = ? AND workspace_id = ?", memberID, workspaceID).
			Updates(updates).Error; err != nil {
			return err
		}
		changed = true
		if !hasRole || roleChange == nil || ws.Type != biz.WorkspaceTypeEnterprise {
			return nil
		}
		var err error
		notificationUserID, err = r.appendMemberRoleChange(tx, &locked, &ws, newRole, roleChange)
		return err
	})
	if err != nil {
		return nil, err
	}
	if notificationUserID != 0 && r.notificationCache != nil {
		r.notificationCache.Invalidate(ctx, notificationUserID)
	}
	var m WorkspaceMember
	if err := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND workspace_id = ?", memberID, workspaceID).
		First(&m).Error; err != nil {
		return nil, err
	}
	member := toBizMember(&m)
	if changed {
		member.PreviousRole = previousRole
	}
	return member, nil
}

func (r *workspaceRepo) appendMemberRoleChange(tx *gorm.DB, member *WorkspaceMember, workspace *Workspace, newRole string, change *biz.MemberRoleChange) (int64, error) {
	if change == nil || member == nil || workspace == nil || member.Role == newRole {
		return 0, nil
	}
	recipientEmail := strings.ToLower(strings.TrimSpace(member.Email))
	validEmail := false
	if parsed, err := mail.ParseAddress(recipientEmail); err == nil && strings.EqualFold(parsed.Address, recipientEmail) {
		validEmail = true
	}
	userID := int64(0)
	if member.UserID != nil {
		userID = *member.UserID
	}
	if userID == 0 && !validEmail {
		return 0, nil
	}
	if change.ActorUserID <= 0 {
		return 0, fmt.Errorf("role change actor is required")
	}
	var actor User
	if err := tx.Select("name", "email").Where("id = ?", change.ActorUserID).Take(&actor).Error; err != nil {
		return 0, fmt.Errorf("load role change actor: %w", err)
	}
	resolvedChange := *change
	resolvedChange.ActorName = strings.TrimSpace(actor.Name)
	resolvedChange.ActorEmail = strings.ToLower(strings.TrimSpace(actor.Email))
	now := time.Now().UTC()
	delivery, err := biz.BuildMemberRoleChangeDelivery(workspace.ID, member.Role, newRole, resolvedChange, biz.MemberRoleChangeRecipient{
		UserID: userID, Email: recipientEmail, WorkspaceLabel: workspace.Label,
	}, now)
	if err != nil {
		return 0, err
	}
	if userID != 0 {
		workspaceID := workspace.ID
		sourceRef := change.SourceRef
		if err := tx.Create(&Notification{
			ID: idcodec.New(), UserID: userID, WorkspaceID: &workspaceID, SourceRef: &sourceRef,
			Kind: delivery.Notification.Kind, Severity: delivery.Notification.Severity,
			Title: delivery.Notification.Title, Body: delivery.Notification.Body, CTA: delivery.Notification.CTA, CreatedAt: now,
		}).Error; err != nil {
			return 0, err
		}
	}
	if validEmail {
		mailEvent, err := buildMailOutboxEvent(r.crypt, delivery.Mail)
		if err != nil {
			return 0, err
		}
		if err := tx.Create(&EventOutbox{
			ID: mailEvent.ID, Aggregate: mailEvent.Aggregate, AggregateID: mailEvent.AggregateID,
			Event: mailEvent.Event, Payload: []byte(mailEvent.Payload), NextAttemptAt: mailEvent.NextAttemptAt, CreatedAt: now,
		}).Error; err != nil {
			return 0, err
		}
	}
	return userID, nil
}

func (r *workspaceRepo) SetMemberStatus(ctx context.Context, workspaceID, memberID int64, status string) (*biz.Member, int64, error) {
	var revoked int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked WorkspaceMember
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND workspace_id = ?", memberID, workspaceID).Take(&locked).Error; err != nil {
			return err
		}
		var ws Workspace
		if err := tx.Select("type", "owner_user_id").Where("id = ?", workspaceID).Take(&ws).Error; err != nil {
			return err
		}
		if ws.Type == biz.WorkspaceTypeEnterprise && locked.UserID != nil && *locked.UserID == ws.OwnerUserID && status != locked.Status {
			return biz.ErrMemberLifecycleChanged
		}
		if locked.Role == biz.RoleOwner && status != locked.Status {
			return biz.ErrMemberLifecycleChanged
		}
		if locked.RemovedAt != nil || (status == biz.MemberActive && locked.UserID == nil) {
			return biz.ErrMemberLifecycleChanged
		}
		if status == biz.MemberSuspended {
			res := tx.Model(&APIKey{}).
				Where("workspace_id = ? AND member_id = ? AND status = ?", workspaceID, memberID, biz.APIKeyActive).
				Updates(map[string]any{"status": "disabled", "updated_at": time.Now()})
			if res.Error != nil {
				return res.Error
			}
			revoked = res.RowsAffected
		}
		return tx.Model(&WorkspaceMember{}).
			Where("id = ? AND workspace_id = ?", memberID, workspaceID).
			Updates(map[string]any{"status": status, "removed_at": nil, "updated_at": time.Now()}).Error
	})
	if err != nil {
		return nil, 0, err
	}
	if revoked > 0 && r.cache != nil {
		r.cache.OnWorkspaceChange(ctx, workspaceID)
	}
	member, err := r.GetMember(ctx, workspaceID, memberID)
	return member, revoked, err
}

func (r *workspaceRepo) RemoveMemberAccess(ctx context.Context, workspaceID, memberID int64) (int64, error) {
	var revoked int64
	now := time.Now()
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked WorkspaceMember
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND workspace_id = ?", memberID, workspaceID).Take(&locked).Error; err != nil {
			return err
		}
		var ws Workspace
		if err := tx.Select("type", "owner_user_id").Where("id = ?", workspaceID).Take(&ws).Error; err != nil {
			return err
		}
		if ws.Type == biz.WorkspaceTypeEnterprise && locked.UserID != nil && *locked.UserID == ws.OwnerUserID {
			return biz.ErrMemberLifecycleChanged
		}
		if locked.Role == biz.RoleOwner || locked.RemovedAt != nil {
			return biz.ErrMemberLifecycleChanged
		}
		res := tx.Model(&APIKey{}).
			Where("workspace_id = ? AND member_id = ? AND status = ?", workspaceID, memberID, biz.APIKeyActive).
			Updates(map[string]any{"status": "disabled", "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		revoked = res.RowsAffected
		if err := tx.Model(&WorkspaceMember{}).
			Where("id = ? AND workspace_id = ?", memberID, workspaceID).
			Updates(map[string]any{"status": biz.MemberSuspended, "removed_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&WorkspaceInvite{}).
			Where("workspace_id = ? AND member_id = ?", workspaceID, memberID).
			Where("accepted_at IS NULL AND rejected_at IS NULL AND revoked_at IS NULL").
			Update("revoked_at", now).Error
	})
	if err != nil {
		return 0, err
	}
	if revoked > 0 && r.cache != nil {
		r.cache.OnWorkspaceChange(ctx, workspaceID)
	}
	return revoked, nil
}

func toBizInvite(m *WorkspaceInvite) *biz.Invite {
	inv := &biz.Invite{
		ID:           m.ID,
		WorkspaceID:  m.WorkspaceID,
		MemberID:     m.MemberID,
		Email:        m.Email,
		InvitedBy:    m.InvitedBy,
		ExpiresAt:    m.ExpiresAt,
		AcceptedAt:   m.AcceptedAt,
		RejectedAt:   m.RejectedAt,
		RevokedAt:    m.RevokedAt,
		ResentCount:  m.ResentCount,
		LastResentAt: m.LastResentAt,
		CreatedAt:    m.CreatedAt,
		TokenHash:    m.TokenHash,
	}
	return inv
}

type myInviteRow struct {
	WorkspaceInvite
	WorkspaceLabel string `gorm:"column:workspace_label"`
	WorkspaceType  string `gorm:"column:workspace_type"`
	MemberRole     string `gorm:"column:member_role"`
	InviterName    string `gorm:"column:inviter_name"`
}

func (r *workspaceRepo) myInviteQuery(ctx context.Context, email string) *gorm.DB {
	return r.data.primaryDB().WithContext(ctx).
		Table("workspace_invites AS wi").
		Joins("JOIN workspace_members AS wm ON wm.id = wi.member_id AND wm.workspace_id = wi.workspace_id").
		Joins("JOIN workspaces AS w ON w.id = wi.workspace_id").
		Joins("LEFT JOIN users AS inviter ON inviter.id = wi.invited_by").
		Where("wi.email = ?", email)
}

func applyMyInviteStatus(db *gorm.DB, status string, now time.Time) *gorm.DB {
	switch status {
	case biz.InviteStatusAccepted:
		return db.Where("wi.accepted_at IS NOT NULL")
	case biz.InviteStatusRejected:
		return db.Where("wi.accepted_at IS NULL AND wi.rejected_at IS NOT NULL")
	case biz.InviteStatusRevoked:
		return db.Where("wi.accepted_at IS NULL AND wi.rejected_at IS NULL AND wi.revoked_at IS NOT NULL")
	case biz.InviteStatusExpired:
		return db.Where("wi.accepted_at IS NULL AND wi.rejected_at IS NULL AND wi.revoked_at IS NULL AND wi.expires_at <= ?", now)
	case biz.InviteStatusPending:
		return db.Where("wi.accepted_at IS NULL AND wi.rejected_at IS NULL AND wi.revoked_at IS NULL AND wi.expires_at > ?", now)
	default:
		return db
	}
}

func toBizMyInvite(row *myInviteRow) *biz.MyInvite {
	return &biz.MyInvite{
		Invite: toBizInvite(&row.WorkspaceInvite),
		Workspace: &biz.Workspace{
			ID:    row.WorkspaceID,
			Label: row.WorkspaceLabel,
			Type:  row.WorkspaceType,
		},
		Role:        row.MemberRole,
		InviterName: row.InviterName,
	}
}

func (r *workspaceRepo) ListMyInvites(ctx context.Context, email, status string, now time.Time, offset, limit int) ([]*biz.MyInvite, int64, error) {
	db := applyMyInviteStatus(r.myInviteQuery(ctx, email), status, now)
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []myInviteRow
	if err := db.Select("wi.*, w.label AS workspace_label, w.type AS workspace_type, wm.role AS member_role, COALESCE(inviter.name, '') AS inviter_name").
		Order("CASE WHEN wi.accepted_at IS NULL AND wi.rejected_at IS NULL AND wi.revoked_at IS NULL AND wi.expires_at > NOW() THEN 0 ELSE 1 END, wi.created_at DESC").
		Offset(offset).Limit(limit).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.MyInvite, 0, len(rows))
	for i := range rows {
		out = append(out, toBizMyInvite(&rows[i]))
	}
	return out, total, nil
}

func (r *workspaceRepo) GetMyInviteByID(ctx context.Context, inviteID int64, email string) (*biz.MyInvite, error) {
	var row myInviteRow
	err := r.myInviteQuery(ctx, email).
		Select("wi.*, w.label AS workspace_label, w.type AS workspace_type, wm.role AS member_role, COALESCE(inviter.name, '') AS inviter_name").
		Where("wi.id = ?", inviteID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizMyInvite(&row), nil
}

func (r *workspaceRepo) GetInviteByHash(ctx context.Context, tokenHash string) (*biz.Invite, error) {
	var m WorkspaceInvite
	err := r.data.primaryDB().WithContext(ctx).Where("token_hash = ?", tokenHash).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizInvite(&m), nil
}

func (r *workspaceRepo) GetInviteByMember(ctx context.Context, memberID int64) (*biz.Invite, error) {
	var m WorkspaceInvite
	err := r.data.primaryDB().WithContext(ctx).
		Where("member_id = ?", memberID).Order("created_at DESC").First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizInvite(&m), nil
}

func (r *workspaceRepo) UserEmail(ctx context.Context, userID int64) (string, error) {
	var user User
	if err := r.data.primaryDB().WithContext(ctx).
		Select("email").Where("id = ?", userID).First(&user).Error; err != nil {
		return "", err
	}
	return user.Email, nil
}

func (r *workspaceRepo) UserDisplayName(ctx context.Context, userID int64) (string, error) {
	var user User
	if err := r.data.primaryDB().WithContext(ctx).
		Select("name", "email").Where("id = ?", userID).First(&user).Error; err != nil {
		return "", err
	}
	if name := strings.TrimSpace(user.Name); name != "" {
		return name, nil
	}
	return strings.TrimSpace(user.Email), nil
}

func (r *workspaceRepo) MarkInviteResentAndEnqueue(ctx context.Context, inviteID int64, tokenHash string, expiresAt time.Time, mail biz.MailIntent) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&WorkspaceInvite{}).Where("id = ?", inviteID).Updates(map[string]any{
			"resent_count":   gorm.Expr("resent_count + 1"),
			"last_resent_at": now,
			"token_hash":     tokenHash,
			"expires_at":     expiresAt,
			"rejected_at":    nil,
		}).Error; err != nil {
			return err
		}
		event, err := buildMailOutboxEvent(r.crypt, mail)
		if err != nil {
			return err
		}
		return tx.Create(&EventOutbox{
			ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
			Event: event.Event, Payload: event.Payload, NextAttemptAt: event.NextAttemptAt, CreatedAt: now,
		}).Error
	})
}

func (r *workspaceRepo) RejectInvite(ctx context.Context, inviteID int64, email string, now time.Time) (bool, error) {
	res := r.data.primaryDB().WithContext(ctx).Model(&WorkspaceInvite{}).
		Where("id = ? AND email = ? AND accepted_at IS NULL AND rejected_at IS NULL AND revoked_at IS NULL AND expires_at > ?", inviteID, email, now).
		Update("rejected_at", now)
	return res.RowsAffected == 1, res.Error
}

func (r *workspaceRepo) ConsumeInvite(ctx context.Context, inviteID, memberID, userID int64) error {
	now := time.Now()
	defaultKeyID := int64(0)
	retiredDefaultKeyHashes := []string(nil)
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&WorkspaceInvite{}).
			Where("id = ? AND accepted_at IS NULL AND rejected_at IS NULL AND revoked_at IS NULL AND expires_at > ?", inviteID, now).
			Update("accepted_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return biz.ErrInviteDecisionChanged
		}
		memberUpdate := tx.Model(&WorkspaceMember{}).Where("id = ? AND status = ?", memberID, biz.MemberInvited).
			Updates(map[string]any{
				"user_id":    userID,
				"status":     biz.MemberActive,
				"joined_at":  now,
				"updated_at": now,
			})
		if memberUpdate.Error != nil {
			return memberUpdate.Error
		}
		if memberUpdate.RowsAffected == 0 {
			return biz.ErrInviteDecisionChanged
		}
		var member WorkspaceMember
		if err := tx.Select("workspace_id").Where("id = ?", memberID).First(&member).Error; err != nil {
			return err
		}
		key, changed, retiredHash, err := ensureMemberDefaultAPIKey(tx, member.WorkspaceID, memberID, userID, now)
		if err != nil {
			return err
		}
		if changed {
			defaultKeyID = key.ID
			var histories []APIKeySecretHistory
			if err := tx.Where("api_key_id = ?", key.ID).Find(&histories).Error; err != nil {
				return err
			}
			for _, history := range histories {
				if history.SecretHash != "" {
					retiredDefaultKeyHashes = append(retiredDefaultKeyHashes, history.SecretHash)
				}
			}
			// Keep durable expired history rows as retirement tombstones. Every
			// future hydrate deletes these hashes from Redis, so a transient cache
			// failure cannot make an old secret valid after a later normal hydrate.
			if err := tx.Model(&APIKeySecretHistory{}).Where("api_key_id = ?", key.ID).
				Update("valid_until", now).Error; err != nil {
				return err
			}
			if retiredHash != "" {
				retiredDefaultKeyHashes = append(retiredDefaultKeyHashes, retiredHash)
				tombstone := &APIKeySecretHistory{
					ID: idcodec.New(), APIKeyID: key.ID, SecretHash: retiredHash,
					ValidUntil: now, CreatedAt: now,
				}
				if err := tx.Clauses(clause.OnConflict{
					Columns: []clause.Column{{Name: "secret_hash"}},
					DoUpdates: clause.Assignments(map[string]any{
						"api_key_id": key.ID, "valid_until": now,
					}),
				}).Create(tombstone).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if defaultKeyID != 0 && r.cache != nil {
		r.cache.OnAPIKeySecretReactivated(ctx, defaultKeyID, retiredDefaultKeyHashes)
	}
	return nil
}

func (r *workspaceRepo) BackfillMemberDefaultAPIKeys(ctx context.Context) (int64, error) {
	var members []WorkspaceMember
	// The default credential is a membership invariant for both personal and
	// enterprise workspaces, so this query intentionally has no workspace-type
	// filter.
	err := r.data.primaryDB().WithContext(ctx).
		Where("status = ? AND user_id IS NOT NULL", biz.MemberActive).
		Where(`NOT EXISTS (
			SELECT 1 FROM api_keys ak
			WHERE ak.workspace_id = workspace_members.workspace_id
			  AND ak.member_id = workspace_members.id
			  AND ak.name = 'default'
			  AND ak.auto_created = true
			  AND ak.status <> 'deleted'
		)`).
		Order("created_at ASC").
		Find(&members).Error
	if err != nil {
		return 0, err
	}
	var createdCount int64
	for i := range members {
		member := members[i]
		createdKeyID := int64(0)
		err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var legacy APIKey
			legacyErr := tx.Where(
				"workspace_id = ? AND member_id = ? AND auto_created = ? AND status = ? AND secret_encrypted IS NOT NULL AND secret_encrypted <> '' AND name LIKE ?",
				member.WorkspaceID, member.ID, true, biz.APIKeyActive, "chat-default%",
			).Order("created_at ASC").First(&legacy).Error
			if legacyErr == nil {
				if err := tx.Model(&APIKey{}).Where("id = ?", legacy.ID).Updates(map[string]any{
					"name":       "default",
					"use":        "member default",
					"updated_at": time.Now(),
				}).Error; err != nil {
					return err
				}
				createdKeyID = legacy.ID
				return nil
			}
			if legacyErr != nil && !errors.Is(legacyErr, gorm.ErrRecordNotFound) {
				return legacyErr
			}
			key, created, _, err := ensureMemberDefaultAPIKey(
				tx, member.WorkspaceID, member.ID, *member.UserID, time.Now(),
			)
			if err != nil {
				return err
			}
			if created {
				createdKeyID = key.ID
			}
			return nil
		})
		if err != nil {
			return createdCount, err
		}
		if createdKeyID != 0 {
			createdCount++
			if r.cache != nil {
				r.cache.OnAPIKeyChange(ctx, createdKeyID)
			}
		}
	}
	// Earlier Chat lazy repair used auto-created names such as
	// chat-default-<user>. Once a real system default exists, preserve those
	// credentials as ordinary legacy keys rather than deleting or protecting
	// two defaults for the same member.
	if err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Where("auto_created = ? AND name LIKE ? AND status <> ?", true, "chat-default%", biz.APIKeyDeleted).
		Where(`EXISTS (
			SELECT 1 FROM api_keys system_default
			WHERE system_default.workspace_id = api_keys.workspace_id
			  AND system_default.member_id = api_keys.member_id
			  AND system_default.name = 'default'
			  AND system_default.auto_created = true
			  AND system_default.status <> 'deleted'
		)`).
		Updates(map[string]any{
			"auto_created": false,
			"use":          "legacy console chat",
			"updated_at":   time.Now(),
		}).Error; err != nil {
		return createdCount, err
	}
	return createdCount, nil
}
