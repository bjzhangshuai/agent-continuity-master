// Package plans resolves immutable paid offers for an account or a shared organization.
package plans

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

var (
	ErrBudget   = errors.New("daily model token or cost allowance exhausted")
	ErrMessages = errors.New("daily sync allowance and message credits exhausted")
	ErrCloud    = errors.New("cloud artifact capacity exhausted")
	ErrBot      = errors.New("bot role, model or group not included in this plan")
	ErrReplies  = errors.New("daily bot reply allowance exhausted")
	id          = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,64}$")
)

// Budget deltas are committed with the bot operation version. Settlement
// replaces the reservation even when a provider reports higher actual usage.
type Budget struct {
	Account, Org string
	Day          time.Time
	Tokens, Cost int64
	Reserve      bool
}

type Policy struct {
	Free     protocol.Benefits
	TestMode bool
}
type BotUse struct {
	Day                       time.Time
	Account, Org, Role, Model string
	Group                     bool
}

func Scope(account, org string) string {
	if org != "" {
		return "org:" + org
	}
	return "account:" + account
}

func DefaultFree() protocol.Benefits {
	return protocol.Benefits{DailyMessages: 10, CloudBytes: 64 << 20, Bandwidth: 512 << 10, DailyReplies: 3, Bots: 1, Tokens: 30000, Cost: 100000, Roles: []string{"assistant", "companion"}, Models: []string{"basic"}}
}

func Demo() protocol.PlanCatalog {
	c := protocol.PlanCatalog{Version: "demo-v2", Free: DefaultFree()}
	add := func(id, name string, price int64, b protocol.Benefits) {
		c.Offers = append(c.Offers, protocol.Plan{ID: id, Name: name, Days: 30, Prices: map[string]int64{"CNY": price, "USD": price, "EUR": price}, Benefits: b})
	}
	add("message", "单条加油包", 1, protocol.Benefits{Credits: 1})
	add("sync-100", "同步 100", 900, protocol.Benefits{DailyMessages: 90})
	add("sync-1000", "同步 1000", 2900, protocol.Benefits{DailyMessages: 990})
	add("cloud-10", "制品空间 10 GiB", 500, protocol.Benefits{CloudBytes: 10 << 30})
	add("cloud-100", "制品空间 100 GiB", 3000, protocol.Benefits{CloudBytes: 100 << 30})
	add("speed-5", "传输 5 MiB/s", 500, protocol.Benefits{Bandwidth: 5 << 20})
	add("speed-20", "传输 20 MiB/s", 1500, protocol.Benefits{Bandwidth: 20 << 20})
	add("bot-chat", "群聊与陪伴", 1200, protocol.Benefits{DailyReplies: 97, Bots: 4, Rooms: 3, Tokens: 500000, Cost: 3000000, Group: true, Roles: []string{"assistant", "companion"}, Models: []string{"basic"}})
	add("bot-expert", "专业领域机器人", 3900, protocol.Benefits{DailyReplies: 497, Bots: 19, Rooms: 10, Tokens: 3000000, Cost: 30000000, Group: true, Roles: []string{"assistant", "companion", "expert"}, Models: []string{"basic", "specialist"}})
	add("bot-slots", "增加 5 个机器人", 500, protocol.Benefits{Bots: 5})
	add("group-slots", "增加 10 个群", 800, protocol.Benefits{Rooms: 10, Group: true})
	add("bot-tokens", "每日额外 100 万 Token", 1200, protocol.Benefits{Tokens: 1000000})
	add("bot-budget", "每日额外 10 元模型成本预算", 1900, protocol.Benefits{Cost: 10000000})
	return c
}

func Parse(raw string, test bool, currencies map[string][]protocol.BillingRate) (protocol.PlanCatalog, error) {
	c := protocol.PlanCatalog{Version: "free-v2", Free: DefaultFree(), Offers: []protocol.Plan{}}
	if raw == "" {
		if test {
			return Demo(), nil
		}
		return c, nil
	}
	c.Version = "" // A custom catalog must have an explicit revision.
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF || !id.MatchString(c.Version) || len(c.Offers) > 128 || !valid(c.Free) || c.Free.Credits != 0 || c.Free.Bandwidth < 65536 {
		return c, errors.New("invalid plan catalog or free limits")
	}
	seen := map[string]bool{}
	for _, p := range c.Offers {
		b := p.Benefits
		if !id.MatchString(p.ID) || seen[p.ID] || strings.TrimSpace(p.Name) == "" || len(p.Name) > 160 || p.Days < 1 || p.Days > 3660 || len(p.Prices) == 0 || !valid(b) || b.DailyMessages+b.Credits+b.CloudBytes+b.Bandwidth+b.DailyReplies+b.Bots+b.Rooms+b.Tokens+b.Cost == 0 || b.Credits > 0 && b.DailyMessages+b.CloudBytes+b.Bandwidth+b.DailyReplies+b.Bots+b.Rooms+b.Tokens+b.Cost > 0 || b.Bandwidth > 0 && b.Bandwidth <= c.Free.Bandwidth {
			return c, fmt.Errorf("invalid or duplicate offer %q", p.ID)
		}
		seen[p.ID] = true
		for currency, n := range p.Prices {
			if _, ok := currencies[currency]; !ok || n <= 0 || n > 100_000_000 {
				return c, fmt.Errorf("invalid price for %s", p.ID)
			}
		}
	}
	return c, nil
}

