// Package errandrealm speaks the errand realm interface: the crossing
// functions and getters every realm built on p/errand exposes under the
// same names.
package errandrealm

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gnolang/gno/gnovm/pkg/gnolang"

	"github.com/zzunkie/errand/internal/gnochain"
)

// Realm is one errand realm on one chain.
type Realm struct {
	Path   string // e.g. gno.land/r/<addr>/realmreader
	Gnoweb string // e.g. https://onyx.testnets.gno.land
	C      *gnochain.Client
}

// Field mirrors errand.Field.
type Field struct {
	Name        string
	Type        string
	Required    bool
	Description string
	MaxLength   int
	Enum        []string
	HasRange    bool
	Min, Max    int64
}

// Skill mirrors errand.Skill.
type Skill struct {
	ID, Name, Description string
	Tags, Examples        []string
	Sync                  bool
	Price                 int64 // ugnot per task; 0 means free
	Input                 []Field
}

// Card mirrors errand.Card.
type Card struct {
	Name, Description, Version string
	Skills                     []Skill
}

// Status is the moving part of a task. Paid is the ugnot the requester
// sent with it, and Payment is "held", "paid", "refunded" or "" for a free
// task.
type Status struct {
	State, Wire, Note, Result, Worker string
	Updated, Paid                     int64
	Payment                           string
}

// Input is the fixed part of a task.
type Input struct {
	Skill, Input, Requester, Ref string
	Created                      int64
}

