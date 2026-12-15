package hosted

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zzunkie/errand/internal/brief"
	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

// worker is Realm Reader's worker run inside the hosted function instead of
// as a process of its own. It keeps no state: everything it needs (who holds
// a task, when a question was asked, how many tasks came in today) is read
// from the realm, so any instance can pick up where another stopped.
//
// It runs when the bridge has just recorded a new task or a reply (see
// trigger) and on a schedule (POST /work without an id), which picks up
// anything a trigger missed and fails questions left unanswered.
type worker struct {
	r          *errandrealm.Realm // signed with the worker key
	me         string
	writer     *brief.Writer
	skill      string
	cap        int           // tasks per 24 hours
	answerWait time.Duration // a question older than this fails the task

	mu       sync.Mutex
	usedAt   time.Time
	usedLast int
}

const (
	maxResult = 8192
	maxNote   = 1024
)

// process moves one task as far as it can go now.
func (w *worker) process(ctx context.Context, id string) string {
	st, ok, err := w.r.Status(id)
	if err != nil || !ok {
		return fmt.Sprintf("task %s: status: %v", id, err)
	}
	in, _, err := w.r.Input(id)
	if err != nil {
		return fmt.Sprintf("task %s: input: %v", id, err)
	}
	if in.Skill != w.skill {
		return fmt.Sprintf("task %s: skill %s, skipped", id, in.Skill)
	}
	switch {
	case st.State == "submitted":
		if _, err := w.r.Do("ClaimTask", id); err != nil {
			return fmt.Sprintf("task %s: claim: %v", id, err)
		}
		if used, err := w.used(ctx, true); err == nil && used > w.cap {
			return w.finish(id, "FailTask", fmt.Sprintf("Realm Reader's public worker takes %d tasks a day and today's are used up; try again later", w.cap))
		}
		return w.run(ctx, id, in, "", "")
	case st.State == "working" && st.Worker == w.me:
		q, reply, err := w.r.Exchange(id)
		if err != nil {
			return fmt.Sprintf("task %s: exchange: %v", id, err)
		}
		if reply == "" {
			q = ""
		}
		return w.run(ctx, id, in, q, reply)
	case st.State == "input-required" && st.Worker == w.me:
		age, err := w.age(ctx, st.Updated)
		if err != nil {
			return fmt.Sprintf("task %s: age: %v", id, err)
		}
		if age > w.answerWait {
			return w.finish(id, "FailTask", "no answer to the question within "+w.answerWait.String())
		}
		return fmt.Sprintf("task %s: waiting for an answer (%s)", id, age.Round(time.Second))
	}
	return fmt.Sprintf("task %s: %s, nothing to do", id, st.State)
}

func (w *worker) run(ctx context.Context, id string, in errandrealm.Input, question, reply string) string {
	res := w.writer.Run(ctx, in.Input, question, reply)
	// The requester may have canceled while the model was writing.
	if st, ok, err := w.r.Status(id); err == nil && ok && (st.State != "working" || st.Worker != w.me) {
		return fmt.Sprintf("task %s: %s while running, result dropped", id, st.State)
	}
	switch res.Outcome {
	case brief.Ask:
		return w.finish(id, "AskTask", clip(res.Text, maxNote))
	case brief.Fail:
		return w.finish(id, "FailTask", clip(res.Text, maxNote))
	}
	return w.finish(id, "CompleteTask", clip(res.Text, maxResult))
}

func (w *worker) finish(id, fn, text string) string {
	rc, err := w.r.Do(fn, id, text)
	if err != nil {
		return fmt.Sprintf("task %s: %s: %v", id, fn, err)
	}
	return fmt.Sprintf("task %s: %s at block %d", id, fn, rc.Height)
}

// sweep takes queued tasks, resumes answered ones and fails questions left
// unanswered. Working tasks are only resumed once they are older than any
// run still in flight, so a sweep does not repeat a trigger's work.
func (w *worker) sweep(ctx context.Context) []string {
	var log []string
	ids, err := w.r.Queued(w.skill, 5)
	if err != nil {
		return []string{"queue: " + err.Error()}
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return log
		}
		log = append(log, w.process(ctx, id))
	}
	held, err := w.r.Held(w.me, 50)
	if err != nil {
		return append(log, "held: "+err.Error())
	}
	for _, id := range held {
		if ctx.Err() != nil {
			return log
		}
		st, ok, err := w.r.Status(id)
		if err != nil || !ok {
			continue
		}
		if st.State == "working" {
			if age, err := w.age(ctx, st.Updated); err != nil || age < 90*time.Second {
				continue
			}
		}
		log = append(log, w.process(ctx, id))
	}
	if len(log) == 0 {
		log = []string{"nothing to do"}
	}
	return log
}

