package bots

import (
	"context"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/agent-continuity/agent-continuity-master/internal/operations"
	"github.com/agent-continuity/agent-continuity-master/pkg/protocol"
)

// Knowledge is visible only to this task's bot administrator. Published answers
// can cite these documents. The index uses local sparse TF-IDF, no external upload.
type Document struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Text  string `json:"text"`
}
type Library struct {
	Version   int64      `json:"version"`
	Documents []Document `json:"documents"`
}
type Hit struct {
	ID    string  `json:"id"`
	Title string  `json:"title"`
	Text  string  `json:"text"`
	Score float64 `json:"score"`
}

func (s *Service) Library(ctx context.Context, t protocol.Task, update *Library) (Library, error) {
	var docs []Document
	r, e := s.read(ctx, "bot_knowledge", t.AccountID, t.ID, &docs)
	if e != nil {
		return Library{}, e
	}
	if update == nil {
		return Library{r.Version, docs}, nil
	}
	seen := map[string]bool{}
	bytes := 0
	for _, doc := range update.Documents {
		if seen[doc.ID] || !safeID.MatchString(doc.ID) || !safeText(doc.Title, 200) || strings.TrimSpace(doc.Title) == "" || !safeText(doc.Text, 256<<10) || !utf8.ValidString(doc.Text) || strings.TrimSpace(doc.Text) == "" {
			return Library{}, operations.ErrInvalid
		}
		bytes += len(doc.Text)
		seen[doc.ID] = true
	}
	if len(seen) > 64 || bytes > 1<<20 {
		return Library{}, operations.ErrInvalid
	}
	return Library{r.Version + 1, update.Documents}, s.write(ctx, r, update.Version, update.Documents)
}

type vector map[string]float64

func features(text string) vector {
	v := vector{}
	var word []rune
	var prior rune
	flush := func() {
		if len(word) > 0 {
			v[string(word)]++
			word = nil
		}
	}
	for _, ch := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, ch) || unicode.Is(unicode.Hiragana, ch) || unicode.Is(unicode.Katakana, ch) {
			flush()
			v[string(ch)] += 0.25
			if prior != 0 {
				v[string([]rune{prior, ch})]++
			}
			prior = ch
		} else {
			prior = 0
			if unicode.IsLetter(ch) || unicode.IsDigit(ch) {
				word = append(word, ch)
			} else {
				flush()
			}
		}
	}
	flush()
	return v
}
func cosine(x, y, df vector, n int) float64 {
	weight := func(k string) float64 { return 1 + math.Log((float64(n)+1)/(df[k]+1)) }
	var dot, xx, yy float64
	for k, a := range x {
		w := weight(k)
		xx += a * a * w * w
		dot += a * y[k] * w * w
	}
	for k, b := range y {
		w := weight(k)
		yy += b * b * w * w
	}
	if xx*yy == 0 {
		return 0
	}
	return dot / math.Sqrt(xx*yy)
}
func (lib Library) Search(query string, limit int) []Hit {
	var hits []Hit
	df := vector{}
	// Two passes bound peak memory even for 1 MiB of mixed-language text.
	for _, d := range lib.Documents {
		body := []rune(d.Text)
		for i := 0; i < len(body); i += 420 {
			text := string(body[i:min(len(body), i+480)])
			for k := range features(d.Title + " " + text) {
				df[k]++
			}
			hits = append(hits, Hit{ID: d.ID, Title: d.Title, Text: text})
			if i+480 >= len(body) {
				break
			}
		}
	}
	q := features(query)
	n := len(hits)
	out := hits[:0]
	for _, h := range hits {
		h.Score = cosine(q, features(h.Title+" "+h.Text), df, n)
		if h.Score > 0.015 {
			out = append(out, h)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out[:min(len(out), limit)]
}

// A sender explicitly sets or erases their own preferences. Nothing is
// inferred from other people's messages, and group prompts never load this.
type Memory struct {
	Version     int64  `json:"version"`
	Name        string `json:"name"`
	Preferences string `json:"preferences"`
	Mood        string `json:"mood"`
	Notes       string `json:"notes"`
}

func (s *Service) Memory(ctx context.Context, t protocol.Task, bot, sender string, update *Memory) (Memory, error) {
	var value Memory
	if !safeID.MatchString(bot) {
		return value, operations.ErrInvalid
	}
	resource := operations.ID("personal", t.ID, bot+"\x00"+sender)
	r, e := s.read(ctx, "bot_memory", t.AccountID, resource, &value)
	if e != nil {
		return value, e
	}
	value.Version = r.Version
	if update == nil {
		return value, nil
	}
	if !safeText(update.Name, 120) || !safeText(update.Preferences, 1200) || !safeText(update.Mood, 200) || !safeText(update.Notes, 3000) {
		return value, operations.ErrInvalid
	}
	e = s.write(ctx, r, update.Version, update)
	value = *update
	value.Version = r.Version + 1
	return value, e
}
func (b Binding) personalEnabled() bool {
	return !b.Group && (b.Memory || b.profile != nil && b.profile.Memory)
}
func memoryCommand(text string) bool {
	cmd, _, _ := strings.Cut(text, " ")
	switch cmd {
	case "/remember", "/name", "/prefer", "/mood", "/forget":
		return true
	}
	return false
}
func (s *Service) personal(ctx context.Context, t protocol.Task, m conversation) (string, string, error) {
	v, e := s.Memory(ctx, t, m.Turn.Bot, m.Sender, nil)
	if e != nil {
		return "", "", e
	}
	cmd, value, _ := strings.Cut(m.Turn.Text, " ")
	switch cmd {
	case "/remember":
		v.Notes = value
	case "/name":
		v.Name = value
	case "/prefer":
		v.Preferences = value
	case "/mood":
		v.Mood = value
	case "/forget":
		v = Memory{Version: v.Version}
	default:
		if v.Name == "" && v.Preferences == "" && v.Notes == "" && v.Mood == "" {
			return "", "", nil
		}
		return string(operations.Encode(v)), "", nil
	}
	_, e = s.Memory(ctx, t, m.Turn.Bot, m.Sender, &v)
	if cmd == "/forget" {
		return "", "已清空个人记忆。历史会话仍受任务留存策略管理。", e
	}
	return "", "已更新个人记忆。发送 /forget 可清空。", e
}
