package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stahnma/zoom-notifier/internal/setup"
	"github.com/stahnma/zoom-notifier/internal/store"
)

// Server implements the generated StrictServerInterface.
type Server struct {
	store     store.Store
	version   string
	commit    string
	buildDate string
	startTime time.Time
}

var _ StrictServerInterface = (*Server)(nil)

func NewServer(s store.Store, version, commit, buildDate string) *Server {
	return &Server{
		store:     s,
		version:   version,
		commit:    commit,
		buildDate: buildDate,
		startTime: time.Now(),
	}
}

// SetupRouter creates an http.Handler with the generated routes and auth middleware.
func SetupRouter(server StrictServerInterface, s store.Store, adminKey string) (http.Handler, error) {
	validator, err := NewRequestValidator(adminKey, s)
	if err != nil {
		return nil, fmt.Errorf("setup request validator: %w", err)
	}
	strictHandler := NewStrictHandler(server, nil)
	return HandlerWithOptions(strictHandler, ChiServerOptions{
		Middlewares: []MiddlewareFunc{validator},
	}), nil
}

func generateAPIKey() (string, error) {
	return setup.GenerateAPIKey()
}

// --- Health ---

func (s *Server) GetHealthz(ctx context.Context, request GetHealthzRequestObject) (GetHealthzResponseObject, error) {
	uptime := time.Since(s.startTime).Round(time.Second).String()
	commit := &s.commit
	buildDate := &s.buildDate

	// Check database
	dbStatus := "ok"
	tenants, err := s.store.ListTenants(ctx)
	tenantCount := 0
	if err != nil {
		dbStatus = "error: " + err.Error()
	} else {
		tenantCount = len(tenants)
	}

	return GetHealthz200JSONResponse{
		Status:    "ok",
		Version:   s.version,
		Commit:    commit,
		BuildDate: buildDate,
		Uptime:    &uptime,
		Database:  &dbStatus,
		Tenants:   &tenantCount,
	}, nil
}

// --- Tenants ---

func (s *Server) ListTenants(ctx context.Context, request ListTenantsRequestObject) (ListTenantsResponseObject, error) {
	log.Debug("listing tenants")
	tenants, err := s.store.ListTenants(ctx)
	if err != nil {
		return nil, err
	}
	log.WithField("count", len(tenants)).Debug("listed tenants")
	result := make(ListTenants200JSONResponse, 0, len(tenants))
	for _, t := range tenants {
		result = append(result, toAPITenant(t))
	}
	return result, nil
}

func (s *Server) CreateTenant(ctx context.Context, request CreateTenantRequestObject) (CreateTenantResponseObject, error) {
	apiKey, err := generateAPIKey()
	if err != nil {
		return nil, err
	}

	id := uuid.New().String()
	if request.Body.Id != nil && *request.Body.Id != "" {
		id = *request.Body.Id
	}

	tenant := &store.Tenant{
		ID:          id,
		APIKey:      apiKey,
		InstalledAt: time.Now(),
	}
	if request.Body.TeamName != nil {
		tenant.TeamName = *request.Body.TeamName
	}
	if request.Body.ZoomAccountId != nil {
		tenant.ZoomAccountID = *request.Body.ZoomAccountId
	}

	if err := s.store.CreateTenant(ctx, tenant); err != nil {
		return nil, err
	}

	log.WithField("tenant_id", id).Info("tenant created via API")
	return CreateTenant201JSONResponse{
		Id:     id,
		ApiKey: apiKey,
	}, nil
}

func (s *Server) GetTenant(ctx context.Context, request GetTenantRequestObject) (GetTenantResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Debug("getting tenant")
	tenant, err := s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	if tenant == nil {
		return GetTenant404JSONResponse{NotFoundJSONResponse{Error: "tenant not found"}}, nil
	}
	return GetTenant200JSONResponse(toAPITenant(tenant)), nil
}

func (s *Server) DeleteTenant(ctx context.Context, request DeleteTenantRequestObject) (DeleteTenantResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Debug("deleting tenant")
	tenant, err := s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	if tenant == nil {
		return DeleteTenant404JSONResponse{NotFoundJSONResponse{Error: "tenant not found"}}, nil
	}
	if err := s.store.DeleteTenant(ctx, request.TenantId); err != nil {
		return nil, err
	}
	return DeleteTenant204Response{}, nil
}

