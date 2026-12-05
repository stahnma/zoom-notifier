package notify

import (
	"context"
	"sync"

	log "github.com/sirupsen/logrus"
	"github.com/stahnma/zoom-notifier/internal/metrics"
	"github.com/stahnma/zoom-notifier/internal/store"
	"github.com/stahnma/zoom-notifier/internal/zoom"
)

// SlackSender sends a notification to a Slack channel.
type SlackSender interface {
	Send(ctx context.Context, botToken string, channelID string, msg string) error
}

// IRCSender sends a notification to an IRC channel.
type IRCSender interface {
	Send(ctx context.Context, config *store.IRCConfig, channel string, msg string) error
}

// Dispatcher fans out notifications to matching subscriptions.
type Dispatcher struct {
	store store.Store
	slack SlackSender
	irc   IRCSender

	// Zoom base URLs; overridable in tests.
	zoomOAuthURL string
	zoomAPIURL   string

	mu          sync.Mutex
	zoomClients map[string]cachedZoomClient // keyed by Zoom account ID
}

// zoomAPICreds are the fields a Zoom API client is built from.
type zoomAPICreds struct {
	accountID, clientID, clientSecret string
}

// cachedZoomClient pairs a Zoom API client with the credentials it was built
// from, so a credential change in the store is detected and the client rebuilt.
type cachedZoomClient struct {
	creds  zoomAPICreds
	client *zoom.APIClient
}

func NewDispatcher(s store.Store, slack SlackSender, irc IRCSender) *Dispatcher {
	return &Dispatcher{
		store:        s,
		slack:        slack,
		irc:          irc,
		zoomOAuthURL: "https://zoom.us",
		zoomAPIURL:   "https://api.zoom.us",
		zoomClients:  make(map[string]cachedZoomClient),
	}
}

// Dispatch finds all matching subscriptions for a webhook event and sends notifications.
func (d *Dispatcher) Dispatch(ctx context.Context, tenantID string, payload zoom.WebhookPayload) {
	topic := payload.Payload.Object.Topic
	meetingID := payload.Payload.Object.ID

	log.WithFields(log.Fields{
		"tenant_id":  tenantID,
		"event":      payload.Event,
		"meeting_id": meetingID,
		"topic":      topic,
	}).Debug("dispatcher received event")

	// Check meeting filters (single query path: returns matched filter + whether filters exist)
	matchedFilter, hasFilters, err := d.store.CheckFilter(ctx, tenantID, topic)
	if err != nil {
		log.WithError(err).Error("failed to check meeting filters")
		return
	}
	if hasFilters && matchedFilter == nil {
		log.WithFields(log.Fields{
			"tenant_id": tenantID,
			"topic":     topic,
		}).Debug("meeting filtered out")
		return
	}

	// Get matching subscriptions (enabled, matching meeting_id or wildcard)
	subs, err := d.store.GetSubscriptionsForMeeting(ctx, tenantID, meetingID)
	if err != nil {
		log.WithError(err).Error("failed to get subscriptions")
		return
	}

	log.WithFields(log.Fields{
		"tenant_id":     tenantID,
		"subscriptions": len(subs),
	}).Debug("found matching subscriptions")

	if len(subs) == 0 {
		return
	}

	// Format message
	msg := formatMessage(payload)
	if msg == "" {
		return
	}

	// Get tenant for bot token and defaults
	tenant, err := d.store.GetTenant(ctx, tenantID)
	if err != nil || tenant == nil {
		log.WithError(err).WithField("tenant_id", tenantID).Error("failed to get tenant")
		return
	}

	// Resolve suffix: filter override takes precedence over tenant default
	suffix := tenant.DefaultMsgSuffix
	if matchedFilter != nil && matchedFilter.MsgSuffix != nil {
		suffix = *matchedFilter.MsgSuffix
	}

	// Resolve includeLink: filter override takes precedence over tenant default
	// Not yet used in message formatting but wired up for future use
	includeLink := tenant.DefaultIncludeLink
	if matchedFilter != nil && matchedFilter.IncludeLink != nil {
		includeLink = *matchedFilter.IncludeLink
	}
	// Fetch meeting link if enabled
	var meetingLink string
	if includeLink {
		meetingLink = d.getMeetingLink(ctx, tenant.ZoomAccountID, meetingID)
	}

	for _, sub := range subs {
		subMsg := formatMessageWithSuffix(payload, linkedSuffix(sub.Type, suffix, meetingLink))

		log.WithFields(log.Fields{
			"type":    sub.Type,
			"target":  sub.Target,
			"message": subMsg,
		}).Debug("sending notification")

		switch sub.Type {
		case store.SubscriptionTypeSlack:
			botToken := ""
			if tenant.BotToken != nil {
				botToken = *tenant.BotToken
			}
			if err := d.slack.Send(ctx, botToken, sub.Target, subMsg); err != nil {
				metrics.NotificationsSent.WithLabelValues(store.SubscriptionTypeSlack, "error").Inc()
				log.WithError(err).WithFields(log.Fields{
					"target":    sub.Target,
					"tenant_id": tenantID,
				}).Error("failed to send slack notification")
			} else {
				metrics.NotificationsSent.WithLabelValues(store.SubscriptionTypeSlack, "success").Inc()
			}

		case store.SubscriptionTypeIRC:
			configs, err := d.store.GetIRCConfig(ctx, tenantID)
			if err != nil || len(configs) == 0 {
				log.WithError(err).WithField("tenant_id", tenantID).Error("no IRC config found")
				continue
			}
			for _, cfg := range configs {
				if err := d.irc.Send(ctx, cfg, sub.Target, subMsg); err != nil {
					metrics.NotificationsSent.WithLabelValues(store.SubscriptionTypeIRC, "error").Inc()
					log.WithError(err).WithFields(log.Fields{
						"target":    sub.Target,
						"server":    cfg.Server,
						"tenant_id": tenantID,
					}).Error("failed to send IRC notification")
				} else {
					metrics.NotificationsSent.WithLabelValues(store.SubscriptionTypeIRC, "success").Inc()
				}
			}
		}
	}
}

