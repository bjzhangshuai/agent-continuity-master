package protocol

import "time"

// Bot turns are server-produced transcripts, never signed device events.
type BotUsage struct {
	Bot       string `json:"bot"`
	Model     string `json:"model"`
	Input     int64  `json:"input_tokens"`
	Output    int64  `json:"output_tokens"`
	Cost      int64  `json:"cost_micros"`
	Estimated bool   `json:"estimated"`
}
type BotAttachment struct {
	ID      string `json:"artifact_id"`
	Version string `json:"version_id"`
}
type BotTurn struct {
	Attachments  []BotAttachment `json:"attachments,omitempty"`
	Sources      []string        `json:"sources,omitempty"`
	Usage        []BotUsage      `json:"model_usage,omitempty"`
	Participants []string        `json:"participants,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	ID           string          `json:"id"`
	Bot          string          `json:"bot"`
	Role         string          `json:"role"`
	Model        string          `json:"model"`
	Group        bool            `json:"group"`
	Text         string          `json:"text"`
	Reply        string          `json:"reply,omitempty"`
	Status       string          `json:"status"`
	CreatedAt    time.Time       `json:"created_at"`
}
