// Package telegramchannel implements the Telegram Bot API side of the
// acp-channel/1 process-form channel module.
//
// The host speaks newline-delimited JSON-RPC 2.0 over stdio. This package owns
// the protocol loop, the binding registry, the getUpdates long poller, and a
// minimal Telegram Bot API client. It deliberately has no third-party
// dependencies and never writes the bot token to stdout or stderr.
package telegramchannel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBase     = "https://api.telegram.org"
	defaultPollTimeout = 25 * time.Second
	defaultSendTimeout = 10 * time.Second
	defaultRetryBase   = 500 * time.Millisecond
	maxRetryWait       = 30 * time.Second
	maxAPIResponse     = 8 << 20 // 8 MiB
)

// APIError is a Telegram Bot API failure ({"ok":false,...}) or a non-2xx
// response that still carried the standard envelope.
type APIError struct {
	Code        int
	Description string
	RetryAfter  time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("telegram API error %d: %s", e.Code, e.Description)
}

// Client is a minimal Telegram Bot API client. The token travels only in the
// request URL path; every surfaced error is redacted.
type Client struct {
	base  string
	token string
	http  *http.Client
}

func newClient(base, token string, hc *http.Client) *Client {
	if strings.TrimSpace(base) == "" {
		base = defaultAPIBase
	}
	if hc == nil {
		hc = &http.Client{}
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: hc}
}

func (c *Client) configured() bool { return c != nil && c.token != "" }

func (c *Client) redact(s string) string {
	if c == nil || c.token == "" {
		return s
	}
	return strings.ReplaceAll(s, c.token, "[REDACTED]")
}

type telegramUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Username  string `json:"username"`
}

type telegramChat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
}

type telegramMessage struct {
	MessageID int64         `json:"message_id"`
	Date      int64         `json:"date"`
	Text      string        `json:"text"`
	Chat      telegramChat  `json:"chat"`
	From      *telegramUser `json:"from"`
}

type telegramUpdate struct {
	UpdateID int64            `json:"update_id"`
	Message  *telegramMessage `json:"message"`
}

type apiEnvelope struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
}

// getUpdates performs one long-poll request. The caller owns retry/backoff.
func (c *Client) getUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]telegramUpdate, error) {
	seconds := int((timeout + time.Second - 1) / time.Second)
	if seconds < 1 {
		// Telegram treats timeout=0 as a short poll; rounding up to 1s keeps a
		// zero/short configured timeout from turning into a hot loop.
		seconds = 1
	}
	var updates []telegramUpdate
	payload := map[string]any{"offset": offset, "timeout": seconds}
	if err := c.call(ctx, "getUpdates", payload, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

// sendMessage delivers one plain-text message and returns the platform message.
func (c *Client) sendMessage(ctx context.Context, chatID, text string) (telegramMessage, error) {
	var msg telegramMessage
	payload := map[string]any{"chat_id": chatID, "text": text}
	if err := c.call(ctx, "sendMessage", payload, &msg); err != nil {
		return telegramMessage{}, err
	}
	return msg, nil
}

func (c *Client) call(ctx context.Context, method string, payload any, out any) error {
	if !c.configured() {
		return errors.New("telegram: TELEGRAM_BOT_TOKEN is not set")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram: encode %s request: %w", method, err)
	}
	url := c.base + "/bot" + c.token + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram: build %s request: %s", method, c.redact(err.Error()))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: %s: %s", method, c.redact(err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse))
	if err != nil {
		return fmt.Errorf("telegram: read %s response: %s", method, c.redact(err.Error()))
	}

	var env apiEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		snippet := strings.TrimSpace(string(data))
		if len(snippet) > 256 {
			snippet = snippet[:256]
		}
		return fmt.Errorf("telegram: %s: HTTP %d: %s", method, resp.StatusCode, c.redact(snippet))
	}
	if !env.OK || resp.StatusCode >= http.StatusBadRequest {
		code := env.ErrorCode
		if code == 0 {
			code = resp.StatusCode
		}
		desc := env.Description
		if desc == "" {
			desc = http.StatusText(resp.StatusCode)
		}
		apiErr := &APIError{Code: code, Description: c.redact(desc)}
		if env.Parameters != nil && env.Parameters.RetryAfter > 0 {
			apiErr.RetryAfter = time.Duration(env.Parameters.RetryAfter) * time.Second
		}
		return apiErr
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("telegram: decode %s result: %s", method, c.redact(err.Error()))
		}
	}
	return nil
}

// scalarString renders a JSON scalar as the string Telegram expects for ids.
// JSON numbers arrive as float64; integral values are printed without a
// decimal tail so chat ids round-trip exactly.
func scalarString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(t), 'f', -1, 32)
	case int:
		return strconv.Itoa(t)
	case int32:
		return strconv.FormatInt(int64(t), 10)
	case int64:
		return strconv.FormatInt(t, 10)
	case uint64:
		return strconv.FormatUint(t, 10)
	case bool:
		return strconv.FormatBool(t)
	case map[string]any:
		return scalarString(t["id"])
	default:
		return ""
	}
}