func valid(b protocol.Benefits) bool {
	for _, n := range []int64{b.DailyMessages, b.Credits, b.Bots, b.Rooms, b.Tokens, b.Cost, b.DailyReplies, b.CloudBytes, b.Bandwidth} {
		if n < 0 {
			return false
		}
	}
	if b.Bots > 1000 || b.Rooms > 1000 || b.Tokens > 1e11 || b.Cost > 1e12 || b.DailyMessages > 1e8 || b.Credits > 1e8 || b.DailyReplies > 1e8 || b.CloudBytes > 1<<50 || b.Bandwidth > 1<<34 {
		return false
	}
	if b.DailyReplies == 0 {
		return (!b.Group || b.Rooms > 0) && len(b.Roles)+len(b.Models) == 0
	}
	if len(b.Roles) == 0 || len(b.Models) == 0 {
		return false
	}
	for _, r := range b.Roles {
		if !slices.Contains([]string{"assistant", "companion", "expert"}, r) {
			return false
		}
	}
	for _, m := range b.Models {
		if !id.MatchString(m) {
			return false
		}
	}
	return true
}

// Grant is projected inside the invoice CAS transaction, including refunds.
// A pending refund suspends access, retaining the original credit spend and expiry.
func Grant(d protocol.BillingDocument) (protocol.PlanGrant, bool) {
	i := d.Invoice
	if i.SourceKind != "plan" || i.Plan == nil || i.Status != "paid" || len(d.Receipts) != 1 || i.AmountMinor <= 0 {
		return protocol.PlanGrant{}, false
	}
	for _, r := range d.Refunds {
		if r.Status != "failed" && r.Status != "rejected" {
			return protocol.PlanGrant{}, false
		}
	}
	r := d.Receipts[0]
	if r.InvoiceID != i.ID || r.PaidAt.IsZero() || r.ProviderTransactionID == "" || r.AmountMinor != i.AmountMinor || r.Currency != i.Currency || (r.Environment != "live") != i.TestMode {
		return protocol.PlanGrant{}, false
	}
	for _, p := range d.Payments {
		if p.ID == r.PaymentID && p.AmountMinor == i.AmountMinor && p.Currency == i.Currency && p.Status == "succeeded" && p.Environment == r.Environment && p.Provider == r.Provider && p.ProviderTransactionID == r.ProviderTransactionID {
			return protocol.PlanGrant{InvoiceID: i.ID, PlanID: i.Plan.ID, Benefits: i.Plan.Benefits, Starts: r.PaidAt, Ends: r.PaidAt.UTC().AddDate(0, 0, i.Plan.Days)}, true
		}
	}
	return protocol.PlanGrant{}, false
}

func Resolve(free protocol.Benefits, grants []protocol.PlanGrant, now time.Time) protocol.PlanStatus {
	v := protocol.PlanStatus{Effective: free, Reset: now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour), Grants: []protocol.PlanGrant{}}
	v.Effective.Roles = slices.Clone(free.Roles)
	v.Effective.Models = slices.Clone(free.Models)
	for _, g := range grants {
		if now.Before(g.Starts) || !now.Before(g.Ends) {
			continue
		}
		v.Grants = append(v.Grants, g)
		b := g.Benefits
		v.Effective.DailyMessages += b.DailyMessages
		v.Effective.Credits += max(0, b.Credits-g.Spent)
		v.Effective.CloudBytes += b.CloudBytes
		v.Effective.Bandwidth = max(v.Effective.Bandwidth, b.Bandwidth)
		v.Effective.DailyReplies += b.DailyReplies
		v.Effective.Bots += b.Bots
		v.Effective.Rooms += b.Rooms
		v.Effective.Tokens += b.Tokens
		v.Effective.Cost += b.Cost
		v.Effective.Group = v.Effective.Group || b.Group
		v.Effective.Roles = union(v.Effective.Roles, b.Roles)
		v.Effective.Models = union(v.Effective.Models, b.Models)
	}
	slices.SortFunc(v.Grants, func(a, b protocol.PlanGrant) int {
		if n := a.Ends.Compare(b.Ends); n != 0 {
			return n
		}
		return strings.Compare(a.InvoiceID, b.InvoiceID)
	})
	return v
}

func union(a, b []string) []string {
	for _, x := range b {
		if !slices.Contains(a, x) {
			a = append(a, x)
		}
	}
	return a
}

func AllowsBot(e protocol.Benefits, b BotUse) bool {
	return e.DailyReplies > 0 && (!b.Group || e.Group) && slices.Contains(e.Roles, b.Role) && slices.Contains(e.Models, b.Model)
}

func CheckBot(v protocol.PlanStatus, b BotUse) error {
	e := v.Effective
	if !AllowsBot(e, b) {
		return ErrBot
	}
	if v.Tokens >= e.Tokens || v.Cost > e.Cost {
		return ErrBudget
	}
	if v.Replies >= e.DailyReplies {
		return ErrReplies
	}
	return nil
}

func Credit(v protocol.PlanStatus) (string, error) {
	if v.Used < v.Effective.DailyMessages {
		return "", nil
	}
	for _, g := range v.Grants {
		if g.Benefits.Credits > g.Spent {
			return g.InvoiceID, nil
		}
	}
	return "", ErrMessages
}
