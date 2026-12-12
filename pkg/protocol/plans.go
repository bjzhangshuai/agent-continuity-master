package protocol

import "time"

// Daily quotas reset at 00:00 UTC. Credits are spent only after the daily allowance.
type Benefits struct {
	Bots          int64    `json:"bot_slots"`
	Rooms         int64    `json:"group_slots"`
	Tokens        int64    `json:"daily_tokens"`
	Cost          int64    `json:"daily_cost_micros"`
	DailyMessages int64    `json:"daily_messages"`
	Credits       int64    `json:"message_credits"`
	CloudBytes    int64    `json:"cloud_bytes"`
	Bandwidth     int64    `json:"bytes_per_second"`
	DailyReplies  int64    `json:"daily_bot_replies"`
	Group         bool     `json:"group_chats"`
	Roles         []string `json:"bot_roles,omitempty"`
	Models        []string `json:"bot_models,omitempty"`
}
type Plan struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	Days     int              `json:"days"`
	Prices   map[string]int64 `json:"prices_minor"`
	Benefits Benefits         `json:"benefits"`
}
type PlanCatalog struct {
	Version string   `json:"version"`
	Free    Benefits `json:"free"`
	Offers  []Plan   `json:"offers"`
}
type PlanGrant struct {
	InvoiceID string    `json:"invoice_id"`
	PlanID    string    `json:"plan_id"`
	Benefits  Benefits  `json:"benefits"`
	Starts    time.Time `json:"starts_at"`
	Ends      time.Time `json:"expires_at"`
	Spent     int64     `json:"credits_spent"`
}
type PlanStatus struct {
	Tokens    int64       `json:"daily_tokens_used"`
	Cost      int64       `json:"daily_cost_micros_used"`
	Effective Benefits    `json:"effective"`
	Used      int64       `json:"daily_messages_used"`
	Replies   int64       `json:"daily_bot_replies_used"`
	Reserved  int64       `json:"cloud_bytes_reserved"`
	Reset     time.Time   `json:"resets_at"`
	Grants    []PlanGrant `json:"grants"`
}
type PlansResponse struct {
	Catalog  PlanCatalog `json:"catalog"`
	Status   PlanStatus  `json:"status"`
	TestMode bool        `json:"test_mode"`
	Cloud    bool        `json:"cloud_enabled"`
	Bots     bool        `json:"bots_enabled"`
}
type PlanOrder struct {
	BillingAccountID string `json:"billing_account_id"`
	OrganizationID   string `json:"organization_id,omitempty"`
	PlanID           string `json:"plan_id"`
	Version          string `json:"version"`
	Quantity         int64  `json:"quantity"`
}