// getOrCreateZoomClient returns the cached Zoom API client for the account,
// rebuilding it when creds differ from those the cached client was built with.
// Reusing a client across calls (and across the account's tenants) keeps its
// OAuth token cached; rebuilding on change ensures rotated or corrected
// credentials take effect without a restart.
func (d *Dispatcher) getOrCreateZoomClient(creds zoomAPICreds) *zoom.APIClient {
	d.mu.Lock()
	defer d.mu.Unlock()

	if cached, ok := d.zoomClients[creds.accountID]; ok && cached.creds == creds {
		return cached.client
	}

	client := zoom.NewAPIClient(d.zoomOAuthURL, d.zoomAPIURL, creds.clientID, creds.clientSecret, creds.accountID)
	d.zoomClients[creds.accountID] = cachedZoomClient{creds: creds, client: client}
	return client
}

// forgetZoomClient removes the cached Zoom API client for the account, if any.
func (d *Dispatcher) forgetZoomClient(accountID string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.zoomClients, accountID)
}

// getMeetingLink fetches the join URL for a meeting using the Zoom account's
// API credentials. It returns "" when the account has none or the lookup fails.
func (d *Dispatcher) getMeetingLink(ctx context.Context, zoomAccountID string, meetingID string) string {
	fields := log.Fields{"account_id": zoomAccountID, "meeting_id": meetingID}
	if zoomAccountID == "" {
		log.WithFields(fields).Debug("tenant has no zoom account, skipping meeting link")
		return ""
	}
	account, err := d.store.GetZoomAccount(ctx, zoomAccountID)
	if err != nil {
		log.WithError(err).WithFields(fields).Warn("failed to load zoom account, skipping meeting link")
		return ""
	}
	if account == nil || !account.HasAPICredentials() {
		// Credentials removed (or account deleted): drop any cached client.
		d.forgetZoomClient(zoomAccountID)
		log.WithFields(fields).Debug("no zoom API credentials configured, skipping meeting link")
		return ""
	}

	client := d.getOrCreateZoomClient(zoomAPICreds{
		accountID:    account.AccountID,
		clientID:     account.ClientID,
		clientSecret: account.ClientSecret,
	})
	link, err := client.GetMeetingJoinLink(meetingID)
	if err != nil {
		log.WithError(err).WithFields(fields).Warn("failed to fetch meeting join link")
		return ""
	}

	log.WithFields(fields).Debug("fetched meeting join link")
	return link
}

func formatMessage(payload zoom.WebhookPayload) string {
	userName := payload.Payload.Object.Participant.UserName
	switch payload.Event {
	case zoom.EventParticipantJoined:
		return userName + " has joined "
	case zoom.EventParticipantLeft:
		return userName + " has left "
	default:
		return ""
	}
}

// linkedSuffix attaches the meeting link to the suffix in the form the output
// renders: Slack turns <url|text> into a clickable link, while IRC has no link
// markup, so the URL is appended as plain text for clients to auto-link.
func linkedSuffix(subType, suffix, meetingLink string) string {
	if meetingLink == "" {
		return suffix
	}
	linkText := suffix
	if linkText == "" {
		linkText = "the Zoom meeting"
	}
	if subType == store.SubscriptionTypeSlack {
		return "<" + meetingLink + "|" + linkText + ">"
	}
	return linkText + " " + meetingLink
}

func formatMessageWithSuffix(payload zoom.WebhookPayload, suffix string) string {
	base := formatMessage(payload)
	if base == "" {
		return ""
	}
	return base + suffix
}
