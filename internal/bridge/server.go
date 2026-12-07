package bridge

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

// Options configures one realm served as an A2A agent.
type Options struct {
	Realm   *errandrealm.Realm
	Client  *gnochain.Client
	BaseURL string // public URL of the agent; JSON-RPC is served at BaseURL+"/invoke"
	Token   string // bearer token required on /invoke; empty for none
	Poll    time.Duration
	MaxWait time.Duration
	// Streaming is advertised in the card. Hosts that cannot hold a
	// response open (some serverless platforms) turn it off; clients then
	// poll GetTask, which reads the task back from the realm.
	Streaming bool
	// Stateless builds a fresh A2A handler for every request, so nothing
	// a request started can hold up the next one. Every task is then read
	// back from the realm. For hosts that freeze the process between
	// requests; use it with MaxWait 0.
	Stateless bool
}

// Handler reads the realm's card and returns the agent's HTTP handler: the
// agent card at /.well-known/agent-card.json and JSON-RPC at /invoke.
func Handler(o Options) (http.Handler, *a2a.AgentCard, error) {
	card, err := o.Realm.ReadCard()
	if err != nil {
		return nil, nil, err
	}
	agentCard := AgentCard(card, o.Realm, strings.TrimRight(o.BaseURL, "/")+"/invoke", o.Token != "")
	agentCard.Capabilities.Streaming = o.Streaming
	newRPC := func() http.Handler {
		exec := &Executor{Realm: o.Realm, Card: card, Poll: o.Poll, MaxWait: o.MaxWait}
		store := NewRealmStore(o.Realm, o.Client.Address())
		store.Active = exec.Active
		return a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(exec, a2asrv.WithTaskStore(store)))
	}
	rpc := newRPC()
	if o.Stateless {
		rpc = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dropReplyContext(r)
			newRPC().ServeHTTP(w, r)
		})
	}

	mux := http.NewServeMux()
	mux.Handle("/invoke", requireToken(o.Token, rpc))
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(agentCard))
	return mux, agentCard, nil
}

// dropReplyContext removes the context id from a message that continues a
// task. The realm does not store context ids, so a task read back from it
// has its task id as context id; a reply is matched by task id alone.
func dropReplyContext(r *http.Request) {
	if r.Method != http.MethodPost || r.Body == nil {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return
	}
	var req map[string]any
	if json.Unmarshal(body, &req) != nil {
		return
	}
	params, _ := req["params"].(map[string]any)
	msg, _ := params["message"].(map[string]any)
	if msg == nil || msg["taskId"] == nil || msg["contextId"] == nil {
		return
	}
	delete(msg, "contextId")
	if out, err := json.Marshal(req); err == nil {
		r.Body = io.NopCloser(bytes.NewReader(out))
		r.ContentLength = int64(len(out))
	}
}

func requireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	want := "Bearer " + token
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !constantTimeEqual(r.Header.Get("Authorization"), want) {
			http.Error(w, "missing or wrong bearer token", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func constantTimeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// CORS lets browser pages on other origins call a public agent.
func CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Content-Type, Authorization, A2A-Version, A2A-Extensions")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Limit caps the messages (SendMessage, SendStreamingMessage) one client IP
// can send per window on a public bridge, so that nobody can spend the
// bridge key's gas on a flood of tasks. Reads such as GetTask are not counted.
func Limit(next http.Handler, perIP int, window time.Duration) http.Handler {
	var mu sync.Mutex
	seen := map[string][]time.Time{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var req struct {
			Method string          `json:"method"`
			ID     json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Method == "SendMessage" || req.Method == "SendStreamingMessage" {
			ip := clientIP(r)
			now := time.Now()
			mu.Lock()
			kept := seen[ip][:0]
			for _, t := range seen[ip] {
				if now.Sub(t) < window {
					kept = append(kept, t)
				}
			}
			over := len(kept) >= perIP
			if !over {
				kept = append(kept, now)
			}
			seen[ip] = kept
			mu.Unlock()
			if over {
				w.Header().Set("Content-Type", "application/json")
				id := req.ID
				if len(id) == 0 {
					id = json.RawMessage("null")
				}
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(id) +
					`,"error":{"code":-32000,"message":"this public demo takes ` + itoa(perIP) +
					` messages per ` + itoa(int(window.Minutes())) + ` minutes from one address; try again later or run your own bridge"}}`))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		return strings.TrimSpace(strings.Split(f, ",")[0])
	}
	if ip := r.Header.Get("X-Real-Ip"); ip != "" {
		return ip
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
