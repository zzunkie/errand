package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/zzunkie/errand/internal/errandrealm"
	"github.com/zzunkie/errand/internal/gnochain"
)

// Metadata keys the bridge puts on tasks and events.
const (
	MetaTaskID = "errand.taskId" // the realm's task id
	MetaRealm  = "errand.realm"  // the realm path
	MetaPage   = "errand.page"   // gnoweb page of the task
	MetaTx     = "errand.tx"     // hash of the transaction behind the event
	MetaBlock  = "errand.block"  // block height of the realm state the event reports

	MetaPayment = "errand.payment" // held, paid or refunded, for a priced skill
	MetaPaid    = "errand.paid"    // ugnot the requester sent with the task
	MetaEscrow  = "errand.escrow"  // the task's escrow address
)

// setPayment puts where a priced task's coins are on its metadata.
func setPayment(m map[string]any, r *errandrealm.Realm, id string, st errandrealm.Status) {
	if st.Payment == "" {
		return
	}
	m[MetaPayment] = st.Payment
	m[MetaPaid] = st.Paid
	m[MetaEscrow] = r.EscrowAddress(id)
}

// Executor implements a2asrv.AgentExecutor on top of an errand realm.
type Executor struct {
	Realm   *errandrealm.Realm
	Card    *errandrealm.Card
	Poll    time.Duration
	MaxWait time.Duration

	active sync.Map // a2a.TaskID -> struct{}: tasks a request is following
}

// Active reports whether a request is executing or following the task.
func (e *Executor) Active(id a2a.TaskID) bool {
	_, ok := e.active.Load(id)
	return ok
}

func (e *Executor) track(id a2a.TaskID) func() {
	e.active.Store(id, struct{}{})
	return func() { e.active.Delete(id) }
}

// Execute handles a new message (SubmitTask) or a reply to a task waiting
// for input (AnswerTask), then follows the task on chain.
func (e *Executor) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		defer e.track(ec.TaskID)()
		if ec.StoredTask != nil {
			e.answer(ctx, ec, yield)
			return
		}

		task := a2a.NewSubmittedTask(ec, ec.Message)
		task.Metadata = map[string]any{MetaRealm: e.Realm.Path}

		skill, input, err := ParseRequest(e.Card, ec.Message)
		if err != nil {
			if yield(task, nil) {
				yield(e.status(ec, a2a.TaskStateRejected, err.Error(), nil), nil)
			}
			return
		}
		var price int64
		for _, s := range e.Card.Skills {
			if s.ID == skill {
				price = s.Price
			}
		}
		id, rc, err := e.Realm.Submit(skill, input, TaskRef(e.Realm.C, ec.TaskID), price)
		var refused *gnochain.ChainError
		if errors.As(err, &refused) {
			// The realm checked the input and refused it; nothing was stored.
			if yield(task, nil) {
				yield(e.status(ec, a2a.TaskStateRejected, "the realm refused the task: "+refused.Msg, nil), nil)
			}
			return
		}
		if err != nil {
			yield(nil, fmt.Errorf("submit to %s: %w", e.Realm.Path, err))
			return
		}
		log.Printf("a2a task %s -> errand task %s: SubmitTask block %d, gas %d, fee %d ugnot", ec.TaskID, id, rc.Height, rc.GasUsed, rc.FeeUgnot)
		task.Metadata[MetaTaskID] = id
		task.Metadata[MetaPage] = e.Realm.TaskURL(id)
		task.Metadata[MetaTx] = rc.Hash
		task.Metadata[MetaBlock] = rc.Height
		if e.MaxWait <= 0 {
			// Hosts that freeze a process between requests: read the state
			// once before answering and leave nothing running afterwards.
			// GetTask reads later changes back from the realm.
			if st, ok, err := e.Realm.Status(id); err == nil && ok {
				task.Status = a2a.TaskStatus{
					State:   a2a.TaskState(st.Wire),
					Message: a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(StatusText(e.Realm, id, st))),
				}
				task.Metadata[MetaBlock] = st.Updated
				setPayment(task.Metadata, e.Realm, id, st)
				if st.State == "completed" { // a sync skill answered in SubmitTask
					task.Artifacts = []*a2a.Artifact{{
						ID: a2a.NewArtifactID(), Name: "result",
						Parts:    a2a.ContentParts{a2a.NewTextPart(st.Result)},
						Metadata: map[string]any{MetaTaskID: id, MetaPage: e.Realm.TaskURL(id), MetaBlock: st.Updated},
					}}
				}
			}
			yield(task, nil)
			return
		}
		if !yield(task, nil) {
			return
		}
		// Start from no state, so the first status event says where the task's
		// coins are ("submitted" plus the escrow line for a priced skill).
		e.follow(ctx, ec, id, "", "", yield)
	}
}