func (r *Realm) eval(expr string, n int) ([]gnochain.Value, error) {
	v, err := r.C.Eval(r.Path, expr)
	if err != nil {
		return nil, err
	}
	if len(v) < n {
		return nil, fmt.Errorf("%s.%s: want %d results, got %d", r.Path, expr, n, len(v))
	}
	return v, nil
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// ReadCard reads the card through CardInfo, SkillInfo and FieldInfo.
func (r *Realm) ReadCard() (*Card, error) {
	v, err := r.eval("CardInfo()", 4)
	if err != nil {
		return nil, err
	}
	c := &Card{Name: v[0].Str(), Description: v[1].Str(), Version: v[2].Str()}
	for i := 0; i < int(v[3].Int()); i++ {
		s, err := r.eval(fmt.Sprintf("SkillInfo(%d)", i), 7)
		if err != nil {
			return nil, err
		}
		sk := Skill{ID: s[0].Str(), Name: s[1].Str(), Description: s[2].Str(),
			Tags: lines(s[3].Str()), Examples: lines(s[4].Str()), Sync: s[5].Bool()}
		p, err := r.eval(fmt.Sprintf("SkillPrice(%d)", i), 1)
		if err != nil {
			return nil, err
		}
		sk.Price = p[0].Int()
		for j := 0; j < int(s[6].Int()); j++ {
			f, err := r.eval(fmt.Sprintf("FieldInfo(%d, %d)", i, j), 9)
			if err != nil {
				return nil, err
			}
			sk.Input = append(sk.Input, Field{Name: f[0].Str(), Type: f[1].Str(), Required: f[2].Bool(),
				Description: f[3].Str(), MaxLength: int(f[4].Int()), Enum: lines(f[5].Str()),
				HasRange: f[6].Bool(), Min: f[7].Int(), Max: f[8].Int()})
		}
		c.Skills = append(c.Skills, sk)
	}
	return c, nil
}

// Status reads TaskStatus(id). ok is false when the task does not exist.
func (r *Realm) Status(id string) (st Status, ok bool, err error) {
	v, err := r.eval("TaskStatus("+gnochain.Quote(id)+")", 9)
	if err != nil {
		return st, false, err
	}
	return Status{State: v[0].Str(), Wire: v[1].Str(), Note: v[2].Str(), Result: v[3].Str(),
		Worker: v[4].Str(), Updated: v[5].Int(), Paid: v[6].Int(), Payment: v[7].Str()}, v[8].Bool(), nil
}

// Input reads TaskInput(id).
func (r *Realm) Input(id string) (in Input, ok bool, err error) {
	v, err := r.eval("TaskInput("+gnochain.Quote(id)+")", 6)
	if err != nil {
		return in, false, err
	}
	return Input{Skill: v[0].Str(), Input: v[1].Str(), Requester: v[2].Str(), Ref: v[3].Str(),
		Created: v[4].Int()}, v[5].Bool(), nil
}

// Queued reads QueuedTasks(skill, limit).
func (r *Realm) Queued(skill string, limit int) ([]string, error) {
	v, err := r.eval(fmt.Sprintf("QueuedTasks(%s, %d)", gnochain.Quote(skill), limit), 1)
	if err != nil {
		return nil, err
	}
	if v[0].Str() == "" {
		return nil, nil
	}
	return strings.Split(v[0].Str(), ","), nil
}

// TaskByRef reads TaskByRef(requester, ref).
func (r *Realm) TaskByRef(requester, ref string) (string, bool, error) {
	v, err := r.eval("TaskByRef("+gnochain.Quote(requester)+", "+gnochain.Quote(ref)+")", 2)
	if err != nil {
		return "", false, err
	}
	return v[0].Str(), v[1].Bool(), nil
}

// Held reads HeldIDs(worker, limit): the tasks a worker holds.
func (r *Realm) Held(worker string, limit int) ([]string, error) {
	v, err := r.eval(fmt.Sprintf("HeldIDs(%s, %d)", gnochain.Quote(worker), limit), 1)
	if err != nil {
		return nil, err
	}
	if v[0].Str() == "" {
		return nil, nil
	}
	return strings.Split(v[0].Str(), ","), nil
}

// Exchange reads Exchange(id): the worker's latest question and the reply.
func (r *Realm) Exchange(id string) (question, reply string, err error) {
	v, err := r.eval("Exchange("+gnochain.Quote(id)+")", 2)
	if err != nil {
		return "", "", err
	}
	return v[0].Str(), v[1].Str(), nil
}

// IsWorker reads IsWorker(addr).
func (r *Realm) IsWorker(addr string) (bool, error) {
	v, err := r.eval("IsWorker(address("+gnochain.Quote(addr)+"))", 1)
	if err != nil {
		return false, err
	}
	return v[0].Bool(), nil
}

// Submit calls SubmitTask with the skill's price attached and returns the
// new task id.
func (r *Realm) Submit(skill, input, ref string, price int64) (string, *gnochain.Receipt, error) {
	rc, err := r.C.CallSend(r.Path, "SubmitTask", price, skill, input, ref)
	if err != nil {
		return "", nil, err
	}
	id, err := firstString(rc.Data)
	return id, rc, err
}

// Do calls one of the task functions: CancelTask, AnswerTask, ClaimTask,
// AskTask, CompleteTask, FailTask, RejectTask.
func (r *Realm) Do(fn string, args ...string) (*gnochain.Receipt, error) {
	return r.C.Call(r.Path, fn, args...)
}

// Address is the realm's own address. Sync skills record it as the worker,
// since the realm itself settles them.
func (r *Realm) Address() string { return gnolang.DerivePkgBech32Addr(r.Path).String() }

// EscrowAddress is the sub-address "task/<id>" of the realm, where the
// coins of a priced task wait until it ends.
func (r *Realm) EscrowAddress(id string) string {
	return gnolang.DerivePkgBech32Addr(r.Path + "#task/" + id).String()
}

// TaskURL is the gnoweb page of a task.
func (r *Realm) TaskURL(id string) string {
	return r.Gnoweb + strings.TrimPrefix(r.Path, "gno.land") + ":task/" + id
}

// HomeURL is the gnoweb page of the realm.
func (r *Realm) HomeURL() string { return r.Gnoweb + strings.TrimPrefix(r.Path, "gno.land") }

// firstString extracts the first string from vm text output such as
// `("12" string)`.
func firstString(data string) (string, error) {
	i := strings.Index(data, "(\"")
	if i < 0 {
		return "", fmt.Errorf("no string in call result %q", data)
	}
	rest := data[i+1:]
	j := strings.Index(rest, "\" string)")
	if j < 0 {
		return "", fmt.Errorf("no string in call result %q", data)
	}
	return strconv.Unquote(rest[:j+1])
}
