package client

import (
	"context"
	"net/url"

	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func (c *Client) Plans(ctx context.Context, organization string) (protocol.PlansResponse, error) {
	var v protocol.PlansResponse
	e := c.Do(ctx, "GET", "/v1/billing/plans?organization_id="+url.QueryEscape(organization), nil, &v)
	return v, e
}

func (c *Client) OrderPlan(ctx context.Context, in protocol.PlanOrder, key string) (protocol.BillingDocument, error) {
	var d protocol.BillingDocument
	e := c.BillingMutation(ctx, "/v1/billing/plan-orders", key, in, &d)
	return d, e
}

func (c *Client) SubmitBot(ctx context.Context, task, bot, text, key string) (protocol.BotTurn, error) {
	return c.SubmitBotMedia(ctx, task, bot, text, key, nil)
}
func (c *Client) SubmitBotMedia(ctx context.Context, task, bot, text, key string, files []protocol.BotAttachment) (protocol.BotTurn, error) {
	var t protocol.BotTurn
	e := c.BillingMutation(ctx, "/v1/tasks/"+url.PathEscape(task)+"/bots/"+url.PathEscape(bot)+"/messages", key, map[string]any{"text": text, "attachments": files}, &t)
	return t, e
}

func (c *Client) BotTurn(ctx context.Context, task, id string) (protocol.BotTurn, error) {
	var t protocol.BotTurn
	e := c.Do(ctx, "GET", "/v1/tasks/"+url.PathEscape(task)+"/bot-turns/"+url.PathEscape(id), nil, &t)
	return t, e
}