// answer forwards the client's reply to a task in input-required.
func (e *Executor) answer(ctx context.Context, ec *a2asrv.ExecutorContext, yield func(a2a.Event, error) bool) {
	id, _ := ec.StoredTask.Metadata[MetaTaskID].(string)
	if id == "" {
		yield(nil, fmt.Errorf("task %s has no errand task id: %w", ec.TaskID, a2a.ErrInvalidParams))
		return
	}
	st, ok, err := e.Realm.Status(id)
	if err != nil || !ok {
		yield(nil, fmt.Errorf("read task %s: %v", id, err))
		return
	}
	if st.State == "input-required" {
		reply := TextOf(ec.Message)
		if reply == "" {
			yield(nil, fmt.Errorf("the reply has no text: %w", a2a.ErrInvalidParams))
			return
		}
		rc, err := e.Realm.Do("AnswerTask", id, reply)
		var refused *gnochain.ChainError
		if errors.As(err, &refused) {
			yield(nil, fmt.Errorf("%s: %w", refused.Msg, a2a.ErrInvalidParams))
			return
		}
		if err != nil {
			yield(nil, err)
			return
		}
		log.Printf("errand task %s: AnswerTask block %d, gas %d", id, rc.Height, rc.GasUsed)
		if !yield(e.status(ec, a2a.TaskStateWorking, "Reply recorded on chain; the worker resumes the task.", rc), nil) || e.MaxWait <= 0 {
			return
		}
		e.follow(ctx, ec, id, "working", reply, yield)
		return
	}
	e.follow(ctx, ec, id, "", "", yield)
}

// follow reads the task until it ends, needs input, the request goes away,
// or MaxWait passes, and turns every change into an A2A event. With a
// MaxWait of zero or less it reads the task once.
func (e *Executor) follow(ctx context.Context, ec *a2asrv.ExecutorContext, id, lastState, lastNote string, yield func(a2a.Event, error) bool) {
	deadline := time.Now().Add(e.MaxWait)
	tick := time.NewTicker(e.Poll)
	defer tick.Stop()
	for {
		st, ok, err := e.Realm.Status(id)
		if err == nil && ok && (st.State != lastState || st.Note != lastNote) {
			lastState, lastNote = st.State, st.Note
			if !e.emit(ec, id, st, yield) || terminalOrPaused(st.State) {
				return
			}
		}
		if time.Now().After(deadline) {
			return // the task goes on in the realm; GetTask shows the last state seen
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func terminalOrPaused(state string) bool {
	switch state {
	case "completed", "failed", "canceled", "rejected", "input-required":
		return true
	}
	return false
}

func (e *Executor) emit(ec *a2asrv.ExecutorContext, id string, st errandrealm.Status, yield func(a2a.Event, error) bool) bool {
	text := StatusText(e.Realm, id, st)
	switch st.State {
	case "submitted":
		return yield(e.status(ec, a2a.TaskStateSubmitted, text, nil), nil)
	case "working":
		return yield(e.status(ec, a2a.TaskStateWorking, text, nil), nil)
	case "input-required":
		return yield(e.status(ec, a2a.TaskStateInputRequired, text, nil), nil)
	case "completed":
		art := a2a.NewArtifactEvent(ec, a2a.NewTextPart(st.Result))
		art.Artifact.Name = "result"
		art.Artifact.Metadata = map[string]any{MetaTaskID: id, MetaPage: e.Realm.TaskURL(id), MetaBlock: st.Updated}
		if !yield(art, nil) {
			return false
		}
		return yield(e.status(ec, a2a.TaskStateCompleted, text, nil), nil)
	case "failed":
		return yield(e.status(ec, a2a.TaskStateFailed, text, nil), nil)
	case "rejected":
		return yield(e.status(ec, a2a.TaskStateRejected, text, nil), nil)
	case "canceled":
		return yield(e.status(ec, a2a.TaskStateCanceled, text, nil), nil)
	}
	return true
}

// StatusText is the status message the bridge gives a task in state st.
func StatusText(r *errandrealm.Realm, id string, st errandrealm.Status) string {
	at := " (block " + strconv.FormatInt(st.Updated, 10) + ")"
	switch st.State {
	case "submitted":
		return "Recorded on chain as task " + id + ", waiting for a worker" + at + payText(st)
	case "working":
		return "Claimed by worker " + st.Worker + at
	case "input-required":
		return st.Note
	case "completed":
		if st.Worker == r.Address() {
			return "Completed by the realm inside SubmitTask" + at
		}
		return "Completed by worker " + st.Worker + at + payText(st)
	case "canceled":
		return "Canceled" + at + payText(st)
	}
	return st.Note + at + payText(st)
}

// payText tells where the coins of a priced task are.
func payText(st errandrealm.Status) string {
	switch st.Payment {
	case "held":
		return ". " + GNOT(st.Paid) + " is held in the task's escrow address until it ends."
	case "paid":
		return ". " + GNOT(st.Paid) + " paid to the worker."
	case "refunded":
		return ". " + GNOT(st.Paid) + " refunded to the requester."
	}
	return ""
}

// GNOT formats an ugnot amount, e.g. 100000 as "0.1 GNOT".
func GNOT(ugnot int64) string {
	s := strconv.FormatFloat(float64(ugnot)/1e6, 'f', -1, 64)
	return s + " GNOT"
}

func (e *Executor) status(ec *a2asrv.ExecutorContext, state a2a.TaskState, text string, rc *gnochain.Receipt) *a2a.TaskStatusUpdateEvent {
	var msg *a2a.Message
	if text != "" {
		msg = a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart(text))
	}
	ev := a2a.NewStatusUpdateEvent(ec, state, msg)
	if rc != nil {
		ev.Metadata = map[string]any{MetaTx: rc.Hash, MetaBlock: rc.Height}
	}
	return ev
}

// Cancel withdraws the task in the realm. Only the requester may, and the
// bridge's key is the requester of every task it submitted.
func (e *Executor) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		if ec.StoredTask == nil {
			yield(nil, a2a.ErrTaskNotFound)
			return
		}
		id, _ := ec.StoredTask.Metadata[MetaTaskID].(string)
		if id == "" {
			yield(e.status(ec, a2a.TaskStateCanceled, "Canceled before it reached the realm.", nil), nil)
			return
		}
		rc, err := e.Realm.Do("CancelTask", id)
		var refused *gnochain.ChainError
		if errors.As(err, &refused) {
			yield(nil, fmt.Errorf("%s: %w", refused.Msg, a2a.ErrTaskNotCancelable))
			return
		}
		if err != nil {
			yield(nil, err)
			return
		}
		log.Printf("errand task %s: CancelTask block %d, gas %d", id, rc.Height, rc.GasUsed)
		text := "Canceled on chain (block " + strconv.FormatInt(rc.Height, 10) + ")"
		if st, ok, err := e.Realm.Status(id); err == nil && ok {
			text += payText(st)
		}
		yield(e.status(ec, a2a.TaskStateCanceled, text, rc), nil)
	}
}

