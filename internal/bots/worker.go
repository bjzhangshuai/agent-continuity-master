package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

func (s *Service) process(ctx context.Context, r operations.Record) error {
	var m conversation
	if e := json.Unmarshal(r.Data, &m); e != nil {
		return e
	}
	command := m.Command
	m.Command = ""
	t := &m.Turn
	save := func(status string) error {
		r.Updated = time.Now().UTC()
		r.Due = r.Updated.Add(3 * time.Minute)
		r.Status = status
		t.Status = status
		r.Data = operations.Encode(m)
		if e := s.repo.SaveOperation(ctx, r, r.Version, nil); e != nil {
			return e
		}
		r.Version++
		r.Budget = nil
		r.Usage = nil
		return nil
	}
	if r.Status == "pending" {
		return save("delivery_unknown")
	}
	addUsage := func(metric, unit string, n int64, details any) {
		if n == 0 {
			return
		}
		id := operations.ID("usage", r.ID, metric)
		r.Usage = append(r.Usage, protocol.UsageRecord{ID: id, AccountID: r.Owner, OrganizationID: m.Org, Metric: metric, Unit: unit, Quantity: n, ResourceID: r.Resource, IdempotencyKey: r.ID, RecordedAt: time.Now().UTC(), Metadata: operations.Encode(details)})
	}
	totals := func() (int64, int64) {
		var tokens, cost int64
		for _, u := range t.Usage {
			tokens += u.Input + u.Output
			cost += u.Cost
		}
		return tokens, cost
	}
	settle := func() {
		if m.Held == nil {
			return
		}
		tok, cost := totals()
		delta := *m.Held
		delta.Reserve = false
		delta.Tokens = tok - delta.Tokens
		delta.Cost = cost - delta.Cost
		r.Budget = &delta
		m.Held = nil
		addUsage("bot.tokens", "token", tok, t.Usage)
		addUsage("bot.cost_micros", "micro_cny", cost, t.Usage)
	}
	fail := func(err error) error {
		t.Reason = "provider_failed"
		switch {
		case errors.Is(err, plans.ErrBudget):
			t.Reason = "model_budget_exceeded"
		case errors.Is(err, plans.ErrBot):
			t.Reason = "bot_plan_required"
		case errors.Is(err, errUnsupported):
			t.Reason = "unsupported_media"
		}
		settle()
		r.ReleaseBot = &plans.BotUse{Account: r.Owner, Org: m.Org, Day: t.CreatedAt}
		return save("failed")
	}
	if r.Status == "running" {
		return fail(errProvider)
	}
	task, e := s.task(ctx, r.Owner, r.Resource)
	if e != nil || task.OrganizationID != m.Org {
		return fail(plans.ErrBot)
	}
	b, e := s.resolve(ctx, task, t.Bot)
	if e != nil || b.revision() != m.Revision || roomKey(b) != m.RoomKey || b.Role != t.Role || b.Model != t.Model || b.Group != t.Group {
		return fail(plans.ErrBot)
	}
	v, e := s.repo.PlanStatus(ctx, r.Owner, m.Org)
	if e != nil {
		return e
	}
	if !plans.AllowsBot(v.Effective, plans.BotUse{Role: b.Role, Model: b.Model, Group: b.Group}) {
		return fail(plans.ErrBot)
	}
	if e = save("running"); e != nil {
		return e
	}
	work, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	reserve := func(tokens, cost int64) error {
		// Reuse the same reservation on fallback. Each contributor gets its
		// own allowance, plus what earlier successful model calls already spent.
		used, spent := totals()
		next := plans.Budget{Account: r.Owner, Org: m.Org, Day: time.Now().UTC(), Reserve: true, Tokens: used + tokens, Cost: spent + cost}
		delta := next
		old := m.Held
		if old != nil {
			next.Day = old.Day
			delta.Day = old.Day
			delta.Tokens -= old.Tokens
			delta.Cost -= old.Cost
		}
		m.Held = &next
		r.Budget = &delta
		if err := save("running"); err != nil {
			r.Budget = nil
			m.Held = old
			return err
		}
		return nil
	}
	var personal string
	if command != "" && !b.personalEnabled() {
		return fail(plans.ErrBot)
	}
	if b.personalEnabled() {
		input := m
		if command != "" {
			input.Turn.Text = command
		}
		personal, t.Reply, e = s.personal(work, task, input)
		if e != nil {
			return fail(e)
		}
	}
	if t.Reply == "" {
		files, e := s.attachments(work, task, t.Attachments, true)
		if e != nil {
			return fail(e)
		}
		if m.Media.ID != "" {
			f, err := s.fetchMedia(work, b, m.Media)
			if err != nil {
				return fail(err)
			}
			files = append(files, f)
		}
		hist, e := History(work, s.repo, r.Resource, t.Bot, m.RoomKey, 12)
		if e != nil {
			return fail(e)
		}
		var evidence []Hit
		if b.Knowledge || b.profile != nil && b.profile.Knowledge {
			lib, err := s.Library(work, task, nil)
			if err != nil {
				return fail(err)
			}
			evidence = lib.Search(t.Text, 4)
			for _, hit := range evidence {
				t.Sources = append(t.Sources, hit.Title)
			}
		}
		data := "\nReference material: " + string(operations.Encode(evidence))
		if personal != "" {
			data += "\nUser-approved profile: " + personal
		}
		var drafts []string
		if b.profile != nil {
			for _, peer := range b.profile.Team {
				member, err := s.resolve(work, task, peer)
				if err != nil || !member.Group || member.profile == nil || len(member.profile.Team) > 0 || !plans.AllowsBot(v.Effective, plans.BotUse{Role: member.Role, Group: true, Model: member.Model}) {
					return fail(plans.ErrBot)
				}
				p := prompt{system: instructions(member) + data + "\nContribute an independent analysis. Review prior drafts for errors.\n" + strings.Join(drafts, "\n"), question: t.Text, history: hist, files: files}
				answer, u, err := s.route(work, peer, member, p, v, reserve)
				if err != nil {
					return fail(err)
				}
				t.Usage = append(t.Usage, u)
				t.Participants = append(t.Participants, peer)
				drafts = append(drafts, fmt.Sprintf("%s: %.900s", member.profile.Name, answer))
			}
		}
		if len(drafts) > 0 {
			data += "\nSynthesize one answer, resolving disagreements. Drafts:\n" + strings.Join(drafts, "\n")
		}
		p := prompt{system: instructions(b) + data, question: t.Text, history: hist, files: files}
		answer, u, err := s.route(work, t.Bot, b, p, v, reserve)
		if err != nil {
			return fail(err)
		}
		t.Usage = append(t.Usage, u)
		t.Model = u.Model
		if s.config.Demo {
			if len(drafts) > 0 {
				answer += "\n" + strings.Join(drafts, "\n")
			}
			if len(evidence) > 0 {
				answer += "\n" + evidence[0].Title + " · " + evidence[0].Text
			}
			if personal != "" {
				answer += "\n[demo · 已读取个人记忆]"
			}
		}
		t.Reply = fmt.Sprintf("%.3500s", answer)
	}
	settle()
	if b.Platform != "api" {
		if e = save("pending"); e != nil {
			return e
		}
		if e = s.send(work, b, t.Reply, m); e != nil {
			return save("delivery_unknown")
		}
	}
	addUsage("bot.reply", "reply", 1, map[string]string{"bot": t.Bot, "role": t.Role, "model": t.Model})
	return save("completed")
}
