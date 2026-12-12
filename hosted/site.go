package hosted

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/zzunkie/errand/internal/bridge"
	"github.com/zzunkie/errand/internal/errandrealm"
)

const workHeader = "X-Errand-Work"

// site holds the parts of the hosted demo around the A2A handlers: Realm
// Reader's worker, its status and the daily limit.
type site struct {
	base       string // public URL of the deployment
	secret     string // required on POST /work
	wk         *worker
	reader     *errandrealm.Realm // as the bridge sees it
	bridgeAddr string

	mu       sync.Mutex
	lastKick time.Time
}

// work runs the worker: on one task (?id=) or a sweep of the realm.
func (s *site) work(w http.ResponseWriter, r *http.Request) {
	if s.wk == nil || s.secret == "" || r.Method != http.MethodPost ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get(workHeader)), []byte(s.secret)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// Not the request context: a trigger hangs up as soon as its request is
	// sent, and the run must go on.
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Second)
	defer cancel()
	var log []string
	if id := r.URL.Query().Get("id"); id != "" {
		log = []string{s.wk.process(ctx, id)}
	} else {
		log = s.wk.sweep(ctx)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"log": log})
}

// status tells the demo page whether Realm Reader's worker is taking tasks.
func (s *site) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if s.wk == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"worker": "off"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	used, err := s.wk.used(ctx, false)
	queued, age := s.wk.queuedAge(ctx)
	// The page polls this every minute: a task left in the queue means a
	// trigger was missed.
	s.sweepSoon(queued > 0 && age > 30*time.Second)
	out := map[string]any{
		"worker":              "on",
		"dailyLimit":          s.wk.cap,
		"usedLast24h":         used,
		"queued":              queued,
		"oldestQueuedSeconds": int(age.Seconds()),
	}
	if err != nil {
		out["usedLast24h"] = nil
	}
	_ = json.NewEncoder(w).Encode(out)
}

// sweepSoon starts a sweep when none has started from this instance for five
// minutes, or sooner when urgent. Requests to Realm Reader call it, so tasks
// a trigger missed and questions left unanswered are handled while anyone
// uses the agent, whether or not the scheduled sweep has run.
func (s *site) sweepSoon(urgent bool) {
	s.mu.Lock()
	since := time.Since(s.lastKick)
	kick := since > 5*time.Minute || (urgent && since > 30*time.Second)
	if kick {
		s.lastKick = time.Now()
	}
	s.mu.Unlock()
	if kick {
		s.trigger("")
	}
}

var taskIDField = regexp.MustCompile(`"errand\.taskId"\s*:\s*"?(\d+)`)

// hooks wraps Realm Reader's A2A handler: it refuses new tasks over the
// daily limit, and after a new task or a reply is recorded it starts the
// worker on that task.
func (s *site) hooks(next http.Handler) http.Handler {
	if s.wk == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.sweepSoon(false)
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
			Params struct {
				Message struct {
					TaskID string `json:"taskId"`
				} `json:"message"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Method != "SendMessage" && req.Method != "SendStreamingMessage" {
			next.ServeHTTP(w, r)
			return
		}
		if req.Params.Message.TaskID == "" {
			if used, err := s.wk.used(r.Context(), false); err == nil && used >= s.wk.cap {
				id := req.ID
				if len(id) == 0 {
					id = json.RawMessage("null")
				}
				msg, _ := json.Marshal("Realm Reader's public worker takes " + itoa(s.wk.cap) +
					" tasks a day and today's are used up; try again later, or run your own worker")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":-32001,"message":` + string(msg) + `}}`))
				return
			}
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		eid := ""
		if m := taskIDField.FindSubmatch(rec.Body.Bytes()); m != nil {
			eid = string(m[1])
		} else if a2aID := req.Params.Message.TaskID; a2aID != "" && s.reader != nil {
			eid, _, _ = s.reader.TaskByRef(s.bridgeAddr, bridge.TaskRef(s.reader.C, a2a.TaskID(a2aID)))
		}
		var resp struct {
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if eid != "" && rec.Code == http.StatusOK && len(resp.Error) == 0 {
			s.trigger(eid)
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	})
}

// trigger starts the worker on a task, or on a sweep when id is empty, in a
// separate function invocation. It returns as soon as the request is on the
// wire: the invocation runs to its end whether or not anyone waits for its
// response.
func (s *site) trigger(id string) {
	target := s.base + "/work"
	if id != "" {
		target += "?id=" + url.QueryEscape(id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	var once sync.Once
	wrote := make(chan struct{})
	trace := &httptrace.ClientTrace{WroteRequest: func(httptrace.WroteRequestInfo) { once.Do(func() { close(wrote) }) }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost,
		target, strings.NewReader(""))
	if err != nil {
		cancel()
		return
	}
	req.Header.Set(workHeader, s.secret)
	go func() {
		defer cancel()
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	select {
	case <-wrote:
		time.Sleep(200 * time.Millisecond)
	case <-ctx.Done():
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