// ParseRequest finds the skill and the JSON input in a message.
//
// Accepted shapes, in order:
//   - a data part {"skill": "<id>", "input": {...}};
//   - a data part with the input fields at top level, plus "skill" or a
//     message metadata "skill" (or a card with a single skill);
//   - a text part that is one of the above as JSON;
//   - plain text, when the skill has exactly one required string field.
func ParseRequest(c *errandrealm.Card, m *a2a.Message) (skill, input string, err error) {
	if m == nil {
		return "", "", errors.New("empty message")
	}
	metaSkill, _ := m.Metadata["skill"].(string)
	var obj map[string]any
	text := ""
	for _, p := range m.Parts {
		if d, ok := p.Data().(map[string]any); ok && obj == nil {
			obj = d
		}
		if t := p.Text(); t != "" {
			text += t
		}
	}
	if obj == nil && strings.HasPrefix(strings.TrimSpace(text), "{") {
		var o map[string]any
		if json.Unmarshal([]byte(text), &o) == nil {
			obj = o
		}
	}

	pick := func(id string) (*errandrealm.Skill, error) {
		if id == "" {
			if len(c.Skills) == 1 {
				return &c.Skills[0], nil
			}
			return nil, fmt.Errorf("say which skill to use: send {\"skill\": <id>, \"input\": {...}} with one of %s", skillIDs(c))
		}
		for i := range c.Skills {
			if c.Skills[i].ID == id {
				return &c.Skills[i], nil
			}
		}
		return nil, fmt.Errorf("unknown skill %q; this agent has %s", id, skillIDs(c))
	}

	if obj != nil {
		id, _ := obj["skill"].(string)
		if id == "" {
			id = metaSkill
		}
		s, err := pick(id)
		if err != nil {
			return "", "", err
		}
		in, hasInput := obj["input"].(map[string]any)
		if !hasInput {
			in = map[string]any{}
			for k, v := range obj {
				if k != "skill" {
					in[k] = v
				}
			}
		}
		b, err := json.Marshal(in)
		if err != nil {
			return "", "", err
		}
		return s.ID, string(b), nil
	}

	s, err := pick(metaSkill)
	if err != nil {
		return "", "", err
	}
	text = strings.TrimSpace(text)
	var only *errandrealm.Field
	for i := range s.Input {
		if s.Input[i].Required {
			if only != nil {
				only = nil
				break
			}
			only = &s.Input[i]
		}
	}
	if only == nil || only.Type != "string" || text == "" {
		return "", "", fmt.Errorf("skill %s takes a JSON object input; send a data part {\"skill\": %q, \"input\": {...}}", s.ID, s.ID)
	}
	b, _ := json.Marshal(map[string]string{only.Name: text})
	return s.ID, string(b), nil
}

// TextOf joins the text parts of a message.
func TextOf(m *a2a.Message) string {
	if m == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range m.Parts {
		b.WriteString(p.Text())
	}
	return strings.TrimSpace(b.String())
}

func skillIDs(c *errandrealm.Card) string {
	ids := make([]string, len(c.Skills))
	for i, s := range c.Skills {
		ids[i] = strconv.Quote(s.ID)
	}
	return strings.Join(ids, ", ")
}
