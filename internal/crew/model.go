package crew

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/imranbru99/praisonai-alternative-source-code/internal/agent"
)

// Reply is the answer of a model.
type Reply struct {
	Text    string `json:"text"`
	Calls   []call `json:"calls,omitempty"`
	In, Out int64
	Cut     bool // the answer reached its longest length
}

// Trouble is a request without a usable answer. Its text can be shown to people.
type Trouble struct {
	Text   string
	Unsure bool // it may have been worked on and paid for
	Paid   bool // it was worked on
	Later  bool // the same request may work a little later
}

func (t *Trouble) Error() string { return t.Text }

// Service is an OpenAI-compatible address.
type Service struct {
	Base, Key string
	Private   bool
	Patience  time.Duration
}

// Ask sends one request. What the service says about a problem is never shown or logged, because some repeat the key in it.
func (s Service) Ask(ctx context.Context, body []byte) (Reply, error) {
	if s.Patience == 0 {
		s.Patience = 3 * time.Minute
	}
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { sent.Store(true) }})
	q, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(s.Base, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Reply{}, &Trouble{Text: "The address of the model service cannot be read."}
	}
	q.Close = true
	q.GetBody = nil // never send it a second time without being told
	q.Header.Set("Content-Type", "application/json")
	if s.Key != "" {
		q.Header.Set("Authorization", "Bearer "+s.Key)
	}
	lost := func(err error) error {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address
		}
		slog.Warn("model request failed", "sent", sent.Load(), "err", err)
		if sent.Load() {
			return &Trouble{Text: "The connection ended before the answer was complete. It is not known whether the service worked on it.", Unsure: true}
		}
		if strings.Contains(err.Error(), "private and local") {
			return &Trouble{Text: "The address of the model service is private, and this server does not allow private addresses."}
		}
		return &Trouble{Text: "The model service could not be reached.", Later: true}
	}
	res, err := agent.ModelClient(s.Private, s.Patience).Do(q)
	if err != nil {
		return Reply{}, lost(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return Reply{}, lost(err)
	}
	if res.StatusCode != 200 {
		slog.Warn("model service refused the request", "status", res.StatusCode)
		t := &Trouble{Text: fmt.Sprintf("The model service answered with status %d.", res.StatusCode)}
		switch c := res.StatusCode; {
		case c == 401 || c == 403:
			t.Text += " It did not accept the key."
		case c == 404:
			t.Text += " Check the address and the name of the model."
		case c == 429 || c == 503:
			t.Text += " It is busy or there is no credit left."
			t.Later = true
		case c >= 300 && c < 400:
			t.Text += " Redirects are not followed, because the whole text would go to another address."
		case c >= 500:
			t.Text += " It is not known whether it worked on the request."
			t.Unsure = true
		}
		return Reply{}, t
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content *string `json:"content"`
				Calls   []call  `json:"tool_calls"`
			} `json:"message"`
			Finish string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			In  int64 `json:"prompt_tokens"`
			Out int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Choices) == 0 {
		return Reply{}, &Trouble{Text: "The answer of the model service could not be read.", Paid: true}
	}
	c := out.Choices[0]
	r := Reply{Calls: c.Message.Calls, In: max(0, out.Usage.In), Out: max(0, out.Usage.Out), Cut: c.Finish == "length"}
	if c.Message.Content != nil {
		r.Text = strings.ToValidUTF8(strings.ReplaceAll(*c.Message.Content, "\x00", ""), "�")
	}
	if len(r.Calls) > 8 {
		r.Calls = r.Calls[:8]
	}
	return r, nil
}
