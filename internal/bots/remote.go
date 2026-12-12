package bots

import (
	"context"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

const mediaLimit = 8 << 20
const mediaQuestion = "请分析这份附件并用文字回复。"

type remoteFile struct {
	ID   string `json:"file_id"`
	Size int64  `json:"file_size,omitempty"`
	MIME string `json:"mime_type,omitempty"`
}

// Only identifiers from authenticated events are accepted. The channel, host
// and credentials always come from the operator binding. No external URLs.
func (s *Service) fetchMedia(ctx context.Context, b Binding, f remoteFile) (media, error) {
	var zero media
	if !b.ReceiveMedia || f.ID == "" || len(f.ID) > 512 || f.Size > mediaLimit || f.Size < 0 {
		return zero, errUnsupported
	}
	token, e := secret(b.TokenFile)
	if e != nil {
		return zero, e
	}
	var endpoint string
	switch b.Platform {
	case "telegram":
		var result struct {
			OK     bool
			Result struct {
				Path string `json:"file_path"`
				Size int64  `json:"file_size"`
			}
		}
		err := s.post(ctx, "https://api.telegram.org/bot"+token+"/getFile", nil, object{"file_id": f.ID}, &result)
		path := result.Result.Path
		if err != nil || !result.OK || path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\?#%") || result.Result.Size > mediaLimit {
			return zero, errProvider
		}
		endpoint = "https://api.telegram.org/file/bot" + token + "/" + path
	case "line":
		if !safeID.MatchString(f.ID) || f.ID == "." || f.ID == ".." {
			return zero, errUnsupported
		}
		endpoint = "https://api-data.line.me/v2/bot/message/" + url.PathEscape(f.ID) + "/content"
	default:
		return zero, errUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return zero, errProvider
	}
	if b.Platform == "line" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := s.client.Do(req)
	if err != nil {
		return zero, errProvider
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength > mediaLimit {
		return zero, errProvider
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, mediaLimit+1))
	if err != nil || len(data) == 0 || len(data) > mediaLimit {
		return zero, errProvider
	}
	mt, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if mt == "" || mt == "application/octet-stream" {
		mt, _, _ = mime.ParseMediaType(f.MIME)
	}
	if mt == "" || mt == "application/octet-stream" {
		mt, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	}
	kind := mediaKind(mt)
	if kind == "" || kind == "text" && (len(data) > 32000 || !utf8.Valid(data)) {
		return zero, errUnsupported
	}
	return media{kind: kind, mime: mt, name: "attachment", data: data}, nil
}
