package bots

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/internal/plans"
	"github.com/agent-continuity/agent-continuity-master/internal/storage"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

// A single versioned catalog per billing scope makes concurrent publication
// compete for the same slots across tasks and server replicas.
type Profile struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Role         string   `json:"role"`
	Domain       string   `json:"domain,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
	Models       []string `json:"models"`
	Channel      string   `json:"channel,omitempty"`
	Group        bool     `json:"group"`
	Team         []string `json:"team,omitempty"`
	Knowledge    bool     `json:"knowledge"`
	Memory       bool     `json:"memory"`
	Published    bool     `json:"published"`
}
type entry struct {
	Profile
	Task     string `json:"task"`
	Revision int64  `json:"revision"`
}
type Studio struct {
	Version  int64               `json:"version"`
	Profiles []Profile           `json:"profiles"`
	Channels map[string]string   `json:"channels"`
	Models   []string            `json:"models"`
	Slots    int                 `json:"slots"`
	Groups   int                 `json:"groups"`
	Status   protocol.PlanStatus `json:"status"`
	Demo     bool                `json:"demo"`
}
type Edit struct {
	Version int64   `json:"version"`
	Delete  bool    `json:"delete"`
	Profile Profile `json:"profile"`
}

func (s *Service) read(ctx context.Context, kind, owner, resource string, dest any) (operations.Record, error) {
	id := operations.ID(kind, owner, resource)
	r, err := s.repo.GetOperation(ctx, kind, id)
	if errors.Is(err, operations.ErrNotFound) {
		return operations.Record{Kind: kind, ID: id, Owner: owner, Resource: resource, Status: "active"}, nil
	}
	if err != nil {
		return r, err
	}
	if r.Owner != owner || r.Resource != resource {
		return r, storage.ErrUnauthorized
	}
	return r, json.Unmarshal(r.Data, dest)
}
func (s *Service) write(ctx context.Context, r operations.Record, version int64, v any) error {
	if version != r.Version {
		return operations.ErrConflict
	}
	r.Data = operations.Encode(v)
	r.Updated = time.Now().UTC()
	return s.repo.SaveOperation(ctx, r, version, nil)
}
func (s *Service) catalog(ctx context.Context, t protocol.Task) (operations.Record, []entry, error) {
	var items []entry
	r, e := s.read(ctx, "bot_studio", plans.Scope(t.AccountID, t.OrganizationID), "profiles", &items)
	return r, items, e
}
func counts(entries []entry) (int, int) {
	groups := map[string]bool{}
	n := 0
	for _, e := range entries {
		if !e.Published {
			continue
		}
		n++
		if e.Group {
			groups[e.Task] = true
		}
	}
	return n, len(groups)
}
func (s *Service) Studio(ctx context.Context, t protocol.Task) (Studio, error) {
	r, items, e := s.catalog(ctx, t)
	if e != nil {
		return Studio{}, e
	}
	v := Studio{Version: r.Version, Profiles: []Profile{}, Channels: map[string]string{}, Demo: s.config.Demo}
	v.Status, e = s.repo.PlanStatus(ctx, t.AccountID, t.OrganizationID)
	if e != nil {
		return Studio{}, e
	}
	for k := range s.config.Models {
		v.Models = append(v.Models, k)
	}
	sort.Strings(v.Models)
	for k, b := range s.config.Bots {
		if b.Platform != "api" && b.Task == t.ID && b.Owner == t.AccountID {
			v.Channels[k] = b.Platform
		}
	}
	v.Slots, v.Groups = counts(items)
	for _, p := range items {
		if p.Task == t.ID {
			v.Profiles = append(v.Profiles, p.Profile)
		}
	}
	return v, nil
}
func safeText(s string, n int) bool { return len(s) <= n && !strings.ContainsRune(s, 0) }
func (s *Service) Edit(ctx context.Context, t protocol.Task, change Edit) error {
	if !s.config.Demo && !s.config.Studio {
		return storage.ErrUnauthorized
	}
	r, items, err := s.catalog(ctx, t)
	if err != nil {
		return err
	}
	if r.Version != change.Version {
		return operations.ErrConflict
	}
	p := change.Profile
	if !safeID.MatchString(p.ID) {
		return operations.ErrInvalid
	}
	if _, reserved := s.config.Bots[p.ID]; reserved {
		return operations.ErrInvalid
	}
	idx := slices.IndexFunc(items, func(u entry) bool { return u.ID == p.ID && u.Task == t.ID })
	if change.Delete {
		if idx < 0 {
			return storage.ErrNotFound
		}
		items = slices.Delete(items, idx, idx+1)
	} else {
		if strings.TrimSpace(p.Name) == "" || !safeText(p.Name, 120) || !safeText(p.Instructions, 4096) || !safeText(p.Domain, 300) || !slices.Contains([]string{"assistant", "companion", "expert"}, p.Role) || p.Role == "expert" && strings.TrimSpace(p.Domain) == "" || len(p.Models) == 0 || len(p.Models) > 5 || len(p.Team) > 4 || len(p.Team) > 0 && !p.Group || p.Group && p.Memory {
			return operations.ErrInvalid
		}
		if p.Channel != "" {
			ch, ok := s.config.Bots[p.Channel]
			if !ok || ch.Platform == "api" || ch.Task != t.ID || ch.Owner != t.AccountID || ch.Group != p.Group {
				return storage.ErrUnauthorized
			}
		}
		status, err := s.repo.PlanStatus(ctx, t.AccountID, t.OrganizationID)
		if err != nil {
			return err
		}
		for j, model := range p.Models {
			if _, ok := s.config.Models[model]; !ok || slices.Contains(p.Models[:j], model) {
				return operations.ErrInvalid
			}
			if p.Published && !plans.AllowsBot(status.Effective, plans.BotUse{Role: p.Role, Model: model, Group: p.Group}) {
				return plans.ErrBot
			}
		}
		val := entry{Profile: p, Task: t.ID, Revision: r.Version + 1}
		if idx >= 0 {
			items[idx] = val
		} else {
			if len(items) >= 1000 {
				return operations.ErrInvalid
			}
			items = append(items, val)
		}
		if p.Published {
			n, g := counts(items)
			if int64(n) > status.Effective.Bots || int64(g) > status.Effective.Rooms {
				return plans.ErrBot
			}
		}
	}
	channels := map[string]bool{}
	for _, item := range items {
		if !item.Published || item.Task != t.ID {
			continue
		}
		if item.Channel != "" {
			if channels[item.Channel] {
				return operations.ErrConflict
			}
			channels[item.Channel] = true
		}
		for j, member := range item.Team {
			if member == item.ID || slices.Contains(item.Team[:j], member) || !slices.ContainsFunc(items, func(x entry) bool {
				return x.Task == t.ID && x.ID == member && x.Published && x.Group && len(x.Team) == 0
			}) {
				return operations.ErrConflict
			}
		}
	}
	return s.write(ctx, r, change.Version, items)
}

// Resolve a managed profile at admission and again before using credentials.
// The oldest published slots remain available after a downgrade.
func (s *Service) resolve(ctx context.Context, t protocol.Task, id string) (Binding, error) {
	if b, ok := s.config.Bots[id]; ok {
		if !s.config.Demo && (b.Task != t.ID || b.Owner != t.AccountID) {
			return Binding{}, storage.ErrUnauthorized
		}
		b.Task = t.ID
		b.Owner = t.AccountID
		if b.Platform == "api" {
			return b, nil
		}
		// Operators may require an explicit studio publication before receiving.
		_, items, e := s.catalog(ctx, t)
		if e != nil {
			return b, e
		}
		for _, item := range items {
			if item.Task == t.ID && item.Channel == id && item.Published {
				return s.managed(ctx, t, item.ID, items)
			}
		}
		if b.Managed || slices.ContainsFunc(items, func(x entry) bool { return x.Task == t.ID && x.Channel == id }) {
			return b, plans.ErrBot
		}
		return b, nil
	}
	_, items, e := s.catalog(ctx, t)
	if e != nil {
		return Binding{}, e
	}
	return s.managed(ctx, t, id, items)
}
func (s *Service) managed(ctx context.Context, t protocol.Task, id string, items []entry) (Binding, error) {
	for i, p := range items {
		if p.Task != t.ID || p.ID != id || !p.Published {
			continue
		}
		n, g := counts(items[:i+1])
		status, e := s.repo.PlanStatus(ctx, t.AccountID, t.OrganizationID)
		if e != nil {
			return Binding{}, e
		}
		if int64(n) > status.Effective.Bots || p.Group && int64(g) > status.Effective.Rooms {
			return Binding{}, plans.ErrBot
		}
		b := Binding{Task: t.ID, Owner: t.AccountID, Platform: "api", Group: p.Group}
		if p.Channel != "" {
			var ok bool
			b, ok = s.config.Bots[p.Channel]
			if !ok || b.Owner != t.AccountID || b.Task != t.ID || b.Platform == "api" || b.Group != p.Group {
				return Binding{}, storage.ErrUnauthorized
			}
		}
		b.Role = p.Role
		b.Model = p.Models[0]
		b.Domain = p.Domain
		b.Memory = false
		b.Knowledge = false
		b.profile = &p
		return b, nil
	}
	return Binding{}, storage.ErrUnauthorized
}
func (b Binding) revision() int64 {
	if b.profile != nil {
		return b.profile.Revision
	}
	return 0
}
func (b Binding) aliases() []string {
	if b.profile != nil {
		return b.profile.Models
	}
	return append([]string{b.Model}, b.Fallback...)
}
func (s *Service) task(ctx context.Context, owner, id string) (protocol.Task, error) {
	t, e := s.repo.GetTask(ctx, id)
	if e == nil && t.AccountID != owner {
		return t, storage.ErrUnauthorized
	}
	return t, e
}