// --- Tenant Defaults ---

func (s *Server) PutTenantDefaults(ctx context.Context, request PutTenantDefaultsRequestObject) (PutTenantDefaultsResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Info("updating tenant defaults via API")
	tenant, err := s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	if tenant == nil {
		return PutTenantDefaults404JSONResponse{NotFoundJSONResponse{Error: "tenant not found"}}, nil
	}

	suffix := tenant.DefaultMsgSuffix
	includeLink := tenant.DefaultIncludeLink
	if request.Body.DefaultMsgSuffix != nil {
		suffix = *request.Body.DefaultMsgSuffix
	}
	if request.Body.DefaultIncludeLink != nil {
		includeLink = *request.Body.DefaultIncludeLink
	}

	if err := s.store.UpdateTenantDefaults(ctx, request.TenantId, suffix, includeLink); err != nil {
		return nil, err
	}

	// Re-fetch to return updated tenant
	tenant, err = s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	return PutTenantDefaults200JSONResponse(toAPITenant(tenant)), nil
}

// --- Admins ---

func (s *Server) ListAdmins(ctx context.Context, request ListAdminsRequestObject) (ListAdminsResponseObject, error) {
	admins, err := s.store.ListAdmins(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	result := make(ListAdmins200JSONResponse, 0, len(admins))
	for _, a := range admins {
		result = append(result, TenantAdmin{
			TenantId:    a.TenantID,
			SlackUserId: a.SlackUserID,
		})
	}
	return result, nil
}

func (s *Server) AddAdmin(ctx context.Context, request AddAdminRequestObject) (AddAdminResponseObject, error) {
	if err := s.store.AddAdmin(ctx, request.TenantId, request.Body.SlackUserId); err != nil {
		return nil, err
	}
	return AddAdmin201Response{}, nil
}

func (s *Server) RemoveAdmin(ctx context.Context, request RemoveAdminRequestObject) (RemoveAdminResponseObject, error) {
	if err := s.store.RemoveAdmin(ctx, request.TenantId, request.UserId); err != nil {
		return nil, err
	}
	return RemoveAdmin204Response{}, nil
}

// --- Subscriptions ---

func (s *Server) ListSubscriptions(ctx context.Context, request ListSubscriptionsRequestObject) (ListSubscriptionsResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Debug("listing subscriptions")
	subs, err := s.store.ListSubscriptions(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	result := make(ListSubscriptions200JSONResponse, 0, len(subs))
	for _, sub := range subs {
		result = append(result, toAPISubscription(sub))
	}
	return result, nil
}

func (s *Server) CreateSubscription(ctx context.Context, request CreateSubscriptionRequestObject) (CreateSubscriptionResponseObject, error) {
	sub := &store.Subscription{
		TenantID: request.TenantId,
		Type:     string(request.Body.Type),
		Target:   request.Body.Target,
		Enabled:  true,
	}
	if request.Body.MeetingId != nil {
		sub.MeetingID = request.Body.MeetingId
	}
	if err := s.store.CreateSubscription(ctx, sub); err != nil {
		return nil, err
	}

	log.WithFields(log.Fields{
		"tenant_id": request.TenantId,
		"type":      sub.Type,
		"target":    sub.Target,
	}).Info("subscription created via API")
	return CreateSubscription201JSONResponse(toAPISubscription(sub)), nil
}

func (s *Server) UpdateSubscription(ctx context.Context, request UpdateSubscriptionRequestObject) (UpdateSubscriptionResponseObject, error) {
	log.WithField("subscription_id", request.SubscriptionId).Info("updating subscription via API")
	sub, err := s.store.GetSubscription(ctx, request.SubscriptionId)
	if err != nil {
		return nil, err
	}
	if sub == nil || sub.TenantID != request.TenantId {
		return UpdateSubscription404JSONResponse{NotFoundJSONResponse{Error: "subscription not found"}}, nil
	}

	if request.Body.Enabled != nil {
		sub.Enabled = *request.Body.Enabled
	}
	if request.Body.Target != nil {
		sub.Target = *request.Body.Target
	}
	if err := s.store.UpdateSubscription(ctx, sub); err != nil {
		return nil, err
	}

	return UpdateSubscription200JSONResponse(toAPISubscription(sub)), nil
}

func (s *Server) DeleteSubscription(ctx context.Context, request DeleteSubscriptionRequestObject) (DeleteSubscriptionResponseObject, error) {
	log.WithField("subscription_id", request.SubscriptionId).Info("deleting subscription via API")
	sub, err := s.store.GetSubscription(ctx, request.SubscriptionId)
	if err != nil {
		return nil, err
	}
	if sub == nil || sub.TenantID != request.TenantId {
		return DeleteSubscription404JSONResponse{NotFoundJSONResponse{Error: "subscription not found"}}, nil
	}
	if err := s.store.DeleteSubscription(ctx, request.SubscriptionId); err != nil {
		return nil, err
	}
	return DeleteSubscription204Response{}, nil
}

// --- Filters ---

func (s *Server) ListFilters(ctx context.Context, request ListFiltersRequestObject) (ListFiltersResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Debug("listing filters")
	filters, err := s.store.ListFilters(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	result := make(ListFilters200JSONResponse, 0, len(filters))
	for _, f := range filters {
		result = append(result, toAPIFilter(f))
	}
	return result, nil
}

func (s *Server) CreateFilter(ctx context.Context, request CreateFilterRequestObject) (CreateFilterResponseObject, error) {
	f := &store.MeetingFilter{
		TenantID:    request.TenantId,
		Pattern:     request.Body.Pattern,
		MsgSuffix:   request.Body.MsgSuffix,
		IncludeLink: request.Body.IncludeLink,
	}
	if err := s.store.CreateFilter(ctx, f); err != nil {
		return nil, err
	}
	log.WithFields(log.Fields{
		"tenant_id": request.TenantId,
		"pattern":   f.Pattern,
	}).Info("filter created via API")
	return CreateFilter201JSONResponse(toAPIFilter(f)), nil
}

func (s *Server) UpdateFilter(ctx context.Context, request UpdateFilterRequestObject) (UpdateFilterResponseObject, error) {
	log.WithFields(log.Fields{
		"tenant_id": request.TenantId,
		"filter_id": request.FilterId,
	}).Info("updating filter via API")
	existing, err := s.store.GetFilter(ctx, request.FilterId)
	if err != nil {
		return nil, err
	}
	if existing == nil || existing.TenantID != request.TenantId {
		return UpdateFilter404JSONResponse{NotFoundJSONResponse{Error: "filter not found"}}, nil
	}

	if request.Body.Pattern != nil {
		existing.Pattern = *request.Body.Pattern
	}
	// These are nullable: a non-nil pointer means the caller sent the field
	existing.MsgSuffix = request.Body.MsgSuffix
	existing.IncludeLink = request.Body.IncludeLink

	if err := s.store.UpdateFilter(ctx, existing); err != nil {
		return nil, err
	}
	return UpdateFilter200JSONResponse(toAPIFilter(existing)), nil
}

func (s *Server) DeleteFilter(ctx context.Context, request DeleteFilterRequestObject) (DeleteFilterResponseObject, error) {
	log.WithField("filter_id", request.FilterId).Info("deleting filter via API")
	existing, err := s.store.GetFilter(ctx, request.FilterId)
	if err != nil {
		return nil, err
	}
	if existing == nil || existing.TenantID != request.TenantId {
		return DeleteFilter404JSONResponse{NotFoundJSONResponse{Error: "filter not found"}}, nil
	}
	if err := s.store.DeleteFilter(ctx, request.FilterId); err != nil {
		return nil, err
	}
	return DeleteFilter204Response{}, nil
}

// --- IRC Config ---

func (s *Server) GetIRCConfig(ctx context.Context, request GetIRCConfigRequestObject) (GetIRCConfigResponseObject, error) {
	configs, err := s.store.GetIRCConfig(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	result := make(GetIRCConfig200JSONResponse, 0, len(configs))
	for _, c := range configs {
		tenantID := c.TenantID
		insecureTLS := c.InsecureTLS
		persistent := c.Persistent
		result = append(result, IRCConfig{
			TenantId:    &tenantID,
			Server:      c.Server,
			Nick:        c.Nick,
			UseTls:      c.UseTLS,
			InsecureTls: &insecureTLS,
			Persistent:  &persistent,
		})
	}
	return result, nil
}

func (s *Server) PutIRCConfig(ctx context.Context, request PutIRCConfigRequestObject) (PutIRCConfigResponseObject, error) {
	useTLS := false
	if request.Body.UseTls != nil {
		useTLS = *request.Body.UseTls
	}
	insecureTLS := false
	if request.Body.InsecureTls != nil {
		insecureTLS = *request.Body.InsecureTls
	}
	persistent := false
	if request.Body.Persistent != nil {
		persistent = *request.Body.Persistent
	}

	c := &store.IRCConfig{
		TenantID:    request.TenantId,
		Server:      request.Body.Server,
		Nick:        request.Body.Nick,
		Password:    request.Body.Password,
		UseTLS:      useTLS,
		InsecureTLS: insecureTLS,
		Persistent:  persistent,
	}
	if err := s.store.UpsertIRCConfig(ctx, c); err != nil {
		return nil, err
	}

	tenantID := request.TenantId
	return PutIRCConfig200JSONResponse{
		TenantId:    &tenantID,
		Server:      c.Server,
		Nick:        c.Nick,
		UseTls:      c.UseTLS,
		InsecureTls: &insecureTLS,
		Persistent:  &persistent,
	}, nil
}

// --- Meetings ---

func (s *Server) ListMeetings(ctx context.Context, request ListMeetingsRequestObject) (ListMeetingsResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Debug("listing meetings")
	meetings, err := s.store.ListActiveMeetings(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	result := make(ListMeetings200JSONResponse, 0, len(meetings))
	for _, m := range meetings {
		result = append(result, toAPIMeeting(m, request.TenantId))
	}
	return result, nil
}

func (s *Server) ListParticipants(ctx context.Context, request ListParticipantsRequestObject) (ListParticipantsResponseObject, error) {
	log.WithField("meeting_id", request.MeetingId).Debug("listing participants")
	tenant, err := s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	// Scope the lookup to the tenant's own Zoom account so one tenant cannot
	// read participants of another account's meetings by guessing an ID.
	if tenant == nil || tenant.ZoomAccountID == "" {
		return ListParticipants404JSONResponse{NotFoundJSONResponse{Error: "meeting not found"}}, nil
	}
	meeting, err := s.store.GetMeeting(ctx, tenant.ZoomAccountID, request.MeetingId)
	if err != nil {
		return nil, err
	}
	if meeting == nil {
		return ListParticipants404JSONResponse{NotFoundJSONResponse{Error: "meeting not found"}}, nil
	}

	participants, err := s.store.GetActiveParticipants(ctx, tenant.ZoomAccountID, request.MeetingId)
	if err != nil {
		return nil, err
	}
	result := make(ListParticipants200JSONResponse, 0, len(participants))
	for _, p := range participants {
		result = append(result, toAPIParticipant(p))
	}
	return result, nil
}

// --- API Key Rotation ---

func (s *Server) RotateAPIKey(ctx context.Context, request RotateAPIKeyRequestObject) (RotateAPIKeyResponseObject, error) {
	newKey, err := generateAPIKey()
	if err != nil {
		return nil, err
	}
	if err := s.store.UpdateTenantAPIKey(ctx, request.TenantId, newKey); err != nil {
		return nil, err
	}
	return RotateAPIKey200JSONResponse{ApiKey: newKey}, nil
}

// --- Zoom Accounts ---

// PutZoomCredentials is the tenant self-service path; see
// store.SelfServiceZoomAccount for when it is refused.
func (s *Server) PutZoomCredentials(ctx context.Context, request PutZoomCredentialsRequestObject) (PutZoomCredentialsResponseObject, error) {
	log.WithField("tenant_id", request.TenantId).Info("updating zoom credentials via API")
	tenant, err := s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	if tenant == nil {
		// The TenantKey check already requires the tenant to exist.
		return nil, fmt.Errorf("tenant %s not found", request.TenantId)
	}
	err = store.SelfServiceZoomAccount(ctx, s.store, tenant,
		request.Body.AccountId, request.Body.ClientId, request.Body.ClientSecret)
	if errors.Is(err, store.ErrZoomAccountManaged) {
		return PutZoomCredentials409JSONResponse{ConflictJSONResponse{
			Error: "zoom account is managed by the operator (shared with other tenants or has its own webhook secret)",
		}}, nil
	}
	if err != nil {
		return nil, err
	}
	return PutZoomCredentials200Response{}, nil
}

func (s *Server) LinkTenantZoomAccount(ctx context.Context, request LinkTenantZoomAccountRequestObject) (LinkTenantZoomAccountResponseObject, error) {
	tenant, err := s.store.GetTenant(ctx, request.TenantId)
	if err != nil {
		return nil, err
	}
	if tenant == nil {
		return LinkTenantZoomAccount404JSONResponse{NotFoundJSONResponse{Error: "tenant not found"}}, nil
	}
	tenant.ZoomAccountID = request.Body.ZoomAccountId
	if err := s.store.UpdateTenant(ctx, tenant); err != nil {
		return nil, err
	}
	log.WithFields(log.Fields{"tenant_id": tenant.ID, "account_id": tenant.ZoomAccountID}).Info("linked tenant to zoom account via admin API")
	return LinkTenantZoomAccount200JSONResponse(toAPITenant(tenant)), nil
}

func (s *Server) ListZoomAccounts(ctx context.Context, _ ListZoomAccountsRequestObject) (ListZoomAccountsResponseObject, error) {
	accounts, err := s.store.ListZoomAccounts(ctx)
	if err != nil {
		return nil, err
	}
	result := make(ListZoomAccounts200JSONResponse, 0, len(accounts))
	for _, a := range accounts {
		za, err := s.toAPIZoomAccount(ctx, a)
		if err != nil {
			return nil, err
		}
		result = append(result, za)
	}
	return result, nil
}

func (s *Server) GetZoomAccount(ctx context.Context, request GetZoomAccountRequestObject) (GetZoomAccountResponseObject, error) {
	account, err := s.store.GetZoomAccount(ctx, request.AccountId)
	if err != nil {
		return nil, err
	}
	if account == nil {
		return GetZoomAccount404JSONResponse{NotFoundJSONResponse{Error: "zoom account not found"}}, nil
	}
	za, err := s.toAPIZoomAccount(ctx, account)
	if err != nil {
		return nil, err
	}
	return GetZoomAccount200JSONResponse(za), nil
}

func (s *Server) PutZoomAccount(ctx context.Context, request PutZoomAccountRequestObject) (PutZoomAccountResponseObject, error) {
	account, err := s.store.GetZoomAccount(ctx, request.AccountId)
	if err != nil {
		return nil, err
	}
	if account == nil {
		account = &store.ZoomAccount{AccountID: request.AccountId}
	}
	if request.Body.WebhookSecret != nil {
		account.WebhookSecret = *request.Body.WebhookSecret
	}
	if request.Body.ClientId != nil {
		account.ClientID = *request.Body.ClientId
	}
	if request.Body.ClientSecret != nil {
		account.ClientSecret = *request.Body.ClientSecret
	}
	if err := s.store.UpsertZoomAccount(ctx, account); err != nil {
		return nil, err
	}
	log.WithField("account_id", account.AccountID).Info("zoom account saved via admin API")

	saved, err := s.store.GetZoomAccount(ctx, account.AccountID)
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, fmt.Errorf("zoom account %s missing after save", account.AccountID)
	}
	za, err := s.toAPIZoomAccount(ctx, saved)
	if err != nil {
		return nil, err
	}
	return PutZoomAccount200JSONResponse(za), nil
}

func (s *Server) DeleteZoomAccount(ctx context.Context, request DeleteZoomAccountRequestObject) (DeleteZoomAccountResponseObject, error) {
	account, err := s.store.GetZoomAccount(ctx, request.AccountId)
	if err != nil {
		return nil, err
	}
	if account == nil {
		return DeleteZoomAccount404JSONResponse{NotFoundJSONResponse{Error: "zoom account not found"}}, nil
	}
	linked, err := s.store.GetTenantByZoomAccount(ctx, request.AccountId)
	if err != nil {
		return nil, err
	}
	if len(linked) > 0 {
		return DeleteZoomAccount409JSONResponse{ConflictJSONResponse{
			Error: fmt.Sprintf("zoom account is linked to %d tenant(s); unlink them first", len(linked)),
		}}, nil
	}
	if err := s.store.DeleteZoomAccount(ctx, request.AccountId); err != nil {
		return nil, err
	}
	log.WithField("account_id", request.AccountId).Info("zoom account deleted via admin API")
	return DeleteZoomAccount204Response{}, nil
}

// --- Zoom Webhook ---

// PostWebhookZoom exists only to satisfy the generated interface. The live
// /webhook/zoom route is registered directly on the top-level router to
// zoom.Handler, which verifies x-zm-signature against the raw body. The strict
// handler only sees a re-encoded body, so signatures cannot be checked here;
// it therefore never processes events.
func (s *Server) PostWebhookZoom(_ context.Context, _ PostWebhookZoomRequestObject) (PostWebhookZoomResponseObject, error) {
	log.Warn("zoom webhook reached strict API handler; ignoring (signature cannot be verified)")
	return PostWebhookZoom200Response{}, nil
}

// --- Type conversion helpers ---

func toAPITenant(t *store.Tenant) Tenant {
	tenant := Tenant{
		Id:                 t.ID,
		ApiKey:             t.APIKey,
		InstalledAt:        &t.InstalledAt,
		DefaultMsgSuffix:   &t.DefaultMsgSuffix,
		DefaultIncludeLink: &t.DefaultIncludeLink,
	}
	if t.TeamName != "" {
		tenant.TeamName = &t.TeamName
	}
	if t.ZoomAccountID != "" {
		tenant.ZoomAccountId = &t.ZoomAccountID
	}
	return tenant
}

func toAPISubscription(sub *store.Subscription) Subscription {
	return Subscription{
		Id:        sub.ID,
		TenantId:  sub.TenantID,
		Type:      SubscriptionType(sub.Type),
		Target:    sub.Target,
		Enabled:   sub.Enabled,
		MeetingId: sub.MeetingID,
		CreatedAt: &sub.CreatedAt,
	}
}

func toAPIFilter(f *store.MeetingFilter) MeetingFilter {
	return MeetingFilter{
		Id:          f.ID,
		TenantId:    f.TenantID,
		Pattern:     f.Pattern,
		MsgSuffix:   f.MsgSuffix,
		IncludeLink: f.IncludeLink,
	}
}

func toAPIMeeting(m *store.ActiveMeeting, tenantID string) ActiveMeeting {
	am := ActiveMeeting{
		MeetingId:     m.MeetingID,
		TenantId:      tenantID,
		ZoomAccountId: m.ZoomAccountID,
		StartTime:     &m.StartTime,
	}
	if m.Topic != "" {
		am.Topic = &m.Topic
	}
	if m.HostID != "" {
		am.HostId = &m.HostID
	}
	if m.JoinURL != "" {
		am.JoinUrl = &m.JoinURL
	}
	return am
}

// toAPIZoomAccount converts an account for API output. Secrets are reported
// only as present/absent.
func (s *Server) toAPIZoomAccount(ctx context.Context, a *store.ZoomAccount) (ZoomAccount, error) {
	linked, err := s.store.GetTenantByZoomAccount(ctx, a.AccountID)
	if err != nil {
		return ZoomAccount{}, err
	}
	tenantIDs := make([]string, 0, len(linked))
	for _, t := range linked {
		tenantIDs = append(tenantIDs, t.ID)
	}
	za := ZoomAccount{
		AccountId:        a.AccountID,
		HasWebhookSecret: a.WebhookSecret != "",
		HasClientSecret:  a.ClientSecret != "",
		TenantIds:        tenantIDs,
		CreatedAt:        &a.CreatedAt,
	}
	if a.ClientID != "" {
		za.ClientId = &a.ClientID
	}
	return za, nil
}

func toAPIParticipant(p *store.Participant) Participant {
	part := Participant{
		Id:        p.ID,
		MeetingId: p.MeetingID,
		UserName:  p.UserName,
		JoinTime:  &p.JoinTime,
		LeaveTime: p.LeaveTime,
	}
	if p.Email != "" {
		part.Email = &p.Email
	}
	return part
}