// age is how long ago a block was produced.
func (w *worker) age(ctx context.Context, height int64) (time.Duration, error) {
	t, err := w.r.C.BlockTime(ctx, height)
	if err != nil {
		return 0, err
	}
	return time.Since(t), nil
}

// used counts the realm's tasks created in the last 24 hours. Task ids are
// sequential and created in block order, so it finds the first recent one
// by bisection over the block height each task records.
func (w *worker) used(ctx context.Context, fresh bool) (int, error) {
	w.mu.Lock()
	if !fresh && time.Since(w.usedAt) < 30*time.Second {
		n := w.usedLast
		w.mu.Unlock()
		return n, nil
	}
	w.mu.Unlock()
	v, err := w.r.C.Eval(w.r.Path, "inbox.Size()")
	if err != nil || len(v) == 0 {
		return 0, fmt.Errorf("task count: %v", err)
	}
	n := int(v[0].Int())
	if n == 0 {
		return 0, nil
	}
	h, now, err := w.r.C.Latest(ctx)
	if err != nil {
		return 0, err
	}
	const sample = 2000
	past, err := w.r.C.BlockTime(ctx, max(1, h-sample))
	if err != nil {
		return 0, err
	}
	perBlock := now.Sub(past) / time.Duration(sample)
	if perBlock <= 0 {
		perBlock = 4 * time.Second
	}
	since := h - int64(24*time.Hour/perBlock)
	created := func(i int) int64 {
		in, ok, err := w.r.Input(strconv.Itoa(i))
		if err != nil || !ok {
			return 0
		}
		return in.Created
	}
	lo, hi := 1, n+1 // first id created at or after since, in [lo, hi]
	for lo < hi {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		mid := (lo + hi) / 2
		if created(mid) >= since {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	used := n - lo + 1
	w.mu.Lock()
	w.usedAt, w.usedLast = time.Now(), used
	w.mu.Unlock()
	return used, nil
}

// queuedAge is how long the oldest queued task has waited, 0 when none.
func (w *worker) queuedAge(ctx context.Context) (int, time.Duration) {
	ids, err := w.r.Queued(w.skill, 10)
	if err != nil || len(ids) == 0 {
		return 0, 0
	}
	in, ok, err := w.r.Input(ids[0])
	if err != nil || !ok {
		return len(ids), 0
	}
	age, err := w.age(ctx, in.Created)
	if err != nil {
		return len(ids), 0
	}
	return len(ids), age
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len("\n[truncated]")
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "\n[truncated]"
}

// newWorker wires Realm Reader's worker from the environment, or returns nil
// when the hosted copy has no worker key or model key.
func newWorker(readerPath, gnoweb string) (*worker, error) {
	key, model := strings.TrimSpace(env("ERRAND_WORKER_KEY", "")), strings.TrimSpace(env("GEMINI_API_KEY", ""))
	if readerPath == "" || key == "" || model == "" {
		return nil, nil
	}
	c, err := gnochain.Dial(gnochain.Config{
		RPC:     env("ERRAND_RPC", "https://rpc.onyx.testnets.gno.land:443"),
		ChainID: env("ERRAND_CHAIN_ID", "onyx-1"),
		PrivKey: key,
		Timeout: rpcTimeout,
	})
	if err != nil {
		return nil, err
	}
	main, err := gnochain.Dial(gnochain.Config{RPC: env("ERRAND_MAINNET_RPC", "https://rpc.gno.land:443"), Timeout: rpcTimeout})
	if err != nil {
		return nil, err
	}
	capN, _ := strconv.Atoi(env("ERRAND_DAILY_CAP", "100"))
	wait, err := time.ParseDuration(env("ERRAND_ANSWER_TIMEOUT", "15m"))
	if err != nil {
		wait = 15 * time.Minute
	}
	return &worker{
		r:  &errandrealm.Realm{Path: readerPath, Gnoweb: gnoweb, C: c},
		me: c.Address(),
		writer: &brief.Writer{
			Chains: []brief.Chain{{Name: "testnet", C: c}, {Name: "mainnet", C: main}},
			Model:  &brief.Gemini{Key: model, Models: splitList(env("ERRAND_MODELS", "gemini-3.5-flash-lite,gemini-3.1-flash-lite,gemini-4-hydrogen"))},
		},
		skill:      env("ERRAND_SKILL", "brief"),
		cap:        capN,
		answerWait: wait,
	}, nil
}
