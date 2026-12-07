package brief

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Gemini calls the Gemini API. Models are tried in order: when one is out of
// quota or briefly unavailable, the next one is used.
type Gemini struct {
	Key    string
	Models []string
	HTTP   *http.Client
}

var errTransient = errors.New("model briefly unavailable")

// Generate implements Model.
func (g *Gemini) Generate(ctx context.Context, system, prompt string) (string, error) {
	if g.Key == "" || len(g.Models) == 0 {
		return "", errors.New("no Gemini API key or model configured")
	}
	var last error
	for _, m := range g.Models {
		text, err := g.call(ctx, strings.TrimSpace(m), system, prompt)
		if err == nil {
			return text, nil
		}
		last = err
		if !errors.Is(err, ErrQuota) && !errors.Is(err, errTransient) {
			return "", err
		}
	}
	return "", last
}

func (g *Gemini) call(ctx context.Context, model, system, prompt string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"systemInstruction": map[string]any{"parts": []map[string]string{{"text": system}}},
		"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": prompt}}}},
		"generationConfig":  map[string]any{"temperature": 0.2, "maxOutputTokens": 8192},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://generativelanguage.googleapis.com/v1beta/models/"+model+":generateContent", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.Key)
	hc := g.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 45 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w: %v", model, errTransient, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return "", fmt.Errorf("%s: %w", model, ErrQuota)
	case resp.StatusCode >= 500:
		return "", fmt.Errorf("%s: %w: HTTP %d", model, errTransient, resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return "", fmt.Errorf("%s: HTTP %d: %s", model, resp.StatusCode, e.Error.Message)
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("%s: decode: %w", model, err)
	}
	if len(out.Candidates) == 0 {
		return "", fmt.Errorf("%s: no candidates", model)
	}
	var b strings.Builder
	for _, p := range out.Candidates[0].Content.Parts {
		if !p.Thought {
			b.WriteString(p.Text)
		}
	}
	if b.Len() == 0 {
		return "", fmt.Errorf("%s: empty answer (finish reason %s)", model, out.Candidates[0].FinishReason)
	}
	return b.String(), nil
}
