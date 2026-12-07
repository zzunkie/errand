package bridge

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/zzunkie/errand/internal/errandrealm"
)

// RealmStore is the bridge's A2A task store. Tasks of requests in flight
// are kept in memory, as a2a-go needs them; any other task is read back from
// the realm. The bridge files every task with the A2A task id as its ref, so
// TaskByRef finds it again: after a restart, or from a second bridge that
// signs with the same key, GetTask, replies and cancellations still work.
type RealmStore struct {
	*taskstore.InMemory
	Realm     *errandrealm.Realm
	Requester string // the bridge's address, the requester of its tasks
}

// NewRealmStore returns a store backed by r for tasks filed by requester.
func NewRealmStore(r *errandrealm.Realm, requester string) *RealmStore {
	return &RealmStore{InMemory: taskstore.NewInMemory(nil), Realm: r, Requester: requester}
}

// Get implements taskstore.Store.
func (s *RealmStore) Get(ctx context.Context, id a2a.TaskID) (*taskstore.StoredTask, error) {
	st, err := s.InMemory.Get(ctx, id)
	if !errors.Is(err, a2a.ErrTaskNotFound) {
		return st, err
	}
	task, err := s.fromRealm(id)
	if err != nil {
		return nil, err
	}
	if _, err := s.InMemory.Create(ctx, task); err != nil && !errors.Is(err, taskstore.ErrTaskAlreadyExists) {
		return nil, err
	}
	return s.InMemory.Get(ctx, id)
}

func (s *RealmStore) fromRealm(id a2a.TaskID) (*a2a.Task, error) {
	eid, ok, err := s.Realm.TaskByRef(s.Requester, string(id))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, a2a.ErrTaskNotFound
	}
	st, ok, err := s.Realm.Status(eid)
	if err != nil || !ok {
		return nil, a2a.ErrTaskNotFound
	}
	in, _, err := s.Realm.Input(eid)
	if err != nil {
		return nil, err
	}
	return TaskFromRealm(s.Realm, id, eid, st, in), nil
}

// TaskFromRealm rebuilds an A2A task from what the realm stores. The
// context id of a rebuilt task is its task id.
func TaskFromRealm(r *errandrealm.Realm, id a2a.TaskID, eid string, st errandrealm.Status, in errandrealm.Input) *a2a.Task {
	var input map[string]any
	_ = json.Unmarshal([]byte(in.Input), &input)
	request := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(map[string]any{"skill": in.Skill, "input": input}))
	request.TaskID, request.ContextID = id, string(id)

	t := &a2a.Task{
		ID:        id,
		ContextID: string(id),
		History:   []*a2a.Message{request},
		Status:    a2a.TaskStatus{State: a2a.TaskState(st.Wire)},
		Metadata: map[string]any{
			MetaTaskID: eid,
			MetaRealm:  r.Path,
			MetaPage:   r.TaskURL(eid),
			MetaBlock:  st.Updated,
		},
	}
	if st.Note != "" {
		msg := a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(st.Note))
		msg.TaskID, msg.ContextID = id, string(id)
		t.Status.Message = msg
	}
	if st.State == "completed" {
		t.Artifacts = []*a2a.Artifact{{
			ID:       a2a.NewArtifactID(),
			Name:     "result",
			Parts:    a2a.ContentParts{a2a.NewTextPart(st.Result)},
			Metadata: map[string]any{MetaTaskID: eid, MetaPage: r.TaskURL(eid), MetaBlock: st.Updated},
		}}
	}
	return t
}
